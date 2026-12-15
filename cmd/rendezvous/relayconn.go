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
//     is the amplification guard, the same budget the STUN responder keeps.

import (
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	turnConnsPerAddr = 8
	turnAnswerRate   = 2.0
	turnAnswerBurst  = 20.0
	turnAuthWithin   = 5 * time.Second
	turnIdle         = 30 * time.Second
	turnWriteWithin  = 5 * time.Second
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
)

// relayListener wraps the relay's listener. Accept never blocks on a client:
// everything that reads from one happens at the connection's first Read, in
// the goroutine pion gives that connection.
type relayListener struct {
	net.Listener
	t *turnServer
}

func (l relayListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return l.t.conns.wrap(c, l.t), nil
}

// connTable is the relay's live connections, by client address.
type connTable struct {
	mu     sync.Mutex
	perKey map[string]int        // limitKey -> connections
	byAddr map[string]*relayConn // addrKey of the client's address -> connection
}

func (tb *connTable) wrap(c net.Conn, t *turnServer) *relayConn {
	rc := &relayConn{Conn: c, t: t, tm: t.times()}
	rc.touch()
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
	// forged PROXY header could do it, and the second is refused.
	k := addrKeyOf(rc.client)
	if tb.byAddr[k] != nil {
		return errDupAddr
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
	rc.dead = true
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

// authed marks the connection of the client at a as authenticated.
func (tb *connTable) authed(a net.Addr) {
	tb.mu.Lock()
	rc := tb.byAddr[addrKeyOf(a)]
	tb.mu.Unlock()
	if rc != nil {
		rc.authed.Store(true)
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

	// Under the table's lock.
	added, dead bool

	authed atomic.Bool
	last   atomic.Int64 // unix nanoseconds of the last byte either way
	closed sync.Once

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
	}
	return n, err
}

func (c *relayConn) Write(b []byte) (int, error) {
	if !c.authed.Load() && !c.t.answers.allow(c.key, turnAnswerRate, turnAnswerBurst) {
		_ = c.Close()
		return 0, errAnswerBudget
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
