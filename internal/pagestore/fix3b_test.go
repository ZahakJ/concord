package pagestore

// Review 3b's findings on the store's side, as tests. Every listener is
// 127.0.0.1:0 (testListen).

import (
	"context"
	"crypto/rand"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	p2pcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/storerelay"
)

// TestRelayOnlyStop (review 3b, L5): a listed relay's raised caps are for
// its stop streams. A stream from it that names another protocol is
// reset (another peer's is served), and it may hold at most relayUnready
// streams that have named none.
func TestRelayOnlyStop(t *testing.T) {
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
	const other = "/test/fix3b/1"
	h.SetStreamHandler(other, func(s network.Stream) { _, _ = s.Write([]byte("ok")); s.Close() })
	dial := func(k p2pcrypto.PrivKey) host.Host {
		c, err := NewHost(k, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.Peerstore().AddAddrs(h.ID(), h.Addrs(), peerstore.PermanentAddrTTL)
		if err := c.Connect(ctx(t), peer.AddrInfo{ID: h.ID()}); err != nil {
			t.Fatal(err)
		}
		return c
	}
	ask := func(c host.Host) string {
		s, err := c.NewStream(ctx(t), h.ID(), other)
		if err != nil {
			return "refused: " + err.Error()
		}
		defer s.Close()
		_ = s.SetReadDeadline(time.Now().Add(3 * time.Second))
		b, err := io.ReadAll(s)
		if err != nil {
			return "reset: " + err.Error()
		}
		return string(b)
	}
	ok, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
	if got := ask(dial(ok)); got != "ok" {
		t.Fatalf("another peer: %q", got)
	}
	rc := dial(rk)
	if got := ask(rc); got == "ok" {
		t.Fatal("the listed relay was served a protocol other than stop")
	}
	// Silent streams from the relay: relayUnready are held, no more.
	var ss []network.Stream
	for i := 0; i < relayUnready+8; i++ {
		s, err := rc.Network().NewStream(ctx(t), h.ID())
		if err != nil {
			break
		}
		_, _ = s.Write([]byte{0x13})
		ss = append(ss, s)
	}
	time.Sleep(500 * time.Millisecond) // within negotiateWait (3 s)
	alive := 0
	for _, s := range ss {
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
	if alive != relayUnready {
		t.Fatalf("the listed relay holds %d streams that have named no protocol, want %d", alive, relayUnready)
	}
}

// TestIdleRelayedSessionClosed (review 3b, H2): a session through a relay
// that opens no stream is closed by the store after relayedIdle, and its
// place in the relay's store pool comes back; one whose request is being
// served (a handler that has read a whole request: serving) is kept, past
// 3 s too. On the code the review read nothing ended it but the circuit's
// life (15 minutes). The relay is a libp2p basic host, as the rendezvous
// is (fix check 3b, Info 2: on a store's blank host the circuit is cut at
// 3 s whatever the store does).
func TestIdleRelayedSessionClosed(t *testing.T) {
	was := relayedIdle
	if was != time.Minute {
		t.Fatalf("relayedIdle %s, SOCIAL.md says a minute", was)
	}
	relayedIdle = time.Second
	t.Cleanup(func() { relayedIdle = was })
	priv, err := NodeKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, _ := peer.IDFromPrivateKey(priv)
	rh, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"), libp2p.Transport(tcp.NewTCPTransport),
		libp2p.Security(noise.ID, noise.New))
	if err != nil {
		t.Fatal(err)
	}
	defer rh.Close()
	for _, a := range rh.Network().ListenAddresses() {
		if _, err := a.ValueForProtocol(ma.P_CIRCUIT); err == nil {
			continue
		}
		if ip, err := a.ValueForProtocol(ma.P_IP4); err != nil || ip != "127.0.0.1" {
			t.Fatalf("the relay listens on %s", a)
		}
	}
	res := relay.DefaultResources()
	res.Limit = nil
	svc, err := storerelay.New(rh, res, storerelay.Defaults([]peer.ID{id}))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	h, err := NewRelayedHost(priv, nil, []peer.ID{rh.ID()})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err := AcceptRelayed(h, []peer.ID{rh.ID()}); err != nil {
		t.Fatal(err)
	}
	const hold = "/test/hold/1"
	h.SetStreamHandler(hold, func(s network.Stream) {
		_, _ = s.Read(make([]byte, 1)) // the whole request, here one byte
		if u, ok := s.(interface{ serving() func() }); ok {
			defer u.serving()()
		}
		_, _ = io.Copy(io.Discard, s)
		s.Close()
	})
	c, cancel := context.WithCancel(context.Background())
	defer cancel()
	relayInfo := peer.AddrInfo{ID: rh.ID(), Addrs: rh.Addrs()}
	if err := KeepReservation(c, h, relayInfo); err != nil {
		t.Fatal(err)
	}
	circ := rh.Addrs()[0].Encapsulate(ma.StringCast("/p2p/" + rh.ID().String() + "/p2p-circuit"))
	session := func() host.Host {
		ck, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
		ch, err := NewHost(ck, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ch.Close() })
		if err := AcceptRelayed(ch, []peer.ID{rh.ID()}); err != nil {
			t.Fatal(err)
		}
		if err := ch.Connect(ctx(t), peer.AddrInfo{ID: id, Addrs: []ma.Multiaddr{circ}}); err != nil {
			t.Fatal(err)
		}
		return ch
	}
	// The busy session asks at once: the idle clock runs from its
	// connection's start until its request is read.
	busy := session()
	s, err := busy.NewStream(network.WithAllowLimitedConn(ctx(t), "t"), id, hold)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	idle := session()
	live := func() string {
		for _, l := range svc.Held() {
			if strings.HasPrefix(l, "day:") {
				return l
			}
		}
		return ""
	}
	if !strings.Contains(live(), "live=2") {
		t.Fatalf("two sessions: %s", live())
	}
	time.Sleep(max(4*relayedIdle, 4*time.Second))
	if idle.Network().Connectedness(id) == network.Connected {
		t.Fatal("a relayed session with no stream was kept past relayedIdle")
	}
	if busy.Network().Connectedness(id) != network.Connected {
		t.Fatal("a relayed session with a stream in a handler was closed")
	}
	if !strings.Contains(live(), "live=1") {
		t.Fatalf("the idle session's place at the relay: %s", live())
	}
}

