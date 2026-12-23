package storerelay

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	ma "github.com/multiformats/go-multiaddr"
)

// Every host here dials out but the relay, which listens on 127.0.0.1 at a
// port the kernel picks: the literal, not a constant, so a changed constant
// cannot move it.
func relayHost(t *testing.T) host.Host {
	t.Helper()
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"), libp2p.Transport(tcp.NewTCPTransport),
		libp2p.Security(noise.ID, noise.New))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	for _, a := range h.Network().ListenAddresses() {
		if _, err := a.ValueForProtocol(ma.P_CIRCUIT); err == nil {
			continue // the circuit transport's, no socket
		}
		if ip, err := a.ValueForProtocol(ma.P_IP4); err != nil || ip != "127.0.0.1" {
			t.Fatalf("the relay listens on %s", a)
		}
	}
	return h
}

// dialHost is a host that listens on no socket: a store, which reserves
// and takes circuits through it, or a client.
func dialHost(t *testing.T) host.Host {
	t.Helper()
	h, err := libp2p.New(libp2p.NoListenAddrs, libp2p.Transport(tcp.NewTCPTransport), libp2p.Security(noise.ID, noise.New), libp2p.EnableRelay())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	return h
}

// ordinaryRes is the ordinary relay as the rendezvous runs it (no
// per-circuit limit), with max circuits a peer.
func ordinaryRes(max int) relay.Resources {
	r := relay.DefaultResources()
	r.Limit = nil
	r.MaxCircuits = max
	r.MaxReservations = 512
	r.MaxReservationsPerIP = 64
	return r
}

// keys gives each client peer a client address of the test's choosing:
// every host here is on 127.0.0.1.
type keys struct {
	mu sync.Mutex
	by map[peer.ID]string
}

func (k *keys) set(p peer.ID, key string) { k.mu.Lock(); k.by[p] = key; k.mu.Unlock() }

func (k *keys) of(c network.Conn) (string, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if v, ok := k.by[c.RemotePeer()]; ok {
		return v, true
	}
	return "other", true
}

// fakeClock is a day the test moves.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

type rig struct {
	r   host.Host
	svc *Service
	k   *keys
	clk *fakeClock
}

func newRig(t *testing.T, ordMax int, stores []peer.ID, tune func(*Config)) *rig {
	t.Helper()
	r := relayHost(t)
	k := &keys{by: map[peer.ID]string{}}
	clk := &fakeClock{t: time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)}
	cfg := Defaults(stores)
	cfg.ClientKey = k.of
	cfg.Now = clk.Now
	if tune != nil {
		tune(&cfg)
	}
	svc, err := New(r, ordinaryRes(ordMax), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	return &rig{r: r, svc: svc, k: k, clk: clk}
}

func (g *rig) info() peer.AddrInfo { return peer.AddrInfo{ID: g.r.ID(), Addrs: g.r.Addrs()} }

const xfer = "/test/xfer/1"

// serve makes h answer xfer: a request names n and a direction; the
// server sends n bytes, or takes n bytes and answers one.
func serve(h host.Host) {
	h.SetStreamHandler(xfer, func(s network.Stream) {
		defer s.Close()
		var hdr [9]byte
		if _, err := io.ReadFull(s, hdr[:]); err != nil {
			s.Reset()
			return
		}
		n := int64(binary.BigEndian.Uint64(hdr[1:]))
		if hdr[0] == 0 {
			if _, err := io.CopyN(s, zeros{}, n); err != nil {
				s.Reset()
			}
			return
		}
		if _, err := io.CopyN(io.Discard, s, n); err != nil {
			s.Reset()
			return
		}
		_, _ = s.Write([]byte{1})
	})
}

type zeros struct{}

func (zeros) Read(b []byte) (int, error) { clear(b); return len(b), nil }

// reserve makes a store reserve at g.
func reserve(t *testing.T, g *rig, st host.Host) error {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := client.Reserve(c, st, g.info())
	return err
}

