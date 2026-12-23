package pagestore

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	p2pcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/proto"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/storerelay"
)

// TestRelayLimits (slice 3b): a relay the store reserves at may hold
// relayStreams streams toward it, one a session; every other peer is held
// to peerStreams as before; with no relay the limits are the store's own.
func TestRelayLimits(t *testing.T) {
	k, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
	r, _ := peer.IDFromPrivateKey(k)
	base := storeLimits()
	if got := relayLimits(base, nil); !reflect.DeepEqual(got, base) {
		t.Fatal("no relay changed the limits")
	}
	l := relayLimits(base, []peer.ID{r}).ToPartialLimitConfig()
	if got := l.Peer[r].StreamsInbound; int(got) != relayStreams {
		t.Fatalf("the relay's inbound streams: %d, want %d", got, relayStreams)
	}
	if got := l.PeerDefault.StreamsInbound; int(got) != peerStreams {
		t.Fatalf("any other peer's inbound streams: %d, want %d", got, peerStreams)
	}
	if got := l.ProtocolPeer[proto.ProtoIDv2Stop].StreamsInbound; int(got) < relayStreams {
		t.Fatalf("the stop protocol a peer: %d, want %d", got, relayStreams)
	}
	if l.System != base.ToPartialLimitConfig().System || l.Transient != base.ToPartialLimitConfig().Transient {
		t.Fatal("the relay's limits moved the system or transient scope")
	}
}

// TestRelayStopStreamsNotUnready (slice 3b): a listed relay's streams, on
// a public address, are not counted among its address's streams that have
// not spoken (a burst of sessions arriving), where any other peer's on
// that address still are.
func TestRelayStopStreamsNotUnready(t *testing.T) {
	rk, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
	rid, _ := peer.IDFromPrivateKey(rk)
	priv, err := NodeKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h, err := NewRelayedHost(priv, []string{testListen}, []peer.ID{rid})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	pub := func(network.Conn) ma.Multiaddr { return ma.StringCast("/ip4/198.51.100.20/tcp/4001") }
	remoteHook.Store(&pub)
	defer remoteHook.Store(nil)

	held := func(k p2pcrypto.PrivKey, n int) int {
		c, err := NewHost(k, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.Peerstore().AddAddrs(h.ID(), h.Addrs(), peerstore.PermanentAddrTTL)
		if err := c.Connect(ctx(t), peer.AddrInfo{ID: h.ID()}); err != nil {
			t.Fatal(err)
		}
		var ss []network.Stream
		for i := 0; i < n; i++ {
			s, err := c.Network().NewStream(ctx(t), h.ID())
			if err != nil {
				break
			}
			_, _ = s.Write([]byte{0x13}) // a byte, so the store sees the stream
			ss = append(ss, s)
		}
		time.Sleep(500 * time.Millisecond) // all checked within negotiateWait (3 s)
		alive := 0
		for _, s := range ss {
			// Whatever the store sent (its multistream header), then: still
			// open (a timeout), or reset.
			_ = s.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
			var err error
			for err == nil {
				_, err = s.Read(make([]byte, 64))
			}
			if ne, ok := err.(interface{ Timeout() bool }); ok && ne.Timeout() {
				alive++
			}
			s.Reset()
		}
		return alive
	}
	if got := held(rk, 2*unreadyPerNet); got != 2*unreadyPerNet {
		t.Fatalf("the listed relay holds %d of %d streams that have not spoken", got, 2*unreadyPerNet)
	}
	ok, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
	if got := held(ok, 2*unreadyPerNet); got > peerStreams {
		t.Fatalf("another peer on that address holds %d streams that have not spoken", got)
	}
}

// syncBuf is a buffer runNode writes to while the test reads it.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// TestRunNodeTakesRelayed (slice 3b): `concord --node --relay <relay>`
// holds a reservation at the relay and takes a session through it; the
// node listens on nothing new for it. The relay is the rendezvous's
// store pool listing the node. In this process, on 127.0.0.1; the Social
// switch is not read (runNode is past it).
func TestRunNodeTakesRelayed(t *testing.T) {
	clk := newClock()
	dir := t.TempDir()
	priv, err := NodeKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := peer.IDFromPrivateKey(priv)
	rk, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
	rh, err := NewHost(rk, []string{testListen})
	if err != nil {
		t.Fatal(err)
	}
	defer rh.Close()
	res := relay.DefaultResources()
	res.Limit = nil
	pool := storerelay.Defaults([]peer.ID{id})
	pool.MaxPerAddr = 2 * peerStreams // every session here is from 127.0.0.1
	svc, err := storerelay.New(rh, res, pool)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	cfg := testConfig(dir, clk)
	cfg.Relays, err = ParseRelays(rh.Addrs()[0].String() + "/p2p/" + rh.ID().String())
	if err != nil {
		t.Fatal(err)
	}
	c, cancel := context.WithCancel(context.Background())
	out := &syncBuf{}
	done := make(chan error, 1)
	go func() { done <- runNode(c, cfg, []string{testListen}, out) }()
	defer func() { cancel(); <-done }()
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(out.String(), "reservation held at "+rh.ID().String()); {
		if time.Now().After(deadline) {
			t.Fatalf("no reservation:\n%s", out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	// One socket, the --listen one; the circuit transport's /p2p-circuit
	// is no socket.
	if n, c := strings.Count(out.String(), "  Listening: "), strings.Count(out.String(), "  Listening: /p2p-circuit/"); n-c != 1 {
		t.Fatalf("the node listens on %d sockets:\n%s", n-c, out.String())
	}

	// Sixteen sessions at once, each its own key and circuit: more than a
	// peer's eight streams, so the node holds its relay to relayStreams.
	const n = 2 * peerStreams
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		ck, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
		ch, err := NewHost(ck, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer ch.Close()
		if err := AcceptRelayed(ch, []peer.ID{rh.ID()}); err != nil { // the circuit transport, to dial
			t.Fatal(err)
		}
		ch.Peerstore().AddAddr(id, rh.Addrs()[0].Encapsulate(ma.StringCast("/p2p/"+rh.ID().String()+"/p2p-circuit")), peerstore.PermanentAddrTTL)
		wg.Add(1)
		go func() {
			defer wg.Done()
			cl := &Client{H: ch, Node: id, Now: clk.Now}
			if _, errs[i] = cl.Heads(ctx(t), "all", 1<<20); errs[i] != nil {
				return
			}
			for _, cn := range ch.Network().ConnsToPeer(id) {
				if _, err := cn.RemoteMultiaddr().ValueForProtocol(ma.P_CIRCUIT); err != nil {
					errs[i] = fmt.Errorf("the session reached the node directly: %s", cn.RemoteMultiaddr())
				}
			}
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("session %d of %d through the relay: %v", i+1, n, err)
		}
	}
}

// TestParseRelays: --relay names each relay with an address; none is none.
func TestParseRelays(t *testing.T) {
	k, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
	id, _ := peer.IDFromPrivateKey(k)
	if rs, err := ParseRelays(" "); err != nil || len(rs) != 0 {
		t.Fatal(rs, err)
	}
	a := "/ip4/198.51.100.1/tcp/4001/p2p/" + id.String()
	b := "/ip6/2001:db8::1/tcp/4001/p2p/" + id.String()
	rs, err := ParseRelays(a + "," + b)
	if err != nil || len(rs) != 1 || len(rs[0].Addrs) != 2 || rs[0].ID != id {
		t.Fatal(rs, err)
	}
	for _, bad := range []string{"/p2p/" + id.String(), "/ip4/198.51.100.1/tcp/4001", "nonsense"} {
		if _, err := ParseRelays(bad); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
}
