package main

// The relay's TCP connections, before pion sees them.
//
// pion's server takes a net.Listener and runs one read loop per connection.
// Everything the relay limits per connection and per client address happens
// here, under it:
//
//   - the client's address: the socket peer, or behind fly the address the
//     edge's PROXY header names (proxyproto.go);
//   - at most turnConnsPerAddr connections per client address (a /64 for
//     IPv6, limitKey);
//   - a connection that has not authenticated within turnAuthWithin is cut;
//   - a connection nothing has crossed, either way, for turnIdle is cut;
//   - a write the client does not take within turnWriteWithin cuts the
//     connection, so a client that stops reading holds one queue of datagrams
//     in the switch and nothing more;
//   - answers to a client that has not authenticated come out of a budget per
//     client address (turnAnswerRate, turnAnswerBurst). Over TCP that bounds
//     the work an anonymous client can ask of the node; over UDP (slice 3) it
//     is the amplification guard, the same budget the STUN responder keeps;
//   - answers on a connection that has authenticated come out of a budget of
//     that connection's (turnAuthedAnswerRate): a credential is free to
//     anyone, and the answer to a bare twenty-byte request is several times
//     its size;
//   - at most turnMaxConns connections in all, counted from the accept. A
//     connection costs memory before it has said who it is, and an address
//     limit is no limit to someone with a routed IPv6 prefix. At the ceiling
//     the oldest connection that has not authenticated makes way for a new
//     one. When every connection has authenticated, the new one waits (one of
//     at most turnConnSlack) until its address is known, and is refused then
//     unless some address holds more authenticated connections than the
//     newcomer's would. Once it authenticates it takes the place of the
//     oldest authenticated connection of the address holding the most, or is
//     cut if by then none would make way; until then nobody makes way for
//     it, so a connection without a credential cannot cut one with. A handful of addresses at turnConnsPerAddr each would
//     otherwise fill the table, and with credentials free to anyone, keep
//     everybody else out for as long as they liked;
//   - what a client sends is read at no more than turnInRate. Past it the
//     relay reads more slowly and TCP holds the sender back, so one
//     connection cannot make the node parse at the speed of its link;
//   - every byte written to a client is spent from the relay's daily budget
//     (turnWireOverhead for each write's packet headers), because written
//     bytes are what the operator pays for. Past the budget's hard stop
//     nothing is written and the connection is cut.

import (
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// Over TCP every allocation is a connection of its own, and an engine
	// opens one per local network for each call connection, whether or not
	// its allocation is granted: a meeting's host with five networks and
	// four connections opens twenty. It was eight.
	turnConnsPerAddr = 32
	turnAnswerRate   = 2.0
	// Every connection is first answered unauthenticated (the challenge),
	// so the burst covers a host opening turnConnsPerAddr at once.
	turnAnswerBurst = 40.0
	turnAuthWithin  = 5 * time.Second
	turnIdle        = 30 * time.Second
	turnWriteWithin = 5 * time.Second

	turnMaxConns = 256
	// turnConnSlack is how many connections past the ceiling may wait to say
	// where they come from when every connection in the table has
	// authenticated: each is cut within turnAuthWithin if it does not.
	turnConnSlack = 32
	// turnAuthGrace is how long a connection let in past the ceiling is
	// spared the ceiling's eviction while the slack has room: long enough for
	// its address to be read and judged (add).
	turnAuthGrace = 2 * time.Second
	// A call asks a handful of things a minute once it is up, and a dozen
	// while ICE gathers.
	turnAuthedAnswerRate  = 10.0
	turnAuthedAnswerBurst = 60.0
	// 768 kbit/s: an allocation's 512 kbit/s and the framing of small
	// datagrams on top of it. The burst is two seconds of that.
	turnInRate  = 96e3
	turnInBurst = 2 * turnInRate
	// turnWireOverhead is what a write costs beside its bytes: the IPv4 and
	// TCP headers of the segment it becomes.
	turnWireOverhead = 40
)

// connTimes are the three timeouts, kept on the server so a test can shorten
// them for its own relay without waiting them out.
type connTimes struct{ auth, idle, write time.Duration }

func (t *turnServer) times() connTimes {
	if t.connTimes != (connTimes{}) {
		return t.connTimes
	}
	return connTimes{turnAuthWithin, turnIdle, turnWriteWithin}
}

var (
	errTooManyConns = errors.New("turn: too many connections from this address")
	errNoProxy      = errors.New("turn: a connection that did not come through the edge")
	errAnswerBudget = errors.New("turn: unauthenticated answers over budget")
	errDupAddr      = errors.New("turn: a second connection from one client address and port")
	errBudgetSpent  = errors.New("turn: the day's budget is spent")
)

