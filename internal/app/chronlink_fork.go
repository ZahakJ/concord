package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"

	"github.com/ZahakJ/concord/internal/store"
)

// Two editions of the link table that one signer made at one seq are a fork
// (docs/MIGRATION-DISCORD.md 4.5). The pair proves itself: both carry the
// owner's signature. A client that sees both keeps the pair, gossips it,
// draws only the links both editions hold, and tells the owner.
//
// The record is the two raw tables, the one with the smaller content id
// first, each embedded as the JSON it is:
//
//	{"v":1,"guild":"<id>","a":<table>,"b":<table>}

const linkForkVersion = 1

type linkFork struct {
	V     int             `json:"v"`
	Guild string          `json:"guild"`
	A     json.RawMessage `json:"a"`
	B     json.RawMessage `json:"b"`
}

// maxLinkForkBytes: two tables and the envelope.
const maxLinkForkBytes = 2*maxLinkTableBytes + 256

// encodeLinkFork makes the record for two raw editions, in canonical order.
func encodeLinkFork(guildID string, x, y []byte) ([]byte, error) {
	if linkTableIDOf(x) > linkTableIDOf(y) {
		x, y = y, x
	}
	return json.Marshal(linkFork{V: linkForkVersion, Guild: guildID, A: x, B: y})
}

// decodeLinkFork checks a fork record: two tables that verify, for its
// guild, by one signer at one seq, distinct, in canonical order.
func decodeLinkFork(raw []byte) (linkFork, linkTable, linkTable, error) {
	var f linkFork
	if len(raw) == 0 || len(raw) > maxLinkForkBytes {
		return f, linkTable{}, linkTable{}, errors.New("app: link fork size")
	}
	if err := json.Unmarshal(raw, &f); err != nil || f.V != linkForkVersion {
		return linkFork{}, linkTable{}, linkTable{}, errors.New("app: link fork is not readable")
	}
	a, errA := decodeLinkTable(f.A)
	b, errB := decodeLinkTable(f.B)
	if errA != nil || errB != nil {
		return linkFork{}, linkTable{}, linkTable{}, errors.New("app: a table of the link fork does not verify")
	}
	ia, ib := linkTableIDOf(f.A), linkTableIDOf(f.B)
	if a.Guild != f.Guild || b.Guild != f.Guild || a.Signer != b.Signer || a.Seq != b.Seq || ia >= ib {
		return linkFork{}, linkTable{}, linkTable{}, errors.New("app: the link fork is not two editions of one seq")
	}
	return f, a, b, nil
}

