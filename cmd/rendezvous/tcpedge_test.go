package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	ma "github.com/multiformats/go-multiaddr"

	cnet "github.com/ZahakJ/concord/internal/net"
)

// edgeRig is the node main.go starts with CONCORD_TCP_PROXY_PROTO=1, and in
// front of it an edge like fly's: every device reaches the node from the
// edge's one address, and the edge opens each connection with a header.
type edgeRig struct {
	node  host.Host
	info  peer.AddrInfo // what devices dial: the edge
	front string        // the node's public port, as the edge dials it
	loop  string        // the port of the node's own listener
}

// freePort is a port nobody has on TCP or UDP.
func freePort(t *testing.T) string {
	t.Helper()
	for {
		ln, err := net.Listen("tcp4", "0.0.0.0:0")
		if err != nil {
			t.Fatal(err)
		}
		_, port, _ := net.SplitHostPort(ln.Addr().String())
		u, err := net.ListenPacket("udp4", "0.0.0.0:"+port)
		ln.Close()
		if err == nil {
			u.Close()
			return port
		}
	}
}

// edgeEnv is the environment of such a node.
func edgeEnv(t *testing.T) (port, loop string) {
	t.Helper()
	port, loop = freePort(t), freePort(t)
	for k, v := range map[string]string{
		"PORT": port, "CONCORD_TCP_PROXY_PROTO": "1", "CONCORD_P2P_TCP_PORT": loop,
		"CONCORD_P2P_WS_PORT": freePort(t), "CONCORD_PUBLIC_HOST": "rdv.example.com",
		"CONCORD_P2P_WS_ADDR": "", "CONCORD_P2P_WS_PUBLIC_PORT": "", "CONCORD_RELAY_SEED": "",
		"CONCORD_RELAY_CIRCUIT_BYTES": "", "CONCORD_RELAY_CIRCUIT_DURATION": "",
		"CONCORD_RELAY_MAX_CIRCUITS": "", "CONCORD_RELAY_MAX_RESERVATIONS": "",
		"CONCORD_RELAY_MAX_RESERVATIONS_PER_PEER": "", "CONCORD_RELAY_MAX_RESERVATIONS_PER_IP": "",
	} {
		t.Setenv(k, v)
	}
	return port, loop
}

func newEdgeRig(t *testing.T, header func(n int) []byte) *edgeRig {
	t.Helper()
	pub, loop := edgeEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	node, _, err := newNode(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { node.Close() })
	front := "127.0.0.1:" + pub

	edge, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { edge.Close() })
	go func() {
		for n := 0; ; n++ {
			c, err := edge.Accept()
			if err != nil {
				return
			}
			back, err := net.Dial("tcp4", front)
			if err != nil {
				c.Close()
				continue
			}
			_, _ = back.Write(header(n))
			go func() { _, _ = io.Copy(back, c); back.Close(); c.Close() }()
			go func() { _, _ = io.Copy(c, back); back.Close(); c.Close() }()
		}
	}()
	_, port, _ := net.SplitHostPort(edge.Addr().String())
	return &edgeRig{node: node, front: front, loop: loop,
		info: peer.AddrInfo{ID: node.ID(), Addrs: []ma.Multiaddr{ma.StringCast("/ip4/127.0.0.1/tcp/" + port)}}}
}

var edgeDst = &net.TCPAddr{IP: net.IPv4(10, 0, 0, 1), Port: 4001}

func callerHeader(n int) []byte {
	return proxyV2(&net.TCPAddr{IP: net.IPv4(198, 51, 100, byte(1+n)), Port: 40000 + n}, edgeDst)
}

// device is a device behind a router: nobody can dial it.
func (r *edgeRig) device(t *testing.T) host.Host {
	t.Helper()
	h, err := libp2p.New(libp2p.Security(noise.ID, noise.New), libp2p.NoListenAddrs, libp2p.EnableRelay())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	return h
}

