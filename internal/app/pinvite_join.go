package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/libp2p/go-libp2p/core/peer"
)

// The redeemer's side of a personal invite (PERSONAL-INVITES 1.4, 1.5).
//
// Opening the link redeems it at once: the account is admitted (or, when it
// is already a member, bound), and the host names the persona. Nothing is
// linked until the member answers the consent screen; "Join without my
// history" sends nothing at all, and the invite is spent either way.

const (
	pinvJoinPending  = "pending"
	pinvJoinAccepted = "accepted"
	pinvJoinDeclined = "declined"
)

// pinvJoin is this account's record of an invite it redeemed. The seed is
// not kept: once redeemed, the link has done its work.
type pinvJoin struct {
	Guild      string        `json:"guild"`
	GuildName  string        `json:"guildName"`
	IID        string        `json:"iid"`
	Host       string        `json:"host"`
	HostAddrs  []string      `json:"hostAddrs,omitempty"`
	Bootstrap  []string      `json:"bootstrap,omitempty"`
	Block      personalBlock `json:"block"`
	State      string        `json:"state"`
	At         int64         `json:"at"`
	AcceptedAt int64         `json:"acceptedAt,omitempty"`
	// Code is the invite itself, kept only while its host is not reachable
	// (pinvite_retry.go); it is dropped once the invite is redeemed or
	// refused. Sealed with the record; never shown to the page.
	Code string `json:"code,omitempty"`
	// Reason is why a waiting invite was refused in the end.
	Reason string `json:"reason,omitempty"`
	// Expires is the code's own expiry, if it has one; the wait for the
	// host ends there (pinvite_retry.go).
	Expires int64 `json:"expires,omitempty"`
}

func (s *Service) savePinvJoin(j pinvJoin) error {
	raw, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return s.store.SavePInviteJoin(j.Guild, j.IID, raw, j.At)
}

func (s *Service) pinvJoins() []pinvJoin {
	rows, _ := s.store.PInviteJoins()
	out := make([]pinvJoin, 0, len(rows))
	for _, r := range rows {
		var j pinvJoin
		if json.Unmarshal(r.Plain, &j) == nil && j.Guild == r.GuildID && j.IID == r.IID {
			out = append(out, j)
		}
	}
	return out
}

func (s *Service) pinvJoinFor(guildID, iid string) (pinvJoin, bool) {
	for _, j := range s.pinvJoins() {
		if j.Guild == guildID && j.IID == iid {
			return j, true
		}
	}
	return pinvJoin{}, false
}

// JoinPersonalInvite redeems a personal invite: the code, or a link
// carrying one. A device already seated in the guild binds the persona to
// its account instead of joining again.
//
// A refusal the person should be told about, and the wait for a host that
// is away, come back as a *PersonalInviteError carrying the reason as a
// field, so that no screen has to recognise them by their wording.
func (s *Service) JoinPersonalInvite(code string) (domain.Guild, error) {
	return s.joinPersonal(code, false)
}

