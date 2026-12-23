package pagestore

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	p2pcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/core/sec"
	blankhost "github.com/libp2p/go-libp2p/p2p/host/blank"
	"github.com/libp2p/go-libp2p/p2p/host/eventbus"
	"github.com/libp2p/go-libp2p/p2p/host/peerstore/pstoremem"
	rcmgr "github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	"github.com/libp2p/go-libp2p/p2p/muxer/yamux"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
	"github.com/libp2p/go-libp2p/p2p/net/upgrader"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/proto"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	"github.com/libp2p/go-libp2p/x/rate"
	ma "github.com/multiformats/go-multiaddr"
)

// NodeKey loads the node's own key from dir/node.key, making it on first
// run (0600, in a 0700 directory). It is the node's, not any user's: it
// names the node (the node id every request signs) and secures its
// sessions. Every allocation key is derived from the node id, so a lost key
// orphans every allocation: it is written to a temporary file, synced and
// renamed into place, never half-written.
func NodeKey(dir string) (p2pcrypto.PrivKey, error) {
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "node.key")
	if b, err := os.ReadFile(path); err == nil {
		return p2pcrypto.UnmarshalPrivateKey(b)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	priv, _, err := p2pcrypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		return nil, err
	}
	b, err := p2pcrypto.MarshalPrivateKey(priv)
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, ".node.key-*")
	if err != nil {
		return nil, err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return nil, err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	// Link, not rename: a second process racing the first run keeps the
	// key that got there first.
	if err := os.Link(tmp, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return NodeKey(dir)
		}
		return nil, err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return priv, nil
}

// privateDir makes dir 0700, and tightens it if it was there already.
func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

// listenCheck, when set, sees every listen address before NewHost listens
// and can refuse it. Only the package's tests set it (TestMain), so that no
// test, and no mutant of the Social switch or of a default, can listen
// anywhere but 127.0.0.1 on a port the kernel picks.
var listenCheck func(addrs []ma.Multiaddr) error

// DefaultListen is where `concord --node` listens unless told otherwise:
// loopback. A device reaches a store through a relay (SOCIAL.md §3.5), never
// directly, so a public listener is something the operator asks for.
const DefaultListen = "/ip4/127.0.0.1/tcp/4002"

// NewHost is the node's libp2p host: its key, TCP on the listen addresses
// the operator gave, Noise and yamux, and nothing else. It is a blank host
// over the swarm, so it runs no identify: it tells a peer neither its
// addresses nor any build string, and serves no protocol but the ones it is
// given (the store's one). No relay client or service, DHT, mDNS, ping,
// QUIC or WebRTC. With no listen address it is a dial-only host (what
// slice 3's throwaway identities are).
//
// It is put together from the swarm rather than libp2p.New, whose defaults
// bring every one of those in.
func NewHost(priv p2pcrypto.PrivKey, listen []string) (host.Host, error) {
	return NewRelayedHost(priv, listen, nil)
}

