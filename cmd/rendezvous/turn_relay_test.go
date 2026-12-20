package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/pion/logging"
	"github.com/pion/turn/v4"

	"github.com/ZahakJ/concord/internal/relayprobe"
)

// relayRig is a relay on a loopback port and the gateway that hands out its
// credentials: what a deployed node is, minus the libp2p host.
type relayRig struct {
	ts   *turnServer
	url  string // turn:127.0.0.1:port?transport=tcp
	addr string // 127.0.0.1:port
	base string // the gateway
}

type rigOpts struct {
	advertise  bool
	budget     int64
	trustProxy bool
	now        func() time.Time
	times      connTimes
	// self replaces the node's idea of its own address; noCheck skips the
	// self-check and calls the relay proved.
	self    func(net.IP) bool
	noCheck bool
	// maxConns replaces the relay's ceiling on connections.
	maxConns int
}

func newRelayRig(t *testing.T, advertise bool) *relayRig {
	return newRig(t, rigOpts{advertise: advertise})
}

func newRig(t *testing.T, o rigOpts) *relayRig {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	ts := &turnServer{secret: "test-secret", public: "127.0.0.1", port: port, advertise: o.advertise,
		budget: o.budget, trustProxy: o.trustProxy, now: o.now, connTimes: o.times, self: o.self, maxConns: o.maxConns}
	if err := ts.start(ln, "concord"); err != nil {
		t.Fatal(err)
	}
	gw := httptest.NewServer(http.HandlerFunc(ts.handleTURNCreds))
	t.Cleanup(func() { gw.Close(); _ = ts.server.Close(); ts.sw.Close() })
	r := &relayRig{ts: ts, url: "turn:127.0.0.1:" + port + "?transport=tcp", addr: ln.Addr().String(), base: gw.URL}
	// As serveTURN does: the node proves its relay before it lists it.
	ts.checkURL = r.url
	if o.noCheck {
		ts.healthy.Store(true)
		return r
	}
	ts.selfCheck(context.Background())
	if !ts.healthy.Load() {
		t.Fatal("the relay failed its own self-check")
	}
	return r
}

// dial takes an allocation in room (a fresh one when empty) from 127.0.0.1.
func (r *relayRig) dial(t *testing.T, room string) *relayprobe.End {
	t.Helper()
	e, err := r.try(room, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	return e
}

// try takes an allocation in room from the loopback address from (any of
// 127.0.0.0/8, so a test has as many client addresses as it needs).
func (r *relayRig) try(room, from string) (*relayprobe.End, error) {
	if room == "" {
		room = randomRoom()
	}
	user, pass, _ := r.ts.credentials(room)
	return r.tryCred(user, pass, from, nil)
}

// tryCred takes an allocation with the given credential from the loopback
// address from, first writing pre (a PROXY header, say) when it is set.
func (r *relayRig) tryCred(user, pass, from string, pre []byte) (*relayprobe.End, error) {
	d := net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP(from)}}
	c, err := d.Dial("tcp", r.addr)
	if err != nil {
		return nil, err
	}
	if pre != nil {
		if _, err := c.Write(pre); err != nil {
			_ = c.Close()
			return nil, err
		}
	}
	e, err := relayprobe.DialConn(c, user, pass)
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	return e, nil
}