// relayListener wraps the relay's listener. Accept never blocks on a client:
// everything that reads from one happens at the connection's first Read, in
// the goroutine pion gives that connection.
type relayListener struct {
	net.Listener
	t *turnServer
}

// A connection refused at the ceiling is closed here and the next one waited
// for: an error from Accept would end pion's accept loop, and with it the
// relay.
func (l relayListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if rc := l.t.conns.wrap(c, l.t); rc != nil {
			return rc, nil
		}
		_ = c.Close()
	}
}

// connTable is the relay's live connections, by client address.
type connTable struct {
	mu     sync.Mutex
	perKey map[string]int        // limitKey -> connections
	byAddr map[string]*relayConn // addrKey of the client's address -> connection
	all    map[*relayConn]struct{}
	max    int // the ceiling, as wrap last read it
}

// wrap takes a connection just accepted, or returns nil when the relay holds
// turnMaxConns already and every one of them has authenticated.
func (tb *connTable) wrap(c net.Conn, t *turnServer) *relayConn {
	rc := &relayConn{Conn: c, t: t, tm: t.times(), since: time.Now(), inTokens: turnInBurst, inLast: time.Now(),
		ansTokens: turnAuthedAnswerBurst, ansLast: time.Now()}
	rc.touch()
	max := t.maxConns
	if max == 0 {
		max = turnMaxConns
	}
	var evict *relayConn
	tb.mu.Lock()
	tb.max = max
	if tb.all == nil {
		tb.all = map[*relayConn]struct{}{}
	}
	if len(tb.all) >= max {
		// The oldest connection that has not authenticated makes way, but
		// not one let in past the ceiling within turnAuthGrace, until the
		// slack is full: that newcomer waits to be judged by its address
		// (add), and the next arrival must not take its place before it has
		// had the chance.
		full := len(tb.all) >= max+turnConnSlack
		now := time.Now()
		for o := range tb.all {
			if o.authed.Load() || (!full && o.over && now.Sub(o.since) < turnAuthGrace) {
				continue
			}
			if evict == nil || o.since.Before(evict.since) {
				evict = o
			}
		}
		if evict == nil && full {
			tb.mu.Unlock()
			return nil
		}
		// Out of the table now, so that two arrivals do not both count on
		// the one departure; Close does the rest. With none to evict, the
		// newcomer waits past the ceiling for add to judge it by its address.
		if evict != nil {
			tb.dropLocked(evict)
		} else {
			rc.over = true
		}
	}
	tb.all[rc] = struct{}{}
	tb.mu.Unlock()
	if evict != nil {
		_ = evict.Close()
	}
	rc.tmu.Lock()
	defer rc.tmu.Unlock()
	rc.authT = time.AfterFunc(rc.tm.auth, func() {
		if !rc.authed.Load() {
			_ = rc.Close()
		}
	})
	rc.idleT = time.AfterFunc(rc.tm.idle, rc.idleCheck)
	return rc
}

// add registers rc under its client address, or refuses it when that address
// already holds turnConnsPerAddr connections or rc has been closed already.
func (tb *connTable) add(rc *relayConn) error {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	if tb.perKey == nil {
		tb.perKey, tb.byAddr = map[string]int{}, map[string]*relayConn{}
	}
	if rc.dead {
		return net.ErrClosed
	}
	if tb.perKey[rc.key] >= turnConnsPerAddr {
		return errTooManyConns
	}
	// pion keys an allocation on the client's address and port (the
	// 5-tuple), so two live connections claiming one would share an
	// allocation. Over a socket that cannot happen; behind the edge only a
	// forged PROXY header could do it, and the second is refused, before it
	// can make anyone else give way.
	k := addrKeyOf(rc.client)
	if tb.byAddr[k] != nil {
		return errDupAddr
	}
	if len(tb.all) > tb.max {
		// Past the ceiling, let in by wrap with every connection
		// authenticated. Refused now if it could not take anyone's place;
		// otherwise it waits to authenticate, and only then does anyone make
		// way for it (authed). A connection that has said nothing but its
		// address must not cut one that has authenticated.
		if tb.heaviestLocked(rc, tb.perKey[rc.key]+1) == nil {
			return errTooManyConns
		}
		rc.waiting = true
	}
	tb.perKey[rc.key]++
	tb.byAddr[k] = rc
	rc.added = true
	return nil
}