// NewRelayedHost is NewHost for a store reached through relays: each
// relay in relays may hold relayStreams stop streams open toward the
// store at once, one a session, where any other peer holds peerStreams
// (8), and its stop streams are not counted among its address's streams
// that have said nothing yet. A session through a relay is held per
// circuit, by its own peer id, as a direct one is (slice 3b as built).
// AcceptRelayed takes the same list.
func NewRelayedHost(priv p2pcrypto.PrivKey, listen []string, relays []peer.ID) (host.Host, error) {
	pid, err := peer.IDFromPrivateKey(priv)
	if err != nil {
		return nil, err
	}
	addrs := make([]ma.Multiaddr, 0, len(listen))
	for _, l := range listen {
		a, err := ma.NewMultiaddr(l)
		if err != nil {
			return nil, fmt.Errorf("listen address %q: %w", l, err)
		}
		addrs = append(addrs, a)
	}
	if listenCheck != nil {
		if err := listenCheck(addrs); err != nil {
			return nil, err
		}
	}
	ps, err := pstoremem.NewPeerstore()
	if err != nil {
		return nil, err
	}
	if err := ps.AddPrivKey(pid, priv); err != nil {
		return nil, err
	}
	if err := ps.AddPubKey(pid, priv.GetPublic()); err != nil {
		return nil, err
	}
	rm, err := newResourceManager(relays...)
	if err != nil {
		return nil, err
	}
	bus := eventbus.NewBus()
	sw, err := swarm.NewSwarm(pid, ps, bus, swarm.WithResourceManager(rm))
	if err != nil {
		return nil, err
	}
	muxers := []upgrader.StreamMuxer{{ID: yamux.ID, Muxer: yamux.DefaultTransport}}
	nz, err := noise.New(noise.ID, priv, muxers)
	if err != nil {
		sw.Close()
		return nil, err
	}
	up, err := upgrader.New([]sec.SecureTransport{nz}, muxers, nil, rm, nil)
	if err != nil {
		sw.Close()
		return nil, err
	}
	tpt, err := tcp.NewTCPTransport(up, rm, nil)
	if err != nil {
		sw.Close()
		return nil, err
	}
	if err := sw.AddTransport(tpt); err != nil {
		sw.Close()
		return nil, err
	}
	if len(addrs) > 0 {
		if err := sw.Listen(addrs...); err != nil {
			sw.Close()
			return nil, err
		}
	}
	h := blankhost.NewBlankHost(sw, blankhost.WithEventBus(bus))
	if h == nil {
		sw.Close()
		return nil, errors.New("pagestore: could not make the host")
	}
	idle := negotiateWithin(h, negotiateWait, relays)
	if len(relays) > 0 {
		go reapIdle(sw.Done(), h, idle, relayedIdle)
	}
	return h, nil
}

// relayedIdle is how long a session through a relay may go without a
// request, from its connection's start or the end of its last request,
// before the store closes it (review 3b, H2). A request is a stream on
// which the store has read a whole, valid request (service.go, serve): a
// stream that names no protocol, is reset before it does, or sends no
// whole request does not count (fix check 3b, N2). A circuit's place at
// the relay is held for as long as the session is. This returns abandoned
// places; it does not make holding cost anything, since a holder can ask
// for one real thing a minute: what bounds a holder is its share of the
// relay's pool and the pool's displacement (internal/storerelay). A
// device opens its first stream at once and its next ones as the screen
// asks; one that comes back after a minute is redialled. A var only so a
// test can shorten it; NewRelayedHost reads it once.
var relayedIdle = time.Minute

// idleConns is when each relayed connection last ended a request, and how
// many of its requests are being served now.
type idleConns struct {
	mu   sync.Mutex
	open map[network.Conn]int
	last map[network.Conn]time.Time
}

func (a *idleConns) begin(c network.Conn) {
	a.mu.Lock()
	a.open[c]++
	a.mu.Unlock()
}

func (a *idleConns) end(c network.Conn) {
	a.mu.Lock()
	if a.open[c]--; a.open[c] <= 0 {
		delete(a.open, c)
	}
	a.last[c] = time.Now()
	a.mu.Unlock()
}

// reapIdle closes every relayed connection of h that has had no stream in
// a handler for idle, until done.
func reapIdle(done <-chan struct{}, h host.Host, a *idleConns, idle time.Duration) {
	t := time.NewTicker(max(idle/4, 10*time.Millisecond))
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
		}
		now := time.Now()
		var stale []network.Conn
		a.mu.Lock()
		live := make(map[network.Conn]bool, len(a.last))
		for _, c := range h.Network().Conns() {
			if !isRelayed(c.RemoteMultiaddr()) {
				continue
			}
			live[c] = true
			if a.open[c] > 0 {
				continue
			}
			last, ok := a.last[c]
			if !ok {
				last = c.Stat().Opened
			}
			if now.Sub(last) >= idle {
				stale = append(stale, c)
			}
		}
		for c := range a.last {
			if !live[c] {
				delete(a.last, c)
			}
		}
		a.mu.Unlock()
		for _, c := range stale {
			_ = c.Close()
		}
	}
}

