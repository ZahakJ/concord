package app

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/store"
)

// Show my current look on my old messages (docs/MIGRATION-DISCORD.md 2.10).
//
// The member's choice is a record of its own, signed by the account key and
// kept per key and evidence: the highest n wins, and on equal n false wins.
// Whether a row is drawn with the current look is decided by the reading
// client each time, on the five rules of lookDrawn; nothing about it is ever
// cached past the link view's own version.

const (
	linkLookDomain   = "concord-archive-link-look/v1"
	maxLinkLookBytes = 1024
	// One record per key and evidence. An account holds evidence only for
	// links it made, and those are bounded by the reserve of 2.2 check 8.
	maxLinkLooksPerAccount = maxLinkUnlinksPerAccount
	maxLinkLooksPerGuild   = maxLinkUnlinksPerGuild
	// The table's look policy: "archive" makes every client draw archive
	// names. It is the only value the owner's client writes; any value at
	// all reads as archive (linkTable.lookArchive), so no value turns the
	// look on for anyone.
	lookPolicyArchive = "archive"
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
	Sig      []byte `json:"sig"`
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
	return lookSigningBytes(l.Guild, l.Key, l.Kind, evidenceBytes(l.Kind, l.Evidence), l.Look, l.N)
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
		l.N == 0 || evidenceBytes(l.Kind, l.Evidence) == nil {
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
	ok, err := s.store.SaveLinkLook(store.LinkLookRow{GuildID: guildID, KeyFpr: fpr, Kind: l.Kind, Evidence: l.Evidence,
		N: l.N, Look: l.Look, Raw: raw}, maxLinkLooksPerAccount, maxLinkLooksPerGuild)
	if err != nil || !ok {
		return false
	}
	s.bumpLinkVersion()
	return true
}

// lookIndex is the guild's look records by "fpr|kind|evidence".
type lookIndex map[string]bool

func (s *Service) guildLooks(guildID string) lookIndex {
	rows, err := s.store.LinkLooks(guildID)
	if err != nil || len(rows) == 0 {
		return nil
	}
	out := make(lookIndex, len(rows))
	for _, r := range rows {
		out[r.KeyFpr+"|"+r.Kind+"|"+r.Evidence] = r.Look
	}
	return out
}

// evidenceConfirmed: rule 2. Hand evidence is the owner's confirmation
// itself; an invite counts only once confirmed.
func evidenceConfirmed(ev linkEvidence) bool {
	switch ev.Kind {
	case evHand:
		return ev.Confirmed > 0
	case evInvite:
		return ev.Confirmed > 0
	}
	return false
}

// lookDrawn is the one function that says whether a persona's archived rows
// are drawn with its member's current look. Rows, search hits and pins all
// read it through the link view. Every rule must hold:
//
//  1. the entry is valid, with living evidence, and not in conflict;
//  2. the evidence is confirmed;
//  3. the highest look record for that key and evidence says true;
//  4. the account is seated in the guild now;
//  5. the table does not carry a look policy.
func (s *Service) lookDrawn(guildID string, v linkView, l resolvedLink, looks lookIndex) bool {
	if !v.HasTable || v.Table.lookArchive() { // 5
		return false
	}
	if cur, ok := v.Links[l.Author]; !ok || cur.KeyFpr != l.KeyFpr || v.Conflicts[l.Author] { // 1
		return false
	}
	if !evidenceConfirmed(l.Evidence) { // 2
		return false
	}
	if !looks[l.KeyFpr+"|"+l.Evidence.Kind+"|"+l.Evidence.ID] { // 3
		return false
	}
	return s.linkSeated(guildID, l.KeyFpr) // 4
}

// ChronicleLinkSetLook records the viewer's choice for a persona linked to
// them. Only the linked member can make it: the record is signed by their key
// and names evidence the table holds under that key, and every client checks
// both. Turning it on is refused while the owner has turned it off for the
// guild; turning it off never is.
func (s *Service) ChronicleLinkSetLook(guildID string, author int, on bool) error {
	if err := s.mintBarred(guildID); err != nil {
		return err
	}
	v := s.guildLinkView(guildID)
	l, ok := v.Links[author]
	if !ok {
		return fmt.Errorf("app: that archived author has no link")
	}
	self := s.id.Fingerprint()
	if l.KeyFpr != self {
		return fmt.Errorf("app: only the member linked to this persona can choose how it is shown")
	}
	if on && v.Table.lookArchive() {
		return fmt.Errorf("app: the guild's owner has set archived messages to keep the archive's names")
	}
	n := uint64(1)
	if cur, ok := s.store.LinkLook(guildID, self, l.Evidence.Kind, l.Evidence.ID); ok {
		n = cur.N + 1
	}
	rec := linkLook{V: linkVersion, Guild: guildID, Key: s.id.PublicKey(), Kind: l.Evidence.Kind, Evidence: l.Evidence.ID, Look: on, N: n}
	rec.Sig = s.id.Sign(rec.signingBytes())
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if !s.ingestLinkLook(guildID, raw) {
		return fmt.Errorf("app: the choice could not be stored")
	}
	s.publishLinkRecord(guildID, "link_look", raw)
	s.emitGuildUpdate()
	return nil
}

// ChronicleLinkLookPolicy is the owner's guild-wide switch. archiveOnly makes
// every client draw archive names whatever members chose; false leaves the
// choice to each member. It can turn the look off for everyone and on for no
// one.
func (s *Service) ChronicleLinkLookPolicy(guildID string, archiveOnly bool) error {
	if err := s.requireOwner(guildID); err != nil {
		return err
	}
	return s.publishNextTable(guildID, func(t *linkTable, _ chronicleManifest) error {
		if archiveOnly {
			t.Look = lookPolicyArchive
		} else {
			t.Look = ""
		}
		return nil
	})
}

// logLinkOp writes the owner's link or unlink to the moderation log as an
// audit-only op: the member in Target, the persona's name in Name.
func (s *Service) logLinkOp(guildID, kind, member, persona string) {
	if member == "" || persona == "" {
		return
	}
	_ = s.issueGovOp(guildID, govOp{Type: kind, Target: member, Name: persona})
}
