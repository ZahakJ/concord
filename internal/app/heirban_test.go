package app

import (
	"context"
	"testing"

	"github.com/ZahakJ/concord/internal/identity"
)

// TestBanBetweenSetHeirAndClaimHolds is the gap check for an owner's ban on
// the heir dated between set_heir and the heir's claim, reaching a device
// only after the claim was folded and pinned there (the device caught up).
// The ban is not an ownership op, so no pin refuses it, and it folds in its
// place: the claim after it is void, the founder still owns the guild and the
// heir stays banned. By the live path and by a sync backfill alike.
//
// The same bytes are what a dethroned founder could sign after a claim, dated
// before it: nothing in the op tells the two apart, so this ban holding is
// also a founder undoing a claim (docs/DESIGN.md, ops naming the log head).
func TestBanBetweenSetHeirAndClaimHolds(t *testing.T) {
	for _, live := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		s := startServiceDir(t, ctx, t.TempDir())
		g, err := s.CreateGuild("succession")
		if err != nil {
			t.Fatal(err)
		}
		founder := s.id
		heir := mustID(t)
		heirFpr := identity.FingerprintOf(heir.PublicKey())
		base := s.nextGovSeq(g.ID)
		s.mu.Lock()
		s.govOps[g.ID] = append(s.govOps[g.ID],
			setHeirOp(founder, base, heirFpr),
			claimHeirOp(heir, base+2))
		s.rebuildGovStateLocked(g.ID)
		s.mu.Unlock()
		s.markGovCaughtUp(g.ID)
		if s.effectiveOwner(g.ID) != heirFpr {
			t.Fatalf("live=%v: the claim did not move the guild", live)
		}
		s.mu.RLock()
		pinned := len(s.ownerPins[g.ID]) > 0
		s.mu.RUnlock()
		if !pinned {
			t.Fatalf("live=%v: the claim was not pinned", live)
		}

		ban := banOp(founder, base+1, "ban", heirFpr)
		if n := s.ingestGovOps(g.ID, []govOp{ban}, live); n != 1 {
			t.Fatalf("live=%v: the ban was refused (%d taken)", live, n)
		}
		if got := s.effectiveOwner(g.ID); got != founder.Fingerprint() {
			t.Fatalf("live=%v: owner after the ban = %q, want the founder", live, got)
		}
		if !s.isBanned(g.ID, heirFpr) {
			t.Fatalf("live=%v: the ban on the heir does not hold after the claim", live)
		}
		// The designation stands (the ban voided the claim, not the naming),
		// and cannot be cashed while the ban stands.
		if s.GuildHeir(g.ID) != heirFpr {
			t.Fatalf("live=%v: heir now %q", live, s.GuildHeir(g.ID))
		}
	}
}