// negotiateWait bounds protocol negotiation on a stream the host accepts,
// before any request byte is read (fix check 2a, finding 1). The basic
// host had a 10 s limit; the blank host has none, so without this a peer
// that opens streams and says nothing holds them for as long as it stays.
// 3 s: a device names the one protocol in its first bytes (fix check 2a
// r2, finding 1, was 10 s). A var only so a test can shorten it; NewHost
// reads it once, and TestStreamCapsOnTheSmallestBox pins its value.
var negotiateWait = 3 * time.Second

// relayUnready is the most streams one listed relay may hold that have
// not yet named a protocol (review 3b, L5): its stop streams negotiate in
// one round trip, and a quarter of the transient scope on the smallest box
// (128) is left to everybody else. Past it a new one is reset at once.
const relayUnready = 32

// unreadyPerNet is the most streams one direct address prefix (an IPv4
// address, an IPv6 /56) may hold that have not yet sent a whole request
// header: negotiating, or named and silent (fix check 2a r2, finding 1).
// Such a stream sits in the transient scope, or holds a protocol slot,
// and costs its sender nothing. Past this count a new one is reset at
// once. Two peers' worth: TestStreamCapsOnTheSmallestBox holds it to an
// eighth of the transient scope on the smallest box.
const unreadyPerNet = 2 * peerStreams

// unready counts, per direct address prefix, the streams that have not
// sent a whole header. Relayed and loopback streams are not counted here:
// they are held per peer (peerStreams), and the relay's budget per client
// address is slice 3's (SOCIAL.md §3.5).
type unready struct {
	mu sync.Mutex
	by map[string]int
}

func (u *unready) enter(key string, limit int) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.by[key] >= limit {
		return false
	}
	u.by[key]++
	return true
}

func (u *unready) leave(key string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.by[key]--; u.by[key] <= 0 {
		delete(u.by, key)
	}
}

// counted is an accepted stream while its address counts it: ready, which
// the store calls once the header is in, and the end of the handler both
// let it go, once. On a relayed connection it also carries the session's
// idle clock: serving, which the store calls once it has read a whole
// valid request, notes the request until the func it returns is called.
type counted struct {
	network.Stream
	once    sync.Once
	release func() // nil: not counted with an address
	idle    *idleConns
}

func (c *counted) ready() {
	if c.release != nil {
		c.once.Do(c.release)
	}
}

// serving notes a whole, valid request on the stream's connection, for
// the idle close, until the func returned is called (at the request's
// end). A stream not on a relayed connection notes nothing.
func (c *counted) serving() func() {
	if c.idle == nil {
		return func() {}
	}
	conn := c.Conn()
	c.idle.begin(conn)
	var once sync.Once
	return func() { once.Do(func() { c.idle.end(conn) }) }
}

