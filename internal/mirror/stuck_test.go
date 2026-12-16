package mirror

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func (f *fakeNet) historyCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.history
}

// A re-check the owner asked for stays in the policy once done. It was
// taken again at every tick (its request time compared with recheckAt,
// which is cleared once done), so its room was marked for a catch-up every
// fifteen seconds for ever: a History call each time, and a room shown
// catching up in every status the tick took right after marking it. That
// was #heisenbug on 16 December 2026.
func TestDoneRecheckIsNotTakenAgain(t *testing.T) {
	for _, already := range []bool{false, true} {
		t.Run(fmt.Sprintf("done before this start %v", already), func(t *testing.T) {
			w := newWorld(t)
			if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
				t.Fatal(err)
			}
			w.net.post(msg(1, "before"))
			at := time.Now().Unix()
			w.core.policy.Rooms[0].Recheck, w.core.policy.Rooms[0].RecheckAt = at-3600, at
			if already {
				if err := w.st.SetMirrorSecret(secretRecheck+string(tRemote), []byte(strconv.FormatInt(at, 10))); err != nil {
					t.Fatal(err)
				}
			}
			r := w.runner(t)
			r.tick = 5 * time.Millisecond
			start(t, r)
			eventually(t, "the re-check done", func() bool {
				v, ok, _ := w.st.MirrorSecret(secretRecheck + string(tRemote))
				return ok && string(v) == strconv.FormatInt(at, 10) && w.cursor(t) == mid(1)
			})
			eventually(t, "the room settled", func() bool {
				r.mu.Lock()
				rm := r.rooms[tRemote]
				r.mu.Unlock()
				rm.mu.Lock()
				defer rm.mu.Unlock()
				return !rm.needCatch && !rm.catching && rm.recheckAt == 0
			})
			before := w.net.historyCalls()
			time.Sleep(200 * time.Millisecond) // forty ticks
			if n := w.net.historyCalls() - before; n != 0 {
				t.Fatalf("the done re-check was taken again: %d History calls in forty quiet ticks", n)
			}
			if st := r.status(); st.State != "live" || st.Rooms[tChannel].State != "live" {
				t.Fatalf("status %s, room %s; want live", st.State, st.Rooms[tChannel].State)
			}

			// A new press is still taken, once.
			w.net.post(msg(2, "missed"))
			w.core.mu.Lock()
			w.core.policy.Rooms[0].RecheckAt = at + 1
			w.core.mu.Unlock()
			eventually(t, "the new re-check", func() bool { return w.core.find(mid(2)) != nil })
		})
	}
}

// hangNet is a network whose History, while hang is set, answers nothing
// until its caller gives up.
type hangNet struct {
	*fakeNet
	hang  atomic.Bool
	hangs atomic.Int32
}

func (h *hangNet) History(ctx context.Context, room RoomID, after Cursor, max int) ([]Event, Cursor, bool, error) {
	if h.hang.Load() {
		h.hangs.Add(1)
		<-ctx.Done()
		return nil, after, false, ctx.Err()
	}
	return h.fakeNet.History(ctx, room, after, max)
}

// A room whose catch-up gets nowhere does not hold the bridge out of live:
// after stuckAfter it is named on its own line, logged with why, and its
// catch-up is stopped and tried again; when it gets there, it is live.
func TestStuckRoomDoesNotHoldBridge(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	w.net.post(msg(1, "waiting behind the stuck catch-up"))
	net := &hangNet{fakeNet: w.net}
	net.hang.Store(true)
	var lmu sync.Mutex
	var logs []string
	r, err := New(Config{Guild: tGuild, Core: w.core, State: w.st, Adapter: net, TempDir: w.tmp,
		Logf: func(f string, a ...any) { lmu.Lock(); logs = append(logs, fmt.Sprintf(f, a...)); lmu.Unlock() }})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	clock := time.Now()
	r.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	r.wait, r.tick = 10*time.Millisecond, 5*time.Millisecond
	start(t, r)
	eventually(t, "the catch-up hanging", func() bool { return net.hangs.Load() >= 1 })
	time.Sleep(50 * time.Millisecond) // the watch sees it catching up
	if st := r.status(); st.State != "catching-up" || st.Rooms[tChannel].Stuck != 0 {
		t.Fatalf("a fresh catch-up: status %s, stuck %d", st.State, st.Rooms[tChannel].Stuck)
	}

	mu.Lock()
	clock = clock.Add(stuckAfter + time.Second)
	mu.Unlock()
	eventually(t, "the stuck room logged", func() bool {
		lmu.Lock()
		defer lmu.Unlock()
		for _, l := range logs {
			if strings.Contains(l, "catching up for") && strings.Contains(l, "asked by the start") && strings.Contains(l, "stopped and tried again") {
				return true
			}
		}
		return false
	})
	eventually(t, "the catch-up tried again", func() bool { return net.hangs.Load() >= 2 })
	// Tried again, it is waiting (it failed) or still stuck; either way
	// named on its own line, and the bridge is live.
	for i := 0; i < 20; i++ {
		st := r.status()
		rs := st.Rooms[tChannel]
		if st.State != "live" || !(rs.State == "waiting" || rs.State == "catching-up" && rs.Stuck > 0) {
			t.Fatalf("status %s, room %s stuck %d", st.State, rs.State, rs.Stuck)
		}
		time.Sleep(2 * time.Millisecond)
	}
	// Logged again only after the wait, not at every tick.
	time.Sleep(50 * time.Millisecond)
	lmu.Lock()
	n := 0
	for _, l := range logs {
		if strings.Contains(l, "catching up for") {
			n++
		}
	}
	lmu.Unlock()
	if n != 1 {
		t.Fatalf("the stuck room was logged %d times within its wait", n)
	}

	// Discord answers again; the catch-up that still hangs is stopped at
	// the next look, and the one after it gets there.
	net.hang.Store(false)
	mu.Lock()
	clock = clock.Add(stuckLogMax)
	mu.Unlock()
	eventually(t, "the message", func() bool { return w.core.find(mid(1)) != nil })
	eventually(t, "the room live", func() bool {
		st := r.status()
		return st.State == "live" && st.Rooms[tChannel].State == "live" && st.Rooms[tChannel].Stuck == 0
	})
}

