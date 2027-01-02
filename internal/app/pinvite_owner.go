package app

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
)

// The owner's side of personal invites (PERSONAL-INVITES 6.1): plan, mint,
// status, revoke, re-issue, and the events Binary hands back. The registry
// lives on the device that mints, which is the invite host.

// InvitePlanRow is one archived author in the plan.
type InvitePlanRow struct {
	Author      int    `json:"author"`
	DiscordUser string `json:"discordUser"`
	DiscordName string `json:"discordName"`
	Display     string `json:"display"`
	Messages    int64  `json:"messages"`
	First       int64  `json:"first"`
	// Skip says why the author is left out ("" when invited).
	Skip string `json:"skip,omitempty"`
	// Twin names another author with the same name and portrait: a consent
	// cannot tell the two apart, so the owner should separate them at import.
	Twin string `json:"twin,omitempty"`
}

// InvitesPlan lists every archived author with what the author map knows,
// marking those an invite would not go to: bots, authors without a Discord
// id, those under minMessages, and those in exclude (Discord user ids or
// names).
func (s *Service) InvitesPlan(guildID string, minMessages int64, exclude map[string]bool) ([]InvitePlanRow, error) {
	if err := s.requireOwner(guildID); err != nil {
		return nil, err
	}
	m, _, ok := s.guildChronicle(guildID)
	if !ok {
		return nil, errors.New("app: this guild has no archive")
	}
	amap, _ := s.loadAuthorMap(guildID)
	if amap == nil || amap.DiscordServer == "" {
		return nil, errors.New("app: locate the export first; invites need the author map and the Discord server id")
	}
	seen := map[string]int{}
	out := []InvitePlanRow{}
	for i, a := range m.Authors {
		e, ok := amap.author(i)
		if !ok {
			continue
		}
		r := InvitePlanRow{Author: i, DiscordUser: e.discordID(), DiscordName: e.Name, Display: e.Display, Messages: e.Messages, First: e.First}
		if r.Display == "" {
			r.Display = a.Name
		}
		ph := portraitHash(a.Avatar)
		twinKey := a.Name + "|" + hex.EncodeToString(ph[:])
		if j, dup := seen[twinKey]; dup {
			r.Twin = m.Authors[j].Name
			if out[j].Twin == "" {
				out[j].Twin = a.Name
			}
		} else {
			seen[twinKey] = len(out)
		}
		switch {
		case e.Bot:
			r.Skip = "bot"
		case r.DiscordUser == "":
			r.Skip = "no Discord id in the export"
		case exclude[r.DiscordUser] || exclude[strings.ToLower(e.Name)]:
			r.Skip = "excluded"
		case e.Messages < minMessages:
			r.Skip = fmt.Sprintf("fewer than %d messages", minMessages)
		}
		out = append(out, r)
	}
	return out, nil
}

// InviteMintSpec is one person to mint for: the Discord user, and the
// Discord roles Binary read for them, shown as text (4.5).
type InviteMintSpec struct {
	DiscordUser string     `json:"discordUser"`
	Roles       []linkRole `json:"roles,omitempty"`
	Delivery    string     `json:"delivery,omitempty"`
	// NoRoles: see pinvRow.NoRoles. Never set from outside the core.
	NoRoles bool `json:"-"`
}

// InviteOutboxLine is one line of the outbox handed to Binary. It is the
// only place an invite's secret exists on the owner's machine.
type InviteOutboxLine struct {
	IID         string `json:"iid"`
	DiscordUser string `json:"discordUser"`
	Display     string `json:"display"`
	Messages    int64  `json:"messages"`
	Since       string `json:"since,omitempty"`
	Expires     string `json:"expires"`
	URL         string `json:"url"`
	// expiresAt is Expires in Unix seconds, for InviteHandLine. Not in the
	// outbox: Binary reads the date.
	expiresAt int64
}

// InvitesMint mints one invite per spec. A person who already holds a live
// invite, or a link from one, is refused: that is a re-issue.
func (s *Service) InvitesMint(guildID string, specs []InviteMintSpec, life time.Duration, linkBase string) ([]InviteOutboxLine, error) {
	if err := s.requireOwner(guildID); err != nil {
		return nil, err
	}
	s.purgeInvites(guildID)
	out := []InviteOutboxLine{}
	for _, sp := range specs {
		line, err := s.mintOne(guildID, sp, life, linkBase, "")
		if err != nil {
			return out, fmt.Errorf("%s: %w", sp.DiscordUser, err)
		}
		out = append(out, line)
	}
	return out, nil
}

