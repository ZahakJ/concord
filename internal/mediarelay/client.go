package mediarelay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
)

// Client is the phone half: a loopback TCP listener per relayed call whose
// every connection is copied byte for byte into a libp2p stream to the relay.
// It parses no TURN; the webview speaks TURN to the relay through it.
type Client struct {
	// Open opens a stream to relay on Protocol, accepting a limited (relay
	// circuit) connection.
	Open func(ctx context.Context, relay peer.ID) (network.Stream, error)
	// Direct reports whether a connection to relay that is not a relay
	// circuit is open. Optional; used to give hole punching a moment before a
	// tunnel commits to the circuit for its whole life.
	Direct func(relay peer.ID) bool
	// SharedHop: as Config.SharedHop, for the Circuit a grant reports.
	SharedHop func(peer.ID) bool

	mu    sync.Mutex
	shims map[shimKey]*shim
}

type shimKey struct {
	relay   peer.ID
	channel string
}

// shim is one call's loopback listener towards one relay.
type shim struct {
	ln    net.Listener
	port  int
	mu    sync.Mutex
	conns map[net.Conn]bool
}

// Grant asks relay for a credential for channel and returns the TURN server
// entry the webview should use: this device's loopback pipe and that
// credential. The pipe is opened on first use and stays until CloseChannel.
func (c *Client) Grant(ctx context.Context, relay peer.ID, channel string) (Grant, error) {
	st, err := c.Open(ctx, relay)
	if err != nil {
		return Grant{}, err
	}
	defer st.Close()
	// The relay may hold a grant request for admitWait before answering.
	deadline := time.Now().Add(admitWait + headerWait)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = st.SetDeadline(deadline)
	if err := writeMsg(st, request{Op: opGrant, Channel: channel}); err != nil {
		_ = st.Reset()
		return Grant{}, err
	}
	var r reply
	if err := readMsg(st, &r); err != nil {
		_ = st.Reset()
		return Grant{}, err
	}
	if !r.OK || r.User == "" || r.Pass == "" {
		if r.Err == ErrRefused.Error() {
			return Grant{}, ErrRefused
		}
		return Grant{}, fmt.Errorf("mediarelay: relay refused: %s", r.Err)
	}
	sh, err := c.shim(relay, channel)
	if err != nil {
		return Grant{}, err
	}
	return Grant{
		URL:        fmt.Sprintf("turn:127.0.0.1:%d?transport=tcp", sh.port),
		Username:   r.User,
		Credential: r.Pass,
		Circuit:    SharedCircuit(st.Conn(), c.SharedHop),
	}, nil
}

func (c *Client) shim(relay peer.ID, channel string) (*shim, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := shimKey{relay, channel}
	if sh := c.shims[k]; sh != nil {
		return sh, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	sh := &shim{ln: ln, port: ln.Addr().(*net.TCPAddr).Port, conns: map[net.Conn]bool{}}
	if c.shims == nil {
		c.shims = map[shimKey]*shim{}
	}
	c.shims[k] = sh
	go c.serve(sh, relay, channel)
	return sh, nil
}

func (c *Client) serve(sh *shim, relay peer.ID, channel string) {
	for {
		lc, err := sh.ln.Accept()
		if err != nil {
			return
		}
		sh.mu.Lock()
		// Wider than the relay's per-peer quota on purpose: a local process
		// that opens connections it cannot authenticate is cut by the relay
		// within authWait, and must not hold the webview's own slots here.
		if len(sh.conns) >= maxShimConns {
			sh.mu.Unlock()
			_ = lc.Close()
			continue
		}
		sh.conns[lc] = true
		sh.mu.Unlock()
		go func() {
			defer func() {
				_ = lc.Close()
				sh.mu.Lock()
				delete(sh.conns, lc)
				sh.mu.Unlock()
			}()
			c.pipe(lc, relay, channel)
		}()
	}
}

// pipe carries one webview TURN connection to the relay and back.
func (c *Client) pipe(lc net.Conn, relay peer.ID, channel string) {
	if tc, ok := lc.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	if c.Direct != nil && !c.Direct(relay) {
		// A stream is bound to the connection it opens on for its whole life,
		// so a moment spent letting hole punching finish keeps the call off
		// the rendezvous circuit when a direct path is about to exist.
		until := time.Now().Add(holePunchWait)
		for time.Now().Before(until) && !c.Direct(relay) {
			time.Sleep(100 * time.Millisecond)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), headerWait)
	st, err := c.Open(ctx, relay)
	cancel()
	if err != nil {
		return
	}
	_ = st.SetDeadline(time.Now().Add(headerWait))
	if err := writeMsg(st, request{Op: opTURN, Channel: channel}); err != nil {
		_ = st.Reset()
		return
	}
	var r reply
	if err := readMsg(st, &r); err != nil || !r.OK {
		_ = st.Reset()
		return
	}
	_ = st.SetDeadline(time.Time{})
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(st, lc)
		_ = st.CloseWrite()
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(lc, st)
		if tc, ok := lc.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
	// One direction ended: the other has nothing left to say either. TURN over
	// TCP is one conversation; half of it is not worth keeping.
	_ = st.Reset()
	_ = lc.Close()
	<-done
}

// CloseChannel closes the pipes for channel: this device left the call.
func (c *Client) CloseChannel(channel string) {
	c.mu.Lock()
	var gone []*shim
	for k, sh := range c.shims {
		if k.channel == channel {
			gone = append(gone, sh)
			delete(c.shims, k)
		}
	}
	c.mu.Unlock()
	for _, sh := range gone {
		sh.close()
	}
}

// Close closes every pipe.
func (c *Client) Close() {
	c.mu.Lock()
	gone := c.shims
	c.shims = nil
	c.mu.Unlock()
	for _, sh := range gone {
		sh.close()
	}
}

func (sh *shim) close() {
	_ = sh.ln.Close()
	sh.mu.Lock()
	for lc := range sh.conns {
		_ = lc.Close()
	}
	sh.mu.Unlock()
}

// ErrNoRelay means neither end of the call serves a relay.
var ErrNoRelay = errors.New("mediarelay: no relay for this call")
