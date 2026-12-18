package mediarelay

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/pion/logging"
	"github.com/pion/turn/v4"
)

// Config is what the app gives the relay.
type Config struct {
	// Self is this node's peer ID: the owner of its own loopback listener.
	Self peer.ID
	// Gate is asked about a stream's remote peer before a byte of the stream
	// is read. The app answers with "a member of a guild we share, or a known
	// contact"; anyone else's stream is reset.
	Gate func(peer.ID) bool
	// Admit decides whether p may relay through this node for channel now:
	// the switch is on, p is a member of the channel's call by this node's
	// own roster, and (stage 1) this node is in that call. Asked at the first
	// frame of every stream and again every recheck for as long as it lives.
	// Self is asked too, for the node's own webview.
	Admit func(p peer.ID, channel string) error
	// SharedHop says whether a relay circuit's hop is a shared relay (a
	// rendezvous), whose bandwidth the circuit caps protect. Nil counts every
	// hop as shared. See SharedCircuit.
	SharedHop func(peer.ID) bool
}

// public turns an internal error into one a requester may see.
func public(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrRefused), errors.Is(err, ErrQuota), errors.Is(err, ErrClosed):
		return err
	}
	return ErrQuota // a listener that would not bind, and the like
}

// Server is the desktop half: pion/turn behind libp2p streams and a loopback
// listener, one TURN server and one in-memory switch per call.
type Server struct {
	cfg    Config
	global *bucket

	mu      sync.Mutex
	calls   map[string]*call
	streams int // tunnelled streams, all calls
	pending int // streams still in their first frame (or waiting on Admit)
	pendBy  map[peer.ID]int
	seq     uint32
	closed  bool
	opens   map[peer.ID]*opener // per-peer stream rate

	// Tunables, for tests.
	recheck   time.Duration
	idle      time.Duration
	grantTTL  time.Duration
	authWait  time.Duration
	admitWait time.Duration
}

// opener is a per-peer token bucket on opening streams, in streams.
type opener struct {
	tokens float64
	last   time.Time
}

// NewServer returns a relay with no calls. It binds nothing until a grant is
// asked for.
func NewServer(cfg Config) *Server {
	return &Server{
		cfg:       cfg,
		global:    newBucket(func() float64 { return globalRate }),
		calls:     map[string]*call{},
		opens:     map[peer.ID]*opener{},
		recheck:   recheckEvery,
		idle:      idleAfter,
		grantTTL:  grantTTL,
		authWait:  authWait,
		admitWait: admitWait,
	}
}

// allowOpen spends one of p's stream openings, or refuses.
func (s *Server) allowOpen(p peer.ID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	o := s.opens[p]
	if o == nil {
		if len(s.opens) >= 256 {
			for id, x := range s.opens { // forget the peers that are full again
				if x.tokens+now.Sub(x.last).Seconds()*opensPerSecond >= opensBurst {
					delete(s.opens, id)
				}
			}
			if len(s.opens) >= 256 {
				return false
			}
		}
		o = &opener{tokens: opensBurst, last: now}
		s.opens[p] = o
	}
	o.tokens += now.Sub(o.last).Seconds() * opensPerSecond
	if o.tokens > opensBurst {
		o.tokens = opensBurst
	}
	o.last = now
	if o.tokens < 1 {
		return false
	}
	o.tokens--
	return true
}

// Errors a requester may see. They name the rule, never the roster.
var (
	ErrRefused = errors.New("mediarelay: not admitted")
	ErrQuota   = errors.New("mediarelay: relay is busy")
	ErrClosed  = errors.New("mediarelay: relay is off")
)

// call is one channel's relay: its TURN server, switch and listeners.
type call struct {
	s       *Server
	channel string
	srv     *turn.Server
	sw      *memSwitch
	tunnel  *tunnelListener
	loop    net.Listener
	port    int // loopback port
	circuit atomic.Bool
	done    chan struct{}
	once    sync.Once

	mu      sync.Mutex
	grants  map[string]*grant // username -> grant
	conns   map[string]*conn  // client address -> live connection
	perPeer map[peer.ID]int   // live tunnelled streams per peer
	loops   int               // live loopback connections
}

type grant struct {
	user, pass string
	peer       peer.ID
	minted     time.Time
	used       bool
}

