package pagenet

// Tests of the 3a fix round 2 (FIXCHECK-3a-fable): the fix check's probes
// for N1, N2, N3, N4, N5 and N7 made tests, N6's table, and tests for the
// mutants that survived it (X-T3, X-T5, X-T26, X-A2).

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/control"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/pagestore"
)

// accepts is a connection gater that records every inbound TCP connection
// its host takes, before any handshake.
type accepts struct {
	mu   sync.Mutex
	from []string
}

func (a *accepts) InterceptPeerDial(peer.ID) bool               { return true }
func (a *accepts) InterceptAddrDial(peer.ID, ma.Multiaddr) bool { return true }
func (a *accepts) InterceptAccept(c network.ConnMultiaddrs) bool {
	a.mu.Lock()
	a.from = append(a.from, c.RemoteMultiaddr().String())
	a.mu.Unlock()
	return true
}
func (a *accepts) InterceptSecured(network.Direction, peer.ID, network.ConnMultiaddrs) bool {
	return true
}
func (a *accepts) InterceptUpgraded(network.Conn) (bool, control.DisconnectReason) { return true, 0 }
func (a *accepts) n() int                                                          { a.mu.Lock(); defer a.mu.Unlock(); return len(a.from) }

func tcpAddr(t *testing.T, addrs []ma.Multiaddr) ma.Multiaddr {
	t.Helper()
	for _, a := range addrs {
		if _, err := a.ValueForProtocol(ma.P_TCP); err == nil {
			return a
		}
	}
	t.Fatal("no TCP address")
	return nil
}

// TestRelayDialledAtListOnly (fix check 3a, N1; probe N1): a path that
// names the device's own relay id at another host's address is refused by
// New, and the other host takes no connection from the device, not when
// the path is given and not when sessions open. A path that names the
// relay by id alone, or at the address the list gives, reaches the store,
// dialling only the list's address.
func TestRelayDialledAtListOnly(t *testing.T) {
	w := newWorld(t)
	rec := &accepts{}
	author := testHost(t, libp2p.ConnectionGater(rec))
	at := tcpAddr(t, author.Addrs())
	text := fmt.Sprintf("%s/p2p/%s/p2p-circuit/p2p/%s", at, w.r.h.ID(), w.s.h.ID())
	p, err := ParsePath(text)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(t.TempDir(), p, w.r.list(), w.clk.Now); !errors.Is(err, ErrRelayNotListed) {
		t.Fatalf("the device's relay id at another host's address: %v", err)
	}

	idOnly, err := ParsePath(fmt.Sprintf("/p2p/%s/p2p-circuit/p2p/%s", w.r.h.ID(), w.s.h.ID()))
	if err != nil || len(idOnly.Relay.Addrs) != 0 {
		t.Fatalf("a path naming the relay by id: %v %v", idOnly, err)
	}
	for _, path := range []Path{idOnly, w.s.path(t, w.r)} {
		d, err := New(t.TempDir(), path, w.r.list(), w.clk.Now)
		if err != nil {
			t.Fatal(err)
		}
		if got := d.Path().Relay.Addrs; len(got) != 1 || !got[0].Equal(tcpAddr(t, w.r.h.Addrs())) {
			t.Fatalf("the relay is dialled at %v", got)
		}
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		rd, err := d.SocialScreenOpened(c)
		cancel()
		if err != nil {
			t.Fatalf("%v: %v", path, err)
		}
		rd.Close()
	}
	// A list address the device does not dial is not used; none left is
	// ErrRelayAddr.
	bad := []peer.AddrInfo{{ID: w.r.h.ID(), Addrs: []ma.Multiaddr{ma.StringCast("/ip4/10.0.0.5/tcp/4001")}}}
	if _, err := New(t.TempDir(), idOnly, bad, w.clk.Now); !errors.Is(err, ErrRelayAddr) {
		t.Fatalf("a list with no address the device dials: %v", err)
	}
	// A list address the device does not dial is left out; the others
	// are used.
	mixed := []peer.AddrInfo{{ID: w.r.h.ID(), Addrs: []ma.Multiaddr{ma.StringCast("/ip4/10.0.0.5/tcp/4001"), tcpAddr(t, w.r.h.Addrs())}}}
	d, err := New(t.TempDir(), idOnly, mixed, w.clk.Now)
	if err != nil {
		t.Fatalf("a list with one address the device dials: %v", err)
	}
	if got := d.Path().Relay.Addrs; len(got) != 1 || !got[0].Equal(tcpAddr(t, w.r.h.Addrs())) {
		t.Fatalf("the relay is dialled at %v", got)
	}
	time.Sleep(300 * time.Millisecond)
	if n := rec.n(); n != 0 {
		t.Fatalf("the other host took %d connection(s) from the device", n)
	}
}