// negotiateWithin replaces the blank host's handler for accepted streams
// with the same one under a deadline: the stream is reset if it has not
// named a protocol the host serves within wait. A direct address with
// unreadyPerNet streams that have not sent a header has the next one reset
// at once. The handler sets its own deadlines from there (service.go).
// A stream from one of relays is not counted with its address: each of its
// stop streams is a session arriving. It is counted under the relay's own
// relayUnready instead, and a relay's stream that names any protocol but
// the stop protocol is reset (review 3b, L5): the raised caps a relay has
// (relayLimits) are for its stop streams only. A stream on a relayed
// connection is noted in the idleConns returned, for reapIdle.
func negotiateWithin(h host.Host, wait time.Duration, relays []peer.ID) *idleConns {
	u := &unready{by: map[string]int{}}
	a := &idleConns{open: map[network.Conn]int{}, last: map[network.Conn]time.Time{}}
	exempt := make(map[peer.ID]bool, len(relays))
	for _, r := range relays {
		exempt[r] = true
	}
	h.Network().SetStreamHandler(func(s network.Stream) {
		_ = s.SetDeadline(time.Now().Add(wait))
		var st network.Stream = s
		fromRelay := exempt[s.Conn().RemotePeer()]
		key, limit := netKey(remoteAddr(s.Conn())), unreadyPerNet
		if fromRelay {
			key, limit = "relay:"+s.Conn().RemotePeer().String(), relayUnready
		}
		c := &counted{Stream: s}
		if key != "" {
			if !u.enter(key, limit) {
				_ = s.Reset()
				return
			}
			c.release = func() { u.leave(key) }
			defer c.ready()
		}
		if isRelayed(s.Conn().RemoteMultiaddr()) {
			// Only a whole, valid request resets the idle clock (serving,
			// from service.go): not this stream's arrival.
			c.idle = a
		}
		if c.release != nil || c.idle != nil {
			st = c
		}
		p, handle, err := h.Mux().Negotiate(s)
		if err != nil {
			_ = s.Reset()
			return
		}
		if fromRelay && p != proto.ProtoIDv2Stop {
			_ = s.Reset()
			return
		}
		if err := s.SetProtocol(p); err != nil {
			_ = s.Reset()
			return
		}
		handle(p, st)
	})
	return a
}

// relayedPool is the address every relayed (circuit) connection is counted
// under by the resource manager. Its per-address limits are keyed on the
// first IP of the remote address, which for a circuit is the relay's, so
// every session through one relay would share one address's 8 connections
// and its connection rate (review F6). A store is reached only through
// relays (§3.5) and cannot see a client's address by design, so relayed
// connections get one pool of their own, keyed on nothing; a session is
// held to the resource manager's limits per peer and to the store's own
// limits per peer (service.go), and a client address to the relay's budget.
// 100::/64 is the discard-only prefix (RFC 6666): no real peer has it.
var relayedPool = netip.MustParseAddr("100::1")

// peerStreams is the most streams one peer may have open toward the store
// at once, negotiating or not. It is a sixteenth of the transient scope's
// inbound streams on the smallest box the limits scale for (128 on 1 GB),
// so filling the scope every new stream waits in takes sixteen peer ids,
// or eight direct addresses (unreadyPerNet), not one (fix check 2a,
// finding 1; r2 lowered it from 16). A device asks for at most a feed's
// first screen in parallel and queues the rest.
const peerStreams = 8

// relayStreams is the most streams a relay the store reserves at may have
// open toward it at once. Every session through the relay is one stop
// stream from the relay's peer id, held for the circuit's life (slice 3a
// as built, item 12: at peerStreams a ninth session was refused). The
// sessions themselves are held by the store's relayed pool, the system
// scope's inbound connections (relayedConns: 64 on a 1 GB box), which is
// below this; it is what bounds them.
const relayStreams = 256

// relayKeyed is the resource manager with relayed connections moved to
// relayedPool. Direct connections keep the per-address limits.
type relayKeyed struct{ network.ResourceManager }

func (r relayKeyed) OpenConnection(dir network.Direction, usefd bool, endpoint ma.Multiaddr) (network.ConnManagementScope, error) {
	if isRelayed(endpoint) {
		endpoint = ma.StringCast("/ip6/" + relayedPool.String() + "/tcp/0")
	}
	return r.ResourceManager.OpenConnection(dir, usefd, endpoint)
}

func isRelayed(a ma.Multiaddr) bool {
	_, err := a.ValueForProtocol(ma.P_CIRCUIT)
	return err == nil
}

// storeLimits is the library's scaled defaults with one change: a peer's
// inbound streams are held to peerStreams.
func storeLimits() rcmgr.ConcreteLimitConfig { sc := storeScaling(); return sc.AutoScale() }

