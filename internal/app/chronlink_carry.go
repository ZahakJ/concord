package app

import (
	"encoding/json"
	"errors"

	"github.com/ZahakJ/concord/internal/identity"
)

// Importing the same export again mints a new archive: its id is the hash of
// its signed manifest, and the pages under it changed. The links members and
// the owner made against the old archive are carried to the new one, and
// only where that is honest.
//
// A member's acceptance signs (guild, persona name, portrait hash, claim id,
// key, Discord name, time). It does not sign the archive id or the author's
// index. So an entry stays valid, with the member's own signature, wherever
// the new archive has an author of exactly the same name and portrait bytes:
// only the index moves, and the index is under the owner's table signature,
// which the owner gives again for the new archive. Nothing the member signed
// is changed or re-signed.
//
// Name and portrait are display names and pictures, which other people can
// take. So the carry also asks the export: it happens only when the old and
// the new archive come from the same Discord server (by id), and an entry
// moves to an author only if the Discord ids, where both sides know them,
// are the same account. An entry that cannot be carried so is dropped and
// counted, and the member is asked to claim again.
//
// The carry is made by publishNextTable itself: the first table this
// device's account signs after the archive changed carries the held table's
// entries, whatever triggered it, so a confirm in the middle of an import, a
// crash, or another of the owner's devices cannot sign the links away.

// LinkCarry is what carrying the links to a new archive did.
type LinkCarry struct {
	Carried int `json:"carried"`
	// Dropped is the entries that could not be carried: another Discord
	// server, the persona's name or portrait not in the new archive, a
	// different Discord account there, or no acceptance that verifies.
	Dropped int `json:"dropped"`
}

// errCarryUndecided refuses a table edition that would have to decide the
// carry without this device's author map of the new archive.
var errCarryUndecided = errors.New("app: this device cannot carry the archive's links yet: it has no author map for the new archive. Locate the export it was made from, or confirm on the device that imported it")

type personaKey struct {
	name     string
	portrait [32]byte
}

const prevAuthorMapKey = "chronlink.prev_author_map."

// attachWithAuthorMap attaches the archive the import built and saves its
// author map, keeping the replaced archive's map for the carry, all under
// the lock that orders the owner's table editions.
func (s *Service) attachWithAuthorMap(guildID string, raw []byte, chunks map[string][]byte, acc *importAccumulator) error {
	s.linkPublishMu.Lock()
	defer s.linkPublishMu.Unlock()
	if old, ok, _ := s.store.LinkAuthorMap(guildID); ok {
		var m authorMap
		// A map the core found and the owner never adopted is not kept
		// for the carry: the carry signs.
		if json.Unmarshal(old, &m) == nil && !m.Auto {
			if _, cur, has := s.guildChronicle(guildID); has && m.Chronicle == cur {
				_ = s.store.SetSetting(prevAuthorMapKey+guildID, string(old))
			}
		}
	}
	if err := s.AttachChronicle(guildID, raw, chunks); err != nil {
		return err
	}
	if len(acc.mapEntries) != len(acc.authors) {
		return nil
	}
	amap := authorMap{Chronicle: chronicleIDOf(raw), DiscordServer: acc.server, Dir: acc.source, Authors: acc.mapEntries}
	b, err := json.Marshal(amap)
	if err != nil {
		return nil
	}
	_ = s.store.SaveLinkAuthorMap(guildID, b)
	return nil
}

// prevAuthorMap is the kept author map of the archive chronID, or nil.
func (s *Service) prevAuthorMap(guildID, chronID string) *authorMap {
	v, err := s.store.GetSetting(prevAuthorMapKey + guildID)
	if err != nil || v == "" {
		return nil
	}
	var m authorMap
	if json.Unmarshal([]byte(v), &m) != nil || m.Chronicle != chronID || m.Auto {
		return nil
	}
	return &m
}

// carryLinksNow makes the first table for the new archive, which carries
// the old one's links, if the held table is this account's and names
// another archive.
func (s *Service) carryLinksNow(guildID string) (LinkCarry, error) {
	row, had, err := s.store.LinkTable(guildID)
	if err != nil || !had {
		return LinkCarry{}, err
	}
	cur, err := decodeLinkTable(row.Raw)
	if err != nil || cur.Guild != guildID || cur.Signer != s.id.Fingerprint() {
		return LinkCarry{}, nil
	}
	if _, id, ok := s.guildChronicle(guildID); !ok || id == cur.Chronicle {
		return LinkCarry{}, nil
	}
	return s.publishNextTableCarry(guildID, func(*linkTable, chronicleManifest) error { return nil })
}

