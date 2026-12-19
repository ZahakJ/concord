package net

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
)

// signalProtocol carries WebRTC signaling (SDP offers/answers and ICE
// candidates) directly between two peers for voice/video. Media itself never
// touches Go — it flows browser-to-browser over WebRTC (DTLS-SRTP). This
// protocol only relays the small, opaque signaling blobs that let two browsers
// establish that peer connection. Each message is a single length-framed
// payload, fire-and-forget (no response).
const signalProtocol protocol.ID = "/concord/signal/1.0.0"

// SignalHandler receives a signaling payload from a peer.
type SignalHandler func(from peer.ID, data []byte)

// HandleSignals registers a handler for inbound signaling messages. Call once.
func (n *Host) HandleSignals(handler SignalHandler) {
	n.h.SetStreamHandler(signalProtocol, func(s network.Stream) {
		defer s.Close()
		data, err := readFrame(s, maxInviteFrame)
		if err != nil {
			return
		}
		handler(s.Conn().RemotePeer(), data)
	})
}

// signalTimeout bounds one signal: finding the peer if need be, opening the
// stream and writing. A signal is one step of a negotiation the page retries
// on a clock of seconds, so one that has not left by then is better dropped
// than queued behind a connection that died without saying so.
const signalTimeout = 10 * time.Second

// SendSignal delivers a signaling payload to a specific peer.
//
// It used to assume a connection: "voice peers discover each other via
// presence and are already connected". Presence is gossip, and gossip arrives
// through whoever is subscribed, which in a DM includes each person's other
// devices. So a node could hear that somebody was in the call, and ring for
// it, without holding any connection to that node or any address for it; every
// offer and answer then failed here, the page saw "Connecting…", and it stayed
// that way until a discovery round happened to connect the two. A peer we are
// not connected to is looked for first.
func (n *Host) SendSignal(ctx context.Context, to peer.ID, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, signalTimeout)
	defer cancel()
	if !n.linked(to) {
		// Not connected, and could not be reached: stop here. Opening the
		// stream anyway would dial again from whatever addresses are on file,
		// once per signal, and an offer comes with a burst of candidates.
		if err := n.ReachPeer(ctx, to); err != nil {
			return fmt.Errorf("net: reach signal peer: %w", err)
		}
	}
	s, err := n.newStream(ctx, to, signalProtocol)
	if err != nil {
		return fmt.Errorf("net: open signal stream: %w", err)
	}
	defer s.Close()
	_ = s.SetWriteDeadline(time.Now().Add(signalTimeout))
	if err := writeFrame(s, data, maxInviteFrame); err != nil {
		return fmt.Errorf("net: write signal: %w", err)
	}
	return nil
}

// Linked reports a usable connection to p, direct or through a relay.
func (n *Host) Linked(p peer.ID) bool { return n.linked(p) }

// linked reports a usable connection to p, direct or through a relay.
func (n *Host) linked(p peer.ID) bool {
	c := n.h.Network().Connectedness(p)
	return c == network.Connected || c == network.Limited
}

// Reaching a peer costs a DHT walk and a round of dials, and what asks for it
// is cheap to produce: a signal from the page, a presence heard on a topic.
// So it is rationed. One attempt per peer at a time, shared by everyone who
// asks while it runs; a few attempts at once across all peers; and a peer
// that could not be reached is not tried again for a few seconds, which is
// what keeps an offer and the candidates behind it from each walking the DHT.
const (
	reachTimeout    = 15 * time.Second
	reachConcurrent = 6
	reachFailFor    = 5 * time.Second
	reachFailKept   = 1024
)

var (
	// ErrReachBackoff: the peer could not be reached a moment ago.
	ErrReachBackoff = errors.New("net: peer was unreachable a moment ago")
	// ErrReachBusy: too many peers are being looked for at once.
	ErrReachBusy = errors.New("net: too many peers being reached")
)

type reachFlight struct {
	done chan struct{}
	err  error
}

type reacher struct {
	mu      sync.Mutex
	flying  map[peer.ID]*reachFlight
	failed  map[peer.ID]time.Time
	running int
}

// ReachPeer makes sure there is a connection to p: nothing to do when one is
// up, otherwise a lookup of where p is now (when there is a DHT to ask) and a
// dial. Without the lookup the dial has only the addresses already on file,
// which for a node that restarted on another port are the wrong ones.
//
// The caller decides WHO is worth reaching; this only bounds what it costs.
func (n *Host) ReachPeer(ctx context.Context, p peer.ID) error {
	if n.linked(p) {
		return nil
	}
	failFor := reachFailFor
	if n.reachFailFor != nil {
		failFor = *n.reachFailFor
	}
	r := &n.reach
	r.mu.Lock()
	if r.flying == nil {
		r.flying = map[peer.ID]*reachFlight{}
		r.failed = map[peer.ID]time.Time{}
	}
	f := r.flying[p]
	if f == nil {
		if at, ok := r.failed[p]; ok && time.Since(at) < failFor {
			r.mu.Unlock()
			return ErrReachBackoff
		}
		if r.running >= reachConcurrent {
			r.mu.Unlock()
			return ErrReachBusy
		}
		f = &reachFlight{done: make(chan struct{})}
		r.flying[p] = f
		r.running++
		go n.reachOnce(p, f)
	}
	r.mu.Unlock()
	select {
	case <-f.done:
		return f.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// reachOnce is the one attempt everybody waiting on p shares. It runs on the
// host's own clock, not a caller's: the first caller giving up must not cancel
// it under the others.
func (n *Host) reachOnce(p peer.ID, f *reachFlight) {
	ctx, cancel := context.WithTimeout(n.ctx, reachTimeout)
	defer cancel()
	pi := peer.AddrInfo{ID: p}
	find := n.findPeer
	if find == nil && n.disc != nil {
		find = n.disc.FindPeer
	}
	// An unlisted node looks up only its lookup set; for anyone else it
	// dials what the peerstore already holds.
	if find != nil && n.mayLookUp(p) {
		fctx, fcancel := context.WithTimeout(ctx, signalTimeout/2)
		if found, err := find(fctx, p); err == nil && found.ID == p {
			pi = found
		}
		fcancel()
	}
	f.err = n.h.Connect(network.WithAllowLimitedConn(ctx, "concord"), pi)
	r := &n.reach
	r.mu.Lock()
	delete(r.flying, p)
	r.running--
	if f.err != nil {
		if len(r.failed) >= reachFailKept {
			clear(r.failed)
		}
		r.failed[p] = time.Now()
	} else {
		delete(r.failed, p)
	}
	r.mu.Unlock()
	close(f.done)
}
