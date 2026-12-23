package pagestore

// Fix check 3b's findings on the store's side, as tests (N2, Info 2, the
// survivor PH6). Every listener is 127.0.0.1:0: the store's host listens
// on nothing, the relay on the literal.

import (
	"context"
	"crypto/rand"
	"fmt"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	p2pcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/storerelay"
)

// relayWorld is a store behind a relay with the store pool: the relay a
// libp2p basic host, as the rendezvous is (not a store's blank host, whose
// 3 s negotiation deadline stays on the hop stream and cuts a circuit
// that carries anything at 3 s: fix check 3b, Info 2); the store as
// NewRelayedHost, AcceptRelayed and Attach make it.
type relayWorld struct {
	t    *testing.T
	rh   host.Host
	svc  *storerelay.Service
	h    host.Host
	st   *Store
	id   peer.ID
	clk  *clock
	circ ma.Multiaddr
}

func newRelayWorld(t *testing.T) *relayWorld {
	t.Helper()
	dir := t.TempDir()
	priv, err := NodeKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := peer.IDFromPrivateKey(priv)
	rh, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"), libp2p.Transport(tcp.NewTCPTransport),
		libp2p.Security(noise.ID, noise.New))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rh.Close() })
	var tcpAddr ma.Multiaddr
	for _, a := range rh.Network().ListenAddresses() {
		if _, err := a.ValueForProtocol(ma.P_CIRCUIT); err == nil {
			continue
		}
		if ip, err := a.ValueForProtocol(ma.P_IP4); err != nil || ip != "127.0.0.1" {
			t.Fatalf("the relay listens on %s", a)
		}
		tcpAddr = a
	}
	res := relay.DefaultResources()
	res.Limit = nil
	cfg := storerelay.Defaults([]peer.ID{id})
	cfg.ClientKey = func(c network.Conn) (string, bool) { return "k" + c.RemotePeer().String(), true }
	svc, err := storerelay.New(rh, res, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	h, err := NewRelayedHost(priv, nil, []peer.ID{rh.ID()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	if err := AcceptRelayed(h, []peer.ID{rh.ID()}); err != nil {
		t.Fatal(err)
	}
	clk := newClock()
	st, err := open(testConfig(dir, clk), []byte(id))
	if err != nil {
		t.Fatal(err)
	}
	c, cancel := context.WithCancel(context.Background())
	st.Attach(c, h, func(err error) { t.Errorf("GC: %v", err) })
	t.Cleanup(func() { cancel(); st.Close() })
	if err := KeepReservation(c, h, peer.AddrInfo{ID: rh.ID(), Addrs: []ma.Multiaddr{tcpAddr}}); err != nil {
		t.Fatal(err)
	}
	return &relayWorld{t: t, rh: rh, svc: svc, h: h, st: st, id: id, clk: clk,
		circ: tcpAddr.Encapsulate(ma.StringCast("/p2p/" + rh.ID().String() + "/p2p-circuit"))}
}

// session is a new throwaway host with a session to the store through the
// relay.
func (w *relayWorld) session() host.Host {
	w.t.Helper()
	ck, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
	ch, err := NewHost(ck, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { ch.Close() })
	if err := AcceptRelayed(ch, []peer.ID{w.rh.ID()}); err != nil {
		w.t.Fatal(err)
	}
	if err := ch.Connect(ctx(w.t), peer.AddrInfo{ID: w.id, Addrs: []ma.Multiaddr{w.circ}}); err != nil {
		w.t.Fatal(err)
	}
	return ch
}

// conn is ch's connection to the store, "" if none.
func (w *relayWorld) conn(ch host.Host) string {
	if cs := ch.Network().ConnsToPeer(w.id); len(cs) > 0 {
		return cs[0].ID()
	}
	return ""
}

// stream opens a stream on ch's session, naming the store's protocol or
// none, with no dial.
func (w *relayWorld) stream(ch host.Host, named bool) (network.Stream, error) {
	c, cancel := context.WithTimeout(network.WithNoDial(network.WithAllowLimitedConn(context.Background(), "t"), "t"), 5*time.Second)
	defer cancel()
	if named {
		return ch.NewStream(c, w.id, Protocol)
	}
	return ch.Network().NewStream(c, w.id)
}

// TestIdleCloseNeedsARequest (fix check 3b, N2): the store's idle clock
// is reset only by a stream on which it has read a whole, valid request.
// A session that opens a stream and resets it naming no protocol, or names
// the store's protocol and resets it before a whole request, every half
// relayedIdle, is closed like one that does nothing, and its place at the
// relay comes back; a session that asks for something real as often keeps
// its connection. On the fix round's code the empty-stream holder was kept
// for as long as it liked.
func TestIdleCloseNeedsARequest(t *testing.T) {
	was := relayedIdle
	if was != time.Minute {
		t.Fatalf("relayedIdle %s, SOCIAL.md says a minute", was)
	}
	relayedIdle = 400 * time.Millisecond
	t.Cleanup(func() { relayedIdle = was })
	w := newRelayWorld(t)
	idle, bare, named, asker := w.session(), w.session(), w.session(), w.session()
	first := w.conn(asker)
	c := &Client{H: asker, Node: w.id, Now: w.clk.Now}
	var slot pages.Slot
	end := time.Now().Add(10 * relayedIdle)
	for time.Now().Before(end) {
		if s, err := w.stream(bare, false); err == nil {
			_ = s.Reset()
		}
		if s, err := w.stream(named, true); err == nil {
			_, _ = s.Write([]byte{1, 2}) // part of a header, then gone
			_ = s.Reset()
		}
		if _, err := c.Get(ctx(t), slot, HeadName, 1<<10); err != ErrRefused {
			t.Fatalf("the asker's get: %v", err)
		}
		time.Sleep(relayedIdle / 2)
	}
	for name, ch := range map[string]host.Host{"a session that does nothing": idle, "bare streams": bare, "streams with no whole request": named} {
		if ch.Network().Connectedness(w.id) == network.Connected {
			t.Errorf("%s: kept past relayedIdle", name)
		}
	}
	if w.conn(asker) != first || first == "" {
		t.Fatal("a session that asks was closed")
	}
	// Each closed session's place at the relay came back: only the
	// asker's is left.
	waitUntil(t, func() bool { return dayLive(w.svc) == 1 })
}

// TestUsedSessionStaysThenGoes (survivor PH6): a session that asked once
// and then asks every so often, within relayedIdle, is kept past a
// relayedIdle counted from its start; once it stops asking it is closed a
// relayedIdle after its last request ended.
func TestUsedSessionStaysThenGoes(t *testing.T) {
	was := relayedIdle
	relayedIdle = 600 * time.Millisecond
	t.Cleanup(func() { relayedIdle = was })
	w := newRelayWorld(t)
	ch := w.session()
	first := w.conn(ch)
	c := &Client{H: ch, Node: w.id, Now: w.clk.Now}
	var slot pages.Slot
	for i := 0; i < 6; i++ {
		if _, err := c.Get(ctx(t), slot, HeadName, 1<<10); err != ErrRefused {
			t.Fatalf("get %d: %v", i, err)
		}
		time.Sleep(relayedIdle / 2)
	}
	if w.conn(ch) != first {
		t.Fatalf("a session that asks every %s was closed (or redialled) within %s", relayedIdle/2, 3*relayedIdle)
	}
	time.Sleep(3 * relayedIdle)
	if ch.Network().Connectedness(w.id) == network.Connected {
		t.Fatal("a session that stopped asking was kept")
	}
}

func dayLive(s *storerelay.Service) int {
	for _, l := range s.Held() {
		var day, b int64
		var live int
		if n, _ := fmt.Sscanf(l, "day:%d bytes=%d live=%d", &day, &b, &live); n == 3 {
			return live
		}
	}
	return -1
}

func waitUntil(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(25 * time.Millisecond)
	}
}
