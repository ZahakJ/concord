package app

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// A code from "Invite by link" is good once. The second account to present
// it is refused by the inviter, whatever its client does, and the DM stays a
// conversation between two people.
func TestLinkDMCodeIsGoodOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, first, second := startService(t, ctx), startService(t, ctx), startService(t, ctx)

	code, err := owner.NewDMInvite()
	if err != nil {
		t.Fatal(err)
	}
	g, err := first.JoinViaInvite(code)
	if err != nil {
		t.Fatalf("first redeemer: %v", err)
	}
	waitMemberCount(t, 60*time.Second, g.ID, 2, owner)

	_, err = second.JoinViaInvite(code)
	if err == nil || !strings.Contains(err.Error(), linkDMUsedRefusal) {
		t.Fatalf("second redeemer: err = %v, want %q", err, linkDMUsedRefusal)
	}
	if tracked(second, g.ID) {
		t.Fatal("the second redeemer holds the DM")
	}
	if n, _ := owner.MemberCount(g.ID); n != 2 {
		t.Fatalf("the DM holds %d members, want 2", n)
	}

	// The first redeemer coming again (a retry, a heal) is still let in.
	if _, err := first.JoinViaInvite(code); err != nil {
		t.Fatalf("first redeemer again: %v", err)
	}

	// A claim handed back or lost while the first redeemer is seated does
	// not reopen the code: the seat is what says it was used.
	owner.dmInviteMu.Lock()
	owner.linkDMs[g.ID] = ""
	owner.dmInviteMu.Unlock()
	if _, err := second.JoinViaInvite(code); err == nil {
		t.Fatal("a lost claim let a second redeemer in")
	}
}

// Two accounts redeeming the same code at once: exactly one gets in.
func TestLinkDMCodeRaceAdmitsOne(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, a, b := startService(t, ctx), startService(t, ctx), startService(t, ctx)

	code, gid, err := owner.newDMInvite()
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, s := range []*Service{a, b} {
		wg.Add(1)
		go func(i int, s *Service) {
			defer wg.Done()
			_, errs[i] = s.JoinViaInvite(code)
		}(i, s)
	}
	wg.Wait()
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("racing redeemers: errs = %v, %v; want exactly one admitted", errs[0], errs[1])
	}
	waitMemberCount(t, 60*time.Second, gid, 2, owner)
	time.Sleep(time.Second)
	if n, _ := owner.MemberCount(gid); n != 2 {
		t.Fatalf("the DM holds %d members, want 2", n)
	}
}

// Burning the code leaves the deliberate ways in alone: someone the owner
// added (pending until they redeem, re-pushed by retryPendingDMInvites) is
// admitted, and so is anyone once the owner shares the group DM's own code.
func TestLinkDMDeliberateAddsStillJoin(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, first, added, later := startService(t, ctx), startService(t, ctx), startService(t, ctx), startService(t, ctx)

	code, gid, err := owner.newDMInvite()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.JoinViaInvite(code); err != nil {
		t.Fatalf("first redeemer: %v", err)
	}
	waitMemberCount(t, 60*time.Second, gid, 2, owner)
	if _, err := added.JoinViaInvite(code); err == nil {
		t.Fatal("a second redeemer got in before anyone added them")
	}

	owner.queueDMInvite(gid, added.Fingerprint())
	owner.retryPendingDMInvites()
	if _, err := added.JoinViaInvite(code); err != nil {
		t.Fatalf("a pending invitee was refused: %v", err)
	}
	waitMemberCount(t, 60*time.Second, gid, 3, owner)

	shared, err := owner.ShareableInviteCode(gid)
	if err != nil {
		t.Fatalf("share the group DM: %v", err)
	}
	if _, err := later.JoinViaInvite(shared); err != nil {
		t.Fatalf("the group DM's own code was refused: %v", err)
	}
}

// The claim is taken atomically and survives a restart.
func TestLinkDMClaimAtomicAndPersisted(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner := startService(t, ctx)
	_, gid, err := owner.newDMInvite()
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	passed := 0
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			fpr := strings.Repeat(string(rune('a'+i%26)), 8) + string(rune('A'+i/26))
			if r, _ := owner.linkDMRefusal(gid, fpr); r == "" {
				mu.Lock()
				passed++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if passed != 1 {
		t.Fatalf("%d accounts took the link DM, want 1", passed)
	}
	owner.dmInviteMu.Lock()
	claim := owner.linkDMs[gid]
	owner.linkDMs = map[string]string{}
	owner.dmInviteMu.Unlock()
	owner.loadDMState()
	owner.dmInviteMu.Lock()
	got := owner.linkDMs[gid]
	owner.dmInviteMu.Unlock()
	if claim == "" || got != claim {
		t.Fatalf("claim after reload = %q, want %q", got, claim)
	}
}
