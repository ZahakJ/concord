package mediarelay

import (
	"net"
	"time"
)

// Rooms, for the rendezvous relay (Switch).
//
// The member relay's switch is one call, so any two of its allocations may
// reach each other. The rendezvous relay's switch holds every call on the
// node, so it needs to know which allocations belong together. A credential
// names a room (a random token the two ends of one peer connection share), the
// TURN server reserves a place in that room when it accepts an Allocate, and
// binds the allocation pion then creates to the reservation. From then on a
// permission is granted only between two bound allocations of one room, and a
// packet is delivered only between them.

// reserveTTL bounds how long a reservation waits to be bound. pion creates the
// allocation in the same goroutine right after asking, so this only expires
// the reservation of an Allocate that failed in between.
const reserveTTL = 5 * time.Second

// reservation is an Allocate that passed reserve and has not been bound yet.
type reservation struct {
	room, count, client string
	at                  time.Time
}

// addrKey names a client's transport address: network and address, so that
// one host:port over TCP and the same over UDP are two clients.
func addrKey(a net.Addr) string { return a.Network() + "|" + a.String() }

// reserve takes a place for an allocation by the client at owner, in room,
// counted under count (at most countCap allocations, pending included) and
// under the client's address key (at most clientCap). It fails when either is
// full, when the switch is full, down or over its budget, or when owner
// already has an allocation.
func (s *memSwitch) reserve(owner net.Addr, room, count string, countCap int, client string, clientCap int) error {
	if s.down.Load() || s.overBudget() {
		return errUnavailable
	}
	if owner == nil || room == "" || count == "" {
		return errAllocations
	}
	now := s.now()
	key := addrKey(owner)
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, r := range s.pending {
		if now.Sub(r.at) > reserveTTL || k == key {
			delete(s.pending, k)
		}
	}
	if s.owners[key] != nil {
		return errAllocations
	}
	inCount, inClient := 0, 0
	for _, c := range s.conns {
		if c.count == count {
			inCount++
		}
		if c.client == client {
			inClient++
		}
	}
	for _, r := range s.pending {
		if r.count == count {
			inCount++
		}
		if r.client == client {
			inClient++
		}
	}
	max := s.max
	if max == 0 {
		max = maxAllocsPerCall
	}
	if inCount >= countCap || inClient >= clientCap || len(s.conns)+len(s.pending) >= max {
		return errAllocations
	}
	if s.pending == nil {
		s.pending = map[string]*reservation{}
	}
	s.pending[key] = &reservation{room: room, count: count, client: client, at: now}
	return nil
}

// bind gives the allocation at relay, just created for the client at owner,
// the room reserved for that client, and ends it at deadline (unless zero).
// An allocation with no reservation to take is closed: it was made by a path
// that did not ask first, and an unbound allocation is no use to anyone.
func (s *memSwitch) bind(owner, relay net.Addr, deadline time.Time) bool {
	u, _ := relay.(*net.UDPAddr)
	key := addrKey(owner)
	s.mu.Lock()
	r := s.pending[key]
	delete(s.pending, key)
	var c *memPC
	if u != nil {
		c = s.conns[u.IP.String()]
	}
	ok := r != nil && s.now().Sub(r.at) <= reserveTTL && c != nil && c.owner == "" && s.owners[key] == nil
	if ok {
		c.owner, c.room, c.count, c.client = key, r.room, r.count, r.client
		if s.owners == nil {
			s.owners = map[string]*memPC{}
		}
		s.owners[key] = c
		// The pool moves on past a bound address, and never back: two
		// allocations may be bound in the other order than they were made.
		if size := s.pool.size(); (c.after+size-s.next)%size < size/2 {
			s.next = c.after
		}
		if !deadline.IsZero() {
			c.expire = time.AfterFunc(time.Until(deadline), func() { _ = c.Close() })
		}
	}
	s.mu.Unlock()
	if !ok && c != nil {
		_ = c.Close()
	}
	return ok
}
