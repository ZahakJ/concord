package app

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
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
	if c.o.ingestLinkClaim("g1", alices) {
		t.Skip("fixed: two keys may hold claims with one id")
	}
	q, _ := c.o.ChronicleLinkQueue("g1")
	if len(q) != 1 || q[0].Member != c.mallory.Fingerprint() {
		t.Fatalf("queue: %+v", q)
	}
	// Mallory withdraws his: the id is spent, and Alice's can never be stored.
	u := linkUnlink{V: 1, Guild: "g1", Key: c.mallory.PublicKey(), Kind: evHand, Evidence: res.ClaimID}
	u.Sig = c.mallory.Sign(u.signingBytes())
	uraw, _ := json.Marshal(u)
	if !c.o.ingestLinkUnlink("g1", uraw) {
		t.Fatal("Mallory's unlink was refused")
	}
	if c.o.ingestLinkClaim("g1", alices) {
		t.Fatal("unexpected: Alice's claim stored after the squat was withdrawn")
	}
	q, _ = c.o.ChronicleLinkQueue("g1")
	t.Logf("Q1 reproduced: the owner's queue holds %d claims; Alice's claim %s is refused for good", len(q), res.ClaimID)
}

// Review 15, Q2. The owner's unlink is not final: the same acceptance
// signature goes back into a later edition and every client links the member
// again, with no new claim. Decided: this is the documented behaviour (the
// owner's unlink lasts until he restores it, MIGRATION-DISCORD 2.8); a member
// who wants it ended for good uses Leave this persona, which the next test
// file checks holds against any edition.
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
	if linkedTo(c.b, 0) != c.alice.Fingerprint() {
		t.Skip("fixed: evidence the owner removed does not link again")
	}
	t.Log("Q2 reproduced: after the owner's unlink, an edition carrying the old evidence links Alice again on Bob's client")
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
		for i := 0; i < maxLinkUnlinksPerGuild; i++ {
			ok, err := s.store.SaveLinkUnlink(store.LinkUnlinkRow{GuildID: "g1", KeyFpr: fmt.Sprintf("sybil-%d", i/16),
				Kind: evHand, Evidence: fmt.Sprintf("%032x", i), Raw: []byte("x")}, maxLinkUnlinksPerAccount, maxLinkUnlinksPerGuild)
			if err != nil || !ok {
				t.Fatalf("fill %d: %v %v", i, ok, err)
			}
		}
	}
	err := c.a.ChronicleLinkWithdraw("g1", r.ClaimID)
	if err == nil {
		t.Skip("fixed: a withdrawal of living evidence is stored whatever the cap")
	}
	u := linkUnlink{V: 1, Guild: "g1", Key: c.alice.PublicKey(), Kind: evHand, Evidence: r.ClaimID}
	u.Sig = c.alice.Sign(u.signingBytes())
	uraw, _ := json.Marshal(u)
	if c.b.ingestLinkUnlink("g1", uraw) {
		t.Fatal("unexpected: Bob stored it")
	}
	if linkedTo(c.b, 0) != identity.FingerprintOf(c.alice.PublicKey()) {
		t.Fatal("unexpected: link gone")
	}
	t.Logf("Q3 reproduced: Alice's withdrawal fails (%v) and Bob still shows her linked", err)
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
	if !c.b.ingestLinkTable("g1", old) {
		t.Skip("fixed: an edition older than one already seen from that owner is refused")
	}
	if linkedTo(c.b, 0) != c.alice.Fingerprint() {
		t.Fatal("unexpected: replay stored but no link")
	}
	t.Log("Q4 reproduced: A's edition 1, replayed by anyone, links Alice again after A had unlinked her")
}
