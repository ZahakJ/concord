package main

// The relay's abuse controls (docs/CALL-RELAY.md, slice 2): rooms, the
// credential's life, the caps per client address, the PROXY header, the
// connection timeouts and the budget of answers to clients that have not
// authenticated.

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/stun/v3"

	"github.com/ZahakJ/concord/internal/relayprobe"
)

// proved marks a relay as having passed its self-check.
func proved(ts *turnServer) *turnServer {
	ts.healthy.Store(true)
	return ts
}

// proxyV2 builds the PROXY header the edge sends for a TCP connection from
// src to dst.
func proxyV2(src, dst *net.TCPAddr) []byte {
	var b bytes.Buffer
	b.Write(proxySig)
	b.WriteByte(0x21)
	if s4, d4 := src.IP.To4(), dst.IP.To4(); s4 != nil && d4 != nil {
		b.WriteByte(0x11)
		_ = binary.Write(&b, binary.BigEndian, uint16(12))
		b.Write(s4)
		b.Write(d4)
	} else {
		b.WriteByte(0x21)
		_ = binary.Write(&b, binary.BigEndian, uint16(36))
		b.Write(src.IP.To16())
		b.Write(dst.IP.To16())
	}
	_ = binary.Write(&b, binary.BigEndian, uint16(src.Port))
	_ = binary.Write(&b, binary.BigEndian, uint16(dst.Port))
	return b.Bytes()
}

// edgeHeader is the edge's header for a client at ip, from a port of its own
// each time, as a client's connections have.
func edgeHeader(ip string) []byte {
	return edgeHeaderPort(ip, int(50000+edgePort.Add(1)%10000))
}

var edgePort atomic.Int32

func edgeHeaderPort(ip string, port int) []byte {
	return proxyV2(&net.TCPAddr{IP: net.ParseIP(ip), Port: port}, &net.TCPAddr{IP: net.IPv4(10, 0, 0, 1), Port: 3478})
}

// waitFor polls cond for up to five seconds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func liveAllocs(r *relayRig) int { n, _, _ := r.ts.sw.Stats(); return n }

// A credential for one room cannot open a permission into another: the room is
// the allocation's, fixed when it was made, whatever the client presents later.
func TestRoomCredentialCannotOpenIntoAnotherRoom(t *testing.T) {
	r := newRelayRig(t, true)
	one, two := randomRoom(), randomRoom()
	a, a2 := r.dial(t, one), r.dial(t, one)
	b := r.dial(t, two)
	if err := a.Client.CreatePermission(b.Relay.LocalAddr()); err == nil {
		t.Fatal("room one opened a permission into room two")
	}
	if err := b.Client.CreatePermission(a.Relay.LocalAddr()); err == nil {
		t.Fatal("room two opened a permission into room one")
	}
	pair(t, a, a2)
	// Nor does a packet cross, permission or not.
	_, _ = b.Relay.WriteTo([]byte("across"), a.Relay.LocalAddr())
	if got := heard(a, 300*time.Millisecond); len(got) != 0 {
		t.Fatalf("a packet crossed between rooms: %q", got)
	}
}

// A room holds four allocations: the two ends and an ICE restart's overlap.
// The fifth is refused, from whichever address it comes, and a place freed is
// a place again.
func TestFifthAllocationInARoomIsRefused(t *testing.T) {
	r := newRelayRig(t, true)
	room := randomRoom()
	var ends []*relayprobe.End
	for i := 1; i <= turnRoomAllocs; i++ {
		e, err := r.try(room, "127.0.1."+string(rune('0'+i)))
		if err != nil {
			t.Fatalf("allocation %d of the room: %v", i, err)
		}
		t.Cleanup(e.Close)
		ends = append(ends, e)
	}
	if e, err := r.try(room, "127.0.1.9"); err == nil {
		e.Close()
		t.Fatal("a fifth allocation in one room was granted")
	}
	before := liveAllocs(r)
	ends[0].Close()
	waitFor(t, "the closed allocation to go", func() bool { return liveAllocs(r) < before })
	e, err := r.try(room, "127.0.1.9")
	if err != nil {
		t.Fatalf("a freed place in the room was not given again: %v", err)
	}
	e.Close()
}

