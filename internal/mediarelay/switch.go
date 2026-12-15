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
// to one admit the other. Two pools, never overlapping, because one device may
// hold candidates from both and an address must never be live on a relay that
// did not issue it:
//
//   - the member relay (a call member's desktop): TEST-NET-1, 192.0.2.1-254
//     (RFC 5737);
//   - the rendezvous relay (Switch): the benchmarking block 198.18.0.0/15
//     (RFC 2544), from 198.18.0.1.
//
// Neither is reachable from a webview any other way. (Not the shared address
// space 100.64/10: carrier-grade NATs and Tailscale use that, so a relayed
// address there could shadow a real peer.) The port carries no meaning; no
// socket is bound on it.
const (
	relayPort     = 40000
	benchSpace    = 1<<17 - 1 // addresses in 198.18.0.0/15 but its first
	maxDatagram   = 2048      // larger than any packet WebRTC sends
	testNet1Hosts = 254
)

// pool says which range a switch draws its addresses from.
type pool uint8

const (
	poolMember     pool = iota // 192.0.2.1-254
	poolRendezvous             // 198.18.0.1-198.19.255.255
)

// ip is the n-th relayed address of the pool (n from 0), wrapping.
func (p pool) ip(n uint32) net.IP {
	if p == poolMember {
		return net.IPv4(192, 0, 2, byte(n%testNet1Hosts+1)).To4()
	}
	n = n%benchSpace + 1
	return net.IPv4(198, 18|byte(n>>16), byte(n>>8), byte(n)).To4()
}

// size is how many addresses the pool holds.
func (p pool) size() uint32 {
	if p == poolMember {
		return testNet1Hosts
	}
	return benchSpace
}

// has reports whether ip is one this pool hands out.
func (p pool) has(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	if p == poolMember {
		return ip4[0] == 192 && ip4[1] == 0 && ip4[2] == 2 && ip4[3] != 0 && ip4[3] != 255
	}
	return ip4[0] == 198 && ip4[1]&0xfe == 18 && !(ip4[1] == 18 && ip4[2] == 0 && ip4[3] == 0)
}

// relayedIP reports whether ip is one this package hands out, in either pool.
func relayedIP(ip net.IP) bool { return poolMember.has(ip) || poolRendezvous.has(ip) }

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

	// pool is the address range this switch draws from.
	pool pool
	// queue is how many datagrams one allocation holds for its reader.
	queue int

	// rate returns the per-allocation rate in bytes per second, read on every
	// packet so a call that turns out to ride a circuit is capped from then on.
	rate func() float64
	// global is the bucket every allocation on this node shares.
	global *bucket
	// max is the most allocations the switch holds; zero means a call's quota.
	max int

	// rooms: when set (the rendezvous relay), an allocation must be bound to
	// a room (bind) before it may open a permission or be the object of one,
	// and only allocations of one room reach each other. The member relay
	// leaves it off: a member relay's switch is one call already.
	rooms bool
	// owners maps a client's transport address (addrKey) to its allocation.
	owners map[string]*memPC
	// pending are the Allocate requests that passed reserve and have not yet
	// been bound: counted against their room and their address until bound,
	// or until reserveTTL has passed (an Allocate that failed after reserve).
	pending map[string]*reservation

	// pps, when set (the rendezvous relay), is the most datagrams a second one
	// allocation may send. The byte rate alone lets a sender of one-byte
	// datagrams ask the node for tens of thousands of deliveries a second,
	// each a write of its own on the receiver's connection.
	pps float64
	// external: the daily budget is spent by the host (Switch.Spend) on what
	// it writes to its sockets, which is what the operator is billed for, and
	// not counted here by payload.
	external bool

	// down: every allocation is refused and every packet dropped.
	down atomic.Bool

	// The daily byte budget (zero: none). Bytes delivered on the UTC day
	// dayIdx; at budget the switch refuses new allocations, at budget plus a
	// tenth it drops every packet until the day turns.
	budget   atomic.Int64
	dayIdx   atomic.Int64
	dayBytes atomic.Int64
	now      func() time.Time

	delivered atomic.Int64
	dropped   atomic.Int64
	bytes     atomic.Int64
}

func newSwitch(rate func() float64, global *bucket) *memSwitch {
	return &memSwitch{conns: map[string]*memPC{}, rate: rate, global: global, queue: 256, now: time.Now}
}

// errAllocations is returned when a call already holds as many allocations as
// it may.
var errAllocations = errors.New("mediarelay: allocation quota reached")

// errUnavailable is returned when the switch is down or over its daily budget.
var errUnavailable = errors.New("mediarelay: the relay is not taking allocations")

