package main

// What the security review of slices 1 and 2 added (docs/CALL-RELAY.md, "The
// review"): a ceiling on connections, a budget of answers after
// authentication, a rate of new allocations per address, and a daily budget
// that counts what the relay writes.

import (
	"net"
	"testing"
	"time"

	"github.com/pion/stun/v3"

	"github.com/ZahakJ/concord/internal/relayprobe"
)

// The relay holds a fixed number of connections whatever addresses they come
// from. At the ceiling a new connection takes the place of the oldest one that
// has not authenticated; when all have, it is refused, and the relay goes on
// accepting afterwards.
func TestConnectionCeiling(t *testing.T) {
	const max = 4
	r := newRig(t, rigOpts{advertise: true, noCheck: true, maxConns: max})
	first, ok := bindingConn(t, r, "127.0.8.1", nil)
	if !ok {
		t.Fatal("the first connection was not answered")
	}
	for _, from := range []string{"127.0.8.2", "127.0.8.3", "127.0.8.4", "127.0.8.5"} {
		if _, ok := bindingConn(t, r, from, nil); !ok {
			t.Fatalf("a connection from %s was not answered with unauthenticated connections to make way", from)
		}
	}
	if err := readSTUN(first, 2*time.Second); err == nil || isTimeout(err) {
		t.Fatalf("the oldest unauthenticated connection was not cut for the fifth: %v", err)
	}

	var ends []*relayprobe.End
	for _, from := range []string{"127.0.8.11", "127.0.8.12", "127.0.8.13", "127.0.8.14"} {
		e, err := r.try("", from)
		if err != nil {
			t.Fatalf("an allocation from %s: %v", from, err)
		}
		t.Cleanup(e.Close)
		ends = append(ends, e)
	}
	if liveAllocs(r) != max {
		t.Fatalf("%d allocations live, want %d: an authenticated connection made way", liveAllocs(r), max)
	}
	if _, ok := bindingConn(t, r, "127.0.8.20", nil); ok {
		t.Fatal("a connection past the ceiling was served while every other had authenticated")
	}
	if liveAllocs(r) != max {
		t.Fatal("an authenticated connection was cut for a newcomer")
	}
	ends[0].Close()
	waitFor(t, "a connection to be served once one has left", func() bool {
		_, ok := bindingConn(t, r, "127.0.8.21", nil)
		return ok
	})
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

// A credential is free to anyone, so authenticating does not buy unlimited
// answers: a connection that goes on asking is cut, and its allocation goes.
func TestAuthenticatedAnswerBudget(t *testing.T) {
	r := newRelayRig(t, true)
	user, pass, _ := r.ts.credentials(randomRoom())
	c, err := (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP("127.0.10.1")}}).Dial("tcp", r.addr)
	if err != nil {
		t.Fatal(err)
	}
	e, err := relayprobe.DialConn(c, user, pass)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ask := func(n int) {
		m := stun.MustBuild(stun.TransactionID, stun.BindingRequest)
		var b []byte
		for i := 0; i < n; i++ {
			b = append(b, m.Raw...)
		}
		_, _ = c.Write(b)
	}
	ask(int(turnAuthedAnswerBurst) / 2)
	time.Sleep(300 * time.Millisecond)
	if liveAllocs(r) != 1 {
		t.Fatal("a connection inside its budget of answers was cut")
	}
	ask(4 * int(turnAuthedAnswerBurst))
	waitFor(t, "a connection past its budget of answers to be cut", func() bool { return liveAllocs(r) == 0 })
}

// One address begins allocations at a bounded rate, whatever it holds at
// once; another address is not held to it.
func TestAllocationsBeginAtARatePerAddress(t *testing.T) {
	r := newRelayRig(t, true)
	for i := 0; i < int(turnAllocBurstPerAddr); i++ {
		e, err := r.try("", "127.0.9.1")
		if err != nil {
			t.Fatalf("allocation %d from one address: %v", i+1, err)
		}
		e.Close()
		waitFor(t, "the allocation to go", func() bool { return liveAllocs(r) == 0 })
	}
	if e, err := r.try("", "127.0.9.1"); err == nil {
		e.Close()
		t.Fatalf("allocation %d in a row from one address was granted", int(turnAllocBurstPerAddr)+1)
	}
	e, err := r.try("", "127.0.9.2")
	if err != nil {
		t.Fatalf("another address was refused: %v", err)
	}
	e.Close()
}

// The budget counts what the relay writes, not what a datagram carries: a
// five-byte datagram costs its framing and its packet headers. (Five, because
// pion's stream framing holds back a frame shorter than nine bytes until the
// next one arrives.)
func TestBudgetCountsWhatIsWritten(t *testing.T) {
	r := newRelayRig(t, true)
	r.ts.sw.SetDailyBudget(1 << 40)
	room := randomRoom()
	x, y := r.dial(t, room), r.dial(t, room)
	pair(t, x, y)
	before := r.ts.sw.Today()
	const n = 50
	for i := 0; i < n; i++ {
		_, _ = x.Relay.WriteTo([]byte{byte(i), 2, 3, 4, 5}, y.Relay.LocalAddr())
		time.Sleep(2 * time.Millisecond)
	}
	if got := len(heard(y, 500*time.Millisecond)); got != n {
		t.Fatalf("%d of %d five-byte datagrams arrived", got, n)
	}
	if spent := r.ts.sw.Today() - before; spent < n*(turnWireOverhead+9) {
		t.Fatalf("%d five-byte datagrams cost the budget %d bytes; each is at least %d on the wire", n, spent, turnWireOverhead+9)
	}
}

