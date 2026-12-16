package mls

// Regression tests for the second review of the post-quantum welcome: a
// persist cut short, a commit landing between staged Adds, the state file's
// directory sync, a sealed commit with an unsealed joiner, an orphaned Add on
// a Remove, and the capability of the v1 derivation.

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	upstream "github.com/thomas-vilte/mls-go"
	"github.com/thomas-vilte/mls-go/group"
	"github.com/thomas-vilte/mls-go/keypackages"
	filestore "github.com/thomas-vilte/mls-go/storage/file"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/pqwelcome"
)

// ---- F1: a persist cut short ----

// cancelAfter is a context whose Err reports cancellation from its failFrom-th
// call on: a shutdown that lands at any point of an operation.
type cancelAfter struct {
	context.Context
	n, failFrom int64
}

func (c *cancelAfter) Err() error {
	if atomic.AddInt64(&c.n, 1) >= c.failFrom {
		return context.Canceled
	}
	return nil
}

// A classical join applied under a context cancelled at every point in turn,
// then the device restarted: the group is either where it was and protected,
// or moved and open. Never moved and protected.
func TestACancelledApplyNeverLeavesAMovedGroupProtected(t *testing.T) {
	ctx := context.Background()
	for k := int64(1); k < 40; k++ {
		a := storedEngine(t, t.TempDir())
		b := storedEngine(t, t.TempDir())
		gid := mustCreate(t, a)
		admit(t, gid, a, b)
		if !pqOf(t, b, gid).Protected {
			t.Fatal("b not protected at start")
		}
		before := epochOf(t, b, gid)
		commit, _, err := a.Invite(ctx, gid, mustKP(t, classical(t)))
		if err != nil {
			t.Fatal(err)
		}
		err = b.ApplyCommit(&cancelAfter{Context: ctx, failFrom: k}, gid, commit)
		b.reopen(t)
		after, st := epochOf(t, b, gid), pqOf(t, b, gid)
		if after != before && st.Protected {
			t.Fatalf("k=%d: err=%v, epoch %d -> %d and still protected", k, err, before, after)
		}
		if err != nil && after != before {
			t.Fatalf("k=%d: the persist was cut short: err=%v with the epoch moved %d -> %d", k, err, before, after)
		}
		if err == nil {
			if after != before+1 || st.Why != pqWhyClassical {
				t.Fatalf("k=%d: applied, epoch %d -> %d, state %+v", k, before, after, st)
			}
			return
		}
	}
	t.Fatal("the commit never applied")
}