// 24 devices from 24 addresses behind one edge all get a relay reservation,
// and the last of them can be reached through it, by a full connection: a
// limited one would leave the two with the mailbox alone.
func TestDevicesBehindOneEdgeEachHaveTheirOwnLimits(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	r := newEdgeRig(t, callerHeader)
	const n = 24
	devices := make([]host.Host, n)
	for i := range devices {
		devices[i] = r.device(t)
		if err := devices[i].Connect(ctx, r.info); err != nil {
			t.Fatalf("device %d: %v", i+1, err)
		}
		if _, err := client.Reserve(ctx, devices[i], r.info); err != nil {
			t.Fatalf("device %d was refused a relay reservation: %v", i+1, err)
		}
	}
	seen := map[string]bool{}
	for _, c := range r.node.Network().Conns() {
		ip, _ := c.RemoteMultiaddr().ValueForProtocol(ma.P_IP4)
		if ip == "127.0.0.1" {
			t.Error("a device reached the node from the edge's own address")
		}
		seen[ip] = true
	}
	if len(seen) < n-1 { // two of 24 hashes may share an address; more is not chance
		t.Errorf("%d devices arrived from only %d addresses", n, len(seen))
	}

	first, last := devices[0], devices[n-1]
	last.SetStreamHandler("/concord-test/echo/1", func(s network.Stream) {
		defer s.Close()
		line, _ := bufio.NewReader(s).ReadString('\n')
		_, _ = s.Write([]byte("echo " + line))
	})
	circuit := r.info.Addrs[0].Encapsulate(ma.StringCast("/p2p/" + r.node.ID().String() + "/p2p-circuit"))
	if err := first.Connect(ctx, peer.AddrInfo{ID: last.ID(), Addrs: []ma.Multiaddr{circuit}}); err != nil {
		t.Fatalf("reach the last device through the relay: %v", err)
	}
	if got := first.Network().Connectedness(last.ID()); got != network.Connected {
		t.Fatalf("the two are %v, want a full connection", got)
	}
	s, err := first.NewStream(ctx, last.ID(), "/concord-test/echo/1")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, _ = s.Write([]byte("hello\n"))
	if got, err := bufio.NewReader(s).ReadString('\n'); err != nil || got != "echo hello\n" {
		t.Fatalf("echo through the relay = %q, %v", got, err)
	}
}

// One address still gets one address's share, and a seventeenth connection in
// a row is turned away: a node with no front does the same.
func TestOneCallerBehindTheEdgeKeepsOneCallersLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	r := newEdgeRig(t, func(n int) []byte {
		return proxyV2(&net.TCPAddr{IP: net.IPv4(198, 51, 100, 7), Port: 40000 + n}, edgeDst)
	})
	in, reserved := 0, 0
	for i := 0; i < 18; i++ {
		h := r.device(t)
		if err := h.Connect(ctx, r.info); err != nil {
			continue
		}
		in++
		if _, err := client.Reserve(ctx, h, r.info); err == nil {
			reserved++
		}
	}
	if in != edgePerCaller || reserved != edgePerCaller {
		t.Fatalf("one address got %d connections and %d reservations, want %d of each", in, reserved, edgePerCaller)
	}
	if want := cnet.RendezvousRelayResources().MaxReservationsPerIP; edgePerCaller != want {
		t.Fatalf("a caller may hold %d connections and %d reservations", edgePerCaller, want)
	}
}

// A node that could not do what it was told does not start: it would look
// well and let nobody in.
func TestANodeThatCannotReadTheHeaderDoesNotStart(t *testing.T) {
	_, loop := edgeEnv(t)
	t.Setenv("CONCORD_TCP_PROXY_PROTO", "true")
	if h, _, err := newNode(context.Background(), nil); err == nil {
		h.Close()
		t.Error("it started with CONCORD_TCP_PROXY_PROTO=true, and the header is not read")
	}
	t.Setenv("CONCORD_TCP_PROXY_PROTO", "1")
	taken, err := net.Listen("tcp4", "127.0.0.1:"+loop)
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	if h, _, err := newNode(context.Background(), nil); err == nil {
		h.Close()
		t.Error("it started without its own listener")
	}
}

