package mediarelay

import (
	"net"

	"github.com/pion/turn/v4"
)

// Switch is the in-memory data plane on its own, for a relay that is not a
// call member's desktop: the rendezvous's TURN relay. Its allocations deliver
// to each other in memory and to nowhere else, exactly as a call's do in
// Server, so a host that cannot route a packet back to its own public address
// (a container behind a proxy edge) still carries a call between two clients
// that both allocate on it.
type Switch struct{ sw *memSwitch }

// NewSwitch returns a switch holding at most maxAllocs allocations, each held
// to allocRate bytes per second, all of them together to globalRate.
func NewSwitch(maxAllocs int, allocRate, globalRate float64) *Switch {
	sw := newSwitch(func() float64 { return allocRate }, newBucket(func() float64 { return globalRate }))
	sw.max = maxAllocs
	return &Switch{sw}
}

// Generator is the pion relay address generator: every allocation gets an
// address of its own that no socket is bound on.
func (s *Switch) Generator() turn.RelayAddressGenerator { return generator{s.sw} }

// Permit is the pion permission handler: towards a live allocation of this
// switch, and nothing else.
func (s *Switch) Permit(a net.Addr, ip net.IP) bool { return s.sw.permit(a, ip) }

// Stats reports the live allocations and the datagrams delivered and dropped
// since the switch was made.
func (s *Switch) Stats() (allocs int, delivered, dropped int64) {
	return s.sw.count(), s.sw.delivered.Load(), s.sw.dropped.Load()
}

// Close ends every allocation.
func (s *Switch) Close() { s.sw.closeAll() }