// circuit opens a circuit from c to dest through g and an xfer stream on it.
func circuit(t *testing.T, g *rig, c host.Host, dest peer.ID) (network.Stream, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.Connect(ctx, g.info()); err != nil {
		t.Fatal(err)
	}
	ca := g.r.Addrs()[0].Encapsulate(ma.StringCast(fmt.Sprintf("/p2p/%s/p2p-circuit", g.r.ID())))
	c.Peerstore().AddAddr(dest, ca, peerstore.TempAddrTTL)
	return c.NewStream(network.WithAllowLimitedConn(ctx, "t"), dest, xfer)
}

// fetch asks for n bytes on s and reads them, returning how many came.
func fetch(s network.Stream, n int64) (int64, error) {
	var hdr [9]byte
	binary.BigEndian.PutUint64(hdr[1:], uint64(n))
	if _, err := s.Write(hdr[:]); err != nil {
		return 0, err
	}
	_ = s.SetReadDeadline(time.Now().Add(20 * time.Second))
	return io.Copy(io.Discard, s)
}

// send sends n bytes on s and waits for the answer.
func send(s network.Stream, n int64) error {
	var hdr [9]byte
	hdr[0] = 1
	binary.BigEndian.PutUint64(hdr[1:], uint64(n))
	if _, err := s.Write(hdr[:]); err != nil {
		return err
	}
	if _, err := io.CopyN(s, zeros{}, n); err != nil {
		return err
	}
	_ = s.SetReadDeadline(time.Now().Add(20 * time.Second))
	var b [1]byte
	_, err := io.ReadFull(s, b[:])
	return err
}

// store is a listed store with a reservation at g, serving xfer.
func store(t *testing.T, g *rig, st host.Host) {
	t.Helper()
	serve(st)
	if err := reserve(t, g, st); err != nil {
		t.Fatalf("the store's reservation: %v", err)
	}
}

// TestNoStoresNoPool: New refuses an empty list; with none the rendezvous
// does not call it (cmd/rendezvous TestStorePoolOffByDefault).
func TestNoStoresNoPool(t *testing.T) {
	r := relayHost(t)
	if _, err := New(r, ordinaryRes(64), Config{}); !errors.Is(err, ErrNoStores) {
		t.Fatalf("an empty list: %v", err)
	}
	if _, err := New(r, ordinaryRes(64), Defaults([]peer.ID{r.ID()})); err == nil {
		t.Fatal("a relay that lists itself was taken")
	}
	c := Defaults([]peer.ID{"x"})
	c.MaxPerAddr = 0
	if _, err := New(r, ordinaryRes(64), c); err == nil {
		t.Fatal("a zero count was taken")
	}
}

// TestStoreCircuit: a listed store reserves in the store pool, a client
// reaches it, and a get of a whole object (5 MiB) and a put of one pass
// under the default allowance. What the pool keeps is the client's
// address, its bytes and its circuits, nothing about what crossed.
func TestStoreCircuit(t *testing.T) {
	st := dialHost(t)
	g := newRig(t, 64, []peer.ID{st.ID()}, nil)
	store(t, g, st)
	c := dialHost(t)
	g.k.set(c.ID(), "198.51.100.7")
	s, err := circuit(t, g, c, st.ID())
	if err != nil {
		t.Fatal(err)
	}
	if n, err := fetch(s, 5<<20); err != nil || n != 5<<20 {
		t.Fatalf("a 5 MiB get through the pool: %d, %v", n, err)
	}
	s, err = c.NewStream(network.WithAllowLimitedConn(context.Background(), "t"), st.ID(), xfer)
	if err != nil {
		t.Fatal(err)
	}
	if err := send(s, 5<<20); err != nil {
		t.Fatalf("a 5 MiB put through the pool: %v", err)
	}
	held := strings.Join(g.svc.Held(), "\n")
	if !strings.Contains(held, "addr:198.51.100.7 ") || !strings.Contains(held, "store:"+st.ID().String()) {
		t.Fatalf("held:\n%s", held)
	}
	for _, l := range g.svc.Held() {
		if strings.HasPrefix(l, "addr:198.51.100.7 ") && !strings.Contains(l, "live=1") {
			t.Fatalf("the open circuit is not counted: %s", l)
		}
	}
	c.Network().ClosePeer(st.ID())
	waitFor(t, func() bool { return strings.Contains(strings.Join(g.svc.Held(), "\n"), "live=0") })
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if ok() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("timed out")
}