// edgeDial opens a connection to a front whose node is a plain listener, sends
// b, and returns the node's end of it; nil when the connection was closed
// instead, which is waited for when that is what should happen.
func edgeDial(t *testing.T, node net.Listener, front string, b []byte, through bool) (caller, n net.Conn) {
	t.Helper()
	wait := time.Second
	if through {
		wait = 10 * time.Second
	}
	c, err := net.Dial("tcp4", front)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	_, _ = c.Write(b)
	_ = node.(*net.TCPListener).SetDeadline(time.Now().Add(wait))
	n, err = node.Accept()
	if err != nil {
		return c, nil
	}
	t.Cleanup(func() { n.Close() })
	return c, n
}

func tcpAt(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err == nil {
		c.Close()
	}
	return err == nil
}

func fromIP(n net.Conn) net.IP { return n.RemoteAddr().(*net.TCPAddr).IP }

// newPlainEdge is an edge listener set up by set, whose node is a plain one.
func newPlainEdge(t *testing.T, set func(*tcpEdge)) (*tcpEdge, net.Listener, string) {
	t.Helper()
	node, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); node.Close() })
	e := newTCPEdge(node.Addr().String(), edgeTotal)
	if set != nil {
		set(e)
	}
	go e.serve(ctx, ln)
	return e, node, ln.Addr().String()
}

func (e *tcpEdge) told(why error) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.noted[why]
	return ok
}

func (d *doorLimit) open() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.total
}

// Nobody but the front says who is calling.
func TestACallerCannotNameItself(t *testing.T) {
	e, node, front := newPlainEdge(t, func(e *tcpEdge) { e.headerWithin = 500 * time.Millisecond })
	real, forged := callerHeader(1), callerHeader(2)

	sent := string(forged) + "hello"
	_, n := edgeDial(t, node, front, append(append([]byte(nil), real...), sent...), true)
	if n == nil || !fromIP(n).Equal(doorSource("198.51.100.2")) {
		t.Fatal("the caller did not reach the node from its own address")
	}
	got := make([]byte, len(sent))
	_ = n.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.ReadFull(n, got); err != nil || string(got) != sent {
		t.Fatalf("the bytes after the front's header did not arrive as they were sent: %v", err)
	}
	if e.told(errNoEdgeHeader) {
		t.Fatal("a good connection was reported as one without a header")
	}

	local := append(append([]byte(nil), proxySig...), 0x20, 0x00, 0x00, 0x00)
	udp := append(append([]byte(nil), proxySig...), 0x21, 0x12, 0x00, 0x0c)
	for _, c := range []struct {
		name string
		b    []byte
		told error
	}{
		{"nothing", nil, nil},
		{"the front itself", local, nil},
		{"not TCP", append(udp, make([]byte, 12)...), errEdgeHeader},
		{"no header", []byte("\x13/multistream/1.0.0\n"), errNoEdgeHeader},
		{"half a header", real[:20], errEdgeHeader},
		{"part of a signature", real[:5], errNoEdgeHeader},
	} {
		if _, n := edgeDial(t, node, front, c.b, false); n != nil {
			t.Errorf("%s: reached the node, from %v", c.name, fromIP(n))
		}
		if c.told != nil && !e.told(c.told) {
			t.Errorf("%s: refused, and nobody was told", c.name)
		}
		if c.told == nil && (e.told(errNoEdgeHeader) || e.told(errEdgeHeader)) {
			t.Errorf("%s: reported as a fault", c.name)
		}
	}
	waitFor(t, "the places of refused connections", func() bool { return len(e.waiting) == 0 })
}