func pinvLife(life time.Duration) (time.Duration, error) {
	if life == 0 {
		return pinvDefaultLife, nil
	}
	if life < pinvMinLife || life > pinvMaxLife {
		return 0, fmt.Errorf("app: an invite lasts between an hour and 90 days")
	}
	return life, nil
}

func (s *Service) mintOne(guildID string, sp InviteMintSpec, life time.Duration, linkBase, supersedes string) (InviteOutboxLine, error) {
	// An invite is redeemed into the register, which must name the Discord
	// server and the name: minting is the owner's act that adopts a map the
	// core found (chronlink_autolocate.go).
	if err := s.adoptFoundMap(guildID, false); err != nil {
		return InviteOutboxLine{}, err
	}
	life, err := pinvLife(life)
	if err != nil {
		return InviteOutboxLine{}, err
	}
	if !discordIDRe.MatchString(sp.DiscordUser) {
		return InviteOutboxLine{}, errors.New("app: not a Discord user id")
	}
	if len(sp.Roles) > maxLinkRoles {
		return InviteOutboxLine{}, fmt.Errorf("app: at most %d roles", maxLinkRoles)
	}
	for _, r := range sp.Roles {
		if len(r.Name) > maxLinkRoleBytes || (r.Color != "" && !roleColorRe.MatchString(r.Color)) {
			return InviteOutboxLine{}, errors.New("app: a role name is over 64 bytes or its colour is not #rrggbb")
		}
	}
	amap, _ := s.loadAuthorMap(guildID)
	if amap == nil || amap.DiscordServer == "" {
		return InviteOutboxLine{}, errors.New("app: locate the export first")
	}
	key := "id:" + sp.DiscordUser
	ix, entry, ok := amap.byKey(key)
	if !ok {
		return InviteOutboxLine{}, errors.New("app: no archived author has that Discord id")
	}
	// The register: no invite for a retired or offered name (MIGRATION-
	// DISCORD 2.18). A held one is the owner's to hand out.
	if v := s.guildLinkView(guildID); s.custodyRefusesInvite(v, ix) {
		return InviteOutboxLine{}, errClaimHeld
	}
	if entry.Bot {
		return InviteOutboxLine{}, errors.New("app: that author is a bot")
	}
	name, err := cleanDiscordName(entry.Name)
	if err != nil {
		return InviteOutboxLine{}, err
	}
	now := time.Now()
	// The invites a re-issue supersedes are the chain it replaces, all of
	// it: an earlier link in the chain still standing does not make this a
	// second invite for the person (review 28 M1).
	chain := s.supersededIIDs(pinvRow{Supersedes: supersedes})
	for _, r := range s.pinvRows(guildID) {
		if r.DiscordUser != sp.DiscordUser || chain[r.IID] {
			continue
		}
		if (r.State == pinvIssued && !r.dead() && !r.expired(now.Unix())) || (r.State == pinvRedeemed && !r.dead()) {
			return InviteOutboxLine{}, errors.New("app: that person already has an invite; re-issue it instead")
		}
	}
	ic, err := s.pinvGuildInvite(guildID)
	if err != nil {
		return InviteOutboxLine{}, err
	}
	if ic.OwnerID != s.pinvHost().String() {
		return InviteOutboxLine{}, errors.New("app: this device is not the one that would host the invite")
	}
	seed, err := randomSeed()
	if err != nil {
		return InviteOutboxLine{}, err
	}
	keys, err := derivePinvKeys(seed)
	if err != nil {
		return InviteOutboxLine{}, err
	}
	iid := hex.EncodeToString(keys.iid[:])
	expires := now.Add(life).Unix()
	row := pinvRow{
		IID: iid, IPK: append([]byte(nil), keys.ipk...), Guild: guildID, Host: ic.OwnerID,
		DiscordServer: amap.DiscordServer, DiscordUser: sp.DiscordUser, DiscordName: name, Display: entry.Display,
		AuthorKey: key, Roles: sp.Roles, MintedAt: now.Unix(), ExpiresAt: expires, State: pinvIssued,
		Supersedes: supersedes, Delivery: sp.Delivery, NoRoles: sp.NoRoles,
	}
	if supersedes != "" {
		prev, _, ok := s.pinvLoad(supersedes)
		if !ok {
			// Whether the link it replaces brought roles is not known: no
			// re-issue that could bring roles a name was given without.
			return InviteOutboxLine{}, errors.New("app: the invite this replaces could not be read")
		}
		if prev.NoRoles {
			row.NoRoles, row.Roles = true, nil
		}
	}
	if row.NoRoles {
		row.Roles = nil
	}
	plain, err := json.Marshal(row)
	if err != nil {
		return InviteOutboxLine{}, err
	}
	added, err := s.store.AddPInvite(iid, guildID, plain)
	if err != nil || !added {
		return InviteOutboxLine{}, fmt.Errorf("app: the invite could not be stored: %v", err)
	}
	if linkBase == "" {
		linkBase = PersonalLinkBase
	}
	display := entry.Display
	if display == "" {
		display = name
	}
	line := InviteOutboxLine{
		IID: iid, DiscordUser: sp.DiscordUser, Display: display, Messages: entry.Messages,
		Expires: time.Unix(expires, 0).UTC().Format("2006-01-02"), expiresAt: expires,
		URL: personalLink(linkBase, encodePersonalCode(personalCode{Invite: ic, Seed: seed, Expires: expires})),
	}
	if entry.First > 0 {
		line.Since = time.Unix(entry.First, 0).UTC().Format("January 2006")
	}
	return line, nil
}