// TestRefusesUnlisted (§10 slice 3: the relay refuses a circuit to anything
// not on its list). A store not on the list gets no reservation in the
// store pool and no circuit from it: it is a peer like any other, and
// reaching it is the ordinary relay's (unchanged), which the pool's
// counts never see. The pool's own rule refuses both, apart from the
// dispatcher that keeps them from reaching it.
func TestRefusesUnlisted(t *testing.T) {
	listed, other := dialHost(t), dialHost(t)
	g := newRig(t, 64, []peer.ID{listed.ID()}, nil)
	store(t, g, listed)
	store(t, g, other) // into the ordinary relay
	c := dialHost(t)
	s, err := circuit(t, g, c, other.ID())
	if err != nil {
		t.Fatal(err)
	}
	if n, err := fetch(s, 1<<10); err != nil || n != 1<<10 {
		t.Fatalf("the ordinary relay: %d, %v", n, err)
	}
	for _, l := range g.svc.Held() {
		if strings.HasPrefix(l, "addr:") {
			t.Fatalf("a circuit to an unlisted peer was counted in the store pool: %s", l)
		}
	}
	acl := listACL(g.svc.listed)
	if acl.AllowReserve(other.ID(), nil) || acl.AllowConnect(c.ID(), nil, other.ID()) {
		t.Fatal("the store pool's rule takes an unlisted peer")
	}
	if !acl.AllowReserve(listed.ID(), nil) || !acl.AllowConnect(c.ID(), nil, listed.ID()) {
		t.Fatal("the store pool's rule refuses a listed store")
	}
}

// TestRefusesUnlistedAtPool: with a dispatcher that sends everything to
// the pool, the pool's rule alone refuses a reservation from, and so a
// circuit to, a peer not on the list.
func TestRefusesUnlistedAtPool(t *testing.T) {
	listed, other := dialHost(t), dialHost(t)
	g := newRig(t, 64, []peer.ID{listed.ID()}, nil)
	g.r.SetStreamHandler("/libp2p/circuit/relay/0.2.0/hop", func(s network.Stream) { g.svc.storeHop(s) })
	serve(other)
	if err := reserve(t, g, other); err == nil {
		t.Fatal("the store pool took a reservation from a peer not on its list")
	}
	store(t, g, listed)
	c := dialHost(t)
	s, err := circuit(t, g, c, listed.ID())
	if err != nil {
		t.Fatal(err)
	}
	if n, err := fetch(s, 1<<10); err != nil || n != 1<<10 {
		t.Fatalf("a listed store: %d, %v", n, err)
	}
}

