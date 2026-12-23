package pagenet

// Fix round 3b r2 on the device's side: a session gives up on a silent
// relay in about openWait (box runs 3a, silent hop); the honest side of
// the store's idle close (fix check 3b, N2); listenAt asks the guard.
// Every listener is 127.0.0.1:0 (testHost, listenAt).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/proto"
)

// silentHop is a relay that never answers a hop request: it negotiates
// hop at once and says nothing (ack-now), negotiates it after ack and
// says nothing (ack-late), or never answers the negotiation at all
// (never-ack).
type silentHop struct {
	h    host.Host
	hops atomic.Int32
}

func startSilentHop(t *testing.T, ack time.Duration, never bool) *silentHop {
	t.Helper()
	sr := &silentHop{h: testHost(t)}
	hold := func(s network.Stream) {
		_, _ = io.Copy(io.Discard, s)
		_ = s.Reset()
	}
	sr.h.SetStreamHandler(proto.ProtoIDv2Hop, func(s network.Stream) {
		sr.hops.Add(1)
		hold(s)
	})
	if ack == 0 && !never {
		return sr
	}
	sr.h.Network().SetStreamHandler(func(s network.Stream) {
		if never {
			hold(s)
			return
		}
		time.Sleep(ack)
		pid, handle, err := sr.h.Mux().Negotiate(s)
		if err != nil {
			_ = s.Reset()
			return
		}
		handle(pid, s)
	})
	return sr
}

// TestDeviceGivesUpOnSilentRelay: opening a session through a relay that
// never answers gives up within 12 s (openWait, 10 s, all told), with the
// caller's context still running, as ErrNotReachable, and leaves no
// goroutine behind. On the code before, the device waited go-libp2p's own
// minute (box runs 3a: 60 s in each case).
func TestDeviceGivesUpOnSilentRelay(t *testing.T) {
	if openWait != 10*time.Second {
		t.Fatalf("openWait %s, SOCIAL.md says 10 s", openWait)
	}
	for _, c := range []struct {
		name  string
		ack   time.Duration
		never bool
	}{
		{"ack-now", 0, false},
		{"ack-late", 4 * time.Second, false},
		{"never-ack", 0, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			sr := startSilentHop(t, c.ack, c.never)
			info := peer.AddrInfo{ID: sr.h.ID(), Addrs: sr.h.Addrs()}
			p, err := ParsePath(fmt.Sprintf("/p2p/%s/p2p-circuit/p2p/%s", sr.h.ID(), mustKeyID(t)))
			if err != nil {
				t.Fatal(err)
			}
			d, err := New(t.TempDir(), p, []peer.AddrInfo{info}, nil)
			if err != nil {
				t.Fatal(err)
			}
			g0 := settle()
			ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
			defer cancel()
			start := time.Now()
			rd, err := d.SocialScreenOpened(ctx)
			took := time.Since(start)
			if err == nil {
				rd.Close()
				t.Fatal("a session through a relay that never answered")
			}
			g1 := settle()
			t.Logf("%s: gave up after %.1f s (hop streams %d; goroutines %d -> %d): %v", c.name, took.Seconds(), sr.hops.Load(), g0, g1, err)
			if !errors.Is(err, ErrNotReachable) || ctx.Err() != nil {
				t.Fatalf("the error is not ErrNotReachable: %v", err)
			}
			if !c.never && sr.hops.Load() == 0 {
				t.Fatal("hop was never negotiated: the case saw nothing")
			}
			if took > 12*time.Second || took < openWait-time.Second {
				t.Fatalf("gave up after %s, want about %s", took, openWait)
			}
			if g1-g0 > 20 {
				t.Errorf("goroutines %d -> %d after the failed session", g0, g1)
			}
		})
	}
}

