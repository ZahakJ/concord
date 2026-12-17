package mls

import (
	"context"
	"sync"
	"testing"
)

// A message sent while a member is being added waits for the add's commit
// instead of being refused because proposals are pending: a new member's
// first direct message went out exactly while its conversation's add was
// being committed, and failed with "something went wrong".
func TestASendDuringAnAddWaitsForTheCommit(t *testing.T) {
	ctx := context.Background()
	a := classical(t)
	gid := mustCreate(t, a)
	kps := make([][]byte, 8)
	for i := range kps {
		kps[i] = mustKP(t, classical(t))
	}
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for _, kp := range kps {
			if _, _, _, err := a.AddMembers(ctx, gid, [][]byte{kp}); err != nil {
				errs <- err
			}
		}
	}()
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				if _, err := a.Encrypt(ctx, gid, []byte("hello")); err != nil {
					errs <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("a send during an add: %v", err)
	}
}

// A proposal a crash left staged no longer refuses every send to its group:
// under the commit lock nothing is mid-batch, so it is an orphan, dropped.
func TestASendClearsAnOrphanedProposal(t *testing.T) {
	ctx := context.Background()
	a := classical(t)
	gid := mustCreate(t, a)
	if _, err := a.(*mlsEngine).c.ProposeAddMember(ctx, gid, mustKP(t, classical(t))); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Encrypt(ctx, gid, []byte("hello")); err != nil {
		t.Fatalf("a send over an orphaned proposal: %v", err)
	}
}
