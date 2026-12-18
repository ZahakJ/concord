package app

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/store"
)

// The cost of the link view, which every page of the archive reads. This
// file compiles against 0.69.21 as it is, so scripts/compat-0.69.21.sh runs
// the same benchmarks there for the comparison.

const benchLinks = 200

// benchLinkSetup is a guild whose archive has n authors, each linked to its
// own member by v1 hand evidence, unless entry makes the entries and tweak
// changes the table, as seen by a member's client.
func benchLinkSetup(b *testing.B, n int, entry func(i int, m *identity.Identity, a chronicleAuthor) linkEntry, tweak func(*linkTable)) (*Service, chronicleManifest) {
	b.Helper()
	owner := fixedID(b, 0x0a)
	var members []*identity.Identity
	for i := 0; i < n; i++ {
		members = append(members, fixedID(b, byte(16+i)))
	}
	mk := func(id *identity.Identity) *Service {
		st, err := store.Open(filepath.Join(b.TempDir(), "concord.db"), bytes.Repeat([]byte{5}, 32))
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { _ = st.Close() })
		return &Service{store: st, id: id,
			guilds: map[string]*domain.Guild{"g1": {ID: "g1", OwnerID: owner.PublicKey()}},
			govOps: map[string][]govOp{}, govState: map[string]GuildState{}, govHashes: map[string]map[string]bool{}}
	}
	builder := mk(owner)
	var authors []chronicleAuthor
	var msgs []chronicleMessage
	for i := 0; i < n; i++ {
		authors = append(authors, chronicleAuthor{Name: fmt.Sprintf("author %03d", i)})
		msgs = append(msgs, chronicleMessage{ID: fmt.Sprintf("b%05d", i), Author: i, Nano: 1_300_000_000_000_000_000 + int64(i)*1_000_000_000, Content: "hi"})
	}
	raw, _, err := builder.buildChronicle("g1", "bench", "", []chronicleChannel{{ID: "src", Name: "general", Type: "text"}},
		authors, map[string][]chronicleMessage{"src": msgs}, 0, 0)
	if err != nil {
		b.Fatal(err)
	}
	m, err := decodeChronicleManifest(raw)
	if err != nil {
		b.Fatal(err)
	}
	if entry == nil {
		entry = func(i int, k *identity.Identity, a chronicleAuthor) linkEntry {
			id := bytes.Repeat([]byte{byte(i)}, 16)
			at := int64(1797163200)
			return linkEntry{Author: i, Key: k.PublicKey(), Evidence: []linkEvidence{{
				Kind: evHand, ID: hex.EncodeToString(id), At: at, Confirmed: at, ConfirmedBy: "owner", Basis: basisWord,
				Accept: k.Sign(claimSigningBytes("g1", a.Name, portraitHash(a.Avatar), id, k.PublicKey(), "", at)),
			}}}
		}
	}
	tab := linkTable{V: 1, Guild: "g1", Chronicle: chronicleIDOf(raw), Seq: 1, Signer: owner.Fingerprint(), SignerKey: owner.PublicKey()}
	for i := 0; i < n; i++ {
		tab.Links = append(tab.Links, entry(i, members[i], m.Authors[i]))
	}
	if tweak != nil {
		tweak(&tab)
	}
	tableRaw, err := encodeLinkTable(tab, owner.Sign)
	if err != nil {
		b.Fatal(err)
	}
	s := mk(members[0])
	seat(s, append(members, owner)...)
	if !s.ingestChronicle("g1", raw) || !s.ingestLinkTable("g1", tableRaw) {
		b.Fatal("setup refused")
	}
	if v := s.guildLinkView("g1"); len(v.Links) != n {
		b.Fatalf("%d of %d links resolve", len(v.Links), n)
	}
	return s, m
}

func benchLinkView(b *testing.B, s *Service, m chronicleManifest) {
	b.Run("cold", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			s.bumpLinkVersion()
			_ = s.guildLinkView("g1")
		}
	})
	b.Run("warm", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_ = s.guildLinkView("g1")
		}
	})
	b.Run("page", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_ = s.archiveLinks("g1", m)
		}
	})
}

// BenchmarkLinkViewV1: 200 links on v1 evidence, as every link made before
// slice 2 is.
func BenchmarkLinkViewV1(b *testing.B) {
	s, m := benchLinkSetup(b, benchLinks, nil, nil)
	benchLinkView(b, s, m)
}
