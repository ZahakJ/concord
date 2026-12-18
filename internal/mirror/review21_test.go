package mirror

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/app"
)

// strictCore answers an edit or delete of a message it does not hold as the
// real Service does (app/guild.go, sendCoreWith).
type strictCore struct{ *fakeCore }

func (c strictCore) known(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.byID[id]
	return ok
}

func (c strictCore) DeleteMessage(channelID, targetID string) error {
	if !c.known(targetID) {
		return fmt.Errorf("%w", app.ErrTargetNotHeld)
	}
	return c.fakeCore.DeleteMessage(channelID, targetID)
}

func (c strictCore) EditMessage(channelID, targetID, newContent, dir string, sendID ...string) error {
	if !c.known(targetID) {
		return fmt.Errorf("%w", app.ErrTargetNotHeld)
	}
	return c.fakeCore.EditMessage(channelID, targetID, newContent, dir, sendID...)
}

// E1. A Discord member deletes or edits a message from before the mirror
// began. The core refuses the action, and that must not hold every later
// delete and edit in the room behind it.
func TestReview21AnActionOnAnOldMessageDoesNotHoldTheRoom(t *testing.T) {
	for _, kind := range []Kind{KindDelete, KindEdit} {
		w := newWorld(t)
		if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(5)); err != nil {
			t.Fatal(err)
		}
		r, err := New(Config{Guild: tGuild, Core: strictCore{w.core}, State: w.st, Adapter: w.net, TempDir: w.tmp})
		if err != nil {
			t.Fatal(err)
		}
		r.wait = 10 * time.Millisecond
		start(t, r)
		w.net.post(msg(6, "abuse"))
		w.net.live(msg(6, "abuse"))
		eventually(t, "message 6", func() bool { return w.core.find(mid(6)) != nil })

		w.net.live(Event{Kind: kind, Room: tRemote, ID: mid(3), Text: "x", Edited: time.Now()}) // older than the mirror
		w.net.remove(tRemote, mid(6))
		w.net.live(Event{Kind: KindDelete, Room: tRemote, ID: mid(6)}) // a moderator removes the abuse
		eventually(t, fmt.Sprintf("the later delete (after kind %d)", kind), func() bool {
			m := w.core.find(mid(6))
			return m != nil && m.deleted
		})
		// Deletes in a batch go first, so the later delete can land while
		// the refused action is still being tried; it is passed over and
		// recorded after its tries.
		eventually(t, "the refused action recorded as done", func() bool {
			row, ok, _ := w.st.MirrorSent(tGuild, "discord", mid(3))
			return ok && (kind != KindDelete || row.Deleted)
		})
	}
}

// failCore fails every delete, as a core that is down would.
type failCore struct{ *fakeCore }

func (c failCore) DeleteMessage(string, string) error { return errors.New("app: store is busy") }

// E1. An action that keeps failing for any other reason is passed over after
// a bounded number of tries, said in the status, and the room goes on.
func TestReview21AFailingActionIsPassedOver(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	r, err := New(Config{Guild: tGuild, Core: failCore{w.core}, State: w.st, Adapter: w.net, TempDir: w.tmp})
	if err != nil {
		t.Fatal(err)
	}
	r.wait = time.Millisecond
	start(t, r)
	w.net.post(msg(1, "a"))
	w.net.live(msg(1, "a"))
	eventually(t, "message 1", func() bool { return w.core.find(mid(1)) != nil })
	w.net.live(Event{Kind: KindDelete, Room: tRemote, ID: mid(1)})
	w.net.post(msg(2, "b"))
	w.net.live(msg(2, "b"))
	eventually(t, "the delete passed over", func() bool {
		st := r.status()
		return st.State == "problem" && len(st.Need) == 1 && st.Need[0] == "passed-over"
	})
	eventually(t, "message 2", func() bool { return w.core.find(mid(2)) != nil })
	row, ok, _ := w.st.MirrorSent(tGuild, "discord", mid(1))
	if !ok || !row.Deleted {
		t.Fatalf("the passed-over delete is not recorded as done: %+v", row)
	}
}

