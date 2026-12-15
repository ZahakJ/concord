package mediarelay

import (
	"net"
	"runtime"
	"testing"
	"time"
)

// The member relay and the rendezvous relay draw from ranges that never meet,
// however far either pool turns.
func TestPoolsNeverOverlap(t *testing.T) {
	for n := uint32(0); n < 3*testNet1Hosts; n++ {
		ip := poolMember.ip(n)
		if !poolMember.has(ip) || poolRendezvous.has(ip) {
			t.Fatalf("member address %d is %s", n, ip)
		}
	}
	for _, n := range []uint32{0, 1, 253, 254, 255, 65535, benchSpace - 1, benchSpace, benchSpace + 1, 1 << 31} {
		ip := poolRendezvous.ip(n)
		if !poolRendezvous.has(ip) || poolMember.has(ip) || ip.Equal(net.IPv4(198, 18, 0, 0)) {
			t.Fatalf("rendezvous address %d is %s", n, ip)
		}
	}
	for _, ip := range []string{"192.0.2.0", "192.0.2.255", "198.18.0.0", "198.20.0.1", "10.0.0.1", "::1"} {
		if poolMember.has(net.ParseIP(ip)) || poolRendezvous.has(net.ParseIP(ip)) {
			t.Errorf("%s is taken for a relayed address", ip)
		}
	}
	// A member relay's switch never hands out a rendezvous address, nor the
	// reverse, after any number of allocations.
	m := newSwitch(func() float64 { return 1e6 }, nil)
	r := NewSwitch(64, 1e6, 1e6).sw
	for i := 0; i < 600; i++ {
		a, err := m.alloc()
		if err != nil {
			t.Fatal(err)
		}
		if !poolMember.has(a.addr.IP) {
			t.Fatalf("member relay allocated %s", a.addr.IP)
		}
		_ = a.Close()
		b, err := r.alloc()
		if err != nil {
			t.Fatal(err)
		}
		if !poolRendezvous.has(b.addr.IP) {
			t.Fatalf("rendezvous relay allocated %s", b.addr.IP)
		}
		_ = b.Close()
	}
}

var (
	ownerA = &net.TCPAddr{IP: net.IPv4(198, 51, 100, 1), Port: 1000}
	ownerB = &net.TCPAddr{IP: net.IPv4(198, 51, 100, 2), Port: 1000}
	ownerC = &net.TCPAddr{IP: net.IPv4(198, 51, 100, 3), Port: 1000}
)

// reserved takes a reservation and an allocation for owner in room, bound.
func reserved(t *testing.T, s *Switch, owner net.Addr, room string) *memPC {
	t.Helper()
	if !s.Reserve(owner, room, room, 4, owner.String(), 4) {
		t.Fatalf("reserve %s in %s refused", owner, room)
	}
	c, err := s.sw.alloc()
	if err != nil {
		t.Fatal(err)
	}
	if !s.Bind(owner, c.addr, time.Time{}) {
		t.Fatal("bind refused")
	}
	return c
}