// InviteStatusView is one invite in the owner's status.
type InviteStatusView struct {
	IID          string `json:"iid"`
	DiscordUser  string `json:"discordUser"`
	DiscordName  string `json:"discordName"`
	Display      string `json:"display,omitempty"`
	Status       string `json:"status"`
	Minted       int64  `json:"minted"`
	Expires      int64  `json:"expires"`
	Sent         int64  `json:"sent,omitempty"`
	Delivery     string `json:"delivery,omitempty"`
	Redeemed     int64  `json:"redeemed,omitempty"`
	Member       string `json:"member,omitempty"`
	KeyHash      string `json:"key,omitempty"`
	Device       string `json:"device,omitempty"`
	Mode         string `json:"mode,omitempty"`
	SeatedBefore bool   `json:"seatedBefore,omitempty"`
	Persona      string `json:"persona,omitempty"`
	ConfirmedBy  string `json:"confirmedBy,omitempty"`
	UnlinkedBy   string `json:"unlinkedBy,omitempty"`
	Removed      bool   `json:"removed,omitempty"`
	Supersedes   string `json:"supersedes,omitempty"`
	SupersededBy string `json:"supersededBy,omitempty"`
	// Contested: someone else also held the link and tried it after it was
	// spent.
	Contested int `json:"contested,omitempty"`
	// Conflict: the persona is shown unlinked because two keys hold it.
	Conflict bool   `json:"conflict,omitempty"`
	Note     string `json:"note,omitempty"`
}

func pinvStatus(r pinvRow, now int64) string {
	switch {
	case r.Dead:
		return "dead"
	case r.State == pinvRevoked && r.Declined > 0:
		return "declined"
	case r.State == pinvRevoked:
		return "revoked"
	case r.State == pinvIssued && r.expired(now):
		return "expired"
	case r.State == pinvIssued && r.Undelivered != "":
		return "not deliverable"
	case r.State == pinvIssued && r.Sent > 0:
		return "sent"
	case r.State == pinvIssued:
		return "minted"
	case r.Confirm == pinvDisputed:
		return "disputed"
	case r.Unlinked > 0:
		return "unlinked"
	case len(r.Accepted) > 0 && r.Confirm == pinvConfirmed:
		return "confirmed"
	case len(r.Accepted) > 0:
		return "linked"
	}
	return "joined"
}

func (s *Service) statusOf(r pinvRow, v linkView, now int64) InviteStatusView {
	st := InviteStatusView{
		IID: r.IID, DiscordUser: r.DiscordUser, DiscordName: r.DiscordName, Display: r.Display, Status: pinvStatus(r, now),
		Minted: r.MintedAt, Expires: r.ExpiresAt, Sent: r.Sent, Delivery: r.Delivery, Redeemed: r.RedeemedAt,
		Device: r.Device, Mode: r.Mode, SeatedBefore: r.SeatedBefore, Persona: r.AuthorName, ConfirmedBy: r.ConfirmedBy,
		UnlinkedBy: r.UnlinkedBy, Removed: r.Removed, Supersedes: r.Supersedes, SupersededBy: r.SupersededBy,
		Contested: r.Contested, Note: r.Undelivered,
	}
	if len(r.RedeemedBy) == 32 {
		st.Member, st.KeyHash = identity.FingerprintOf(r.RedeemedBy), pinvKeyHash(r.RedeemedBy)
	}
	if len(r.Accepted) > 0 && r.Unlinked == 0 && v.Conflicts[r.Author] {
		st.Conflict = true
	}
	return st
}