func (s *memSwitch) alloc() (*memPC, error) {
	if s.down.Load() || s.overBudget() {
		return nil, errUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	max := s.max
	if max == 0 {
		max = maxAllocsPerCall
	}
	if len(s.conns) >= max {
		return nil, errAllocations
	}
	// Addresses only move forward, so a released one is not handed to
	// another allocation while a peer may still be sending to it, until the
	// pool wraps; a wrapped address still in use is skipped. max is far below
	// the pool's size, so the search ends.
	//
	// With rooms the pool moves forward only when the allocation is bound
	// (bind). pion asks for an address it throws away for every Allocate
	// that carries EVEN-PORT, before the quota is asked, so an address taken
	// here and never bound must not use the pool up: a client could otherwise
	// wrap it in seconds and be handed an address a call's peer has only just
	// left, which the other end still holds a permission towards.
	var ip net.IP
	n := s.next
	for {
		ip = s.pool.ip(n)
		n = (n + 1) % s.pool.size()
		if s.conns[ip.String()] == nil {
			break
		}
	}
	if !s.rooms {
		s.next = n
	}
	c := &memPC{
		s:      s,
		addr:   &net.UDPAddr{IP: ip, Port: relayPort},
		in:     make(chan datagram, s.queue),
		closed: make(chan struct{}),
		bucket: newBucket(s.rate),
		after:  n,
	}
	if pps := s.pps; pps > 0 {
		c.pkts = newBucket(func() float64 { return pps })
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

// day is the UTC day number of t.
func day(t time.Time) int64 { return t.Unix() / 86400 }

// today returns the bytes delivered so far on the current UTC day, starting
// the count again when the day has turned.
func (s *memSwitch) today() int64 {
	d := day(s.now())
	if old := s.dayIdx.Load(); old != d && s.dayIdx.CompareAndSwap(old, d) {
		s.dayBytes.Store(0)
	}
	return s.dayBytes.Load()
}

// overBudget: the day's budget is spent; no new allocation is taken.
func (s *memSwitch) overBudget() bool {
	b := s.budget.Load()
	return b > 0 && s.today() >= b
}

// hardStop: the budget and a tenth more is spent; nothing is carried.
func (s *memSwitch) hardStop(n int) bool {
	b := s.budget.Load()
	return b > 0 && s.today()+int64(n) > b+b/10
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
	pkts   *bucket // datagrams a second, when the switch has a ceiling on them
	after  uint32  // where the pool goes on from once this address is bound

	// Set by bind, under s.mu (the rendezvous relay only).
	owner  string // addrKey of the client's transport address
	room   string // allocations reach each other only within one room
	count  string // the key this allocation is counted under for its cap
	client string // the client's address key, for the per-address cap
	expire *time.Timer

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
	s := c.s
	u, ok := a.(*net.UDPAddr)
	if !ok || !s.pool.has(u.IP) || len(b) > maxDatagram || s.down.Load() {
		s.dropped.Add(1)
		return len(b), nil
	}
	if (c.pkts != nil && !c.pkts.take(1)) || !c.bucket.take(len(b)) || (s.global != nil && !s.global.take(len(b))) || s.hardStop(len(b)) {
		s.dropped.Add(1)
		return len(b), nil
	}
	s.mu.Lock()
	dst := s.conns[u.IP.String()]
	sameRoom := dst != nil && (!s.rooms || (c.room != "" && dst.room == c.room))
	s.mu.Unlock()
	if dst == nil || dst == c || dst.addr.Port != u.Port || !sameRoom {
		s.dropped.Add(1)
		return len(b), nil
	}
	select {
	case dst.in <- datagram{append([]byte(nil), b...), c.addr}:
		s.delivered.Add(1)
		s.bytes.Add(int64(len(b)))
		if s.budget.Load() > 0 && !s.external {
			s.dayBytes.Add(int64(len(b)))
		}
	default:
		s.dropped.Add(1)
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
		if c.owner != "" && c.s.owners[c.owner] == c {
			delete(c.s.owners, c.owner)
		}
		if c.expire != nil {
			c.expire.Stop()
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

// permit is pion's PermissionHandler. In a member relay's switch (one call) a
// client may open a permission towards a live allocation of that call and
// nothing else. In a switch with rooms the client's own allocation and the
// peer's must both be bound, to one room, and be two different allocations.
func (s *memSwitch) permit(client net.Addr, ip net.IP) bool {
	if !s.rooms {
		return s.live(ip)
	}
	if client == nil || !s.pool.has(ip) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	own := s.owners[addrKey(client)]
	peer := s.conns[ip.String()]
	return own != nil && peer != nil && own != peer && own.room != "" && own.room == peer.room
}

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
