package app

import (
	"bytes"
	"encoding/hex"
	"math/rand"
	"testing"

	"github.com/ZahakJ/concord/internal/identity"
)

// The model of slice 2 (MIGRATION-DISCORD 11.2), as properties over random
// tables a hostile owner could sign:
//
//	P1  no entry is honoured without a consent by its key naming its pid
//	    (or, for a consent signed before ids, the author's exact name and
//	    portrait, which is the v1 rule kept for links made before v2);
//	P2  a commitment never changes on an honest client;
//	P3  a fork never adds a drawn link.

const propGuild = "g1"

type poolConsent struct {
	key            []byte
	pid, name      string
	portrait       [32]byte
	legacy, author int
}

type propWorld struct {
	r       *rand.Rand
	arch    chronicleManifest
	members []*identity.Identity
	owner   *identity.Identity
	pids    []string
	pool    map[string]poolConsent // by evidence id
	pieces  []linkEvidence
}

func newPropWorld(t *testing.T, seed int64, legacy bool) *propWorld {
	w := &propWorld{r: rand.New(rand.NewSource(seed)), owner: fixedID(t, 9), pool: map[string]poolConsent{}}
	w.arch.Authors = []chronicleAuthor{{Name: "ada"}, {Name: "Deleted User"}, {Name: "Deleted User"},
		{Name: "Deleted User", Avatar: "data:image/png;base64,AAAA"}}
	for i := range w.arch.Authors {
		w.pids = append(w.pids, pidOf(byte(0x10+i)))
	}
	for i := 1; i <= 3; i++ {
		w.members = append(w.members, fixedID(t, byte(i)))
	}
	at := int64(1797163200)
	for n := 0; n < 12; n++ {
		m := w.members[w.r.Intn(len(w.members))]
		a := w.r.Intn(len(w.arch.Authors))
		au := w.arch.Authors[a]
		ph := portraitHash(au.Avatar)
		id := make([]byte, 16)
		w.r.Read(id)
		ev := linkEvidence{Kind: evHand, ID: hex.EncodeToString(id), At: at, Confirmed: at, ConfirmedBy: "owner", Basis: basisWord}
		pc := poolConsent{key: m.PublicKey(), name: au.Name, portrait: ph, author: a}
		if legacy && w.r.Intn(3) == 0 {
			ev.Accept = m.Sign(claimSigningBytes(propGuild, au.Name, ph, id, m.PublicKey(), "", at))
			pc.legacy = 1
		} else {
			pid := w.pids[a]
			ev.DiscordTyped = pidMarker(pid)
			ev.Accept = m.Sign(claimSigningBytes(propGuild, au.Name, ph, id, m.PublicKey(), ev.DiscordTyped, at))
			ev.Accept2 = m.Sign(consentSigningBytes(propGuild, pidBytes(pid), au.Name, ph, id, m.PublicKey(), at, nil))
			ev.Name, ev.Portrait = au.Name, hex.EncodeToString(ph[:])
			pc.pid = pid
		}
		w.pool[ev.ID] = pc
		w.pieces = append(w.pieces, ev)
	}
	return w
}

// table is a random edition: ids honest, permuted or duplicated, entries
// for random authors and keys, carrying random pieces of the pool, each
// perhaps rewritten.
func (w *propWorld) table(seq uint64) linkTable {
	t := linkTable{V: 1, Guild: propGuild, Chronicle: "cc", Seq: seq, Signer: w.owner.Fingerprint(), SignerKey: w.owner.PublicKey()}
	perm := w.r.Perm(len(w.pids))
	for i, p := range w.pids {
		a := i
		switch w.r.Intn(4) {
		case 0:
			a = perm[i]
		case 1:
			if i > 0 {
				p = w.pids[i-1]
			}
		}
		t.IDs = append(t.IDs, linkID{Author: a, Pid: p})
	}
	for n := w.r.Intn(5) + 1; n > 0; n-- {
		e := linkEntry{Author: w.r.Intn(len(w.arch.Authors)), Key: w.members[w.r.Intn(len(w.members))].PublicKey()}
		for k := w.r.Intn(3) + 1; k > 0; k-- {
			ev := w.pieces[w.r.Intn(len(w.pieces))]
			switch w.r.Intn(7) {
			case 0:
				ev.Accept2 = nil
			case 1:
				ev.Name, ev.Portrait = "", ""
			case 2:
				ev.Name = w.arch.Authors[w.r.Intn(len(w.arch.Authors))].Name
			case 3:
				if len(ev.Accept2) > 0 {
					ev.Kind, ev.Accept, ev.DiscordTyped = evConsent, nil, ""
				}
			case 4:
				ev.DiscordTyped = ""
			}
			e.Evidence = append(e.Evidence, ev)
		}
		t.Links = append(t.Links, e)
	}
	return t
}

func (w *propWorld) resolve(t linkTable) linkView {
	v := linkView{Chronicle: t.Chronicle, Links: map[int]resolvedLink{}, Conflicts: map[int]bool{}, Named: map[string]bool{}, Declined: map[string]bool{}}
	v.Pids = t.pidIndex(len(w.arch.Authors))
	resolveLinks(&v, propGuild, t, w.arch, map[string]bool{}, nil)
	return v
}

