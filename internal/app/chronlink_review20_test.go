package app

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/store"
)

// Review 16, R1. With the declined list full of fresh entries the owner can
// decline nothing, and a pending claim he cannot decline blocks every other
// claim on that persona.
func TestReview16AFullDeclinedListStallsAContestedPersona(t *testing.T) {
	c := newLinkCast(t)
	now := time.Now().Unix()
	// 256 fresh declines: 64 accounts turned down four times each, or one
	// account turned down 256 times.
	full := linkTable{V: 1, Guild: "g1", Chronicle: c.chronID(), Seq: 1,
		Signer: c.owner.Fingerprint(), SignerKey: c.owner.PublicKey(), Links: []linkEntry{}}
	for i := 0; i < maxLinkDeclined; i++ {
		full.Declined = append(full.Declined, linkDecline{Member: c.mallory.Fingerprint(), ID: fmt.Sprintf("%032x", i+1), At: now})
	}
	raw, err := encodeLinkTable(full, c.owner.Sign)
	if err != nil {
		t.Fatal(err)
	}
	if !c.o.ingestLinkTable("g1", raw) {
		t.Fatal("the full table was refused")
	}
	// Mallory asks for the persona Alice is about to ask for.
	m, _, _ := c.o.guildChronicle("g1")
	a := m.Authors[0]
	ph := portraitHash(a.Avatar)
	mc := linkClaim{V: 1, Guild: "g1", ID: fmt.Sprintf("%032x", 9999), Key: c.mallory.PublicKey(), Name: a.Name,
		Portrait: hex.EncodeToString(ph[:]), Chronicle: c.chronID(), Author: 0, At: now}
	mc.Sig = c.mallory.Sign(mc.signingBytes())
	mraw, _ := json.Marshal(mc)
	if !c.o.ingestLinkClaim("g1", mraw) {
		// R1: an account with 8 or more fresh declines can make no new claim.
		t.Skip("fixed: an account declined 8 times in 90 days cannot claim the contested persona")
	}
	r := c.claim(t, c.a, 0, "")
	declineErr := c.o.ChronicleLinkDecline("g1", c.mallory.Fingerprint(), mc.ID)
	if declineErr == nil {
		t.Skip("fixed: a full list still lets the owner clear a claim")
	}
	confirmErr := c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), r.ClaimID, basisWord, "", "")
	if confirmErr == nil {
		t.Skip("fixed: Alice can be confirmed while Mallory's claim stands")
	}
	t.Logf("R1 reproduced: decline: %v; confirm Alice: %v", declineErr, confirmErr)
}

// Review 16, R2. A claim past its 90 days is spent, durably, by whichever
// device reads the queue, and the claimant's own list then says nothing of it.
func TestReview16AnExpiredClaimVanishesForItsClaimant(t *testing.T) {
	c := newLinkCast(t)
	m, _, _ := c.a.guildChronicle("g1")
	a := m.Authors[0]
	ph := portraitHash(a.Avatar)
	old := time.Now().Unix() - maxLinkClaimAge - 60
	cl := linkClaim{V: 1, Guild: "g1", ID: fmt.Sprintf("%032x", 7), Key: c.alice.PublicKey(), Name: a.Name,
		Portrait: hex.EncodeToString(ph[:]), Chronicle: c.chronID(), Author: 0, At: old}
	cl.Sig = c.alice.Sign(cl.signingBytes())
	raw, _ := json.Marshal(cl)
	// As Alice's device holds it: made 90 days ago, still unanswered.
	if ok, err := c.a.store.SaveLinkClaim(store.LinkClaimRow{ClaimID: cl.ID, GuildID: "g1", KeyFpr: c.alice.Fingerprint(), Raw: raw, Created: old}, 4, 256); err != nil || !ok {
		t.Fatalf("seed: %v %v", ok, err)
	}
	_ = c.a.store.KeepOwnLinkClaim("g1", cl.ID, raw, old)
	mine, err := c.a.ChronicleLinkMine("g1")
	if err != nil {
		t.Fatal(err)
	}
	if len(mine) != 0 {
		t.Skipf("fixed: the claimant is told (%+v)", mine)
	}
	t.Logf("R2 reproduced: Alice's list is empty; spent mark on her device: %q", c.a.store.LinkSpent("g1", c.alice.Fingerprint(), cl.ID))
}
