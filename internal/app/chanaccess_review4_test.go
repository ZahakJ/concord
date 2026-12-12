package app

import (
	"context"
	"testing"
	"time"
)

// Fourth review F1 (the reviewer's repro, kept): a device that has not yet
// caught up meets a founder's later-dated bogus handover before the real,
// earlier one. It must not pin the bogus one: when the real one arrives the
// fold re-judges, and the real one wins. Once caught up, a rewrite of the
// real one is refused.
func TestSecReview4PinCapturesOnFirstSight(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, _ := guildOf(t, ctx, 3)
	owner, joiner, third := svcs[0], svcs[1], svcs[2]
	realTo, bogusTo := joiner.id.Fingerprint(), third.id.Fingerprint()
	real := signOp(owner.id, govOp{Seq: 50, Type: "transfer_owner", Target: realTo})
	bogus := signOp(owner.id, govOp{Seq: 9999, Type: "transfer_owner", Target: bogusTo})

	// Control: on a device that has the real one first, the bogus one
	// changes nothing.
	third.ingestGovOps(guildID, []govOp{real}, false)
	third.ingestGovOps(guildID, []govOp{bogus}, true)
	if got := third.effectiveOwner(guildID); got != realTo {
		t.Fatal("control: the bogus handover moved the guild")
	}
	// The joiner, fresh (no sync round completed since it joined), hears the
	// bogus one live first, then syncs the real one.
	joiner.mu.Lock()
	delete(joiner.govCaughtUp, guildID)
	joiner.mu.Unlock()
	joiner.ingestGovOps(guildID, []govOp{bogus}, true)
	if n := joiner.ingestGovOps(guildID, []govOp{real}, false); n != 1 {
		t.Fatal("the real handover was refused on a device not yet caught up")
	}
	if got := joiner.effectiveOwner(guildID); got != realTo || joiner.OwnerConflict(guildID) != 0 {
		t.Fatal("the bogus handover stood")
	}
	// Caught up: the real one is pinned, and a rewrite of it is refused.
	joiner.markGovCaughtUp(guildID)
	back := signOp(owner.id, govOp{Seq: 49, Type: "transfer_owner", Target: bogusTo})
	if n := joiner.ingestGovOps(guildID, []govOp{back}, false); n != 0 || joiner.effectiveOwner(guildID) != realTo {
		t.Fatal("a caught-up device took a backdated handover")
	}
}

// Fourth review F3, F4: a new owner's device signs again on its own only what
// it already held when it folded the handover, with the flag off too; a
// record that arrived with the handover waits for the owner, who sees it
// listed and confirms it. A held item that changed before signing is not
// signed.
func TestSecReview4ResignOnlyWhatWasHeld(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, bot, guildID, ch := restrictedTrio(t, ctx)
	bF, mF := bot.id.Fingerprint(), member.id.Fingerprint()
	waitUntil(t, 10*time.Second, func() bool { return member.IsMarkedBot(guildID, bF) }, "the member never saw the bot mark")
	prev := chanAccessEnabled
	chanAccessEnabled = false
	t.Cleanup(func() { chanAccessEnabled = prev })

	owner.mu.RLock()
	seq := owner.highestSeqBySignerLocked(guildID, owner.id.Fingerprint())
	owner.mu.RUnlock()
	grabACL := ChanACL{View: AccessRule{Mode: accessOnly, AllowPeople: []string{owner.id.Fingerprint()}}, Send: AccessRule{Mode: accessOpen}}
	member.markGovCaughtUp(guildID) // it knows what it holds (snapshot)
	grab := accessOp(owner.id, seq+1, guildID, "x-channel", grabACL)
	grab2 := accessOp(owner.id, seq+1, guildID, "y-channel", grabACL)
	transfer := signOp(owner.id, govOp{Seq: seq + 2, Type: "transfer_owner", Target: mF})
	if n := member.ingestGovOps(guildID, []govOp{grab, grab2, transfer}, false); n != 3 {
		t.Fatalf("took %d of 3 ops", n)
	}
	waitUntil(t, 20*time.Second, func() bool {
		member.mu.RLock()
		defer member.mu.RUnlock()
		st := member.govState[guildID]
		return !st.held(ch) && st.ChannelRestricted(ch) && st.Bots[bF]
	}, "the new owner never re-signed what it held before the handover")
	time.Sleep(500 * time.Millisecond)
	member.mu.RLock()
	stillHeld := member.govState[guildID].held("x-channel")
	member.mu.RUnlock()
	if !stillHeld {
		t.Fatal("a record that arrived with the handover was signed without asking")
	}
	h := member.HeldAccessOf(guildID)
	if len(h.Channels) != 2 || h.Channels[0].ID != "x-channel" || h.Channels[0].Rule == "" || !h.Channels[0].Late || !h.Channels[1].Late {
		t.Fatalf("held list %+v", h)
	}
	if v := member.ChannelAccess(guildID, ch, nil); v.HeldAll == nil || len(v.HeldAll.Channels) != 2 {
		t.Fatal("the owner's editor does not list the held channels")
	}
	// Review G2: the owner is told, and "Keep all" leaves late records out.
	if member.HeldLate(guildID) != 2 {
		t.Fatalf("late count %d", member.HeldLate(guildID))
	}
	if n, err := member.ConfirmHeld(guildID, ""); err != nil || n != 0 {
		t.Fatalf("keep all signed %d late records (%v)", n, err)
	}
	if err := member.DiscardHeld(guildID, "y-channel"); err != nil {
		t.Fatal(err)
	}
	member.mu.RLock()
	yst := member.govState[guildID]
	member.mu.RUnlock()
	if yst.held("y-channel") || yst.ChannelRestricted("y-channel") {
		t.Fatal("discard did not sign the channel open")
	}
	// F4: an item whose value changed is not signed.
	if n, err := member.resignHeld(guildID, []resignItem{{channel: "x-channel", acl: "stale"}}); err != nil || n != 0 {
		t.Fatalf("signed a changed record (%d, %v)", n, err)
	}
	if n, err := member.ConfirmHeld(guildID, "x-channel"); err != nil || n != 1 {
		t.Fatalf("confirm: %d, %v", n, err)
	}
	member.mu.RLock()
	st := member.govState[guildID]
	member.mu.RUnlock()
	if st.held("x-channel") || !st.ChannelRestricted("x-channel") {
		t.Fatal("the confirmed record did not replace the held one")
	}
	if _, err := bot.ConfirmHeld(guildID, ""); err == nil {
		t.Fatal("a non-owner confirmed held access")
	}
}