// Behind the edge, a connection with no PROXY header from anywhere but the
// node itself is refused and said so: it means the service was declared
// without its handler, and every client is being refused while the self-check
// passes.
func TestHeaderlessConnectionBehindTheEdgeIsReported(t *testing.T) {
	r := newRig(t, rigOpts{advertise: true, trustProxy: true, self: func(ip net.IP) bool { return ip.Equal(net.IPv4(127, 0, 0, 1)) }})
	if r.ts.noProxyAt.Load() != 0 {
		t.Fatal("the self-check was reported as a connection without the header")
	}
	if _, ok := bindingConn(t, r, "127.0.11.1", nil); ok {
		t.Fatal("a connection without the edge's header was served")
	}
	waitFor(t, "the refusal to be reported", func() bool { return r.ts.noProxyAt.Load() != 0 })
}

// A few addresses at their own cap could fill the whole table: eight
// addresses holding turnConnsPerAddr each was every connection the relay
// would take, and with credentials free to anyone everybody else was refused
// for as long as they cared to hold them. At the ceiling a newcomer now takes
// the place of the oldest connection of the address holding the most, when
// that address holds more than the newcomer's would; an address that gave a
// connection up cannot take it straight back, and among addresses holding
// one each the newcomer is still refused (TestConnectionCeiling). Two
// newcomers at once both get in.
func TestFewAddressesCannotFillTheConnectionTable(t *testing.T) {
	const max = 8
	r := newRig(t, rigOpts{advertise: true, noCheck: true, maxConns: max})
	var heavy []*relayprobe.End
	for i := 0; i < max; i++ {
		from := "127.0.12.1" // five
		if i >= 5 {
			from = "127.0.12.2" // three
		}
		e, err := r.try("", from)
		if err != nil {
			t.Fatalf("allocation %d from %s: %v", i+1, from, err)
		}
		t.Cleanup(e.Close)
		heavy = append(heavy, e)
	}
	if liveAllocs(r) != max {
		t.Fatalf("%d allocations live, want %d", liveAllocs(r), max)
	}
	// Two newcomers at once: the second must not take the first's place
	// while the first is still being judged.
	errs := make(chan error, 2)
	for _, from := range []string{"127.0.12.3", "127.0.12.4"} {
		go func(from string) {
			e, err := r.try("", from)
			if err == nil {
				t.Cleanup(e.Close)
			}
			errs <- err
		}(from)
	}
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("a newcomer was refused while two addresses held the whole table: %v", err)
		}
	}
	waitFor(t, "the heaviest address's oldest connections to make way", func() bool { return liveAllocs(r) == max })
	for _, from := range []string{"127.0.12.1", "127.0.12.2"} {
		if e, err := r.try("", from); err == nil {
			e.Close()
			t.Fatalf("%s took a place back at the ceiling", from)
		}
	}
	if liveAllocs(r) != max {
		t.Fatalf("%d allocations live, want %d", liveAllocs(r), max)
	}
}

// A newcomer past the ceiling takes a place only once it has authenticated:
// one that never sends a credential, or sends a wrong one, cuts nobody. It
// cut the heaviest address's oldest connection as soon as its own address was
// read, before it had shown it could authenticate.
func TestNewcomerPastTheCeilingCutsNobodyUntilItAuthenticates(t *testing.T) {
	const max = 8
	r := newRig(t, rigOpts{advertise: true, noCheck: true, maxConns: max})
	for i := 0; i < max; i++ {
		from := "127.0.13.1" // five
		if i >= 5 {
			from = "127.0.13.2" // three
		}
		e, err := r.try("", from)
		if err != nil {
			t.Fatalf("allocation %d from %s: %v", i+1, from, err)
		}
		t.Cleanup(e.Close)
	}
	if liveAllocs(r) != max {
		t.Fatalf("%d allocations live, want %d", liveAllocs(r), max)
	}
	// Three that say only where they come from.
	for _, from := range []string{"127.0.13.3", "127.0.13.4", "127.0.13.5"} {
		bindingConn(t, r, from, nil)
	}
	// One with a credential that does not check.
	user, _, _ := r.ts.credentials(randomRoom())
	if e, err := r.tryCred(user, "not-the-password", "127.0.13.6", nil); err == nil {
		e.Close()
		t.Fatal("a wrong credential was taken")
	}
	time.Sleep(300 * time.Millisecond)
	if n := liveAllocs(r); n != max {
		t.Fatalf("%d allocations live, want %d: a newcomer that had not authenticated cut one", n, max)
	}
	if n := r.ts.conns.count(limitKey(net.ParseIP("127.0.13.1"))); n != 5 {
		t.Fatalf("the heaviest address holds %d connections, want 5", n)
	}
	// One that authenticates still gets its place.
	e, err := r.try("", "127.0.13.7")
	if err != nil {
		t.Fatalf("an authenticated newcomer was refused: %v", err)
	}
	t.Cleanup(e.Close)
	waitFor(t, "the heaviest address's oldest connection to make way", func() bool {
		return r.ts.conns.count(limitKey(net.ParseIP("127.0.13.1"))) == 4
	})
	if n := liveAllocs(r); n != max {
		t.Fatalf("%d allocations live, want %d", n, max)
	}
}
