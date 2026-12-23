package pagenet

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	relayv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	ma "github.com/multiformats/go-multiaddr"

	cnet "github.com/ZahakJ/concord/internal/net"
	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
	"github.com/ZahakJ/concord/internal/storerelay"
)

// testListen is the one listen address any host in these tests takes:
// loopback, a port the kernel picks.
const testListen = "/ip4/127.0.0.1/tcp/0"

// TestMain sets the pre-listen guard before any test runs (review 3a, test
// gaps: pagestore's guard, for pagenet), and lets a relay address be
// loopback, which ParsePath and New refuse outside tests.
func TestMain(m *testing.M) {
	listenGuard = onlyLoopbackZero
	testLoopback = true
	os.Exit(m.Run())
}

// listenGuard sees every listen address a test host is given, before the
// host exists: listenAt is the one way a test names one, and
// TestListenOnlyThroughGuard holds every test file to it.
var listenGuard func(addrs []string) error

// onlyLoopbackZero compares with a literal, not with testListen, so that a
// changed constant does not move the guard with it.
func onlyLoopbackZero(addrs []string) error {
	for _, a := range addrs {
		if a != "/ip4/127.0.0.1/tcp/0" {
			return fmt.Errorf("test listener %s refused: tests listen only on /ip4/127.0.0.1/tcp/0", a)
		}
	}
	return nil
}

// listenAt is the listen addresses a test host takes, past the guard: the
// run stops here, before any socket, if the guard is unset or refuses.
func listenAt(t *testing.T) []string {
	t.Helper()
	addrs := []string{testListen}
	if listenGuard == nil {
		t.Fatal("no listen guard: TestMain did not run")
	}
	if err := listenGuard(addrs); err != nil {
		t.Fatal(err)
	}
	return addrs
}