// LocalGrant mints a credential for this node's own webview, on the loopback
// listener of channel's call.
func (s *Server) LocalGrant(channel string) (Grant, error) {
	c, g, err := s.grant(s.cfg.Self, channel)
	if err != nil {
		return Grant{}, public(err)
	}
	return Grant{
		URL:        fmt.Sprintf("turn:127.0.0.1:%d?transport=tcp", c.port),
		Username:   g.user,
		Credential: g.pass,
		Circuit:    c.circuit.Load(),
	}, nil
}

// SetCircuit records that the call with channel rides a relay circuit, as the
// app learns it from the connection to the remote party. Streams arriving over
// a circuit set it themselves.
func (s *Server) SetCircuit(channel string) {
	s.mu.Lock()
	c := s.calls[channel]
	s.mu.Unlock()
	if c != nil {
		c.circuit.Store(true)
	}
}

// grant admits p for channel and mints a credential for it.
func (s *Server) grant(p peer.ID, channel string) (*call, *grant, error) {
	if err := s.admit(p, channel); err != nil {
		return nil, nil, err
	}
	c, err := s.callFor(channel)
	if err != nil {
		return nil, nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if p == s.cfg.Self {
		// This node's own webview holds one credential per call, however
		// many peer connections it relays: it is usable only on loopback.
		for _, o := range c.grants {
			if o.peer == p && (o.used || time.Since(o.minted) < s.grantTTL) {
				return c, o, nil
			}
		}
	}
	g := &grant{user: randHex(16), pass: randB64(32), peer: p, minted: time.Now()}
	var mine []*grant
	for _, o := range c.grants {
		if o.peer == p {
			mine = append(mine, o)
		}
	}
	if len(mine) >= maxGrantsPerPeer {
		// Make room by retiring the oldest credential no live connection is
		// using. One in use stays: its allocation refreshes with it.
		inUse := map[string]bool{}
		for _, cn := range c.conns {
			if cn.user != "" {
				inUse[cn.user] = true
			}
		}
		var oldest *grant
		for _, o := range mine {
			if !inUse[o.user] && (oldest == nil || o.minted.Before(oldest.minted)) {
				oldest = o
			}
		}
		if oldest == nil {
			return nil, nil, ErrQuota
		}
		delete(c.grants, oldest.user)
	}
	c.grants[g.user] = g
	return c, g, nil
}

func (s *Server) admit(p peer.ID, channel string) error {
	if channel == "" || p == "" {
		return ErrRefused
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return ErrClosed
	}
	if s.cfg.Admit == nil {
		return ErrRefused
	}
	if err := s.cfg.Admit(p, channel); err != nil {
		return ErrRefused
	}
	return nil
}

// callFor returns channel's call relay, starting it if need be.
func (s *Server) callFor(channel string) (*call, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	if c := s.calls[channel]; c != nil {
		return c, nil
	}
	if len(s.calls) >= maxCalls {
		return nil, ErrQuota
	}
	c, err := s.newCall(channel)
	if err != nil {
		return nil, public(err)
	}
	s.calls[channel] = c
	go c.watch()
	return c, nil
}

func (s *Server) newCall(channel string) (*call, error) {
	c := &call{
		s:       s,
		channel: channel,
		done:    make(chan struct{}),
		grants:  map[string]*grant{},
		conns:   map[string]*conn{},
		perPeer: map[peer.ID]int{},
	}
	c.sw = newSwitch(func() float64 { return allocRate }, s.global)
	c.tunnel = &tunnelListener{ch: make(chan net.Conn), done: make(chan struct{})}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	c.loop = &loopListener{Listener: ln, c: c}
	c.port = ln.Addr().(*net.TCPAddr).Port
	lf := logging.NewDefaultLoggerFactory()
	lf.DefaultLogLevel = logging.LogLevelError
	gen := generator{c.sw}
	c.srv, err = turn.NewServer(turn.ServerConfig{
		Realm:         realm,
		LoggerFactory: lf,
		AuthHandler:   c.auth,
		ListenerConfigs: []turn.ListenerConfig{
			{Listener: c.tunnel, RelayAddressGenerator: gen, PermissionHandler: c.sw.permit},
			{Listener: c.loop, RelayAddressGenerator: gen, PermissionHandler: c.sw.permit},
		},
	})
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	return c, nil
}

// auth is pion's AuthHandler. A credential is accepted only from a connection
// belonging to the peer it was minted for: a tunnelled stream carries the
// Noise-authenticated peer ID it arrived from, a loopback connection is this
// node's own. One connection uses one credential for its whole life.
func (c *call) auth(user, rlm string, src net.Addr) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	g := c.grants[user]
	if g == nil || rlm != realm {
		return nil, false
	}
	cn := c.conns[src.String()]
	if cn == nil || cn.peer != g.peer {
		return nil, false
	}
	if !g.used && time.Since(g.minted) > c.s.grantTTL {
		delete(c.grants, user)
		return nil, false
	}
	if cn.user != "" && cn.user != user {
		return nil, false
	}
	cn.user = user
	g.used = true
	return turn.GenerateAuthKey(user, realm, g.pass), true
}