// An IPv6 line is one caller to the relay for its /64 and has one share of
// connections for its /56, which closing one gives back.
func TestTheEdgeHoldsACallerToItsShare(t *testing.T) {
	e, node, front := newPlainEdge(t, func(e *tcpEdge) { e.perCaller = 2 })
	v6 := func(addr string) []byte {
		ip := net.ParseIP(addr)
		return proxyV2(&net.TCPAddr{IP: ip, Port: 40000}, &net.TCPAddr{IP: net.ParseIP("2001:db8::1"), Port: 4001})
	}
	first, a := edgeDial(t, node, front, v6("2001:db8:1:2::1"), true)
	_, b := edgeDial(t, node, front, v6("2001:db8:1:2::2"), true)
	if a == nil || b == nil || !fromIP(a).Equal(fromIP(b)) {
		t.Fatal("two addresses of one /64 did not arrive as one caller")
	}
	if _, n := edgeDial(t, node, front, v6("2001:db8:1:3::1"), false); n != nil {
		t.Fatal("a third connection of a line held to two got through from another /64")
	}
	if !e.told(errEdgeCaller) {
		t.Error("it was refused, and nobody was told")
	}
	if _, n := edgeDial(t, node, front, callerHeader(9), true); n == nil {
		t.Fatal("another caller paid for it")
	}
	if _, n := edgeDial(t, node, front, v6("2001:db8:1:102::1"), true); n == nil {
		t.Fatal("another line paid for it")
	}
	first.Close()
	waitFor(t, "a closed connection's place", func() bool { return e.limit.open() == 3 })
	if _, n := edgeDial(t, node, front, v6("2001:db8:1:2::4"), true); n == nil {
		t.Fatal("a caller that closed one connection may not open another")
	}
}

// Opening and closing connections is held to a pace as well.
func TestTheEdgeHoldsACallerToItsPace(t *testing.T) {
	e, node, front := newPlainEdge(t, nil)
	for i := 0; i < 16; i++ {
		c, n := edgeDial(t, node, front, callerHeader(1), true)
		if n == nil {
			t.Fatalf("connection %d was refused", i+1)
		}
		c.Close()
		n.Close()
	}
	if _, n := edgeDial(t, node, front, callerHeader(1), false); n != nil {
		t.Fatal("a caller that opens one connection after another is not held back")
	}
	if !e.told(errEdgePace) {
		t.Error("it was held back, and nobody was told")
	}
	if _, n := edgeDial(t, node, front, callerHeader(2), true); n == nil {
		t.Fatal("another caller paid for it")
	}
}

// An IPv6 line is paced as one too, and so is a caller with many lines; an
// IPv4 address written as IPv6 is the same caller.
func TestTheEdgesPaceCountsIPv6ByTheLine(t *testing.T) {
	now := time.Now()
	allowed := func(n int, addr func(i int) string) (got int) {
		l := newEdgeRate()
		for i := 0; i < n; i++ {
			if l.Allow(netip.MustParseAddr(addr(i)).Unmap(), now) {
				got++
			}
		}
		return got
	}
	for _, c := range []struct {
		name string
		want int
		addr func(i int) string
	}{
		{"a /56", 16, func(i int) string { return fmt.Sprintf("2001:db8:1:%x::1", i) }},
		{"a /48", 80, func(i int) string { return fmt.Sprintf("2001:db8:1:%x00::1", i%200) }},
		{"IPv4 as IPv6", 16, func(int) string { return "::ffff:198.51.100.1" }},
	} {
		if got := allowed(200, c.addr); got != c.want {
			t.Errorf("%s opened %d connections at once, want %d", c.name, got, c.want)
		}
	}
}

// The port stops at its own total and at its places for the header, whoever
// calls, and says so.
func TestTheEdgeStopsWhenItIsFull(t *testing.T) {
	e, node, front := newPlainEdge(t, func(e *tcpEdge) { e.total = 2 })
	for i := 1; i <= 2; i++ {
		if _, n := edgeDial(t, node, front, callerHeader(i), true); n == nil {
			t.Fatalf("connection %d was refused", i)
		}
	}
	if _, n := edgeDial(t, node, front, callerHeader(3), false); n != nil || !e.told(errEdgeFull) {
		t.Error("a connection past the port's total got through, or nobody was told")
	}

	e, node, front = newPlainEdge(t, func(e *tcpEdge) { e.waiting, e.headerWithin = make(chan struct{}, 2), 30*time.Second })
	for i := 0; i < 2; i++ {
		edgeDial(t, node, front, nil, false)
	}
	if _, n := edgeDial(t, node, front, callerHeader(1), false); n != nil || !e.told(errEdgeFull) {
		t.Error("a connection past the places for the header got through, or nobody was told")
	}
}

