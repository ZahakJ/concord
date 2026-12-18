package mirror

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// silentNet is a network whose gateway connects and then hears nothing:
// the bridge of 16 December 2026, whose process ran and said live while no
// event arrived for an hour.
type silentNet struct {
	*fakeNet
	streams atomic.Int32
	heard   atomic.Int64 // unix nanoseconds; 0 never
}

func (s *silentNet) Stream(ctx context.Context, sink func(Event), gap func()) error {
	s.streams.Add(1)
	return s.fakeNet.Stream(ctx, sink, gap)
}

func (s *silentNet) LastHeard() time.Time {
	if n := s.heard.Load(); n > 0 {
		return time.Unix(0, n)
	}
	return time.Time{}
}

// A gateway that hears nothing is not live: the status says waiting, the
// stream is started again, and the rooms are read over REST meanwhile, so a
// message nobody delivered live still arrives. When it hears again, live.
func TestSilentGatewayIsNotLive(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	w.net.post(msg(1, "before"))
	net := &silentNet{fakeNet: w.net}
	r, err := New(Config{Guild: tGuild, Core: w.core, State: w.st, Adapter: net, TempDir: w.tmp})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	clock := time.Now()
	r.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	advance := func(d time.Duration) { mu.Lock(); clock = clock.Add(d); mu.Unlock() }
	r.wait, r.tick = 10*time.Millisecond, 10*time.Millisecond
	start(t, r)
	eventually(t, "the first message", func() bool { return w.cursor(t) == mid(1) })

	// Said on Discord, never delivered live.
	w.net.post(msg(2, "posted while the gateway was silent"))
	advance(gatewayStale + time.Second)
	eventually(t, "the stream started again", func() bool { return net.streams.Load() >= 2 })
	eventually(t, "the status to say waiting", func() bool {
		w.core.mu.Lock()
		defer w.core.mu.Unlock()
		return w.core.status != nil && w.core.status.State == "waiting"
	})
	advance(pollEvery + time.Second)
	eventually(t, "the silent message, read over REST", func() bool { return w.core.find(mid(2)) != nil })

	// The gateway hears again: live.
	mu.Lock()
	net.heard.Store(clock.Add(time.Second).UnixNano())
	mu.Unlock()
	eventually(t, "live again", func() bool {
		advance(time.Second) // the status goes out on the runner's clock
		mu.Lock()
		net.heard.Store(clock.UnixNano())
		mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		w.core.mu.Lock()
		defer w.core.mu.Unlock()
		return w.core.status != nil && w.core.status.State == "live"
	})
}

// Re-check reads what is new, not only what changed: the owner presses it
// because something did not arrive.
func TestRecheckAlsoCatchesUp(t *testing.T) {
	w := newWorld(t)
	stop, _ := mirrored(t, w, 1)
	_ = stop
	w.net.post(msg(2, "never delivered live"))
	w.core.mu.Lock()
	now := time.Now().Unix()
	w.core.policy.Rooms[0].Recheck, w.core.policy.Rooms[0].RecheckAt = now-3600, now
	w.core.mu.Unlock()
	eventually(t, "the message the re-check found", func() bool { return w.core.find(mid(2)) != nil })
}

// A stream started again catches the rooms up before its first live event
// is applied. A live message is applied when it is newer than the cursor,
// so one applied first would carry the cursor past what was said while
// nothing listened, and that would never be read.
func TestRestartedStreamCatchesUpBeforeLive(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	w.net.post(msg(1, "before"))
	net := &silentNet{fakeNet: w.net}
	r, err := New(Config{Guild: tGuild, Core: w.core, State: w.st, Adapter: net, TempDir: w.tmp})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	clock := time.Now()
	r.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	r.wait, r.tick = 10*time.Millisecond, 10*time.Millisecond
	start(t, r)
	eventually(t, "the first message", func() bool { return w.cursor(t) == mid(1) })
	mu.Lock()
	clock = clock.Add(gatewayStale + time.Second)
	mu.Unlock()
	eventually(t, "the stream started again", func() bool { return net.streams.Load() >= 2 })
	// The clock stands still from here: no poll reads the room. The new
	// stream's sink is in place once its Stream has run.
	time.Sleep(100 * time.Millisecond)

	w.net.post(msg(2, "said while nothing listened"))
	w.net.post(msg(3, "the first the new stream delivers"))
	w.net.live(msg(3, "the first the new stream delivers"))
	eventually(t, "the live message", func() bool { return w.core.find(mid(3)) != nil })
	if w.core.find(mid(2)) == nil {
		t.Fatal("the message said while nothing listened was passed over")
	}
}
