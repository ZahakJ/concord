package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	rcmgr "github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	"github.com/libp2p/go-libp2p/x/rate"
	ma "github.com/multiformats/go-multiaddr"
)

// The node's raw libp2p port behind a front that speaks the PROXY protocol.
//
// Behind fly.io the socket peer of every TCP connection is the edge, not the
// device. libp2p counts connections by that address, so everybody on tcp/4001
// shared what one address may have: eight connections at a time, and after a
// burst of sixteen one new one every five seconds. The rest are turned away
// and have to come by another door. Nothing has to change on the node for this
// to start: enough people do.
//
// With CONCORD_TCP_PROXY_PROTO=1 the node's own listener moves to loopback,
// and this one takes the public port. It reads the header the front opens each
// connection with (proxyproto.go) and dials the node's listener from a
// loopback address of that caller's own, as the HTTPS door does (doorSource),
// so the relay counts its reservations by caller. libp2p counts no connections
// from loopback, so that is done here (edgePerCaller, newEdgeRate). Everything
// after the header is passed on unread: who a device is, is still proven by
// its key to the node itself. The header decides only whose limits a
// connection is charged to.
//
// Two rules keep a caller from choosing that. A connection that does not begin
// with a header is closed, never taken as it is. And only the first header is
// read: a caller's own comes after the front's, as libp2p bytes, and fails the
// handshake. What remains is the front: whoever can reach this port without
// passing it can name any caller, so the switch belongs only where nobody can.
// This port is on every IPv4 interface: closing the ways around the front is
// the operator's.

// tcpEdgeOn reports whether the front in front of the libp2p port opens every
// connection with a PROXY header. It is said, not guessed from fly: a node
// that read headers with no front writing them would believe its callers, and
// one that did not read them would take the header for a broken handshake.
// Any other value stops the node: taken for "off", it would cut off everybody
// on this port without a word.
func tcpEdgeOn() (bool, error) {
	switch v := os.Getenv("CONCORD_TCP_PROXY_PROTO"); v {
	case "", "0":
		return false, nil
	case "1":
		return true, nil
	default:
		return false, fmt.Errorf("CONCORD_TCP_PROXY_PROTO is %q: set it to 1, or leave it unset", v)
	}
}

// p2pTCPPort is the loopback port of the node's own TCP listener then.
func p2pTCPPort() string {
	if p := os.Getenv("CONCORD_P2P_TCP_PORT"); p != "" {
		return p
	}
	return "4003"
}

const (
	// edgePerCaller is how many connections one caller may hold: as many as
	// the relay gives one address reservations.
	edgePerCaller = 16
	// edgeTotal bounds the descriptors of this listener, whatever the machine.
	edgeTotal = 512
	// edgeWaiting is how many connections may be waiting for their header.
	edgeWaiting = 128
	// edgeHeaderWithin is how long one may take to send it. The front writes
	// it before anything of the caller's.
	edgeHeaderWithin = 5 * time.Second
	// edgeWriteWithin is how long a caller may take nothing of what is sent to
	// it. Past that it is gone, and without a limit its place would be too: the
	// node hanging up is not noticed while a write to the caller waits.
	edgeWriteWithin = time.Minute
)

// newEdgeRate is how often one caller may connect: what libp2p allows an
// address that reaches a node directly (rcmgr conn_rate_limiter.go).
func newEdgeRate() *rate.SubnetLimiter {
	l := rate.Limit{RPS: 0.2, Burst: 16}
	return &rate.SubnetLimiter{
		IPv4SubnetLimits: []rate.SubnetLimit{{PrefixLength: 32, Limit: l}},
		IPv6SubnetLimits: []rate.SubnetLimit{
			{PrefixLength: 56, Limit: l},
			{PrefixLength: 48, Limit: rate.Limit{RPS: 0.5, Burst: 80}},
		},
		GracePeriod: time.Minute,
	}
}

