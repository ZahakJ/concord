package app

import (
	"context"
	"testing"
)

// Fifth review G2 (the reviewer's repro, kept as a fact of the fold): a
// former owner's op dated inside their old reign is held, and closes the
// channel; what limits it is on the owner's side (late, not in "Keep all",
// Discard), tested in TestSecReview4ResignOnlyWhatWasHeld.
func TestSecReview5ExOwnerClosesOpenChannel(t *testing.T) {
	w := newWorld(t, 3)
	alice := w.ids[0]
	bF, other := w.fps[1], w.fps[2]
	ops := []govOp{signOp(alice, govOp{Seq: 5, Type: "transfer_owner", Target: bF})}
	junk := ChanACL{View: AccessRule{Mode: accessOnly, AllowPeople: []string{w.fps[0]}}, Send: AccessRule{Mode: accessOpen}}
	st := replayIn(alice, append(ops, accessOp(alice, 4, testGuild, "general", junk)))
	if !st.held("general") || st.CanSee("general", other) || st.CanSee("general", w.fps[0]) {
		t.Fatal("a former owner's late op was not held closed")
	}
	// G1 fold: disputed, every named channel is closed to everyone, the
	// owner included.
	st.disputeAccess(append(ops, accessOp(alice, 4, testGuild, "general", junk)), govOp.verifySig)
	if st.CanSee("general", bF) || !st.ChannelRestricted("general") {
		t.Fatal("a disputed fold let the owner read a held channel")
	}
}

// Fifth review G1: in a guild of more than two members, one responder is not
// enough to call the log caught up.
func TestSecReview5CatchUpNeedsTwoResponders(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, _ := guildOf(t, ctx, 3)
	owner, joiner, third := svcs[0], svcs[1], svcs[2]
	joiner.mu.Lock()
	delete(joiner.govCaughtUp, guildID)
	delete(joiner.govResponders, guildID)
	joiner.mu.Unlock()
	caught := func() bool {
		joiner.mu.RLock()
		defer joiner.mu.RUnlock()
		return joiner.govCaughtUp[guildID]
	}
	joiner.noteGovResponder(guildID, owner.id.Fingerprint())
	joiner.noteGovResponder(guildID, owner.id.Fingerprint())
	joiner.noteGovResponder(guildID, joiner.id.Fingerprint())
	joiner.maybeGovCaughtUp(guildID)
	if caught() {
		t.Fatal("one responder made a three-member guild caught up")
	}
	joiner.noteGovResponder(guildID, third.id.Fingerprint())
	joiner.maybeGovCaughtUp(guildID)
	if !caught() {
		t.Fatal("two responders did not")
	}
}