// HandleStream serves one inbound /concord/mediarelay stream.
func (s *Server) HandleStream(st network.Stream) {
	p := st.Conn().RemotePeer()
	if s.cfg.Gate == nil || !s.cfg.Gate(p) || !s.allowOpen(p) {
		_ = st.Reset()
		return
	}
	// Streams still in their first frame are bounded too: a grant stream
	// may wait on Admit for a few seconds.
	// One peer may hold only a few of the slots, so a gated peer in no call
	// cannot idle on all of them and starve the members' grants.
	if !s.enterPending(p) {
		_ = st.Reset()
		return
	}
	handed := false
	defer func() {
		if !handed {
			s.leavePending(p)
		}
	}()
	_ = st.SetReadDeadline(time.Now().Add(headerWait))
	var req request
	if err := readMsg(st, &req); err != nil {
		_ = st.Reset()
		return
	}
	circuit := SharedCircuit(st.Conn(), s.cfg.SharedHop)
	switch req.Op {
	case opGrant:
		// The far page may ask a moment before this node's own page has let
		// that peer into the call (Admit says so): wait a little for it.
		c, g, err := s.grant(p, req.Channel)
		for until := time.Now().Add(s.admitWait); errors.Is(err, ErrRefused) && time.Now().Before(until); {
			time.Sleep(admitPoll)
			c, g, err = s.grant(p, req.Channel)
		}
		_ = st.SetWriteDeadline(time.Now().Add(headerWait))
		if err != nil {
			_ = writeMsg(st, reply{Err: public(err).Error()})
			_ = st.Close()
			return
		}
		if circuit {
			c.circuit.Store(true)
		}
		_ = writeMsg(st, reply{OK: true, User: g.user, Pass: g.pass})
		_ = st.Close()
	case opTURN:
		_ = st.SetWriteDeadline(time.Now().Add(headerWait))
		cn, c, err := s.openTunnel(p, req.Channel, st, circuit)
		if err != nil {
			_ = writeMsg(st, reply{Err: public(err).Error()})
			_ = st.Close()
			return
		}
		if circuit {
			c.circuit.Store(true)
		}
		if err := writeMsg(st, reply{OK: true}); err != nil {
			_ = cn.Close()
			return
		}
		_ = st.SetDeadline(time.Time{})
		s.leavePending(p)
		handed = true
		select {
		case c.tunnel.ch <- cn:
		case <-c.tunnel.done:
			_ = cn.Close()
		}
	default:
		_ = st.Reset()
	}
}

// enterPending takes a first-frame slot for p, if both the node's and p's
// own share have one free.
func (s *Server) enterPending(p peer.ID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending >= maxPending || s.pendBy[p] >= maxPendingPerPeer {
		return false
	}
	if s.pendBy == nil {
		s.pendBy = map[peer.ID]int{}
	}
	s.pending++
	s.pendBy[p]++
	return true
}

func (s *Server) leavePending(p peer.ID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending--
	if s.pendBy[p]--; s.pendBy[p] <= 0 {
		delete(s.pendBy, p)
	}
}