// testHost is the one libp2p.New in this package's tests: a host on
// listenAt's addresses, TCP, Noise, no relay, with opts after, checked to
// listen on loopback alone and closed at the test's end.
// TestListenOnlyThroughGuard refuses libp2p.New anywhere else.
func testHost(t *testing.T, opts ...libp2p.Option) host.Host {
	t.Helper()
	h, err := libp2p.New(append([]libp2p.Option{libp2p.ListenAddrStrings(listenAt(t)...), libp2p.Transport(tcp.NewTCPTransport), libp2p.Security(noise.ID, noise.New), libp2p.DisableRelay()}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	loopbackOnly(t, h)
	return h
}

// loopbackOnly fails the test if h listens anywhere but 127.0.0.1 (a
// /p2p-circuit listener of a store, which is no socket, aside).
func loopbackOnly(t *testing.T, h host.Host) {
	t.Helper()
	for _, a := range h.Network().ListenAddresses() {
		if isCircuit(a) {
			continue
		}
		ip, err := a.ValueForProtocol(ma.P_IP4)
		if err != nil || ip != "127.0.0.1" {
			h.Close()
			t.Fatalf("a test host listens on %s", a)
		}
	}
}

// clock is a test clock shared by a store and its devices.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

// newClock starts ten days into a period, far from its boundaries.
func newClock() *clock {
	p := pagestore.Period(time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC))
	return &clock{t: time.Unix(int64(p)*pagestore.TokenPeriod+10*86400, 0)}
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

func (c *clock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func (c *clock) Set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

// relay is the stock libp2p circuit relay, as the rendezvous runs it
// with no store listed (unlimited circuits), or, from startRendezvous,
// the rendezvous's relay with its store pool (slice 3b).
type relay struct {
	h     host.Host
	conns *seen
	svc   *storerelay.Service // the store pool, or nil
}

// startRendezvous is the rendezvous's relay as cmd/rendezvous runs it with
// CONCORD_STORE_RELAY_NODES set to stores: storerelay over the ordinary
// relay's own resources (internal/net), on a host of its own on
// 127.0.0.1. Every session in these tests comes from 127.0.0.1, so the
// relay takes any number of CONNECTs from it, and tests that hold many
// sessions at once count each under a key of its own (keyByPeer).
func startRendezvous(t *testing.T, stores []peer.ID, tune func(*storerelay.Config)) *relay {
	t.Helper()
	h := testHost(t)
	cfg := storerelay.Defaults(stores)
	// Every session here is 127.0.0.1: one address may ask for 30
	// circuits a minute (fix check 3b, N1), fewer than these tests open.
	cfg.ConnectsPerMinute = 1 << 20
	if tune != nil {
		tune(&cfg)
	}
	svc, err := storerelay.New(h, cnet.RendezvousRelayResources(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	return &relay{h: h, conns: watch(h), svc: svc}
}

func startRelay(t *testing.T) *relay {
	t.Helper()
	return startRelayWith(t, nil, relayv2.WithInfiniteLimits())
}

// startRelayWith is a relay whose relay service is given wrap's host (nil:
// the host itself) and opts.
func startRelayWith(t *testing.T, wrap func(host.Host) host.Host, opts ...relayv2.Option) *relay {
	t.Helper()
	h := testHost(t)
	var rh host.Host = h
	if wrap != nil {
		rh = wrap(h)
	}
	if _, err := relayv2.New(rh, opts...); err != nil {
		t.Fatal(err)
	}
	r := &relay{h: h, conns: watch(h)}
	return r
}

func (r *relay) info() peer.AddrInfo { return peer.AddrInfo{ID: r.h.ID(), Addrs: r.h.Addrs()} }

// ids is a store's list of the relays it takes circuits from: this relay.
func (r *relay) ids() []peer.ID { return []peer.ID{r.h.ID()} }

// list is the device's rendezvous list: this relay, at its addresses.
func (r *relay) list() []peer.AddrInfo { return []peer.AddrInfo{r.info()} }

// seen records every connection a host takes or makes.
type seen struct {
	mu    sync.Mutex
	conns []seenConn
}

type seenConn struct {
	peer   peer.ID
	remote ma.Multiaddr
	up     bool
	at     time.Time
}

func watch(h host.Host) *seen {
	s := &seen{}
	h.Network().Notify(&network.NotifyBundle{
		ConnectedF: func(_ network.Network, c network.Conn) {
			s.mu.Lock()
			s.conns = append(s.conns, seenConn{c.RemotePeer(), c.RemoteMultiaddr(), true, time.Now()})
			s.mu.Unlock()
		},
		DisconnectedF: func(_ network.Network, c network.Conn) {
			s.mu.Lock()
			s.conns = append(s.conns, seenConn{c.RemotePeer(), c.RemoteMultiaddr(), false, time.Now()})
			s.mu.Unlock()
		},
	})
	return s
}

func (s *seen) all() []seenConn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]seenConn(nil), s.conns...)
}

func (s *seen) count() int { return len(s.all()) }

// store is an in-process store on 127.0.0.1:0 with the token on, reached
// through r. The Social switch is read from the store's own Config.Getenv,
// for this store alone; the process environment is not touched.
type store struct {
	dir   string
	h     host.Host
	st    *pagestore.Store
	tk    *pagestore.Tokens
	conns *seen
}

func startStore(t *testing.T, r *relay, clk *clock) *store {
	t.Helper()
	return startStoreWith(t, r, clk, nil)
}

// startStoreWith is startStore with tune given the store's Config first.
func startStoreWith(t *testing.T, r *relay, clk *clock, tune func(*pagestore.Config)) *store {
	t.Helper()
	dir, _ := newStoreDir(t)
	return startStoreAt(t, dir, r, clk, tune)
}

// newStoreDir is a store's directory with its key made, and its node id:
// a rendezvous lists a store by it before the store starts.
func newStoreDir(t *testing.T) (string, peer.ID) {
	t.Helper()
	dir := t.TempDir()
	priv, err := pagestore.NodeKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return dir, id
}

// startStoreAt is the store of dir (newStoreDir), reached through r, as
// runNode makes it with --relay naming r.
// wrap, if given, is the host the store serves on (a lying store's).
func startStoreAt(t *testing.T, dir string, r *relay, clk *clock, tune func(*pagestore.Config), wrap ...func(host.Host) host.Host) *store {
	t.Helper()
	priv, err := pagestore.NodeKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	h, err := pagestore.NewRelayedHost(priv, listenAt(t), r.ids())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	loopbackOnly(t, h)
	if err := pagestore.AcceptRelayed(h, r.ids()); err != nil {
		t.Fatal(err)
	}
	tk, err := pagestore.LoadTokens(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := pagestore.Config{Dir: dir, MaxDisk: 64 * pagestore.AllocBytes, DailyBytes: 30e9, Now: clk.Now,
		Token: true, Tokens: tk,
		Getenv: func(k string) string {
			if k == pages.SocialEnv {
				return "1"
			}
			return ""
		}}
	if tune != nil {
		tune(&cfg)
	}
	st, err := pagestore.Open(cfg, []byte(h.ID()))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var served host.Host = h
	for _, w := range wrap {
		served = w(served)
	}
	st.Attach(ctx, served, func(err error) { t.Errorf("GC: %v", err) })
	t.Cleanup(func() { cancel(); h.Close(); st.Close() })
	s := &store{dir: dir, h: h, st: st, tk: tk, conns: watch(h)}
	if err := pagestore.KeepReservation(ctx, h, r.info()); err != nil {
		t.Fatal(err)
	}
	return s
}

// path is the circuit address of s at r, as a device is given it.
func (s *store) path(t *testing.T, r *relay) Path {
	t.Helper()
	var tcpAddr ma.Multiaddr
	for _, a := range r.h.Addrs() {
		if _, err := a.ValueForProtocol(ma.P_TCP); err == nil {
			tcpAddr = a
		}
	}
	p, err := ParsePath(fmt.Sprintf("%s/p2p/%s/p2p-circuit/p2p/%s", tcpAddr, r.h.ID(), s.h.ID()))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// trace is what a device's sessions did, in order.
type trace struct {
	mu   sync.Mutex
	evs  []traceEv
	host map[peer.ID]host.Host
}

type traceEv struct {
	kind Kind
	id   peer.ID
	verb string
	at   time.Time
}

func traced(d *Device) *trace {
	tr := &trace{host: map[peer.ID]host.Host{}}
	d.trace = func(k Kind, h host.Host, verb string) {
		tr.mu.Lock()
		tr.evs = append(tr.evs, traceEv{k, h.ID(), verb, time.Now()})
		tr.host[h.ID()] = h
		tr.mu.Unlock()
	}
	return tr
}

func (tr *trace) events() []traceEv {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return append([]traceEv(nil), tr.evs...)
}

// sessions is each session's kind and verbs, in the order opened.
func (tr *trace) sessions() (ids []peer.ID, kinds map[peer.ID]Kind, verbs map[peer.ID][]string) {
	kinds, verbs = map[peer.ID]Kind{}, map[peer.ID][]string{}
	for _, e := range tr.events() {
		if e.verb == "" {
			ids = append(ids, e.id)
			kinds[e.id] = e.kind
			continue
		}
		verbs[e.id] = append(verbs[e.id], e.verb)
	}
	return
}

func tctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return c
}

func newKey(t *testing.T) ed25519.PrivateKey {
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// buyAndSpend takes d through the whole token way with code, moving clk
// to each step's time: the fetch's wait, the fetch, the issue, the spend.
func buyAndSpend(t *testing.T, d *Device, clk *clock, code string, a ed25519.PrivateKey) {
	t.Helper()
	if err := d.StartToken(code, nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		next, done, err := d.TokenStep(tctx(t), a, 1, 2)
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if done {
			return
		}
		clk.Set(next)
	}
	t.Fatal("the token way did not end in five steps")
}

// toFetch takes a device whose code was just taken to its key's fetch: the
// first step dials nothing and names the fetch's time, FetchGap to
// FetchGap+FetchSpread from now, and clk is set to it.
func toFetch(t *testing.T, d *Device, clk *clock, a ed25519.PrivateKey) {
	t.Helper()
	start := clk.Now()
	next, done, err := d.TokenStep(tctx(t), a, 1, 2)
	if err != nil || done {
		t.Fatal(done, err)
	}
	if gap := next.Sub(start); gap < FetchGap || gap >= FetchGap+FetchSpread {
		t.Fatalf("the fetch %s after the code", gap)
	}
	clk.Set(next)
}
