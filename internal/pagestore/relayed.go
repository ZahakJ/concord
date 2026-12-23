package pagestore

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/core/sec"
	"github.com/libp2p/go-libp2p/core/transport"
	"github.com/libp2p/go-libp2p/p2p/muxer/yamux"
	"github.com/libp2p/go-libp2p/p2p/net/upgrader"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/proto"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	mstream "github.com/multiformats/go-multistream"
)

// ErrNoRelays is AcceptRelayed with no relay to take circuits from.
var ErrNoRelays = errors.New("pagestore: a store takes circuits only from the relays it reserves at; none given")

// AcceptRelayed lets the store's host (NewHost) take sessions that come
// through a circuit relay: the circuit transport, and the stop protocol a
// relay opens toward a node it holds a reservation for (SOCIAL.md §3.5).
// relays is the store's configured list, the relays it reserves at
// (KeepReservation): a stop stream from any other peer is reset before it
// is read, so a peer on the store's own listener cannot pose as a relay
// and bring in identities the store counts in its relayed pool (review
// 3a, M3; §8: the store takes circuits only from its relays). The session
// inside the circuit is Noise between the device's throwaway key and the
// node's key, as a direct one is; the store counts a relayed connection
// under its pool of its own (relayKeyed). It is the store side of slice 3;
// a device's side is internal/pagenet. Slice 3b wires it and
// KeepReservation into the node with the relays the operator names.
func AcceptRelayed(h host.Host, relays []peer.ID) error {
	if len(relays) == 0 {
		return ErrNoRelays
	}
	up, err := hostUpgrader(h)
	if err != nil {
		return err
	}
	ok := make(map[peer.ID]bool, len(relays))
	for _, r := range relays {
		ok[r] = true
	}
	return client.AddTransport(stopFrom{Host: h, ok: ok}, up)
}

// stopFrom is the store's host as the circuit client sees it: the stop
// protocol's handler it sets runs only for a stream from one of ok.
// Everything else is the host itself.
type stopFrom struct {
	host.Host
	ok map[peer.ID]bool
}

func (s stopFrom) SetStreamHandler(pid protocol.ID, handler network.StreamHandler) {
	if pid == proto.ProtoIDv2Stop {
		inner := handler
		handler = func(st network.Stream) {
			if !s.ok[st.Conn().RemotePeer()] {
				_ = st.Reset()
				return
			}
			inner(st)
		}
	}
	s.Host.SetStreamHandler(pid, handler)
}

// hostUpgrader is an upgrader like NewHost's, for h's own key: Noise and
// yamux, under h's resource manager.
func hostUpgrader(h host.Host) (transport.Upgrader, error) {
	priv := h.Peerstore().PrivKey(h.ID())
	if priv == nil {
		return nil, errors.New("pagestore: the host has no key")
	}
	muxers := []upgrader.StreamMuxer{{ID: yamux.ID, Muxer: yamux.DefaultTransport}}
	nz, err := noise.New(noise.ID, priv, muxers)
	if err != nil {
		return nil, err
	}
	return upgrader.New([]sec.SecureTransport{nz}, muxers, nil, h.Network().ResourceManager(), nil)
}

// reserveWait is the most the dial and the stream's negotiation of one
// reservation may take (review 3a, L1). After that go-libp2p's
// client.Reserve puts its own 60 s deadline on the stream, so a relay that
// negotiates and then says nothing holds one reservation about 90 s in
// all (fix check 3a, Info 1). A var only so a test can shorten it.
var reserveWait = 30 * time.Second

// reserveRetry is the first wait after a failed reservation; each failure
// in a row doubles it, up to reserveRetryMax.
const (
	reserveRetry    = time.Second
	reserveRetryMax = time.Minute
)

// KeepReservation holds a circuit reservation for h at relay until ctx
// ends. It reserves once before it returns (an error if that fails, within
// reserveWait), then again before each reservation expires, and at once
// when the connection to the relay drops (the relay forgets a reservation
// with its connection), backing off from a second to a minute while the
// relay refuses or does not answer (review 3a, L1).
func KeepReservation(ctx context.Context, h host.Host, relay peer.AddrInfo) error {
	dh := deadlineHost{h}
	rsv, err := reserveOnce(ctx, dh, relay)
	if err != nil {
		return fmt.Errorf("pagestore: reservation at %s: %w", relay.ID, err)
	}
	dropped := make(chan struct{}, 1)
	nb := &network.NotifyBundle{DisconnectedF: func(n network.Network, c network.Conn) {
		if c.RemotePeer() == relay.ID && n.Connectedness(relay.ID) != network.Connected {
			select {
			case dropped <- struct{}{}:
			default:
			}
		}
	}}
	h.Network().Notify(nb)
	go func() {
		defer h.Network().StopNotify(nb)
		next := renewIn(rsv.Expiration)
		backoff := reserveRetry
		for {
			t := time.NewTimer(next)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-dropped:
				t.Stop()
			case <-t.C:
			}
			r, err := reserveOnce(ctx, dh, relay)
			if err != nil {
				next = backoff
				backoff = min(2*backoff, reserveRetryMax)
				continue
			}
			backoff = reserveRetry
			next = renewIn(r.Expiration)
		}
	}()
	return nil
}