// TestAddressBudget (§10 slice 3: the relay stops at an address's budget).
// An address that has spent its day: its circuit in flight is cut at the
// budget and a tenth, its next circuit is refused, and another address is
// carried as before. The next UTC day it is carried again.
func TestAddressBudget(t *testing.T) {
	st := dialHost(t)
	g := newRig(t, 64, []peer.ID{st.ID()}, func(c *Config) { c.AddrDailyBytes = 1 << 20 })
	store(t, g, st)
	a1, a2, b := dialHost(t), dialHost(t), dialHost(t)
	g.k.set(a1.ID(), "203.0.113.1")
	g.k.set(a2.ID(), "203.0.113.1")
	g.k.set(b.ID(), "2001:db8:1:2::/64")
	s, err := circuit(t, g, a1, st.ID())
	if err != nil {
		t.Fatal(err)
	}
	n, err := fetch(s, 4<<20)
	if err == nil || n >= 4<<20 || n > (1<<20)+(1<<20)/10 {
		t.Fatalf("a circuit past its address's day: %d bytes, %v", n, err)
	}
	if n < 1<<19 {
		t.Fatalf("cut at %d bytes, well before the budget", n)
	}
	if _, err := circuit(t, g, a2, st.ID()); err == nil {
		t.Fatal("a new circuit from a spent address was carried")
	}
	s, err = circuit(t, g, b, st.ID())
	if err != nil {
		t.Fatalf("another address: %v", err)
	}
	if n, err := fetch(s, 512<<10); err != nil || n != 512<<10 {
		t.Fatalf("another address: %d, %v", n, err)
	}
	g.clk.add(24 * time.Hour)
	a3 := dialHost(t)
	g.k.set(a3.ID(), "203.0.113.1")
	s, err = circuit(t, g, a3, st.ID())
	if err != nil {
		t.Fatalf("the next day: %v", err)
	}
	if n, err := fetch(s, 512<<10); err != nil || n != 512<<10 {
		t.Fatalf("the next day: %d, %v", n, err)
	}
}

// TestAddressBudgetAtAdmit: an address that has spent its day, in a
// circuit that ended inside the tenth over, gets no new circuit, though no
// byte of it is past the hard stop.
func TestAddressBudgetAtAdmit(t *testing.T) {
	st := dialHost(t)
	g := newRig(t, 64, []peer.ID{st.ID()}, func(c *Config) { c.AddrDailyBytes = 1 << 20 })
	store(t, g, st)
	a1, a2 := dialHost(t), dialHost(t)
	g.k.set(a1.ID(), "203.0.113.9")
	g.k.set(a2.ID(), "203.0.113.9")
	s, err := circuit(t, g, a1, st.ID())
	if err != nil {
		t.Fatal(err)
	}
	if n, err := fetch(s, (1<<20)+(32<<10)); err != nil || n != (1<<20)+(32<<10) {
		t.Fatalf("a circuit inside the tenth over: %d, %v", n, err)
	}
	s.Close()
	if _, err := circuit(t, g, a2, st.ID()); err == nil {
		t.Fatal("a new circuit from an address past its day was taken")
	}
}

// TestDailyTotal: the relay's day, every address together: past it and a
// tenth every store circuit is cut, at it no new one is taken.
func TestDailyTotal(t *testing.T) {
	st := dialHost(t)
	g := newRig(t, 64, []peer.ID{st.ID()}, func(c *Config) { c.DailyBytes = 2 << 20 })
	store(t, g, st)
	var got int64
	for i := 0; i < 3; i++ {
		c := dialHost(t)
		g.k.set(c.ID(), fmt.Sprintf("192.0.2.%d", i+1))
		s, err := circuit(t, g, c, st.ID())
		if err != nil {
			if got < 2<<20 {
				t.Fatalf("refused at %d bytes, before the day's total", got)
			}
			return
		}
		n, _ := fetch(s, 1<<20)
		got += n
		if got > (2<<20)+(2<<20)/10+(1<<20) {
			t.Fatalf("%d bytes carried past the day's total", got)
		}
	}
	t.Fatalf("three circuits taken past a day of 2 MiB (%d bytes)", got)
}

// TestDailyTotalCuts: one circuit that would carry past the relay's day
// and a tenth is cut there, whichever address it is from.
func TestDailyTotalCuts(t *testing.T) {
	st := dialHost(t)
	g := newRig(t, 64, []peer.ID{st.ID()}, func(c *Config) { c.DailyBytes = 2 << 20 })
	store(t, g, st)
	s, err := circuit(t, g, dialHost(t), st.ID())
	if err != nil {
		t.Fatal(err)
	}
	if n, err := fetch(s, 8<<20); err == nil || n > (2<<20)+(2<<20)/10 {
		t.Fatalf("a circuit past the relay's day: %d, %v", n, err)
	}
}

