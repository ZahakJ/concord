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
	base string // the gateway
}

func newRelayRig(t *testing.T, advertise bool) *relayRig {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	ts := &turnServer{secret: "test-secret", public: "127.0.0.1", port: port, advertise: advertise}
	if err := ts.start(ln, "concord"); err != nil {
		t.Fatal(err)
	}
	gw := httptest.NewServer(http.HandlerFunc(ts.handleTURNCreds))
	t.Cleanup(func() { gw.Close(); _ = ts.server.Close(); ts.sw.Close() })
	return &relayRig{ts: ts, url: "turn:127.0.0.1:" + port + "?transport=tcp", base: gw.URL}
}

func (r *relayRig) dial(t *testing.T) *relayprobe.End {
	t.Helper()
	user, pass, _ := r.ts.credentials()
	e, err := relayprobe.Dial(context.Background(), r.url, user, pass)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	return e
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
	a, b := r.dial(t), r.dial(t)
	for _, ip := range []string{
		"127.0.0.1", "10.0.0.5", "192.168.1.1", "169.254.169.254", "100.64.0.1",
		"8.8.8.8", "203.0.113.7",
		"192.0.2.200", // the relay's own range, but nobody's allocation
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
	// The live allocation is still reachable.
	if err := a.Client.CreatePermission(b.Relay.LocalAddr()); err != nil {
		t.Fatal(err)
	}
}

// A third client cannot put packets into a call it is not part of: an
// allocation hears only the addresses it has itself opened a permission to,
// and it opens them from its own authenticated signalling.
func TestStrangerCannotInjectIntoAnAllocation(t *testing.T) {
	r := newRelayRig(t, true)
	a, b, stranger := r.dial(t), r.dial(t), r.dial(t)
	if err := a.Client.CreatePermission(b.Relay.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	if err := b.Client.CreatePermission(a.Relay.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	if err := stranger.Client.CreatePermission(b.Relay.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 8)
	go func() {
		buf := make([]byte, 1500)
		for {
			_ = b.Relay.SetReadDeadline(time.Now().Add(2 * time.Second))
			n, _, err := b.Relay.ReadFrom(buf)
			if err != nil {
				close(got)
				return
			}
			got <- string(buf[:n])
		}
	}()
	for i := 0; i < 5; i++ {
		_, _ = stranger.Relay.WriteTo([]byte("injected"), b.Relay.LocalAddr())
	}
	_, _ = a.Relay.WriteTo([]byte("from the call"), b.Relay.LocalAddr())
	seen := false
	for m := range got {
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
	a, b := r.dial(t), r.dial(t)
	if err := a.Client.CreatePermission(b.Relay.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	if err := b.Client.CreatePermission(a.Relay.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	_, d0, _ := r.ts.sw.Stats()
	pkt := make([]byte, 1000)
	start := time.Now()
	for time.Since(start) < time.Second {
		for i := 0; i < 20; i++ {
			_, _ = a.Relay.WriteTo(pkt, b.Relay.LocalAddr())
		}
		time.Sleep(2 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	_, d1, dropped := r.ts.sw.Stats()
	carried := float64(d1-d0) * 1000
	// A second at the ceiling plus the bucket's burst, with slack for timing.
	if limit := turnAllocRate * 1.6; carried > limit {
		t.Fatalf("carried %.0f bytes in a second, ceiling %.0f", carried, float64(turnAllocRate))
	}
	if dropped == 0 {
		t.Fatal("nothing was dropped at several times the ceiling")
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
	lf := logging.NewDefaultLoggerFactory()
	lf.DefaultLogLevel = logging.LogLevelDisabled
	srv, err := turn.NewServer(turn.ServerConfig{
		Realm:       "concord",
		AuthHandler: turn.NewLongTermAuthHandler(ts.secret, lf.NewLogger("turn")),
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
	user, pass, _ := ts.credentials()

	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	g0 := runtime.NumGoroutine()
	const calls = 30
	var ends [][2]*relayprobe.End
	for i := 0; i < calls; i++ {
		a, err := relayprobe.Dial(context.Background(), url, user, pass)
		if err != nil {
			t.Fatal(err)
		}
		b, err := relayprobe.Dial(context.Background(), url, user, pass)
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