// honoured is P1 for one drawn link.
func (w *propWorld) honoured(v linkView, l resolvedLink) bool {
	a := w.arch.Authors[l.Author]
	for _, ev := range l.Living {
		pc, ok := w.pool[ev.ID]
		if !ok || !bytes.Equal(pc.key, l.Key) {
			continue
		}
		if pc.pid != "" && pc.pid == v.Pids[l.Author] {
			return true
		}
		if pc.legacy == 1 && pc.name == a.Name && pc.portrait == portraitHash(a.Avatar) {
			return true
		}
	}
	return false
}

func TestPropNoEntryWithoutAConsentNamingItsPid(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		drawn := 0
		for seed := int64(0); seed < 60; seed++ {
			w := newPropWorld(t, seed, legacy)
			for i := 0; i < 20; i++ {
				tab := w.table(1)
				v := w.resolve(tab)
				for _, l := range v.Links {
					drawn++
					if !w.honoured(v, l) {
						t.Fatalf("legacy %v seed %d: author %d drawn for %s without a consent naming its pid", legacy, seed, l.Author, l.KeyFpr)
					}
					if !legacy {
						for _, ev := range l.Living {
							if w.pool[ev.ID].pid != v.Pids[l.Author] {
								t.Fatalf("seed %d: a living piece names another pid", seed)
							}
						}
					}
				}
			}
		}
		if drawn == 0 {
			t.Fatalf("legacy %v: no random table drew anything; the property was not exercised", legacy)
		}
	}
}

func TestPropAForkNeverAddsADrawnLink(t *testing.T) {
	exercised := 0
	for seed := int64(0); seed < 60; seed++ {
		w := newPropWorld(t, seed, true)
		for i := 0; i < 15; i++ {
			a, b := w.table(5), w.table(5)
			if w.r.Intn(3) == 0 {
				b = a
				b.Links = append([]linkEntry(nil), a.Links[:w.r.Intn(len(a.Links)+1)]...)
			}
			va, vb := w.resolve(a), w.resolve(b)
			v := w.resolve(a)
			intersectFork(&v, propGuild, []linkTable{a, b}, w.arch, map[string]bool{}, nil)
			for author, l := range v.Links {
				la, okA := va.Links[author]
				lb, okB := vb.Links[author]
				if !okA || !okB || !bytes.Equal(la.Key, l.Key) || !bytes.Equal(lb.Key, l.Key) {
					t.Fatalf("seed %d: the fork drew author %d, which not both editions draw", seed, author)
				}
				exercised++
			}
		}
	}
	if exercised == 0 {
		t.Fatal("no fork drew anything; the property was not exercised")
	}
}

// P2 runs editions through a real client: whatever a hostile owner signs,
// the commitment a client holds for a pid, and the one its held table shows,
// is the first it took.
func TestPropACommitmentNeverChanges(t *testing.T) {
	c := newLinkCast(t)
	chron := c.chronID()
	r := rand.New(rand.NewSource(7))
	cs := func() string { b := make([]byte, 32); r.Read(b); return hex.EncodeToString(b) }
	first := map[string]string{}
	taken := 0
	for seq := uint64(1); seq <= 120; seq++ {
		tab := linkTable{V: 1, Guild: "g1", Chronicle: chron, Seq: seq, Signer: c.owner.Fingerprint(), SignerKey: c.owner.PublicKey(), Links: []linkEntry{}}
		for a := 0; a < 3; a++ {
			pid := pidOf(byte(0x20 + a))
			switch r.Intn(6) {
			case 0:
				continue // dropped
			case 1:
				pid = pidOf(byte(0x30 + r.Intn(4)))
			}
			cv := first[pid]
			if cv == "" || r.Intn(4) == 0 {
				cv = cs()
			}
			if r.Intn(8) == 0 {
				cv = ""
			}
			tab.IDs = append(tab.IDs, linkID{Author: a, Pid: pid, C: cv})
		}
		raw, err := encodeLinkTable(tab, c.owner.Sign)
		if err != nil {
			t.Fatal(err)
		}
		if c.b.ingestLinkTable("g1", raw) {
			taken++
			for _, x := range tab.IDs {
				if x.C != "" && first[x.Pid] == "" {
					first[x.Pid] = x.C
				}
			}
		}
		held, _ := decodeLinkTable(tableRaw(t, c.b))
		for _, x := range held.IDs {
			if f := first[x.Pid]; f != "" && x.C != f {
				t.Fatalf("seq %d: pid %s shows commitment %s, first taken %s", seq, x.Pid, x.C, f)
			}
		}
		for pid, f := range first {
			if got := c.b.store.LinkCommitOf("g1", c.owner.Fingerprint(), pid); got != f {
				t.Fatalf("seq %d: the client holds %s for %s, first taken %s", seq, got, pid, f)
			}
		}
	}
	if taken < 2 || taken == 120 {
		t.Fatalf("%d of 120 editions taken: the property was not exercised both ways", taken)
	}
}
