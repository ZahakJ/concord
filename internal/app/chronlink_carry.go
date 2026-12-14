package app

import (
	"encoding/hex"
	"fmt"

	"github.com/ZahakJ/concord/internal/identity"
)

// Importing the same export again mints a new archive: its id is the hash of
// its signed manifest, and the pages under it changed. The links members and
// the owner made against the old archive are carried to the new one here,
// and only where that is honest.
//
// A member's acceptance signs (guild, persona name, portrait hash, claim id,
// key, Discord name, time). It does not sign the archive id or the author's
// index. So an entry stays valid, with the member's own signature, wherever
// the new archive has an author of exactly the same name and portrait bytes:
// only the index moves, and the index is under the owner's table signature,
// which the owner gives again for the new archive. Nothing the member signed
// is changed or re-signed. An entry whose persona's name or portrait changed
// between the two exports cannot be carried: its signature would not verify,
// and the member is asked to claim again. A persona whose name and portrait
// match two authors of the new archive is carried only if the export's
// Discord ids tell them apart.

// LinkCarry is what carrying the links to a new archive did.
type LinkCarry struct {
	Carried int `json:"carried"`
	// Dropped is the entries that could not be carried: the persona's name or
	// portrait is not in the new archive exactly once, or no acceptance in
	// the entry verifies against it.
	Dropped int `json:"dropped"`
}

type personaKey struct {
	name     string
	portrait [32]byte
}

// carryLinksOver re-issues the owner's link table, made for the archive
// prevID (manifest prev, author map prevMap, which may be nil), for the
// guild's current archive. It does nothing unless this device's account
// signed the held table and the table names prevID.
func (s *Service) carryLinksOver(guildID, prevID string, prev chronicleManifest, prevMap *authorMap) (LinkCarry, error) {
	var res LinkCarry
	if err := s.requireOwner(guildID); err != nil {
		return res, err
	}
	row, had, err := s.store.LinkTable(guildID)
	if err != nil || !had {
		return res, err
	}
	cur, err := decodeLinkTable(row.Raw)
	if err != nil || cur.Guild != guildID || cur.Chronicle != prevID || cur.Signer != s.id.Fingerprint() {
		return res, nil
	}
	m, newID, ok := s.guildChronicle(guildID)
	if !ok || newID == prevID {
		return res, nil
	}
	newMap, _ := s.loadAuthorMap(guildID)
	byPersona := map[personaKey][]int{}
	for i, a := range m.Authors {
		k := personaKey{a.Name, portraitHash(a.Avatar)}
		byPersona[k] = append(byPersona[k], i)
	}
	unlinked := s.unlinkedSet(guildID)
	var carried []linkEntry
	for _, e := range cur.Links {
		if !entryShapeOK(e, len(prev.Authors)) {
			res.Dropped++
			continue
		}
		a := prev.Authors[e.Author]
		idx, ok := carryIndex(byPersona[personaKey{a.Name, portraitHash(a.Avatar)}], e.Author, prevMap, newMap)
		if !ok {
			res.Dropped++
			continue
		}
		next := e
		next.Author = idx
		if !entryVerifiesFor(guildID, next, m, cur.SignerKey, unlinked) {
			res.Dropped++
			continue
		}
		carried = append(carried, next)
	}
	if len(carried) == 0 && res.Dropped == 0 {
		return res, nil
	}
	err = s.publishNextTable(guildID, func(t *linkTable, nm chronicleManifest) error {
		if t.Chronicle != newID {
			return fmt.Errorf("app: the archive changed while its links were carried")
		}
		if t.DiscordServer == "" {
			t.DiscordServer = cur.DiscordServer
		}
		t.Links = append(t.Links[:0], carried...)
		return nil
	})
	if err != nil {
		return LinkCarry{}, err
	}
	res.Carried = len(carried)
	return res, nil
}

// carryIndex is the new archive's index for the old author old, among cands
// (the new authors with the same name and portrait): the only one, or the
// one the two author maps give the same Discord id.
func carryIndex(cands []int, old int, prevMap, newMap *authorMap) (int, bool) {
	switch len(cands) {
	case 0:
		return 0, false
	case 1:
		return cands[0], true
	}
	pa, ok := prevMap.author(old)
	if !ok || pa.discordID() == "" {
		return 0, false
	}
	found, n := 0, 0
	for _, c := range cands {
		if na, ok := newMap.author(c); ok && na.discordID() == pa.discordID() {
			found, n = c, n+1
		}
	}
	return found, n == 1
}

// entryVerifiesFor reports whether at least one of e's acceptances verifies,
// under the member's key, against the author e names in m: the check every
// client makes in resolveLinks.
func entryVerifiesFor(guildID string, e linkEntry, m chronicleManifest, signerKey []byte, unlinked map[string]bool) bool {
	if !entryShapeOK(e, len(m.Authors)) {
		return false
	}
	a := m.Authors[e.Author]
	ph := portraitHash(a.Avatar)
	selfLink := string(e.Key) == string(signerKey)
	fpr := identity.FingerprintOf(e.Key)
	for _, ev := range e.Evidence {
		if ev.Kind != evHand || !handShapeOK(ev, selfLink) || unlinked[fpr+"|"+evHand+"|"+ev.ID] {
			continue
		}
		id, _ := hex.DecodeString(ev.ID)
		if identity.Verify(e.Key, claimSigningBytes(guildID, a.Name, ph, id, e.Key, ev.DiscordTyped, ev.At), ev.Accept) {
			return true
		}
	}
	return false
}

// carriedClaim is a pending claim made against an archive this guild held
// before the current one: the current archive's author with the claim's
// signed name and portrait, if there is exactly one. The claim's record is
// untouched; only the unsigned hints in the copy the queue reads move.
func (s *Service) carriedClaim(guildID string, c linkClaim, m chronicleManifest, curID string) (linkClaim, bool) {
	if _, held := s.chronicleByID(guildID, c.Chronicle); !held {
		return c, false
	}
	found, n := 0, 0
	want := c.portraitBytes()
	for i, a := range m.Authors {
		if a.Name == c.Name && portraitHash(a.Avatar) == want {
			found, n = i, n+1
		}
	}
	if n != 1 {
		return c, false
	}
	c.Chronicle, c.Author = curID, found
	return c, true
}
