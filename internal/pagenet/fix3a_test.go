package pagenet

// Tests of the 3a fix round (REVIEW-3a-fable): each finding's probe, made
// a test, and the tests the review's surviving mutants asked for.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/proto"
	relayv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/pagestore"
)

// settle is the goroutine count once it stops moving.
func settle() int {
	n := 0
	for i := 0; i < 40; i++ {
		runtime.GC()
		time.Sleep(100 * time.Millisecond)
		m := runtime.NumGoroutine()
		if m == n {
			return m
		}
		n = m
	}
	return n
}

// addrBooks is how many peerstore address books are running.
func addrBooks() int {
	buf := make([]byte, 1<<22)
	buf = buf[:runtime.Stack(buf, true)]
	return strings.Count(string(buf), "pstoremem.(*memoryAddrBook).background")
}

// TestInboundStreamsReset (review 3a, H1; the reviewer's
// TestProbeInboundStreamsUnbounded): a relay that opens thousands of
// silent streams toward a read session, and the store dozens more through
// the circuit, leave the session holding no stream and the process no
// goroutine more; the session still answers.
func TestInboundStreamsReset(t *testing.T) {
	clk := newClock()
	rh := testHost(t, libp2p.ResourceManager(&network.NullResourceManager{}))
	if _, err := relayv2.New(rh, relayv2.WithInfiniteLimits()); err != nil {
		t.Fatal(err)
	}
	r := &relay{h: rh, conns: watch(rh)}
	s := startStore(t, r, clk)
	d, err := New(t.TempDir(), s.path(t, r), r.list(), clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	rd, err := d.SocialScreenOpened(tctx(t))
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	sid := rd.ID()
	g0 := settle()
	var held []network.Stream
	defer func() {
		for _, st := range held {
			st.Reset()
		}
	}()
	opened := 0
	for i := 0; i < 3000; i++ {
		st, err := rh.Network().NewStream(tctx(t), sid)
		if err != nil {
			break
		}
		held = append(held, st)
		opened++
	}
	for i := 0; i < 64; i++ {
		st, err := s.h.Network().NewStream(network.WithAllowLimitedConn(tctx(t), "test"), sid)
		if err != nil {
			break
		}
		held = append(held, st)
	}
	if opened < 1000 {
		t.Fatalf("the relay opened only %d streams: the test would see nothing", opened)
	}
	time.Sleep(time.Second)
	g1 := settle()
	inbound, all := 0, 0
	for _, c := range rd.s.h.Network().Conns() {
		for _, st := range c.GetStreams() {
			all++
			if st.Stat().Direction == network.DirInbound {
				inbound++
			}
		}
	}
	// The one stream left is the session's own: its hop stream to the
	// relay, which carries the circuit.
	if inbound != 0 || all > 1 || g1-g0 > 50 {
		t.Fatalf("after %d streams toward the session: it holds %d inbound (%d in all), goroutines %d -> %d", len(held), inbound, all, g0, g1)
	}
	if _, err := rd.Heads(tctx(t), "all", 1<<20); err != nil {
		t.Fatalf("the session after the streams: %v", err)
	}
}

// TestSessionLimits (H1): each layer takes nothing inbound by itself: the
// muxer no stream, the resource manager no stream and no connection, at
// every scope; outbound it takes a session's few.
func TestSessionLimits(t *testing.T) {
	if m := sessionMuxer(); m.MaxIncomingStreams != 0 {
		t.Fatalf("the muxer takes %d inbound streams", m.MaxIncomingStreams)
	}
	if yd := *sessionMuxer(); yd.MaxStreamWindowSize == 0 {
		t.Fatal("the muxer's config was not copied from the library's")
	}
	rm, err := sessionLimits()
	if err != nil {
		t.Fatal(err)
	}
	defer rm.Close()
	p := mustKeyID(t)
	if _, err := rm.OpenStream(p, network.DirInbound); err == nil {
		t.Fatal("an inbound stream taken")
	}
	if _, err := rm.OpenConnection(network.DirInbound, true, ma.StringCast("/ip4/127.0.0.1/tcp/1")); err == nil {
		t.Fatal("an inbound connection taken")
	}
	var conns []network.ConnManagementScope
	for i := 0; i < sessionConns; i++ {
		c, err := rm.OpenConnection(network.DirOutbound, true, ma.StringCast("/ip4/127.0.0.1/tcp/1"))
		if err != nil {
			t.Fatalf("outbound connection %d: %v", i, err)
		}
		conns = append(conns, c)
	}
	if _, err := rm.OpenConnection(network.DirOutbound, true, ma.StringCast("/ip4/127.0.0.1/tcp/1")); err == nil {
		t.Fatal("a connection past the session's few")
	}
	for _, c := range conns {
		c.Done()
	}
	var streams []network.StreamManagementScope
	for i := 0; i < sessionStreams; i++ {
		s, err := rm.OpenStream(p, network.DirOutbound)
		if err != nil {
			t.Fatalf("outbound stream %d: %v", i, err)
		}
		streams = append(streams, s)
	}
	if _, err := rm.OpenStream(p, network.DirOutbound); err == nil {
		t.Fatal("a stream past the session's few")
	}
	for _, s := range streams {
		s.Done()
	}
}

// TestSessionsLeakNothing (review 3a, M5; the reviewer's
// TestProbeSessionLeak and TestProbeFailedDialLeak): forty sessions, each
// with a `heads`, and twenty dials that fail (the relay gone), closed,
// leave no goroutine and no peerstore address book behind.
func TestSessionsLeakNothing(t *testing.T) {
	w := newWorld(t)
	w.d.trace = nil
	gone := startRelay(t)
	dead, err := New(t.TempDir(), w.s.path(t, gone), gone.list(), w.clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	gone.h.Close()
	for i := 0; i < 3; i++ { // warm up
		rd, err := w.d.SocialScreenOpened(tctx(t))
		if err != nil {
			t.Fatal(err)
		}
		rd.Close()
	}
	before, books := settle(), addrBooks()
	for i := 0; i < 40; i++ {
		rd, err := w.d.SocialScreenOpened(tctx(t))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rd.Heads(tctx(t), "all", 1<<20); err != nil {
			t.Fatal(err)
		}
		rd.Close()
	}
	for i := 0; i < 20; i++ {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if rd, err := dead.SocialScreenOpened(c); err == nil {
			rd.Close()
			t.Fatal("a session through a relay that is gone")
		}
		cancel()
	}
	time.Sleep(time.Second)
	after := settle()
	if after-before > 8 || addrBooks() != books {
		t.Fatalf("after 40 sessions and 20 failed dials: goroutines %d -> %d, address books %d -> %d", before, after, books, addrBooks())
	}
}

// TestSessionLife (review 3a, L8): a session its caller never closes is
// closed at the end of its life.
func TestSessionLife(t *testing.T) {
	w := newWorld(t)
	w.d.life = 300 * time.Millisecond
	rd, err := w.d.SocialScreenOpened(tctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rd.Heads(tctx(t), "all", 1<<20); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(rd.s.h.Network().Conns()) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("a session outlived its life")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := rd.Heads(tctx(t), "all", 1<<20); err == nil {
		t.Fatal("a session answered after its life")
	}
	if SessionLife > 15*time.Minute || SessionLife < time.Minute {
		t.Fatalf("SessionLife %s", SessionLife)
	}
	rd.Close() // after its end: nothing to do, no panic
}

// TestRelayIsTheDevicesOwn (review 3a, M4; the reviewer's
// TestProbeParsePath): a path's relay must be one of the device's own
// rendezvous relays, and is dialled only at a public IP address and TCP
// port: no DNS name, no loopback outside tests, no private, shared or
// link-local address, no other transport, nothing inside the address.
func TestRelayIsTheDevicesOwn(t *testing.T) {
	w := newWorld(t)
	if _, err := New(t.TempDir(), w.d.path, []peer.AddrInfo{{ID: mustKeyID(t), Addrs: w.d.path.Relay.Addrs}}, nil); !errors.Is(err, ErrUnknownRelay) {
		t.Fatalf("a relay not on the device's list: %v", err)
	}
	if _, err := New(t.TempDir(), w.d.path, nil, nil); !errors.Is(err, ErrUnknownRelay) {
		t.Fatalf("no list: %v", err)
	}
	r, s := mustKeyID(t).String(), mustKeyID(t).String()
	tail := "/p2p/" + r + "/p2p-circuit/p2p/" + s
	for _, c := range []struct {
		addr     string
		loopback bool
		ok       bool
	}{
		{"/ip4/203.0.113.7/tcp/4001", false, true},
		{"/ip6/2001:db8::7/tcp/4001", false, true},
		{"/ip4/127.0.0.1/tcp/4001", true, true},
		{"/ip4/127.0.0.1/tcp/4001", false, false},
		{"/ip6/::1/tcp/4001", false, false},
		{"/ip6/::ffff:127.0.0.1/tcp/4001", false, false},
		{"/dns4/relay.example/tcp/4001", true, false},
		{"/dns6/relay.example/tcp/4001", true, false},
		{"/dnsaddr/relay.example", true, false},
		{"/ip4/10.0.0.5/tcp/4001", true, false},
		{"/ip4/192.168.1.5/tcp/4001", true, false},
		{"/ip4/172.16.0.1/tcp/4001", true, false},
		{"/ip4/100.64.0.1/tcp/4001", true, false},
		{"/ip4/169.254.0.1/tcp/4001", true, false},
		{"/ip6/fe80::1/tcp/4001", true, false},
		{"/ip6/fd00::1/tcp/4001", true, false},
		{"/ip4/0.0.0.0/tcp/4001", true, false},
		{"/ip4/224.0.0.1/tcp/4001", true, false},
		{"/ip4/203.0.113.7/udp/4001/quic-v1", true, false},
		{"/ip4/203.0.113.7/tcp/4001/ws", true, false},
		{"/ip4/203.0.113.7", true, false},
		{"/ip4/203.0.113.7/tcp/4001/p2p/" + s, true, false},
		{"/ip4/203.0.113.7/tcp/4001/p2p/" + r, true, false},
		{"/unix/tmp/x.sock", true, false},
	} {
		_, err := parsePath(c.addr+tail, c.loopback)
		if c.ok != (err == nil) {
			t.Errorf("%s (loopback %v): %v", c.addr, c.loopback, err)
		}
		if !c.ok && !errors.Is(err, ErrRelayAddr) && !errors.Is(err, ErrNotRelayed) {
			t.Errorf("%s: %v", c.addr, err)
		}
	}
	// New checks a Path made by hand as ParsePath would.
	rid, sid := mustKeyID(t), mustKeyID(t)
	for _, a := range []string{
		"/dns4/relay.example/tcp/4001",
		"/ip4/10.0.0.5/tcp/4001",
		"/ip4/203.0.113.7/tcp/4001/p2p/" + rid.String() + "/p2p-circuit",
		"/ip4/203.0.113.7/tcp/4001/p2p/" + rid.String(),
	} {
		p := Path{Relay: peer.AddrInfo{ID: rid, Addrs: []ma.Multiaddr{ma.StringCast(a)}}, Store: sid}
		if _, err := New(t.TempDir(), p, []peer.AddrInfo{{ID: rid, Addrs: p.Relay.Addrs}}, nil); err == nil {
			t.Errorf("New took a relay at %s", a)
		}
	}
}

// FuzzParsePath (slice 1: every parser is fuzzed; the reviewer's fuzz):
// ParsePath never panics, and whatever it takes is at most one relay
// address, which the oracle (publicByOracle, written apart from
// relayAddrOK: fix check 3a, N6) calls public, a relay that is not the
// store, a path New's checks take, and a text that reads back the same.
func FuzzParsePath(f *testing.F) {
	r := "12D3KooWP4mZoad6AJ5EFrxZvqmfftFCU2GQHWuzyNgF1TdJ8Y2Z"
	s := "12D3KooWChKDhNU1JQ9EDDxv977DF8nnenYWu72Nhhnh6rwVTtyW"
	for _, seed := range []string{
		"/ip4/203.0.113.7/tcp/4001/p2p/" + r + "/p2p-circuit/p2p/" + s,
		"/ip4/203.0.113.7/tcp/4001/p2p/" + s,
		"/p2p/" + r + "/p2p-circuit/p2p/" + s,
		"/ip4/203.0.113.7/tcp/4001/p2p/" + r + "/p2p-circuit/p2p/" + s + "/p2p-circuit/p2p/" + r,
		"/ip4/203.0.113.7/tcp/4001/p2p/" + r + "/p2p-circuit",
		"/ip4/203.0.113.7/tcp/4001/p2p/" + r + "/p2p-circuit/p2p/" + r,
		"/dns4/a.example/tcp/1/p2p/" + r + "/p2p-circuit/p2p/" + s,
		"/ip6/::1/tcp/1/p2p/" + r + "/p2p/" + r + "/p2p-circuit/p2p/" + s,
		"/ip6/2001:db8::1/tcp/1/p2p/" + r + "/p2p-circuit/p2p/" + s,
		"/p2p-circuit/p2p/" + s,
		"", "/", "/p2p-circuit",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in string) {
		p, err := parsePath(in, false)
		if err != nil {
			return
		}
		if p.named() != nil {
			t.Fatalf("taken, and not named: %q", in)
		}
		if p.Relay.ID == p.Store || p.Relay.ID == "" || p.Store == "" || len(p.Relay.Addrs) > 1 {
			t.Fatalf("relay and store: %q", in)
		}
		if len(p.Relay.Addrs) == 1 && !oracleOn(p.Relay.Addrs[0]) {
			t.Fatalf("a relay address the oracle calls not public: %q", in)
		}
		if strings.Count(p.String(), "p2p-circuit") != 1 {
			t.Fatalf("text %q", p.String())
		}
		q, err := parsePath(p.String(), false)
		if err != nil || q.Store != p.Store || q.Relay.ID != p.Relay.ID || len(q.Relay.Addrs) != len(p.Relay.Addrs) || len(q.Relay.Addrs) == 1 && !q.Relay.Addrs[0].Equal(p.Relay.Addrs[0]) {
			t.Fatalf("%q reads back as %v %v", p.String(), q, err)
		}
	})
}

// issues is how many `issue` requests tr's sessions sent.
func issues(tr *trace) int {
	_, _, verbs := tr.sessions()
	n := 0
	for _, vs := range verbs {
		for _, v := range vs {
			if v == pagestore.VerbIssue {
				n++
			}
		}
	}
	return n
}

// TestRefusedCodeEnds (review 3a, M2; the reviewer's
// TestProbeRefusedCodeIsStuck and TestProbeStartTokenTakesDeadCode): a
// code the store refuses at `issue` (another device spent it first) ends
// the way at that step, said once: one `issue`, the state gone, the next
// step ErrNoToken, a new code taken. A code held past its own expiry
// (forty days on: codes live thirty) ends the way with nothing dialled,
// and StartToken refuses a code already past it. A second code while one
// is on its way is refused and the first kept.
func TestRefusedCodeEnds(t *testing.T) {
	w := newWorld(t)
	o := newOwner(t, w.s.h.ID())
	code := w.code(t)
	d2, err := New(t.TempDir(), w.s.path(t, w.r), w.r.list(), w.clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	if err := d2.StartToken(code, w.s.tk.Public().Bytes()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d2.TokenStep(tctx(t), o.A, 1, 2); err != nil {
		t.Fatal(err)
	}
	if err := w.d.StartToken(code, nil); err != nil {
		t.Fatal(err)
	}
	if err := w.d.StartToken(w.code(t), nil); !errors.Is(err, ErrTokenPending) {
		t.Fatalf("a second code: %v", err)
	}
	if st, _ := w.d.loadState(); st == nil || st.Code != code {
		t.Fatal("the first code was not kept")
	}
	toFetch(t, w.d, w.clk, o.A)
	next, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	w.clk.Set(next)
	// Refused at `issue`: kept, asked again after a spend's back-off, and
	// dropped at the issueRefusals'th (fix check 3a, N4).
	for i := 1; i <= issueRefusals; i++ {
		now := w.clk.Now()
		next, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2)
		if i < issueRefusals {
			if err == nil || errors.Is(err, ErrCodeRefused) || !errors.Is(err, pagestore.ErrRefused) {
				t.Fatalf("refusal %d: %v", i, err)
			}
			if d := next.Sub(now); d < time.Minute || d >= time.Minute+RetrySpread {
				t.Fatalf("refusal %d: asked again %s later", i, d)
			}
			if at, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2); err != nil || !at.Equal(next) {
				t.Fatalf("before the back-off ends: %v %v", at, err)
			}
			if n := issues(w.tr); n != i {
				t.Fatalf("%d issue requests after %d refusals", n, i)
			}
			w.clk.Set(next)
			continue
		}
		if !errors.Is(err, ErrCodeRefused) {
			t.Fatalf("refusal %d: %v", i, err)
		}
	}
	for i := 0; i < 4; i++ {
		if _, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2); !errors.Is(err, ErrNoToken) {
			t.Fatalf("after the refusals: %v", err)
		}
	}
	if n := issues(w.tr); n != issueRefusals {
		t.Fatalf("%d issue requests, want %d", n, issueRefusals)
	}
	if st, err := w.d.loadState(); st != nil || err != nil {
		t.Fatalf("the state outlived the refusal: %+v %v", st, err)
	}

	// Forty days on, with a code held: it is dropped, nothing dialled.
	late := w.code(t)
	exp, _ := pagestore.CodeExpiry(late)
	if err := w.d.StartToken(late, nil); err != nil {
		t.Fatalf("a new code after the refusal: %v", err)
	}
	before := len(w.tr.events())
	w.clk.Add(40 * 24 * time.Hour)
	if w.clk.Now().Unix() <= exp {
		t.Fatal("the code is not past its expiry")
	}
	if _, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("forty days on: %v", err)
	}
	if len(w.tr.events()) != before {
		t.Fatal("a code past its expiry was taken to the store")
	}
	if st, _ := w.d.loadState(); st != nil {
		t.Fatal("a code past its expiry kept")
	}
	// A code past its expiry is not taken at all; one at its last second
	// before is.
	if err := w.d.StartToken(late, nil); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("StartToken with a dead code: %v", err)
	}
	w.clk.Set(time.Unix(exp-1, 0))
	if err := w.d.StartToken(late, nil); err != nil {
		t.Fatalf("a code a second before its expiry: %v", err)
	}
}