// TestClockMissPauses (fix check 3a, N2; probe N2 and mutant X-T3): a store
// whose stated clock is ten minutes from the device's is asked once in the
// step, and then not again of the device's own accord, for the code's
// whole life: the way is paused (ErrClockPaused) until the person asks
// (RetryClock), and ends at the clockTries'th ask (ErrClockGaveUp), the
// state gone.
func TestClockMissPauses(t *testing.T) {
	storeClk := newClock()
	r := startRelay(t)
	s := startStore(t, r, storeClk)
	dev := &clock{t: storeClk.Now().Add(-10 * time.Minute)}
	d, err := New(t.TempDir(), s.path(t, r), r.list(), dev.Now)
	if err != nil {
		t.Fatal(err)
	}
	tr := traced(d)
	code, err := s.st.NewCode()
	if err != nil {
		t.Fatal(err)
	}
	exp, _ := pagestore.CodeExpiry(code)
	if err := d.StartToken(code, s.tk.Public().Bytes()); err != nil {
		t.Fatal(err)
	}
	a := newKey(t)
	next, _, err := d.TokenStep(tctx(t), a, 1, 2)
	if !errors.Is(err, pagestore.ErrStoreClock) || !next.IsZero() {
		t.Fatalf("the first step: %v %v", next, err)
	}
	if n := issues(tr); n != 1 {
		t.Fatalf("%d issue requests in the step, want 1", n)
	}
	// The code's whole life, a step every six hours: nothing asked.
	steps := 0
	for dev.Now().Unix() < exp-3600 {
		dev.Add(6 * time.Hour)
		storeClk.Add(6 * time.Hour)
		next, done, err := d.TokenStep(tctx(t), a, 1, 2)
		if done || !next.IsZero() || !errors.Is(err, ErrClockPaused) {
			t.Fatalf("paused, step %d: %v %v %v", steps, next, done, err)
		}
		steps++
	}
	if n := issues(tr); n != 1 || steps < 100 {
		t.Fatalf("%d issue requests over %d steps, want 1", n, steps)
	}
	if st, _ := d.loadState(); st == nil || st.Code != code || !st.ClockPaused || st.ClockAsks != 1 {
		t.Fatalf("the paused state: %+v", st)
	}
	dev.Set(storeClk.Now().Add(-10 * time.Minute))
	for i := 2; i <= clockTries; i++ {
		if err := d.RetryClock(); err != nil {
			t.Fatal(err)
		}
		_, _, err := d.TokenStep(tctx(t), a, 1, 2)
		if n := issues(tr); n != i {
			t.Fatalf("ask %d: %d issue requests", i, n)
		}
		if i < clockTries {
			if !errors.Is(err, pagestore.ErrStoreClock) {
				t.Fatalf("ask %d: %v", i, err)
			}
			continue
		}
		if !errors.Is(err, ErrClockGaveUp) || !errors.Is(err, pagestore.ErrStoreClock) {
			t.Fatalf("ask %d: %v", i, err)
		}
	}
	if st, err := d.loadState(); st != nil || err != nil {
		t.Fatalf("the state outlived the last ask: %+v %v", st, err)
	}
	if err := d.RetryClock(); !errors.Is(err, ErrNoToken) {
		t.Fatalf("RetryClock with nothing on the way: %v", err)
	}
	if issues(tr) != clockTries {
		t.Fatal("asked past clockTries")
	}
	// RetryClock on a way that is not paused changes nothing.
	w := newWorld(t)
	if err := w.d.StartToken(w.code(t), nil); err != nil {
		t.Fatal(err)
	}
	before, _ := w.d.loadState()
	if err := w.d.RetryClock(); err != nil {
		t.Fatal(err)
	}
	if after, _ := w.d.loadState(); after.FetchAt != before.FetchAt || after.RetryAt != before.RetryAt {
		t.Fatalf("RetryClock moved a way not paused: %+v %+v", before, after)
	}
}

