package mediarelay

import (
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// relayIP is the first relayed address of a call and the address the tunnel
// listener reports as its own. It is in TEST-NET-1 (RFC 5737), which no host
// on the internet has.
var relayIP = net.IPv4(192, 0, 2, 1).To4()

// Every allocation gets an IP of its own, because a TURN permission is per IP
// (RFC 8656 §9): two allocations behind one IP would let a permission granted
// to one admit the other. The first 254 of a call come from TEST-NET-1
// (192.0.2.1-254), the rest from the benchmarking block 198.18.0.0/15 (RFC
// 2544), neither of which a webview can reach any other way. (Not the shared
// address space 100.64/10: carrier-grade NATs and Tailscale use that, so a
// relayed address there could shadow a real peer.) The port carries no
// meaning; no socket is bound on it.
const (
	relayPort     = 40000
	benchSpace    = 1 << 17 // addresses in 198.18.0.0/15
	maxDatagram   = 2048    // larger than any packet WebRTC sends
	testNet1Hosts = 254
)

// allocIP is the n-th relayed address of a call (n from 0).
func allocIP(n uint32) net.IP {
	if n < testNet1Hosts {
		return net.IPv4(192, 0, 2, byte(n+1)).To4()
	}
	n = (n - testNet1Hosts) % benchSpace
	return net.IPv4(198, 18|byte(n>>16), byte(n>>8), byte(n)).To4()
}

// relayedIP reports whether ip is one this package hands out.
func relayedIP(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	return (ip4[0] == 192 && ip4[1] == 0 && ip4[2] == 2) || (ip4[0] == 198 && ip4[1]&0xfe == 18)
}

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
	next  uint32
	conns map[string]*memPC // by relayed IP

	// rate returns the per-allocation rate in bytes per second, read on every
	// packet so a call that turns out to ride a circuit is capped from then on.
	rate func() float64
	// global is the bucket every allocation on this node shares.
	global *bucket
	// max is the most allocations the switch holds; zero means a call's quota.
	max int

	delivered atomic.Int64
	dropped   atomic.Int64
}

func newSwitch(rate func() float64, global *bucket) *memSwitch {
	return &memSwitch{conns: map[string]*memPC{}, rate: rate, global: global}
}

// errAllocations is returned when a call already holds as many allocations as
// it may.
var errAllocations = errors.New("mediarelay: allocation quota reached")

func (s *memSwitch) alloc() (*memPC, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	max := s.max
	if max == 0 {
		max = maxAllocsPerCall
	}
	if len(s.conns) >= max {
		return nil, errAllocations
	}
	// Addresses only move forward within a call, so a released one is not
	// handed to another allocation while a peer may still be sending to it,
	// until the pool wraps; a wrapped address still in use is skipped.
	var ip net.IP
	for {
		ip = allocIP(s.next)
		s.next++
		if s.conns[ip.String()] == nil {
			break
		}
	}
	c := &memPC{
		s:      s,
		addr:   &net.UDPAddr{IP: ip, Port: relayPort},
		in:     make(chan datagram, 256),
		closed: make(chan struct{}),
		bucket: newBucket(s.rate),
	}
	s.conns[ip.String()] = c
	return c, nil
}

// live reports whether ip is an allocation of this call right now.
func (s *memSwitch) live(ip net.IP) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conns[ip.String()] != nil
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
	if !ok || !relayedIP(u.IP) || len(b) > maxDatagram {
		c.s.dropped.Add(1)
		return len(b), nil
	}
	if !c.bucket.take(len(b)) || (c.s.global != nil && !c.s.global.take(len(b))) {
		c.s.dropped.Add(1)
		return len(b), nil
	}
	c.s.mu.Lock()
	dst := c.s.conns[u.IP.String()]
	c.s.mu.Unlock()
	if dst == nil || dst.addr.Port != u.Port {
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
		if c.s.conns[c.addr.IP.String()] == c {
			delete(c.s.conns, c.addr.IP.String())
		}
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

// permit is pion's PermissionHandler for one call: a client may open a
// permission towards a live allocation of that call and nothing else.
func (s *memSwitch) permit(_ net.Addr, ip net.IP) bool { return s.live(ip) }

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