// TestIssueBeforeCodeEnds (M2): a code that ends before the issue gap would
// is issued before its end.
func TestIssueBeforeCodeEnds(t *testing.T) {
	w := newWorld(t)
	o := newOwner(t, w.s.h.ID())
	code := w.code(t)
	exp, _ := pagestore.CodeExpiry(code)
	w.clk.Set(time.Unix(exp, 0).Add(-2 * time.Hour))
	if err := w.d.StartToken(code, nil); err != nil {
		t.Fatal(err)
	}
	toFetch(t, w.d, w.clk, o.A)
	issueAt, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if issueAt.Unix() >= exp || issueAt.Before(w.clk.Now()) {
		t.Fatalf("issue at %s, the code ends at %s", issueAt, time.Unix(exp, 0))
	}
	w.clk.Set(issueAt)
	if _, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2); err != nil {
		t.Fatalf("the issue: %v", err)
	}
}

// TestFailedStepsBackOff (M2): a fetch or an issue that fails for a reason
// that may pass (here, no route: the context is over) keeps the code and
// waits before the next try, longer after each failure; a step before that
// time dials nothing. A store whose clock is not the device's is not sent
// the code: the code is kept, and spent once the clocks agree.
func TestFailedStepsBackOff(t *testing.T) {
	w := newWorld(t)
	o := newOwner(t, w.s.h.ID())
	if err := w.d.StartToken(w.code(t), nil); err != nil {
		t.Fatal(err)
	}
	toFetch(t, w.d, w.clk, o.A)
	over, cancel := context.WithCancel(context.Background())
	cancel()
	lo := retryBase / 2
	for i := 0; i < 4; i++ {
		now := w.clk.Now()
		next, _, err := w.d.TokenStep(over, o.A, 1, 2)
		if err == nil {
			t.Fatal("a fetch with its context over worked")
		}
		if wait := next.Sub(now); wait < lo || wait >= 2*lo {
			t.Fatalf("failure %d: next try in %s, want [%s, %s)", i+1, wait, lo, 2*lo)
		}
		lo *= 2
		n := len(w.tr.events())
		w.clk.Set(next.Add(-time.Second))
		if at, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2); err != nil || !at.Equal(next) {
			t.Fatalf("before the try: %v %v", at, err)
		}
		if len(w.tr.events()) != n {
			t.Fatal("a step dialled before its back-off ended")
		}
		w.clk.Set(next)
	}
	if st, _ := w.d.loadState(); st == nil || st.Code == "" {
		t.Fatal("the code was not kept through the failures")
	}

	// The store's clock six minutes behind the device's, at `issue`.
	w2 := newWorld(t)
	dev := &clock{t: w2.clk.Now().Add(6 * time.Minute)}
	d, err := New(t.TempDir(), w2.d.path, w2.r.list(), dev.Now)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.StartToken(w2.code(t), w2.s.tk.Public().Bytes()); err != nil {
		t.Fatal(err)
	}
	next, _, err := d.TokenStep(tctx(t), o.A, 1, 2)
	if !errors.Is(err, pagestore.ErrStoreClock) {
		t.Fatalf("the store six minutes behind: %v", err)
	}
	if st, _ := d.loadState(); st == nil || st.Code == "" {
		t.Fatal("the code was dropped for the store's clock")
	}
	if !next.IsZero() {
		t.Fatalf("a clock miss names a next try: %v", next)
	}
	dev.Set(w2.clk.Now())
	if _, _, err := d.TokenStep(tctx(t), o.A, 1, 2); !errors.Is(err, ErrClockPaused) {
		t.Fatalf("paused, the clocks agree, no retry asked: %v", err)
	}
	if err := d.RetryClock(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.TokenStep(tctx(t), o.A, 1, 2); err != nil {
		t.Fatalf("the clocks agree, the same code, retry asked: %v", err)
	}
}