// TestCircuitAllowance: one circuit past its allowance is cut; the next
// circuit from the same address is carried.
func TestCircuitAllowance(t *testing.T) {
	st := dialHost(t)
	g := newRig(t, 64, []peer.ID{st.ID()}, func(c *Config) { c.CircuitBytes = 1 << 20 })
	store(t, g, st)
	c := dialHost(t)
	s, err := circuit(t, g, c, st.ID())
	if err != nil {
		t.Fatal(err)
	}
	if n, err := fetch(s, 2<<20); err == nil || n > 1<<20 {
		t.Fatalf("a circuit past its allowance: %d, %v", n, err)
	}
	// The other way: what the client sends counts the same.
	s, err = circuit(t, g, dialHost(t), st.ID())
	if err != nil {
		t.Fatal(err)
	}
	if err := send(s, 2<<20); err == nil {
		t.Fatal("a circuit sent past its allowance")
	}
	s, err = circuit(t, g, dialHost(t), st.ID())
	if err != nil {
		t.Fatal(err)
	}
	if n, err := fetch(s, 512<<10); err != nil || n != 512<<10 {
		t.Fatalf("the next circuit: %d, %v", n, err)
	}
}

// TestCircuitLife: a circuit is cut at its life.
func TestCircuitLife(t *testing.T) {
	st := dialHost(t)
	g := newRig(t, 64, []peer.ID{st.ID()}, func(c *Config) { c.CircuitLife = 500 * time.Millisecond })
	store(t, g, st)
	c := dialHost(t)
	s, err := circuit(t, g, c, st.ID())
	if err != nil {
		t.Fatal(err)
	}
	if n, err := fetch(s, 1<<10); err != nil || n != 1<<10 {
		t.Fatal(n, err)
	}
	waitFor(t, s.Conn().IsClosed)
	waitFor(t, func() bool { return strings.Contains(strings.Join(g.svc.Held(), "\n"), "live=0") })
}