// remove takes rc out, if add put it in, and keeps add from putting it in
// afterwards.
func (tb *connTable) remove(rc *relayConn) {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	tb.dropLocked(rc)
}

// dropLocked takes rc out of the table, so that two arrivals do not both count
// on one departure; closing it is the caller's.
func (tb *connTable) dropLocked(rc *relayConn) {
	rc.dead = true
	delete(tb.all, rc)
	if !rc.added {
		return
	}
	rc.added = false
	if tb.perKey[rc.key]--; tb.perKey[rc.key] <= 0 {
		delete(tb.perKey, rc.key)
	}
	if k := addrKeyOf(rc.client); tb.byAddr[k] == rc {
		delete(tb.byAddr, k)
	}
}

// heaviestLocked is the connection that would make way for rc past the
// ceiling: the oldest authenticated connection of the address holding the most
// authenticated connections, when that address holds more than mine, the
// connections rc's address would hold with rc; mine < 0 counts those as the
// address's authenticated connections and rc. Nil when there is none. Only
// authenticated connections count towards an address's weight and only they
// are chosen: a connection still waiting for its credential neither makes an
// address heavy nor is cut for a newcomer here (wrap cuts those).
func (tb *connTable) heaviestLocked(rc *relayConn, mine int) *relayConn {
	weight := map[string]int{}
	heavy, most := "", 0
	for o := range tb.all {
		if o == rc || !o.added || !o.authed.Load() {
			continue
		}
		weight[o.key]++
		if n := weight[o.key]; n > most {
			heavy, most = o.key, n
		}
	}
	if mine < 0 {
		mine = weight[rc.key] + 1
	}
	if most <= mine {
		return nil
	}
	var evict *relayConn
	for o := range tb.all {
		if o != rc && o.added && o.authed.Load() && o.key == heavy && (evict == nil || o.since.Before(evict.since)) {
			evict = o
		}
	}
	return evict
}

// authed marks the connection of the client at a as authenticated. One let in
// past the ceiling (add) takes its place now, from the heaviest address, or is
// cut when, by now, it could not.
func (tb *connTable) authed(a net.Addr) {
	tb.mu.Lock()
	rc := tb.byAddr[addrKeyOf(a)]
	if rc == nil || rc.authed.Load() {
		tb.mu.Unlock()
		return
	}
	var evict *relayConn
	refuse := false
	if rc.waiting {
		rc.waiting = false
		if len(tb.all) > tb.max {
			// Its address's other newcomers, still unauthenticated, do not
			// count against it: several connections opened at once from one
			// host are each judged as they authenticate.
			if evict = tb.heaviestLocked(rc, -1); evict == nil {
				refuse = true
			} else {
				tb.dropLocked(evict)
			}
		}
	}
	if !refuse {
		rc.authed.Store(true)
	}
	tb.mu.Unlock()
	// Closed off the table's lock: Close takes it again in remove.
	if evict != nil {
		_ = evict.Close()
	}
	if refuse {
		_ = rc.Close()
	}
}

// count is the connections registered under a client address key.
func (tb *connTable) count(key string) int {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	return tb.perKey[key]
}

func addrKeyOf(a net.Addr) string { return a.Network() + "|" + a.String() }

// relayConn is one client's connection.
type relayConn struct {
	net.Conn
	t  *turnServer
	tm connTimes

	setup    sync.Once
	setupErr error
	pre      []byte       // bytes read while looking for a header that was not one
	client   *net.TCPAddr // the client's address, once known
	remote   atomic.Pointer[net.TCPAddr]
	key      string // limitKey of client

	// Under the table's lock. waiting: added past the ceiling, and owed a
	// place by the heaviest address once it authenticates (authed).
	added, dead, waiting bool

	authed atomic.Bool
	last   atomic.Int64 // unix nanoseconds of the last byte either way
	closed sync.Once
	since  time.Time // when it was accepted
	over   bool      // let in past the ceiling (wrap); set before it is shared

	// The pace of reading, touched only by the goroutine that reads.
	inTokens float64
	inLast   time.Time

	amu       sync.Mutex // the budget of answers once authenticated
	ansTokens float64
	ansLast   time.Time

	tmu          sync.Mutex // the timers, which fire on goroutines of their own
	authT, idleT *time.Timer
}

// RemoteAddr is the client's address: the header's behind fly, else the
// socket's. pion keys the allocation on it.
func (c *relayConn) RemoteAddr() net.Addr {
	if a := c.remote.Load(); a != nil {
		return a
	}
	return c.Conn.RemoteAddr()
}

