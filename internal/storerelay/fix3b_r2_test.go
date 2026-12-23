package storerelay

// Fix check 3b's findings, as tests (N1, N3, N4 and the mutant survivors
// F6, F10, F13, F15, F16): each failed on the fix round's code. Every
// listener is 127.0.0.1:0 (smallBoxRelayHost, relayHost).

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	rcmgr "github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	pbv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/pb"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
)

// smallBoxPool is the pool on the 256 MB reference box, two stores listed
// and reserved, clients keyed as the test sets them.
func smallBoxPool(t *testing.T, tune func(*Config)) (*rig, host.Host, host.Host) {
	t.Helper()
	r := smallBoxRelayHost(t)
	s1, s2 := unlimitedHost(t, true), unlimitedHost(t, true)
	k := &keys{by: map[peer.ID]string{}}
	cfg := Defaults([]peer.ID{s1.ID(), s2.ID()})
	cfg.ClientKey = k.of
	if tune != nil {
		tune(&cfg)
	}
	svc, err := New(r, ordinaryRes(64), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	g := &rig{r: r, svc: svc, k: k}
	for _, st := range []host.Host{s1, s2} {
		if err := reserve(t, g, st); err != nil {
			t.Fatalf("a listed store's reservation: %v", err)
		}
	}
	return g, s1, s2
}

// heldLive is the live count of Held's line for key ("addr:" or "net:").
func heldLive(s *Service, kind, key string) int {
	for _, l := range s.Held() {
		if !strings.HasPrefix(l, kind+key+" ") {
			continue
		}
		for _, f := range strings.Fields(l) {
			if v, ok := strings.CutPrefix(f, "live="); ok {
				var n int
				fmt.Sscan(v, &n)
				return n
			}
		}
	}
	return 0
}

// TestOneNetworkCannotHoldThePool (fix check 3b, N1): on the 256 MB
// reference box four addresses of one IPv4 /24, or four /64s of one IPv6
// /48, each asking for eight circuits to the two stores, hold a quarter of
// the pool at most, and a client from another network is carried to each
// store. On the fix round's code they held all 32 and the client was
// refused for both stores.
func TestOneNetworkCannotHoldThePool(t *testing.T) {
	for name, c := range map[string]struct {
		net   string
		addrs []string
	}{
		"one IPv4 /24": {"198.51.100.0/24", []string{"198.51.100.1", "198.51.100.2", "198.51.100.3", "198.51.100.4"}},
		"one IPv6 /48": {"2001:db8:1::/48", []string{"2001:db8:1:100::/64", "2001:db8:1:101::/64", "2001:db8:1:200::/64", "2001:db8:1:201::/64"}},
	} {
		t.Run(name, func(t *testing.T) {
			g, s1, s2 := smallBoxPool(t, nil)
			cfg := g.svc.Config()
			if cfg.MaxCircuits != 32 || cfg.MaxPerAddr != 4 || cfg.MaxPerNet != 8 {
				t.Fatalf("the pool on the 256 MB box: %d circuits, %d an address, %d a network; want 32, 4, 8", cfg.MaxCircuits, cfg.MaxPerAddr, cfg.MaxPerNet)
			}
			for _, a := range c.addrs {
				cl := rawClient(t)
				g.k.set(cl.ID(), a)
				for j := 0; j < 8; j++ {
					dest := s1.ID()
					if j%2 == 1 {
						dest = s2.ID()
					}
					_, _, _ = rawConnect(cl, g.info(), dest)
				}
			}
			if n := heldLive(g.svc, "net:", c.net); n > cfg.MaxCircuits/4 {
				t.Fatalf("%s holds %d of the pool's %d", c.net, n, cfg.MaxCircuits)
			}
			other := rawClient(t)
			g.k.set(other.ID(), "203.0.113.9")
			for _, dest := range []peer.ID{s1.ID(), s2.ID()} {
				if s, status, err := rawConnect(other, g.info(), dest); s == nil {
					t.Fatalf("a client from another network: %v %v; %s", status, err, strings.Join(g.svc.Held(), "\n"))
				}
			}
			if err := reserve(t, g, dialHost(t)); err != nil {
				t.Errorf("an ordinary reservation: %v", err)
			}
		})
	}
}

// TestFullPoolDisplaces (fix check 3b, N1): with the pool full of bare
// CONNECTs (nothing said on them, the cheapest way to hold a place) from
// eight networks, four each, a client from a ninth network is carried, the
// oldest circuit of the biggest holder is ended, and the pool stays at 32.
// A holder asking again, while it holds as much as the biggest, is
// refused: a place goes to whoever holds less.
func TestFullPoolDisplaces(t *testing.T) {
	g, s1, _ := smallBoxPool(t, nil)
	var first network.Stream
	for i := 0; i < 8; i++ {
		cl := rawClient(t)
		g.k.set(cl.ID(), fmt.Sprintf("198.51.%d.1", 100+i))
		for j := 0; j < 4; j++ {
			s, status, err := rawConnect(cl, g.info(), s1.ID())
			if s == nil {
				t.Fatalf("holder %d circuit %d: %v %v", i, j, status, err)
			}
			if first == nil {
				first = s
			}
		}
	}
	if n := poolLive(t, g.svc); n != 32 {
		t.Fatalf("pool %d", n)
	}
	again := rawClient(t)
	g.k.set(again.ID(), "198.51.103.2")
	if s, status, _ := rawConnect(again, g.info(), s1.ID()); s != nil || status != pbv2.Status_RESOURCE_LIMIT_EXCEEDED {
		t.Fatalf("a new address of a holding /24 with the pool full: %v", status)
	}
	cl := rawClient(t)
	g.k.set(cl.ID(), "203.0.113.9")
	if s, status, err := rawConnect(cl, g.info(), s1.ID()); s == nil {
		t.Fatalf("a newcomer with the pool full of bare CONNECTs: %v %v", status, err)
	}
	if !streamEnded(first) {
		t.Fatal("the biggest holder's oldest circuit was not ended")
	}
	if n, h := poolLive(t, g.svc), heldLive(g.svc, "addr:", "198.51.100.1"); n != 32 || h != 3 {
		t.Fatalf("pool %d, the oldest holder %d; want 32, 3", n, h)
	}
}

// TestBareConnectHoldsNoPlace (fix check 3b, N2, by reading: a CONNECT on
// which nothing is said held its place until the store's accept timeout,
// so one every 15 s held it for good): a holder that keeps its places by
// asking again whenever one ends never keeps a newcomer out. Its circuits
// have carried nothing each way, so they are taken at once, however
// young.
func TestBareConnectHoldsNoPlace(t *testing.T) {
	g, s1, _ := smallBoxPool(t, func(c *Config) { c.MaxCircuits = 8 })
	if g.svc.Config().MaxCircuits != 8 {
		t.Fatal(g.svc.Config())
	}
	// Four addresses in four /24s, two places each (an address's share
	// of a pool of 8): the pool is full.
	var holders []host.Host
	for i := 0; i < 4; i++ {
		h := rawClient(t)
		g.k.set(h.ID(), fmt.Sprintf("198.51.%d.1", 100+i))
		holders = append(holders, h)
	}
	for round := 0; round < 4; round++ {
		// The holder fills what it can again (a re-CONNECT every 15 s).
		for _, h := range holders {
			for j := 0; j < 2; j++ {
				_, _, _ = rawConnect(h, g.info(), s1.ID())
			}
		}
		if n := poolLive(t, g.svc); n != 8 {
			t.Fatalf("round %d: pool %d, want it full", round, n)
		}
		cl := rawClient(t)
		g.k.set(cl.ID(), fmt.Sprintf("203.0.%d.9", 113+round))
		if s, status, err := rawConnect(cl, g.info(), s1.ID()); s == nil {
			t.Fatalf("round %d: a newcomer against a re-CONNECTing holder: %v %v; %s", round, status, err, strings.Join(g.svc.Held(), "\n"))
		}
	}
}

// TestDisplacementRules (fix check 3b, N1 and N3), on the counts alone:
// the pool as fit gives it on the 256 MB box (32 circuits, 4 an address,
// 8 a network), every circuit a session that has said its first words.
func TestDisplacementRules(t *testing.T) {
	was := displaceAfter
	t.Cleanup(func() { displaceAfter = was })
	displaceAfter = 10 * time.Second
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	c := Defaults([]peer.ID{"x"})
	c.MaxCircuits, c.MaxPerAddr, c.MaxPerNet = 32, 4, 8
	s := bare(c, &now)
	fill := func(key string, n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			if !s.admit(key) {
				t.Fatalf("%s circuit %d: %v", key, i+1, s.Held())
			}
			now = now.Add(time.Millisecond)
		}
	}
	// Eight /24s, two addresses of four each: the pool is full.
	for i := 0; i < 4; i++ {
		fill(fmt.Sprintf("198.51.%d.1", 100+i), 4)
		fill(fmt.Sprintf("198.51.%d.2", 100+i), 4)
	}
	if s.live != 32 {
		t.Fatalf("pool %d", s.live)
	}
	// A newcomer: refused while every session is younger than
	// displaceAfter, then taken from the biggest holder's oldest.
	if s.admit("203.0.113.9") {
		t.Fatal("a session younger than displaceAfter was displaced")
	}
	now = now.Add(displaceAfter)
	if !s.admit("203.0.113.9") {
		t.Fatalf("a newcomer with the pool full of old sessions: %v", s.Held())
	}
	if s.live != 32 || heldLive(s, "addr:", "198.51.100.1") != 3 || heldLive(s, "net:", "198.51.100.0/24") != 7 {
		t.Fatalf("after one displacement: %v", s.Held())
	}
	// A key that holds as much as the biggest but one gives nothing up to
	// it, and gets nothing from it: no place goes back and forth.
	if s.admit("198.51.100.1") {
		t.Fatalf("a holder of 7 took from a holder of 8: %v", s.Held())
	}
	// N3: inside a key, oldest first. One address at its 4 (a carrier's
	// address shared by neighbours): its next circuit ends its own oldest.
	s = bare(c, &now)
	fill("198.51.100.7", 4)
	now = now.Add(displaceAfter)
	oldestSeq := uint64(1)
	if !s.admit("198.51.100.7") || s.live != 4 || heldLive(s, "addr:", "198.51.100.7") != 4 {
		t.Fatalf("a shared address at its share: %v", s.Held())
	}
	for p := range s.places {
		if p.seq == oldestSeq {
			t.Fatal("the key's oldest circuit is still counted")
		}
	}
	// N3: a /48 at its 8, held by two /64s in two /56s; a third /64 of the
	// /48 takes the oldest of the bigger /56's, not its own refusal.
	s = bare(c, &now)
	fill("2001:db8:1:100::/64", 4)
	fill("2001:db8:1:200::/64", 4)
	if s.admit("2001:db8:1:300::/64") {
		t.Fatal("a young session displaced inside a /48")
	}
	now = now.Add(displaceAfter)
	if !s.admit("2001:db8:1:300::/64") || heldLive(s, "addr:", "2001:db8:1:100::/64") != 3 ||
		heldLive(s, "net:", "2001:db8:1::/48") != 8 || heldLive(s, "addr:", "2001:db8:1:300::/64") != 1 {
		t.Fatalf("a neighbour inside a full /48: %v", s.Held())
	}
	// A different /48 is not touched by the full one.
	if !s.admit("2001:db8:2::/64") || heldLive(s, "net:", "2001:db8:1::/48") != 8 {
		t.Fatalf("another /48: %v", s.Held())
	}
}

