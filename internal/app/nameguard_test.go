package app

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/store"
)

// The name guard (nameguard.go, MIGRATION-DISCORD 2.16). The archive is
// sampleChronicle's: ada (0), grace (1), linus (2).

// named gives accounts their shown names on s.
func named(t *testing.T, s *Service, names map[*identity.Identity]string) {
	t.Helper()
	s.mu.Lock()
	if s.profiles == nil {
		s.profiles = map[string]Profile{}
	}
	for id, n := range names {
		if id.Fingerprint() == s.id.Fingerprint() {
			continue
		}
		s.profiles[id.Fingerprint()] = Profile{Name: n}
	}
	s.mu.Unlock()
	for id, n := range names {
		if id.Fingerprint() == s.id.Fingerprint() {
			if err := s.store.SetSetting("display_name", n); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestNameGuardRule(t *testing.T) {
	c := newLinkCast(t)
	eve, sam := mustID(t), mustID(t)
	// Seated first: the owner, Alice, Bob, Mallory. Then Eve and Sam.
	_ = c.a.NameGuards("g1")
	seat(c.a, c.owner, c.alice, c.bob, c.mallory, eve, sam)

	// Bob is grace's confirmed link.
	res := c.claim(t, c.b, 1, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.bob.Fingerprint(), res.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	if !c.a.ingestLinkTable("g1", tableRaw(t, c.o)) {
		t.Fatal("table refused")
	}
	markBot(c.a, "g1", c.alice.Fingerprint())
	named(t, c.a, map[*identity.Identity]string{
		c.owner:   "linus",  // the owner takes an archive name: drawn plainly
		c.alice:   "Binary", // a bot
		c.bob:     "Grace",  // the holder
		c.mallory: "A​da",   // an unlinked archive name, zero-width inside
		eve:       "Bіnary", // Cyrillic і: the bot's name
		sam:       "‮GRACE", // the held name, under an override
	})
	g := c.a.NameGuards("g1")
	want := map[string]string{
		c.mallory.Fingerprint(): "archive",
		eve.Fingerprint():       "bot",
		sam.Fingerprint():       "archive",
	}
	for fpr, kind := range want {
		got, ok := g[fpr]
		if !ok || got.Kind != kind {
			t.Errorf("%s: got %+v, want %s", fpr[:4], got, kind)
		}
		if got.Mark != fpr[:4] {
			t.Errorf("mark %q for %q", got.Mark, fpr)
		}
	}
	for _, plain := range []*identity.Identity{c.owner, c.alice, c.bob} {
		if got, ok := g[plain.Fingerprint()]; ok {
			t.Errorf("%s is marked: %+v", plain.Fingerprint()[:4], got)
		}
	}
	if g[c.mallory.Fingerprint()].Author != 0 || g[sam.Fingerprint()].Author != 1 {
		t.Errorf("the card links the wrong author: %+v %+v", g[c.mallory.Fingerprint()], g[sam.Fingerprint()])
	}

	// The owner's name, and an earlier member's.
	named(t, c.a, map[*identity.Identity]string{c.owner: "Avicenna", c.mallory: "Malik", eve: "AVICENNA", sam: "Ma1ik"})
	g = c.a.NameGuards("g1")
	if got := g[eve.Fingerprint()]; got.Kind != "owner" || got.Other != c.owner.Fingerprint() || got.Name != "Avicenna" {
		t.Errorf("owner imitation: %+v", got)
	}
	if got := g[sam.Fingerprint()]; got.Kind != "member" || got.Other != c.mallory.Fingerprint() {
		t.Errorf("earlier-member imitation: %+v", got)
	}
	for _, plain := range []*identity.Identity{c.owner, c.mallory} {
		if got, ok := g[plain.Fingerprint()]; ok {
			t.Errorf("%s is marked: %+v", plain.Fingerprint()[:4], got)
		}
	}
	// Two accounts this device first saw together, one name: both marked,
	// as nothing says which was first.
	named(t, c.a, map[*identity.Identity]string{c.mallory: "Sam", eve: "sam ", sam: "Zed"})
	g = c.a.NameGuards("g1")
	if g[c.mallory.Fingerprint()].Kind != "" {
		t.Errorf("mallory, seated before eve, is marked: %+v", g[c.mallory.Fingerprint()])
	}
	if g[eve.Fingerprint()].Kind != "member" {
		t.Errorf("eve is not marked: %+v", g[eve.Fingerprint()])
	}
	named(t, c.a, map[*identity.Identity]string{eve: "Zed"})
	g = c.a.NameGuards("g1")
	if g[eve.Fingerprint()].Kind != "member" || g[sam.Fingerprint()].Kind != "member" {
		t.Errorf("a tie must mark both: eve %+v, sam %+v", g[eve.Fingerprint()], g[sam.Fingerprint()])
	}
}

// Every reader marks the same imitator of an archive name: the rule reads
// only what every member holds.
func TestNameGuardSameOnEveryReader(t *testing.T) {
	c := newLinkCast(t)
	for _, s := range []*Service{c.o, c.a, c.b} {
		named(t, s, map[*identity.Identity]string{c.owner: "Owner", c.alice: "Alice", c.bob: "Bob", c.mallory: "Grace"})
		g := s.NameGuards("g1")
		if len(g) != 1 || g[c.mallory.Fingerprint()].Kind != "archive" || g[c.mallory.Fingerprint()].Name != "grace" {
			t.Fatalf("%s draws %+v", s.id.Fingerprint()[:4], g)
		}
	}
}

func TestNameGuardNicknameRefused(t *testing.T) {
	c := newLinkCast(t)
	named(t, c.b, map[*identity.Identity]string{c.owner: "Avicenna", c.alice: "Alice", c.bob: "Bob", c.mallory: "Mallory"})
	err := c.b.refuseCollidingNick("g1", c.bob.Fingerprint(), "ＡＤＡ")
	var nc errNameCollides
	if !errors.As(err, &nc) || nc.g.Kind != "archive" || !strings.Contains(err.Error(), "ada") {
		t.Fatalf("an archive name was not refused with its reason: %v", err)
	}
	if err := c.b.refuseCollidingNick("g1", c.bob.Fingerprint(), "avicenna"); err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("the owner's name was not refused: %v", err)
	}
	if err := c.b.refuseCollidingNick("g1", c.bob.Fingerprint(), "Bobby"); err != nil {
		t.Fatalf("an honest nickname refused: %v", err)
	}
	if err := c.b.refuseCollidingNick("g1", c.bob.Fingerprint(), ""); err != nil {
		t.Fatal("clearing a nickname was refused")
	}
	// The holder may take the name he is linked to.
	res := c.claim(t, c.b, 1, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.bob.Fingerprint(), res.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	if !c.b.ingestLinkTable("g1", tableRaw(t, c.o)) {
		t.Fatal("table refused")
	}
	if err := c.b.refuseCollidingNick("g1", c.bob.Fingerprint(), "Grace"); err != nil {
		t.Fatalf("the holder was refused his own name: %v", err)
	}
	// And the profile editor is told where a name collides.
	if got := c.b.NameClash("g1", "", "Linus"); got == nil || got.Kind != "archive" {
		t.Fatalf("NameClash: %+v", got)
	}
}

// S6: the cost of the guard on a large archive. The history is folded once
// per change; a member costs one fold and a few lookups when the roster is
// drawn; a row costs nothing, as it reads the roster's guard.
func BenchmarkNameGuardLargeArchive(b *testing.B) {
	owner := mustID(b)
	st, err := store.Open(filepath.Join(b.TempDir(), "concord.db"), bytes.Repeat([]byte{5}, 32))
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	s := &Service{store: st, id: owner, guilds: map[string]*domain.Guild{"g1": {ID: "g1", OwnerID: owner.PublicKey()}},
		govOps: map[string][]govOp{}, govState: map[string]GuildState{}, govHashes: map[string]map[string]bool{}}
	const authors = 4096
	as := make([]chronicleAuthor, authors)
	for i := range as {
		as[i] = chronicleAuthor{Name: fmt.Sprintf("author %d ٱلْكَاتِب", i)}
	}
	msgs := []chronicleMessage{{ID: "1", Author: 0, Nano: 1_700_000_000_000_000_000, Content: "x"}}
	raw, _, err := s.buildChronicle("g1", "Benzene", "", []chronicleChannel{{ID: "c", Name: "general", Type: "text"}}, as,
		map[string][]chronicleMessage{"c": msgs}, 10, 4096)
	if err != nil {
		b.Fatal(err)
	}
	if !s.ingestChronicle("g1", raw) {
		b.Fatal("archive")
	}
	members := []*identity.Identity{owner}
	for i := 0; i < 300; i++ {
		members = append(members, mustID(b))
	}
	seat(s, members...)
	s.mu.Lock()
	s.profiles = map[string]Profile{}
	for i, m := range members[1:] {
		s.profiles[m.Fingerprint()] = Profile{Name: fmt.Sprintf("member %d", i)}
	}
	s.mu.Unlock()
	b.Run("history fold, once per change", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			s.bumpLinkVersion()
			s.guildHistoryFolds("g1", s.guildLinkView("g1"))
		}
	})
	b.Run("guard of 300 members", func(b *testing.B) {
		_ = s.NameGuards("g1")
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = s.NameGuards("g1")
		}
	})
}
