package discord

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// stream runs the client's gateway in the background and records what it
// delivers.
type stream struct {
	mu     sync.Mutex
	events []Event
	gaps   int
	done   chan error
	cancel context.CancelFunc
}

func (w *world) stream(t *testing.T) *stream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	s := &stream{done: make(chan error, 1), cancel: cancel}
	go func() {
		s.done <- w.c.Stream(ctx, BridgeIntents, func(e Event) {
			s.mu.Lock()
			s.events = append(s.events, e)
			s.mu.Unlock()
		}, func() {
			s.mu.Lock()
			s.gaps++
			s.mu.Unlock()
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-s.done:
		case <-time.After(5 * time.Second):
			t.Error("Stream did not return after its context ended")
		}
	})
	return s
}

// contents lists the content of every MESSAGE_CREATE delivered, in order.
func (s *stream) contents() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, e := range s.events {
		if e.Type == "MESSAGE_CREATE" && !e.Skipped {
			m, err := DecodeMessage(e.Data)
			if err != nil {
				out = append(out, "BAD:"+err.Error())
				continue
			}
			out = append(out, m.Content)
		}
	}
	return out
}

func (s *stream) gapCount() int { s.mu.Lock(); defer s.mu.Unlock(); return s.gaps }

func waitConnected(t *testing.T, w *world) {
	t.Helper()
	select {
	case <-w.f.Connected():
	case <-time.After(10 * time.Second):
		t.Fatal("the client did not connect: " + w.logText())
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func dispatch(w *world, id, content string) {
	w.f.Dispatch("MESSAGE_CREATE", message(id, "1300000000000000001", content))
}

func TestGatewayResume(t *testing.T) {
	w := newWorld(t)
	w.f.SetHeartbeat(150 * time.Millisecond)
	s := w.stream(t)
	waitConnected(t, w)
	dispatch(w, "1500000000000000001", "one")
	waitFor(t, "the first message", func() bool { return len(s.contents()) == 1 })
	w.f.Drop(4000)
	dispatch(w, "1500000000000000002", "two") // while it is down: kept for the resume
	waitConnected(t, w)
	dispatch(w, "1500000000000000003", "three")
	waitFor(t, "three messages", func() bool { return len(s.contents()) == 3 })
	time.Sleep(100 * time.Millisecond)
	if got := strings.Join(s.contents(), ","); got != "one,two,three" {
		t.Fatalf("delivered %q", got)
	}
	ids, res := w.f.Counts()
	if ids != 1 || res != 1 {
		t.Fatalf("%d identifies and %d resumes, want 1 and 1", ids, res)
	}
	if s.gapCount() != 0 {
		t.Fatal("a resume reported a gap")
	}

	// Discord asking for a reconnect, and a zombie connection, both resume.
	w.f.SendOp(7, nil)
	waitConnected(t, w)
	w.f.StopAcking()
	time.Sleep(500 * time.Millisecond)
	w.f.ResumeAcking()
	waitConnected(t, w)
	if _, res := w.f.Counts(); res < 2 {
		t.Fatalf("%d resumes after a reconnect request and a zombie", res)
	}
	ids, _ = w.f.Counts()
	if ids != 1 || s.gapCount() != 0 {
		t.Fatalf("%d identifies, %d gaps after resumable drops", ids, s.gapCount())
	}
}

func TestGatewayZombieHeartbeat(t *testing.T) {
	w := newWorld(t)
	w.f.SetHeartbeat(100 * time.Millisecond)
	w.stream(t)
	waitConnected(t, w)
	w.f.StopAcking()
	// Unanswered, the client gives the connection up within two beats and
	// resumes.
	time.Sleep(350 * time.Millisecond)
	w.f.ResumeAcking()
	waitConnected(t, w)
	if _, res := w.f.Counts(); res < 1 {
		t.Fatal("a connection that stopped acknowledging was not replaced")
	}
}

func TestGatewayReidentifyReportsGap(t *testing.T) {
	w := newWorld(t)
	w.f.SetHeartbeat(time.Second)
	s := w.stream(t)
	waitConnected(t, w)
	if s.gapCount() != 0 {
		t.Fatal("the first session reported a gap")
	}
	// The session is gone on Discord's side: the resume is refused, the
	// client identifies again, and says it may have missed something.
	w.f.ForgetSessions()
	w.f.Drop(4000)
	waitConnected(t, w)
	waitFor(t, "the gap", func() bool { return s.gapCount() == 1 })
	if ids, _ := w.f.Counts(); ids != 2 {
		t.Fatalf("%d identifies, want 2", ids)
	}
	// A close that ends the session (4009, timed out) does the same.
	w.f.Drop(4009)
	waitConnected(t, w)
	waitFor(t, "the second gap", func() bool { return s.gapCount() == 2 })
}

func TestGatewayFatalCloses(t *testing.T) {
	for code, want := range map[int]error{4004: ErrUnauthorized, 4014: ErrGatewayFatal, 4013: ErrGatewayFatal} {
		w := newWorld(t)
		w.f.SetHeartbeat(time.Second)
		s := w.stream(t)
		waitConnected(t, w)
		w.f.Drop(code)
		select {
		case err := <-s.done:
			if !errors.Is(err, want) {
				t.Fatalf("close %d: %v, want %v", code, err, want)
			}
			s.done <- err // for the cleanup
		case <-time.After(10 * time.Second):
			t.Fatalf("close %d did not end the stream", code)
		}
	}
}

func TestFrameSizeCap(t *testing.T) {
	w := newWorld(t)
	w.c.hardFrame = maxFrameBytes + 4096
	w.f.SetHeartbeat(time.Second)
	s := w.stream(t)
	waitConnected(t, w)
	dispatch(w, "1500000000000000001", "before")
	waitFor(t, "the first message", func() bool { return len(s.contents()) == 1 })

	// A frame past the hard cap: the connection is dropped and resumed, and
	// the frame never reaches the sink. (Between the frame cap and the hard
	// cap a dispatch is skipped instead: TestReview20AnOversizedDispatchIsSkipped.)
	huge := `{"op":0,"s":99,"t":"MESSAGE_CREATE","d":{"content":"` + strings.Repeat("x", maxFrameBytes+8192) + `"}}`
	w.f.SendRaw([]byte(huge))
	waitConnected(t, w)
	// One past the frame cap that is no dispatch, or has no sequence, cannot
	// be skimmed and costs the connection likewise.
	pad := strings.Repeat("y", maxFrameBytes)
	for _, bad := range []string{
		`{"op":1,"d":"` + pad + `"}`,
		`{"op":0,"t":"MESSAGE_CREATE","d":{"x":"` + pad + `"}}`,
		`{"op":0,"s":5,"t":"MESSAGE_CREATE","d":{"x":"` + pad + `"}} trailing`,
		`{"op":0,"s":5,"t":"MESSAGE_CREATE","d":{"x":"` + pad + `"`,
	} {
		w.f.SendRaw([]byte(bad))
		waitConnected(t, w)
	}

	// Malformed frames, each on a fresh connection, likewise.
	for _, bad := range []string{
		`not json`, `{"op":0,"t":"MESSAGE_CREATE","d":{}}`, `{"op":0,"s":5,"t":"lower case","d":{}}`,
		`{"op":42}`, `{"op":0,"s":-1,"t":"X","d":{}}`, `{"op":0,"s":7,"t":"X","d":{}} trailing`, `[]`,
	} {
		w.f.SendRaw([]byte(bad))
		waitConnected(t, w)
	}
	dispatch(w, "1500000000000000002", "after")
	waitFor(t, "the message after the bad frames", func() bool { return len(s.contents()) == 2 })
	if got := strings.Join(s.contents(), ","); got != "before,after" {
		t.Fatalf("delivered %q", got)
	}
	if ids, _ := w.f.Counts(); ids != 1 {
		t.Fatalf("bad frames cost the session: %d identifies", ids)
	}
}

func TestGatewayRefusesAForeignHost(t *testing.T) {
	w := newWorld(t)
	host := w.c.gwHostOK
	w.c.gwHostOK = func(string) bool { return false } // the fake's address is now foreign
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := w.c.Stream(ctx, BridgeIntents, nil, nil); !errors.Is(err, ErrGatewayFatal) {
		t.Fatalf("a gateway address off the pinned hosts: %v", err)
	}
	w.c.gwHostOK = host
	if len(w.f.Frames()) != 0 {
		t.Fatal("the client sent frames to a host it should have refused")
	}
}

// GatewayHeard says when Discord last said anything on the gateway: zero
// before it connects, and moving with every heartbeat ACK after, so the
// bridge can tell a live connection from a process that merely runs.
func TestGatewayHeardMoves(t *testing.T) {
	w := newWorld(t)
	if !w.c.GatewayHeard().IsZero() {
		t.Fatal("heard before connecting")
	}
	w.f.SetHeartbeat(100 * time.Millisecond)
	w.stream(t)
	waitConnected(t, w)
	waitFor(t, "a frame heard", func() bool { return !w.c.GatewayHeard().IsZero() })
	first := w.c.GatewayHeard()
	waitFor(t, "an ACK heard later", func() bool { return w.c.GatewayHeard().After(first) })
}

// A sink that stalls does not hold the gateway: heartbeats are still read
// and answered, the connection stays, and Stream still returns when told.
// Before, the read loop sat inside the stalled sink while the heartbeat
// closed the socket, and nothing arrived again (16 December 2026).
func TestGatewayStalledSinkKeepsConnection(t *testing.T) {
	w := newWorld(t)
	w.f.SetHeartbeat(100 * time.Millisecond)
	stall := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- w.c.Stream(ctx, BridgeIntents, func(e Event) {
			if e.Type == "MESSAGE_CREATE" {
				<-stall
			}
		}, nil)
	}()
	waitConnected(t, w)
	dispatch(w, "1500000000000000001", "this one stalls the sink")
	time.Sleep(50 * time.Millisecond)
	at := w.c.GatewayHeard()
	waitFor(t, "ACKs heard with the sink stalled", func() bool { return w.c.GatewayHeard().Sub(at) > 300*time.Millisecond })
	if ids, _ := w.f.Counts(); ids != 1 {
		t.Fatalf("%d identifies: the connection was lost", ids)
	}
	cancel()
	close(stall)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Stream did not return")
	}
}