// Whatever the machine, this port alone cannot take every connection the node
// has: the others, and the line in the log, need some left.
func TestTheEdgeLeavesTheOtherDoorsRoom(t *testing.T) {
	if n := nodeInbound(); n < 64 {
		t.Fatalf("libp2p takes %d connections here, want at least its base of 64", n)
	}
	for _, in := range []int{64, 80, 128, 1024} {
		if got := edgeTotalOf(in); got >= in || got < edgePerCaller || got > edgeTotal {
			t.Errorf("of %d connections the port may hold %d", in, got)
		}
	}
}

// A refusal is logged once a minute for each reason, with how many there were.
func TestRefusalsDoNotFillTheLog(t *testing.T) {
	e := newTCPEdge("", edgeTotal)
	var log strings.Builder
	e.log = &log
	for i := 0; i < 50; i++ {
		e.refused(errEdgeCaller)
	}
	e.refused(errEdgePace)
	if got := strings.Count(log.String(), "\n"); got != 2 {
		t.Fatalf("51 refusals for two reasons wrote %d lines", got)
	}
	e.noted[errEdgeCaller].at = time.Now().Add(-2 * time.Minute)
	e.refused(errEdgeCaller)
	if !strings.Contains(log.String(), "(49 more ") {
		t.Errorf("the log does not say how many there were:\n%s", log.String())
	}
}

// The time limit is the header's alone: a device that says nothing for longer
// than that after it, as a quiet one does, is still connected.
func TestAQuietConnectionOutlivesTheHeadersLimit(t *testing.T) {
	_, node, front := newPlainEdge(t, func(e *tcpEdge) { e.headerWithin = 300 * time.Millisecond })
	c, n := edgeDial(t, node, front, callerHeader(1), true)
	if n == nil {
		t.Fatal("the caller did not reach the node")
	}
	time.Sleep(900 * time.Millisecond)
	_, _ = c.Write([]byte("still here\n"))
	_ = n.SetReadDeadline(time.Now().Add(10 * time.Second))
	if got, err := bufio.NewReader(n).ReadString('\n'); err != nil || got != "still here\n" {
		t.Fatalf("after a silence the node read %q, %v", got, err)
	}
}

// A caller that takes nothing of what it is sent does not keep its place once
// the node has given up on it; one that is merely slow gets all of it.
func TestACallerThatStopsReadingLosesItsPlace(t *testing.T) {
	e, node, front := newPlainEdge(t, func(e *tcpEdge) { e.writeWithin = time.Second })
	const size = 32 << 20 // more than the sockets between them hold
	send := func(n net.Conn) {
		_ = n.SetWriteDeadline(time.Now().Add(20 * time.Second))
		_, _ = n.Write(make([]byte, size))
		n.Close()
	}
	slow, n := edgeDial(t, node, front, callerHeader(1), true)
	if n == nil {
		t.Fatal("the caller did not reach the node")
	}
	go send(n)
	time.Sleep(300 * time.Millisecond)
	_ = slow.SetReadDeadline(time.Now().Add(30 * time.Second))
	if got, _ := io.Copy(io.Discard, slow); got != size {
		t.Fatalf("a slow caller got %d bytes of %d", got, size)
	}
	waitFor(t, "the place of a connection the node closed", func() bool { return e.limit.open() == 0 })

	if _, n = edgeDial(t, node, front, callerHeader(2), true); n == nil {
		t.Fatal("the caller did not reach the node")
	}
	go send(n)
	waitFor(t, "the place of a caller that stopped reading", func() bool { return e.limit.open() == 0 })
}

