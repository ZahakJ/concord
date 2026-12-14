package app

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// A re-import mints a new archive. The owner's links are carried to it where
// the member's own signature still verifies (same name, same portrait
// bytes), at the persona's new index, with the member's acceptance carried
// byte for byte; a persona whose portrait changed is dropped, not re-signed.
// A pending claim made against the old archive reaches the owner's queue at
// the new index.
func TestReimportCarriesLinksItCanHonestly(t *testing.T) {
	c := newLinkCast(t)
	ra := c.claim(t, c.a, 1, "grace") // Alice is grace
	rb := c.claim(t, c.b, 2, "linus") // Bob is linus
	for _, r := range []LinkClaimResult{ra, rb} {
		if err := c.o.ChronicleLinkConfirm("g1", c.holder(r.ClaimID), r.ClaimID, basisWord, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	pend, err := c.o.ChronicleLinkClaim("g1", c.chronID(), 0, "ada") // the owner's own, left pending
	if err != nil {
		t.Fatal(err)
	}
	_ = pend
	oldID := c.chronID()
	oldM, _ := c.o.chronicleByID("g1", oldID)
	before, _ := decodeLinkTable(tableRaw(t, c.o))

	// The same server exported again: grace unchanged but now first, linus
	// with a new portrait, ada last.
	time.Sleep(time.Until(time.Unix(time.Now().Unix()+1, 0)))
	authors := []chronicleAuthor{
		{Name: "grace", Avatar: "data:image/png;base64," + strings.Repeat("A", 200)},
		{Name: "linus", Avatar: "data:image/png;base64," + strings.Repeat("B", 200)},
		{Name: "ada"},
	}
	chans := []chronicleChannel{{ID: "src-general", Name: "general", Type: "text"}}
	msgs := map[string][]chronicleMessage{"src-general": {
		{ID: "m1", Author: 0, Nano: 1_300_000_000_000_000_000, Content: "hello"},
		{ID: "m2", Author: 1, Nano: 1_300_000_001_000_000_000, Content: "hi"},
		{ID: "m3", Author: 2, Nano: 1_300_000_002_000_000_000, Content: "hey"},
	}}
	raw, chunks, err := c.o.buildChronicle("g1", "the old forum", "again", chans, authors, msgs, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.o.AttachChronicle("g1", raw, chunks); err != nil {
		t.Fatal(err)
	}
	if _, id, _ := c.o.guildChronicle("g1"); id == oldID {
		t.Fatal("the new archive is not current")
	}

	got, err := c.o.carryLinksOver("g1", oldID, oldM, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Carried != 1 || got.Dropped != 1 {
		t.Fatalf("carried %+v, want 1 carried and linus dropped", got)
	}
	if linkedTo(c.o, 0) != c.alice.Fingerprint() {
		t.Fatal("grace's link was not carried to her new index")
	}
	if linkedTo(c.o, 1) != "" {
		t.Fatal("a persona whose portrait changed kept its link")
	}
	after, _ := decodeLinkTable(tableRaw(t, c.o))
	if after.Chronicle == oldID || after.Seq <= before.Seq {
		t.Fatalf("the table was not re-issued for the new archive: %+v", after)
	}
	var was, now []byte
	for _, e := range before.Links {
		if e.Author == 1 {
			was = e.Evidence[0].Accept
		}
	}
	for _, e := range after.Links {
		if e.Author == 0 {
			now = e.Evidence[0].Accept
		}
	}
	if len(was) == 0 || !bytes.Equal(was, now) {
		t.Fatal("the member's acceptance was not carried byte for byte")
	}

	// Alice's client, given the new archive and table, sees the link itself.
	if !c.a.ingestChronicle("g1", raw) || !c.a.ingestLinkTable("g1", tableRaw(t, c.o)) {
		t.Fatal("Alice's client refused the new archive or table")
	}
	if linkedTo(c.a, 0) != c.alice.Fingerprint() {
		t.Fatal("Alice's client does not verify the carried link")
	}

	// The owner's pending claim on ada, made against the old archive, is in
	// the queue at ada's new index.
	q := c.o.pendingClaims("g1")
	if len(q) != 1 || q[0].Claim.Author != 2 || q[0].Claim.Name != "ada" {
		t.Fatalf("pending after the re-import: %+v", q)
	}
}