// storeScaling is the scaling table storeLimits scales to the box.
// smallestBox is the memory the smallest box gives it: AutoScale takes an
// eighth of the box's memory, and at or below 128 MiB the table's base
// limits apply unscaled (a 1 GB box).
func storeScaling() rcmgr.ScalingLimitConfig {
	sc := rcmgr.DefaultLimits
	sc.PeerBaseLimit.StreamsInbound = peerStreams
	sc.PeerLimitIncrease.StreamsInbound = 0
	return sc
}

const smallestBox = 128 << 20

// relayLimits is l with each of relays held to relayStreams inbound
// streams, and the stop protocol to relayStreams a peer: the store's
// listed relays may carry that many sessions. The stop protocol's own
// count is the only one raised for every peer; a stop stream from a peer
// that is not a listed relay is reset at once (AcceptRelayed), and every
// such peer is still held to peerStreams in all.
func relayLimits(l rcmgr.ConcreteLimitConfig, relays []peer.ID) rcmgr.ConcreteLimitConfig {
	if len(relays) == 0 {
		return l
	}
	p := l.ToPartialLimitConfig()
	if p.Peer == nil {
		p.Peer = map[peer.ID]rcmgr.ResourceLimits{}
	}
	for _, r := range relays {
		rl := p.PeerDefault
		rl.StreamsInbound = relayStreams
		rl.Streams = max(rl.Streams, relayStreams+rl.StreamsOutbound)
		p.Peer[r] = rl
	}
	if p.ProtocolPeer == nil {
		p.ProtocolPeer = map[protocol.ID]rcmgr.ResourceLimits{}
	}
	pl := p.ProtocolPeerDefault
	pl.StreamsInbound = relayStreams
	pl.Streams = max(pl.Streams, relayStreams+pl.StreamsOutbound)
	p.ProtocolPeer[proto.ProtoIDv2Stop] = pl
	return p.Build(l)
}

// relayedConns is the relayed pool's ceiling: the system scope's inbound
// connections (fix check 2a, finding 7). The pool cannot hold more than the
// system scope lets in, whatever it is set to (64 on a 1 GB box, about 320
// on 32 GB), and every session reaches a store through a relay (§3.5), so
// the system scope is the pool's honest size. There is no idle reaping in
// this slice for direct sessions: one held open stays until its peer
// closes it. A relayed session with no request for relayedIdle is closed
// (reapIdle).
func relayedConns(l rcmgr.ConcreteLimitConfig) int {
	return int(l.ToPartialLimitConfig().System.ConnsInbound)
}

func newResourceManager(relays ...peer.ID) (network.ResourceManager, error) {
	limits := relayLimits(storeLimits(), relays)
	pool := netip.PrefixFrom(relayedPool, 64)
	// The library's own defaults, with the relayed pool added: loopback is
	// never limited, one IPv4 address or IPv6 /56 is.
	rateLimit := &rate.Limiter{
		NetworkPrefixLimits: []rate.PrefixLimit{
			{Prefix: netip.MustParsePrefix("127.0.0.0/8")},
			{Prefix: netip.MustParsePrefix("::1/128")},
			{Prefix: pool},
		},
		SubnetRateLimiter: rate.SubnetLimiter{
			IPv4SubnetLimits: []rate.SubnetLimit{{PrefixLength: 32, Limit: rate.Limit{RPS: 0.2, Burst: 16}}},
			IPv6SubnetLimits: []rate.SubnetLimit{
				{PrefixLength: 56, Limit: rate.Limit{RPS: 0.2, Burst: 16}},
				{PrefixLength: 48, Limit: rate.Limit{RPS: 0.5, Burst: 80}},
			},
			GracePeriod: time.Minute,
		},
	}
	v6 := append([]rcmgr.NetworkPrefixLimit{{Network: pool, ConnCount: relayedConns(limits)}}, rcmgr.DefaultNetworkPrefixLimitV6...)
	rm, err := rcmgr.NewResourceManager(rcmgr.NewFixedLimiter(limits),
		rcmgr.WithConnRateLimiters(rateLimit),
		rcmgr.WithNetworkPrefixLimit(rcmgr.DefaultNetworkPrefixLimitV4, v6))
	if err != nil {
		return nil, err
	}
	return relayKeyed{rm}, nil
}