// joinPersonal is JoinPersonalInvite for the person's press (retry false)
// and for the retry loop's attempts (retry true). Only a press writes a
// waiting record; an attempt finds the record gone, if the person put the
// invite away while it was under way, and then neither writes it back nor
// keeps a guild it was let into.
func (s *Service) joinPersonal(code string, retry bool) (domain.Guild, error) {
	c := PersonalCodeIn(code)
	if c == "" {
		return domain.Guild{}, errors.New("app: that is not a personal invite")
	}
	pc, err := decodePersonalCode(c)
	if err != nil {
		return domain.Guild{}, err
	}
	ic := pc.Invite
	if !s.admitsInviteGuild(ic.GuildID) {
		return domain.Guild{}, errors.New("app: bad personal invite")
	}
	keys, err := derivePinvKeys(pc.Seed)
	if err != nil {
		return domain.Guild{}, err
	}
	hostPID, err := peer.Decode(ic.OwnerID)
	if err != nil {
		return domain.Guild{}, errors.New("app: bad personal invite")
	}
	// The person opened it: as with a pasted code, that lifts a leave.
	_ = s.store.ClearGuildLeft(ic.GuildID)
	release := s.claimJoin(ic.GuildID)
	defer release()

	mode := pinvModeJoin
	held, member := s.healthyMembership(ic.GuildID)
	if member {
		mode = pinvModeBind
	}
	iid := hex.EncodeToString(keys.iid[:])
	pers := &personalRequest{
		IID: iid, Mode: mode, Device: pinvDevice(),
		Proof: ed25519.Sign(keys.isk, redeemSigningBytes(ic.GuildID, keys.iid[:], []byte(hostPID), s.id.PublicKey(), mode)),
	}
	var g domain.Guild
	var block *personalBlock
	if member {
		g = held
		block, err = s.personalRoundTrip(ic, pers)
	} else {
		g, block, err = s.redeemInviteAs(ic, nil, pers)
	}
	if hook := pinvRetryAttemptHook.Load(); retry && hook != nil {
		(*hook)(err)
	}
	if errors.Is(err, errPinvHostUnreachable) {
		if !retry {
			if ended := s.holdForHost(c, pc, iid); ended != "" {
				return domain.Guild{}, &PersonalInviteError{Reason: ended, err: errors.New("app: invite rejected: " + pinvRefuseExpired)}
			}
		}
		return domain.Guild{}, &PersonalInviteError{Reason: pinvReasonWaiting, err: hostUnreachable(ic.GuildName)}
	}
	if err != nil {
		if r := pinvReasonOf(err); r != pinvReasonRefused {
			return domain.Guild{}, &PersonalInviteError{Reason: r, err: err}
		}
		return domain.Guild{}, err
	}
	if retry {
		s.pinvJoinMu.Lock()
		defer s.pinvJoinMu.Unlock()
		if prev, ok := s.pinvJoinFor(ic.GuildID, iid); !ok || prev.State != pinvJoinWaiting {
			// Put away while the attempt was under way: what the host just
			// let in is not kept.
			if mode == pinvModeJoin {
				_ = s.LeaveGuild(ic.GuildID)
			}
			return domain.Guild{}, errPinvPutAway
		}
	}
	if block == nil {
		// Admitted by a host that did not read the personal part: a member
		// like any other, with nothing to consent to.
		return g, nil
	}
	j := pinvJoin{
		Guild: ic.GuildID, GuildName: g.Name, IID: iid, Host: ic.OwnerID, HostAddrs: ic.OwnerAddr, Bootstrap: ic.Bootstrap,
		Block: *block, State: pinvJoinPending, At: time.Now().Unix(),
	}
	if prev, ok := s.pinvJoinFor(ic.GuildID, iid); ok && prev.State != pinvJoinPending && prev.State != pinvJoinWaiting && prev.State != pinvJoinFailed {
		// The same invite opened again after it was answered: the answer stands.
		j.State, j.AcceptedAt = prev.State, prev.AcceptedAt
	}
	if j.GuildName == "" {
		j.GuildName = ic.GuildName
	}
	if err := s.savePinvJoin(j); err != nil {
		return domain.Guild{}, err
	}
	s.emitGuildUpdate()
	return g, nil
}

// personalRoundTrip sends a personal request that admits nobody (a bind, or
// the consent) to the invite's host and returns its answer.
func (s *Service) personalRoundTrip(ic inviteCode, pers *personalRequest) (*personalBlock, error) {
	host, err := ownerAddrInfo(ic)
	if err != nil {
		return nil, err
	}
	if len(ic.Bootstrap) > 0 {
		s.adoptBootstrap(ic.Bootstrap)
	}
	req, _ := json.Marshal(inviteRequest{GuildID: ic.GuildID, Credential: s.myCredential, Profile: s.selfWireProfile(), Personal: pers})
	ctx, cancel := context.WithTimeout(s.ctx, 40*time.Second)
	defer cancel()
	raw, err := s.host.RequestInvite(ctx, host, req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errPinvHostUnreachable, err)
	}
	var resp inviteResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("app: bad answer from the guild's host: %w", err)
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("app: invite rejected: %s", resp.Error)
	}
	if resp.Personal == nil {
		return nil, errors.New("app: the guild's host did not answer the personal invite")
	}
	if err := resp.Personal.check(pers.IID); err != nil {
		return nil, err
	}
	return resp.Personal, nil
}