// TestDisplacePerStore: with one store's share full and the pool not, a
// newcomer to that store takes a place of that store's, never one of
// another store's.
func TestDisplacePerStore(t *testing.T) {
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	c := Defaults([]peer.ID{"a", "b"})
	c.MaxCircuits, c.MaxPerStore, c.MaxPerAddr, c.MaxPerNet = 32, 4, 4, 8
	s := bare(c, &now)
	take := func(key string, dest peer.ID) bool {
		ok, _ := s.take(&place{key: key, dest: dest, both: true})
		now = now.Add(time.Millisecond)
		return ok
	}
	for i := 0; i < 4; i++ {
		if !take("198.51.100.1", "b") || !take("198.51.101.1", "a") {
			t.Fatal("stores a and b")
		}
	}
	now = now.Add(displaceAfter)
	if !take("203.0.113.1", "a") {
		t.Fatalf("a newcomer to a full store: %v", s.Held())
	}
	if s.stores["a"] != 4 || s.stores["b"] != 4 || heldLive(s, "addr:", "198.51.100.1") != 4 || heldLive(s, "addr:", "198.51.101.1") != 3 {
		t.Fatalf("stores a %d, b %d; %v", s.stores["a"], s.stores["b"], s.Held())
	}
}

// TestConnectsPerMinute (fix check 3b, N1): an address asks for at most
// ConnectsPerMinute circuits a minute, taken or not; the next minute it
// may again.
func TestConnectsPerMinute(t *testing.T) {
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	c := Defaults([]peer.ID{"x"})
	s := bare(c, &now)
	for i := 0; i < DefaultConnectsPerMinute; i++ {
		if !s.admit("198.51.100.1") {
			t.Fatalf("CONNECT %d", i+1)
		}
		s.release("198.51.100.1")
	}
	if s.admit("198.51.100.1") {
		t.Fatal("past the CONNECTs a minute")
	}
	if !s.admit("198.51.100.2") {
		t.Fatal("another address held by the first's count")
	}
	now = now.Add(time.Minute)
	if !s.admit("198.51.100.1") {
		t.Fatal("the next minute")
	}
}