func (c *relayConn) touch() { c.last.Store(time.Now().UnixNano()) }

func (c *relayConn) idleCheck() {
	since := time.Since(time.Unix(0, c.last.Load()))
	if since >= c.tm.idle {
		_ = c.Close()
		return
	}
	c.tmu.Lock()
	c.idleT.Reset(c.tm.idle - since)
	c.tmu.Unlock()
}

// begin learns the client's address and registers the connection.
func (c *relayConn) begin() error {
	sock, _ := c.Conn.RemoteAddr().(*net.TCPAddr)
	if sock == nil {
		return errNoProxy
	}
	client := sock
	if c.t.trustProxy {
		_ = c.Conn.SetReadDeadline(time.Now().Add(c.tm.auth))
		fixed := make([]byte, proxyHeaderLen)
		if _, err := io.ReadFull(c.Conn, fixed); err != nil {
			return err
		}
		switch {
		case isProxySig(fixed):
			h, err := readProxyBody(fixed, c.Conn)
			if err != nil {
				return err
			}
			if h.src != nil {
				client = h.src
			}
		case c.t.isSelf(sock.IP):
			// The node's own self-check, which does not go through the edge.
			c.pre = fixed
		default:
			c.t.noteNoProxy(sock)
			return errNoProxy
		}
		_ = c.Conn.SetReadDeadline(time.Time{})
	}
	c.client = client
	c.key = limitKey(client.IP)
	c.remote.Store(client)
	return c.t.conns.add(c)
}

func (c *relayConn) Read(b []byte) (int, error) {
	c.setup.Do(func() { c.setupErr = c.begin() })
	if c.setupErr != nil {
		_ = c.Close()
		return 0, c.setupErr
	}
	if len(c.pre) > 0 {
		n := copy(b, c.pre)
		c.pre = c.pre[n:]
		return n, nil
	}
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.touch()
		c.pace(n)
	}
	return n, err
}

// pace charges n bytes just read against the connection's inbound rate, and
// past it waits before the next read, at most two seconds at a time.
func (c *relayConn) pace(n int) {
	now := time.Now()
	c.inTokens += now.Sub(c.inLast).Seconds() * turnInRate
	if c.inTokens > turnInBurst {
		c.inTokens = turnInBurst
	}
	c.inLast = now
	if c.inTokens -= float64(n); c.inTokens < 0 {
		wait := time.Duration(-c.inTokens / turnInRate * float64(time.Second))
		if wait > 2*time.Second {
			wait = 2 * time.Second
		}
		time.Sleep(wait)
	}
}

// isAnswer reports whether b, a frame pion is about to write, is the answer
// to a request (a STUN success or error response), as opposed to relayed data
// (ChannelData, or a Data indication).
func isAnswer(b []byte) bool {
	return len(b) >= 2 && b[0]&0xc0 == 0 && b[0]&0x01 != 0
}

// answerOK takes one answer from the connection's budget.
func (c *relayConn) answerOK() bool {
	c.amu.Lock()
	defer c.amu.Unlock()
	now := time.Now()
	c.ansTokens += now.Sub(c.ansLast).Seconds() * turnAuthedAnswerRate
	if c.ansTokens > turnAuthedAnswerBurst {
		c.ansTokens = turnAuthedAnswerBurst
	}
	c.ansLast = now
	if c.ansTokens < 1 {
		return false
	}
	c.ansTokens--
	return true
}

func (c *relayConn) Write(b []byte) (int, error) {
	if !c.authed.Load() {
		if !c.t.answers.allow(c.key, turnAnswerRate, turnAnswerBurst) {
			_ = c.Close()
			return 0, errAnswerBudget
		}
	} else if isAnswer(b) && !c.answerOK() {
		_ = c.Close()
		return 0, errAnswerBudget
	}
	if c.t.sw != nil && !c.t.sw.Spend(len(b)+turnWireOverhead) {
		_ = c.Close()
		return 0, errBudgetSpent
	}
	_ = c.Conn.SetWriteDeadline(time.Now().Add(c.tm.write))
	n, err := c.Conn.Write(b)
	if err != nil {
		_ = c.Close()
		return n, err
	}
	c.touch()
	return n, nil
}

func (c *relayConn) Close() error {
	var err error
	c.closed.Do(func() {
		c.tmu.Lock()
		c.authT.Stop()
		c.idleT.Stop()
		c.tmu.Unlock()
		err = c.Conn.Close()
		c.t.conns.remove(c)
	})
	return err
}