// ls is the names in dir.
func ls(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

// TestLockNamesNoStore (fix check 3a, N3; probe N3): once the way is over,
// spent or cancelled, the directory holds only token.lock, which names no
// store; one lock serves every store in the directory.
func TestLockNamesNoStore(t *testing.T) {
	w := newWorld(t)
	buyAndSpend(t, w.d, w.clk, w.code(t), newOwner(t, w.s.h.ID()).A)
	if got := ls(t, w.d.dir); len(got) != 1 || got[0] != lockName {
		t.Fatalf("after a spent token: %v", got)
	}
	w2 := newWorld(t)
	if err := w2.d.StartToken(w2.code(t), nil); err != nil {
		t.Fatal(err)
	}
	if err := w2.d.CancelToken(); err != nil {
		t.Fatal(err)
	}
	if got := ls(t, w2.d.dir); len(got) != 1 || got[0] != lockName {
		t.Fatalf("after a cancelled code: %v", got)
	}
	other := startStore(t, w.r, w.clk)
	d2, err := New(w.d.dir, other.path(t, w.r), w.r.list(), w.clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := w.d.lock()
	if err != nil {
		t.Fatal(err)
	}
	if err := d2.StartToken(w.code(t), nil); !errors.Is(err, ErrTokenBusy) {
		t.Fatalf("another store's way under the directory's lock: %v", err)
	}
	unlock()
}

// TestRefusalNotAboutTheCode (fix check 3a, N4; probe N4): a store out of
// its day's `issue` budget refuses a good code; the code is kept and asked
// again after a back-off, and a day later buys its token.
func TestRefusalNotAboutTheCode(t *testing.T) {
	clk := newClock()
	r := startRelay(t)
	// An `issue` budget (a thousandth of the day's egress) that pays for
	// one signature a day.
	s := startStoreWith(t, r, clk, func(c *pagestore.Config) { c.DailyBytes = 300_000 })
	key := s.tk.Public().Bytes()
	mk := func() *Device {
		d, err := New(t.TempDir(), s.path(t, r), r.list(), clk.Now)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	code1, _ := s.st.NewCode()
	code2, _ := s.st.NewCode()
	a, b := mk(), mk()
	if err := a.StartToken(code1, key); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.TokenStep(tctx(t), newKey(t), 1, 2); err != nil {
		t.Fatalf("the first device: %v", err)
	}
	if err := b.StartToken(code2, key); err != nil {
		t.Fatal(err)
	}
	next, _, err := b.TokenStep(tctx(t), newKey(t), 1, 2)
	if errors.Is(err, ErrCodeRefused) || !errors.Is(err, pagestore.ErrRefused) {
		t.Fatalf("out of budget: %v", err)
	}
	if st, _ := b.loadState(); st == nil || st.Code != code2 || st.CodeRefused != 1 {
		t.Fatalf("the code after one refusal: %+v", st)
	}
	if next.Before(clk.Now().Add(time.Minute)) {
		t.Fatalf("asked again %s later", next.Sub(clk.Now()))
	}
	clk.Add(24 * time.Hour)
	if _, _, err := b.TokenStep(tctx(t), newKey(t), 1, 2); err != nil {
		t.Fatalf("a day later: %v", err)
	}
	if st, _ := b.loadState(); st == nil || st.Token == nil {
		t.Fatal("no token a day later")
	}
}

// TestDamagedCounters (fix check 3a, N5; probe N5): a state file whose
// counters are negative is ErrStateDamaged, from loadState and TokenStep,
// with no panic; CancelToken removes it.
func TestDamagedCounters(t *testing.T) {
	w := newWorld(t)
	code := w.code(t)
	exp, _ := pagestore.CodeExpiry(code)
	over, cancel := context.WithCancel(context.Background())
	cancel()
	for _, bad := range []tokenState{{Fails: -3}, {Refused: -1}, {CodeRefused: -1}, {ClockAsks: -1}} {
		bad.Store, bad.Code, bad.CodeExp, bad.FetchAt = w.d.path.Store.String(), code, exp, 1
		if err := w.d.saveState(&bad); err != nil {
			t.Fatal(err)
		}
		if _, err := w.d.loadState(); !errors.Is(err, ErrStateDamaged) {
			t.Fatalf("%+v: %v", bad, err)
		}
		var pv any
		var serr error
		func() {
			defer func() { pv = recover() }()
			_, _, serr = w.d.TokenStep(over, newKey(t), 1, 2)
		}()
		if pv != nil || !errors.Is(serr, ErrStateDamaged) {
			t.Fatalf("%+v: panic %v, error %v", bad, pv, serr)
		}
		if err := w.d.CancelToken(); err != nil {
			t.Fatal(err)
		}
	}
}

// FuzzLoadState (fix check 3a, N5): whatever the state file holds,
// loadState does not panic, takes no negative counter, and a step on what
// it takes (its context over, so nothing reaches a network) does not
// panic.
func FuzzLoadState(f *testing.F) {
	store := "12D3KooWChKDhNU1JQ9EDDxv977DF8nnenYWu72Nhhnh6rwVTtyW"
	relay := "12D3KooWP4mZoad6AJ5EFrxZvqmfftFCU2GQHWuzyNgF1TdJ8Y2Z"
	for _, seed := range []string{
		`{"store":"` + store + `","code":"CS2-X","code_exp":99999999999,"fetch_at":1,"fails":-3}`,
		`{"store":"` + store + `","code":"CS2-X","code_exp":99999999999,"fetch_at":1,"fails":9223372036854775807}`,
		`{"store":"` + store + `","code":"CS2-X","code_exp":1,"issue_at":1,"key":"AAAA","clock_asks":2,"clock_paused":true}`,
		`{"store":"` + store + `","token":"AAAA","period":1,"spend_at":1,"refused":-1}`,
		`{"store":"` + store + `","token":"AAAA","period":4294967295,"spend_at":-9}`,
		`{"store":"` + store + `","code_refused":2,"retry_at":-1}`,
		`{"store":"x"}`, `{`, ``, `null`, `[]`,
	} {
		f.Add([]byte(seed))
	}
	p, err := parsePath(fmt.Sprintf("/ip4/127.0.0.1/tcp/9/p2p/%s/p2p-circuit/p2p/%s", relay, store), true)
	if err != nil {
		f.Fatal(err)
	}
	now := newClock().Now()
	over, cancel := context.WithCancel(context.Background())
	cancel()
	f.Fuzz(func(t *testing.T, b []byte) {
		d, err := New(t.TempDir(), p, []peer.AddrInfo{p.Relay}, func() time.Time { return now })
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(d.statePath(), b, 0o600); err != nil {
			t.Fatal(err)
		}
		st, err := d.loadState()
		if err == nil && st != nil && (st.Fails < 0 || st.Refused < 0 || st.CodeRefused < 0 || st.ClockAsks < 0) {
			t.Fatalf("a negative counter taken: %+v", st)
		}
		_, _, _ = d.TokenStep(over, newKey(t), 1, 2)
	})
}

// TestWaitsBeforeCodeEnds (fix check 3a, N7; probe N7): a code with twenty
// minutes left has its key's fetch within the first third of them, and a
// fetch that fails near the end is tried again before the end.
func TestWaitsBeforeCodeEnds(t *testing.T) {
	w := newWorld(t)
	code := w.code(t)
	exp, _ := pagestore.CodeExpiry(code)
	w.clk.Set(time.Unix(exp, 0).Add(-20 * time.Minute))
	limit := w.clk.Now().Add(20 * time.Minute / 3).Unix()
	for i := 0; i < 200; i++ {
		d, err := New(t.TempDir(), w.d.path, w.r.list(), w.clk.Now)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.StartToken(code, nil); err != nil {
			t.Fatal(err)
		}
		st, _ := d.loadState()
		if st.FetchAt > limit || st.FetchAt < w.clk.Now().Unix() {
			t.Fatalf("draw %d: the fetch %s after the code, %ds before its end", i, time.Unix(st.FetchAt, 0).Sub(w.clk.Now()), exp-st.FetchAt)
		}
	}
	for _, left := range []time.Duration{2 * time.Second, time.Minute, 20 * time.Minute, 90 * time.Minute} {
		now := time.Unix(exp, 0).Add(-left)
		at, err := fetchTime(now, exp)
		if err != nil || at.Before(now) || at.Unix() >= exp {
			t.Fatalf("%s left: the fetch at %s, %v", left, at.Sub(now), err)
		}
	}
	// The issue is by halfway from its fetch to the code's end.
	for i := 0; i < 100; i++ {
		now := time.Unix(exp, 0).Add(-90 * time.Minute)
		is, err := issueTime(now, exp)
		if err != nil || is.Before(now) || is.After(now.Add(45*time.Minute)) {
			t.Fatalf("the issue %s after its fetch, 90 minutes left: %v", is.Sub(now), err)
		}
	}
	// Failures near the end: every next try before it.
	if err := w.d.StartToken(code, nil); err != nil {
		t.Fatal(err)
	}
	over, cancel := context.WithCancel(context.Background())
	cancel()
	st, _ := w.d.loadState()
	w.clk.Set(time.Unix(st.FetchAt, 0))
	for i := 0; i < 12; i++ {
		next, _, err := w.d.TokenStep(over, newKey(t), 1, 2)
		if errors.Is(err, ErrCodeExpired) {
			break
		}
		if err == nil || next.Unix() >= exp || next.Before(w.clk.Now()) {
			t.Fatalf("failure %d: next try %s before the end: %v", i, time.Unix(exp, 0).Sub(next), err)
		}
		w.clk.Set(next.Add(time.Second))
	}
}

// publicByOracle is the address rule written again, apart from
// relayAddrOK and with the net package's types: a TCP port that is not 0,
// IPv4 (or IPv4 mapped into IPv6) outside every special-purpose range of
// RFC 6890 but the documentation ones, IPv6 inside 2000::/3 and outside
// 6to4 and Teredo.
func publicByOracle(ip net.IP, port int) bool {
	if port <= 0 || port > 65535 || ip == nil {
		return false
	}
	in := func(cidrs ...string) bool {
		for _, c := range cidrs {
			_, n, err := net.ParseCIDR(c)
			if err != nil {
				panic(err)
			}
			if n.Contains(ip) {
				return true
			}
		}
		return false
	}
	if ip.To4() != nil {
		return !in("0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
			"192.0.0.0/24", "192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/4", "240.0.0.0/4")
	}
	return in("2000::/3") && !in("2002::/16", "2001::/32")
}

// oracleOn reads /ip4|ip6/<ip>/tcp/<port> as text, apart from relayAddrOK.
func oracleOn(a ma.Multiaddr) bool {
	parts := strings.Split(a.String(), "/")
	if len(parts) != 5 || parts[0] != "" || (parts[1] != "ip4" && parts[1] != "ip6") || parts[3] != "tcp" {
		return false
	}
	port, err := strconv.Atoi(parts[4])
	if err != nil {
		return false
	}
	return publicByOracle(net.ParseIP(parts[2]), port)
}

// TestRelayAddressRule (fix check 3a, N6; probe N6, mutant X-A2): what the
// relay address rule refuses that is not the public internet, and what it
// takes; the table agrees with the oracle too.
func TestRelayAddressRule(t *testing.T) {
	r, s := mustKeyID(t).String(), mustKeyID(t).String()
	tail := "/p2p/" + r + "/p2p-circuit/p2p/" + s
	for _, c := range []struct {
		addr string
		ok   bool
	}{
		{"/ip4/0.0.0.1/tcp/1", false},
		{"/ip4/192.0.0.8/tcp/1", false},
		{"/ip4/198.18.0.1/tcp/1", false},
		{"/ip4/198.19.255.254/tcp/1", false},
		{"/ip4/240.0.0.1/tcp/1", false},
		{"/ip4/255.255.255.255/tcp/1", false},
		{"/ip6/::ffff:10.0.0.5/tcp/1", false},
		{"/ip6/::ffff:100.64.0.1/tcp/1", false},
		{"/ip6/::ffff:198.18.0.1/tcp/1", false},
		{"/ip6/::ffff:203.0.113.7/tcp/1", true},
		{"/ip6/64:ff9b::a00:5/tcp/1", false},
		{"/ip6/64:ff9b::7f00:1/tcp/1", false},
		{"/ip6/64:ff9b:1::a00:5/tcp/1", false},
		{"/ip6/::7f00:1/tcp/1", false},
		{"/ip6/::a00:5/tcp/1", false},
		{"/ip6/2002:a00:5::1/tcp/1", false},
		{"/ip6/2001:0:a00:5::1/tcp/1", false},
		{"/ip6/fec0::1/tcp/1", false},
		{"/ip6/ff02::1/tcp/1", false},
		{"/ip4/203.0.113.7/tcp/0", false},
		{"/ip6/2001:db8::7/tcp/0", false},
		{"/ip4/203.0.113.7/tcp/1", true},
		{"/ip4/203.0.113.7/tcp/65535", true},
		{"/ip4/1.1.1.1/tcp/443", true},
		{"/ip4/198.17.255.255/tcp/1", true},
		{"/ip4/198.20.0.1/tcp/1", true},
		{"/ip4/223.255.255.254/tcp/1", true},
		{"/ip6/2001:db8::7/tcp/1", true},
		{"/ip6/2003::1/tcp/1", true},
		{"/ip6/2001:1::1/tcp/1", true},
		{"/ip6/3fff::1/tcp/1", true},
		{"/ip6/4000::1/tcp/1", false},
	} {
		_, err := parsePath(c.addr+tail, false)
		if c.ok != (err == nil) {
			t.Errorf("%s: %v", c.addr, err)
		}
		if !c.ok && err != nil && !errors.Is(err, ErrRelayAddr) {
			t.Errorf("%s: %v", c.addr, err)
		}
		if got := oracleOn(ma.StringCast(c.addr)); got != c.ok {
			t.Errorf("the oracle says %v for %s", got, c.addr)
		}
	}
}

// FuzzRelayAddr (fix check 3a, N6): relayAddrOK agrees with the oracle on
// every IPv4 and IPv6 address and port.
func FuzzRelayAddr(f *testing.F) {
	for _, s := range []string{"203.0.113.7", "198.18.0.1", "64:ff9b::a00:5", "::ffff:100.64.0.1", "2002::1", "2001::1", "fec0::1", "::7f00:1", "2001:db8::1"} {
		f.Add([]byte(net.ParseIP(s)), uint16(1))
	}
	f.Add([]byte{203, 0, 113, 7}, uint16(0))
	f.Fuzz(func(t *testing.T, raw []byte, port uint16) {
		var proto string
		switch len(raw) {
		case 4:
			proto = "ip4"
		case 16:
			proto = "ip6"
		default:
			return
		}
		ip := net.IP(raw)
		text := fmt.Sprintf("/%s/%s/tcp/%d", proto, ip, port)
		a, err := ma.NewMultiaddr(text)
		if err != nil {
			return
		}
		want := publicByOracle(ip, int(port))
		if got := relayAddrOK(a, false) == nil; got != want {
			t.Fatalf("%s: relayAddrOK %v, the oracle %v", text, got, want)
		}
	})
}
