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

func kindOf(g map[string]NameGuard, id *identity.Identity) string { return g[id.Fingerprint()].Kind }

func TestNameGuardRule(t *testing.T) {
	c := newLinkCast(t)
	eve, sam := mustID(t), mustID(t)
	// Bob is grace's confirmed link.
	res := c.claim(t, c.b, 1, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.bob.Fingerprint(), res.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	if !c.a.ingestLinkTable("g1", tableRaw(t, c.o)) {
		t.Fatal("table refused")
	}
	markBot(c.a, "g1", c.alice.Fingerprint())
	seat(c.a, c.owner, c.alice, c.bob, c.mallory, eve, sam)
	// Everyone this device first sees together shares a rank.
	named(t, c.a, map[*identity.Identity]string{
		c.owner:   "linus",       // the owner takes an archive name: drawn plainly
		c.alice:   "Binary",      // a bot
		c.bob:     "Grace",       // the holder
		c.mallory: "A\u200bda",   // an unlinked archive name, zero-width inside
		eve:       "Bіnary",      // Cyrillic і: the bot's name
		sam:       "\u202eGRACE", // the held name, under an override, at the holder's rank
	})
	g := c.a.NameGuards("g1")
	for id, kind := range map[*identity.Identity]string{c.mallory: "archive", eve: "bot", sam: "archive"} {
		got := g[id.Fingerprint()]
		if got.Kind != kind || got.Mark != id.Fingerprint()[:4] {
			t.Errorf("%s: got %+v, want %s", id.Fingerprint()[:4], got, kind)
		}
	}
	// The holder is plain though an imitator shares his rank and name.
	for _, plain := range []*identity.Identity{c.owner, c.alice, c.bob} {
		if got, ok := g[plain.Fingerprint()]; ok {
			t.Errorf("%s is marked: %+v", plain.Fingerprint()[:4], got)
		}
	}
	if g[c.mallory.Fingerprint()].Author != 0 || g[sam.Fingerprint()].Author != 1 {
		t.Errorf("the card names the wrong author: %+v %+v", g[c.mallory.Fingerprint()], g[sam.Fingerprint()])
	}
	// A bot that takes the holder's name marks the bot, never the holder;
	// and so does a member seated before the holder took it.
	named(t, c.a, map[*identity.Identity]string{c.alice: "grace", eve: "Grace"})
	g = c.a.NameGuards("g1")
	if kindOf(g, c.bob) != "" {
		t.Errorf("the holder is marked: %+v", g[c.bob.Fingerprint()])
	}
	if kindOf(g, c.alice) != "archive" || kindOf(g, eve) != "archive" {
		t.Errorf("the bot and the imitator: %+v %+v", g[c.alice.Fingerprint()], g[eve.Fingerprint()])
	}
	if c.a.NameClash("g1", c.bob.Fingerprint(), "Grace") != nil {
		t.Error("the holder's own name is refused him")
	}

	// The owner's name.
	named(t, c.a, map[*identity.Identity]string{c.owner: "Avicenna", c.alice: "Binary", eve: "AVICENNA"})
	g = c.a.NameGuards("g1")
	if got := g[eve.Fingerprint()]; got.Kind != "owner" || got.Other != c.owner.Fingerprint() || got.Name != "Avicenna" {
		t.Errorf("owner imitation: %+v", got)
	}
	// An earlier member's: Mallory goes by Malik first, Sam takes it later.
	named(t, c.a, map[*identity.Identity]string{c.mallory: "Malik"})
	_ = c.a.NameGuards("g1")
	named(t, c.a, map[*identity.Identity]string{sam: "Ma1ik"})
	g = c.a.NameGuards("g1")
	if got := g[sam.Fingerprint()]; got.Kind != "member" || got.Other != c.mallory.Fingerprint() {
		t.Errorf("earlier-member imitation: %+v", got)
	}
	if kindOf(g, c.mallory) != "" || kindOf(g, c.owner) != "" {
		t.Errorf("the earlier member or the owner is marked: %+v", g)
	}
	// Two names taken at once: both marked, as nothing says which was first.
	named(t, c.a, map[*identity.Identity]string{eve: "Zed", sam: "zed"})
	g = c.a.NameGuards("g1")
	if kindOf(g, eve) != "member" || kindOf(g, sam) != "member" {
		t.Errorf("a tie must mark both: eve %+v, sam %+v", g[eve.Fingerprint()], g[sam.Fingerprint()])
	}
}

// An early account that renames onto a later member's name is the later
// sighting of that name: the renamer is marked, not the member.
func TestNameGuardRenameOntoAnotherName(t *testing.T) {
	c := newLinkCast(t)
	named(t, c.a, map[*identity.Identity]string{c.owner: "Owner", c.alice: "Alice", c.bob: "Bob", c.mallory: "Mallory"})
	_ = c.a.NameGuards("g1") // everyone seated, Mallory early
	late := mustID(t)
	seat(c.a, c.owner, c.alice, c.bob, c.mallory, late)
	named(t, c.a, map[*identity.Identity]string{late: "Lina"})
	_ = c.a.NameGuards("g1") // Lina arrives later
	named(t, c.a, map[*identity.Identity]string{c.mallory: "LINA"})
	g := c.a.NameGuards("g1")
	if got := g[c.mallory.Fingerprint()]; got.Kind != "member" || got.Other != late.Fingerprint() {
		t.Fatalf("the renamer is not marked: %+v", got)
	}
	if kindOf(g, late) != "" {
		t.Fatalf("the member whose name was taken is marked: %+v", g[late.Fingerprint()])
	}
	// And the nickname field refuses the same move before it is made.
	if err := c.a.refuseCollidingNick("g1", c.alice.Fingerprint(), "lina"); err == nil || !strings.Contains(err.Error(), "reads the same as") {
		t.Fatalf("a nickname onto a later member's name: %v", err)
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