// The node tells others the address they can dial, not its loopback listener.
func TestBehindAnEdgeTheNodeAnnouncesItsPublicPort(t *testing.T) {
	t.Setenv("CONCORD_P2P_WS_ADDR", "")
	t.Setenv("CONCORD_P2P_WS_PUBLIC_PORT", "")
	in := []ma.Multiaddr{
		ma.StringCast("/ip4/127.0.0.1/tcp/4003"),
		ma.StringCast("/ip4/10.0.0.5/udp/4001/quic-v1"),
		ma.StringCast("/ip4/127.0.0.1/tcp/4002/ws"),
		ma.StringCast("/ip4/203.0.113.9/tcp/4001"), // what a few callers say they see
	}
	var got []string
	for _, a := range tcpEdgeAddrs("rdv.example.com", "4001", "4003", p2pWSAddrs(p2pWSPublic("rdv.example.com")))(in) {
		got = append(got, a.String())
	}
	want := "/dns/rdv.example.com/tcp/4001 /ip4/10.0.0.5/udp/4001/quic-v1 /dns/rdv.example.com/tcp/443/tls/ws"
	if strings.Join(got, " ") != want {
		t.Fatalf("announced %v, want %v", got, want)
	}
	// With no name to give, it gives none rather than what callers say they see.
	for _, a := range tcpEdgeAddrs("", "4001", "4003", p2pWSAddrs(nil))(in) {
		if s := a.String(); strings.HasSuffix(s, "/tcp/4001") || strings.HasSuffix(s, "/tcp/4003") {
			t.Errorf("a node without a name announced %s", s)
		}
	}
}

// The node main.go starts does so, and keeps its own listener to itself.
func TestTheNodeBehindAnEdgeListensOnLoopbackOnly(t *testing.T) {
	r := newEdgeRig(t, callerHeader)
	tcp := 0
	for _, a := range r.node.Network().ListenAddresses() {
		if strings.Contains(a.String(), "/tcp/") {
			tcp++
			if ip, _ := a.ValueForProtocol(ma.P_IP4); ip != "127.0.0.1" {
				t.Errorf("the node listens on %s, past the front", a)
			}
		}
	}
	if _, port, _ := net.SplitHostPort(r.front); tcpAt("[::1]:" + port) {
		t.Error("the public port answers on IPv6, which a private network may reach past the front")
	}
	if tcp != 2 || !listening(r.node, r.loop) {
		t.Errorf("the node has %d tcp listeners, want its own and the door's", tcp)
	}
	// What docs/RENDEZVOUS.md asks the port after a deploy tells a working node
	// from one without the header.
	ask := func(addr string) string {
		c, err := net.Dial("tcp4", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_, _ = c.Write([]byte("\x13/multistream/1.0.0\n\x07/noise\n"))
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
		got := make([]byte, 28) // both lines, each with its length before it
		n, _ := io.ReadFull(c, got)
		return string(got[:n])
	}
	_, edge, _ := net.SplitHostPort(strings.Replace(r.info.Addrs[0].String(), "/ip4/127.0.0.1/tcp/", "127.0.0.1:", 1))
	if got := ask("127.0.0.1:" + edge); !strings.Contains(got, "/noise") {
		t.Errorf("a working node answered %q", got)
	}
	if got := ask(r.front); strings.Contains(got, "/noise") {
		t.Error("the port answers a connection without a header")
	}

	_, port, _ := net.SplitHostPort(r.front)
	announced := false
	for _, a := range r.node.Addrs() {
		if s := a.String(); s == "/dns/rdv.example.com/tcp/"+port {
			announced = true
		} else if strings.HasSuffix(s, "/tcp/"+r.loop) {
			t.Errorf("the node announces %s", s)
		}
	}
	if !announced {
		t.Errorf("the node does not announce its public port: %v", r.node.Addrs())
	}
}
