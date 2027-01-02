package net

// A measuring harness for direct links: two real Hosts behind stateful
// firewalls, a rendezvous relay with the production resources between them,
// all on a simulated UDP network inside the test process. It answers two
// questions with numbers rather than belief: how much faster a large file
// moves once the devices hold a direct (hole-punched) connection than while
// the relay carries it, and, when the punch cannot succeed, how soon the file
// moves over the relay anyway.
//
// What the simulation is, exactly. Each device sits behind a firewall that
// lets a packet in only from an address the device has already sent to (the
// filtering of a port-restricted cone NAT, or of a home router's IPv6
// firewall). There is no address translation: a device's listen address is
// its public address. So the harness starts where a device already knows
// its public address; how a device behind an IPv4 home router learns one
// (FINDINGS section 3 of the late-DM investigation) is NOT exercised here.
// Uplinks are token buckets on every datagram a node writes, and every
// datagram is delayed by a fixed one-way latency. The relay's uplink is the
// knob that stands in for "the small relay".
//
// Defaults keep the run short. Bigger runs, for numbers worth quoting:
//
//	CONCORD_DIRECT_MIB=64 CONCORD_DIRECT_RELAY_MBIT=20 CONCORD_DIRECT_PEER_MBIT=200 \
//	  go test ./internal/net -run 'TestDirectLink' -v
//
// CONCORD_DIRECT_RELAY_MBIT=0 leaves the relay unshaped, which measures the
// cost of the extra hop alone (in-process, so CPU rather than wire).

import (
	"context"
	"crypto/rand"
	"fmt"
	stdnet "net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	relayv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/libp2p/go-libp2p/p2p/transport/quicreuse"
	"github.com/marcopolo/simnet"
	"github.com/multiformats/go-multiaddr"
	"golang.org/x/time/rate"

	"github.com/ZahakJ/concord/internal/identity"
)

// simNet routes datagrams between the simulated nodes: fixed latency, a
// stateful firewall per node (simnet.SimpleFirewallRouter), and a list of IP
// pairs that may not reach each other at all, which is how a punch is made to
// fail.
type simNet struct {
	fw      simnet.SimpleFirewallRouter
	latency time.Duration

	mu      sync.Mutex
	blocked map[[2]string]bool
	// toIP counts datagrams delivered towards an IP, so a test can see which
	// way the bytes went (a direct transfer sends next to nothing to the relay).
	toIP map[string]*atomic.Int64
	// dropped counts datagrams refused by block: proof a punch was tried.
	dropped atomic.Int64
}

func newSimNet(latency time.Duration) *simNet {
	return &simNet{latency: latency, blocked: map[[2]string]bool{}, toIP: map[string]*atomic.Int64{}}
}

func ipOf(a stdnet.Addr) string {
	if u, ok := a.(*stdnet.UDPAddr); ok {
		return u.IP.String()
	}
	h, _, _ := stdnet.SplitHostPort(a.String())
	return h
}

func (s *simNet) block(a, b string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blocked[[2]string{a, b}] = true
	s.blocked[[2]string{b, a}] = true
}

func (s *simNet) delivered(ip string) int64 {
	s.mu.Lock()
	c := s.toIP[ip]
	s.mu.Unlock()
	if c == nil {
		return 0
	}
	return c.Load()
}

func (s *simNet) RecvPacket(p *simnet.Packet) {
	from, to := ipOf(p.From), ipOf(p.To)
	s.mu.Lock()
	if s.blocked[[2]string{from, to}] {
		s.mu.Unlock()
		s.dropped.Add(1)
		return
	}
	c := s.toIP[to]
	if c == nil {
		c = new(atomic.Int64)
		s.toIP[to] = c
	}
	s.mu.Unlock()
	c.Add(1)
	if s.latency <= 0 {
		s.fw.RecvPacket(p)
		return
	}
	time.AfterFunc(s.latency, func() { s.fw.RecvPacket(p) })
}