// TestIssueAskedAgain (slice 2b item 5, mutant M24): an issue whose first
// try fails on the way is asked again in the same step, each try a session
// of its own.
func TestIssueAskedAgain(t *testing.T) {
	w := newWorld(t)
	o := newOwner(t, w.s.h.ID())
	if err := w.d.StartToken(w.code(t), w.s.tk.Public().Bytes()); err != nil {
		t.Fatal(err)
	}
	var tokens atomic.Int32
	inner := w.d.trace
	w.d.trace = func(k Kind, h host.Host, verb string) {
		inner(k, h, verb)
		if k == KindToken && verb == "" && tokens.Add(1) == 1 {
			h.Close() // the first try's host is gone before it dials
		}
	}
	if _, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2); err != nil {
		t.Fatalf("the issue's second try: %v", err)
	}
	if st, _ := w.d.loadState(); st == nil || st.Token == nil {
		t.Fatal("no token")
	}
	if tokens.Load() != 2 {
		t.Fatalf("%d token sessions, want 2", tokens.Load())
	}
}

// TestIssueChecksKeyAgain (mutant M3): a key in the state other than the
// code's is caught at the issue, before any session, and ends the way.
func TestIssueChecksKeyAgain(t *testing.T) {
	w := newWorld(t)
	other := startStore(t, w.r, w.clk)
	if err := w.d.StartToken(w.code(t), w.s.tk.Public().Bytes()); err != nil {
		t.Fatal(err)
	}
	st, err := w.d.loadState()
	if err != nil {
		t.Fatal(err)
	}
	st.Key = other.tk.Public().Bytes()
	if err := w.d.saveState(st); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.d.TokenStep(tctx(t), newKey(t), 1, 2); !errors.Is(err, pagestore.ErrWrongKey) {
		t.Fatalf("another key in the state: %v", err)
	}
	if len(w.tr.events()) != 0 {
		t.Fatal("a session for a key the code does not name")
	}
	if st, _ := w.d.loadState(); st != nil {
		t.Fatal("the state outlived a wrong key")
	}
}