// InvitesStatus is every invite of the guild, newest first.
func (s *Service) InvitesStatus(guildID string) ([]InviteStatusView, error) {
	if err := s.requireOwner(guildID); err != nil {
		return nil, err
	}
	s.purgeInvites(guildID)
	v := s.guildLinkView(guildID)
	now := time.Now().Unix()
	rows := s.pinvRows(guildID)
	sort.Slice(rows, func(i, j int) bool { return rows[i].MintedAt > rows[j].MintedAt })
	out := make([]InviteStatusView, 0, len(rows))
	for _, r := range rows {
		out = append(out, s.statusOf(r, v, now))
	}
	return out, nil
}

// purgeInvites forgets expired invites that were never redeemed, a month
// after they expired. Redeemed, revoked, unlinked and dead rows stay.
func (s *Service) purgeInvites(guildID string) {
	now := time.Now()
	rows, _ := s.store.PInvites(guildID)
	for _, sr := range rows {
		var r pinvRow
		if json.Unmarshal(sr.Plain, &r) != nil {
			continue
		}
		if r.State == pinvIssued && !r.Dead && r.SupersededBy == "" && now.Unix() >= r.ExpiresAt+int64(pinvPurgeAfter/time.Second) {
			unlock := s.pinv.lock(r.IID)
			_, _ = s.store.DeletePInvite(r.IID, sr.Rev)
			unlock()
		}
	}
}

// findInvite resolves "<iid>" or "<discord user id>" to the row it means:
// for a person, their newest invite.
func (s *Service) findInvite(guildID, ref string) (pinvRow, error) {
	ref = strings.TrimSpace(ref)
	if hex32Re.MatchString(ref) {
		r, _, ok := s.pinvLoad(ref)
		if !ok || r.Guild != guildID {
			return pinvRow{}, errors.New("app: no such invite")
		}
		return r, nil
	}
	var best *pinvRow
	for _, r := range s.pinvRows(guildID) {
		if r.DiscordUser != ref {
			continue
		}
		// The newest is the one nothing supersedes; among several (which a
		// re-issue never makes), the latest minted.
		newer := best == nil ||
			(r.SupersededBy == "") != (best.SupersededBy == "") && r.SupersededBy == "" ||
			(r.SupersededBy == "") == (best.SupersededBy == "") && (r.MintedAt > best.MintedAt || (r.MintedAt == best.MintedAt && r.IID > best.IID))
		if newer {
			c := r
			best = &c
		}
	}
	if best == nil {
		return pinvRow{}, errors.New("app: no invite for that Discord user")
	}
	return *best, nil
}

// InvitesRevoke cancels an invite that is still out, or unlinks one that was
// redeemed: the owner's unlink, which needs nobody's signature (2.6, 2.12,
// 8.3 rule 8). remove also puts the account out of the guild, which is his
// choice to make.
func (s *Service) InvitesRevoke(guildID, ref string, remove bool) (InviteStatusView, error) {
	if err := s.requireOwner(guildID); err != nil {
		return InviteStatusView{}, err
	}
	r, err := s.findInvite(guildID, ref)
	if err != nil {
		return InviteStatusView{}, err
	}
	now := time.Now().Unix()
	row, err := s.pinvUpdate(r.IID, func(r *pinvRow) error {
		switch {
		case r.State == pinvIssued && !r.Dead:
			r.State = pinvRevoked
		case r.State == pinvRedeemed && r.Unlinked == 0:
			r.Unlinked, r.UnlinkedBy = now, "owner"
		case r.State == pinvRedeemed:
			// Unlinked already, by anyone: what is left is the removal,
			// if he asks for it, and finishing whatever did not happen.
		default:
			return errors.New("app: that invite is already cancelled")
		}
		if remove && r.State == pinvRedeemed {
			r.RemoveWanted = true
		}
		return nil
	})
	if err != nil {
		return InviteStatusView{}, err
	}
	rerr := s.reconcileInvites(guildID)
	if fresh, _, ok := s.pinvLoad(row.IID); ok {
		row = fresh
	}
	return s.statusOf(row, s.guildLinkView(guildID), now), rerr
}