// carryEntries is cur's entries (a table of this signer made for the archive
// prev) moved to the archive m, by the rules above. It refuses
// (errCarryUndecided) when this device has no author map of m.
//
// An entry whose persona has a pid in cur is carried to the author next
// gives the same pid (fillIDs keeps each account's pid across the import),
// whatever its name is now; its evidence still has to verify there, and
// only evidence bound to the pid verifies under a changed name.
func (s *Service) carryEntries(guildID string, cur linkTable, prev, m chronicleManifest, next linkTable) ([]linkEntry, LinkCarry, error) {
	var res LinkCarry
	// The carry signs, so it waits for a map the owner adopted.
	newMap := s.signingAuthorMap(guildID)
	if newMap == nil {
		return nil, res, errCarryUndecided
	}
	prevMap := s.prevAuthorMap(guildID, cur.Chronicle)
	oldServer := cur.DiscordServer
	if oldServer == "" && prevMap != nil {
		oldServer = prevMap.DiscordServer
	}
	if oldServer == "" || oldServer != newMap.DiscordServer {
		res.Dropped = len(cur.Links)
		return nil, res, nil
	}
	byPersona := map[personaKey][]int{}
	for i, a := range m.Authors {
		k := personaKey{a.Name, portraitHash(a.Avatar)}
		byPersona[k] = append(byPersona[k], i)
	}
	unlinked := s.unlinkedSet(guildID)
	oldPids := cur.pidIndex(len(prev.Authors))
	newPids := next.pidIndex(len(m.Authors))
	newByPid := map[string]int{}
	for a, p := range newPids {
		newByPid[p] = a
	}
	var out []linkEntry
	for _, e := range cur.Links {
		if !entryShapeOK(e, len(prev.Authors)) {
			res.Dropped++
			continue
		}
		a := prev.Authors[e.Author]
		idx, ok := 0, false
		if p := oldPids[e.Author]; p != "" {
			idx, ok = newByPid[p]
		}
		if !ok {
			idx, ok = carryIndex(byPersona[personaKey{a.Name, portraitHash(a.Avatar)}], e, prevMap, newMap)
		}
		if !ok {
			res.Dropped++
			continue
		}
		moved := e
		moved.Author = idx
		moved.Evidence = nil
		fpr := identity.FingerprintOf(e.Key)
		for _, ev := range e.Evidence {
			if isClaimEvidence(ev.Kind) && unlinked[fpr+"|"+evHand+"|"+ev.ID] {
				continue
			}
			moved.Evidence = append(moved.Evidence, ev)
		}
		if !entryVerifiesFor(guildID, next, moved, m, unlinked, newPids) {
			res.Dropped++
			continue
		}
		out = append(out, moved)
	}
	res.Carried = len(out)
	return out, res, nil
}

// carryIndex is the new archive's index for entry e, among cands (the new
// authors with the old persona's name and portrait). The old account is the
// entry's own Discord id, or the old map's; a candidate the new map gives
// another id is never taken, one or several. A candidate the new map
// confirms wins; otherwise the only eligible candidate, if there is one.
func carryIndex(cands []int, e linkEntry, prevMap, newMap *authorMap) (int, bool) {
	oldID := e.DiscordID
	if pa, ok := prevMap.author(e.Author); ok && pa.discordID() != "" {
		if oldID != "" && oldID != pa.discordID() {
			return 0, false
		}
		oldID = pa.discordID()
	}
	var eligible, confirmed []int
	for _, c := range cands {
		nid := ""
		if na, ok := newMap.author(c); ok {
			nid = na.discordID()
		}
		switch {
		case oldID != "" && nid != "" && nid == oldID:
			confirmed = append(confirmed, c)
			eligible = append(eligible, c)
		case oldID == "" || nid == "":
			eligible = append(eligible, c)
		}
	}
	if len(confirmed) == 1 {
		return confirmed[0], true
	}
	if len(confirmed) == 0 && len(eligible) == 1 {
		return eligible[0], true
	}
	return 0, false
}

// entryVerifiesFor reports whether at least one of e's claim acceptances
// (hand or consent) verifies, under the member's key, against the author e
// names in m and the pid t gives it: the check every client makes in
// resolveLinks.
func entryVerifiesFor(guildID string, t linkTable, e linkEntry, m chronicleManifest, unlinked map[string]bool, pids map[int]string) bool {
	if !entryShapeOK(e, len(m.Authors)) {
		return false
	}
	a := m.Authors[e.Author]
	fpr := identity.FingerprintOf(e.Key)
	for _, ev := range e.Evidence {
		if isClaimEvidence(ev.Kind) && evidenceLives(guildID, t, e, a, pids[e.Author], ev, fpr, nil, unlinked) {
			return true
		}
	}
	return false
}

// carriedClaim is a pending claim made against an archive this guild held
// before the current one: the current archive's author with the claim's
// signed name and portrait, if there is exactly one. The claim's record is
// untouched; only the unsigned hints in the copy the queue reads move. The
// owner still confirms it by hand.
func (s *Service) carriedClaim(guildID string, c linkClaim, m chronicleManifest, curID string) (linkClaim, bool) {
	if _, held := s.chronicleByID(guildID, c.Chronicle); !held {
		return c, false
	}
	if c.Pid != "" {
		// A v2 claim follows its pid, which the import kept.
		if a := s.guildLinkView(guildID).pidAuthor(c.Pid); a >= 0 && a < len(m.Authors) {
			c.Chronicle, c.Author = curID, a
			return c, true
		}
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

// errText is err's message, or "" for nil.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