// edgeShare names whose share a connection is counted in: an IPv4 address, or
// an IPv6 /56, the narrower of the two libp2p counts by. A provider gives one
// line that much, and counted by the /64 one line would be 256 callers.
func edgeShare(src net.IP) string {
	if src.To4() != nil {
		return limitKey(src)
	}
	return src.Mask(net.CIDRMask(56, 128)).String() + "/56"
}

// nodeInbound is how many inbound connections libp2p takes on this machine, by
// every door together (libp2p.DefaultResourceManager): 64 up to 1 GB of memory.
// Past it libp2p hangs up and logs nothing.
func nodeInbound() int {
	return rcmgr.DefaultLimits.AutoScale().ToPartialLimitConfig().System.ConnsInbound.Build(0)
}

// edgeTotalOf is how many of them this port may hold. It stays below the
// node's own limit, so that connections held here leave the other doors some,
// and the refusal a caller meets is mostly the one that is logged. It does not
// bound those still in their handshake: libp2p takes 32 at once on a small
// machine, by every door together, and gives each 15 seconds.
func edgeTotalOf(inbound int) int { return min(edgeTotal, inbound*3/4) }

// Why a connection was not passed on, as the log says it.
var (
	errNoEdgeHeader = errors.New("it came without a PROXY header. Declare the TCP service with handlers = [\"proxy_proto\"] (version v2), infra/rendezvous/fly.rendezvous.toml, or unset CONCORD_TCP_PROXY_PROTO")
	errEdgeHeader   = errors.New("its PROXY header is not one this node reads (version 2, TCP over IPv4 or IPv6)")
	errEdgeFull     = errors.New("as many as this port takes are open or waiting")
	errEdgeCaller   = errors.New("its caller holds as many as one may")
	errEdgePace     = errors.New("its caller opens them faster than one may")
	errEdgeNode     = errors.New("the node's own listener did not take it")
)

type tcpEdge struct {
	target       string // the node's own listener
	limit        *doorLimit
	rate         *rate.SubnetLimiter
	waiting      chan struct{}
	perCaller    int
	total        int
	headerWithin time.Duration
	writeWithin  time.Duration

	mu    sync.Mutex
	noted map[error]*refusal
	log   io.Writer
}

// refusal is one reason's place in the log.
type refusal struct {
	at     time.Time // when it was last reported
	untold int       // how many more there were since
}

func newTCPEdge(target string, total int) *tcpEdge {
	return &tcpEdge{
		target:       target,
		limit:        &doorLimit{by: map[string]int{}},
		rate:         newEdgeRate(),
		waiting:      make(chan struct{}, edgeWaiting),
		perCaller:    edgePerCaller,
		total:        total,
		headerWithin: edgeHeaderWithin,
		writeWithin:  edgeWriteWithin,
		noted:        map[error]*refusal{},
		log:          os.Stderr,
	}
}

// serve takes connections until ctx ends. An error from Accept, out of
// descriptors for one, is waited out: returning would close the node's port.
func (e *tcpEdge) serve(ctx context.Context, ln net.Listener) {
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stop()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			fmt.Fprintln(os.Stderr, "libp2p: accept on the public tcp port:", err)
			time.Sleep(time.Second)
			continue
		}
		select {
		case e.waiting <- struct{}{}:
			go e.pass(ctx, c)
		default:
			e.refused(errEdgeFull)
			_ = c.Close()
		}
	}
}

// pass reads the header, then carries bytes both ways until either side
// closes. libp2p keeps its own liveness, and cuts a caller that never
// completes its handshake.
func (e *tcpEdge) pass(ctx context.Context, front net.Conn) {
	defer front.Close()
	src, err := edgeCaller(front, e.headerWithin)
	<-e.waiting
	if err != nil {
		e.refused(err)
		return
	}
	if src == nil {
		return // a port scan, or the front asking whether the port is open
	}
	ip, _ := netip.AddrFromSlice(src)
	caller := limitKey(src)
	if !e.rate.Allow(ip.Unmap(), time.Now()) {
		e.refused(errEdgePace)
		return
	}
	share := edgeShare(src)
	if err := e.limit.takeUpTo(share, e.perCaller, e.total); err != nil {
		e.refused(err)
		return
	}
	defer e.limit.give(share)
	d := net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{IP: doorSource(caller)}}
	back, err := d.DialContext(ctx, "tcp", e.target)
	if err != nil {
		if ctx.Err() == nil {
			e.refused(errEdgeNode)
		}
		return
	}
	defer back.Close()
	go func() {
		_, _ = io.Copy(back, front)
		_ = back.Close()
		_ = front.Close()
	}()
	_, _ = io.Copy(edgeWriter{front, e.writeWithin}, back)
}

