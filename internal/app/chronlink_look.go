package app

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/store"
)

// A linked persona's rows are drawn with the member's live profile
// (docs/MIGRATION-DISCORD.md 2.10). Whether they are is decided by the
// reading client each time, on the three rules of linkDrawn; nothing about it
// is ever cached past the link view's own version, and the name and picture
// themselves are read from the member's profile when the row is drawn.
//
// Until 16 December 2026 the look (and, for mirrored rows, the live consent
// of DISCORD-BRIDGE 8.5) was a choice the member signed as a record of its
// own. The owner removed the choice: a confirmed link always draws the live
// profile, and the only ways out are the member's Leave and the owner's
// Unlink. This build signs no such record. It still verifies, stores and
// relays the ones older builds send (gossiped as link_look, synced as
// linkLooks), so those builds keep their behaviour among themselves, and it
// ignores every one of them for drawing.

const (
	linkLookDomain   = "concord-archive-link-look/v1"
	maxLinkLookBytes = 1024
	// One record per key and evidence, kept only while the held table
	// carries that evidence under that key (pruneLinkLooks): what an account
	// holds is bounded by its living links, which the reserve of 2.2 check 8
	// keeps under 16.
	// Twice the unlinks': each piece of evidence may hold a look and a
	// live record (chronlink_live.go).
	maxLinkLooksPerAccount = 2 * maxLinkUnlinksPerAccount
	maxLinkLooksPerGuild   = 2 * maxLinkUnlinksPerGuild
)

// linkLook is one member's choice for one piece of evidence.
type linkLook struct {
	V        int    `json:"v"`
	Guild    string `json:"guild"`
	Key      []byte `json:"key"`
	Kind     string `json:"kind"`
	Evidence string `json:"evidence"`
	Look     bool   `json:"look"`
	N        uint64 `json:"n"`
	// Live: this is the member's live consent of DISCORD-BRIDGE 8.5, not a
	// look: Look then says whether the link covers what that Discord
	// account posts through the mirror from now on. Signed under its own
	// domain, so a build that predates it reads it as a look whose
	// signature fails, and drops it.
	Live bool   `json:"live,omitempty"`
	Sig  []byte `json:"sig"`
}

// lookSigningBytes is the signed string: domain, guild id, account pubkey,
// kind, evidence id, look as one byte, n as eight bytes big-endian, each
// length-prefixed.
func lookSigningBytes(guildID string, key []byte, kind string, evidence []byte, look bool, n uint64) []byte {
	b := byte(0)
	if look {
		b = 1
	}
	var nb [8]byte
	binary.BigEndian.PutUint64(nb[:], n)
	return lpString([]byte(linkLookDomain), []byte(guildID), key, []byte(kind), evidence, []byte{b}, nb[:])
}

func (l linkLook) signingBytes() []byte {
	if l.Live {
		return liveSigningBytes(l.Guild, l.Key, l.Kind, evidenceBytes(l.Kind, l.Evidence), l.Look, l.N)
	}
	return lookSigningBytes(l.Guild, l.Key, l.Kind, evidenceBytes(l.Kind, l.Evidence), l.Look, l.N)
}

// storeKind is the kind a record is kept under: a live record beside the
// look of the same evidence, never in its place.
func (l linkLook) storeKind() string {
	if l.Live {
		return liveKindPrefix + l.Kind
	}
	return l.Kind
}

func decodeLinkLook(raw []byte) (linkLook, error) {
	var l linkLook
	if len(raw) == 0 || len(raw) > maxLinkLookBytes {
		return l, errors.New("app: look record size")
	}
	if err := json.Unmarshal(raw, &l); err != nil {
		return l, fmt.Errorf("app: look record is not readable: %w", err)
	}
	if l.V != linkVersion || !validGuildIDField(l.Guild) || len(l.Key) != 32 || len(l.Sig) != 64 ||
		l.N == 0 || l.N > math.MaxInt64 || evidenceBytes(l.Kind, l.Evidence) == nil {
		return linkLook{}, errors.New("app: look record failed validation")
	}
	if !identity.Verify(l.Key, l.signingBytes(), l.Sig) {
		return linkLook{}, errors.New("app: look record signature does not verify")
	}
	return l, nil
}