// PersonalInviteView is one redeemed invite as the consent screen and the
// welcome card show it.
type PersonalInviteView struct {
	Guild       string     `json:"guild"`
	GuildName   string     `json:"guildName"`
	IID         string     `json:"iid"`
	Name        string     `json:"name"`
	Avatar      string     `json:"avatar,omitempty"`
	DiscordName string     `json:"discordName"`
	Messages    int64      `json:"messages"`
	First       int64      `json:"first,omitempty"`
	Roles       []linkRole `json:"roles,omitempty"`
	SAS         string     `json:"sas"`
	Mode        string     `json:"mode"`
	State       string     `json:"state"`
	// Reason is why an invite that waited for its host was refused in the
	// end: used, cancelled, expired, invalid or refused.
	Reason    string `json:"reason,omitempty"`
	At        int64  `json:"at"`
	OwnerName string `json:"ownerName,omitempty"`
}

// PersonalInvites lists this account's redeemed invites, the unanswered
// first.
func (s *Service) PersonalInvites() []PersonalInviteView {
	out := []PersonalInviteView{}
	for _, j := range s.pinvJoins() {
		v := PersonalInviteView{
			Guild: j.Guild, GuildName: j.GuildName, IID: j.IID, Name: j.Block.Name, Avatar: j.Block.Avatar,
			DiscordName: j.Block.DiscordName, Messages: j.Block.Messages, First: j.Block.First, Roles: j.Block.Roles,
			SAS: j.Block.SAS, Mode: j.Block.Mode, State: j.State, At: j.At, Reason: j.Reason,
		}
		if o := s.effectiveOwner(j.Guild); o != "" {
			v.OwnerName = s.ProfileName(o)
		}
		out = append(out, v)
	}
	sort.SliceStable(out, func(i, k int) bool {
		if (out[i].State == pinvJoinPending) != (out[k].State == pinvJoinPending) {
			return out[i].State == pinvJoinPending
		}
		return out[i].At > out[k].At
	})
	return out
}

// PersonalInviteAccept signs the member's consent to the persona the host
// named and sends it to the host, which publishes the link (1.5).
func (s *Service) PersonalInviteAccept(guildID, iid string) error {
	j, ok := s.pinvJoinFor(guildID, iid)
	if !ok {
		return errors.New("app: no such invite")
	}
	if j.State == pinvJoinDeclined {
		return errors.New("app: you joined without your history; that invite links nothing now")
	}
	b := j.Block
	ph, err := hex.DecodeString(b.Portrait)
	if err != nil || len(ph) != 32 {
		return errors.New("app: bad invite record")
	}
	var portrait [32]byte
	copy(portrait[:], ph)
	iidRaw, _ := hex.DecodeString(iid)
	accept := s.id.Sign(acceptSigningBytes(guildID, b.DiscordServer, b.DiscordUser, b.DiscordName, b.Name, portrait, iidRaw, s.id.PublicKey()))
	ic := inviteCode{GuildID: guildID, GuildName: j.GuildName, OwnerID: j.Host, OwnerAddr: j.HostAddrs, Bootstrap: j.Bootstrap}
	if _, err := s.personalRoundTrip(ic, &personalRequest{IID: iid, Accept: accept}); err != nil {
		return err
	}
	j.State, j.AcceptedAt = pinvJoinAccepted, time.Now().Unix()
	if err := s.savePinvJoin(j); err != nil {
		return err
	}
	if err := s.adoptPersona(b); err != nil {
		// The consent stands; the page asks for a name instead.
		log.Printf("concord/app: the persona's name was not taken as the profile name: %v", err)
	}
	s.emitGuildUpdate()
	return nil
}