// TestHoldReservationRetries (review 3b, test gap 8): a relay that refuses
// the store's first reservation is tried again until it takes one.
func TestHoldReservationRetries(t *testing.T) {
	priv, err := NodeKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rk, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
	rh, err := NewHost(rk, []string{testListen})
	if err != nil {
		t.Fatal(err)
	}
	defer rh.Close()
	acl := &toggleACL{}
	r, err := relay.New(rh, relay.WithACL(acl))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	h, err := NewRelayedHost(priv, nil, []peer.ID{rh.ID()})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	c, cancel := context.WithCancel(context.Background())
	out := &syncBuf{}
	done := make(chan struct{})
	go func() { defer close(done); holdReservation(c, h, peer.AddrInfo{ID: rh.ID(), Addrs: rh.Addrs()}, out) }()
	defer func() { cancel(); <-done }()
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(out.String(), "trying again"); {
		if time.Now().After(deadline) {
			t.Fatalf("no refusal:\n%s", out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	acl.on.Store(true)
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(out.String(), "reservation held at"); {
		if time.Now().After(deadline) {
			t.Fatalf("not tried again:\n%s", out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type toggleACL struct{ on atomic.Bool }

func (a *toggleACL) AllowReserve(peer.ID, ma.Multiaddr) bool { return a.on.Load() }

func (a *toggleACL) AllowConnect(peer.ID, ma.Multiaddr, peer.ID) bool { return false }