// TestSpendDrawnFromIssue (mutants M2, M53): the spend's delay is drawn
// from the issue, not the fetch (a device that issues three days late
// still waits at least SpendFloor), and the period is the spend's, not the
// issue's (an issue two hours before a period's end names the next).
func TestSpendDrawnFromIssue(t *testing.T) {
	w := newWorld(t)
	o := newOwner(t, w.s.h.ID())
	if err := w.d.StartToken(w.code(t), nil); err != nil {
		t.Fatal(err)
	}
	toFetch(t, w.d, w.clk, o.A)
	issueAt, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	w.clk.Set(issueAt.Add(72 * time.Hour))
	spendAt, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if d := spendAt.Sub(w.clk.Now()); d < SpendFloor || d >= SpendDelay {
		t.Fatalf("spend %s after a late issue", d)
	}

	crossed := false
	for i := 0; i < 6 && !crossed; i++ {
		w := newWorld(t)
		end := periodDeadline(pagestore.Period(w.clk.Now())).Add(boundaryGuard)
		w.clk.Set(end.Add(-2 * time.Hour))
		if err := w.d.StartToken(w.code(t), w.s.tk.Public().Bytes()); err != nil {
			t.Fatal(err)
		}
		spendAt, _, err := w.d.TokenStep(tctx(t), o.A, 1, 2)
		if err != nil {
			t.Fatal(err)
		}
		st, _ := w.d.loadState()
		if st.Period != pagestore.Period(spendAt) {
			t.Fatalf("period %d, the spend at %s is in %d", st.Period, spendAt, pagestore.Period(spendAt))
		}
		crossed = st.Period != pagestore.Period(w.clk.Now())
	}
	if !crossed {
		t.Fatal("no spend crossed the boundary: the period check saw nothing")
	}
}