// pair opens a permission from each end towards the other.
func pair(t *testing.T, a, b *relayprobe.End) {
	t.Helper()
	if err := a.Client.CreatePermission(b.Relay.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	if err := b.Client.CreatePermission(a.Relay.LocalAddr()); err != nil {
		t.Fatal(err)
	}
}

// heard collects what e's allocation receives until it has been quiet for
// quiet.
func heard(e *relayprobe.End, quiet time.Duration) []string {
	var got []string
	buf := make([]byte, 2048)
	for {
		_ = e.Relay.SetReadDeadline(time.Now().Add(quiet))
		n, _, err := e.Relay.ReadFrom(buf)
		if err != nil {
			_ = e.Relay.SetReadDeadline(time.Time{})
			return got
		}
		got = append(got, string(buf[:n]))
	}
}

// udpSockets counts this process's UDP sockets (Linux).
func udpSockets() int {
	inodes := map[string]bool{}
	for _, f := range []string{"/proc/net/udp", "/proc/net/udp6"} {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n")[1:] {
			if fs := strings.Fields(line); len(fs) > 9 {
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

// Two allocations on one node exchange media, and the node binds no UDP
// socket to do it. This is the case fly.io's edge dropped: a packet from one
// allocation to the other. Here it never leaves the process, so there is no
// edge to ask. The probe is the release guard's, run the way the guard runs
// it: ask the gateway, allocate twice, carry bytes both ways.
func TestTwoAllocationsOnOneNodeCarryMedia(t *testing.T) {
	r := newRelayRig(t, true)
	before := udpSockets()
	res, err := relayprobe.Gateway(context.Background(), r.base, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].AtoB != res[0].Sent || res[0].BtoA != res[0].Sent {
		t.Fatalf("the relay did not carry every datagram both ways: %+v", res)
	}
	t.Log(res[0])
	if runtime.GOOS == "linux" {
		if after := udpSockets(); after != before {
			t.Fatalf("UDP sockets went from %d to %d while relaying", before, after)
		}
	}
	if _, delivered, _ := r.ts.sw.Stats(); delivered < int64(2*res[0].Sent) {
		t.Fatalf("the switch delivered %d datagrams; the probe's did not go through it", delivered)
	}
}

// The rendezvous relay's addresses come from 198.18.0.0/15 and never from the
// member relay's 192.0.2.0/24: a device may hold candidates from both, and an
// address must never be live on a relay that did not issue it.
func TestRendezvousRelayAddressesAreItsOwnRange(t *testing.T) {
	r := newRelayRig(t, true)
	_, bench, _ := net.ParseCIDR("198.18.0.0/15")
	room := randomRoom()
	for i := 0; i < 4; i++ {
		e := r.dial(t, room)
		ip := e.Relay.LocalAddr().(*net.UDPAddr).IP
		if !bench.Contains(ip) || ip.Equal(net.IPv4(198, 18, 0, 0)) {
			t.Fatalf("relayed address %s is not in 198.18.0.0/15 past its network address", ip)
		}
	}
	// A permission towards the member relay's range is refused, even for an
	// address the member relay would hand out first.
	a, err := r.try("", "127.0.0.2") // 127.0.0.1 holds its four
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Client.CreatePermission(&net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 40000}); err == nil {
		t.Fatal("a permission towards 192.0.2.1 was granted on the rendezvous relay")
	}
}

// A relay being proved is not offered to apps: /turn leaves it out until the
// operator advertises it, and only the probe's question finds it.
func TestStagedRelayIsProbedButNotListed(t *testing.T) {
	r := newRelayRig(t, false)
	if _, err := relayprobe.Gateway(context.Background(), r.base, false); !errors.Is(err, relayprobe.ErrNoRelay) {
		t.Fatalf("an unadvertised relay was listed at /turn (err %v)", err)
	}
	res, err := relayprobe.Gateway(context.Background(), r.base, true)
	if err != nil || len(res) != 1 {
		t.Fatalf("the staged relay was not probed: %v %+v", err, res)
	}
}

// The relay is not a way to reach anything but another allocation: not the
// host itself, not the operator's network, not the internet.
func TestRelayReachesNothingButAllocations(t *testing.T) {
	r := newRelayRig(t, true)
	room := randomRoom()
	a, b := r.dial(t, room), r.dial(t, room)
	for _, ip := range []string{
		"127.0.0.1", "10.0.0.5", "192.168.1.1", "169.254.169.254", "100.64.0.1",
		"8.8.8.8", "203.0.113.7", "0.0.0.0", "255.255.255.255", "::1", "fe80::1",
		"::ffff:127.0.0.1", "64:ff9b::7f00:1",
		"198.18.255.200", // the relay's own range, but nobody's allocation
		"192.0.2.200",    // the member relay's range
	} {
		if err := a.Client.CreatePermission(&net.UDPAddr{IP: net.ParseIP(ip), Port: 53}); err == nil {
			t.Errorf("the relay granted a permission towards %s", ip)
		}
	}
	// A real address needs no permission to be useless: there is no socket.
	before := udpSockets()
	_, _ = a.Relay.WriteTo([]byte("x"), &net.UDPAddr{IP: net.IPv4(8, 8, 8, 8), Port: 53})
	if runtime.GOOS == "linux" && udpSockets() != before {
		t.Fatal("a UDP socket appeared")
	}
	// The live allocation of the same room is still reachable.
	if err := a.Client.CreatePermission(b.Relay.LocalAddr()); err != nil {
		t.Fatal(err)
	}
}

// A third client cannot put packets into a call it is not part of. With a
// credential for another room it cannot even open a permission towards the
// call's allocations. With a leaked credential for the call's own room it can,
// and still nothing arrives: an allocation hears only the addresses it has
// itself opened a permission to, from its own authenticated signalling.
func TestStrangerCannotInjectIntoAnAllocation(t *testing.T) {
	r := newRelayRig(t, true)
	room := randomRoom()
	a, b := r.dial(t, room), r.dial(t, room)
	pair(t, a, b)

	other := r.dial(t, "")
	if err := other.Client.CreatePermission(b.Relay.LocalAddr()); err == nil {
		t.Fatal("a client of another room opened a permission towards the call")
	}
	leaked := r.dial(t, room)
	if err := leaked.Client.CreatePermission(b.Relay.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		_, _ = other.Relay.WriteTo([]byte("injected"), b.Relay.LocalAddr())
		_, _ = leaked.Relay.WriteTo([]byte("injected"), b.Relay.LocalAddr())
	}
	_, _ = a.Relay.WriteTo([]byte("from the call"), b.Relay.LocalAddr())
	seen := false
	for _, m := range heard(b, time.Second) {
		if m == "injected" {
			t.Fatal("a stranger's packet reached an allocation that gave it no permission")
		}
		if m == "from the call" {
			seen = true
		}
	}
	if !seen {
		t.Fatal("the call's own packet did not arrive")
	}
}

// One allocation cannot send faster than its ceiling: the rest is dropped,
// not queued.
func TestRelayHoldsAnAllocationToItsRate(t *testing.T) {
	r := newRelayRig(t, true)
	room := randomRoom()
	a, b := r.dial(t, room), r.dial(t, room)
	pair(t, a, b)
	_, d0, _ := r.ts.sw.Stats()
	pkt := make([]byte, 1000)
	start := time.Now()
	// Four times the ceiling for a second. The relay reads a connection no
	// faster than turnInRate, so what is sent may be a while arriving: the
	// ceiling is judged over the time it took.
	for time.Since(start) < time.Second {
		_, _ = a.Relay.WriteTo(pkt, b.Relay.LocalAddr())
		time.Sleep(4 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	_, d1, dropped := r.ts.sw.Stats()
	carried, took := float64(d1-d0)*1000, time.Since(start).Seconds()
	// The ceiling for that long plus the bucket's burst, with slack for timing.
	if limit := turnAllocRate * (took + 0.6); carried > limit {
		t.Fatalf("carried %.0f bytes in %.1f s, ceiling %.0f a second", carried, took, float64(turnAllocRate))
	}
	if dropped == 0 {
		t.Fatal("nothing was dropped at several times the ceiling")
	}
}

// The self-check is not a start-up formality. A relay whose data plane goes
// dead under it leaves /turn at the next check, and comes back at the first
// check after it carries again.
func TestSelfCheckUnlistsADeadRelayAndListsItAgain(t *testing.T) {
	r := newRelayRig(t, true)
	if _, err := relayprobe.Gateway(context.Background(), r.base, false); err != nil {
		t.Fatalf("a proved relay is not listed: %v", err)
	}
	r.ts.sw.SetDown(true)
	r.ts.selfCheck(context.Background())
	for _, staged := range []bool{false, true} {
		if _, err := relayprobe.Gateway(context.Background(), r.base, staged); !errors.Is(err, relayprobe.ErrNoRelay) {
			t.Fatalf("a relay that failed its self-check is still listed (staged %v): %v", staged, err)
		}
	}
	r.ts.sw.SetDown(false)
	r.ts.selfCheck(context.Background())
	if _, err := relayprobe.Gateway(context.Background(), r.base, false); err != nil {
		t.Fatalf("a relay that carries again was not listed again: %v", err)
	}
}

// The money guard. Past the day's budget the relay takes no new allocation and
// leaves /turn; a call already up may finish up to a tenth over, and then
// nothing is carried until the day turns.
func TestDailyBudgetRefusesAllocationsAndUnlists(t *testing.T) {
	r := newRig(t, rigOpts{advertise: true})
	// What one probe costs the budget, measured under a budget nothing
	// reaches: every byte the relay writes for it, packet headers counted.
	r.ts.sw.SetDailyBudget(1 << 40)
	probe := func() error {
		user, pass, _ := r.ts.credentials(randomRoom())
		_, err := relayprobe.Carry(context.Background(), r.url, user, pass)
		return err
	}
	if err := probe(); err != nil {
		t.Fatal(err)
	}
	cost := r.ts.sw.Today()
	if min := int64(2 * 50 * (172 + turnWireOverhead)); cost < min {
		t.Fatalf("a probe that carries 100 datagrams of 172 bytes cost the budget %d bytes, under the %d of their payload and headers", cost, min)
	}
	room := randomRoom()
	x, y := r.dial(t, room), r.dial(t, room)
	pair(t, x, y)
	// A budget the next probe ends just past, inside the tenth over it.
	budget := (r.ts.sw.Today() + cost) * 20 / 21
	r.ts.sw.SetDailyBudget(budget)
	if err := probe(); err != nil {
		t.Fatalf("the relay did not carry inside its budget: %v", err)
	}
	if !r.ts.sw.OverBudget() {
		t.Fatalf("%d bytes written against a budget of %d, and not over it", r.ts.sw.Today(), budget)
	}
	for _, staged := range []bool{false, true} {
		if _, err := relayprobe.Gateway(context.Background(), r.base, staged); !errors.Is(err, relayprobe.ErrNoRelay) {
			t.Fatalf("a relay past its budget is still listed (staged %v): %v", staged, err)
		}
	}
	if e, err := r.try("", "127.0.0.1"); err == nil {
		e.Close()
		t.Fatal("a new allocation was granted past the budget")
	}
	// The call already up carries a little more, then nothing.
	const n = 400
	for i := 0; i < n; i++ {
		_, _ = x.Relay.WriteTo(make([]byte, 172), y.Relay.LocalAddr())
		time.Sleep(time.Millisecond)
	}
	got := len(heard(y, 500*time.Millisecond))
	if got == 0 || got >= n {
		t.Fatalf("%d of %d datagrams carried past the budget; want the few that fit in a tenth over it", got, n)
	}
	if over := r.ts.sw.Today(); over > budget+budget/10 {
		t.Fatalf("wrote %d bytes against a budget of %d: more than a tenth over", over, budget)
	}
}

func TestTurnBudgetSetting(t *testing.T) {
	if b, err := turnBudget(""); err != nil || b != 10e9 {
		t.Fatalf("default budget %d %v, want 10 GB", b, err)
	}
	if b, err := turnBudget("2.5"); err != nil || b != 2.5e9 {
		t.Fatalf("2.5 GB gave %d %v", b, err)
	}
	for _, bad := range []string{"0", "-1", "NaN", "Inf", "1e9", "ten", "0x10"} {
		if _, err := turnBudget(bad); err == nil {
			t.Errorf("CONCORD_TURN_DAILY_GB=%q accepted", bad)
		}
	}
}

// The failure of July 2026, rebuilt: a relay that authenticates, allocates and
// then delivers nothing between its allocations. Every check that stops at the
// allocation calls it healthy. The probe must not.
func TestProbeFailsARelayThatAllocatesAndCarriesNothing(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	ts := &turnServer{secret: "test-secret", public: "127.0.0.1", port: port, advertise: true}
	ts.healthy.Store(true) // whatever said so: a check that stopped short
	lf := logging.NewDefaultLoggerFactory()
	lf.DefaultLogLevel = logging.LogLevelDisabled
	srv, err := turn.NewServer(turn.ServerConfig{
		Realm:       "concord",
		AuthHandler: ts.auth,
		ListenerConfigs: []turn.ListenerConfig{{
			Listener:              ln,
			RelayAddressGenerator: blackHole{},
		}},
		LoggerFactory: lf,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	gw := httptest.NewServer(http.HandlerFunc(ts.handleTURNCreds))
	defer gw.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := relayprobe.Gateway(ctx, gw.URL, false)
	if err == nil {
		t.Fatalf("the probe passed a relay that carries nothing: %+v", res)
	}
	if len(res) != 1 || res[0].AtoB != 0 || res[0].BtoA != 0 {
		t.Fatalf("expected two good allocations and no datagram carried, got %+v (%v)", res, err)
	}
	if !strings.Contains(err.Error(), "authenticated and allocated twice") {
		t.Fatalf("the failure does not say what happened: %v", err)
	}
	// And the node's own self-check, pointed at it, does not list it.
	ts.checkURL = "turn:" + ln.Addr().String() + "?transport=tcp"
	ts.selfCheck(context.Background())
	if ts.listed(false) || ts.listed(true) {
		t.Fatal("a relay that carries nothing passed the self-check")
	}
}

// blackHole hands out real relayed sockets whose packets go nowhere, as a
// host does whose edge drops what the relay sends to its own public address.
type blackHole struct{}

func (blackHole) Validate() error { return nil }

func (blackHole) AllocatePacketConn(string, int) (net.PacketConn, net.Addr, error) {
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	// Advertised as a public address, like any relayed address.
	adv := &net.UDPAddr{IP: net.IPv4(203, 0, 113, 9), Port: c.LocalAddr().(*net.UDPAddr).Port}
	return dropWrites{c}, adv, nil
}

func (blackHole) AllocateConn(string, int) (net.Conn, net.Addr, error) {
	return nil, nil, syscall.ENOTSUP
}

type dropWrites struct{ net.PacketConn }

func (dropWrites) WriteTo(b []byte, _ net.Addr) (int, error) { return len(b), nil }

// How much the relay costs to run, for docs/CALL-RELAY.md. Not a test of
// anything: CONCORD_RELAY_BENCH=1 go test -run TestRelayCost -v ./cmd/rendezvous
func TestRelayCost(t *testing.T) {
	if os.Getenv("CONCORD_RELAY_BENCH") != "1" {
		t.Skip("set CONCORD_RELAY_BENCH=1")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	ts := &turnServer{secret: "test-secret", public: "127.0.0.1", port: port}
	if err := ts.start(ln, "concord"); err != nil {
		t.Fatal(err)
	}
	defer ts.server.Close()
	url := "turn:127.0.0.1:" + port + "?transport=tcp"

	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	g0 := runtime.NumGoroutine()
	const calls = 30
	var ends [][2]*relayprobe.End
	r := &relayRig{ts: ts, url: url, addr: ln.Addr().String()}
	for i := 0; i < calls; i++ {
		// Each call from an address of its own, under the per-address caps.
		user, pass, _ := ts.credentials(randomRoom())
		from := fmt.Sprintf("127.0.%d.%d", 1+i/200, 1+i%200)
		a, err := r.tryCred(user, pass, from, nil)
		if err != nil {
			t.Fatal(err)
		}
		b, err := r.tryCred(user, pass, from, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Client.CreatePermission(b.Relay.LocalAddr()); err != nil {
			t.Fatal(err)
		}
		if err := b.Client.CreatePermission(a.Relay.LocalAddr()); err != nil {
			t.Fatal(err)
		}
		ends = append(ends, [2]*relayprobe.End{a, b})
	}
	runtime.GC()
	runtime.ReadMemStats(&m1)
	t.Logf("%d calls held (%d allocations): heap +%.1f MB, %d goroutines; client and server halves both counted",
		calls, 2*calls, float64(m1.HeapAlloc-m0.HeapAlloc)/1e6, runtime.NumGoroutine()-g0)

	for _, load := range []struct {
		name string
		size int
		pps  int // per direction per call
		n    int // calls sending, kept under the relay's own ceilings
	}{{"voice, 50 packets/s of 160 B each way", 160, 50, calls}, {"voice and 300 kbit/s video, 85 packets/s of 700 B each way", 700, 85, 8}} {
		ends := ends[:load.n]
		_, _, drop0 := ts.sw.Stats()
		for _, pr := range ends {
			for _, e := range pr {
				go func(e *relayprobe.End) {
					buf := make([]byte, 2048)
					for {
						if _, _, err := e.Relay.ReadFrom(buf); err != nil {
							return
						}
					}
				}(e)
			}
		}
		var ru0, ru1 syscall.Rusage
		_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru0)
		_, d0, _ := ts.sw.Stats()
		const secs = 5
		tick := time.NewTicker(time.Second / time.Duration(load.pps))
		pkt := make([]byte, load.size)
		end := time.Now().Add(secs * time.Second)
		for time.Now().Before(end) {
			<-tick.C
			for _, pr := range ends {
				_, _ = pr[0].Relay.WriteTo(pkt, pr[1].Relay.LocalAddr())
				_, _ = pr[1].Relay.WriteTo(pkt, pr[0].Relay.LocalAddr())
			}
		}
		tick.Stop()
		_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru1)
		_, d1, drop1 := ts.sw.Stats()
		cpu := time.Duration(ru1.Utime.Nano()-ru0.Utime.Nano()) + time.Duration(ru1.Stime.Nano()-ru0.Stime.Nano())
		n := d1 - d0
		t.Log(fmt.Sprintf("%s, %d calls: %d datagrams relayed in %ds (%d dropped), %.1f%% of one core (clients included), %.1f us of CPU per datagram",
			load.name, load.n, n, secs, drop1-drop0, 100*cpu.Seconds()/secs, float64(cpu.Microseconds())/float64(n)))
		for _, pr := range ends {
			for _, e := range pr {
				_ = e.Relay.SetReadDeadline(time.Now())
			}
		}
		time.Sleep(100 * time.Millisecond)
		for _, pr := range ends {
			for _, e := range pr {
				_ = e.Relay.SetReadDeadline(time.Time{})
			}
		}
	}
}

// The load probe of proving step 3: pairs held at once, each in a room of its
// own, carrying voice. Half of one address's allocations in pairs fit; one
// pair more from the same address is refused, which is why the step runs it
// from several networks.
func TestHoldProbe(t *testing.T) {
	r := newRelayRig(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	fit := turnAllocsPerAddr / 2
	res, err := relayprobe.Hold(ctx, r.base, false, fit, 3*time.Second)
	if err != nil {
		t.Fatalf("%d pairs for three seconds: %v", fit, err)
	}
	for _, p := range res {
		if p.AtoB < p.Sent*9/10 || p.BtoA < p.Sent*9/10 || p.Sent != 150 {
			t.Fatalf("a pair lost more than a tenth: %+v", p)
		}
	}
	waitFor(t, "the held allocations to go", func() bool { return liveAllocs(r) == 0 })
	if _, err := relayprobe.Hold(ctx, r.base, false, fit+1, time.Second); err == nil {
		t.Fatalf("%d pairs from one address were held, past its %d allocations", fit+1, turnAllocsPerAddr)
	}
}