// One client address holds at most turnAllocsPerAddr allocations, across rooms; another
// address is not held back by it.
func TestAllocationsPerClientAddress(t *testing.T) {
	r := newRelayRig(t, true)
	for i := 0; i < turnAllocsPerAddr; i++ {
		e, err := r.try("", "127.0.2.1")
		if err != nil {
			t.Fatalf("allocation %d from one address: %v", i+1, err)
		}
		t.Cleanup(e.Close)
	}
	if e, err := r.try("", "127.0.2.1"); err == nil {
		e.Close()
		t.Fatal("an allocation past the cap from one address was granted")
	}
	e, err := r.try("", "127.0.2.2")
	if err != nil {
		t.Fatalf("another address was refused: %v", err)
	}
	e.Close()
}

// bindingConn opens a TCP connection from the loopback address from, writes
// pre, and asks one Binding request: the server reads, so it registers the
// connection. It returns the connection and whether the Binding was answered.
func bindingConn(t *testing.T, r *relayRig, from string, pre []byte) (net.Conn, bool) {
	t.Helper()
	d := net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP(from)}}
	c, err := d.Dial("tcp", r.addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, askBinding(c, pre)
}

func askBinding(c net.Conn, pre []byte) bool {
	m := stun.MustBuild(stun.TransactionID, stun.BindingRequest)
	_, _ = c.Write(append(append([]byte(nil), pre...), m.Raw...))
	return readSTUN(c, time.Second) == nil
}

// readSTUN reads one STUN message from a TCP stream.
func readSTUN(c net.Conn, wait time.Duration) error {
	_ = c.SetReadDeadline(time.Now().Add(wait))
	h := make([]byte, 20)
	if _, err := io.ReadFull(c, h); err != nil {
		return err
	}
	_, err := io.ReadFull(c, make([]byte, binary.BigEndian.Uint16(h[2:4])))
	return err
}

// One connection past turnConnsPerAddr from one address is refused while another address
// connects.
func TestConnectionPastTheAddressCapIsRefused(t *testing.T) {
	r := newRelayRig(t, true)
	for i := 0; i < turnConnsPerAddr; i++ {
		if _, ok := bindingConn(t, r, "127.0.3.1", nil); !ok {
			t.Fatalf("connection %d from one address was refused", i+1)
		}
	}
	if _, ok := bindingConn(t, r, "127.0.3.1", nil); ok {
		t.Fatal("a connection past the cap from one address was served")
	}
	if n := r.ts.conns.count("127.0.3.1"); n != turnConnsPerAddr {
		t.Fatalf("%d connections registered for the address, want %d", n, turnConnsPerAddr)
	}
	e, err := r.try("", "127.0.3.2")
	if err != nil {
		t.Fatalf("another address could not connect: %v", err)
	}
	e.Close()
}

// Off the edge a PROXY header is not read: a client cannot name its own
// address, so a header it sends is the start of a malformed TURN stream and
// moves no limit.
func TestForgedProxyHeaderIsIgnoredOffTheEdge(t *testing.T) {
	r := newRelayRig(t, true)
	user, pass, _ := r.ts.credentials(randomRoom())
	if e, err := r.tryCred(user, pass, "127.0.4.1", edgeHeader("203.0.113.9")); err == nil {
		e.Close()
		t.Fatal("a connection that opened with a forged PROXY header allocated")
	}
	if n := r.ts.conns.count("203.0.113.9"); n != 0 {
		t.Fatalf("the forged address holds %d connections", n)
	}
}