// shapedConn is a simulated UDP socket whose writes are paced by a token
// bucket: the node's uplink.
type shapedConn struct {
	*simnet.SimConn
	lim *rate.Limiter
}

func (c *shapedConn) WriteTo(p []byte, addr stdnet.Addr) (int, error) {
	if c.lim != nil {
		_ = c.lim.WaitN(context.Background(), len(p))
	}
	return c.SimConn.WriteTo(p, addr)
}

type srcIP struct{ ip atomic.Pointer[stdnet.IP] }

func (m *srcIP) PreferredSourceIPForDestination(*stdnet.UDPAddr) (stdnet.IP, error) {
	return *m.ip.Load(), nil
}

// onSimNet is the libp2p option that puts a host's QUIC sockets on the
// simulated network, behind a firewall unless public, with its uplink shaped
// to mbit megabits a second (0 = unshaped).
func (s *simNet) onSimNet(public bool, mbit float64) libp2p.Option {
	m := &srcIP{}
	return libp2p.QUICReuse(
		quicreuse.NewConnManager,
		quicreuse.OverrideSourceIPSelector(func() (quicreuse.SourceIPSelector, error) { return m, nil }),
		quicreuse.OverrideListenUDP(func(_ string, addr *stdnet.UDPAddr) (stdnet.PacketConn, error) {
			m.ip.Store(&addr.IP)
			if public {
				s.fw.SetAddrPubliclyReachable(addr)
			}
			c := simnet.NewSimConn(addr)
			c.SetUpPacketReceiver(s)
			s.fw.AddNode(addr, c)
			sc := &shapedConn{SimConn: c}
			if mbit > 0 {
				bytesPerSec := mbit * 1e6 / 8
				sc.lim = rate.NewLimiter(rate.Limit(bytesPerSec), 64<<10)
			}
			return sc, nil
		}))
}