// TestCallerContextNotNotReachable: a session whose caller's context
// ends first is the context's error, not ErrNotReachable (the caller
// gave up, the store was not judged).
func TestCallerContextNotNotReachable(t *testing.T) {
	sr := startSilentHop(t, 0, false)
	p, err := ParsePath(fmt.Sprintf("/p2p/%s/p2p-circuit/p2p/%s", sr.h.ID(), mustKeyID(t)))
	if err != nil {
		t.Fatal(err)
	}
	d, err := New(t.TempDir(), p, []peer.AddrInfo{{ID: sr.h.ID(), Addrs: sr.h.Addrs()}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err = d.SocialScreenOpened(ctx)
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrNotReachable) {
		t.Fatalf("%v", err)
	}
}

// TestRefusedIsNotReachable: a relay that refuses the circuit (here: the
// store holds no reservation at it) is ErrNotReachable at once.
func TestRefusedIsNotReachable(t *testing.T) {
	r := startRendezvous(t, []peer.ID{mustKeyID(t)}, nil)
	p, err := ParsePath(fmt.Sprintf("/p2p/%s/p2p-circuit/p2p/%s", r.h.ID(), r.svc.Config().Stores[0]))
	if err != nil {
		t.Fatal(err)
	}
	d, err := New(t.TempDir(), p, r.list(), nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = d.SocialScreenOpened(tctx(t))
	if !errors.Is(err, ErrNotReachable) || time.Since(start) > 5*time.Second {
		t.Fatalf("after %s: %v", time.Since(start), err)
	}
}

// TestListenAtAsksTheGuard (3a mutant gap): listenAt hands every address
// to the guard before it returns it.
func TestListenAtAsksTheGuard(t *testing.T) {
	prev := listenGuard
	t.Cleanup(func() { listenGuard = prev })
	var seen []string
	listenGuard = func(addrs []string) error {
		seen = append(seen, addrs...)
		return prev(addrs)
	}
	got := listenAt(t)
	if strings.Join(seen, ",") != strings.Join(got, ",") || len(got) != 1 || got[0] != "/ip4/127.0.0.1/tcp/0" {
		t.Fatalf("listenAt returned %v, the guard saw %v", got, seen)
	}
	if prev([]string{"/ip4/0.0.0.0/tcp/0"}) == nil {
		t.Fatal("the guard lets a test listen on 0.0.0.0")
	}
}

// TestIdleReadSessionIsClosedAndRedials (fix check 3b, N2, the honest
// side): a read session that asks nothing for a minute is closed by the
// store (pagestore's relayedIdle), well inside SessionLife, and its place
// at the relay comes back; its next request dials a new circuit through
// the relay with the same throwaway key, so the screen sees no error.
// About 85 s: the store's real minute.
func TestIdleReadSessionIsClosedAndRedials(t *testing.T) {
	w := newWorld(t)
	rd, err := w.d.SocialScreenOpened(tctx(t))
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	if _, err := rd.Heads(tctx(t), "all", 1<<20); err != nil {
		t.Fatalf("heads: %v", err)
	}
	day := func() string {
		for _, l := range w.r.svc.Held() {
			if strings.HasPrefix(l, "day:") {
				return l
			}
		}
		return ""
	}
	closedAt := time.Duration(0)
	start := time.Now()
	for time.Since(start) < 85*time.Second && closedAt == 0 {
		time.Sleep(time.Second)
		if strings.Contains(day(), "live=0") {
			closedAt = time.Since(start)
		}
	}
	if closedAt == 0 || closedAt < 55*time.Second {
		t.Fatalf("the idle read session's place came back after %s, want about a minute", closedAt)
	}
	w.clk.Add(2 * time.Minute) // the store's own rule: a minute between two heads on a session
	c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := rd.Heads(c, "all", 1<<20); err != nil {
		t.Fatalf("the session did not redial: %v", err)
	}
	if !strings.Contains(day(), "live=1") {
		t.Fatalf("after the redial: %s", day())
	}
}

// keyByPeer counts each session under a key of its own: every session in
// these tests comes from 127.0.0.1, one address, whose share of the pool
// is a few circuits (fix check 3b, N1); tests that hold many at once give
// each its own key.
func keyByPeer(c network.Conn) (string, bool) { return "session " + c.RemotePeer().String(), true }