// TestPoolsSeparate (§10 slice 3: store circuits never take one of the
// ordinary circuits), both ways. A store pool that is full leaves a
// client's ordinary circuits free; a client whose ordinary circuits are
// all taken still reaches a store through the pool.
func TestPoolsSeparate(t *testing.T) {
	st := dialHost(t)
	g := newRig(t, 2, []peer.ID{st.ID()}, func(c *Config) { c.MaxCircuits = 2 })
	store(t, g, st)
	nat1, nat2, nat3 := dialHost(t), dialHost(t), dialHost(t)
	for _, n := range []host.Host{nat1, nat2, nat3} {
		store(t, g, n) // NAT'd peers, in the ordinary relay
	}

	// A client whose ordinary circuits are all taken (two a peer) ...
	c := dialHost(t)
	for _, n := range []host.Host{nat1, nat2} {
		s, err := circuit(t, g, c, n.ID())
		if err != nil {
			t.Fatalf("an ordinary circuit: %v", err)
		}
		if n, err := fetch(s, 1); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
	if _, err := circuit(t, g, c, nat3.ID()); err == nil {
		t.Fatal("the ordinary relay carried a third circuit for one peer")
	}
	// ... still reaches a store through the pool.
	s, err := circuit(t, g, c, st.ID())
	if err != nil {
		t.Fatalf("a store circuit with the client's ordinary circuits full: %v", err)
	}
	if n, err := fetch(s, 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}

	// The store pool full (two circuits held, c's and e's) ...
	e := dialHost(t)
	s, err = circuit(t, g, e, st.ID())
	if err != nil {
		t.Fatal(err)
	}
	if n, err := fetch(s, 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	d := dialHost(t)
	if _, err := circuit(t, g, d, st.ID()); err == nil {
		t.Fatal("a third store circuit past the pool's two")
	}
	// ... leaves the ordinary circuits free, the same client's included.
	for _, n := range []host.Host{nat3, nat1} {
		s, err := circuit(t, g, d, n.ID())
		if err != nil {
			t.Fatalf("an ordinary circuit with the store pool full: %v", err)
		}
		if n, err := fetch(s, 1); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
}

// TestPerAddressCircuits: one address holds at most MaxPerAddr store
// circuits at once; another address is not held by it.
func TestPerAddressCircuits(t *testing.T) {
	st := dialHost(t)
	g := newRig(t, 64, []peer.ID{st.ID()}, func(c *Config) { c.MaxPerAddr = 2 })
	store(t, g, st)
	for i := 0; i < 2; i++ {
		c := dialHost(t)
		g.k.set(c.ID(), "203.0.113.9")
		if _, err := circuit(t, g, c, st.ID()); err != nil {
			t.Fatal(err)
		}
	}
	c := dialHost(t)
	g.k.set(c.ID(), "203.0.113.9")
	if _, err := circuit(t, g, c, st.ID()); err == nil {
		t.Fatal("a third circuit from one address")
	}
	if _, err := circuit(t, g, dialHost(t), st.ID()); err != nil {
		t.Fatalf("another address: %v", err)
	}
}

// TestUnknownAddressRefused: a connection whose client address is not
// known (behind an edge that does not say) gets no store circuit.
func TestUnknownAddressRefused(t *testing.T) {
	st := dialHost(t)
	g := newRig(t, 64, []peer.ID{st.ID()}, func(c *Config) { c.ClientKey = func(network.Conn) (string, bool) { return "", false } })
	store(t, g, st)
	if _, err := circuit(t, g, dialHost(t), st.ID()); err == nil {
		t.Fatal("a store circuit from an unknown address")
	}
}

// TestDayForgets: what the pool holds of an address with no circuit is
// gone when the UTC day turns.
func TestDayForgets(t *testing.T) {
	st := dialHost(t)
	g := newRig(t, 64, []peer.ID{st.ID()}, nil)
	store(t, g, st)
	c := dialHost(t)
	g.k.set(c.ID(), "203.0.113.50")
	s, err := circuit(t, g, c, st.ID())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fetch(s, 1); err != nil {
		t.Fatal(err)
	}
	c.Network().ClosePeer(st.ID())
	waitFor(t, func() bool { return strings.Contains(strings.Join(g.svc.Held(), "\n"), "live=0") })
	g.clk.add(24 * time.Hour)
	g.svc.mu.Lock()
	g.svc.roll(g.clk.Now())
	g.svc.mu.Unlock()
	if strings.Contains(strings.Join(g.svc.Held(), "\n"), "203.0.113.50") {
		t.Fatalf("an idle address kept past its day: %v", g.svc.Held())
	}
}

// TestAddrKey: an IPv4 address, an IPv6 /64.
func TestAddrKey(t *testing.T) {
	for in, want := range map[string]string{
		"/ip4/198.51.100.3/tcp/4001":              "198.51.100.3",
		"/ip6/2001:db8:1:2:3:4:5:6/tcp/4001":      "2001:db8:1:2::/64",
		"/ip6/2001:db8:1:2:ffff::1/udp/1/quic-v1": "2001:db8:1:2::/64",
		"/ip6/::ffff:198.51.100.3/tcp/1":          "198.51.100.3",
	} {
		if got, ok := AddrKey(ma.StringCast(in)); !ok || got != want {
			t.Errorf("%s: %q %v, want %q", in, got, ok, want)
		}
	}
	if _, ok := AddrKey(ma.StringCast("/dns/example.com/tcp/1")); ok {
		t.Error("a name has no address key")
	}
}
