package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
)

// Claims checked by the mirror (docs/DISCORD-BRIDGE.md 15.5,
// MIGRATION-DISCORD 2.12 and 2.14).
//
// The bridge reads every mirrored message for a CONCORD-LINK code. A code
// posted from the Discord account the owner's table maps the claimed author
// to, and not by a webhook or a bot (the runner decides that from Discord's
// own fields), makes a check: sent on the guild's meta topic, whose sender
// the group authenticates, and kept only by the owner's device and only from
// the bridge in force. The owner confirms it with one tap, or has it confirm
// itself. The evidence is hand evidence with basis "bot": the owner's word
// that the mirror checked, never "verified".

const (
	basisBot = "bot"
	// linkCheckRepublish: how often the bridge sends its checks again while
	// their claims are pending, for an owner who was away.
	linkCheckRepublish = time.Hour
	maxLinkCheckBytes  = 2 << 10
	maxHeldLinkChecks  = maxLinkPendingPerGuild
)

// LinkCheck is the bridge's check of one claim's code.
type LinkCheck struct {
	V      int    `json:"v"`
	Guild  string `json:"guild"`
	Net    string `json:"net"`
	Claim  string `json:"claim"`
	Key    []byte `json:"key"`
	Author int    `json:"author"`
	Pid    string `json:"pid"`
	// Post is "<server>/<channel>/<message>" on Discord.
	Post string `json:"post"`
	At   int64  `json:"at"`
}

func validLinkCheck(c LinkCheck, guildID string) bool {
	return c.V == linkVersion && c.Guild == guildID && bridgeNets[c.Net] && hex32Re.MatchString(c.Claim) &&
		len(c.Key) == 32 && c.Author >= 0 && pidRe.MatchString(c.Pid) && linkPostRe.MatchString(c.Post) && c.At > 0
}

// pidOfAuthor is the persona the table maps an author to, if exactly one.
func (v linkView) pidOfAuthor(author int) string {
	found := ""
	for pid, ix := range v.Personas {
		if ix == author {
			if found != "" {
				return ""
			}
			found = pid
		}
	}
	return found
}

// LinkCodeInput is one mirrored message as the runner saw it, for the code
// watch: the persona of its author, where it is on Discord, and its text.
// The runner passes only messages Discord itself says a person wrote: no
// webhook, no bot, no system author, no application, not an edit.
type LinkCodeInput struct {
	Net  string
	Pid  string
	Post string
	Text string
}

// MirrorLinkCodes is the bridge's code watch: each code in the message that
// names a pending claim on an author the table maps to this very persona
// makes a check. Returns how many checks it sent.
func (s *Service) MirrorLinkCodes(guildID string, in LinkCodeInput) int {
	codes := extractLinkCodes(in.Text)
	if len(codes) == 0 || !pidRe.MatchString(in.Pid) || !linkPostRe.MatchString(in.Post) {
		return 0
	}
	pol := s.bridgePolicy(guildID, in.Net)
	if pol == nil || !bytes.Equal(pol.Bridge, s.PublicKey()) {
		return 0
	}
	want := map[string]bool{}
	for _, c := range codes {
		want[c] = true
	}
	v := s.guildLinkView(guildID)
	sent := 0
	for _, p := range s.pendingClaims(guildID) {
		c := p.Claim
		if !want[c.code()] || c.Chronicle != v.Chronicle || v.pidOfAuthor(c.Author) != in.Pid {
			continue
		}
		chk := LinkCheck{V: linkVersion, Guild: guildID, Net: in.Net, Claim: c.ID, Key: c.Key, Author: c.Author,
			Pid: in.Pid, Post: in.Post, At: time.Now().Unix()}
		raw, err := json.Marshal(chk)
		if err != nil {
			continue
		}
		s.keepSentCheck(guildID, chk.Claim, raw)
		s.sendLinkCheck(guildID, raw)
		sent++
	}
	return sent
}

func (s *Service) sendLinkCheck(guildID string, raw []byte) {
	s.mu.RLock()
	g, tracked := s.guilds[guildID]
	s.mu.RUnlock()
	if tracked {
		s.publishMeta(g.GroupID, guildMeta{Type: "link_check", LinkCheck: raw})
	}
}

// The bridge keeps what it sent, to send again while the claim is pending.
func sentChecksKey(guildID string) string { return "mirror.linkchecks." + guildID }

func (s *Service) sentChecks(guildID string) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	if v, err := s.store.GetSetting(sentChecksKey(guildID)); err == nil && v != "" {
		_ = json.Unmarshal([]byte(v), &out)
	}
	return out
}

func (s *Service) keepSentCheck(guildID, claimID string, raw []byte) {
	all := s.sentChecks(guildID)
	if len(all) >= maxHeldLinkChecks {
		return
	}
	all[claimID] = raw
	if b, err := json.Marshal(all); err == nil {
		_ = s.store.SetSetting(sentChecksKey(guildID), string(b))
	}
}

// RepublishLinkChecks sends the bridge's checks again for claims still
// pending, and forgets the rest.
func (s *Service) RepublishLinkChecks(guildID string) {
	all := s.sentChecks(guildID)
	if len(all) == 0 {
		return
	}
	pending := map[string]bool{}
	for _, p := range s.pendingClaims(guildID) {
		pending[p.Claim.ID] = true
	}
	for id, raw := range all {
		if !pending[id] {
			delete(all, id)
			continue
		}
		s.sendLinkCheck(guildID, raw)
	}
	if b, err := json.Marshal(all); err == nil {
		_ = s.store.SetSetting(sentChecksKey(guildID), string(b))
	}
}