// toSpend buys d a token with code from a contact's key and sets clk to
// the spend's time.
func toSpend(t *testing.T, w *world, d *Device, code string) {
	t.Helper()
	if err := d.StartToken(code, w.s.tk.Public().Bytes()); err != nil {
		t.Fatal(err)
	}
	spendAt, _, err := d.TokenStep(tctx(t), newKey(t), 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	w.clk.Set(spendAt)
}

// TestSpendOutcomes (mutants M22, M23, M28, F9): `full` keeps the token;
// `removed` drops it; a refused `open` whose `renew`, at the caller's
// counter, is stale is the page open; a refused `open` whose `renew` is
// refused too is not, and after spendTries such spends the token is
// dropped and said so.
func TestSpendOutcomes(t *testing.T) {
	// full: a store with room for one allocation, taken.
	clk := newClock()
	r := startRelay(t)
	s := startStoreWith(t, r, clk, func(c *pagestore.Config) { c.MaxDisk = pagestore.AllocBytes })
	d, err := New(t.TempDir(), s.path(t, r), r.list(), clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	w := &world{clk: clk, r: r, s: s, d: d, tr: traced(d)}
	buyAndSpend(t, d, clk, w.code(t), newOwner(t, s.h.ID()).A)
	toSpend(t, w, d, w.code(t))
	// full is not a refusal: spendTries of them keep the token.
	for i := 0; i < spendTries; i++ {
		next, done, err := d.TokenStep(tctx(t), newOwner(t, s.h.ID()).A, 1, 2)
		if done || err == nil || errors.Is(err, ErrTokenRefused) {
			t.Fatalf("a full store, spend %d: %v %v", i+1, done, err)
		}
		if st, _ := d.loadState(); st == nil || st.Token == nil || st.Refused != 0 {
			t.Fatalf("full, spend %d: the token dropped or counted as refused: %+v", i+1, st)
		}
		clk.Set(next)
	}

	// removed.
	w = newWorld(t)
	o := newOwner(t, w.s.h.ID())
	buyAndSpend(t, w.d, w.clk, w.code(t), o.A)
	as, _ := w.s.st.List()
	if err := w.s.st.Remove(as[0].ID); err != nil {
		t.Fatal(err)
	}
	toSpend(t, w, w.d, w.code(t))
	if _, done, err := w.d.TokenStep(tctx(t), o.A, 2, 3); done || !errors.Is(err, ErrPageRemoved) {
		t.Fatalf("removed: %v %v", done, err)
	}
	if st, _ := w.d.loadState(); st != nil {
		t.Fatal("removed kept the token")
	}

	// open already, renew stale at the caller's counter: done; renew at
	// the caller's counter, not one the package makes up (L7).
	w = newWorld(t)
	o = newOwner(t, w.s.h.ID())
	buyAndSpend(t, w.d, w.clk, w.code(t), o.A)
	toSpend(t, w, w.d, w.code(t))
	if _, done, err := w.d.TokenStep(tctx(t), o.A, 1, 1); !done || err != nil {
		t.Fatalf("open already, renew stale: %v %v", done, err)
	}
	toSpend(t, w, w.d, w.code(t))
	if _, done, err := w.d.TokenStep(tctx(t), o.A, 1, 7); !done || err != nil {
		t.Fatalf("open already, renew at 7: %v %v", done, err)
	}
	ws, err := w.d.OpenWrite(tctx(t))
	if err != nil {
		t.Fatal(err)
	}
	var we *pagestore.WriterError
	if err := ws.Renew(tctx(t), o.A, 7); !errors.As(err, &we) || we.Code != pagestore.CodeStale || we.Version != 7 {
		t.Fatalf("the store's counter after renew at 7: %v", err)
	}
	ws.Close()

	// refused, renew refused: kept, then dropped after spendTries.
	w = newWorld(t)
	toSpend(t, w, w.d, w.code(t))
	st, _ := w.d.loadState()
	st.Token[len(st.Token)-1] ^= 1
	if err := w.d.saveState(st); err != nil {
		t.Fatal(err)
	}
	a := newKey(t)
	for i := 1; i <= spendTries; i++ {
		next, done, err := w.d.TokenStep(tctx(t), a, 1, 2)
		if done {
			t.Fatal("a refused open and a refused renew taken as open")
		}
		if i < spendTries {
			if err == nil || errors.Is(err, ErrTokenRefused) {
				t.Fatalf("spend %d: %v", i, err)
			}
			w.clk.Set(next)
			continue
		}
		if !errors.Is(err, ErrTokenRefused) {
			t.Fatalf("spend %d: %v", i, err)
		}
	}
	if st, _ := w.d.loadState(); st != nil {
		t.Fatal("a token refused again and again was kept")
	}
	if as, _ := w.s.st.List(); len(as) != 0 {
		t.Fatal("an allocation from a bad token")
	}
}

// TestSpendRetries (review 3a, L2; mutant M26): a failed spend is tried
// again a minute to RetrySpread later, spread, and never at or past the
// period's deadline (its end less the guard); a spend found at or past the
// deadline (a device that woke late) is dropped with nothing dialled.
func TestSpendRetries(t *testing.T) {
	w := newWorld(t)
	toSpend(t, w, w.d, w.code(t))
	over, cancel := context.WithCancel(context.Background())
	cancel()
	st, _ := w.d.loadState()
	deadline := periodDeadline(st.Period)
	seen := map[int64]bool{}
	for i := 0; i < 8; i++ {
		now := w.clk.Now()
		next, done, err := w.d.TokenStep(over, newKey(t), 1, 2)
		if done || err == nil {
			t.Fatalf("a spend with its context over: %v %v", done, err)
		}
		if d := next.Sub(now); d < time.Minute || d >= time.Minute+RetrySpread || !next.Before(deadline) {
			t.Fatalf("retry %s later (deadline %s)", d, deadline.Sub(now))
		}
		seen[next.Sub(now).Milliseconds()] = true
		w.clk.Set(next)
	}
	if len(seen) < 6 {
		t.Fatalf("retries not spread: %v", seen)
	}
	// Near the deadline every retry is before it.
	for i := 0; i < 50; i++ {
		now := deadline.Add(-10 * time.Minute)
		at, ok, err := drawRetry(now, deadline)
		if err != nil || !ok || at.Before(now.Add(time.Minute)) || !at.Before(deadline) {
			t.Fatalf("near the deadline: %s %v %v", deadline.Sub(at), ok, err)
		}
	}
	if _, ok, _ := drawRetry(deadline.Add(-time.Minute), deadline); ok {
		t.Fatal("a retry with a minute left")
	}
	// Woken inside the guard before the period's end.
	n := len(w.tr.events())
	w.clk.Set(deadline.Add(time.Minute))
	if _, _, err := w.d.TokenStep(tctx(t), newKey(t), 1, 2); !errors.Is(err, ErrTokenLapsed) {
		t.Fatalf("a spend inside the guard: %v", err)
	}
	if len(w.tr.events()) != n {
		t.Fatal("dialled inside the guard")
	}
	if st, _ := w.d.loadState(); st != nil {
		t.Fatal("a lapsed token kept")
	}
}

// TestSpendFloor (review 3a, L4): no spend follows its issue within
// SpendFloor.
func TestSpendFloor(t *testing.T) {
	now := newClock().Now()
	for i := 0; i < 3000; i++ {
		at, err := drawSpend(now)
		if err != nil {
			t.Fatal(err)
		}
		if d := at.Sub(now); d < SpendFloor || d >= SpendDelay {
			t.Fatalf("delay %s", d)
		}
	}
	if SpendFloor < 30*time.Minute {
		t.Fatalf("SpendFloor %s", SpendFloor)
	}
}

// TestStateFile (review 3a, M2 and L3; the reviewer's TestProbeStateFile):
// a state file that is damaged, of another store, open to others or a
// link is refused by both StartToken and TokenStep, and CancelToken
// clears it; a temporary file a crash left is swept by New; the directory
// is made 0700 whatever it was.
func TestStateFile(t *testing.T) {
	w := newWorld(t)
	other := mustKeyID(t)
	for name, bad := range map[string]func(p string){
		"damaged": func(p string) { _ = os.WriteFile(p, []byte("{"), 0o600) },
		"another store": func(p string) {
			b, _ := json.Marshal(tokenState{Store: other.String(), Code: "x"})
			_ = os.WriteFile(p, b, 0o600)
		},
		"0644": func(p string) {
			b, _ := json.Marshal(tokenState{Store: w.d.path.Store.String(), Code: "x"})
			_ = os.WriteFile(p, b, 0o600)
			_ = os.Chmod(p, 0o644)
		},
		"a link": func(p string) {
			b, _ := json.Marshal(tokenState{Store: w.d.path.Store.String(), Code: "x"})
			_ = os.WriteFile(p+".target", b, 0o600)
			_ = os.Symlink(p+".target", p)
		},
	} {
		bad(w.d.statePath())
		_, _, stepErr := w.d.TokenStep(tctx(t), newKey(t), 1, 2)
		startErr := w.d.StartToken(w.code(t), nil)
		for _, err := range []error{stepErr, startErr} {
			if !errors.Is(err, ErrStateDamaged) && !errors.Is(err, ErrStateNotOwned) {
				t.Errorf("%s: %v", name, err)
			}
		}
		if err := w.d.CancelToken(); err != nil {
			t.Fatalf("%s: cancel: %v", name, err)
		}
		if err := w.d.StartToken(w.code(t), nil); err != nil {
			t.Fatalf("%s: after cancel: %v", name, err)
		}
		if err := w.d.CancelToken(); err != nil {
			t.Fatal(err)
		}
		os.Remove(w.d.statePath() + ".target")
	}

	// A crash's temporary files: this store's are swept, another's kept.
	mine := filepath.Join(w.d.dir, w.d.tempPrefix()+"123456")
	theirs := filepath.Join(w.d.dir, ".token-"+other.String()+"-123456")
	for _, p := range []string{mine, theirs} {
		if err := os.WriteFile(p, []byte(`{"code":"CS2-LEFTOVER"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := New(w.d.dir, w.d.path, w.r.list(), w.clk.Now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mine); !os.IsNotExist(err) {
		t.Fatal("a stale temporary state file outlived New")
	}
	if _, err := os.Stat(theirs); err != nil {
		t.Fatal("another store's temporary file was swept")
	}

	// The directory.
	dir := filepath.Join(t.TempDir(), "d")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := New(dir, w.d.path, w.r.list(), nil); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("directory %v", fi.Mode().Perm())
	}
}

// TestStateLock (review 3a, L3): two Devices on one directory take turns:
// while one holds the store's token lock, the other is ErrTokenBusy at
// once, and takes it after.
func TestStateLock(t *testing.T) {
	w := newWorld(t)
	d2, err := New(w.d.dir, w.d.path, w.r.list(), w.clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := w.d.lock()
	if err != nil {
		t.Fatal(err)
	}
	// New sweeps under the lock; one held elsewhere leaves the sweep to
	// that holder, and New works.
	if _, err := New(w.d.dir, w.d.path, w.r.list(), w.clk.Now); err != nil {
		t.Fatalf("New under another's lock: %v", err)
	}
	if err := d2.StartToken(w.code(t), nil); !errors.Is(err, ErrTokenBusy) {
		t.Fatalf("StartToken under another's lock: %v", err)
	}
	if _, _, err := d2.TokenStep(tctx(t), newKey(t), 1, 2); !errors.Is(err, ErrTokenBusy) {
		t.Fatalf("TokenStep under another's lock: %v", err)
	}
	if err := d2.CancelToken(); !errors.Is(err, ErrTokenBusy) {
		t.Fatalf("CancelToken under another's lock: %v", err)
	}
	unlock()
	if err := d2.StartToken(w.code(t), nil); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(filepath.Join(w.d.dir, "token.lock")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("lock file %v %v", fi, err)
	}
}

// TestStorePeerstoreForgets (review 3a, L5; the reviewer's
// TestProbeStorePeerstoreGrows): the store's peerstore forgets a session's
// key when the session ends, and Held lists what it holds.
func TestStorePeerstoreForgets(t *testing.T) {
	w := newWorld(t)
	w.d.trace = nil
	rd, err := w.d.SocialScreenOpened(tctx(t))
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); !slices.Contains(w.s.st.Held(), "peer:"+rd.ID().String()); {
		if time.Now().After(deadline) {
			t.Fatalf("Held does not list an open session %s: %v", rd.ID(), w.s.st.Held())
		}
		time.Sleep(50 * time.Millisecond)
	}
	rd.Close()
	for i := 0; i < 30; i++ {
		rd, err := w.d.SocialScreenOpened(tctx(t))
		if err != nil {
			t.Fatal(err)
		}
		rd.Close()
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		var held []string
		for _, k := range w.s.st.Held() {
			if strings.HasPrefix(k, "peer:") {
				held = append(held, k)
			}
		}
		n := len(w.s.h.Peerstore().PeersWithKeys())
		if n <= 2 && slices.Equal(held, []string{"peer:" + w.r.h.ID().String()}) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after 31 closed sessions the store's peerstore holds %d keys; Held lists %v", n, held)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// counting is a relay's host as its relay service sees it: every hop
// stream from one peer is counted.
type counting struct {
	host.Host
	from atomic.Value // peer.ID
	n    atomic.Int32
}

func (c *counting) SetStreamHandler(pid protocol.ID, handler network.StreamHandler) {
	if pid == proto.ProtoIDv2Hop {
		inner := handler
		handler = func(s network.Stream) {
			if p, _ := c.from.Load().(peer.ID); p == s.Conn().RemotePeer() {
				c.n.Add(1)
			}
			inner(s)
		}
	}
	c.Host.SetStreamHandler(pid, handler)
}

// TestReservationKept (review 3a, L1; the reviewer's
// TestProbeReservationAfterDrop, and mutant F7): KeepReservation renews
// before the relay's reservation ends, and reserves again at once when the
// store's connection to its relay drops, so a session reaches the store
// seconds later.
func TestReservationKept(t *testing.T) {
	cnt := &counting{}
	rc := relayv2.DefaultResources()
	rc.Limit = nil
	rc.ReservationTTL = 3 * time.Second
	r := startRelayWith(t, func(h host.Host) host.Host { cnt.Host = h; return cnt }, relayv2.WithResources(rc))
	clk := newClock()
	s := startStore(t, r, clk)
	cnt.from.Store(s.h.ID())
	first := cnt.n.Load()
	time.Sleep(4 * time.Second)
	if got := cnt.n.Load() - first; got < 2 {
		t.Fatalf("%d renewals in 4 s of a 3 s reservation", got)
	}

	w := newWorld(t)
	w.d.trace = nil
	w.s.h.Network().ClosePeer(w.r.h.ID())
	time.Sleep(3 * time.Second)
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rd, err := w.d.SocialScreenOpened(c)
	if err != nil {
		t.Fatalf("3 s after the store's connection to its relay dropped: %v", err)
	}
	rd.Close()
}

// TestListenOnlyThroughGuard: every host a test in this package listens
// with takes its addresses from listenAt, so the guard TestMain sets sees
// each before the socket exists.
func TestListenOnlyThroughGuard(t *testing.T) {
	files, err := filepath.Glob("*_test.go")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	const testHostNew = "h, err := libp2p." + "New(append([]libp2p.Option{libp2p.ListenAddrStrings(listenAt(t)...), "
	hostNews := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			l := strings.TrimSpace(line)
			if strings.HasPrefix(l, "//") || strings.Contains(l, "strings.Contains(l, ") {
				continue
			}
			bad := strings.Contains(l, "ListenAddrStrings(") && !strings.Contains(l, "ListenAddrStrings(listenAt(t)...)") ||
				strings.Contains(l, "NewHost(") && !strings.Contains(l, "listenAt(t)") ||
				strings.Contains(l, "NewRelayedHost(") && !strings.Contains(l, "listenAt(t)") ||
				strings.Contains(l, "ListenAddrs(") || strings.Contains(l, ".Listen(") ||
				strings.Contains(l, "ListenTCP(") || strings.Contains(l, "ListenUDP(") || strings.Contains(l, "ListenPacket(")
			// libp2p.New listens on every interface when given no listen
			// option (fix check 3a, Info 4): testHost is its one caller.
			if strings.Contains(l, "libp2p.New(") {
				if f == "helpers_test.go" && strings.HasPrefix(l, testHostNew) {
					hostNews++
				} else {
					bad = true
				}
			}
			if bad {
				t.Errorf("%s:%d listens past the guard: %s", f, i+1, l)
			}
		}
	}
	if hostNews != 1 {
		t.Errorf("testHost's libp2p.New found %d times, want 1", hostNews)
	}
	if listenGuard == nil || listenGuard([]string{"/ip4/0.0.0.0/tcp/0"}) == nil || listenGuard([]string{"/ip4/127.0.0.1/tcp/0"}) != nil {
		t.Fatal("the guard is not the loopback guard")
	}
}

// TestDrawnTimes (mutant F8, and L4): over many draws the fetch is never
// within FetchGap of the code, nor the issue within IssueGap of the fetch,
// and both spread over their span; an issue for a code that ends first is
// before its end.
func TestDrawnTimes(t *testing.T) {
	now := newClock().Now()
	far := now.Add(30 * 24 * time.Hour).Unix()
	var fLo, fHi, iLo, iHi time.Duration = time.Hour * 99, 0, time.Hour * 99, 0
	for i := 0; i < 2000; i++ {
		f, err := fetchTime(now, far)
		if err != nil {
			t.Fatal(err)
		}
		is, err := issueTime(now, far)
		if err != nil {
			t.Fatal(err)
		}
		fd, id := f.Sub(now), is.Sub(now)
		if fd < FetchGap || fd >= FetchGap+FetchSpread || id < IssueGap || id >= IssueGap+IssueSpread {
			t.Fatalf("fetch %s, issue %s", fd, id)
		}
		fLo, fHi, iLo, iHi = min(fLo, fd), max(fHi, fd), min(iLo, id), max(iHi, id)
	}
	if fLo > FetchGap+5*time.Minute || fHi < FetchGap+FetchSpread-5*time.Minute || iLo > IssueGap+15*time.Minute || iHi < IssueGap+IssueSpread-15*time.Minute {
		t.Fatalf("fetch %s to %s, issue %s to %s", fLo, fHi, iLo, iHi)
	}
	soon := now.Add(time.Hour).Unix()
	for i := 0; i < 100; i++ {
		is, _ := issueTime(now, soon)
		if is.Unix() >= soon || is.Before(now) {
			t.Fatalf("issue at %s for a code that ends in an hour", is.Sub(now))
		}
	}
}

// TestStepsCloseSessions (mutants M4, F4, F5, M56): every session the
// token's way opens, the key's, the issue's and the spend's, is closed
// when its step returns.
func TestStepsCloseSessions(t *testing.T) {
	w := newWorld(t)
	buyAndSpend(t, w.d, w.clk, w.code(t), newOwner(t, w.s.h.ID()).A)
	w.tr.mu.Lock()
	defer w.tr.mu.Unlock()
	if len(w.tr.host) != 3 {
		t.Fatalf("%d sessions, want 3", len(w.tr.host))
	}
	for id, h := range w.tr.host {
		if n := len(h.Network().Conns()); n != 0 {
			t.Errorf("session %s left open with %d connections", id, n)
		}
	}
}

// TestLimitedRelay (mutant F2b; the reviewer's TestProbeLimitedRelay): a
// session opens, and answers, through a relay with the stock limits, whose
// circuits are limited connections.
func TestLimitedRelay(t *testing.T) {
	clk := newClock()
	r := startRelayWith(t, nil)
	s := startStore(t, r, clk)
	d, err := New(t.TempDir(), s.path(t, r), r.list(), clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	rd, err := d.SocialScreenOpened(tctx(t))
	if err != nil {
		t.Fatalf("through a relay with the stock limits: %v", err)
	}
	defer rd.Close()
	if _, err := rd.Heads(tctx(t), "all", 1<<20); err != nil {
		t.Fatal(err)
	}
}

// TestPeriodDeadline (L2): a token is spent no later than boundaryGuard
// before its period ends, so a store whose clock is up to TokenSkew ahead
// still counts it in its period.
func TestPeriodDeadline(t *testing.T) {
	p := pagestore.Period(newClock().Now())
	end := time.Unix((int64(p)+1)*pagestore.TokenPeriod, 0)
	if got := periodDeadline(p); !got.Equal(end.Add(-boundaryGuard)) || boundaryGuard < pagestore.TokenSkew {
		t.Fatalf("deadline %s before the period's end, guard %s", end.Sub(got), boundaryGuard)
	}
	if _, ok, _ := drawRetry(end.Add(-boundaryGuard), end.Add(-boundaryGuard)); ok {
		t.Fatal("a retry drawn at the deadline")
	}
}

// TestStateNotAFile (L3): a directory where the state file goes is
// refused as not the device's, not read; and New makes a missing parent
// 0700 too.
func TestStateNotAFile(t *testing.T) {
	w := newWorld(t)
	if err := os.Mkdir(w.d.statePath(), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := w.d.loadState(); !errors.Is(err, ErrStateNotOwned) {
		t.Fatalf("a directory as the state: %v", err)
	}
	dir := filepath.Join(t.TempDir(), "a", "b")
	if _, err := New(dir, w.d.path, w.r.list(), nil); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{dir, filepath.Dir(dir)} {
		if fi, err := os.Stat(d); err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("%s: %v %v", d, fi.Mode(), err)
		}
	}
}
