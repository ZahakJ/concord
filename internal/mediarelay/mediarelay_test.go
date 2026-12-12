package mediarelay

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/pion/logging"
	"github.com/pion/turn/v4"
)

const testChannel = "chan-1"

// rig is a desktop relay and the hosts that reach it.
type rig struct {
	desk host.Host
	srv  *Server

	mu      sync.Mutex
	members map[peer.ID]bool // admitted to testChannel
	gated   map[peer.ID]bool // passes Gate
	inCall  bool             // the desk itself is in the call
	admits  int
}

func newHost(t *testing.T) host.Host {
	t.Helper()
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0", "/ip4/127.0.0.1/udp/0/quic-v1"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{desk: newHost(t), members: map[peer.ID]bool{}, gated: map[peer.ID]bool{}, inCall: true}
	r.srv = NewServer(Config{
		Self: r.desk.ID(),
		Gate: func(p peer.ID) bool {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.gated[p]
		},
		Admit: func(p peer.ID, ch string) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.admits++
			if ch != testChannel || !r.inCall {
				return errors.New("no")
			}
			if p == r.desk.ID() || r.members[p] {
				return nil
			}
			return errors.New("not a member")
		},
	})
	r.desk.SetStreamHandler(Protocol, r.srv.HandleStream)
	t.Cleanup(r.srv.Close)
	return r
}

// phone is a host connected to the desk, admitted unless told otherwise.
func (r *rig) phone(t *testing.T, member bool) (host.Host, *Client) {
	t.Helper()
	h := newHost(t)
	if err := h.Connect(context.Background(), peer.AddrInfo{ID: r.desk.ID(), Addrs: r.desk.Addrs()}); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.gated[h.ID()] = true
	r.members[h.ID()] = member
	r.mu.Unlock()
	c := &Client{Open: func(ctx context.Context, p peer.ID) (network.Stream, error) {
		return h.NewStream(network.WithAllowLimitedConn(ctx, "test"), p, Protocol)
	}}
	t.Cleanup(c.Close)
	return h, c
}