// Behind the edge the header names the client, and every per-address limit
// goes by it. A connection that comes without one (anything but the edge and
// the node itself) is refused, and a second header after the edge's, the
// client's own, is not read as one.
func TestProxyHeaderFromTheEdge(t *testing.T) {
	r := newRig(t, rigOpts{advertise: true, trustProxy: true, self: func(net.IP) bool { return false }, noCheck: true})
	user, pass, _ := r.ts.credentials(randomRoom())
	if e, err := r.tryCred(user, pass, "127.0.5.1", nil); err == nil {
		e.Close()
		t.Fatal("a connection with no PROXY header was served behind the edge")
	}
	e, err := r.tryCred(user, pass, "127.0.5.1", edgeHeader("198.51.100.7"))
	if err != nil {
		t.Fatalf("a connection through the edge was refused: %v", err)
	}
	if n := r.ts.conns.count("198.51.100.7"); n != 1 {
		t.Fatalf("the client's address holds %d connections, want 1", n)
	}
	e.Close()

	// All from one socket peer, the edge: the cap for one client, the next
	// refused, another client served.
	for i := 0; i < turnConnsPerAddr; i++ {
		if _, ok := bindingConn(t, r, "127.0.5.1", edgeHeader("198.51.100.8")); !ok {
			t.Fatalf("connection %d for one client was refused", i+1)
		}
	}
	if _, ok := bindingConn(t, r, "127.0.5.1", edgeHeader("198.51.100.8")); ok {
		t.Fatal("a connection past the cap for one client was served")
	}
	if _, ok := bindingConn(t, r, "127.0.5.1", edgeHeader("198.51.100.9")); !ok {
		t.Fatal("another client behind the same edge was refused")
	}
	// An IPv6 client is limited by its /64.
	if _, ok := bindingConn(t, r, "127.0.5.1", edgeHeader("2001:db8:1:2::5")); !ok {
		t.Fatal("an IPv6 client was refused")
	}
	if n := r.ts.conns.count("2001:db8:1:2::/64"); n != 1 {
		t.Fatalf("the IPv6 client's /64 holds %d connections, want 1", n)
	}

	// Two live connections may not claim one client address and port: pion
	// would take the second for the first's allocation.
	if _, ok := bindingConn(t, r, "127.0.5.1", edgeHeaderPort("198.51.100.11", 40001)); !ok {
		t.Fatal("a client was refused")
	}
	if _, ok := bindingConn(t, r, "127.0.5.1", edgeHeaderPort("198.51.100.11", 40001)); ok {
		t.Fatal("a second connection claiming the same address and port was served")
	}

	// The client's own header after the edge's.
	user2, pass2, _ := r.ts.credentials(randomRoom())
	pre := append(edgeHeader("198.51.100.10"), edgeHeader("203.0.113.66")...)
	if e, err := r.tryCred(user2, pass2, "127.0.5.1", pre); err == nil {
		e.Close()
		t.Fatal("a connection with a second, forged header allocated")
	}
	if n := r.ts.conns.count("203.0.113.66"); n != 0 {
		t.Fatal("the forged inner header was read")
	}
}

// The header parser takes anything without panicking, reads no more than the
// header says, and gives an address only for a well-formed PROXY of TCP.
func FuzzProxyHeader(f *testing.F) {
	f.Add(edgeHeader("198.51.100.7"), []byte("rest"))
	f.Add(edgeHeader("2001:db8::1"), []byte{})
	f.Add(append(append([]byte(nil), proxySig...), 0x20, 0x00, 0x00, 0x00), []byte("x"))
	f.Add(append(append([]byte(nil), proxySig...), 0x21, 0x11, 0xff, 0xff), []byte{})
	f.Add(append(append([]byte(nil), proxySig...), 0x21, 0x12, 0x00, 0x0c), make([]byte, 12))
	f.Add([]byte("PROXY TCP4 1.2.3.4 5.6.7.8 1 2\r\n"), []byte{})
	f.Fuzz(func(t *testing.T, in, tail []byte) {
		if len(in) < proxyHeaderLen {
			return
		}
		fixed := in[:proxyHeaderLen]
		rd := bytes.NewReader(append(append([]byte(nil), in[proxyHeaderLen:]...), tail...))
		h, err := readProxyBody(fixed, rd)
		consumed := len(in) - proxyHeaderLen + len(tail) - rd.Len()
		if err == nil {
			if want := int(binary.BigEndian.Uint16(fixed[14:16])); consumed != want {
				t.Fatalf("consumed %d bytes of a header that declared %d", consumed, want)
			}
			if h.src != nil && fixed[12] != 0x21 {
				t.Fatalf("an address from a header with command %#x", fixed[12])
			}
		} else if consumed > proxyMaxBody {
			t.Fatalf("read %d bytes past the fixed part of a bad header", consumed)
		}
	})
}

// A connection that never authenticates is cut; so is one nothing crosses.
func TestConnectionTimeouts(t *testing.T) {
	r := newRig(t, rigOpts{advertise: true, times: connTimes{auth: 300 * time.Millisecond, idle: 600 * time.Millisecond, write: 5 * time.Second}})

	// Silent from the start, and chatty without ever authenticating.
	c, _ := bindingConn(t, r, "127.0.6.1", nil)
	start := time.Now()
	if err := readSTUN(c, 3*time.Second); err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("an unauthenticated connection was not cut (%v after %s)", err, time.Since(start))
	}

	// Authenticated, allocated, then idle.
	e, err := r.try("", "127.0.6.2")
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if liveAllocs(r) == 0 {
		t.Fatal("no allocation")
	}
	waitFor(t, "an idle connection to be cut and its allocation to go", func() bool { return liveAllocs(r) == 0 })
}