// openTunnel admits a TURN stream into channel's call and registers it under
// a synthetic address of its own.
//
// pion keys an allocation by the client's five-tuple and builds it only from a
// *net.TCPAddr or *net.UDPAddr: any other net.Addr type collapses every client
// onto one tuple. So every stream gets a distinct address in TEST-NET-2
// (198.51.100.0/24), and the call's table maps it back to the peer. An address
// still held by a live stream is never handed out again, however far the
// counter has wrapped: that would hand the new stream the old one's
// allocation and credential.
func (s *Server) openTunnel(p peer.ID, channel string, st network.Stream, circuit bool) (*conn, *call, error) {
	if err := s.admit(p, channel); err != nil {
		return nil, nil, err
	}
	s.mu.Lock()
	c := s.calls[channel]
	s.mu.Unlock()
	if c == nil {
		// A TURN stream comes after a grant, which started the call.
		return nil, nil, ErrRefused
	}
	cn := &conn{Conn: streamConn{st}, peer: p, local: &net.TCPAddr{IP: relayIP, Port: 3478}, stream: st}
	if circuit {
		// Voice and low-bitrate video only, in each direction of this
		// connection: it rides somebody's relay circuit.
		cn.limit = newBucket(func() float64 { return circuitRate })
		cn.limitOut = newBucket(func() float64 { return circuitRate })
	}
	cn.touch()

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.perPeer[p] >= maxStreamsPerPeer {
		return nil, nil, ErrQuota
	}
	s.mu.Lock()
	if s.streams >= maxStreams || s.calls[channel] != c {
		s.mu.Unlock()
		return nil, nil, ErrQuota
	}
	var remote *net.TCPAddr
	for tries := 0; tries < 64; tries++ {
		s.seq++
		n := s.seq
		a := &net.TCPAddr{IP: net.IPv4(198, 51, 100, byte(1+(n/60000)%250)), Port: int(1024 + n%60000)}
		if c.conns[a.String()] == nil {
			remote = a
			break
		}
	}
	if remote == nil {
		s.mu.Unlock()
		return nil, nil, ErrQuota
	}
	s.streams++
	s.mu.Unlock()
	cn.remote = remote
	key := remote.String()
	c.perPeer[p]++
	c.conns[key] = cn
	cn.release = func() {
		c.mu.Lock()
		if c.conns[key] == cn {
			delete(c.conns, key)
		}
		c.perPeer[p]--
		if c.perPeer[p] <= 0 {
			delete(c.perPeer, p)
		}
		c.mu.Unlock()
		s.mu.Lock()
		s.streams--
		s.mu.Unlock()
	}
	c.cutIfSilent(cn)
	return cn, c, nil
}

// cutIfSilent closes cn unless it has authenticated within authWait: a
// connection holding a slot without a credential is holding it for nothing.
func (c *call) cutIfSilent(cn *conn) {
	time.AfterFunc(c.s.authWait, func() {
		c.mu.Lock()
		authed := cn.user != ""
		c.mu.Unlock()
		if !authed {
			_ = cn.Close()
		}
	})
}

// watch rechecks the call's members and cuts idle connections, until the call
// ends.
func (c *call) watch() {
	t := time.NewTicker(c.s.recheck)
	defer t.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-t.C:
		}
		c.recheck()
	}
}

func (c *call) recheck() {
	// This node itself first: the switch went off or it left the call, and
	// the call's relay goes with it.
	if c.s.admit(c.s.cfg.Self, c.channel) != nil {
		c.s.closeCall(c)
		return
	}
	c.mu.Lock()
	peers := map[peer.ID]bool{}
	for _, g := range c.grants {
		peers[g.peer] = true
	}
	for _, cn := range c.conns {
		peers[cn.peer] = true
	}
	c.mu.Unlock()
	refused := map[peer.ID]bool{}
	for p := range peers {
		if p != c.s.cfg.Self && c.s.admit(p, c.channel) != nil {
			refused[p] = true
		}
	}
	now := time.Now()
	var cut []*conn
	c.mu.Lock()
	for u, g := range c.grants {
		if refused[g.peer] || (!g.used && now.Sub(g.minted) > c.s.grantTTL) {
			delete(c.grants, u)
		}
	}
	for _, cn := range c.conns {
		if refused[cn.peer] || now.Sub(cn.lastActive()) > c.s.idle {
			cut = append(cut, cn)
		}
	}
	c.mu.Unlock()
	for _, cn := range cut {
		_ = cn.Close()
	}
}

// CloseCall ends channel's relay, if there is one: this node left the call.
func (s *Server) CloseCall(channel string) {
	s.mu.Lock()
	c := s.calls[channel]
	s.mu.Unlock()
	if c != nil {
		s.closeCall(c)
	}
}