// simRendezvous is the relay half of cmd/rendezvous on the simulated network,
// with RendezvousRelayResources, so the relay path carries exactly the
// production limits.
func simRendezvous(t *testing.T, sn *simNet, ip string, mbit float64) peer.AddrInfo {
	t.Helper()
	h, err := libp2p.New(
		sn.onSimNet(true, mbit),
		libp2p.ListenAddrStrings(fmt.Sprintf("/ip4/%s/udp/4001/quic-v1", ip)),
		libp2p.DisableRelay(),
	)
	if err != nil {
		t.Fatalf("rendezvous host: %v", err)
	}
	if _, err := relayv2.New(h, relayv2.WithResources(RendezvousRelayResources())); err != nil {
		t.Fatalf("rendezvous relay: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return peer.AddrInfo{ID: h.ID(), Addrs: h.Addrs()}
}

// simDevice is a real Concord Host (New, with every option the product
// passes) whose sockets are on the simulated network behind a firewall.
func simDevice(t *testing.T, ctx context.Context, sn *simNet, ip string, mbit float64, boot peer.AddrInfo) *Host {
	t.Helper()
	id, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(ctx, Config{
		Identity:       id,
		ListenAddrs:    []string{fmt.Sprintf("/ip4/%s/udp/4001/quic-v1", ip)},
		EnableDHT:      true,
		BootstrapPeers: []peer.AddrInfo{boot},
		testOpts:       []libp2p.Option{sn.onSimNet(false, mbit)},
	})
	if err != nil {
		t.Fatalf("device on %s: %v", ip, err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func directConn(h host.Host, p peer.ID) bool {
	for _, c := range h.Network().ConnsToPeer(p) {
		if !isRelayAddr(c.RemoteMultiaddr()) {
			return true
		}
	}
	return false
}

func envFloat(name string, def float64) float64 {
	if v, err := strconv.ParseFloat(os.Getenv(name), 64); err == nil {
		return v
	}
	return def
}

// pair is the topology: rendezvous at 1.0.0.1, devices A and B behind their
// own firewalls at 2.0.0.1 and 3.0.0.1.
type pair struct {
	sn       *simNet
	relay    peer.AddrInfo
	a, b     *Host
	relayIP  string
	fileSize int
	// served counts the frames B has handed to the transport.
	served atomic.Int64
}

const (
	relayIP = "1.0.0.1"
	aIP     = "2.0.0.1"
	bIP     = "3.0.0.1"
)

func newPair(t *testing.T, ctx context.Context, punchable bool) *pair {
	t.Helper()
	sn := newSimNet(time.Duration(envFloat("CONCORD_DIRECT_LATENCY_MS", 15)) * time.Millisecond)
	if !punchable {
		sn.block(aIP, bIP)
	}
	relayMbit := envFloat("CONCORD_DIRECT_RELAY_MBIT", 20)
	peerMbit := envFloat("CONCORD_DIRECT_PEER_MBIT", 200)
	p := &pair{sn: sn, relayIP: relayIP, fileSize: int(envFloat("CONCORD_DIRECT_MIB", 8)) << 20}
	p.relay = simRendezvous(t, sn, relayIP, relayMbit)
	p.a = simDevice(t, ctx, sn, aIP, peerMbit, p.relay)
	p.b = simDevice(t, ctx, sn, bIP, peerMbit, p.relay)

	chunk := make([]byte, 1<<20)
	_, _ = rand.Read(chunk)
	p.b.HandleFiles(func(_ context.Context, _ peer.ID, _ []byte, send func([]byte) error) {
		for sent := 0; sent < p.fileSize; sent += len(chunk) {
			if send(chunk) != nil {
				return
			}
			p.served.Add(1)
		}
	})

	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) && (circuitAddrOf(p.a) == nil || circuitAddrOf(p.b) == nil) {
		time.Sleep(50 * time.Millisecond)
	}
	if circuitAddrOf(p.a) == nil || circuitAddrOf(p.b) == nil {
		t.Fatalf("no relay reservation: a=%v b=%v", p.a.Addrs(), p.b.Addrs())
	}
	return p
}

// connectViaRelay is how two devices meet today: A dials B's circuit.
func (p *pair) connectViaRelay(t *testing.T, ctx context.Context) {
	t.Helper()
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := p.a.Connect(cctx, peer.AddrInfo{ID: p.b.PeerID(), Addrs: []multiaddr.Multiaddr{circuitAddrOf(p.b)}}); err != nil {
		t.Fatalf("connect over the relay: %v", err)
	}
}

type transfer struct {
	firstFrame time.Duration
	total      time.Duration
	bytes      int
	// toRelay is the datagrams delivered to the relay during the transfer.
	toRelay int64
}

func (x transfer) mbitPerSec() float64 {
	return float64(x.bytes) * 8 / x.total.Seconds() / 1e6
}

// fetch has A pull the whole file from B.
func (p *pair) fetch(t *testing.T, ctx context.Context) transfer {
	t.Helper()
	before := p.sn.delivered(p.relayIP)
	var x transfer
	start := time.Now()
	rctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	err := p.a.RequestFile(rctx, p.b.PeerID(), []byte(`{}`), FileLimits{MinRate: FileServeMinRate}, func(frame []byte) error {
		if x.bytes == 0 {
			x.firstFrame = time.Since(start)
		}
		x.bytes += len(frame)
		return nil
	})
	x.total = time.Since(start)
	x.toRelay = p.sn.delivered(p.relayIP) - before
	if err != nil {
		t.Fatalf("file transfer: %v (after %d bytes)", err, x.bytes)
	}
	if x.bytes < p.fileSize {
		t.Fatalf("file transfer short: %d of %d bytes", x.bytes, p.fileSize)
	}
	return x
}

// TestDirectLinkBeatsRelay measures the same file over the relay (punch made
// impossible) and over a hole-punched direct link, and the time from the
// relayed connection to the first direct one.
func TestDirectLinkBeatsRelay(t *testing.T) {
	if testing.Short() {
		t.Skip("network simulation")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Relay only.
	ro := newPair(t, ctx, false)
	ro.connectViaRelay(t, ctx)
	relayed := ro.fetch(t, ctx)
	if directConn(ro.a.Libp2p(), ro.b.PeerID()) {
		t.Fatal("blocked pair got a direct connection: the block is not holding")
	}

	// Direct.
	dp := newPair(t, ctx, true)
	start := time.Now()
	dp.connectViaRelay(t, ctx)
	for time.Since(start) < 30*time.Second && !directConn(dp.a.Libp2p(), dp.b.PeerID()) {
		time.Sleep(10 * time.Millisecond)
	}
	toDirect := time.Since(start)
	if !directConn(dp.a.Libp2p(), dp.b.PeerID()) {
		t.Fatalf("no direct connection after %v: %v", toDirect, dp.a.ConnAddrs(dp.b.PeerID()))
	}
	direct := dp.fetch(t, ctx)

	t.Logf("file %d MiB, relay uplink %.0f Mbit/s, device uplinks %.0f Mbit/s, one-way latency %s",
		dp.fileSize>>20, envFloat("CONCORD_DIRECT_RELAY_MBIT", 20), envFloat("CONCORD_DIRECT_PEER_MBIT", 200), dp.sn.latency)
	t.Logf("relay:  %6.1f Mbit/s  (%v, first frame %v, %d datagrams to the relay)", relayed.mbitPerSec(), relayed.total.Round(time.Millisecond), relayed.firstFrame.Round(time.Millisecond), relayed.toRelay)
	t.Logf("direct: %6.1f Mbit/s  (%v, first frame %v, %d datagrams to the relay)", direct.mbitPerSec(), direct.total.Round(time.Millisecond), direct.firstFrame.Round(time.Millisecond), direct.toRelay)
	t.Logf("relayed connection to first direct connection: %v; connections now %s", toDirect.Round(time.Millisecond), strings.Join(dp.a.ConnAddrs(dp.b.PeerID()), " "))

	// The direct transfer must not have ridden the relay: a relayed one sends
	// the relay about as many datagrams as the file has, a direct one only
	// keep-alives.
	if direct.toRelay*10 > relayed.toRelay {
		t.Errorf("direct transfer still went through the relay: %d datagrams vs %d relayed", direct.toRelay, relayed.toRelay)
	}
	if envFloat("CONCORD_DIRECT_RELAY_MBIT", 20) > 0 && direct.mbitPerSec() < 2*relayed.mbitPerSec() {
		t.Errorf("direct %.1f Mbit/s is not clearly faster than relayed %.1f Mbit/s", direct.mbitPerSec(), relayed.mbitPerSec())
	}
}

// TestFailedPunchFallsBackToRelay: when the devices cannot reach each other
// directly, a file asked for right after they meet starts over the relay
// within a bound, rather than waiting on the punch, and completes.
func TestFailedPunchFallsBackToRelay(t *testing.T) {
	if testing.Short() {
		t.Skip("network simulation")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	p := newPair(t, ctx, false)
	p.connectViaRelay(t, ctx)
	x := p.fetch(t, ctx)

	const bound = 5 * time.Second
	if x.firstFrame > bound {
		t.Errorf("first frame after %v over the relay, want under %v", x.firstFrame, bound)
	}
	// The punch was attempted (the block refused datagrams between A and B)
	// and failed, and the transfer still finished over the relay.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && p.sn.dropped.Load() == 0 {
		time.Sleep(50 * time.Millisecond)
	}
	if p.sn.dropped.Load() == 0 {
		t.Error("no direct datagram was ever attempted between the devices: the punch never ran, so this test proves nothing about falling back")
	}
	if directConn(p.a.Libp2p(), p.b.PeerID()) {
		t.Fatal("a direct connection formed through the block")
	}
	t.Logf("punch failed (%d datagrams refused); file over the relay: first frame %v, %d MiB in %v (%.1f Mbit/s)",
		p.sn.dropped.Load(), x.firstFrame.Round(time.Millisecond), x.bytes>>20, x.total.Round(time.Millisecond), x.mbitPerSec())
}
