package net

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/identity"
)

// Two nodes that hear each other's call presence through a third are not
// connected to each other, and neither has an address for the other. A call
// signal between them used to fail on the spot, every time, for as long as
// that lasted: the call rang, was answered, and sat on "Connecting…". The
// signal now looks for the peer first.
func TestSignalReachesAPeerWeAreNotConnectedTo(t *testing.T) {
	ctx := context.Background()
	idA, _ := identity.Generate()
	idB, _ := identity.Generate()
	a := newTestHost(t, idA)
	b := newTestHost(t, idB)

	got := make(chan string, 1)
	a.HandleSignals(func(from peer.ID, data []byte) {
		if from == b.PeerID() {
			got <- string(data)
		}
	})

	noMemory := time.Duration(0)
	b.reachFailFor = &noMemory // the second half retries at once
	// No connection and no address: the send has nowhere to go.
	if err := b.SendSignal(ctx, a.PeerID(), []byte("offer")); err == nil {
		t.Fatal("a signal to a peer with no connection and no address reported success")
	}

	// With somewhere to ask where the peer is, it gets there.
	b.findPeer = func(context.Context, peer.ID) (peer.AddrInfo, error) { return a.AddrInfo(), nil }
	if err := b.SendSignal(ctx, a.PeerID(), []byte("offer")); err != nil {
		t.Fatalf("signal to a peer that could be found: %v", err)
	}
	select {
	case d := <-got:
		if d != "offer" {
			t.Fatalf("got %q", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the signal never arrived")
	}
}

// A signal is bounded: a peer that cannot be found fails in seconds, not
// whenever the caller's context ends.
func TestSignalToAnUnreachablePeerFailsInBoundedTime(t *testing.T) {
	t.Parallel()
	idA, _ := identity.Generate()
	idB, _ := identity.Generate()
	b := newTestHost(t, idB)
	a := newTestHost(t, idA)
	gone := a.PeerID()
	_ = a.Close()
	b.findPeer = func(ctx context.Context, _ peer.ID) (peer.AddrInfo, error) {
		<-ctx.Done() // a lookup that never answers
		return peer.AddrInfo{}, ctx.Err()
	}
	start := time.Now()
	if err := b.SendSignal(context.Background(), gone, []byte("offer")); err == nil {
		t.Fatal("reported success")
	}
	if took := time.Since(start); took > signalTimeout+2*time.Second {
		t.Fatalf("took %s, over the bound %s", took, signalTimeout)
	}
}

// The live shape, with three nodes: A and B are each connected to C and not
// to each other, and all three are in the call's presence topic, so B hears A
// in the room through C. B rings; its answer is a signal to A, a node it has
// no connection to and no address for. The signal finds A (the lookup here
// answers from what C knows, as a DHT walk through C would), dials, and
// arrives inside the ten seconds a signal is given.
func TestSignalConnectsTwoNodesThatOnlyHearEachOtherThroughAThird(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	idA, _ := identity.Generate()
	idB, _ := identity.Generate()
	idC, _ := identity.Generate()
	a, b, c := newTestHost(t, idA), newTestHost(t, idB), newTestHost(t, idC)
	for _, h := range []*Host{a, b} {
		if err := h.Connect(ctx, c.AddrInfo()); err != nil {
			t.Fatalf("connect to C: %v", err)
		}
	}

	const topic = "voice-presence-through-a-third"
	heardA := make(chan struct{}, 1)
	subscribe := func(h *Host, on func(peer.ID, []byte)) *PubSub {
		ps, err := h.NewPubSub(ctx)
		if err != nil {
			t.Fatalf("NewPubSub: %v", err)
		}
		if err := ps.Subscribe(ctx, topic, on); err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		return ps
	}
	psA := subscribe(a, func(peer.ID, []byte) {})
	subscribe(c, func(peer.ID, []byte) {})
	subscribe(b, func(from peer.ID, _ []byte) {
		if from == a.PeerID() {
			select {
			case heardA <- struct{}{}:
			default:
			}
		}
	})

	// A announces itself until B hears it (the mesh forms asynchronously).
	deadline := time.Now().Add(20 * time.Second)
	heard := false
	for !heard && time.Now().Before(deadline) {
		_ = psA.Publish(ctx, topic, []byte("join"))
		select {
		case <-heardA:
			heard = true
		case <-time.After(200 * time.Millisecond):
		}
	}
	if !heard {
		t.Fatal("B never heard A's presence through C")
	}
	if b.linked(a.PeerID()) {
		t.Fatal("B is connected to A: this test is about the case where it is not")
	}
	if n := len(b.Libp2p().Peerstore().Addrs(a.PeerID())); n != 0 {
		t.Fatalf("B already has %d addresses for A: hearing it was supposed to give none", n)
	}

	got := make(chan string, 1)
	a.HandleSignals(func(from peer.ID, data []byte) {
		if from == b.PeerID() {
			got <- string(data)
		}
	})
	// Where is A? C knows: it is connected to it.
	b.findPeer = func(_ context.Context, p peer.ID) (peer.AddrInfo, error) {
		return peer.AddrInfo{ID: p, Addrs: c.Libp2p().Peerstore().Addrs(p)}, nil
	}
	start := time.Now()
	if err := b.SendSignal(ctx, a.PeerID(), []byte("answer")); err != nil {
		t.Fatalf("the answer was not sent: %v", err)
	}
	select {
	case d := <-got:
		if d != "answer" {
			t.Fatalf("got %q", d)
		}
	case <-time.After(signalTimeout):
		t.Fatal("the answer never arrived")
	}
	if took := time.Since(start); took > signalTimeout {
		t.Fatalf("took %s, over the %s a signal is given", took, signalTimeout)
	}
	if !b.linked(a.PeerID()) {
		t.Fatal("B is still not connected to A after signalling it")
	}
}

// An offer goes out with a burst of ICE candidates behind it. To a peer that
// cannot be found that must be one lookup, not one per signal.
func TestABurstOfSignalsToAnUnreachablePeerIsOneLookup(t *testing.T) {
	idA, _ := identity.Generate()
	idB, _ := identity.Generate()
	b := newTestHost(t, idB)
	a := newTestHost(t, idA)
	gone := a.PeerID()
	_ = a.Close()
	var lookups atomic.Int64
	b.findPeer = func(context.Context, peer.ID) (peer.AddrInfo, error) {
		lookups.Add(1)
		time.Sleep(50 * time.Millisecond)
		return peer.AddrInfo{}, errors.New("not found")
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := b.SendSignal(context.Background(), gone, []byte("candidate")); err == nil {
				t.Error("reported success")
			}
		}()
	}
	wg.Wait()
	// …and the ones that follow within the next seconds do not look again.
	for i := 0; i < 5; i++ {
		if err := b.SendSignal(context.Background(), gone, []byte("candidate")); !errors.Is(err, ErrReachBackoff) {
			t.Fatalf("a signal right after a failed reach: %v, want the backoff", err)
		}
	}
	if n := lookups.Load(); n != 1 {
		t.Fatalf("%d lookups for one unreachable peer, want 1", n)
	}
}

// Only so many peers are looked for at once, whoever asks.
func TestReachesAreBoundedAcrossPeers(t *testing.T) {
	idB, _ := identity.Generate()
	b := newTestHost(t, idB)
	release := make(chan struct{})
	var running, peak atomic.Int64
	b.findPeer = func(ctx context.Context, _ peer.ID) (peer.AddrInfo, error) {
		now := running.Add(1)
		for {
			old := peak.Load()
			if now <= old || peak.CompareAndSwap(old, now) {
				break
			}
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
		running.Add(-1)
		return peer.AddrInfo{}, errors.New("not found")
	}
	var wg sync.WaitGroup
	var busy atomic.Int64
	for i := 0; i < 40; i++ {
		id, _ := identity.Generate()
		h := newTestHost(t, id)
		p := h.PeerID()
		_ = h.Close()
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := b.ReachPeer(ctx, p); errors.Is(err, ErrReachBusy) {
				busy.Add(1)
			}
		}()
	}
	time.Sleep(500 * time.Millisecond)
	close(release)
	wg.Wait()
	if p := peak.Load(); p > reachConcurrent {
		t.Fatalf("%d lookups at once, over the bound %d", p, reachConcurrent)
	}
	if busy.Load() == 0 {
		t.Fatal("forty peers at once and none was turned away")
	}
}