// RunNode runs the store role until ctx ends. It refuses to start unless
// the Social switch is on (cfg.Getenv), whoever calls it: Command checks
// first, and so does RunNode, so no other caller can start a store with
// Social off (review F16).
func RunNode(ctx context.Context, cfg Config, listen []string, out io.Writer) error {
	if !socialOn(cfg) {
		return ErrSocialOff
	}
	return runNode(ctx, cfg, listen, out)
}

// runNode is RunNode after the switch.
func runNode(ctx context.Context, cfg Config, listen []string, out io.Writer) error {
	priv, err := NodeKey(cfg.Dir)
	if err != nil {
		return err
	}
	ids := relayIDs(cfg.Relays)
	h, err := NewRelayedHost(priv, listen, ids)
	if err != nil {
		return fmt.Errorf("start host: %w", err)
	}
	if len(ids) > 0 {
		if err := AcceptRelayed(h, ids); err != nil {
			h.Close()
			return err
		}
	}
	st, err := open(cfg, []byte(h.ID()))
	if err != nil {
		h.Close()
		return err
	}
	defer stopNode(h, st)
	st.Attach(ctx, h, func(err error) { fmt.Fprintf(out, "store: GC: %v\n", err) })
	fmt.Fprintf(out, "Concord node running, role store.\n  Node id: %s\n", h.ID())
	for _, a := range h.Addrs() {
		fmt.Fprintf(out, "  Listening: %s/p2p/%s\n", a, h.ID())
	}
	fmt.Fprintf(out, "  Allocations: at most %d (%d MiB each)\n  Egress: %.1f GB a day\n", st.maxAllocs(), AllocBytes>>20, float64(cfg.DailyBytes)/1e9)
	if st.tokens != nil {
		fmt.Fprintf(out, "  Admission: blind token, key id %s\n", st.tokens.ID())
	} else {
		fmt.Fprintf(out, "  Admission: code\n")
	}
	if len(ids) == 0 {
		fmt.Fprintf(out, "  Relays: none (--relay): no device can reach this store but on its listener\n")
	}
	for _, r := range cfg.Relays {
		fmt.Fprintf(out, "  Relay: %s (sessions through relays at once: at most %d, this box's inbound connections)\n", r.ID, relayedConns(relayLimits(storeLimits(), ids)))
		go holdReservation(ctx, h, r, out)
	}
	<-ctx.Done()
	return nil
}

// relayIDs is the ids of relays.
func relayIDs(relays []peer.AddrInfo) []peer.ID {
	ids := make([]peer.ID, len(relays))
	for i, r := range relays {
		ids[i] = r.ID
	}
	return ids
}

// holdRetry is the most a node waits between two first tries of a relay's
// reservation; KeepReservation keeps it once one is held.
const holdRetry = 5 * time.Minute

// holdReservation keeps a reservation at relay until ctx ends: it tries
// the first one again, a second and then doubling up to holdRetry, while
// the relay refuses or is down, and says so once.
func holdReservation(ctx context.Context, h host.Host, relay peer.AddrInfo, out io.Writer) {
	wait := time.Second
	said := false
	for {
		err := KeepReservation(ctx, h, relay)
		if err == nil {
			fmt.Fprintf(out, "store: reservation held at %s\n", relay.ID)
			return
		}
		if !said {
			fmt.Fprintf(out, "store: %v; trying again\n", err)
			said = true
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		wait = min(2*wait, holdRetry)
	}
}

// stopNode closes the host first and then the store: no new stream is
// taken, every stream in flight ends, and the store's Close waits for
// their handlers, so a reply cut by the stop is given back before the
// day's totals are written (fix check 2a r2, finding 5: the store was
// closed first, and a get in flight was written as charged in full).
func stopNode(h host.Host, st *Store) {
	h.Close()
	st.Close()
}