// Rooms: a permission and a packet go only between two bound allocations of
// one room; an allocation nobody reserved is closed; a reservation that is
// never bound stops counting.
func TestSwitchRooms(t *testing.T) {
	s := NewSwitch(64, 1e6, 1e6)
	a := reserved(t, s, ownerA, "one")
	b := reserved(t, s, ownerB, "one")
	c := reserved(t, s, ownerC, "two")
	if !s.Permit(ownerA, b.addr.IP) || !s.Permit(ownerB, a.addr.IP) {
		t.Fatal("one room's allocations cannot reach each other")
	}
	if s.Permit(ownerA, c.addr.IP) || s.Permit(ownerC, a.addr.IP) {
		t.Fatal("a permission crossed rooms")
	}
	if s.Permit(ownerA, a.addr.IP) {
		t.Fatal("a permission towards the asker's own allocation")
	}
	if s.Permit(&net.TCPAddr{IP: net.IPv4(203, 0, 113, 1), Port: 1}, a.addr.IP) || s.Permit(nil, a.addr.IP) {
		t.Fatal("a client with no allocation opened a permission")
	}
	_, _ = c.WriteTo([]byte("x"), a.addr)
	select {
	case <-a.in:
		t.Fatal("a packet crossed rooms")
	default:
	}
	_, _ = b.WriteTo([]byte("x"), a.addr)
	select {
	case <-a.in:
	default:
		t.Fatal("a packet within the room was not delivered")
	}

	// Made without asking: closed at once, and no use meanwhile.
	stray, _ := s.sw.alloc()
	if s.Bind(&net.TCPAddr{IP: net.IPv4(203, 0, 113, 2), Port: 1}, stray.addr, time.Time{}) {
		t.Fatal("an allocation nobody reserved was bound")
	}
	if s.sw.live(stray.addr.IP) {
		t.Fatal("an unreserved allocation was left open")
	}

	// A reservation never bound stops holding its place.
	clk := time.Now()
	s.sw.now = func() time.Time { return clk }
	for i := 0; i < 4; i++ {
		o := &net.TCPAddr{IP: net.IPv4(203, 0, 113, 10), Port: 2000 + i}
		if !s.Reserve(o, "three", "three", 4, "x", 8) {
			t.Fatalf("reservation %d refused", i)
		}
	}
	if s.Reserve(&net.TCPAddr{IP: net.IPv4(203, 0, 113, 10), Port: 3000}, "three", "three", 4, "x", 8) {
		t.Fatal("a fifth reservation in a full room")
	}
	clk = clk.Add(reserveTTL + time.Second)
	if !s.Reserve(&net.TCPAddr{IP: net.IPv4(203, 0, 113, 10), Port: 3000}, "three", "three", 4, "x", 8) {
		t.Fatal("stale reservations still hold the room")
	}
}

// An allocation ends at its deadline (the credential's ceiling).
func TestSwitchDeadline(t *testing.T) {
	s := NewSwitch(64, 1e6, 1e6)
	if !s.Reserve(ownerA, "r", "r", 4, "a", 4) {
		t.Fatal("reserve")
	}
	c, _ := s.sw.alloc()
	if !s.Bind(ownerA, c.addr, time.Now().Add(50*time.Millisecond)) {
		t.Fatal("bind")
	}
	select {
	case <-c.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("the allocation outlived its deadline")
	}
	for end := time.Now().Add(2 * time.Second); s.sw.live(c.addr.IP); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("an ended allocation is still live")
		}
	}
	s.sw.mu.Lock()
	owned := s.sw.owners[addrKey(ownerA)] != nil
	s.sw.mu.Unlock()
	if owned {
		t.Fatal("an ended allocation still has its owner")
	}
}

// A reader that never reads holds the switch's queue for its allocation and no
// more: the rest is dropped.
func TestSwitchQueueIsBounded(t *testing.T) {
	s := NewSwitch(64, 1e9, 1e9)
	a := reserved(t, s, ownerA, "q")
	b := reserved(t, s, ownerB, "q")
	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	for i := 0; i < 5000; i++ {
		_, _ = a.WriteTo(make([]byte, maxDatagram), b.addr)
	}
	runtime.GC()
	runtime.ReadMemStats(&m1)
	if n := len(b.in); n != switchQueue {
		t.Fatalf("%d datagrams queued for a reader that never reads, want %d", n, switchQueue)
	}
	if grew := int64(m1.HeapAlloc) - int64(m0.HeapAlloc); grew > 4*switchQueue*maxDatagram {
		t.Fatalf("the heap grew %d bytes for one stalled reader", grew)
	}
}

// The daily budget: at the budget no new allocation, at a tenth over it
// nothing carried, and the count starts again when the UTC day turns.
func TestSwitchDailyBudget(t *testing.T) {
	s := NewSwitch(64, 1e9, 1e9)
	clk := time.Date(2026, 12, 15, 23, 59, 0, 0, time.UTC)
	s.sw.now = func() time.Time { return clk }
	s.SetDailyBudget(10000)
	a := reserved(t, s, ownerA, "b")
	b := reserved(t, s, ownerB, "b")
	for i := 0; i < 10; i++ {
		_, _ = a.WriteTo(make([]byte, 1000), b.addr)
	}
	if !s.OverBudget() {
		t.Fatalf("%d bytes against 10000 and not over", s.Today())
	}
	if _, err := s.sw.alloc(); err == nil {
		t.Fatal("an allocation past the budget")
	}
	if s.Reserve(ownerC, "b", "b", 4, "c", 4) {
		t.Fatal("a reservation past the budget")
	}
	for i := 0; i < 10; i++ {
		_, _ = a.WriteTo(make([]byte, 1000), b.addr)
	}
	if got := s.Today(); got > 11000 {
		t.Fatalf("carried %d bytes against a budget of 10000", got)
	}
	clk = clk.Add(2 * time.Minute) // the next UTC day
	if s.OverBudget() || s.Today() != 0 {
		t.Fatalf("the budget did not start again at midnight: %d", s.Today())
	}
	if _, err := s.sw.alloc(); err != nil {
		t.Fatalf("no allocation on a new day: %v", err)
	}
}