// edgeWriter writes to the caller, each write within its time.
type edgeWriter struct {
	c      net.Conn
	within time.Duration
}

func (w edgeWriter) Write(b []byte) (int, error) {
	_ = w.c.SetWriteDeadline(time.Now().Add(w.within))
	return w.c.Write(b)
}

// edgeCaller reads the front's header off c and nothing past it. The address
// is nil when there is nobody to pass on: opened and closed, or the front
// speaking for itself.
func edgeCaller(c net.Conn, within time.Duration) (net.IP, error) {
	_ = c.SetReadDeadline(time.Now().Add(within))
	fixed := make([]byte, proxyHeaderLen)
	if n, err := io.ReadFull(c, fixed); err != nil {
		if n == 0 {
			return nil, nil
		}
		return nil, errNoEdgeHeader
	}
	if !isProxySig(fixed) {
		return nil, errNoEdgeHeader
	}
	h, err := readProxyBody(fixed, c)
	if err != nil {
		return nil, errEdgeHeader
	}
	_ = c.SetReadDeadline(time.Time{})
	if h.src == nil {
		return nil, nil
	}
	return h.src.IP, nil
}

// refused says why a connection was closed, at most once a minute for each
// reason and with how many there were, and never whose it was: a node that
// turns people away looks like a quiet one otherwise.
func (e *tcpEdge) refused(why error) {
	now := time.Now()
	e.mu.Lock()
	r := e.noted[why]
	if r != nil && now.Sub(r.at) < time.Minute {
		r.untold++
		e.mu.Unlock()
		return
	}
	more := 0
	if r != nil {
		more = r.untold
	}
	e.noted[why] = &refusal{at: now}
	e.mu.Unlock()
	fmt.Fprintf(e.log, "libp2p: REFUSING CLIENTS: a connection on the public tcp port was closed: %v (%d more since this was last said)\n", why, more)
}

// listening reports whether h took the loopback address the edge passes
// connections to. A host starts when any one of its addresses does.
func listening(h host.Host, port string) bool {
	want := ma.StringCast("/ip4/127.0.0.1/tcp/" + port)
	for _, a := range h.Network().ListenAddresses() {
		if a.Equal(want) {
			return true
		}
	}
	return false
}

// tcpEdgeAddrs puts the address devices dial in the place of the loopback
// listener, which nobody else can: a device builds its circuit address from
// what the node says of itself. Any other address for plain tcp is left out: it
// could only be what callers say they see, and behind this edge a few of them
// are enough to be believed.
func tcpEdgeAddrs(host, port, loopPort string, next func([]ma.Multiaddr) []ma.Multiaddr) func([]ma.Multiaddr) []ma.Multiaddr {
	loop := ma.StringCast("/ip4/127.0.0.1/tcp/" + loopPort)
	var public ma.Multiaddr
	if host != "" {
		public, _ = ma.NewMultiaddr("/dns/" + host + "/tcp/" + port)
	}
	return func(in []ma.Multiaddr) []ma.Multiaddr {
		out := make([]ma.Multiaddr, 0, len(in)+1)
		if public != nil {
			out = append(out, public)
		}
		for _, a := range in {
			_, last := ma.SplitLast(a)
			if a.Equal(loop) || (last != nil && last.Protocol().Code == ma.P_TCP) {
				continue
			}
			out = append(out, a)
		}
		return next(out)
	}
}
