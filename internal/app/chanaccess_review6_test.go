package app

import (
	"context"
	"testing"
)

// Sixth review H1, H2 (the reviewer's scenario, with the outcome it asks
// for): after the user keeps the owner the device knew, further backdated
// handovers by the same signer are refused without a new dispute, the real
// owner stays, and there is no way out of a dispute that drops the pins.
func TestSecReview6DisputeRepeatAndReask(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, _ := guildOf(t, ctx, 3)
	owner, newOwner, dev := svcs[0], svcs[1], svcs[2]
	nF, dF := newOwner.id.Fingerprint(), dev.id.Fingerprint()
	owner.mu.RLock()
	seq := owner.highestSeqBySignerLocked(guildID, owner.id.Fingerprint())
	owner.mu.RUnlock()
	dev.markGovCaughtUp(guildID)
	real := signOp(owner.id, govOp{Seq: seq + 10, Type: "transfer_owner", Target: nF})
	if n := dev.ingestGovOps(guildID, []govOp{real}, false); n != 1 || dev.effectiveOwner(guildID) != nF {
		t.Fatal("setup: the real handover")
	}
	bogus := signOp(owner.id, govOp{Seq: seq + 1, Type: "transfer_owner", Target: dF})
	dev.ingestGovOps(guildID, []govOp{bogus}, false)
	if !dev.accessDisputed(guildID) {
		t.Fatal("the first rewrite raised no dispute")
	}
	if err := dev.ResolveOwnerConflict(guildID); err != nil || dev.accessDisputed(guildID) {
		t.Fatalf("keep did not clear the dispute (%v)", err)
	}
	dev.mu.RLock()
	n0 := dev.ownerConflictN
	dev.mu.RUnlock()
	for i := uint64(2); i <= 5; i++ {
		b := signOp(owner.id, govOp{Seq: seq + i, Type: "transfer_owner", Target: dF})
		h := signOp(owner.id, govOp{Seq: seq + i, Type: "set_heir", Target: dF, Time: int64(seq+i) - 1})
		if n := dev.ingestGovOps(guildID, []govOp{b, h}, false); n != 0 {
			t.Fatalf("round %d: a rewrite against a settled pin was taken", i)
		}
		if dev.accessDisputed(guildID) || dev.effectiveOwner(guildID) != nF {
			t.Fatalf("round %d: disputed=%v, owner moved=%v", i, dev.accessDisputed(guildID), dev.effectiveOwner(guildID) != nF)
		}
	}
	dev.mu.RLock()
	n1 := dev.ownerConflictN
	dev.mu.RUnlock()
	if n1 != n0 || dev.OwnerConflict(guildID) != 0 {
		t.Fatal("a settled pin raised the conflict again")
	}
	// Settled survives a restart (from the store).
	dev.mu.Lock()
	dev.ownerPins = nil
	refused, quiet := dev.rewritesPinLocked(guildID, signOp(owner.id, govOp{Seq: seq + 7, Type: "transfer_owner", Target: dF}), false)
	dev.mu.Unlock()
	if !refused || !quiet {
		t.Fatal("the settled pin did not hold after a reload")
	}
}