func linkForkIDOf(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ingestLinkFork keeps a fork record by the guild's effective owner. One of
// a later seq replaces it; the tables in it go through the ordinary ingest
// as well, so a client that lacked either now has the one that wins.
func (s *Service) ingestLinkFork(guildID string, raw []byte) bool {
	f, ok := s.storeLinkFork(guildID, raw)
	if !ok {
		return false
	}
	_ = s.ingestLinkTable(guildID, f.A)
	_ = s.ingestLinkTable(guildID, f.B)
	return true
}

// storeLinkFork checks and keeps a fork record, without ingesting its
// tables.
func (s *Service) storeLinkFork(guildID string, raw []byte) (linkFork, bool) {
	f, a, _, err := decodeLinkFork(raw)
	if err != nil || f.Guild != guildID {
		return f, false
	}
	owner := s.effectiveOwner(guildID)
	if owner == "" || a.Signer != owner {
		return f, false
	}
	saved, err := s.store.SaveLinkFork(store.LinkForkRow{GuildID: guildID, Signer: a.Signer, Seq: a.Seq, ForkID: linkForkIDOf(raw), Raw: raw})
	if err != nil || !saved {
		return f, false
	}
	log.Printf("link table: the owner of %s signed two editions at seq %d", guildID, a.Seq)
	s.bumpLinkVersion()
	if a.Signer == s.id.Fingerprint() {
		// Two of this account's own devices signed at once. The next
		// edition settles it; made outside the ingest that found the fork,
		// which may hold the lock editions are made under.
		go s.healFork(guildID, a.Seq)
	}
	return f, true
}

// healFork publishes the next edition when the fork at seq still stands on
// the table this device holds and both are this account's.
func (s *Service) healFork(guildID string, seq uint64) {
	row, had, err := s.store.LinkTable(guildID)
	if err != nil || !had || row.Signer != s.id.Fingerprint() || row.Seq != seq || s.effectiveOwner(guildID) != row.Signer {
		return
	}
	if err := s.publishNextTable(guildID, func(*linkTable, chronicleManifest) error { return nil }); err != nil {
		log.Printf("link table: settling a fork of %s: %v", guildID, err)
	}
}

// noteFork makes and keeps the record when raw and the held edition are
// two editions of one signer at one seq, and sends it on.
func (s *Service) noteFork(guildID string, held store.LinkTableRow, raw []byte, t linkTable) {
	if held.Signer != t.Signer || held.Seq != t.Seq || bytes.Equal(held.Raw, raw) {
		return
	}
	rec, err := encodeLinkFork(guildID, held.Raw, raw)
	if err != nil {
		return
	}
	if _, ok := s.storeLinkFork(guildID, rec); ok && len(rec) <= maxGossipLinkFork {
		s.publishLinkRecord(guildID, "link_fork", rec)
	}
}

// maxGossipLinkFork: a record larger than this travels by sync only, under
// the gossip layer's message cap.
const maxGossipLinkFork = 900 << 10

// linkForkForSync is the held fork record, for a sync payload.
func (s *Service) linkForkForSync(guildID string) json.RawMessage {
	if r, ok := s.store.LinkFork(guildID); ok {
		return json.RawMessage(r.Raw)
	}
	return nil
}

// forkEditions is the held fork's two tables when it stands against the
// held table: same signer and seq.
func (s *Service) forkEditions(guildID string, t linkTable) ([]linkTable, string) {
	r, ok := s.store.LinkFork(guildID)
	if !ok || r.Signer != t.Signer || r.Seq != t.Seq {
		return nil, ""
	}
	_, a, b, err := decodeLinkFork(r.Raw)
	if err != nil {
		return nil, ""
	}
	return []linkTable{a, b}, r.ForkID
}

// LinkForkView is what the owner is told of a fork.
type LinkForkView struct {
	Forked bool   `json:"forked"`
	Seq    uint64 `json:"seq,omitempty"`
	Signer string `json:"signer,omitempty"`
	// Standing: the fork is at the seq of the table held, so only the links
	// both editions hold are drawn.
	Standing bool `json:"standing,omitempty"`
	// Refused is the owner's editions this device did not take because they
	// would move a persona id or change a commitment (chronlink_ids.go), and
	// the last one's seq and reason.
	Refused *LinkRefusal `json:"refused,omitempty"`
}

// ChronicleLinkFork reports what this device holds against the guild's link
// table: a fork, if any, and the editions it refused for their persona ids.
func (s *Service) ChronicleLinkFork(guildID string) (LinkForkView, error) {
	var out LinkForkView
	if rf := s.editionRefusal(guildID); rf.Count > 0 {
		out.Refused = &rf
	}
	r, ok := s.store.LinkFork(guildID)
	if !ok {
		return out, nil
	}
	out.Forked, out.Seq, out.Signer = true, r.Seq, r.Signer
	if row, had, _ := s.store.LinkTable(guildID); had && row.Signer == r.Signer && row.Seq == r.Seq {
		out.Standing = true
	}
	return out, nil
}

// intersectFork keeps in v only the links every edition of the fork holds,
// for the same author and the same key. An edition for another archive
// holds none.
func intersectFork(v *linkView, guildID string, eds []linkTable, arch chronicleManifest, unlinked map[string]bool, refuse func(int, string) bool) {
	for _, ed := range eds {
		if ed.Chronicle != v.Chronicle {
			v.Links = map[int]resolvedLink{}
			return
		}
		ev := linkView{Chronicle: v.Chronicle, Links: map[int]resolvedLink{}, Conflicts: map[int]bool{}, Named: map[string]bool{}, Declined: map[string]bool{}}
		for _, d := range ed.Declined {
			ev.Declined[d.key()] = true
		}
		extras, _ := ed.mirrorIndex(len(arch.Authors))
		ev.Pids = ed.pidIndex(len(arch.Authors))
		resolveLinks(&ev, guildID, ed, withMirrorAuthors(arch, extras), unlinked, refuse)
		for a, l := range v.Links {
			if o, ok := ev.Links[a]; !ok || !equalKeys(o.Key, l.Key) {
				delete(v.Links, a)
			}
		}
	}
}