// TestFitCountsStreams (fix check 3b, N4, and the survivors F13, F15,
// F16): a circuit is two of the relay service's streams, one each way;
// the pool takes a quarter of the scope's streams and of each direction,
// whichever limit binds: the scope's streams, its memory, the host's
// connections or its streams; a store is never given more than the pool.
func TestFitCountsStreams(t *testing.T) {
	base := boxLimits(256 << 20)
	build := func(edit func(p *rcmgr.PartialLimitConfig)) (Config, rcmgr.ResourceLimits) {
		t.Helper()
		p := base.ToPartialLimitConfig()
		edit(&p)
		rm, err := rcmgr.NewResourceManager(rcmgr.NewFixedLimiter(p.Build(base)))
		if err != nil {
			t.Fatal(err)
		}
		defer rm.Close()
		cfg, err := fit(rm, Defaults([]peer.ID{"x"}))
		if err != nil {
			t.Fatal(err)
		}
		return cfg, p.Service[relay.ServiceName]
	}
	// The probe's case: inbound connections raised, the scope's streams
	// bind: 32 circuits = 64 of its 256 streams, not 128.
	cfg, svc := build(func(p *rcmgr.PartialLimitConfig) { p.System.ConnsInbound, p.System.Conns = 1024, 2048 })
	if 8*cfg.MaxCircuits > int(svc.Streams) || 4*cfg.MaxCircuits > int(svc.StreamsInbound) || cfg.MaxCircuits != 32 {
		t.Fatalf("pool %d circuits of a scope of %d streams (%d in)", cfg.MaxCircuits, svc.Streams, svc.StreamsInbound)
	}
	for name, c := range map[string]struct {
		edit func(p *rcmgr.PartialLimitConfig)
		want int
	}{
		"relay service memory 1 MiB": {func(p *rcmgr.PartialLimitConfig) {
			s := p.Service[relay.ServiceName]
			s.Memory = 1 << 20
			p.Service[relay.ServiceName] = s
		}, 16},
		"relay service 64 inbound streams": {func(p *rcmgr.PartialLimitConfig) {
			s := p.Service[relay.ServiceName]
			s.StreamsInbound = 64
			p.Service[relay.ServiceName] = s
		}, 16},
		"host 40 connections in all": {func(p *rcmgr.PartialLimitConfig) { p.System.Conns = 40 }, 20},
		"host 96 streams":            {func(p *rcmgr.PartialLimitConfig) { p.System.Streams = 96 }, 12},
	} {
		cfg, _ := build(c.edit)
		if cfg.MaxCircuits != c.want {
			t.Errorf("%s: pool %d, want %d", name, cfg.MaxCircuits, c.want)
		}
		if cfg.MaxPerStore > cfg.MaxCircuits || 4*cfg.MaxPerNet > max(cfg.MaxCircuits, 4*cfg.MaxPerAddr) {
			t.Errorf("%s: a store %d, a network %d, of a pool of %d", name, cfg.MaxPerStore, cfg.MaxPerNet, cfg.MaxCircuits)
		}
	}
	// A host whose per-peer relay streams are not go-libp2p's says so; a
	// store's share is held under it.
	cfg = Defaults([]peer.ID{"x"})
	cfg.ServicePeerStreams = 32
	got, err := fit(&network.NullResourceManager{}, cfg)
	if err != nil || got.MaxPerStore != 32-storeRoom-displaceRoom || !strings.Contains(got.Fitted, "a store's relay streams 32 (as configured)") {
		t.Fatalf("per peer 32: %d a store, %q, %v", got.MaxPerStore, got.Fitted, err)
	}
	cfg.ServicePeerStreams = storeRoom + displaceRoom
	if _, err := fit(&network.NullResourceManager{}, cfg); err == nil {
		t.Fatal("a per-peer limit that leaves a store no circuit was taken")
	}
}

