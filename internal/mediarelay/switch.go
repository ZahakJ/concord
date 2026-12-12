package mediarelay

import (
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// relayIP is the address every relayed transport address carries. It is in
// TEST-NET-1 (RFC 5737), which no host on the internet has, so a relayed
// candidate can never be mistaken for, or routed to, a real machine.
var relayIP = net.IPv4(192, 0, 2, 1).To4()

// relayPortBase is where relayed ports start. The ports name allocations in
// one call's switch and nothing else; no socket is bound on them.
const relayPortBase = 40000

// datagram is one packet on its way from one allocation to another.
type datagram struct {
	b    []byte
	from *net.UDPAddr
}

// memSwitch is the relay's whole data plane: the relayed "sockets" of one
// call's allocations, delivering to each other in memory. It binds no UDP port
// and has no way to send a packet anywhere but to another allocation in the
// same call, so the relay cannot be an open relay, an amplifier or a pivot:
// not by filter, but because there is no code path to the network.
type memSwitch struct {
	mu    sync.Mutex
	next  int
	conns map[int]*memPC

	// rate returns the per-allocation rate in bytes per second, read on every
	// packet so a call that turns out to ride a circuit is capped from then on.
	rate func() float64
	// global is the bucket every allocation on this node shares.
	global *bucket

	delivered atomic.Int64
	dropped   atomic.Int64
}

func newSwitch(rate func() float64, global *bucket) *memSwitch {
	return &memSwitch{conns: map[int]*memPC{}, rate: rate, global: global}
}

// errAllocations is returned when a call already holds as many allocations as
// it may.
var errAllocations = errors.New("mediarelay: allocation quota reached")

func (s *memSwitch) alloc() (*memPC, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.conns) >= maxAllocsPerCall {
		return nil, errAllocations
	}
	// Ports only ever grow within a call, so an address that has been
	// released is never handed to a different allocation while a peer may
	// still be sending to it.
	s.next++
	c := &memPC{
		s:      s,
		addr:   &net.UDPAddr{IP: relayIP, Port: relayPortBase + s.next},
		in:     make(chan datagram, 256),
		closed: make(chan struct{}),
		bucket: newBucket(s.rate),
	}
	s.conns[c.addr.Port] = c
	return c, nil
}

func (s *memSwitch) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns)
}

func (s *memSwitch) closeAll() {
	s.mu.Lock()
	conns := make([]*memPC, 0, len(s.conns))
	for _, c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

// memPC is one allocation's relayed transport address, as pion sees it: a
// net.PacketConn whose WriteTo delivers into another allocation's queue.
type memPC struct {
	s      *memSwitch
	addr   *net.UDPAddr
	in     chan datagram
	closed chan struct{}
	once   sync.Once
	bucket *bucket

	mu       sync.Mutex
	deadline time.Time
}

func (c *memPC) ReadFrom(b []byte) (int, net.Addr, error) {
	c.mu.Lock()
	d := c.deadline
	c.mu.Unlock()
	var timeout <-chan time.Time
	if !d.IsZero() {
		t := time.NewTimer(time.Until(d))
		defer t.Stop()
		timeout = t.C
	}
	select {
	case p := <-c.in:
		return copy(b, p.b), p.from, nil
	case <-c.closed:
		return 0, nil, net.ErrClosed
	case <-timeout:
		return 0, nil, errTimeout{}
	}
}

// WriteTo hands a packet to the allocation at a. Anything that is not another
// allocation of this call is dropped, as is anything over the rate: a relay
// that queued instead would add the queue to every packet's delay.
func (c *memPC) WriteTo(b []byte, a net.Addr) (int, error) {
	select {
	case <-c.closed:
		return 0, net.ErrClosed
	default:
	}
	u, ok := a.(*net.UDPAddr)
	if !ok || !u.IP.Equal(relayIP) {
		c.s.dropped.Add(1)
		return len(b), nil
	}
	if !c.bucket.take(len(b)) || (c.s.global != nil && !c.s.global.take(len(b))) {
		c.s.dropped.Add(1)
		return len(b), nil
	}
	c.s.mu.Lock()
	dst := c.s.conns[u.Port]
	c.s.mu.Unlock()
	if dst == nil {
		c.s.dropped.Add(1)
		return len(b), nil
	}
	select {
	case dst.in <- datagram{append([]byte(nil), b...), c.addr}:
		c.s.delivered.Add(1)
	default:
		c.s.dropped.Add(1)
	}
	return len(b), nil
}

func (c *memPC) Close() error {
	c.once.Do(func() {
		close(c.closed)
		c.s.mu.Lock()
		delete(c.s.conns, c.addr.Port)
		c.s.mu.Unlock()
	})
	return nil
}

func (c *memPC) LocalAddr() net.Addr { return c.addr }

func (c *memPC) SetDeadline(t time.Time) error { return c.SetReadDeadline(t) }

func (c *memPC) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	return nil
}

func (c *memPC) SetWriteDeadline(time.Time) error { return nil }

type errTimeout struct{}

func (errTimeout) Error() string   { return "mediarelay: i/o timeout" }
func (errTimeout) Timeout() bool   { return true }
func (errTimeout) Temporary() bool { return true }

// generator is pion's RelayAddressGenerator for one call: in-memory relayed
// addresses, and no TCP relaying at all.
type generator struct{ s *memSwitch }

func (g generator) Validate() error { return nil }

func (g generator) AllocatePacketConn(string, int) (net.PacketConn, net.Addr, error) {
	c, err := g.s.alloc()
	if err != nil {
		return nil, nil, err
	}
	return c, c.addr, nil
}

func (g generator) AllocateConn(string, int) (net.Conn, net.Addr, error) {
	return nil, nil, errors.New("mediarelay: TCP relaying is not offered")
}

// permit is pion's PermissionHandler: a client may open a permission towards
// a relayed address of this relay and nothing else.
func permit(_ net.Addr, ip net.IP) bool { return ip.Equal(relayIP) }

// bucket is a token bucket that refuses rather than waits.
type bucket struct {
	mu     sync.Mutex
	rate   func() float64
	tokens float64
	last   time.Time
}

func newBucket(rate func() float64) *bucket {
	return &bucket{rate: rate, tokens: rate() * bucketSeconds, last: time.Now()}
}

func (b *bucket) take(n int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	r := b.rate()
	b.tokens += now.Sub(b.last).Seconds() * r
	if max := r * bucketSeconds; b.tokens > max {
		b.tokens = max
	}
	b.last = now
	if b.tokens < float64(n) {
		return false
	}
	b.tokens -= float64(n)
	return true
}