// renewIn is how long before a reservation that ends at exp is renewed: a
// minute before it ends, or halfway for a short one, and never sooner
// than a second.
func renewIn(exp time.Time) time.Duration {
	left := time.Until(exp)
	return max(time.Second, left-min(time.Minute, left/2))
}

// reserveOnce is one reservation, within reserveWait.
func reserveOnce(ctx context.Context, h host.Host, relay peer.AddrInfo) (*client.Reservation, error) {
	c, cancel := context.WithTimeout(ctx, reserveWait)
	defer cancel()
	return client.Reserve(c, h, relay)
}

// deadlineHost is a host whose NewStream negotiates under ctx: the blank
// host's negotiates with no deadline and ignores ctx, so a relay that takes
// the stream and says nothing would hold client.Reserve for ever. The
// stream is opened on the network, given ctx's deadline, negotiated, and
// reset if ctx ends first (as Client.exchange does).
type deadlineHost struct{ host.Host }

func (h deadlineHost) NewStream(ctx context.Context, p peer.ID, pids ...protocol.ID) (network.Stream, error) {
	if err := h.Connect(ctx, peer.AddrInfo{ID: p}); err != nil {
		return nil, err
	}
	st, err := h.Network().NewStream(ctx, p)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = st.Reset() })
	defer stop()
	if dl, ok := ctx.Deadline(); ok {
		_ = st.SetDeadline(dl)
	}
	pid, err := mstream.SelectOneOf(pids, st)
	if err != nil {
		_ = st.Reset()
		return nil, ctxErr(ctx, err)
	}
	if err := st.SetProtocol(pid); err != nil {
		_ = st.Reset()
		return nil, err
	}
	if ctx.Err() != nil {
		_ = st.Reset()
		return nil, ctx.Err()
	}
	return st, nil
}

// forgetOnDisconnect has h's peerstore forget a peer once its last
// connection ends: its keys, addresses and protocols. Every session is a
// new key (slice 3), so a store that kept them would hold one entry per
// session for ever (review 3a, L5). The host's own entry is never
// touched: it has no connection to itself.
func forgetOnDisconnect(h host.Host) {
	h.Network().Notify(&network.NotifyBundle{DisconnectedF: func(n network.Network, c network.Conn) {
		p := c.RemotePeer()
		if p == h.ID() || n.Connectedness(p) == network.Connected {
			return
		}
		h.Peerstore().RemovePeer(p)
		h.Peerstore().ClearAddrs(p)
	}})
}

// Held is every key the store holds in memory about the sessions that
// reach it: the sessions whose last `heads` and `tokenkey` it remembers,
// the memory accounts in use, and the address keys of the key budget's
// shares. It is what the store records of a session, for the slice 3 test
// that the record holds no key or address of an account, and for an
// operator who wants to see it. With the host attached, it lists too every
// peer the host's peerstore holds a key or an address of ("peer:"), which
// is the relay's and the sessions still connected: a session's is
// forgotten when it ends (review 3a, L5). The disk holds none of it.
func (s *Store) Held() []string {
	var out []string
	if h := s.host(); h != nil {
		for _, p := range h.Peerstore().Peers() {
			if p != h.ID() {
				out = append(out, "peer:"+p.String())
			}
		}
	}
	s.hmu.Lock()
	for _, m := range []map[string]int64{s.heads, s.keys} {
		for k := range m {
			out = append(out, k)
		}
	}
	s.hmu.Unlock()
	s.mem.mu.Lock()
	for k := range s.mem.by {
		out = append(out, k)
	}
	s.mem.mu.Unlock()
	s.eg.mu.Lock()
	for k := range s.eg.keyNet {
		out = append(out, "keynet:"+k)
	}
	s.eg.mu.Unlock()
	s.mu.Lock()
	for _, r := range s.issued {
		out = append(out, fmt.Sprintf("issued:%x", r.blinded))
	}
	s.mu.Unlock()
	sort.Strings(out)
	return out
}