// ---- on the owner's device ----

func heldCheckKey(guildID, claimID string) string {
	return "chronlink_check/" + guildID + "/" + claimID
}
func autoCheckKey(guildID string) string { return "chronlink_autocheck/" + guildID }

// applyLinkCheckMeta keeps a check on the owner's device: from the bridge in
// force only (the group authenticates actor), for a claim pending here, on
// an author the owner's own table maps to the persona the check names.
func (s *Service) applyLinkCheckMeta(guildID, actor string, m guildMeta) {
	if len(m.LinkCheck) == 0 || len(m.LinkCheck) > maxLinkCheckBytes || s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return
	}
	var chk LinkCheck
	if json.Unmarshal(m.LinkCheck, &chk) != nil || !validLinkCheck(chk, guildID) {
		return
	}
	pol := s.bridgePolicy(guildID, chk.Net)
	if pol == nil || fingerprintOfKey(pol.Bridge) != actor {
		return
	}
	c := findPending(s.pendingClaims(guildID), identity.FingerprintOf(chk.Key), chk.Claim)
	if c == nil || c.Claim.Author != chk.Author {
		return
	}
	v := s.guildLinkView(guildID)
	if c.Claim.Chronicle != v.Chronicle || v.pidOfAuthor(chk.Author) != chk.Pid {
		return
	}
	if _, held := s.heldCheck(guildID, chk.Claim); held {
		return
	}
	held, err := json.Marshal(heldLinkCheck{By: actor, Check: m.LinkCheck})
	if err != nil {
		return
	}
	if err := s.store.SetSetting(heldCheckKey(guildID, chk.Claim), string(held)); err != nil {
		return
	}
	if s.MirrorAutoConfirm(guildID) {
		if err := s.ChronicleLinkConfirm(guildID, identity.FingerprintOf(chk.Key), chk.Claim, basisBot, "", ""); err != nil {
			log.Printf("link check: auto-confirm: %v", err)
		}
	}
	s.emitGuildUpdate()
}

// heldLinkCheck is a check as the owner's device keeps it: with the account
// that sent it, which the group authenticated.
type heldLinkCheck struct {
	By    string          `json:"by"`
	Check json.RawMessage `json:"check"`
}

// heldCheck is the check the owner's device holds for a claim, if it still
// stands: sent by the bridge in force now, and the author still mapped to
// the persona it names. A check a former bridge sent stands for nothing.
func (s *Service) heldCheck(guildID, claimID string) (LinkCheck, bool) {
	raw, err := s.store.GetSetting(heldCheckKey(guildID, claimID))
	if err != nil || raw == "" {
		return LinkCheck{}, false
	}
	var h heldLinkCheck
	var chk LinkCheck
	if json.Unmarshal([]byte(raw), &h) != nil || h.By == "" || json.Unmarshal(h.Check, &chk) != nil ||
		!validLinkCheck(chk, guildID) || chk.Claim != claimID {
		return LinkCheck{}, false
	}
	pol := s.bridgePolicy(guildID, chk.Net)
	if pol == nil || fingerprintOfKey(pol.Bridge) != h.By || s.guildLinkView(guildID).pidOfAuthor(chk.Author) != chk.Pid {
		return LinkCheck{}, false
	}
	return chk, true
}

// MirrorAutoConfirm reports the owner's choice to confirm what the mirror
// checked without asking.
func (s *Service) MirrorAutoConfirm(guildID string) bool {
	v, _ := s.store.GetSetting(autoCheckKey(guildID))
	return v == "1"
}

// SetMirrorAutoConfirm is the owner's switch, off by default.
func (s *Service) SetMirrorAutoConfirm(guildID string, on bool) error {
	if err := s.requireOwner(guildID); err != nil {
		return err
	}
	v := ""
	if on {
		v = "1"
	}
	if err := s.store.SetSetting(autoCheckKey(guildID), v); err != nil {
		return err
	}
	if on {
		for _, p := range s.pendingClaims(guildID) {
			if _, ok := s.heldCheck(guildID, p.Claim.ID); ok {
				_ = s.ChronicleLinkConfirm(guildID, identity.FingerprintOf(p.Claim.Key), p.Claim.ID, basisBot, "", "")
			}
		}
	}
	return nil
}

// LinkCheckView is what the queue shows of a check.
type LinkCheckView struct {
	At   int64  `json:"at"`
	Post string `json:"post"`
}

// checkFor is the queue's view of a claim's check.
func (s *Service) checkFor(guildID, claimID string) *LinkCheckView {
	chk, ok := s.heldCheck(guildID, claimID)
	if !ok {
		return nil
	}
	return &LinkCheckView{At: chk.At, Post: chk.Post}
}

// botEvidencePost is the post a "bot" confirmation records: the held check's.
func (s *Service) botEvidencePost(guildID string, c linkClaim) (string, error) {
	chk, ok := s.heldCheck(guildID, c.ID)
	if !ok || !bytes.Equal(chk.Key, c.Key) || chk.Author != c.Author {
		return "", fmt.Errorf("app: the mirror has not checked this claim")
	}
	return chk.Post, nil
}