func (s *Server) closeCall(c *call) {
	c.once.Do(func() {
		s.mu.Lock()
		if s.calls[c.channel] == c {
			delete(s.calls, c.channel)
		}
		s.mu.Unlock()
		close(c.done)
		_ = c.srv.Close() // closes both listeners
		c.mu.Lock()
		conns := make([]*conn, 0, len(c.conns))
		for _, cn := range c.conns {
			conns = append(conns, cn)
		}
		c.grants = map[string]*grant{}
		c.mu.Unlock()
		for _, cn := range conns {
			_ = cn.Close()
		}
		c.sw.closeAll()
	})
}

// Close ends every call and refuses new ones.
func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	calls := make([]*call, 0, len(s.calls))
	for _, c := range s.calls {
		calls = append(calls, c)
	}
	s.mu.Unlock()
	for _, c := range calls {
		s.closeCall(c)
	}
}

// Reopen undoes Close, for a switch turned back on.
func (s *Server) Reopen() {
	s.mu.Lock()
	s.closed = false
	s.mu.Unlock()
}

// Stats is what the relay is doing, for tests and the reachability panel.
type Stats struct {
	Calls, Streams, Allocations int
	Delivered, Dropped          int64
}

func (s *Server) Stats() Stats {
	s.mu.Lock()
	calls := make([]*call, 0, len(s.calls))
	for _, c := range s.calls {
		calls = append(calls, c)
	}
	st := Stats{Calls: len(s.calls), Streams: s.streams}
	s.mu.Unlock()
	for _, c := range calls {
		st.Allocations += c.sw.count()
		st.Delivered += c.sw.delivered.Load()
		st.Dropped += c.sw.dropped.Load()
	}
	return st
}

// ---- connections ----------------------------------------------------------

// conn is a client connection as pion sees it, with the peer it belongs to.
type conn struct {
	net.Conn
	peer          peer.ID
	user          string // the one credential this connection may use (guarded by call.mu)
	local, remote net.Addr
	stream        network.Stream // nil on loopback
	last          atomic.Int64
	once          sync.Once
	release       func()

	// limit and limitOut cap the media each way on a connection that rides a
	// relay circuit; nil elsewhere. Only whole data frames are dropped, so
	// the TURN conversation itself is never cut short.
	limit, limitOut *bucket
	fr              frames
}

func (c *conn) touch()                { c.last.Store(time.Now().UnixNano()) }
func (c *conn) lastActive() time.Time { return time.Unix(0, c.last.Load()) }

func (c *conn) Read(b []byte) (int, error) {
	return c.fr.read(c, b)
}

func (c *conn) Write(b []byte) (int, error) {
	if c.limitOut != nil && isData(b) && !c.limitOut.take(len(b)) {
		return len(b), nil // dropped, as a datagram over the rate would be
	}
	n, err := c.Conn.Write(b)
	if n > 0 {
		c.touch()
	}
	return n, err
}

func (c *conn) LocalAddr() net.Addr  { return c.local }
func (c *conn) RemoteAddr() net.Addr { return c.remote }

func (c *conn) Close() error {
	c.once.Do(func() {
		if c.stream != nil {
			_ = c.stream.Reset()
		} else {
			_ = c.Conn.Close()
		}
		if c.release != nil {
			c.release()
		}
	})
	return nil
}

// streamConn adapts a libp2p stream to net.Conn. pion reads only the
// addresses, which conn supplies.
type streamConn struct{ network.Stream }

func (streamConn) LocalAddr() net.Addr  { return nil }
func (streamConn) RemoteAddr() net.Addr { return nil }

// tunnelListener hands admitted streams to pion as accepted connections.
type tunnelListener struct {
	ch    chan net.Conn
	done  chan struct{}
	once  sync.Once
	drain drain
}

func (l *tunnelListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		if cn, ok := c.(*conn); ok {
			return l.drain.hand(cn), nil
		}
		return c, nil
	case <-l.done:
		l.drain.wait()
		return nil, net.ErrClosed
	}
}

func (l *tunnelListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *tunnelListener) Addr() net.Addr { return &net.TCPAddr{IP: relayIP, Port: 3478} }

// loopListener is the call's loopback TCP listener for this node's own
// webview. It speaks TURN and nothing else; without the credential the
// webview got over the bridge, a local process gets a 401.
type loopListener struct {
	net.Listener
	c     *call
	drain drain
}