// turnClient allocates on the TURN server behind url with the credential.
func turnClient(t *testing.T, g Grant) (*turn.Client, net.PacketConn, error) {
	t.Helper()
	addr := strings.TrimSuffix(strings.TrimPrefix(g.URL, "turn:"), "?transport=tcp")
	tc, err := net.Dial("tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	lf := logging.NewDefaultLoggerFactory()
	lf.DefaultLogLevel = logging.LogLevelDisabled
	cl, err := turn.NewClient(&turn.ClientConfig{
		TURNServerAddr: addr, STUNServerAddr: addr,
		Username: g.Username, Password: g.Credential, Realm: realm,
		Conn: turn.NewSTUNConn(tc), LoggerFactory: lf, RTO: 200 * time.Millisecond,
	})
	if err != nil {
		_ = tc.Close()
		return nil, nil, err
	}
	if err := cl.Listen(); err != nil {
		cl.Close()
		return nil, nil, err
	}
	rc, err := cl.Allocate()
	if err != nil {
		cl.Close()
		return nil, nil, err
	}
	t.Cleanup(func() { _ = rc.Close(); cl.Close() })
	return cl, rc, nil
}

func pair(t *testing.T, a, b net.PacketConn, ca, cb *turn.Client) {
	t.Helper()
	if err := ca.CreatePermission(b.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	if err := cb.CreatePermission(a.LocalAddr()); err != nil {
		t.Fatal(err)
	}
}

// exchange sends from a to b and back, and reports whether both arrived.
func exchange(a, b net.PacketConn) error {
	for _, d := range [][2]net.PacketConn{{a, b}, {b, a}} {
		from, to := d[0], d[1]
		msg := []byte(fmt.Sprintf("hello from %s", from.LocalAddr()))
		got := make(chan string, 1)
		go func() {
			buf := make([]byte, 1500)
			_ = to.SetReadDeadline(time.Now().Add(3 * time.Second))
			n, _, err := to.ReadFrom(buf)
			if err != nil {
				got <- "ERR " + err.Error()
				return
			}
			got <- string(buf[:n])
		}()
		// A permission may still be on its way: send a few times.
		var res string
		for i := 0; i < 10 && res == ""; i++ {
			_, _ = from.WriteTo(msg, to.LocalAddr())
			select {
			case res = <-got:
			case <-time.After(200 * time.Millisecond):
			}
		}
		if res == "" {
			res = <-got
		}
		if res != string(msg) {
			return fmt.Errorf("%s -> %s: got %q", from.LocalAddr(), to.LocalAddr(), res)
		}
	}
	return nil
}

func TestTunnelRelaysBetweenPhoneAndDesk(t *testing.T) {
	r := newRig(t)
	ph, cl := r.phone(t, true)
	pg, err := cl.Grant(context.Background(), r.desk.ID(), testChannel)
	if err != nil {
		t.Fatal(err)
	}
	dg, err := r.srv.LocalGrant(testChannel)
	if err != nil {
		t.Fatal(err)
	}
	if pg.URL == dg.URL {
		t.Fatalf("phone and desk got the same server address %s", pg.URL)
	}
	pc, prc, err := turnClient(t, pg)
	if err != nil {
		t.Fatalf("phone allocate through the tunnel: %v", err)
	}
	dc, drc, err := turnClient(t, dg)
	if err != nil {
		t.Fatalf("desk allocate on loopback: %v", err)
	}
	for _, rc := range []net.PacketConn{prc, drc} {
		if ip := rc.LocalAddr().(*net.UDPAddr).IP; !relayedIP(ip) {
			t.Fatalf("relayed address %s is not the synthetic one", rc.LocalAddr())
		}
	}
	pair(t, prc, drc, pc, dc)
	if err := exchange(prc, drc); err != nil {
		t.Fatal(err)
	}
	st := r.srv.Stats()
	if st.Calls != 1 || st.Streams != 1 || st.Allocations != 2 || st.Delivered < 2 {
		t.Fatalf("stats %+v", st)
	}
	_ = ph
}

// A credential is bound to the peer it was minted for: presented by another
// member through its own tunnel, or on the desk's loopback, it is refused;
// and the desk's own loopback credential is refused through a tunnel.
func TestGrantReplayRefused(t *testing.T) {
	r := newRig(t)
	_, alice := r.phone(t, true)
	_, mallory := r.phone(t, true)
	ag, err := alice.Grant(context.Background(), r.desk.ID(), testChannel)
	if err != nil {
		t.Fatal(err)
	}
	mg, err := mallory.Grant(context.Background(), r.desk.ID(), testChannel)
	if err != nil {
		t.Fatal(err)
	}
	dg, err := r.srv.LocalGrant(testChannel)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]Grant{
		"alice's credential through mallory's tunnel":  {URL: mg.URL, Username: ag.Username, Credential: ag.Credential},
		"alice's credential on the desk's loopback":    {URL: dg.URL, Username: ag.Username, Credential: ag.Credential},
		"the desk's credential through alice's tunnel": {URL: ag.URL, Username: dg.Username, Credential: dg.Credential},
		"a made-up credential":                         {URL: ag.URL, Username: "nobody", Credential: "nothing"},
	}
	for name, g := range cases {
		if _, _, err := turnClient(t, g); err == nil {
			t.Errorf("%s: allocation accepted", name)
		}
	}
	// And each still works where it belongs.
	if _, _, err := turnClient(t, ag); err != nil {
		t.Errorf("alice's own credential: %v", err)
	}
}

func TestUnusedGrantExpires(t *testing.T) {
	r := newRig(t)
	r.srv.grantTTL = 100 * time.Millisecond
	_, cl := r.phone(t, true)
	g, err := cl.Grant(context.Background(), r.desk.ID(), testChannel)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if _, _, err := turnClient(t, g); err == nil {
		t.Fatal("a credential past its first-use window allocated")
	}
}

func TestNonMemberRefused(t *testing.T) {
	r := newRig(t)
	_, cl := r.phone(t, false)
	if _, err := cl.Grant(context.Background(), r.desk.ID(), testChannel); err == nil {
		t.Fatal("a non-member got a credential")
	}
	// Nor for a channel the desk is not relaying.
	_, member := r.phone(t, true)
	if _, err := member.Grant(context.Background(), r.desk.ID(), "other"); err == nil {
		t.Fatal("a member got a credential for another channel")
	}
	if st := r.srv.Stats(); st.Calls != 0 {
		t.Fatalf("refused requests started a call relay: %+v", st)
	}
}

// A stream from a peer the gate refuses is reset before anything is read, so
// the roster is never even consulted.
func TestGateResetsBeforeRead(t *testing.T) {
	r := newRig(t)
	h, cl := r.phone(t, true)
	r.mu.Lock()
	r.gated[h.ID()] = false
	before := r.admits
	r.mu.Unlock()
	if _, err := cl.Grant(context.Background(), r.desk.ID(), testChannel); err == nil {
		t.Fatal("a stream past a closed gate got a credential")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.admits != before {
		t.Fatalf("Admit was asked %d times for a gated peer", r.admits-before)
	}
}

// A member removed mid-call loses the relay within one recheck.
func TestRemovedMemberCut(t *testing.T) {
	r := newRig(t)
	r.srv.recheck = 150 * time.Millisecond
	ph, cl := r.phone(t, true)
	pg, err := cl.Grant(context.Background(), r.desk.ID(), testChannel)
	if err != nil {
		t.Fatal(err)
	}
	dg, _ := r.srv.LocalGrant(testChannel)
	pc, prc, err := turnClient(t, pg)
	if err != nil {
		t.Fatal(err)
	}
	dc, drc, err := turnClient(t, dg)
	if err != nil {
		t.Fatal(err)
	}
	pair(t, prc, drc, pc, dc)
	if err := exchange(prc, drc); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.members[ph.ID()] = false
	r.mu.Unlock()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && r.srv.Stats().Streams > 0 {
		time.Sleep(50 * time.Millisecond)
	}
	if st := r.srv.Stats(); st.Streams != 0 || st.Allocations != 1 {
		t.Fatalf("removed member still relayed: %+v", st)
	}
	if err := exchange(prc, drc); err == nil {
		t.Fatal("media still crossed after removal")
	}
	// The old credential is gone too.
	r.mu.Lock()
	r.members[ph.ID()] = true
	r.mu.Unlock()
	if _, _, err := turnClient(t, pg); err == nil {
		t.Fatal("a revoked credential allocated again")
	}
}

// The desk leaving the call takes the call's relay with it.
func TestSelfLeavingClosesCall(t *testing.T) {
	r := newRig(t)
	r.srv.recheck = 100 * time.Millisecond
	if _, err := r.srv.LocalGrant(testChannel); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.inCall = false
	r.mu.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && r.srv.Stats().Calls > 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if st := r.srv.Stats(); st.Calls != 0 {
		t.Fatalf("call relay outlived the call: %+v", st)
	}
}

func TestIdleStreamCut(t *testing.T) {
	r := newRig(t)
	r.srv.recheck = 100 * time.Millisecond
	r.srv.idle = 300 * time.Millisecond
	_, cl := r.phone(t, true)
	pg, err := cl.Grant(context.Background(), r.desk.ID(), testChannel)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := turnClient(t, pg); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && r.srv.Stats().Streams > 0 {
		time.Sleep(50 * time.Millisecond)
	}
	if st := r.srv.Stats(); st.Streams != 0 {
		t.Fatalf("idle stream kept: %+v", st)
	}
}

// rawTURN opens a tunnel stream straight to the desk, as a client that
// ignores the phone-side pipe's own limit would.
func rawTURN(h host.Host, desk peer.ID) (network.Stream, error) {
	st, err := h.NewStream(context.Background(), desk, Protocol)
	if err != nil {
		return nil, err
	}
	if err := writeMsg(st, request{Op: opTURN, Channel: testChannel}); err != nil {
		return nil, err
	}
	var rp reply
	if err := readMsg(bufio.NewReader(st), &rp); err != nil {
		return nil, err
	}
	if !rp.OK {
		_ = st.Close()
		return nil, errors.New(rp.Err)
	}
	return st, nil
}

func TestStreamQuotas(t *testing.T) {
	r := newRig(t)
	ph, cl := r.phone(t, true)
	if _, err := cl.Grant(context.Background(), r.desk.ID(), testChannel); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxStreamsPerPeer; i++ {
		if _, err := rawTURN(ph, r.desk.ID()); err != nil {
			t.Fatalf("stream %d refused: %v", i+1, err)
		}
	}
	if _, err := rawTURN(ph, r.desk.ID()); err == nil {
		t.Fatal("a peer opened more streams than its quota")
	}
	// Others fill the node's total.
	open := maxStreamsPerPeer
	for open < maxStreams {
		h, _ := r.phone(t, true)
		for i := 0; i < maxStreamsPerPeer && open < maxStreams; i++ {
			if _, err := rawTURN(h, r.desk.ID()); err != nil {
				t.Fatalf("stream %d refused under the total: %v", open+1, err)
			}
			open++
		}
	}
	h, _ := r.phone(t, true)
	if _, err := rawTURN(h, r.desk.ID()); err == nil {
		t.Fatal("the node relayed more streams than its total")
	}
	if st := r.srv.Stats(); st.Streams != maxStreams {
		t.Fatalf("streams = %d, want %d", st.Streams, maxStreams)
	}
}

func TestGrantQuota(t *testing.T) {
	r := newRig(t)
	_, cl := r.phone(t, true)
	var gs []Grant
	for i := 0; i < maxGrantsPerPeer+2; i++ {
		g, err := cl.Grant(context.Background(), r.desk.ID(), testChannel)
		if err != nil {
			t.Fatal(err)
		}
		gs = append(gs, g)
	}
	r.srv.mu.Lock()
	c := r.srv.calls[testChannel]
	r.srv.mu.Unlock()
	c.mu.Lock()
	n := len(c.grants)
	c.mu.Unlock()
	if n != maxGrantsPerPeer {
		t.Fatalf("%d credentials held for one peer, want %d", n, maxGrantsPerPeer)
	}
	// The newest works; the oldest was retired.
	if _, _, err := turnClient(t, gs[len(gs)-1]); err != nil {
		t.Fatalf("newest credential: %v", err)
	}
	if _, _, err := turnClient(t, gs[0]); err == nil {
		t.Fatal("a retired credential allocated")
	}
}

// The bucket drops what is over the rate, and the switch delivers only
// between allocations of its own call.
func TestSwitchRateAndIsolation(t *testing.T) {
	rate := 10000.0 // bytes per second
	a := newSwitch(func() float64 { return rate }, nil)
	b := newSwitch(func() float64 { return rate }, nil)
	a1, _ := a.alloc()
	a2, _ := a.alloc()
	b1, _ := b.alloc()
	b2, _ := b.alloc()
	_ = b1
	pkt := make([]byte, 500)
	sent := 0
	for i := 0; i < 40; i++ { // 20 kB at once against a 2.5 kB burst
		_, _ = a1.WriteTo(pkt, a2.LocalAddr())
		sent++
	}
	if d := a.delivered.Load(); d == 0 || d > 6 {
		t.Fatalf("delivered %d of %d packets over the burst", d, sent)
	}
	// b2's address exists only in call b: from call a the same address is
	// a's own second allocation, never b's.
	time.Sleep(100 * time.Millisecond) // refill a little
	if !b2.LocalAddr().(*net.UDPAddr).IP.Equal(a2.LocalAddr().(*net.UDPAddr).IP) {
		t.Fatal("calls should number their allocations alike")
	}
	_, _ = a1.WriteTo(pkt[:10], b2.LocalAddr())
	select {
	case <-b2.in:
		t.Fatal("a packet crossed between calls")
	default:
	}
	// Every allocation has its own IP, and permissions go by IP.
	if a1.LocalAddr().(*net.UDPAddr).IP.Equal(a2.LocalAddr().(*net.UDPAddr).IP) {
		t.Fatal("two allocations share an IP")
	}
	if !a.permit(nil, a2.LocalAddr().(*net.UDPAddr).IP) || a.permit(nil, net.IPv4(192, 0, 2, 200)) {
		t.Fatal("permit is not exactly the live allocations")
	}
	// Oversized datagrams are not relayed.
	before2 := a.delivered.Load()
	time.Sleep(300 * time.Millisecond)
	_, _ = a1.WriteTo(make([]byte, maxDatagram+1), a2.LocalAddr())
	if a.delivered.Load() != before2 {
		t.Fatal("an oversized datagram was relayed")
	}
	_, _ = a1.WriteTo(pkt[:10], &net.UDPAddr{IP: net.IPv4(8, 8, 8, 8), Port: 53})
	if a.delivered.Load() != before2 {
		t.Fatal("a packet to a real address was delivered")
	}
	// Over the per-call allocation quota.
	for i := 0; i < maxAllocsPerCall; i++ {
		_, _ = a.alloc()
	}
	if _, err := a.alloc(); err == nil {
		t.Fatal("allocations past the per-call quota")
	}
}

// udpSockets counts this process's UDP sockets (Linux).
func udpSockets(t *testing.T) int {
	inodes := map[string]bool{}
	for _, f := range []string{"/proc/net/udp", "/proc/net/udp6"} {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n")[1:] {
			fs := strings.Fields(line)
			if len(fs) > 9 {
				inodes[fs[9]] = true
			}
		}
	}
	fds, _ := filepath.Glob("/proc/self/fd/*")
	n := 0
	for _, fd := range fds {
		l, err := os.Readlink(fd)
		if err == nil && strings.HasPrefix(l, "socket:[") && inodes[strings.TrimSuffix(strings.TrimPrefix(l, "socket:["), "]")] {
			n++
		}
	}
	return n
}

func TestRelayBindsNoUDPSocket(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	// Plain TCP hosts, so libp2p's own QUIC sockets are not counted.
	desk, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer desk.Close()
	ph, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer ph.Close()
	if err := ph.Connect(context.Background(), peer.AddrInfo{ID: desk.ID(), Addrs: desk.Addrs()}); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(Config{Self: desk.ID(), Gate: func(peer.ID) bool { return true }, Admit: func(peer.ID, string) error { return nil }})
	defer srv.Close()
	desk.SetStreamHandler(Protocol, srv.HandleStream)
	cl := &Client{Open: func(ctx context.Context, p peer.ID) (network.Stream, error) { return ph.NewStream(ctx, p, Protocol) }}
	defer cl.Close()
	before := udpSockets(t)
	pg, err := cl.Grant(context.Background(), desk.ID(), testChannel)
	if err != nil {
		t.Fatal(err)
	}
	dg, _ := srv.LocalGrant(testChannel)
	pc, prc, err := turnClient(t, pg)
	if err != nil {
		t.Fatal(err)
	}
	dc, drc, err := turnClient(t, dg)
	if err != nil {
		t.Fatal(err)
	}
	pair(t, prc, drc, pc, dc)
	if err := exchange(prc, drc); err != nil {
		t.Fatal(err)
	}
	if after := udpSockets(t); after != before {
		t.Fatalf("UDP sockets went from %d to %d while relaying", before, after)
	}
}

// The node's own webview gets one loopback credential per call, however many
// connections it relays, so a room of several callers is not capped by the
// per-peer credential quota.
func TestLocalGrantReused(t *testing.T) {
	r := newRig(t)
	first, err := r.srv.LocalGrant(testChannel)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := turnClient(t, first); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxGrantsPerPeer+2; i++ {
		g, err := r.srv.LocalGrant(testChannel)
		if err != nil {
			t.Fatalf("local grant %d: %v", i+2, err)
		}
		if g != first {
			t.Fatalf("local grant %d differs from the first", i+2)
		}
	}
}

// On a circuit, media frames over the rate are dropped whole, and the TURN
// conversation itself (STUN frames) always passes.
func TestCircuitConnDropsWholeMediaFrames(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	cn := &conn{Conn: b, limit: newBucket(func() float64 { return 400 })} // 100-byte burst
	stunMsg := append([]byte{0x00, 0x01, 0x00, 0x04}, make([]byte, 20)...)
	chData := func(n int) []byte {
		f := []byte{0x40, 0x00, byte(n >> 8), byte(n)}
		return append(f, make([]byte, (n+3)&^3)...)
	}
	go func() {
		var all []byte
		for i := 0; i < 5; i++ {
			all = append(all, chData(37)...) // 44 bytes on the wire
		}
		all = append(all, stunMsg...)
		_, _ = a.Write(all)
		_ = a.Close()
	}()
	var got [][]byte
	buf := make([]byte, 1500)
	for {
		n, err := cn.Read(buf)
		if err != nil {
			break
		}
		got = append(got, append([]byte(nil), buf[:n]...))
	}
	if len(got) < 2 || len(got) > 4 {
		t.Fatalf("%d frames handed up, want the burst's two media frames and the STUN one", len(got))
	}
	for _, f := range got[:len(got)-1] {
		if len(f) != 44 || f[0] != 0x40 {
			t.Fatalf("a media frame was cut: % x", f[:4])
		}
	}
	if last := got[len(got)-1]; len(last) != len(stunMsg) || last[0] != 0 {
		t.Fatal("the STUN frame did not pass")
	}
}

func TestSilentTunnelCut(t *testing.T) {
	r := newRig(t)
	r.srv.authWait = 200 * time.Millisecond
	ph, cl := r.phone(t, true)
	if _, err := cl.Grant(context.Background(), r.desk.ID(), testChannel); err != nil {
		t.Fatal(err)
	}
	if _, err := rawTURN(ph, r.desk.ID()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && r.srv.Stats().Streams > 0 {
		time.Sleep(50 * time.Millisecond)
	}
	if st := r.srv.Stats(); st.Streams != 0 {
		t.Fatalf("an unauthenticated tunnel kept its slot: %+v", st)
	}
}

func TestOpenRateLimited(t *testing.T) {
	r := newRig(t)
	r.srv.admitWait = 0
	_, cl := r.phone(t, false) // refused anyway: only the door is measured
	reset := 0
	for i := 0; i < int(opensBurst)+4; i++ {
		_, err := cl.Grant(context.Background(), r.desk.ID(), testChannel)
		if err != nil && !strings.Contains(err.Error(), "relay refused") {
			reset++ // reset at the door, never answered
		}
	}
	if reset == 0 {
		t.Fatal("a peer opened streams past its rate")
	}
}
