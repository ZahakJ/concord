package app

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/store"
)

// Review 15, Q1. Claims are stored by claim id alone. A member who sees
// Alice's claim signs his own with the same id; a device that hears his first
// refuses hers, and his own withdrawal then spends the id for good.
func TestReview15AClaimIDCanBeSquatted(t *testing.T) {
	c := newLinkCast(t)
	res, err := c.a.ChronicleLinkClaim("g1", c.chronID(), 0, "")
	if err != nil {
		t.Fatal(err)
	}
	alices := claimRaw(t, c.a, res.ClaimID)

	// Mallory's claim on another author, with Alice's claim id.
	m, _, _ := c.b.guildChronicle("g1")
	a := m.Authors[2]
	ph := portraitHash(a.Avatar)
	mc := linkClaim{V: 1, Guild: "g1", ID: res.ClaimID, Key: c.mallory.PublicKey(), Name: a.Name,
		Portrait: hex.EncodeToString(ph[:]), Chronicle: c.chronID(), Author: 2, At: time.Now().Unix()}
	mc.Sig = c.mallory.Sign(mc.signingBytes())
	mraw, _ := json.Marshal(mc)

	// The owner hears Mallory's first (he synced from Mallory's device).
	if !c.o.ingestLinkClaim("g1", mraw) {
		t.Fatal("Mallory's claim was refused")
	}
	if !c.o.ingestLinkClaim("g1", alices) {
		t.Fatal("Alice's claim was refused because Mallory's holds the same id")
	}
	// Mallory withdraws his; Alice's must stay in the queue.
	u := linkUnlink{V: 1, Guild: "g1", Key: c.mallory.PublicKey(), Kind: evHand, Evidence: res.ClaimID}
	u.Sig = c.mallory.Sign(u.signingBytes())
	uraw, _ := json.Marshal(u)
	if !c.o.ingestLinkUnlink("g1", uraw) {
		t.Fatal("Mallory's unlink was refused")
	}
	q, _ := c.o.ChronicleLinkQueue("g1")
	if len(q) != 1 || q[0].Member != c.alice.Fingerprint() {
		t.Fatalf("after Mallory's withdrawal the queue should hold Alice's claim alone: %+v", q)
	}
}