// E2. A copy of the data directory made while the bridge runs refuses to
// start on the same machine.
func TestReview21ACopiedDirectoryRefuses(t *testing.T) {
	dir := t.TempDir()
	release, err := LockDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LockDir(dir); !errors.Is(err, ErrSecondInstance) {
		t.Fatalf("a second start in the same directory: %v", err)
	}
	copyDir := t.TempDir()
	b, err := os.ReadFile(filepath.Join(dir, lockName))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(copyDir, lockName), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LockDir(copyDir); !errors.Is(err, ErrSecondInstance) {
		t.Fatalf("a copied directory started beside the original: %v", err)
	}
	release()
	// The original stopped: its copy may start now.
	relCopy, err := LockDir(copyDir)
	if err != nil {
		t.Fatalf("the copy refuses after the original stopped: %v", err)
	}
	relCopy()
	// A lock left by a process that is gone (the original, stopped) is
	// taken over.
	if err := os.WriteFile(filepath.Join(dir, lockName), []byte(fmt.Sprintf("%s\n%d\n", hostName(), deadPID())), 0o600); err != nil {
		t.Fatal(err)
	}
	rel3, err := LockDir(dir)
	if err != nil {
		t.Fatalf("a stale lock held: %v", err)
	}
	rel3()
	// And one from another machine is not this machine's to judge: the
	// status guard covers it (1.3).
	if err := os.WriteFile(filepath.Join(dir, lockName), []byte("elsewhere.example\n1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rel4, err := LockDir(dir)
	if err != nil {
		t.Fatalf("another machine's lock: %v", err)
	}
	rel4()
}

// E3. The guard does not take a status dated in the future for a live copy.
func TestReview21AFutureStatusIsNoRival(t *testing.T) {
	w := newWorld(t)
	ahead := app.BridgeStatus{V: 1, Guild: tGuild, Instance: "00112233aabbccdd", At: time.Now().Add(6 * time.Hour).Unix(), State: "live"}
	w.core.other = &ahead
	stop := start(t, w.runner(t))
	time.Sleep(50 * time.Millisecond)
	if err := stop(); !errors.Is(err, context.Canceled) {
		t.Fatalf("a status from a fast clock stopped the bridge: %v", err)
	}
}

// E4. step takes the catch-up flag and the inbox together.
func TestReview21StepTakesFlagAndInboxTogether(t *testing.T) {
	w := newWorld(t)
	r := w.runner(t)
	rm := &room{id: tRemote, inbox: []Event{msg(1, "a")}, needCatch: true}
	catch, batch := r.take(rm)
	if !catch || len(batch) != 1 || rm.needCatch || rm.inbox != nil {
		t.Fatalf("take: %v %d, left %v %v", catch, len(batch), rm.needCatch, rm.inbox)
	}
}

// deadPID is the id of a process that has exited.
func deadPID() int {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		return 1 << 22
	}
	return cmd.Process.Pid
}

// F1 (review 22). A lock left by an unclean stop that names this process's
// own id, as in a container where the bridge is always the same pid, or a
// pid since reused, is stale: only a held lock counts.
func TestReview22ALockNamingThisPidIsStale(t *testing.T) {
	dir := t.TempDir()
	stale := fmt.Sprintf("%s\n%d\n%s\n", hostName(), os.Getpid(), filepath.Join(dir, lockName))
	if err := os.WriteFile(filepath.Join(dir, lockName), []byte(stale), 0o600); err != nil {
		t.Fatal(err)
	}
	release, err := LockDir(dir)
	if err != nil {
		t.Fatalf("a lock left by this pid is taken for a live copy: %v", err)
	}
	release()
}

// F1. Of many starts at once, exactly one wins.
func TestReview22OneOfManyStartsWins(t *testing.T) {
	dir := t.TempDir()
	results := make(chan func(), 16)
	for range 16 {
		go func() {
			rel, err := LockDir(dir)
			if err != nil {
				rel = nil
			}
			results <- rel
		}()
	}
	won := 0
	var rels []func()
	for range 16 {
		if rel := <-results; rel != nil {
			won++
			rels = append(rels, rel)
		}
	}
	for _, rel := range rels {
		rel()
	}
	if won != 1 {
		t.Fatalf("%d starts won", won)
	}
}