// InvitesReissue mints a new invite for a person, superseding their newest
// one and with it the whole chain of invites before it (2.8). The new
// invite is minted first, so a refused mint changes nothing. Then an invite
// of the chain still out is cancelled; a link from a redeemed one stands
// until the new one is redeemed and accepted, unless unlink is set ("Unlink
// and re-issue", for a link in the wrong hands), which unlinks the redeemed
// invite in the chain wherever in it that is.
func (s *Service) InvitesReissue(guildID, discordUser string, unlink bool, life time.Duration, linkBase string) (InviteOutboxLine, error) {
	if err := s.requireOwner(guildID); err != nil {
		return InviteOutboxLine{}, err
	}
	return s.reissue(guildID, discordUser, unlink, life, linkBase, "")
}

// reissue is InvitesReissue with the new invite's delivery: "hand" for a
// link the owner sends himself (13.1).
func (s *Service) reissue(guildID, discordUser string, unlink bool, life time.Duration, linkBase, delivery string) (InviteOutboxLine, error) {
	old, err := s.findInvite(guildID, discordUser)
	if err != nil {
		return InviteOutboxLine{}, err
	}
	if delivery == "" && old.Delivery == pinvDeliveryHand {
		// A link the owner handed out stays his to check when re-issued.
		delivery = pinvDeliveryHand
	}
	line, err := s.mintOne(guildID, InviteMintSpec{DiscordUser: old.DiscordUser, Roles: old.Roles, Delivery: delivery}, life, linkBase, old.IID)
	if err != nil {
		return InviteOutboxLine{}, err
	}
	_, _ = s.pinvUpdate(old.IID, func(r *pinvRow) error { r.SupersededBy = line.IID; return nil })
	now := time.Now().Unix()
	var firstErr error
	for iid := range s.supersededIIDs(pinvRow{Supersedes: old.IID}) {
		if _, err := s.pinvUpdate(iid, func(r *pinvRow) error {
			switch {
			case r.State == pinvIssued && !r.Dead:
				r.State = pinvRevoked
			case r.State == pinvRedeemed && r.Unlinked == 0 && unlink:
				r.Unlinked, r.UnlinkedBy = now, "owner"
			}
			return nil
		}); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	// A redemption that won a race with the cancel above stands; the new
	// invite supersedes it either way. The table follows the rows.
	if err := s.reconcileInvites(guildID); err != nil && firstErr == nil {
		firstErr = err
	}
	return line, firstErr
}

// InviteEvent is one line Binary writes (6.1): sent, failed, confirm,
// dispute or decline. It is a request, not a fact: it is applied only if
// the invite's row allows that step, and only for the row's own Discord
// account and, for a press, its own redeeming key.
type InviteEvent struct {
	Event       string `json:"event"`
	IID         string `json:"iid"`
	DiscordUser string `json:"discordUser"`
	Key         string `json:"key,omitempty"`
	Delivery    string `json:"delivery,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// ApplyInviteEvent applies one event and says what it did, or why not.
func (s *Service) ApplyInviteEvent(ev InviteEvent) (string, error) {
	if !hex32Re.MatchString(ev.IID) {
		return "", errors.New("app: event names no invite")
	}
	r, _, ok := s.pinvLoad(ev.IID)
	if !ok {
		return "", errors.New("app: no such invite")
	}
	if err := s.requireOwner(r.Guild); err != nil {
		return "", err
	}
	if ev.DiscordUser != r.DiscordUser {
		return "", errors.New("app: the event is for another Discord account than the invite's")
	}
	// A link the owner handed out is his alone to act on: the Discord
	// path's files name it with values that are public once the link is in
	// the table, so they may not send, decline, confirm or dispute it
	// (PERSONAL-INVITES 13.2).
	if r.Delivery == pinvDeliveryHand {
		return "", fmt.Errorf("app: %s %s refused: the owner handed this link out himself", ev.Event, ev.IID)
	}
	now := time.Now().Unix()
	refuse := func(why string) error { return fmt.Errorf("app: %s %s refused: %s", ev.Event, ev.IID, why) }
	keyOK := func(r *pinvRow) bool { return len(r.RedeemedBy) == 32 && ev.Key == pinvKeyHash(r.RedeemedBy) }
	switch ev.Event {
	case "sent":
		_, err := s.pinvUpdate(ev.IID, func(r *pinvRow) error {
			if r.State != pinvIssued || r.dead() || r.Sent > 0 || r.expired(now) {
				return refuse("only a minted invite is sent, once")
			}
			if r.Delivery == pinvDeliveryHand {
				return refuse("the owner hands this link out himself")
			}
			r.Sent = now
			switch ev.Delivery {
			case "", "dm":
				r.Delivery = "dm"
			case "command", "hand":
				r.Delivery = ev.Delivery
			default:
				return refuse("unknown delivery")
			}
			return nil
		})
		return "sent", err
	case "failed":
		_, err := s.pinvUpdate(ev.IID, func(r *pinvRow) error {
			if r.State != pinvIssued || r.Sent > 0 || r.Undelivered != "" {
				return refuse("only an unsent invite fails to send")
			}
			r.Undelivered = clampBytes(cleanLineText(ev.Reason), 200)
			if r.Undelivered == "" {
				r.Undelivered = "not deliverable"
			}
			return nil
		})
		return "not deliverable", err
	case "decline":
		_, err := s.pinvUpdate(ev.IID, func(r *pinvRow) error {
			if r.State != pinvIssued || r.dead() {
				return refuse("only an invite still out is declined")
			}
			r.State, r.Declined = pinvRevoked, now
			return nil
		})
		return "declined", err
	case "confirm":
		already := false
		_, err := s.pinvUpdate(ev.IID, func(r *pinvRow) error {
			already = r.State == pinvRedeemed && !r.dead() && r.Confirm == pinvConfirmed && keyOK(r)
			if already {
				return nil
			}
			if r.State != pinvRedeemed || r.dead() || r.Confirm != pinvUnconfirmed || !keyOK(r) {
				return refuse("only an unconfirmed redemption by the same key is confirmed")
			}
			// The key hash is public; for a link the owner handed out the
			// confirmation is his check of the code, never a file's word.
			if r.Delivery == pinvDeliveryHand {
				return refuse("the owner confirms this link by its code")
			}
			r.Confirm, r.ConfirmedBy, r.ConfirmedAt = pinvConfirmed, "discord", now
			return nil
		})
		if err != nil {
			return "", err
		}
		what := "confirmed"
		if already {
			what = "already confirmed"
		}
		return what, s.reconcileInvites(r.Guild)
	case "dispute":
		already := false
		row, err := s.pinvUpdate(ev.IID, func(r *pinvRow) error {
			already = r.State == pinvRedeemed && r.Confirm == pinvDisputed && keyOK(r)
			if already {
				return nil
			}
			if r.State != pinvRedeemed || r.Unlinked > 0 || r.Confirm == pinvDisputed || !keyOK(r) {
				return refuse("only a standing redemption by the same key is disputed")
			}
			// R2: out of the guild only if this invite first seated the
			// account and nobody had confirmed it. Anyone else is the
			// owner's to remove.
			r.RemoveWanted = !r.SeatedBefore && r.Confirm == pinvUnconfirmed
			r.Confirm, r.Unlinked, r.UnlinkedBy = pinvDisputed, now, "dispute"
			return nil
		})
		if err != nil {
			return "", err
		}
		rerr := s.reconcileInvites(row.Guild)
		what := "unlinked; the account stays (the owner decides)"
		if row.RemoveWanted {
			what = "unlinked and removed"
			if rerr != nil {
				what = "unlinked; the removal is retried on the next command or watch pass"
			}
		}
		if already {
			what = "already disputed: " + what
		}
		return what, rerr
	}
	return "", refuse("unknown event")
}

// InvitesConfirm is the owner marking a link confirmed himself, for an
// invite he delivered by hand (2.7). The card says it was by hand.
func (s *Service) InvitesConfirm(guildID, iid string) error {
	if err := s.requireOwner(guildID); err != nil {
		return err
	}
	r, err := s.findInvite(guildID, iid)
	if err != nil {
		return err
	}
	if _, err := s.pinvUpdate(r.IID, func(r *pinvRow) error {
		if r.State == pinvRedeemed && !r.dead() && r.Confirm == pinvConfirmed {
			return nil // already: what is left is the table
		}
		if r.State != pinvRedeemed || r.dead() || r.Confirm != pinvUnconfirmed {
			return errors.New("app: only a standing, unconfirmed redemption can be confirmed")
		}
		r.Confirm, r.ConfirmedBy, r.ConfirmedAt = pinvConfirmed, "owner", time.Now().Unix()
		return nil
	}); err != nil {
		return err
	}
	return s.reconcileInvites(guildID)
}

// InviteRedeemedEvent is one line for Binary (invites watch): a redemption
// it should send the confirmation message for.
type InviteRedeemedEvent struct {
	Event       string `json:"event"`
	IID         string `json:"iid"`
	DiscordUser string `json:"discordUser"`
	Key         string `json:"key"`
	SAS         string `json:"sas"`
	Device      string `json:"device"`
	Mode        string `json:"mode"`
	At          int64  `json:"at"`
}

// InvitesReconcile finishes whatever the registry says and the guild does
// not show yet (see reconcileInvites). invites watch runs it on every pass.
func (s *Service) InvitesReconcile(guildID string) error {
	if err := s.requireOwner(guildID); err != nil {
		return err
	}
	return s.reconcileInvites(guildID)
}

// InvitesRedeemedSince hands out each redemption once.
func (s *Service) InvitesRedeemedSince(guildID string) ([]InviteRedeemedEvent, error) {
	if err := s.requireOwner(guildID); err != nil {
		return nil, err
	}
	out := []InviteRedeemedEvent{}
	for _, r := range s.pinvRows(guildID) {
		// A link the owner handed out is checked by him, by the code the
		// person reads back: its code goes to nobody (13.2).
		if r.State != pinvRedeemed || r.Exported > 0 || len(r.RedeemedBy) != 32 || r.Delivery == pinvDeliveryHand {
			continue
		}
		row, err := s.pinvUpdate(r.IID, func(r *pinvRow) error {
			if r.Exported > 0 {
				return errors.New("exported")
			}
			r.Exported = time.Now().Unix()
			return nil
		})
		if err != nil {
			continue
		}
		out = append(out, InviteRedeemedEvent{
			Event: "redeemed", IID: row.IID, DiscordUser: row.DiscordUser, Key: pinvKeyHash(row.RedeemedBy),
			SAS: pinvSAS(row.IPK, row.RedeemedBy), Device: row.Device, Mode: row.Mode, At: row.RedeemedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out, nil
}

// ExportInviteRegistry is the guild's registry rows, for a backup or a move
// of the invite host to another device.
func (s *Service) ExportInviteRegistry(guildID string) ([][]byte, error) {
	if err := s.requireOwner(guildID); err != nil {
		return nil, err
	}
	rows, err := s.store.PInvites(guildID)
	if err != nil {
		return nil, err
	}
	out := make([][]byte, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Plain)
	}
	return out, nil
}

// ImportInviteRegistry takes in rows from a backup or another device (3.3,
// 4.6). Every row that was still out arrives dead and is listed for
// re-issue; redeemed, revoked and unlinked rows are kept as they were, so a
// dead invite stays dead. It returns how many arrived dead.
func (s *Service) ImportInviteRegistry(guildID string, rows [][]byte) (int, error) {
	if err := s.requireOwner(guildID); err != nil {
		return 0, err
	}
	dead := 0
	for _, raw := range rows {
		var r pinvRow
		if err := json.Unmarshal(raw, &r); err != nil || !hex32Re.MatchString(r.IID) || r.Guild != guildID ||
			len(r.IPK) != 32 || hex.EncodeToString(func() []byte { id := pinvIDOf(r.IPK); return id[:] }()) != r.IID {
			return dead, errors.New("app: not a registry row of this guild")
		}
		if r.State == pinvIssued {
			r.Dead = true
			dead++
		}
		plain, err := json.Marshal(r)
		if err != nil {
			return dead, err
		}
		if _, err := s.store.AddPInvite(r.IID, guildID, plain); err != nil {
			return dead, err
		}
	}
	return dead, nil
}

// cleanLineText is text from a file made one line of printable characters.
func cleanLineText(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			r = ' '
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// InviteRole is one Discord role for InviteMintSpec, shown as text.
func InviteRole(name, color string) linkRole { return linkRole{Name: name, Color: color} }
