package storerelay

// Review 3b's findings, as tests (each probe of the review turned round:
// it failed on the code the review read). Every listener is 127.0.0.1:0.

import (
	"bytes"
	"context"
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
	rcmgr "github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	pbv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/pb"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/proto"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/util"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	ma "github.com/multiformats/go-multiaddr"
)

// boxLimits is the resource manager's limits libp2p.New gives a box of
// mem bytes: DefaultLimits and the bundled service limits, scaled to an
// eighth of the box (at or below 1 GB, the unscaled base).
func boxLimits(mem int64) rcmgr.ConcreteLimitConfig {
	limits := rcmgr.DefaultLimits
	libp2p.SetDefaultServiceLimits(&limits)
	return limits.Scale(mem/8, 1024)
}

// smallBoxRelayHost is a relay host with the resource manager libp2p.New
// gives the 256 MB reference box (fly.rendezvous.toml).
func smallBoxRelayHost(t *testing.T) host.Host {
	t.Helper()
	rm, err := rcmgr.NewResourceManager(rcmgr.NewFixedLimiter(boxLimits(256 << 20)))
	if err != nil {
		t.Fatal(err)
	}
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"), libp2p.Transport(tcp.NewTCPTransport),
		libp2p.Security(noise.ID, noise.New), libp2p.ResourceManager(rm))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	for _, a := range h.Network().ListenAddresses() {
		if _, err := a.ValueForProtocol(ma.P_CIRCUIT); err == nil {
			continue
		}
		if ip, err := a.ValueForProtocol(ma.P_IP4); err != nil || ip != "127.0.0.1" {
			t.Fatalf("the relay listens on %s", a)
		}
	}
	return h
}