// A catch-up that applies messages is not stuck, however long it takes.
func TestSlowCatchUpWithProgressIsNotStuck(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3*pageSize; i++ {
		w.net.post(msg(i, "old"))
	}
	r := w.runner(t)
	var mu sync.Mutex
	clock := time.Now()
	r.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	advance := func(d time.Duration) { mu.Lock(); clock = clock.Add(d); mu.Unlock() }
	r.tick = 5 * time.Millisecond
	gates := map[int]chan struct{}{2: make(chan struct{}), 3: make(chan struct{})}
	w.net.onPage = func(n int) {
		if g := gates[n]; g != nil {
			<-g
		}
	}
	start(t, r)
	eventually(t, "the first page", func() bool { return w.cursor(t) == mid(pageSize) })
	time.Sleep(30 * time.Millisecond)
	advance(stuckAfter / 2)
	close(gates[2])
	eventually(t, "the second page", func() bool { return w.cursor(t) == mid(2*pageSize) })
	advance(stuckAfter/2 + time.Second)
	time.Sleep(30 * time.Millisecond)
	if st := r.status(); st.State != "catching-up" || st.Rooms[tChannel].Stuck != 0 {
		t.Fatalf("a catch-up with progress: status %s, stuck %d", st.State, st.Rooms[tChannel].Stuck)
	}
	close(gates[3])
	eventually(t, "the whole catch-up", func() bool { return w.cursor(t) == mid(3*pageSize) })
}

func TestBackoff(t *testing.T) {
	b := 5 * time.Second
	for n, want := range map[int]time.Duration{1: b, 2: 2 * b, 3: 4 * b, 7: maxWait, 40: maxWait} {
		if got := backoff(b, n); got != want {
			t.Fatalf("backoff(%v, %d) = %v, want %v", b, n, got, want)
		}
	}
	if got := backoff(10*time.Minute, 3); got != 10*time.Minute {
		t.Fatalf("a base past maxWait: %v", got)
	}
}

// A long catch-up says how far it has got, and what it took: the slow room
// of 16 December logged nothing for half an hour.
func TestLongCatchUpLogsProgress(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3*pageSize; i++ {
		w.net.post(msg(i, "old"))
	}
	var lmu sync.Mutex
	var logs []string
	r, err := New(Config{Guild: tGuild, Core: w.core, State: w.st, Adapter: w.net, TempDir: w.tmp,
		Logf: func(f string, a ...any) { lmu.Lock(); logs = append(logs, fmt.Sprintf(f, a...)); lmu.Unlock() }})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	clock := time.Now()
	r.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	w.net.onPage = func(int) { mu.Lock(); clock = clock.Add(progressEvery); mu.Unlock() }
	start(t, r)
	eventually(t, "the catch-up", func() bool { return w.cursor(t) == mid(3*pageSize) })
	has := func(s string) bool {
		lmu.Lock()
		defer lmu.Unlock()
		for _, l := range logs {
			if strings.Contains(l, s) {
				return true
			}
		}
		return false
	}
	eventually(t, "the progress lines", func() bool {
		return has("catch-up running") && has("pages") && has("catch-up done after")
	})
}

// A step the watch stops fails the event it was applying, and that is not
// the event's failure: no number of stops passes a message over unsent.
// One the core keeps refusing is still passed over after maxTries.
func TestStoppedStepIsNotATry(t *testing.T) {
	w := newWorld(t)
	r := w.runner(t)
	rm := &room{id: tRemote, channel: tChannel}
	e := msg(1, "a message with a slow file")
	ctx, cancel := context.WithCancel(context.Background())
	rm.stepCtx = ctx
	cancel()
	stopped := func(rm *room, _ Event) error { return rm.callCtx().Err() }
	for i := 0; i < 3*maxTries; i++ {
		if err := r.try(rm, e, stopped); !errors.Is(err, context.Canceled) {
			t.Fatalf("stop %d: %v", i, err)
		}
	}
	if _, held, _ := w.st.MirrorSent(tGuild, "discord", e.ID); held || rm.cursor != "" || len(rm.tries) != 0 {
		t.Fatalf("a stopped message was passed over: held %v, cursor %q, tries %v", held, rm.cursor, rm.tries)
	}
	rm.stepCtx = context.Background()
	refused := func(*room, Event) error { return errors.New("refused") }
	for i := 1; i < maxTries; i++ {
		if err := r.try(rm, e, refused); err == nil {
			t.Fatalf("try %d passed the message over early", i)
		}
	}
	if err := r.try(rm, e, refused); err != nil {
		t.Fatal(err)
	}
	if _, held, _ := w.st.MirrorSent(tGuild, "discord", e.ID); !held || string(rm.cursor) != e.ID {
		t.Fatalf("a refused message was not passed over: held %v, cursor %q", held, rm.cursor)
	}
}