// evidenceHeld reports whether the held table carries this evidence under
// the key fpr, and that key has not withdrawn it.
func (s *Service) evidenceHeld(guildID, fpr, kind, evidence string) bool {
	v := s.guildLinkView(guildID)
	if !v.HasTable || s.store.HasLinkUnlink(guildID, fpr, kind, evidence) {
		return false
	}
	for _, e := range v.Table.Links {
		if len(e.Key) != 32 || identity.FingerprintOf(e.Key) != fpr {
			continue
		}
		for _, ev := range e.Evidence {
			if ev.Kind == kind && ev.ID == evidence {
				return true
			}
		}
	}
	return false
}

// ingestLinkLook stores a look record if it verifies under its key and names
// evidence that key holds in the current table, and it beats the one held.
func (s *Service) ingestLinkLook(guildID string, raw []byte) bool {
	l, err := decodeLinkLook(raw)
	if err != nil || l.Guild != guildID {
		return false
	}
	fpr := identity.FingerprintOf(l.Key)
	if !s.evidenceHeld(guildID, fpr, l.Kind, l.Evidence) {
		return false
	}
	ok, err := s.store.SaveLinkLook(store.LinkLookRow{GuildID: guildID, KeyFpr: fpr, Kind: l.storeKind(), Evidence: l.Evidence,
		N: l.N, Look: l.Look, Raw: raw}, maxLinkLooksPerAccount, maxLinkLooksPerGuild)
	if err != nil || !ok {
		return false
	}
	s.bumpLinkVersion()
	return true
}

// pruneLinkLooks drops the look records whose evidence the held table no
// longer carries under their key (the owner removed the link, or the member
// withdrew it). If the owner later restores the link, the member's look
// starts off again: the safe direction.
func (s *Service) pruneLinkLooks(guildID string) {
	rows, err := s.store.LinkLooks(guildID)
	if err != nil {
		return
	}
	dropped := false
	for _, r := range rows {
		if !s.evidenceHeld(guildID, r.KeyFpr, strings.TrimPrefix(r.Kind, liveKindPrefix), r.Evidence) {
			_ = s.store.DropLinkLook(guildID, r.KeyFpr, r.Kind, r.Evidence)
			dropped = true
		}
	}
	if dropped {
		s.bumpLinkVersion()
	}
}

// evidenceConfirmed: rule 2. Hand evidence is the owner's confirmation
// itself; an invite counts only once confirmed.
func evidenceConfirmed(ev linkEvidence) bool {
	switch ev.Kind {
	case evHand, evConsent:
		return ev.Confirmed > 0
	case evInvite:
		return ev.Confirmed > 0
	}
	return false
}

// linkDrawn is the one function that says whether a persona's rows,
// archived and mirrored, are drawn as the member's: their live name and
// picture, the link mark, and their profile card. Rows, search hits and pins
// all read it through the link view. Every rule must hold:
//
//  1. the entry is valid, with living evidence, and not in conflict;
//  2. the evidence is confirmed;
//  3. the account is seated in the guild now.
//
// Rule 1 carries the two signatures a link rests on: the owner's over the
// table and the member's over the claim (or the invite's acceptance) the
// entry names. Neither the look records of older builds nor the table's
// former look policy enter it.
func (s *Service) linkDrawn(guildID string, v linkView, l resolvedLink) bool {
	if !v.HasTable {
		return false
	}
	if cur, ok := v.Links[l.Author]; !ok || cur.KeyFpr != l.KeyFpr || v.Conflicts[l.Author] { // 1
		return false
	}
	if !evidenceConfirmed(l.Evidence) { // 2
		return false
	}
	return s.linkSeated(guildID, l.KeyFpr) // 3
}

// logLinkOp writes the owner's link or unlink to the moderation log as an
// audit-only op: the member in Target, the persona's name in Name.
func (s *Service) logLinkOp(guildID, kind, member, persona string) {
	s.logLinkOpPid(guildID, kind, member, persona, "")
}

// logLinkOpPid is logLinkOp with the persona's id in RoleID, a field every
// build relays, so a name's History finds its lines by id and twins keep
// theirs apart (chronlink_custody.go).
func (s *Service) logLinkOpPid(guildID, kind, member, persona, pid string) {
	if member == "" || persona == "" {
		return
	}
	if !pidRe.MatchString(pid) {
		pid = ""
	}
	_ = s.issueGovOp(guildID, govOp{Type: kind, Target: member, Name: persona, RoleID: pid})
}