// A gap has returned before any event read after it reaches the sink. The
// runner applies a live message newer than its cursor at once: one that got
// there ahead of the gap would carry the cursor past what the gap was to
// fetch. Here the queue overflows behind a stalled sink, the gap it asks
// for is slow, and nothing is delivered until that gap is done.
func TestGatewayGapComesBeforeLaterEvents(t *testing.T) {
	w := newWorld(t)
	stall := make(chan struct{})
	var mu sync.Mutex
	var gapStarted, gapDone bool
	var early, got int
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		first := true
		done <- w.c.Stream(ctx, BridgeIntents, func(e Event) {
			if e.Type != "MESSAGE_CREATE" {
				return
			}
			if first {
				first = false
				<-stall
				return
			}
			mu.Lock()
			got++
			if !gapDone {
				early++
			}
			mu.Unlock()
		}, func() {
			mu.Lock()
			gapStarted = true
			mu.Unlock()
			time.Sleep(300 * time.Millisecond)
			mu.Lock()
			gapDone = true
			mu.Unlock()
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("Stream did not return")
		}
	})
	waitConnected(t, w)
	for i := 0; i < eventQueue+64; i++ {
		dispatch(w, strconv.Itoa(1500000000000000001+i), "m")
	}
	waitFor(t, "the gap a full queue asks for", func() bool { mu.Lock(); defer mu.Unlock(); return gapStarted })
	close(stall)
	waitFor(t, "the queued events", func() bool { mu.Lock(); defer mu.Unlock(); return got >= eventQueue-1 })
	mu.Lock()
	defer mu.Unlock()
	if early != 0 {
		t.Fatalf("%d events reached the sink before the gap had returned", early)
	}
}