// A client that never reads cannot hold the node's memory: a write it does not
// take is given up and the connection cut, and the switch holds at most its
// queue for that allocation meanwhile (internal/mediarelay).
func TestClientThatNeverReadsIsCut(t *testing.T) {
	ts := &turnServer{connTimes: connTimes{auth: time.Minute, idle: time.Minute, write: 200 * time.Millisecond}}
	server, client := net.Pipe()
	defer client.Close()
	rc := ts.conns.wrap(server, ts)
	rc.authed.Store(true)
	start := time.Now()
	if _, err := rc.Write(make([]byte, 100)); err == nil {
		t.Fatal("a write nobody read succeeded")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("the stalled write took %s to give up", d)
	}
	if _, err := rc.Write([]byte("x")); err == nil {
		t.Fatal("the connection was not cut")
	}
}

// Answers to a client that has not authenticated come out of a budget per
// address: twenty, then two a second. Over it the connection is cut, and the
// next connection from that address is answered only as the budget refills.
func TestUnauthenticatedAnswerBudget(t *testing.T) {
	r := newRelayRig(t, true)
	c, _ := bindingConn(t, r, "127.0.7.1", nil) // one answer spent
	m := stun.MustBuild(stun.TransactionID, stun.BindingRequest)
	var flood []byte
	for i := 0; i < 2*int(turnAnswerBurst); i++ {
		flood = append(flood, m.Raw...)
	}
	_, _ = c.Write(flood)
	got := 1
	for readSTUN(c, time.Second) == nil {
		got++
	}
	if got < int(turnAnswerBurst)-1 || got > int(turnAnswerBurst)+2 {
		t.Fatalf("%d answers to %d unauthenticated requests, want about %d", got, 2*int(turnAnswerBurst)+1, int(turnAnswerBurst))
	}
	if _, ok := bindingConn(t, r, "127.0.7.2", nil); !ok {
		t.Fatal("another address was refused an answer")
	}
	// An authenticated client from the flooded address is not held to it.
	time.Sleep(600 * time.Millisecond) // one answer back, for the 401 that starts every allocation
	if e, err := r.try("", "127.0.7.1"); err != nil {
		t.Fatalf("a client that authenticates was refused after the flood: %v", err)
	} else {
		e.Close()
	}
}

// fakeClock is a clock a test moves forward.
type fakeClock struct {
	base time.Time
	off  atomic.Int64
}

func (c *fakeClock) now() time.Time      { return c.base.Add(time.Duration(c.off.Load())) }
func (c *fakeClock) set(d time.Duration) { c.off.Store(int64(d)) }
func newClock() *fakeClock               { return &fakeClock{base: time.Now()} }