// Review 15, Q2, as decided in review 16: the owner's unlink lasts until he
// restores it. The same acceptance signature in a later edition links the
// member again on every client, with no new claim. A member who wants it
// ended for good uses Leave this persona (TestChronLinkLeaveAfterOwnerUnlinkIsFinal).
func TestReview15TheOwnerCanRelinkAfterHisOwnUnlink(t *testing.T) {
	c := newLinkCast(t)
	r := c.claim(t, c.a, 0, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(r.ClaimID), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	first, err := decodeLinkTable(tableRaw(t, c.o))
	if err != nil {
		t.Fatal(err)
	}
	c.b.ingestLinkTable("g1", tableRaw(t, c.o))
	if err := c.o.ChronicleLinkRemove("g1", 0); err != nil {
		t.Fatal(err)
	}
	c.b.ingestLinkTable("g1", tableRaw(t, c.o))
	if linkedTo(c.b, 0) != "" {
		t.Fatal("the unlink did not reach Bob")
	}
	again := first
	again.Seq = 3
	raw, err := encodeLinkTable(again, c.owner.Sign)
	if err != nil {
		t.Fatal(err)
	}
	c.b.ingestLinkTable("g1", raw)
	// The agreed design (MIGRATION-DISCORD 2.8): the owner's unlink lasts
	// until he restores it, so this edition links Alice again.
	if linkedTo(c.b, 0) != c.alice.Fingerprint() {
		t.Fatal("an edition restoring the owner's own unlink did not link Alice again")
	}
}

// Review 15, Q3. Unlinks are capped per guild and never evicted. With the cap
// full, a linked member's own withdrawal is refused by her own client and by
// every other.
func TestReview15AFullUnlinkTableBlocksALeave(t *testing.T) {
	c := newLinkCast(t)
	r := c.claim(t, c.a, 0, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(r.ClaimID), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	table := tableRaw(t, c.o)
	c.a.ingestLinkTable("g1", table)
	c.b.ingestLinkTable("g1", table)
	// 512 accounts with 16 unlinks each: what 512 joins with fresh keys leave behind.
	for _, s := range []*Service{c.a, c.b} {
		fillUnlinkTable(t, s, "g1")
	}
	if err := c.a.ChronicleLinkWithdraw("g1", r.ClaimID); err != nil {
		t.Fatalf("Alice's withdrawal was refused with the unlink table full: %v", err)
	}
	u := linkUnlink{V: 1, Guild: "g1", Key: c.alice.PublicKey(), Kind: evHand, Evidence: r.ClaimID}
	u.Sig = c.alice.Sign(u.signingBytes())
	uraw, _ := json.Marshal(u)
	if !c.b.ingestLinkUnlink("g1", uraw) {
		t.Fatal("Bob refused Alice's withdrawal with the unlink table full")
	}
	if got := linkedTo(c.b, 0); got != "" {
		t.Fatalf("Bob still shows the persona linked to %s", got)
	}
}

// Review 15, Q4. Ownership goes A, B, A. A device holding B's table takes any
// table of A's whatever its seq, so anyone can replay an old edition of A's
// and bring back a link A had removed.
func TestReview15AnOldEditionReturnsAfterOwnershipComesBack(t *testing.T) {
	c := newLinkCast(t)
	r := c.claim(t, c.a, 0, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(r.ClaimID), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	old := tableRaw(t, c.o) // A's edition 1: Alice linked
	c.b.ingestLinkTable("g1", old)
	if err := c.o.ChronicleLinkRemove("g1", 0); err != nil {
		t.Fatal(err)
	}
	c.b.ingestLinkTable("g1", tableRaw(t, c.o)) // A's edition 2: unlinked
	setOwner := func(fpr string) {
		st := newGuildState()
		st.owner = fpr
		c.b.mu.Lock()
		c.b.govState["g1"] = st
		c.b.mu.Unlock()
		c.b.bumpLinkVersion()
	}
	setOwner(c.mallory.Fingerprint()) // B owns the guild for a while and signs an edition
	bt := linkTable{V: 1, Guild: "g1", Chronicle: c.chronID(), Seq: 3,
		Signer: c.mallory.Fingerprint(), SignerKey: c.mallory.PublicKey(), Links: []linkEntry{}}
	braw, _ := encodeLinkTable(bt, c.mallory.Sign)
	if !c.b.ingestLinkTable("g1", braw) {
		t.Fatal("the new owner's table was refused")
	}
	setOwner(c.owner.Fingerprint()) // and hands it back
	if c.b.ingestLinkTable("g1", old) {
		t.Fatal("an edition older than one already seen from that owner was stored")
	}
	if got := linkedTo(c.b, 0); got != "" {
		t.Fatalf("the replayed edition linked %s again", got)
	}
}

// fillUnlinkTable fills a guild's unlink table to the cap, as 512 accounts
// with 16 unlinks each (what 512 joins with fresh keys leave behind), in one
// transaction: 8192 capped inserts one commit at a time take minutes under
// -race. It then checks the table really is full: the next capped unlink is
// refused.
func fillUnlinkTable(t *testing.T, s *Service, guild string) {
	t.Helper()
	rows := make([]store.LinkUnlinkRow, maxLinkUnlinksPerGuild)
	for i := range rows {
		rows[i] = store.LinkUnlinkRow{GuildID: guild, KeyFpr: fmt.Sprintf("sybil-%d", i/16),
			Kind: evHand, Evidence: fmt.Sprintf("%032x", i), Raw: []byte("x")}
	}
	if err := s.store.SeedLinkUnlinksForTest(rows); err != nil {
		t.Fatal(err)
	}
	ok, err := s.store.SaveLinkUnlink(store.LinkUnlinkRow{GuildID: guild, KeyFpr: "sybil-extra",
		Kind: evHand, Evidence: "extra", Raw: []byte("x")}, maxLinkUnlinksPerAccount, maxLinkUnlinksPerGuild)
	if err != nil || ok {
		t.Fatalf("the seeded unlink table is not full: %v %v", ok, err)
	}
}