// unlimitedHost is a dial-only host whose own resource manager refuses
// nothing, so a refusal seen is the relay's. relayClient: with the
// circuit transport (a store, or a NAT'd peer); without, a client that
// speaks the hop protocol itself (rawConnect).
func unlimitedHost(t *testing.T, relayClient bool) host.Host {
	t.Helper()
	r := libp2p.DisableRelay()
	if relayClient {
		r = libp2p.EnableRelay()
	}
	h, err := libp2p.New(libp2p.NoListenAddrs, libp2p.Transport(tcp.NewTCPTransport), libp2p.Security(noise.ID, noise.New),
		r, libp2p.ResourceManager(&network.NullResourceManager{}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	return h
}

// rawConnect sends a hop CONNECT for dest and reads the relay's status:
// the stream on OK, left open and idle.
func rawConnect(c host.Host, r peer.AddrInfo, dest peer.ID) (network.Stream, pbv2.Status, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.Connect(ctx, r); err != nil {
		return nil, 0, err
	}
	s, err := c.NewStream(ctx, r.ID, proto.ProtoIDv2Hop)
	if err != nil {
		return nil, 0, err
	}
	msg := pbv2.HopMessage{Type: pbv2.HopMessage_CONNECT.Enum(), Peer: util.PeerInfoToPeerV2(peer.AddrInfo{ID: dest})}
	if err := util.NewDelimitedWriter(s).WriteMsg(&msg); err != nil {
		s.Reset()
		return nil, 0, err
	}
	rd := util.NewDelimitedReader(s, 4096)
	defer rd.Close()
	_ = s.SetReadDeadline(time.Now().Add(10 * time.Second))
	var resp pbv2.HopMessage
	if err := rd.ReadMsg(&resp); err != nil {
		s.Reset()
		return nil, 0, err
	}
	_ = s.SetReadDeadline(time.Time{})
	if resp.GetStatus() != pbv2.Status_OK {
		s.Close()
		return nil, resp.GetStatus(), nil
	}
	return s, resp.GetStatus(), nil
}

func serviceStat(t *testing.T, h host.Host) network.ScopeStat {
	t.Helper()
	var st network.ScopeStat
	if err := h.Network().ResourceManager().ViewService(relay.ServiceName, func(s network.ServiceScope) error {
		st = s.Stat()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return st
}

func dayLine(s *Service) string {
	for _, l := range s.Held() {
		if strings.HasPrefix(l, "day:") {
			return l
		}
	}
	return ""
}

// poolLive is the pool's circuits now, from its own line in Held (not an
// address's).
func poolLive(t *testing.T, s *Service) int {
	t.Helper()
	var day, b int64
	var live int
	if _, err := fmt.Sscanf(dayLine(s), "day:%d bytes=%d live=%d", &day, &b, &live); err != nil {
		t.Fatalf("%q: %v", dayLine(s), err)
	}
	return live
}

// TestPoolLeavesOrdinaryItsShare (review 3b, H1): on the 256 MB reference
// box the pool is held to 32 circuits, a quarter of the relay service
// scope both relays share; however many addresses ask, the pool holds no
// more (a newcomer past it takes a holder's place, fix check 3b N1, and
// does not add one), and with it full an ordinary reservation and an
// ordinary circuit are still carried. On the code the review read the
// pool took 128 idle circuits and the ordinary relay was refused.
func TestPoolLeavesOrdinaryItsShare(t *testing.T) {
	r := smallBoxRelayHost(t)
	s1, s2 := unlimitedHost(t, true), unlimitedHost(t, true)
	k := &keys{by: map[peer.ID]string{}}
	cfg := Defaults([]peer.ID{s1.ID(), s2.ID()})
	cfg.ClientKey = k.of
	svc, err := New(r, ordinaryRes(64), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	g := &rig{r: r, svc: svc, k: k}
	if got := svc.Config().MaxCircuits; got != 32 {
		t.Errorf("the pool on the 256 MB box: %d circuits, want 32", got)
	}
	nat0 := dialHost(t)
	store(t, g, nat0)
	for _, st := range []host.Host{s1, s2} {
		if err := reserve(t, g, st); err != nil {
			t.Fatalf("a listed store's reservation: %v", err)
		}
	}
	ok, most := 0, 0
	per := svc.Config().MaxPerAddr
	for i := 0; i < 20; i++ {
		c := rawClient(t)
		k.set(c.ID(), fmt.Sprintf("198.51.%d.1", 100+i))
		for j := 0; j < per; j++ {
			dest := s1.ID()
			if j%2 == 1 {
				dest = s2.ID()
			}
			s, status, err := rawConnect(c, g.info(), dest)
			if err != nil || s == nil && (status != pbv2.Status_RESOURCE_LIMIT_EXCEEDED || poolLive(t, svc) != 32) {
				t.Fatalf("circuit %d: %v %v, pool %d", ok+1, status, err, poolLive(t, svc))
			}
			if s != nil {
				ok++
			}
			most = max(most, poolLive(t, svc))
		}
	}
	waitFor(t, func() bool { st := serviceStat(t, r); return st.NumStreamsInbound <= 32 && st.NumStreamsOutbound <= 32 })
	stat := serviceStat(t, r)
	t.Logf("store circuits taken: %d, at most %d at once; relay service scope %+v; %s", ok, most, stat, dayLine(svc))
	if most != svc.Config().MaxCircuits || poolLive(t, svc) != most {
		t.Fatalf("the pool held at most %d circuits, now %d, want %d", most, poolLive(t, svc), svc.Config().MaxCircuits)
	}
	if lim := boxLimits(256 << 20).ToPartialLimitConfig().Service[relay.ServiceName]; 2*stat.NumStreamsInbound > int(lim.StreamsInbound) ||
		4*(stat.NumStreamsInbound+stat.NumStreamsOutbound) > int(lim.Streams) {
		t.Fatalf("the pool holds more than a quarter of the relay service scope: %+v of %+v", stat, lim)
	}
	if err := reserve(t, g, dialHost(t)); err != nil {
		t.Fatalf("an ordinary reservation with the pool full: %v", err)
	}
	s, err := circuit(t, g, dialHost(t), nat0.ID())
	if err != nil {
		t.Fatalf("an ordinary circuit with the pool full: %v", err)
	}
	if n, err := fetch(s, 1<<10); err != nil || n != 1<<10 {
		t.Fatalf("an ordinary circuit with the pool full: %d, %v", n, err)
	}
}

// rawClient is a client without the circuit transport.
func rawClient(t *testing.T) host.Host { return unlimitedHost(t, false) }

// TestFitByBox (H1, H2): on every box libp2p.New's default resource
// manager sizes, the pool's circuits are at most a quarter of the relay
// service scope's streams and half the host's inbound connections, and a
// store's are the library's per-peer streams less the store's room.
func TestFitByBox(t *testing.T) {
	for _, gb := range []float64{0.25, 1, 2, 4, 8, 16, 32} {
		l := boxLimits(int64(gb * (1 << 30)))
		rm, err := rcmgr.NewResourceManager(rcmgr.NewFixedLimiter(l))
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := fit(rm, Defaults([]peer.ID{"x"}))
		rm.Close()
		if err != nil {
			t.Fatal(err)
		}
		p := l.ToPartialLimitConfig()
		svc, sp := p.Service[relay.ServiceName], p.ServicePeer[relay.ServiceName]
		t.Logf("box %5.2f GB: pool %d circuits, %d a store; relay service %d streams, %d a peer; inbound conns %d",
			gb, cfg.MaxCircuits, cfg.MaxPerStore, svc.Streams, sp.Streams, p.System.ConnsInbound)
		if 4*cfg.MaxCircuits > int(svc.Streams) || 2*cfg.MaxCircuits > int(p.System.ConnsInbound) || cfg.MaxCircuits > DefaultMaxCircuits {
			t.Errorf("box %.2f GB: pool %d circuits past its share", gb, cfg.MaxCircuits)
		}
		if int(sp.Streams) != servicePeerStreams || cfg.MaxPerStore+storeRoom+displaceRoom > int(sp.Streams) {
			t.Errorf("box %.2f GB: a store's %d circuits and %d room, the library's per peer %d", gb, cfg.MaxPerStore, storeRoom, sp.Streams)
		}
		if gb <= 1 && cfg.MaxCircuits != 32 {
			t.Errorf("box %.2f GB: pool %d, want 32", gb, cfg.MaxCircuits)
		}
		// Fix check 3b, N1: no one network holds the pool, on any box.
		if 4*cfg.MaxPerNet > cfg.MaxCircuits || cfg.MaxPerAddr > max(2, cfg.MaxCircuits/8) || cfg.MaxPerNet < cfg.MaxPerAddr {
			t.Errorf("box %.2f GB: pool %d, an address %d, a network %d", gb, cfg.MaxCircuits, cfg.MaxPerAddr, cfg.MaxPerNet)
		}
		if !strings.Contains(cfg.Fitted, "fitted to relay service") || !strings.Contains(cfg.Fitted, "a store's relay streams 64") {
			t.Errorf("box %.2f GB: %q", gb, cfg.Fitted)
		}
	}
	if DefaultMaxPerStore != 48 || storeRoom != 8 || displaceRoom != 8 {
		t.Fatalf("a store's circuits %d, room %d and %d", DefaultMaxPerStore, storeRoom, displaceRoom)
	}
	// A resource manager with no limits (not go-libp2p's) leaves the pool.
	cfg, err := fit(&network.NullResourceManager{}, Defaults([]peer.ID{"x"}))
	if err != nil || cfg.MaxCircuits != DefaultMaxCircuits || cfg.MaxPerStore != DefaultMaxPerStore || !strings.HasPrefix(cfg.Fitted, "not fitted") ||
		!strings.Contains(cfg.String(), "not fitted") {
		t.Fatal(cfg, err)
	}
	// A store's circuits asked past the library's per peer are held under it.
	big := Defaults([]peer.ID{"x"})
	big.MaxPerStore = 128
	if cfg, err := fit(&network.NullResourceManager{}, big); err != nil || cfg.MaxPerStore != DefaultMaxPerStore {
		t.Fatalf("a store asked 128 circuits, given %d (%v)", cfg.MaxPerStore, err)
	}
	// A box where the relay service's streams bind, not the connections:
	// the pool takes a quarter of them as streams, two a circuit (fix
	// check 3b, N4).
	p := boxLimits(32 << 30).ToPartialLimitConfig()
	svc := p.Service[relay.ServiceName]
	svc.Streams, svc.StreamsInbound, svc.StreamsOutbound = 40, 1000, 1000
	p.Service[relay.ServiceName] = svc
	rm, err := rcmgr.NewResourceManager(rcmgr.NewFixedLimiter(p.Build(boxLimits(32 << 30))))
	if err != nil {
		t.Fatal(err)
	}
	defer rm.Close()
	if cfg, err := fit(rm, Defaults([]peer.ID{"x"})); err != nil || cfg.MaxCircuits != 5 {
		t.Fatalf("relay service 40 streams: pool %d circuits, want 5 (%v)", cfg.MaxCircuits, err)
	}
}

// TestStoreHeldByMany (review 3b, H2; fix check 3b, N1): an address
// holds at most its share of a store (its next circuit takes the place of
// its own oldest, not another); with every place of the store held, by
// six addresses, a client from another address is still carried (it takes
// the biggest holder's oldest place), and the store's own reservation is
// still renewed: its places stop short of the library's per-peer limit.
// On the code the review read two addresses held all 64 and the renewal
// was refused; on the fix round's, a store full of holders refused
// everybody else.
func TestStoreHeldByMany(t *testing.T) {
	st := unlimitedHost(t, true)
	g := newRig(t, 64, []peer.ID{st.ID()}, nil)
	if err := reserve(t, g, st); err != nil {
		t.Fatal(err)
	}
	cfg := g.svc.Config()
	if cfg.MaxPerStore != DefaultMaxPerStore || cfg.MaxPerAddr != 8 {
		t.Fatalf("pool %+v", cfg)
	}
	addrLive := func(addr string) int {
		for _, l := range g.svc.Held() {
			if strings.HasPrefix(l, "addr:"+addr+" ") {
				var live int
				for _, f := range strings.Fields(l) {
					if v, ok := strings.CutPrefix(f, "live="); ok {
						fmt.Sscan(v, &live)
					}
				}
				return live
			}
		}
		return 0
	}
	open := func(addr string, n int) []network.Stream {
		c := rawClient(t)
		g.k.set(c.ID(), addr)
		var out []network.Stream
		for j := 0; j < n; j++ {
			s, status, err := rawConnect(c, g.info(), st.ID())
			if err != nil || s == nil {
				t.Fatalf("%s circuit %d: %v %v", addr, j+1, status, err)
			}
			out = append(out, s)
		}
		return out
	}
	// One address asks for nine: it holds eight, its first is ended.
	first := open("203.0.1.1", 9)
	if n := addrLive("203.0.1.1"); n != 8 || poolLive(t, g.svc) != 8 {
		t.Fatalf("an address holds %d, pool %d, want 8 and 8", n, poolLive(t, g.svc))
	}
	if !streamEnded(first[0]) {
		t.Fatal("the address's oldest circuit was not ended")
	}
	for i := 2; poolLive(t, g.svc) < DefaultMaxPerStore; i++ {
		open(fmt.Sprintf("203.0.%d.1", i), min(8, DefaultMaxPerStore-poolLive(t, g.svc)))
	}
	if n := poolLive(t, g.svc); n != DefaultMaxPerStore {
		t.Fatalf("the store holds %d", n)
	}
	open("192.0.2.77", 1)
	if n := poolLive(t, g.svc); n != DefaultMaxPerStore || addrLive("192.0.2.77") != 1 || addrLive("203.0.1.1") != 7 {
		t.Fatalf("a newcomer to a full store: store %d, newcomer %d, biggest holder %d; want %d, 1, 7",
			n, addrLive("192.0.2.77"), addrLive("203.0.1.1"), DefaultMaxPerStore)
	}
	if err := reserve(t, g, st); err != nil {
		t.Fatalf("the store's renewal with its %d places held: %v", DefaultMaxPerStore, err)
	}
}

// streamEnded says whether s's far end reset or closed it within 5 s.
func streamEnded(s network.Stream) bool {
	_ = s.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err := s.Read(make([]byte, 1))
	return err != nil && !errorsIsTimeout(err)
}

func errorsIsTimeout(err error) bool {
	var te interface{ Timeout() bool }
	return errors.As(err, &te) && te.Timeout()
}

// bare is a Service with no host, for the pool's counts alone.
func bare(cfg Config, now *time.Time) *Service {
	cfg.Now = func() time.Time { return *now }
	return &Service{cfg: cfg, listed: map[peer.ID]bool{}, addrs: map[string]*addrUse{}, places: map[*place]struct{}{}, stores: map[peer.ID]int{}}
}

// TestWiderNetworks (review 3b, M1): a circuit is counted and charged at
// its /64, /56 and /48 (an IPv4 address and its /24): a /56 holds twice an
// address's circuits and bytes, a /48 and a /24 four times.
func TestWiderNetworks(t *testing.T) {
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	c := Defaults([]peer.ID{"x"})
	c.MaxPerAddr, c.AddrDailyBytes = 2, 1<<20
	s := bare(c, &now)
	take := func(key string, n int) int {
		got := 0
		for i := 0; i < n && s.admit(key); i++ {
			got++
		}
		return got
	}
	v6 := func(a, b int) string { return fmt.Sprintf("2001:db8:1:%x::/64", a<<8|b) }
	// One /56 (2001:db8:1:100::/56): two /64s fill it.
	if take(v6(1, 0), 3) != 2 || take(v6(1, 1), 3) != 2 || take(v6(1, 2), 1) != 0 {
		t.Fatalf("a /56 holds past twice an address: %v", s.Held())
	}
	// Another /56 of the same /48: the /48 is full at eight.
	if take(v6(2, 0), 2) != 2 || take(v6(2, 1), 2) != 2 || take(v6(3, 0), 1) != 0 {
		t.Fatalf("a /48 holds past four times an address: %v", s.Held())
	}
	if take("2001:db8:2::/64", 1) != 1 {
		t.Fatal("another /48 is held by this one")
	}
	// IPv4: a /24 holds four addresses' worth.
	for i := 1; i <= 4; i++ {
		if take(fmt.Sprintf("198.51.100.%d", i), 2) != 2 {
			t.Fatalf("address %d of a /24", i)
		}
	}
	if take("198.51.100.5", 1) != 0 || take("198.51.101.5", 1) != 1 {
		t.Fatalf("a /24: %v", s.Held())
	}
	held := strings.Join(s.Held(), "\n")
	if !strings.Contains(held, "net:198.51.100.0/24 ") || !strings.Contains(held, "addr:198.51.100.1 ") {
		t.Fatalf("held lines do not name a network apart from an address:\n%s", held)
	}
	// Bytes: a /56 at twice an address's day takes no new circuit from a
	// fresh /64 in it, and a circuit past it and a tenth is cut.
	s = bare(c, &now)
	if !s.admit(v6(1, 0)) || !s.spend(v6(1, 0), 0, c.AddrDailyBytes) {
		t.Fatal("an address's own day")
	}
	if !s.admit(v6(1, 1)) || !s.spend(v6(1, 1), 0, c.AddrDailyBytes) {
		t.Fatal("a second /64's day")
	}
	if s.admit(v6(1, 2)) {
		t.Fatal("a third /64 of a /56 at twice an address's day was taken")
	}
	if s.spend(v6(1, 1), c.AddrDailyBytes, c.AddrDailyBytes/2) {
		t.Fatal("a circuit past its /56's day and a tenth went on")
	}
	if !s.admit(v6(9, 0)) {
		t.Fatal("another /56 of the /48, under its day")
	}
	for in, want := range map[string][]string{
		"198.51.100.7":        {"198.51.100.0/24"},
		"2001:db8:1:2::/64":   {"2001:db8:1::/56", "2001:db8:1::/48"},
		"2001:db8:1:1ff::/64": {"2001:db8:1:100::/56", "2001:db8:1::/48"},
		"other":               nil,
	} {
		var got []string
		for _, w := range wider(in) {
			got = append(got, w.key)
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("wider(%s) = %v, want %v", in, got, want)
		}
	}
}

// TestPlaceGivenBack (review 3b, test gap 1): a circuit closed gives its
// place in the pool back, and so does one the pool's relay refuses (a
// store with no reservation): with the pool at two, a third and fourth
// circuit are carried after two ended and three were refused.
func TestPlaceGivenBack(t *testing.T) {
	st, absent := dialHost(t), dialHost(t)
	g := newRig(t, 64, []peer.ID{st.ID(), absent.ID()}, func(c *Config) { c.MaxCircuits = 2 })
	store(t, g, st)
	for round := 0; round < 2; round++ {
		var ss []network.Stream
		for i := 0; i < 2; i++ {
			c := dialHost(t)
			s, err := circuit(t, g, c, st.ID())
			if err != nil {
				t.Fatalf("round %d circuit %d: %v", round, i, err)
			}
			if n, err := fetch(s, 1); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			ss = append(ss, s)
		}
		for _, s := range ss {
			s.Conn().Close()
		}
		waitFor(t, func() bool { return poolLive(t, g.svc) == 0 })
		c := rawClient(t)
		for i := 0; i < 3; i++ {
			if s, status, err := rawConnect(c, g.info(), absent.ID()); s != nil || err != nil || status != pbv2.Status_NO_RESERVATION {
				t.Fatalf("a store with no reservation: %v %v", status, err)
			}
		}
		waitFor(t, func() bool { return poolLive(t, g.svc) == 0 })
	}
}

// TestDayTurnWithLiveCircuit (review 3b, test gap 2): the day's turn
// clears the bytes of an address with a circuit open, and the day's total.
func TestDayTurnWithLiveCircuit(t *testing.T) {
	now := time.Date(2027, 3, 1, 23, 0, 0, 0, time.UTC)
	c := Defaults([]peer.ID{"x"})
	c.AddrDailyBytes, c.DailyBytes = 1<<20, 1<<20
	s := bare(c, &now)
	if !s.admit("203.0.113.1") {
		t.Fatal("admit")
	}
	s.spend("203.0.113.1", 0, 1<<20)
	if s.admit("203.0.113.1") || s.admit("198.51.100.1") {
		t.Fatal("taken past the address's day or the relay's")
	}
	now = now.Add(2 * time.Hour)
	if !s.admit("203.0.113.1") {
		t.Fatalf("the next day, with a circuit open from yesterday: %v", s.Held())
	}
	if !s.admit("198.51.100.1") {
		t.Fatalf("the next day, another address: %v", s.Held())
	}
}

// TestDayOnlyForward (review 3b, L4): a clock stepped back across
// midnight does not give an address at its budget a new day, nor does it
// coming forward again.
func TestDayOnlyForward(t *testing.T) {
	now := time.Date(2027, 3, 2, 0, 0, 1, 0, time.UTC)
	s := bare(Defaults([]peer.ID{"x"}), &now)
	if !s.admit("a") {
		t.Fatal("admit")
	}
	s.spend("a", 0, s.cfg.AddrDailyBytes)
	s.release("a")
	if s.admit("a") {
		t.Fatal("admitted past the address's day")
	}
	now = now.Add(-2 * time.Second)
	if s.admit("a") {
		t.Fatal("a step back across midnight gave a new day")
	}
	now = now.Add(2 * time.Second)
	if s.admit("a") {
		t.Fatal("forward again gave a new day")
	}
	now = now.Add(24 * time.Hour)
	if !s.admit("a") {
		t.Fatal("the real next day")
	}
}

// TestDayTurnsWithoutTraffic (review 3b, L4): an idle address is
// forgotten when the UTC day turns with no store traffic at all.
func TestDayTurnsWithoutTraffic(t *testing.T) {
	was := rollEvery
	rollEvery = 20 * time.Millisecond
	t.Cleanup(func() { rollEvery = was })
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
	waitFor(t, func() bool { return poolLive(t, g.svc) == 0 })
	g.clk.add(24 * time.Hour)
	waitFor(t, func() bool { return !strings.Contains(strings.Join(g.svc.Held(), "\n"), "203.0.113") })
}

// TestPerStoreCircuits (review 3b, test gap 4): one store holds at most
// MaxPerStore circuits; another listed store is not held by it.
func TestPerStoreCircuits(t *testing.T) {
	s1, s2 := dialHost(t), dialHost(t)
	g := newRig(t, 64, []peer.ID{s1.ID(), s2.ID()}, func(c *Config) { c.MaxPerStore = 2 })
	store(t, g, s1)
	store(t, g, s2)
	c := rawClient(t)
	for i := 0; i < 2; i++ {
		if s, status, err := rawConnect(c, g.info(), s1.ID()); s == nil {
			t.Fatal(status, err)
		}
	}
	if s, status, _ := rawConnect(c, g.info(), s1.ID()); s != nil || status != pbv2.Status_RESOURCE_LIMIT_EXCEEDED {
		t.Fatalf("a third circuit to a store of two: %v", status)
	}
	if s, status, err := rawConnect(rawClient(t), g.info(), s2.ID()); s == nil {
		t.Fatalf("another store: %v %v", status, err)
	}
}

// TestTableBound (review 3b, test gap 5): the table of addresses stays
// under maxAddrs however many come.
func TestTableBound(t *testing.T) {
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	s := bare(Defaults([]peer.ID{"x"}), &now)
	for i := 0; i < maxAddrs+maxAddrs/4; i++ {
		k := fmt.Sprintf("k%d", i)
		if !s.admit(k) {
			t.Fatalf("address %d refused", i)
		}
		s.release(k)
	}
	if n := len(s.addrs); n > maxAddrs {
		t.Fatalf("%d addresses kept, bound %d", n, maxAddrs)
	}
	s.closed = true
	if s.admit("k1") {
		t.Fatal("a closed pool took a circuit")
	}
}

// TestDefaultNumbers (review 3b, test gap 7): the pool's numbers are the
// ones SOCIAL.md and the rendezvous's start line say.
func TestDefaultNumbers(t *testing.T) {
	d := Defaults(nil)
	if d.DailyBytes != 10e9 || d.AddrDailyBytes != 256<<20 || d.CircuitBytes != 64<<20 || d.CircuitLife != 15*time.Minute ||
		d.MaxCircuits != 256 || d.MaxPerStore != 48 || d.MaxPerAddr != 8 || d.ConnectsPerMinute != 30 || displaceAfter != 10*time.Second {
		t.Fatalf("defaults %+v", d)
	}
}

// TestOrdinaryUnchanged (review 3b, M2): with a list set the ordinary
// relay is the rendezvous's, not go-libp2p's default: a NAT'd peer's
// reservation carries no limit, a circuit opened without allowing a
// limited one moves 1 MiB (the library's default cuts at 128 KiB and is
// limited), seventeen circuits from one peer are carried (the library
// stops at 16), and many peers from one address reserve.
func TestOrdinaryUnchanged(t *testing.T) {
	g := newRig(t, 64, []peer.ID{dialHost(t).ID()}, nil)
	nat := unlimitedHost(t, true)
	serve(nat)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rsv, err := client.Reserve(ctx, nat, g.info())
	if err != nil {
		t.Fatal(err)
	}
	if rsv.LimitDuration != 0 || rsv.LimitData != 0 {
		t.Fatalf("an ordinary reservation is limited: %v, %d bytes", rsv.LimitDuration, rsv.LimitData)
	}
	ordinaryCircuits(t, g.r, g.info(), nat)
	for i := 0; i < 12; i++ {
		if err := reserve(t, g, dialHost(t)); err != nil {
			t.Fatalf("reservation %d from one address: %v", i+1, err)
		}
	}
}

// ordinaryCircuits: through relay r to nat (reserved, serving xfer), a
// circuit with no limit moves 1 MiB, and seventeen from one peer are
// carried.
func ordinaryCircuits(t *testing.T, r host.Host, info peer.AddrInfo, nat host.Host) {
	t.Helper()
	c := dialHost(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := c.Connect(ctx, info); err != nil {
		t.Fatal(err)
	}
	c.Peerstore().AddAddr(nat.ID(), r.Addrs()[0].Encapsulate(ma.StringCast("/p2p/"+r.ID().String()+"/p2p-circuit")), peerstore.TempAddrTTL)
	s, err := c.NewStream(ctx, nat.ID(), xfer) // no WithAllowLimitedConn
	if err != nil {
		t.Fatalf("an unlimited ordinary circuit: %v", err)
	}
	if n, err := fetch(s, 1<<20); err != nil || n != 1<<20 {
		t.Fatalf("1 MiB through an ordinary circuit: %d, %v", n, err)
	}
	raw := rawClient(t)
	for i := 0; i < 17; i++ {
		if s, status, err := rawConnect(raw, info, nat.ID()); s == nil {
			t.Fatalf("ordinary circuit %d from one peer: %v %v", i+1, status, err)
		}
	}
}

// TestSilentHopStreamsInServiceScope (review 3b, L3): with the dispatcher
// a hop stream that has said nothing is in the relay service scope, as
// with go-libp2p's relay alone: one peer holds no more than the scope's
// 64 a peer, and they count.
func TestSilentHopStreamsInServiceScope(t *testing.T) {
	st := dialHost(t)
	g := newRig(t, 64, []peer.ID{st.ID()}, nil)
	c := rawClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := c.Connect(ctx, g.info()); err != nil {
		t.Fatal(err)
	}
	var ss []network.Stream
	for i := 0; i < 100; i++ {
		s, err := c.NewStream(ctx, g.r.ID(), proto.ProtoIDv2Hop)
		if err != nil {
			break
		}
		if _, err := s.Write([]byte{0x80}); err != nil {
			break
		}
		ss = append(ss, s)
	}
	time.Sleep(500 * time.Millisecond)
	open := 0
	for _, cn := range g.r.Network().ConnsToPeer(c.ID()) {
		for _, s := range cn.GetStreams() {
			if s.Protocol() == proto.ProtoIDv2Hop {
				open++
			}
		}
	}
	stat := serviceStat(t, g.r)
	t.Logf("%d silent hop streams held by one peer, service scope %+v", open, stat)
	if open > servicePeerStreams || stat.NumStreamsInbound == 0 || stat.Memory == 0 {
		t.Fatalf("silent hop streams outside the relay service scope: %d open, %+v", open, stat)
	}
}

// lazyStore reserves and answers every stop request with OK, then neither
// reads nor writes: a listed store that is stuck, or means it.
func lazyStore(t *testing.T) host.Host {
	t.Helper()
	h := rawClient(t)
	h.SetStreamHandler(proto.ProtoIDv2Stop, func(s network.Stream) {
		rd := util.NewDelimitedReader(s, 4096)
		var m pbv2.StopMessage
		if err := rd.ReadMsg(&m); err != nil {
			s.Reset()
			return
		}
		rd.Close()
		resp := pbv2.StopMessage{Type: pbv2.StopMessage_STATUS.Enum(), Status: pbv2.Status_OK.Enum()}
		_ = util.NewDelimitedWriter(s).WriteMsg(&resp)
	})
	return h
}

// TestCutEndsStopStream (review 3b, L2): a circuit the pool cuts toward a
// store that is not reading leaves no stop stream at the relay once its
// grace is past: the relay's copy, blocked on the store, is ended too.
func TestCutEndsStopStream(t *testing.T) {
	was := stopGrace
	stopGrace = 500 * time.Millisecond
	t.Cleanup(func() { stopGrace = was })
	st := lazyStore(t)
	g := newRig(t, 64, []peer.ID{st.ID()}, func(c *Config) { c.CircuitLife = 1500 * time.Millisecond })
	if err := reserve(t, g, st); err != nil {
		t.Fatal(err)
	}
	c := rawClient(t)
	var wg sync.WaitGroup
	junk := make([]byte, 64<<10)
	for i := 0; i < 8; i++ {
		s, status, err := rawConnect(c, g.info(), st.ID())
		if s == nil {
			t.Fatalf("circuit %d: %v %v", i, status, err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = s.SetWriteDeadline(time.Now().Add(8 * time.Second))
			for {
				if _, err := s.Write(junk); err != nil {
					return
				}
			}
		}()
	}
	wg.Wait()
	stops := func() int {
		n := 0
		for _, cn := range g.r.Network().ConnsToPeer(st.ID()) {
			for _, s := range cn.GetStreams() {
				if s.Protocol() == proto.ProtoIDv2Stop {
					n++
				}
			}
		}
		return n
	}
	waitFor(t, func() bool { return stops() == 0 && poolLive(t, g.svc) == 0 })
	t.Logf("after the life and its grace: %s; relay service scope %+v", dayLine(g.svc), serviceStat(t, g.r))
}

// --- the dispatcher, without a host ---

type fakeConn struct {
	network.Conn
	p peer.ID
}

func (c fakeConn) RemotePeer() peer.ID           { return c.p }
func (c fakeConn) RemoteMultiaddr() ma.Multiaddr { return ma.StringCast("/ip4/203.0.113.5/tcp/1") }

type fakeStream struct {
	network.Stream
	in     *bytes.Reader
	chunk  int
	out    bytes.Buffer
	conn   fakeConn
	closed bool
	reset  bool
}

func (f *fakeStream) Read(b []byte) (int, error) {
	if len(b) > f.chunk {
		b = b[:f.chunk]
	}
	return f.in.Read(b)
}
func (f *fakeStream) Write(b []byte) (int, error)      { return f.out.Write(b) }
func (f *fakeStream) Close() error                     { f.closed = true; return nil }
func (f *fakeStream) Reset() error                     { f.reset = true; return nil }
func (f *fakeStream) SetReadDeadline(time.Time) error  { return nil }
func (f *fakeStream) SetWriteDeadline(time.Time) error { return nil }
func (f *fakeStream) SetDeadline(time.Time) error      { return nil }
func (f *fakeStream) Conn() network.Conn               { return f.conn }
func (f *fakeStream) CloseWrite() error                { return nil }
func (f *fakeStream) CloseRead() error                 { return nil }
func (f *fakeStream) ID() string                       { return "fake" }
func (f *fakeStream) Scope() network.StreamScope       { return &network.NullScope{} }

func hopBytes(t testing.TB, m *pbv2.HopMessage) []byte {
	var b bytes.Buffer
	if err := util.NewDelimitedWriter(&b).WriteMsg(m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

var (
	fuzzStore = peer.ID("\x00\x24\x08\x01\x12\x20" + strings.Repeat("S", 32))
	fuzzOther = peer.ID("\x00\x24\x08\x01\x12\x20" + strings.Repeat("O", 32))
)

// dispatchBytes runs the dispatcher on in, from a listed store or not:
// the relay it handed the stream to ("" for none), the bytes that relay
// read, and the stream.
func dispatchBytes(t testing.TB, in []byte, chunk int, fromListed bool) (string, []byte, *fakeStream) {
	s := &Service{cfg: Defaults([]peer.ID{fuzzStore}), listed: map[peer.ID]bool{fuzzStore: true}, addrs: map[string]*addrUse{}}
	var route string
	var seen []byte
	take := func(name string) network.StreamHandler {
		return func(st network.Stream) {
			route = name
			seen, _ = io.ReadAll(st)
			st.Close()
		}
	}
	s.ordHop, s.storeHop = take("ordinary"), take("pool")
	remote := fuzzOther
	if fromListed {
		remote = fuzzStore
	}
	fs := &fakeStream{in: bytes.NewReader(in), chunk: chunk, conn: fakeConn{p: remote}}
	done := make(chan struct{})
	go func() { defer close(done); s.dispatch(fs) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("dispatch did not return in 3 s: input %x chunk %d listed %v", in, chunk, fromListed)
	}
	if s.live != 0 {
		t.Fatalf("live=%d after the handler closed the stream", s.live)
	}
	return route, seen, fs
}

func malformedAnswer(t testing.TB, fs *fakeStream) {
	t.Helper()
	var resp pbv2.HopMessage
	r := util.NewDelimitedReader(bytes.NewReader(fs.out.Bytes()), 4096)
	defer r.Close()
	if err := r.ReadMsg(&resp); err != nil || resp.GetStatus() != pbv2.Status_MALFORMED_MESSAGE || !fs.closed {
		t.Fatalf("answer %v %v, closed %v; want MALFORMED_MESSAGE and closed", resp.GetStatus(), err, fs.closed)
	}
}

// TestDispatchRefuses (review 3b, M2): a first message the relay could not
// read, a truncated one or one past its 4096 bytes, is answered
// MALFORMED_MESSAGE and the stream closed, and no relay is called.
func TestDispatchRefuses(t *testing.T) {
	ok := hopBytes(t, &pbv2.HopMessage{Type: pbv2.HopMessage_CONNECT.Enum(), Peer: util.PeerInfoToPeerV2(peer.AddrInfo{ID: fuzzStore})})
	// A CONNECT of exactly 4097 bytes, every byte of it well formed.
	big := &pbv2.HopMessage{Type: pbv2.HopMessage_CONNECT.Enum(), Peer: util.PeerInfoToPeerV2(peer.AddrInfo{ID: fuzzOther})}
	for l := 4097; l > 0; l-- {
		big.Peer.Addrs = [][]byte{make([]byte, l)}
		if len(hopBytes(t, big)) <= 4097+2 {
			break
		}
	}
	bb := hopBytes(t, big)
	if n := len(bb) - 2; n != 4097 {
		t.Fatalf("the big message is %d bytes", n)
	}
	for name, in := range map[string][]byte{"truncated": ok[:len(ok)-3], "4097 bytes": bb, "empty": nil, "a bad length": {0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01}} {
		route, _, fs := dispatchBytes(t, in, 64, false)
		if route != "" {
			t.Fatalf("%s: handed to the %s relay", name, route)
		}
		malformedAnswer(t, fs)
	}
}

// TestDispatchReplays: the relay a stream goes to reads exactly what the
// stream carried, the first message and every byte after it, in order.
func TestDispatchReplays(t *testing.T) {
	for _, c := range []struct {
		msg        *pbv2.HopMessage
		fromListed bool
		want       string
	}{
		{&pbv2.HopMessage{Type: pbv2.HopMessage_CONNECT.Enum(), Peer: util.PeerInfoToPeerV2(peer.AddrInfo{ID: fuzzStore})}, false, "pool"},
		{&pbv2.HopMessage{Type: pbv2.HopMessage_CONNECT.Enum(), Peer: util.PeerInfoToPeerV2(peer.AddrInfo{ID: fuzzOther})}, true, "ordinary"},
		{&pbv2.HopMessage{Type: pbv2.HopMessage_RESERVE.Enum()}, true, "pool"},
		{&pbv2.HopMessage{Type: pbv2.HopMessage_RESERVE.Enum()}, false, "ordinary"},
	} {
		in := append(hopBytes(t, c.msg), "and then the circuit's bytes, in order"...)
		for _, chunk := range []int{1, 3, 64} {
			route, seen, _ := dispatchBytes(t, in, chunk, c.fromListed)
			if route != c.want || !bytes.Equal(seen, in) {
				t.Fatalf("%v from listed %v, chunk %d: %s got %q", c.msg.GetType(), c.fromListed, chunk, route, seen)
			}
		}
	}
}

// TestDispatchDeadline (review 3b, M2): a hop stream that says nothing is
// answered MALFORMED_MESSAGE and closed at the dispatcher's deadline.
func TestDispatchDeadline(t *testing.T) {
	was := hopReadTimeout
	hopReadTimeout = 300 * time.Millisecond
	t.Cleanup(func() { hopReadTimeout = was })
	g := newRig(t, 64, []peer.ID{dialHost(t).ID()}, nil)
	c := rawClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.Connect(ctx, g.info()); err != nil {
		t.Fatal(err)
	}
	s, err := c.NewStream(ctx, g.r.ID(), proto.ProtoIDv2Hop)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = s.Write([]byte{0x80}) // the first byte of a length, and nothing more
	_ = s.SetReadDeadline(time.Now().Add(5 * time.Second))
	begun := time.Now()
	rd := util.NewDelimitedReader(s, 4096)
	var resp pbv2.HopMessage
	if err := rd.ReadMsg(&resp); err != nil || resp.GetStatus() != pbv2.Status_MALFORMED_MESSAGE {
		t.Fatalf("a silent hop stream: %v %v", resp.GetStatus(), err)
	}
	if _, err := s.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("not closed after the answer: %v", err)
	}
	if d := time.Since(begun); d > 3*time.Second {
		t.Fatalf("answered after %s", d)
	}
}

// FuzzDispatch: the dispatcher against go-libp2p's own reading of the
// same bytes: routed as the reference parse says, the bytes replayed
// whole, a message the relay cannot read refused (review 3b's
// FuzzReviewDispatch). Its seeds run as a test.
func FuzzDispatch(f *testing.F) {
	f.Add(hopBytes(f, &pbv2.HopMessage{Type: pbv2.HopMessage_RESERVE.Enum()}), uint8(1), true)
	f.Add(hopBytes(f, &pbv2.HopMessage{Type: pbv2.HopMessage_RESERVE.Enum()}), uint8(3), false)
	f.Add(hopBytes(f, &pbv2.HopMessage{Type: pbv2.HopMessage_CONNECT.Enum(), Peer: util.PeerInfoToPeerV2(peer.AddrInfo{ID: fuzzStore})}), uint8(1), false)
	f.Add(append(hopBytes(f, &pbv2.HopMessage{Type: pbv2.HopMessage_CONNECT.Enum(), Peer: util.PeerInfoToPeerV2(peer.AddrInfo{ID: fuzzStore})}), "trailing bytes"...), uint8(7), false)
	f.Add(hopBytes(f, &pbv2.HopMessage{Type: pbv2.HopMessage_CONNECT.Enum(), Peer: util.PeerInfoToPeerV2(peer.AddrInfo{ID: fuzzOther})}), uint8(2), true)
	f.Add(hopBytes(f, &pbv2.HopMessage{Type: pbv2.HopMessage_STATUS.Enum()}), uint8(2), true)
	f.Add([]byte{0x80}, uint8(1), false)
	f.Add([]byte{0xff, 0xff, 0x03, 1, 2, 3}, uint8(1), false)
	f.Add([]byte{}, uint8(1), true)
	f.Fuzz(func(t *testing.T, in []byte, chunk uint8, fromListed bool) {
		if len(in) > 8192 {
			return
		}
		route, seen, fs := dispatchBytes(t, in, int(chunk%64)+1, fromListed)
		var ref pbv2.HopMessage
		rd := util.NewDelimitedReader(bytes.NewReader(in), 4096)
		refErr := rd.ReadMsg(&ref)
		rd.Close()
		if refErr != nil {
			if route != "" {
				t.Fatalf("a first message the relay cannot read was handed to the %s relay", route)
			}
			malformedAnswer(t, fs)
			return
		}
		if !bytes.Equal(seen, in) {
			t.Fatalf("the relay was handed %d bytes, the stream carried %d", len(seen), len(in))
		}
		want := "ordinary"
		switch ref.GetType() {
		case pbv2.HopMessage_RESERVE:
			if fromListed {
				want = "pool"
			}
		case pbv2.HopMessage_CONNECT:
			if d, err := util.PeerToPeerInfoV2(ref.GetPeer()); err == nil && d.ID == fuzzStore {
				want = "pool"
			}
		}
		if route != want {
			t.Fatalf("routed to %q, want %q (type %v, from listed %v)", route, want, ref.GetType(), fromListed)
		}
	})
}

// TestStoreCloseEndsCircuit (review 3b, H2): when a store ends a session
// (as it does one that has been idle for relayedIdle), the relay ends the
// circuit and gives its place back, though the client keeps its side open
// and says nothing.
func TestStoreCloseEndsCircuit(t *testing.T) {
	st := rawClient(t)
	st.SetStreamHandler(proto.ProtoIDv2Stop, func(s network.Stream) {
		rd := util.NewDelimitedReader(s, 4096)
		var m pbv2.StopMessage
		if err := rd.ReadMsg(&m); err != nil {
			s.Reset()
			return
		}
		rd.Close()
		resp := pbv2.StopMessage{Type: pbv2.StopMessage_STATUS.Enum(), Status: pbv2.Status_OK.Enum()}
		_ = util.NewDelimitedWriter(s).WriteMsg(&resp)
		time.Sleep(200 * time.Millisecond)
		_ = s.Close() // the store ends the session
	})
	g := newRig(t, 64, []peer.ID{st.ID()}, nil)
	if err := reserve(t, g, st); err != nil {
		t.Fatal(err)
	}
	c := rawClient(t)
	for i := 0; i < 4; i++ {
		if s, status, err := rawConnect(c, g.info(), st.ID()); s == nil {
			t.Fatalf("circuit %d: %v %v", i, status, err)
		}
	}
	waitFor(t, func() bool { return poolLive(t, g.svc) == 0 })
}