// A credential begins within five minutes or not at all; a call that began
// in time keeps its relay past the hour that used to end it, up to twelve.
func TestCredentialBeginsWithinFiveMinutesAndLastsTheCall(t *testing.T) {
	clk := newClock()
	r := newRig(t, rigOpts{advertise: true, now: clk.now})
	room := randomRoom()
	user, pass, ttl := r.ts.credentials(room)
	if ttl != 300 {
		t.Fatalf("ttl %d, want 300", ttl)
	}

	// First used after five minutes: refused.
	late, latePass, _ := r.ts.credentials(randomRoom())
	clk.set(5*time.Minute + time.Second)
	if e, err := r.tryCred(late, latePass, "127.0.8.1", nil); err == nil {
		e.Close()
		t.Fatal("a credential first used after five minutes allocated")
	}

	// Used in time.
	clk.set(time.Minute)
	a, err := r.tryCred(user, pass, "127.0.8.2", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := r.tryCred(user, pass, "127.0.8.3", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	pair(t, a, b)

	carries := func(when string) {
		t.Helper()
		_, _ = a.Relay.WriteTo([]byte(when), b.Relay.LocalAddr())
		if got := heard(b, 500*time.Millisecond); len(got) != 1 || got[0] != when {
			t.Fatalf("%s: the call's packet did not arrive (%q)", when, got)
		}
	}
	for _, at := range []time.Duration{6 * time.Minute, 61 * time.Minute, 11 * time.Hour} {
		clk.set(at)
		// A permission refresh authenticates again with the call's credential.
		if err := a.Client.CreatePermission(b.Relay.LocalAddr()); err != nil {
			t.Fatalf("at %s a call that began in time could not refresh: %v", at, err)
		}
		carries(at.String())
		// The same credential cannot begin anything new: a replay is refused.
		if e, err := r.tryCred(user, pass, "127.0.8.4", nil); err == nil {
			e.Close()
			t.Fatalf("at %s the call's credential began a new allocation", at)
		}
	}
	clk.set(12*time.Hour + time.Minute)
	if err := a.Client.CreatePermission(b.Relay.LocalAddr()); err == nil {
		t.Fatal("a credential refreshed past its twelve-hour ceiling")
	}
}

// A credential is the username the relay minted and nothing else: a room
// swapped in, an expiry moved, the old format, or a stranger's string are all
// refused.
func TestTamperedCredentialsAreRefused(t *testing.T) {
	r := newRelayRig(t, true)
	user, pass, _ := r.ts.credentials(randomRoom())
	ts, _, _ := strings.Cut(user, ":")
	for _, u := range []string{
		ts + ":" + randomRoom(),                  // another room, same password
		"9" + user,                               // a later begin-by
		ts,                                       // the old format, an expiry alone
		ts + ":" + strings.ToUpper(randomRoom()), // not the token's form
		ts + ":unscoped",                         // the class name, not a token
		"admin",
	} {
		if e, err := r.tryCred(u, pass, "127.0.9.1", nil); err == nil {
			e.Close()
			t.Errorf("username %q allocated with another username's password", u)
		}
	}
	if e, err := r.tryCred(user, "AAAA"+pass[4:], "127.0.9.2", nil); err == nil {
		e.Close()
		t.Error("a wrong password allocated")
	}
}

// Today's clients ask /turn with no room. Their credentials pair with each
// other (each end asks on its own), never with a scoped room, and each holds
// at most turnUnscopedAllocs allocations.
func TestUnscopedCredentials(t *testing.T) {
	r := newRelayRig(t, true)
	cred := func() (string, string) {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/turn", nil)
		r.ts.handleTURNCreds(w, req)
		var out turnCredsResponse
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.IceServers) != 1 {
			t.Fatalf("/turn: %v %s", err, w.Body.String())
		}
		return out.IceServers[0].Username, out.IceServers[0].Credential
	}
	u1, p1 := cred()
	u2, p2 := cred()
	if u1 == u2 {
		t.Fatal("two unscoped credentials are the same")
	}
	a, err := r.tryCred(u1, p1, "127.0.10.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := r.tryCred(u2, p2, "127.0.10.2", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	pair(t, a, b)
	scoped := r.dial(t, "")
	if err := a.Client.CreatePermission(scoped.Relay.LocalAddr()); err == nil {
		t.Fatal("an unscoped allocation opened a permission into a room")
	}
	if err := scoped.Client.CreatePermission(a.Relay.LocalAddr()); err == nil {
		t.Fatal("a room opened a permission towards an unscoped allocation")
	}
	for i := 2; i <= turnUnscopedAllocs; i++ {
		e, err := r.tryCred(u1, p1, fmt.Sprintf("127.0.10.%d", 1+i), nil)
		if err != nil {
			t.Fatalf("an unscoped credential's allocation %d: %v", i, err)
		}
		defer e.Close()
	}
	if e, err := r.tryCred(u1, p1, "127.0.10.99", nil); err == nil {
		e.Close()
		t.Fatalf("an unscoped credential took allocation %d", turnUnscopedAllocs+1)
	}
}

// /turn?room= takes the token's form only, and puts the room in the
// credential. Unscoped credentials come out of a smaller budget; past it the
// answer leaves the relay out rather than refusing the STUN server too.
func TestTurnRoomQuery(t *testing.T) {
	r := newRelayRig(t, true)
	r.ts.stunPort = "3479"
	ask := func(q string) (int, turnCredsResponse) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/turn"+q, nil)
		req.RemoteAddr = "198.51.100.20:4000"
		r.ts.handleTURNCreds(w, req)
		var out turnCredsResponse
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	for _, bad := range []string{"?room=abc", "?room=" + strings.ToUpper(randomRoom()), "?room=" + randomRoom() + "00", "?room=u0123456789abcdef", "?room=%00"} {
		if code, _ := ask(bad); code != http.StatusBadRequest {
			t.Errorf("%s answered %d", bad, code)
		}
	}
	room := randomRoom()
	code, out := ask("?room=" + room)
	if code != 200 || len(out.IceServers) != 2 || !strings.HasSuffix(out.IceServers[1].Username, ":"+room) {
		t.Fatalf("a scoped request: %d %+v", code, out)
	}
	relays := 0
	for i := 0; i < int(turnUnscopedCredsBurst)+3; i++ {
		code, out := ask("")
		if code != 200 || len(out.IceServers) == 0 {
			t.Fatalf("unscoped request %d: %d %+v", i, code, out)
		}
		relays += len(out.IceServers) - 1
		if withheld := len(out.IceServers) == 1; withheld != (out.Relay == "busy") {
			t.Fatalf("unscoped request %d: relay %q with %d servers; a withheld relay must say busy, and only then", i, out.Relay, len(out.IceServers))
		}
	}
	if relays != int(turnUnscopedCredsBurst) {
		t.Fatalf("%d unscoped relay credentials from one address in a burst, want %d", relays, int(turnUnscopedCredsBurst))
	}
}

// A meeting's host behind a home router, with a guest's browser on the same
// router, all relay-only. The host's engine gathers on every local network it
// has (five here: a wired link and container bridges, as on the desktop that
// hit this) for each of its connections, each with a credential of its own,
// and the guest's does the same. Every connection must end up with the two
// allocations its credential allows. The old per-address ceilings (four
// allocations, eight connections, sixteen allocation starts) left the third
// connection of a meeting with nothing to gather: the guest heard nobody and
// the host's tile said "connecting" for good.
func TestMeetingHostAndGuestBehindOneAddress(t *testing.T) {
	r := newRelayRig(t, true)
	const (
		home     = "127.0.30.1"
		networks = 5
		conns    = 4 // the host's connections: members and guests elsewhere
	)
	gather := func() int {
		t.Helper()
		user, pass, _ := r.ts.credentials(unscopedToken())
		got := 0
		for i := 0; i < networks; i++ {
			e, err := r.tryCred(user, pass, home, nil)
			if err != nil {
				continue
			}
			t.Cleanup(e.Close)
			got++
		}
		return got
	}
	for i := 0; i < conns; i++ {
		if n := gather(); n != turnUnscopedAllocs {
			t.Fatalf("the host's connection %d got %d allocations, want %d", i+1, n, turnUnscopedAllocs)
		}
	}
	if n := gather(); n != turnUnscopedAllocs {
		t.Fatalf("a guest behind the host's address got %d allocations, want %d", n, turnUnscopedAllocs)
	}
}

// A relay the node offers but holds back for a while (it failed its health
// probe, or the day's budget is spent) is busy, not absent. An answer without
// the relay and without saying so reads as a node that runs none, and a guest
// page or a meeting's host then joins directly, handing over its address; and
// whoever can spend the day's budget could make every meeting on the node do
// that.
func TestHeldBackRelaySaysBusy(t *testing.T) {
	r := newRelayRig(t, true)
	r.ts.stunPort = "3479"
	ask := func() turnCredsResponse {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/turn?room="+randomRoom(), nil)
		req.RemoteAddr = "198.51.100.21:4000"
		r.ts.handleTURNCreds(w, req)
		var out turnCredsResponse
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	if out := ask(); len(out.IceServers) != 2 || out.Relay != "" {
		t.Fatalf("a healthy relay: %+v", out)
	}
	r.ts.healthy.Store(false)
	if out := ask(); len(out.IceServers) != 1 || out.Relay != "busy" {
		t.Fatalf("a relay that failed its probe: relay %q with %d servers, want busy with the STUN server alone", out.Relay, len(out.IceServers))
	}
	r.ts.healthy.Store(true)
	r.ts.advertise = false
	if out := ask(); len(out.IceServers) != 1 || out.Relay != "" {
		t.Fatalf("an unadvertised relay asked for without staged: %+v, want no relay and no busy", out)
	}
}