// TestNetworkDayCuts (survivor F10): a live circuit is cut when its wider
// network passes its day and a tenth, though its own address is within
// its own day.
func TestNetworkDayCuts(t *testing.T) {
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	c := Defaults([]peer.ID{"x"})
	c.AddrDailyBytes = 1 << 20
	s := bare(c, &now)
	if !s.admit("198.51.100.5") {
		t.Fatal("admit")
	}
	for i := 1; i <= 4; i++ {
		k := fmt.Sprintf("198.51.100.%d", i)
		if !s.admit(k) || !s.spend(k, 0, c.AddrDailyBytes) {
			t.Fatalf("address %d's own day", i)
		}
		s.release(k)
	}
	if s.spend("198.51.100.5", 0, c.AddrDailyBytes/2) {
		t.Fatalf("a circuit went on past its /24's day and a tenth: %v", s.Held())
	}
	if !s.admit("198.51.101.5") || !s.spend("198.51.101.5", 0, c.AddrDailyBytes/2) {
		t.Fatal("another /24")
	}
}

// TestDispatcherGivesBackItsMemory (survivor F6): the dispatcher's 4096
// bytes for a hop message are given back once it is read: with idle store
// circuits open, the relay service scope holds their copy buffers and
// nothing more.
func TestDispatcherGivesBackItsMemory(t *testing.T) {
	g, s1, _ := smallBoxPool(t, nil)
	var ss []network.Stream
	for i := 0; i < 8; i++ {
		cl := rawClient(t)
		g.k.set(cl.ID(), fmt.Sprintf("198.51.%d.1", 100+i))
		s, status, err := rawConnect(cl, g.info(), s1.ID())
		if s == nil {
			t.Fatal(status, err)
		}
		ss = append(ss, s)
	}
	want := int64(len(ss) * 2 * bufferSize)
	waitFor(t, func() bool { return serviceStat(t, g.r).Memory == want })
}