// Down: nothing allocated, nothing carried; up again: both.
func TestSwitchDown(t *testing.T) {
	s := NewSwitch(64, 1e9, 1e9)
	a := reserved(t, s, ownerA, "d")
	b := reserved(t, s, ownerB, "d")
	s.SetDown(true)
	if _, err := s.sw.alloc(); err == nil {
		t.Fatal("allocated while down")
	}
	_, _ = a.WriteTo([]byte("x"), b.addr)
	if len(b.in) != 0 {
		t.Fatal("carried while down")
	}
	s.SetDown(false)
	_, _ = a.WriteTo([]byte("x"), b.addr)
	if len(b.in) != 1 {
		t.Fatal("not carried once up")
	}
}

// An address handed out and never bound does not use the pool up. pion takes
// one and throws it away for every Allocate that carries EVEN-PORT, before
// any quota is asked, so a client could otherwise walk the pool round and be
// given an address a call's peer has just left.
func TestUnboundAllocationsDoNotWalkThePool(t *testing.T) {
	s := NewSwitch(64, 1e6, 1e6)
	a := reserved(t, s, ownerA, "one")
	for i := 0; i < 1000; i++ {
		pc, _, err := s.Generator().AllocatePacketConn("udp4", 0)
		if err != nil {
			t.Fatal(err)
		}
		_ = pc.Close()
	}
	b := reserved(t, s, ownerB, "one")
	if want := poolRendezvous.ip(1); !a.addr.IP.Equal(poolRendezvous.ip(0)) || !b.addr.IP.Equal(want) {
		t.Fatalf("after 1000 discarded addresses the allocations are %s and %s, want the pool's first two", a.addr.IP, b.addr.IP)
	}
	// A bound address is not handed out again when it is released.
	_ = b.Close()
	c := reserved(t, s, ownerB, "one")
	if c.addr.IP.Equal(b.addr.IP) {
		t.Fatalf("a released address %s was handed straight to the next allocation", b.addr.IP)
	}
}

// An allocation is held to a number of datagrams a second as well as to
// bytes: one-byte datagrams are deliveries all the same.
func TestSwitchPacketRate(t *testing.T) {
	s := NewSwitch(64, 1e6, 1e6)
	s.SetPacketRate(40)
	a := reserved(t, s, ownerA, "one")
	b := reserved(t, s, ownerB, "one")
	got := 0
	for i := 0; i < 60; i++ {
		_, _ = a.WriteTo([]byte{1}, b.addr)
		select {
		case <-b.in:
			got++
		default:
		}
	}
	if got < 10 || got > 12 {
		t.Fatalf("%d one-byte datagrams delivered at once against 40 a second (a quarter second's burst is 10)", got)
	}
}

// With the budget metered at the host's sockets the switch counts nothing by
// payload, and stops carrying when the host has spent the budget and a tenth.
func TestSwitchBudgetSpentByTheHost(t *testing.T) {
	s := NewSwitch(64, 1e9, 1e9)
	s.SetDailyBudget(1000)
	s.MeterAtSocket()
	a := reserved(t, s, ownerA, "b")
	b := reserved(t, s, ownerB, "b")
	_, _ = a.WriteTo(make([]byte, 500), b.addr)
	if s.Today() != 0 {
		t.Fatalf("the switch counted %d bytes of payload of its own", s.Today())
	}
	if !s.Spend(1000) || !s.OverBudget() {
		t.Fatal("the budget was not spent by Spend")
	}
	if !s.Spend(100) || s.Spend(1) {
		t.Fatalf("the hard stop is not at a tenth over: %d spent", s.Today())
	}
	<-b.in
	_, _ = a.WriteTo([]byte("x"), b.addr)
	select {
	case <-b.in:
		t.Fatal("a datagram was carried past the hard stop")
	default:
	}
}
