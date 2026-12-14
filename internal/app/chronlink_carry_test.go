package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

var graceAvatar = "data:image/png;base64," + strings.Repeat("A", 200)

// carryCast is a link cast whose owner located the export: the old archive's
// author map gives ada 111, grace 333, linus 222, on Discord server 1000.
func carryCast(t *testing.T) *linkCast {
	t.Helper()
	c := newLinkCast(t)
	saveMap(t, c.o, authorMap{Chronicle: c.chronID(), DiscordServer: "1000", Authors: []authorMapEntry{
		{Index: 0, Key: "id:111", Name: "ada"}, {Index: 1, Key: "id:333", Name: "grace"}, {Index: 2, Key: "id:222", Name: "linus"}}})
	return c
}

func saveMap(t *testing.T, s *Service, m authorMap) {
	t.Helper()
	raw, _ := json.Marshal(m)
	if err := s.store.SaveLinkAuthorMap("g1", raw); err != nil {
		t.Fatal(err)
	}
}

func confirm(t *testing.T, c *linkCast, s *Service, author int, discord string) {
	t.Helper()
	r := c.claim(t, s, author, discord)
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(r.ClaimID), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
}

// reimport attaches a new archive of these authors on the owner's device as
// the import does: with its author map (ids by index, on server), under the
// table lock. It returns the new archive's raw manifest.
func reimport(t *testing.T, c *linkCast, authors []chronicleAuthor, ids []string, server string) []byte {
	t.Helper()
	time.Sleep(time.Until(time.Unix(time.Now().Unix()+1, 0)))
	chans := []chronicleChannel{{ID: "src-general", Name: "general", Type: "text"}}
	var msgs []chronicleMessage
	acc := &importAccumulator{source: "/export", server: server, authors: authors}
	for i, a := range authors {
		msgs = append(msgs, chronicleMessage{ID: "n" + string(rune('a'+i)), Author: i, Nano: 1_300_000_000_000_000_000 + int64(i)*1_000_000_000, Content: "hello"})
		e := authorMapEntry{Index: i, Name: a.Name}
		if ids[i] != "" {
			e.Key = "id:" + ids[i]
		}
		acc.mapEntries = append(acc.mapEntries, e)
	}
	raw, chunks, err := c.o.buildChronicle("g1", "the old forum", "again", chans, authors, map[string][]chronicleMessage{"src-general": msgs}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.o.attachWithAuthorMap("g1", raw, chunks, acc); err != nil {
		t.Fatal(err)
	}
	return raw
}

func acceptOf(tab linkTable, author int) []byte {
	for _, e := range tab.Links {
		if e.Author == author {
			return e.Evidence[0].Accept
		}
	}
	return nil
}

// The same server exported again. Grace (Alice) is unchanged and moves to
// index 0 with her acceptance byte for byte; linus (Bob) changed his
// picture and is dropped, never re-signed; the owner's pending claim on ada
// reaches the queue at ada's new index; Alice's own client verifies.
func TestReimportCarriesLinksItCanHonestly(t *testing.T) {
	c := carryCast(t)
	confirm(t, c, c.a, 1, "grace")
	confirm(t, c, c.b, 2, "linus")
	if _, err := c.o.ChronicleLinkClaim("g1", c.chronID(), 0, "ada"); err != nil {
		t.Fatal(err)
	}
	before, _ := decodeLinkTable(tableRaw(t, c.o))
	raw := reimport(t, c, []chronicleAuthor{
		{Name: "grace", Avatar: graceAvatar},
		{Name: "linus", Avatar: "data:image/png;base64," + strings.Repeat("B", 200)},
		{Name: "ada"},
	}, []string{"333", "222", "111"}, "1000")

	got, err := c.o.carryLinksNow("g1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Carried != 1 || got.Dropped != 1 {
		t.Fatalf("carried %+v, want grace carried and linus dropped", got)
	}
	if linkedTo(c.o, 0) != c.alice.Fingerprint() || linkedTo(c.o, 1) != "" {
		t.Fatal("grace not at her new index, or linus kept a link his portrait no longer supports")
	}
	after, _ := decodeLinkTable(tableRaw(t, c.o))
	if after.Chronicle == before.Chronicle || after.Seq <= before.Seq || after.DiscordServer != "1000" {
		t.Fatalf("the table was not re-issued for the new archive: %+v", after)
	}
	if was := acceptOf(before, 1); len(was) == 0 || !bytes.Equal(was, acceptOf(after, 0)) {
		t.Fatal("the member's acceptance was not carried byte for byte")
	}
	if !c.a.ingestChronicle("g1", raw) || !c.a.ingestLinkTable("g1", tableRaw(t, c.o)) {
		t.Fatal("Alice's client refused the new archive or table")
	}
	if linkedTo(c.a, 0) != c.alice.Fingerprint() {
		t.Fatal("Alice's client does not verify the carried link")
	}
	q := c.o.pendingClaims("g1")
	if len(q) != 1 || q[0].Claim.Author != 2 || q[0].Claim.Name != "ada" {
		t.Fatalf("pending after the re-import: %+v", q)
	}
	// Carried once: the next edition is an ordinary one.
	if again, err := c.o.carryLinksNow("g1"); err != nil || again != (LinkCarry{}) {
		t.Fatalf("carried twice: %+v %v", again, err)
	}
}

// Review 24 K1: the only author with linus's name and no portrait is another
// Discord account (999); the old linus (222) renamed himself. Not carried.
func TestCarryAsksTheDiscordIDsEvenWithOneCandidate(t *testing.T) {
	c := carryCast(t)
	confirm(t, c, c.a, 2, "linus")
	reimport(t, c, []chronicleAuthor{{Name: "linus"}, {Name: "linus the elder"}}, []string{"999", "222"}, "1000")
	got, err := c.o.carryLinksNow("g1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Carried != 0 || got.Dropped != 1 || linkedTo(c.o, 0) != "" {
		t.Fatalf("a link moved to another Discord account: %+v", got)
	}
}

// Review 24 K2: a table the owner publishes after the attach, before the
// import's own carry (a confirm, a decline, another device), carries the
// links itself, and the import's carry then has nothing left to do.
func TestATablePublishedInTheWindowCarries(t *testing.T) {
	c := carryCast(t)
	confirm(t, c, c.a, 1, "grace")
	reimport(t, c, []chronicleAuthor{{Name: "ada"}, {Name: "grace", Avatar: graceAvatar}, {Name: "linus"}}, []string{"111", "333", "222"}, "1000")
	if err := c.o.publishNextTable("g1", func(*linkTable, chronicleManifest) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if linkedTo(c.o, 1) != c.alice.Fingerprint() {
		t.Fatal("a table published before the carry lost grace's link")
	}
	if got, err := c.o.carryLinksNow("g1"); err != nil || got != (LinkCarry{}) {
		t.Fatalf("the import's carry after the window: %+v %v", got, err)
	}
}

// Another Discord server's export: nothing is carried.
func TestNoCarryFromAnotherServer(t *testing.T) {
	c := carryCast(t)
	confirm(t, c, c.a, 1, "grace")
	reimport(t, c, []chronicleAuthor{{Name: "ada"}, {Name: "grace", Avatar: graceAvatar}, {Name: "linus"}}, []string{"111", "333", "222"}, "2000")
	got, err := c.o.carryLinksNow("g1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Carried != 0 || got.Dropped != 1 || linkedTo(c.o, 1) != "" {
		t.Fatalf("carried across servers: %+v", got)
	}
}

// A device of the owner without the new archive's author map refuses to
// sign a table that would drop the links, rather than dropping them.
func TestNoMapNoCarryNoLoss(t *testing.T) {
	c := carryCast(t)
	confirm(t, c, c.a, 1, "grace")
	reimport(t, c, []chronicleAuthor{{Name: "ada"}, {Name: "grace", Avatar: graceAvatar}, {Name: "linus"}}, []string{"111", "333", "222"}, "1000")
	saveMap(t, c.o, authorMap{Chronicle: "someone-else", Authors: nil}) // as a device that never had it
	err := c.o.publishNextTable("g1", func(*linkTable, chronicleManifest) error { return nil })
	if !errors.Is(err, errCarryUndecided) {
		t.Fatalf("published without being able to carry: %v", err)
	}
	tab, _ := decodeLinkTable(tableRaw(t, c.o))
	if len(tab.Links) != 1 {
		t.Fatal("the held table lost its links")
	}
}

// Review 24: a member who claims again after a re-import, from a device that
// does not hold the old archive, has his old request (carried to the new
// index) and the new one on the owner's device; his own earlier request is
// no conflict with the new one.
func TestAMembersSecondClaimDoesNotBlockItself(t *testing.T) {
	c := carryCast(t)
	c.claim(t, c.a, 1, "grace")
	raw := reimport(t, c, []chronicleAuthor{{Name: "ada"}, {Name: "grace", Avatar: graceAvatar}, {Name: "linus"}}, []string{"111", "333", "222"}, "1000")
	// Alice on a new device, which holds only the new archive and so does
	// not see her old request.
	fresh := linkSvc(t, c.alice, c.owner, raw, c.owner, c.alice, c.bob, c.mallory)
	r, err := fresh.ChronicleLinkClaim("g1", chronicleIDOf(raw), 1, "grace")
	if err != nil {
		t.Fatal(err)
	}
	if !c.o.ingestLinkClaim("g1", claimRaw(t, fresh, r.ClaimID)) {
		t.Fatal("the owner refused the new claim")
	}
	if n := len(c.o.pendingClaims("g1")); n != 2 {
		t.Fatalf("pending %d, want the carried request and the new one", n)
	}
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(r.ClaimID), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatalf("the member's own earlier request blocked the confirm: %v", err)
	}
}
