package mediarelay

import (
	"net"
	"time"

	"github.com/pion/turn/v4"
)

// Switch is the in-memory data plane on its own, for a relay that is not a
// call member's desktop: the rendezvous's TURN relay. Its allocations deliver
// to each other in memory and to nowhere else, exactly as a call's do in
// Server, so a host that cannot route a packet back to its own public address
// (a container behind a proxy edge) still carries a call between two clients
// that both allocate on it.
//
// Unlike a member relay's switch, which is one call, this one holds every call
// on the node, so it keeps rooms (rooms.go): an allocation reaches only
// allocations bound to the same room. Its addresses come from 198.18.0.0/15,
// never from the member relay's 192.0.2.0/24.
type Switch struct{ sw *memSwitch }

// switchQueue is how many datagrams an allocation of a Switch holds for a
// reader that is behind: over a second of voice. A client that stops reading
// costs the node this and no more.
const switchQueue = 64

// NewSwitch returns a switch holding at most maxAllocs allocations, each held
// to allocRate bytes per second, all of them together to globalRate.
func NewSwitch(maxAllocs int, allocRate, globalRate float64) *Switch {
	sw := newSwitch(func() float64 { return allocRate }, newBucket(func() float64 { return globalRate }))
	sw.max = maxAllocs
	sw.pool = poolRendezvous
	sw.queue = switchQueue
	sw.rooms = true
	return &Switch{sw}
}

// SetDailyBudget sets the bytes the switch carries in a UTC day (zero: no
// budget). At the budget it refuses new allocations; at the budget and a tenth
// more it drops every packet until the day turns, so a call in progress may
// finish but the bill stays bounded. Bytes are counted only while a budget is
// set.
func (s *Switch) SetDailyBudget(bytes int64) { s.sw.budget.Store(bytes) }

// MeterAtSocket makes the daily budget the host's to spend (Spend), on the
// bytes it writes to its clients, in place of the payload bytes the switch
// delivers. A relayed datagram costs its framing and its packet headers as
// well as its payload, and an answer to a request costs bytes too; counted by
// payload, a day of one-byte datagrams would be billed at many times the
// budget. Call it before the switch is used.
func (s *Switch) MeterAtSocket() { s.sw.external = true }

// Spend takes n bytes out of the day's budget. False: the budget and a tenth
// more is spent, and the bytes must not be sent.
func (s *Switch) Spend(n int) bool {
	if s.sw.budget.Load() <= 0 {
		return true
	}
	if s.sw.hardStop(n) {
		return false
	}
	s.sw.dayBytes.Add(int64(n))
	return true
}

// SetPacketRate holds every allocation made from now on to pps datagrams a
// second, beside its byte rate (zero: no such ceiling).
func (s *Switch) SetPacketRate(pps float64) {
	s.sw.mu.Lock()
	s.sw.pps = pps
	s.sw.mu.Unlock()
}

// OverBudget reports whether the day's budget is spent.
func (s *Switch) OverBudget() bool { return s.sw.overBudget() }

// Today is the bytes carried on the current UTC day.
func (s *Switch) Today() int64 { return s.sw.today() }

// SetDown takes the data plane down (every allocation refused, every packet
// dropped) or brings it back.
func (s *Switch) SetDown(down bool) { s.sw.down.Store(down) }

// Generator is the pion relay address generator: every allocation gets an
// address of its own that no socket is bound on.
func (s *Switch) Generator() turn.RelayAddressGenerator { return generator{s.sw} }

// Permit is the pion permission handler: from the client's own bound
// allocation towards another bound allocation of the same room, and nothing
// else.
func (s *Switch) Permit(client net.Addr, ip net.IP) bool { return s.sw.permit(client, ip) }

// Reserve is asked before an Allocate from the client at owner is carried
// out: a place in room, counted under count (at most countCap) and under the
// client's address key (at most clientCap). False refuses the Allocate.
func (s *Switch) Reserve(owner net.Addr, room, count string, countCap int, client string, clientCap int) bool {
	return s.sw.reserve(owner, room, count, countCap, client, clientCap) == nil
}

// Bind gives the allocation just created at relay for the client at owner the
// place Reserve took, and ends it at deadline (unless zero). An allocation
// with no reservation is closed and Bind reports false.
func (s *Switch) Bind(owner, relay net.Addr, deadline time.Time) bool {
	return s.sw.bind(owner, relay, deadline)
}

// Stats reports the live allocations and the datagrams delivered and dropped
// since the switch was made.
func (s *Switch) Stats() (allocs int, delivered, dropped int64) {
	return s.sw.count(), s.sw.delivered.Load(), s.sw.dropped.Load()
}

// Close ends every allocation.
func (s *Switch) Close() { s.sw.closeAll() }