func (l *loopListener) Accept() (net.Conn, error) {
	for {
		raw, err := l.Listener.Accept()
		if err != nil {
			l.drain.wait()
			return nil, err
		}
		if tc, ok := raw.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
		c := l.c
		select {
		case <-c.done:
			_ = raw.Close()
			l.drain.wait()
			return nil, net.ErrClosed
		default:
		}
		cn := &conn{Conn: raw, peer: c.s.cfg.Self, local: raw.LocalAddr(), remote: raw.RemoteAddr()}
		cn.touch()
		key := raw.RemoteAddr().String()
		c.mu.Lock()
		if c.loops >= maxLoopConns {
			c.mu.Unlock()
			_ = raw.Close()
			continue
		}
		c.loops++
		c.conns[key] = cn
		c.mu.Unlock()
		cn.release = func() {
			c.mu.Lock()
			if c.conns[key] == cn {
				delete(c.conns, key)
			}
			c.loops--
			c.mu.Unlock()
		}
		c.cutIfSilent(cn)
		return l.drain.hand(cn), nil
	}
}

// drainWait bounds how long a closed listener holds back its error for
// connection loops that have not returned.
const drainWait = 5 * time.Second

// drain holds a closed listener's Accept error until pion's loops for the
// connections it accepted have returned. pion closes the listener's
// allocation manager as soon as Accept fails, while such a loop may still be
// handling a CreatePermission: the manager's Close then reads a permission's
// timer before the loop has set it, a data race that can lose as a nil
// pointer panic. Each loop closes its connection when it returns, so a count
// of those closes says when the manager can be closed. Accept is called from
// one goroutine, so Add and Wait never overlap.
type drain struct{ wg sync.WaitGroup }

func (d *drain) hand(cn *conn) net.Conn {
	d.wg.Add(1)
	return &pionConn{conn: cn, d: d}
}

func (d *drain) wait() {
	done := make(chan struct{})
	go func() { d.wg.Wait(); close(done) }()
	t := time.NewTimer(drainWait)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	}
}

// pionConn is a conn as handed to pion: pion's Close, the last thing its
// loop does, also marks the loop finished. Closing the conn itself (the call
// ending, a silent connection cut) does not.
type pionConn struct {
	*conn
	d    *drain
	once sync.Once
}

func (p *pionConn) Close() error {
	err := p.conn.Close()
	p.once.Do(p.d.wg.Done)
	return err
}

// ---- helpers --------------------------------------------------------------

// OnCircuit reports whether a libp2p connection runs through a relay circuit.
// Concord's relays run circuits without per-circuit limits (so gossipsub
// rides them), which leaves them unmarked as "limited"; the address says it.
func OnCircuit(c network.Conn) bool {
	if c.Stat().Limited {
		return true
	}
	_, err := c.RemoteMultiaddr().ValueForProtocol(multiaddr.P_CIRCUIT)
	return err == nil
}

// SharedCircuit reports whether a connection rides a relay circuit through a
// shared relay: the case the circuit caps (circuitRate here, the page's video
// ceiling) exist for, since that hop is somebody's small public machine. A
// circuit through a hop shared does not claim (a member's or the user's own
// relay) is not capped. A circuit whose hop cannot be read counts as shared.
func SharedCircuit(c network.Conn, shared func(peer.ID) bool) bool {
	if !OnCircuit(c) {
		return false
	}
	hop, ok := CircuitHop(c.RemoteMultiaddr())
	return !ok || shared == nil || shared(hop)
}

// CircuitHop returns the relay a circuit address goes through: the peer named
// just before /p2p-circuit.
func CircuitHop(a multiaddr.Multiaddr) (peer.ID, bool) {
	if a == nil {
		return "", false
	}
	var hop peer.ID
	found := false
	multiaddr.ForEach(a, func(c multiaddr.Component) bool {
		switch c.Protocol().Code {
		case multiaddr.P_P2P:
			if id, err := peer.Decode(c.Value()); err == nil {
				hop = id
			}
		case multiaddr.P_CIRCUIT:
			found = hop != ""
			return false
		}
		return true
	})
	return hop, found
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		log.Panicf("mediarelay: no randomness: %v", err)
	}
	return hex.EncodeToString(b)
}

func randB64(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		log.Panicf("mediarelay: no randomness: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