// adoptPersona gives a new account the persona's name and portrait at the
// consent (PERSONAL-INVITES 4.4 step 4); both stay the member's to change.
// An account that already has a name keeps its profile as it is. Best effort:
// the link stands whether or not the profile takes.
func (s *Service) adoptPersona(b personalBlock) error {
	// The stored name, not DisplayName, which stands a fingerprint stub in
	// for a name never set.
	if stored, _ := s.store.GetSetting("display_name"); strings.TrimSpace(stored) != "" || b.Name == "" {
		return nil
	}
	p := s.selfProfileFields()
	p.Name = b.Name
	if p.Avatar == "" && b.Avatar != "" && validImageDataURI(b.Avatar, maxAvatarBytes) {
		p.Avatar = b.Avatar
		if err := s.SetProfile(p); err == nil {
			return nil
		}
		// The portrait may be what the profile refused: the name alone.
		p.Avatar = ""
	}
	return s.SetProfile(p)
}

// PersonalInviteDecline is "Join without my history": nothing is sent, and
// this invite links nothing from now on.
func (s *Service) PersonalInviteDecline(guildID, iid string) error {
	j, ok := s.pinvJoinFor(guildID, iid)
	if !ok {
		return errors.New("app: no such invite")
	}
	if j.State == pinvJoinAccepted {
		return errors.New("app: that persona is linked already; leave it from its card instead")
	}
	j.State = pinvJoinDeclined
	if err := s.savePinvJoin(j); err != nil {
		return err
	}
	s.emitGuildUpdate()
	return nil
}

// isPersonalInvite: the text is a personal invite rather than a plain code.
func isPersonalInvite(code string) bool {
	return strings.Contains(code, personalPrefix) && PersonalCodeIn(code) != ""
}

// ownInviteEvidence finds the Discord account an invite of this account's
// was given for: from the held table, or from this device's own record of
// consenting to it, which outlives the owner's unlink (2.12: the member may
// still withdraw what the owner could publish again).
func (s *Service) ownInviteEvidence(guildID, iid string) (string, bool) {
	if !hex32Re.MatchString(iid) {
		return "", false
	}
	v := s.guildLinkView(guildID)
	for _, e := range v.Table.Links {
		if !bytes.Equal(e.Key, s.id.PublicKey()) || e.DiscordID == "" {
			continue
		}
		for _, ev := range e.Evidence {
			if ev.Kind == evInvite && ev.ID == iid {
				return e.DiscordID, true
			}
		}
	}
	if j, ok := s.pinvJoinFor(guildID, iid); ok && j.State == pinvJoinAccepted {
		return j.Block.DiscordUser, true
	}
	return "", false
}

// leaveInvite signs the member's unlink of an invite's evidence: final, and
// honoured by every member whatever the owner later signs (2.12).
func (s *Service) leaveInvite(guildID, iid, discordID string) error {
	self := s.id.Fingerprint()
	if s.store.HasLinkUnlink(guildID, self, evInvite, iid) {
		return nil
	}
	if !s.unlinkNamesHeld(guildID, self, evInvite, iid) && s.store.CountLinkUnlinks(guildID, self) >= maxLinkUnlinksPerAccount {
		return errClaimUnlinkedCap
	}
	u := linkUnlink{V: linkVersion, Guild: guildID, DiscordID: discordID, Key: s.id.PublicKey(), Kind: evInvite, Evidence: iid}
	u.Sig = s.id.Sign(u.signingBytes())
	raw, err := json.Marshal(u)
	if err != nil {
		return err
	}
	_ = s.store.NoteLinkKey(guildID, self)
	if !s.ingestLinkUnlink(guildID, raw) {
		return fmt.Errorf("app: the withdrawal could not be stored")
	}
	s.publishLinkRecord(guildID, "link_unlink", raw)
	s.emitGuildUpdate()
	return nil
}