// blockLeafKey makes the write of a group's leaf key file fail, the last of
// the three writes a persist makes, after the group state is stored: the
// file's path is taken by a directory. It returns the function that puts the
// file back.
func blockLeafKey(t *testing.T, dir string, gid GroupID, leaf uint32) (restore func()) {
	t.Helper()
	path := filepath.Join(dir, hex.EncodeToString(gid)+".leaf."+strconv.FormatUint(uint64(leaf), 10)+".bin")
	saved, readErr := os.ReadFile(path)
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	done := false
	restore = func() {
		if done {
			return
		}
		done = true
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if readErr == nil {
			if err := os.WriteFile(path, saved, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Cleanup(restore)
	return restore
}

// A member's apply fails after the moved group is stored: the record stays
// open. It used to be put back to protected over the moved group.
func TestAMemberWhosePersistFailsLateStaysOpen(t *testing.T) {
	ctx := context.Background()
	a := sealing(t)
	b := storedEngine(t, t.TempDir())
	gid := mustCreate(t, a)
	admit(t, gid, a, b)
	before := epochOf(t, b, gid)
	commit, _, err := a.Invite(ctx, gid, mustKP(t, classical(t)))
	if err != nil {
		t.Fatal(err)
	}
	restore := blockLeafKey(t, b.dir, gid, 1)
	if err := b.ApplyCommit(ctx, gid, commit); err == nil {
		t.Fatal("the persist did not fail; the test does not test anything")
	}
	restore()
	b.reopen(t)
	if got := epochOf(t, b, gid); got != before+1 {
		t.Fatalf("epoch %d, want the stored state moved to %d", got, before+1)
	}
	if s := pqOf(t, b, gid); s.Protected {
		t.Fatalf("the group moved past an unsealed join and reads %+v", s)
	}
}

// leafKeyFails is a file store whose leaf key writes fail, while fail is
// set, once the group state stored beside them has moved to a new epoch: the
// last of the three writes of a commit's persist, after the moved group is
// stored.
type leafKeyFails struct {
	*filestore.Store
	fail *atomic.Bool
}

func (s leafKeyFails) StoreLeafEncryptionKey(ctx context.Context, gid *group.ID, leaf group.LeafNodeIndex, key []byte) error {
	if s.fail.Load() {
		if raw, err := s.Store.LoadGroupState(ctx, gid); err == nil {
			if g, err := group.UnmarshalGroupState(raw); err == nil && g.Epoch().AsUint64() > 0 {
				return errors.New("injected: leaf key write failed")
			}
		}
	}
	return s.Store.StoreLeafEncryptionKey(ctx, gid, leaf, key)
}

// The committer's classical commit fails after the moved group is stored:
// the record stays open, for Invite and for AddMembers.
func TestACommitterWhosePersistFailsLateStaysOpen(t *testing.T) {
	ctx := context.Background()
	fail := &atomic.Bool{}
	saved := storageFor
	storageFor = func(fs *filestore.Store) (group.GroupStorage, group.KeyStore) {
		w := leafKeyFails{Store: fs, fail: fail}
		return w, w
	}
	t.Cleanup(func() { storageFor = saved })
	for _, batch := range []bool{false, true} {
		a := storedEngine(t, t.TempDir())
		gid := mustCreate(t, a)
		before := epochOf(t, a, gid)
		kp := mustKP(t, classical(t))
		fail.Store(true)
		var err error
		if batch {
			_, _, _, err = a.AddMembers(ctx, gid, [][]byte{kp})
		} else {
			_, _, err = a.Invite(ctx, gid, kp)
		}
		fail.Store(false)
		if err == nil {
			t.Fatalf("batch=%v: the persist did not fail", batch)
		}
		a.reopen(t)
		if got := epochOf(t, a, gid); got != before+1 {
			t.Fatalf("batch=%v: epoch %d, want the stored state moved to %d (err %v)", batch, got, before+1, err)
		}
		if s := pqOf(t, a, gid); s.Protected {
			t.Fatalf("batch=%v: the group moved past an unsealed join and reads %+v", batch, s)
		}
	}
}

// And a commit that fails before anything is stored still puts the record
// back: the group did not move, so the word is not lost for nothing.
func TestACommitThatStoresNothingPutsTheRecordBack(t *testing.T) {
	ctx := context.Background()
	a := storedEngine(t, t.TempDir())
	gid := mustCreate(t, a)
	before := epochOf(t, a, gid)
	ae := a.Engine.(*mlsEngine)
	// A key package whose Add the upstream commit refuses: our own leaf's
	// signature key is already in the tree. Invite skips the pre-flight.
	own, err := ae.c.FreshKeyPackageBytes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.Invite(ctx, gid, own); err == nil {
		t.Fatal("admitted a second leaf with this device's own key")
	}
	if got := epochOf(t, a, gid); got != before {
		t.Fatalf("the refused commit moved the epoch %d -> %d", before, got)
	}
	if s := pqOf(t, a, gid); !s.Protected {
		t.Fatalf("a commit that stored nothing left the record %+v", s)
	}
}

// A joiner whose join fails after the group is stored keeps the open record.
func TestAJoinerWhosePersistFailsLateStaysOpen(t *testing.T) {
	ctx := context.Background()
	old := classical(t)
	carol := storedEngine(t, t.TempDir())
	gid := mustCreate(t, old)
	_, welcome, err := old.Invite(ctx, gid, mustKP(t, carol))
	if err != nil {
		t.Fatal(err)
	}
	restore := blockLeafKey(t, carol.dir, gid, 1)
	if _, err := carol.JoinAs(ctx, welcome, gid); err == nil {
		t.Fatal("the persist did not fail")
	}
	restore()
	carol.reopen(t)
	if _, err := carol.Epoch(ctx, gid); err != nil {
		t.Fatalf("the group state was not stored, the test does not test anything: %v", err)
	}
	if s := pqOf(t, carol, gid); s.Protected || s.Why != pqWhyMember {
		t.Fatalf("after a join cut short: %+v", s)
	}
}

// ---- F2: a commit landing between staged Adds ----

// A foreign commit applied between two staged Adds clears the first; the
// sealing commit must not then go out sealing the new epoch's key to the
// joiner it no longer carries.
func TestACommitBetweenStagedAddsSealsNothing(t *testing.T) {
	ctx := context.Background()
	a, b := sealing(t), sealing(t)
	j1, j2, j3 := sealing(t), sealing(t), sealing(t)
	gid := mustCreate(t, a)
	admit(t, gid, a, b)
	x, _, err := b.Invite(ctx, gid, mustKP(t, j3))
	if err != nil {
		t.Fatal(err)
	}
	ae := a.(*mlsEngine)
	kp1, kp2 := mustKP(t, j1), mustKP(t, j2)
	o1, _ := offerOf(kp1)
	o2, _ := offerOf(kp2)
	epoch0 := epochOf(t, a, gid)
	if _, err := ae.c.ProposeAddMember(ctx, gid, kp1); err != nil {
		t.Fatal(err)
	}
	if err := a.ApplyCommit(ctx, gid, x); err != nil { // clears kp1's Add
		t.Fatal(err)
	}
	if _, err := ae.c.ProposeAddMember(ctx, gid, kp2); err != nil {
		t.Fatal(err)
	}
	moved := epochOf(t, a, gid)
	ae.commitMu.Lock()
	commit, welcome, err := ae.commitSealed(ctx, gid, epoch0, [][]byte{kp1, kp2}, [][]byte{o1, o2})
	ae.commitMu.Unlock()
	if !errors.Is(err, errStagingMoved) {
		t.Fatalf("commitSealed after the group moved: err=%v, commit %d bytes, welcome %d bytes", err, len(commit), len(welcome))
	}
	if got := epochOf(t, a, gid); got != moved {
		t.Fatalf("a refused sealing commit moved the epoch %d -> %d", moved, got)
	}
	if _, pending, err := ae.c.PendingAdds(ctx, gid); err != nil || len(pending) != 0 {
		t.Fatalf("left staged: %d (%v)", len(pending), err)
	}
	// The caller tries again, and both join.
	commit, welcome, accepted, err := a.AddMembers(ctx, gid, [][]byte{kp1, kp2})
	if err != nil || len(accepted) != 2 {
		t.Fatalf("retry: accepted %v, %v", accepted, err)
	}
	if err := b.ApplyCommit(ctx, gid, commit); err != nil {
		t.Fatal(err)
	}
	for _, j := range []struct {
		e  Engine
		kp []byte
	}{{j1, kp1}, {j2, kp2}} {
		if _, err := j.e.JoinAs(ctx, WelcomeFor(welcome, j.kp), gid); err != nil {
			t.Fatal(err)
		}
	}
}

// The same check catches a staged set that differs with the epoch unchanged.
func TestAStagedSetThatIsNotTheSealedSetIsRefused(t *testing.T) {
	ctx := context.Background()
	a := sealing(t)
	gid := mustCreate(t, a)
	ae := a.(*mlsEngine)
	j1, j2 := sealing(t), sealing(t)
	kp1, kp2 := mustKP(t, j1), mustKP(t, j2)
	o1, _ := offerOf(kp1)
	o2, _ := offerOf(kp2)
	epoch0 := epochOf(t, a, gid)
	if _, err := ae.c.ProposeAddMember(ctx, gid, kp2); err != nil {
		t.Fatal(err)
	}
	ae.commitMu.Lock()
	_, _, err := ae.commitSealed(ctx, gid, epoch0, [][]byte{kp1, kp2}, [][]byte{o1, o2})
	ae.commitMu.Unlock()
	if !errors.Is(err, errStagingMoved) {
		t.Fatalf("sealed to a joiner that was not staged: %v", err)
	}
	if got := epochOf(t, a, gid); got != epoch0 {
		t.Fatalf("epoch moved %d -> %d", epoch0, got)
	}
}

// ApplyCommit and a join wait for a staged batch to finish.
func TestApplyAndJoinWaitForTheStagedWindow(t *testing.T) {
	ctx := context.Background()
	a, b := sealing(t), sealing(t)
	gid := mustCreate(t, a)
	admit(t, gid, a, b)
	x, _, err := b.Invite(ctx, gid, mustKP(t, sealing(t)))
	if err != nil {
		t.Fatal(err)
	}
	ae := a.(*mlsEngine)
	ae.commitMu.Lock()
	done := make(chan error, 1)
	go func() { done <- a.ApplyCommit(ctx, gid, x) }()
	select {
	case err := <-done:
		ae.commitMu.Unlock()
		t.Fatalf("ApplyCommit ran inside the staged window: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	ae.commitMu.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	c := sealing(t)
	_, w, err := a.Invite(ctx, gid, mustKP(t, c))
	if err != nil {
		t.Fatal(err)
	}
	ce := c.(*mlsEngine)
	ce.commitMu.Lock()
	joined := make(chan error, 1)
	go func() { _, err := c.JoinAs(ctx, w, gid); joined <- err }()
	select {
	case err := <-joined:
		ce.commitMu.Unlock()
		t.Fatalf("a join ran inside the staged window: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	ce.commitMu.Unlock()
	if err := <-joined; err != nil {
		t.Fatal(err)
	}
}

// Batches racing commits from another member, every way round: whatever
// AddMembers returns, each joiner in its welcome joins.
func TestAddMembersRacingCommitsNeverSealsAStranger(t *testing.T) {
	ctx := context.Background()
	for round := 0; round < 8; round++ {
		a, b := sealing(t), sealing(t)
		gid := mustCreate(t, a)
		admit(t, gid, a, b)
		x, _, err := b.Invite(ctx, gid, mustKP(t, sealing(t)))
		if err != nil {
			t.Fatal(err)
		}
		js := []Engine{sealing(t), sealing(t), sealing(t)}
		kps := [][]byte{mustKP(t, js[0]), mustKP(t, js[1]), mustKP(t, js[2])}
		applied := make(chan error, 1)
		go func() { applied <- a.ApplyCommit(ctx, gid, x) }()
		_, welcome, accepted, addErr := a.AddMembers(ctx, gid, kps)
		if err := <-applied; err != nil {
			// The batch won the race: X is for an epoch a has left.
			_ = err
		}
		if addErr != nil {
			continue
		}
		bdl, ok, err := parseBundle(welcome)
		if !ok || err != nil {
			t.Fatalf("round %d: not a sealed welcome: %v", round, err)
		}
		if len(bdl.seals) != len(accepted) {
			t.Fatalf("round %d: %d seals for %d accepted", round, len(bdl.seals), len(accepted))
		}
		for _, i := range accepted {
			if _, err := js[i].JoinAs(ctx, WelcomeFor(welcome, kps[i]), gid); err != nil {
				t.Fatalf("round %d: joiner %d was sealed a key and cannot join: %v", round, i, err)
			}
		}
	}
}

// ---- F3: the state file's directory sync ----

// A directory that cannot be opened for its sync fails the write: the rename
// is not known to be on disk.
func TestADurableWriteReportsTheDirectorySync(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens any directory")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o300); err != nil { // write and search, no read
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := writeFileDurable(filepath.Join(dir, "pq-state.json"), []byte("{}")); err == nil {
		t.Fatal("a write whose directory could not be synced reported success")
	}
}

// ---- F4: a sealed commit with a joiner no seal reached ----

// A commit that names the sealing key and also adds a key package without
// the capability: that joiner was never sealed to, so the group is open.
func TestASealedCommitWithAnUnsealedJoinerIsOpen(t *testing.T) {
	ctx := context.Background()
	a, b := sealing(t), sealing(t)
	gid := mustCreate(t, a)
	admit(t, gid, a, b)
	ae := a.(*mlsEngine)
	sealed, plain := mustKP(t, sealing(t)), mustKP(t, classical(t))
	for _, kp := range [][]byte{sealed, plain} {
		if _, err := ae.c.ProposeAddMember(ctx, gid, kp); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := ae.c.ProposeExporterPSK(ctx, gid, []byte(pqLabel)); err != nil {
		t.Fatal(err)
	}
	commit, _, err := ae.c.CommitPendingProposals(ctx, gid)
	if err != nil {
		t.Fatal(err)
	}
	if !commitNamesTheKey(t, commit) {
		t.Fatal("the commit does not name the sealing key")
	}
	if err := b.ApplyCommit(ctx, gid, commit); err != nil {
		t.Fatal(err)
	}
	if s := pqOf(t, b, gid); s.Protected || s.Why != pqWhyClassical {
		t.Fatalf("a sealed commit admitting a joiner without the capability left %+v", s)
	}
}

// And a sealed commit whose every joiner offered keeps the group protected.
func TestASealedCommitOfSealingJoinersStaysProtected(t *testing.T) {
	ctx := context.Background()
	a, b := sealing(t), sealing(t)
	gid := mustCreate(t, a)
	admit(t, gid, a, b)
	commit, _, _, err := a.AddMembers(ctx, gid, [][]byte{mustKP(t, sealing(t)), mustKP(t, sealing(t))})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyCommit(ctx, gid, commit); err != nil {
		t.Fatal(err)
	}
	if s := pqOf(t, b, gid); !s.Protected {
		t.Fatalf("%+v", s)
	}
}

// ---- F5: an orphaned Add on a Remove ----

// failOnce is a context whose Err fails on its nth call only.
type failOnce struct {
	context.Context
	n, at int64
}

func (c *failOnce) Err() error {
	if atomic.AddInt64(&c.n, 1) == c.at {
		return context.Canceled
	}
	return nil
}

// An Add left staged (a crash mid-batch) must never ride out on a Remove,
// whichever step of the discard fails.
func TestARemoveNeverCarriesAnOrphanedAdd(t *testing.T) {
	ctx := context.Background()
	for at := int64(1); at < 12; at++ {
		a, b := sealing(t), sealing(t)
		gid := mustCreate(t, a)
		admit(t, gid, a, b)
		ae := a.(*mlsEngine)
		orphan := classical(t)
		if _, err := ae.c.ProposeAddMember(ctx, gid, mustKP(t, orphan)); err != nil {
			t.Fatal(err)
		}
		bid, err := b.(*mlsEngine).credential(ctx, gid)
		if err != nil {
			t.Fatal(err)
		}
		_, rmErr := a.Remove(&failOnce{Context: ctx, at: at}, gid, bid)
		members, err := a.Members(ctx, gid)
		if err != nil {
			t.Fatal(err)
		}
		if rmErr == nil && len(members) != 1 {
			t.Fatalf("at=%d: the Remove went out with %d members after it: the orphaned Add rode along", at, len(members))
		}
		if s := pqOf(t, a, gid); s.Protected && len(members) > 2 {
			t.Fatalf("at=%d: an unsealed seat and the group reads protected", at)
		}
	}
}

// credential is this engine's identity in a group, read from its own leaf.
func (e *mlsEngine) credential(ctx context.Context, gid GroupID) ([]byte, error) {
	own, err := e.c.OwnLeafIndex(ctx, gid)
	if err != nil {
		return nil, err
	}
	l, ok, err := e.c.TreeLeafAt(ctx, gid, own)
	if err != nil || !ok {
		return nil, errors.Join(err, errors.New("no own leaf"))
	}
	return l.Credential, nil
}

// ---- F6: the v1 capability ----

// A device that lists only the v1 capability (0xF051) is read as a device
// that does not seal: its key package is not sealed to, and its leaf holds
// sealing back, so nobody seals it a v2 key it cannot use.
func TestAV1DeviceIsClassical(t *testing.T) {
	const v1 uint16 = 0xF051
	if extPQWelcome == v1 {
		t.Fatal("the capability is still the v1 one")
	}
	ctx := context.Background()
	id, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	c, err := upstream.NewClient([]byte(id.PublicKey()), cipherSuite,
		upstream.WithLogger(quietLogger),
		upstream.WithEd25519SignatureKey([]byte(id.PublicKey()), id.PrivateKey()),
		upstream.WithAdvertisedExtensions(v1))
	if err != nil {
		t.Fatal(err)
	}
	v1dev := &mlsEngine{c: c, pq: newPQ(false, "")}
	t.Cleanup(func() { _ = v1dev.Close() })
	k, err := pqwelcome.NewKeys()
	if err != nil {
		t.Fatal(err)
	}
	kp, err := c.FreshKeyPackageBytes(ctx, keypackages.WithExtension(v1, k.Offer()))
	if err != nil {
		t.Fatal(err)
	}
	if OffersPQ(kp) {
		t.Fatal("a v1 key package reads as asking for a v2 seal")
	}

	a := sealing(t)
	gid := mustCreate(t, a)
	_, w, err := a.Invite(ctx, gid, kp)
	if err != nil {
		t.Fatal(err)
	}
	if isBundle(w) {
		t.Fatal("sealed a welcome to a v1 device")
	}
	if _, err := v1dev.JoinAs(ctx, w, gid); err != nil {
		t.Fatal(err)
	}
	if s := pqOf(t, a, gid); s.Protected || s.Why != pqWhyClassical {
		t.Fatalf("after admitting a v1 device: %+v", s)
	}
	if a.(*mlsEngine).canSeal(ctx, gid) {
		t.Fatal("a v1 leaf in the tree, and the group would seal")
	}
	// The next join is classical too, and everyone follows it.
	d := sealing(t)
	commit, w2, err := a.Invite(ctx, gid, mustKP(t, d))
	if err != nil {
		t.Fatal(err)
	}
	if isBundle(w2) || commitNamesTheKey(t, commit) {
		t.Fatal("sealed a join the v1 device cannot follow")
	}
	if err := v1dev.ApplyCommit(ctx, gid, commit); err != nil {
		t.Fatal(err)
	}
	if _, err := d.JoinAs(ctx, w2, gid); err != nil {
		t.Fatal(err)
	}
	everyoneTalks(t, gid, a, v1dev, d)
}
