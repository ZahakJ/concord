package net

import (
	"context"
	"fmt"
	stdnet "net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
)

func TestKeepAlivePace(t *testing.T) {
	if got := keepAliveFor(false); got != 10*time.Second {
		t.Errorf("a desktop probes every %s, want 10s", got)
	}
	if got := keepAliveFor(true); got != 30*time.Second {
		t.Errorf("a phone probes every %s, want 30s", got)
	}
	if keepAliveFor(false)+keepAliveTimeout > 20*time.Second {
		t.Errorf("a desktop takes %s to find a dead path, want 20s at most", keepAliveFor(false)+keepAliveTimeout)
	}
}

// darkProxy forwards TCP to target until dark() is called. From then on the
// connections it holds carry nothing either way and stay open: a path that
// stopped without a reset.
type darkProxy struct {
	ln    stdnet.Listener
	mu    sync.Mutex
	conns []*atomic.Bool
}

func newDarkProxy(t *testing.T, listenIP, target string) *darkProxy {
	t.Helper()
	ln, err := stdnet.Listen("tcp", listenIP+":0")
	if err != nil {
		t.Fatalf("proxy listen: %v", err)
	}
	p := &darkProxy{ln: ln}
	var open []stdnet.Conn
	var openMu sync.Mutex
	t.Cleanup(func() {
		_ = ln.Close()
		openMu.Lock()
		for _, c := range open {
			_ = c.Close()
		}
		openMu.Unlock()
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			up, err := stdnet.Dial("tcp", target)
			if err != nil {
				_ = c.Close()
				continue
			}
			openMu.Lock()
			open = append(open, c, up)
			openMu.Unlock()
			dark := &atomic.Bool{}
			p.mu.Lock()
			p.conns = append(p.conns, dark)
			p.mu.Unlock()
			pipe := func(dst, src stdnet.Conn) {
				buf := make([]byte, 32<<10)
				for {
					n, err := src.Read(buf)
					if err != nil {
						if !dark.Load() {
							_ = dst.Close()
						}
						return
					}
					if dark.Load() {
						continue
					}
					if _, err := dst.Write(buf[:n]); err != nil {
						return
					}
				}
			}
			go pipe(up, c)
			go pipe(c, up)
		}
	}()
	return p
}

func (p *darkProxy) dark() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.conns {
		c.Store(true)
	}
}

// Two devices whose only path is the relay, and one leg of it stops carrying
// packets without a reset. Both must stop counting the other as connected
// within 25 seconds: until they do, what they publish goes nowhere and nothing
// is left in a mailbox for it.
//
// A probe is due one interval after the last thing the other end sent, so the
// path goes dark right after traffic on both legs: the slowest case, and the
// same one every run. At the library's 30-second pace it takes 40 seconds.
func TestADarkRelayPathIsNoticedInSeconds(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	boot := relayRendezvous(t, ctx) // /ip4/127.0.0.1/tcp/PORT/p2p/ID
	parts := strings.Split(boot, "/")
	px := newDarkProxy(t, "127.0.0.5", "127.0.0.1:"+parts[4])
	_, port, _ := stdnet.SplitHostPort(px.ln.Addr().String())
	bootA := fmt.Sprintf("/ip4/127.0.0.5/tcp/%s/p2p/%s", port, parts[6])

	relayID, err := peer.Decode(parts[6])
	if err != nil {
		t.Fatal(err)
	}
	// a reaches the relay through the proxy only.
	a := natdHost(t, ctx, bootA, "127.0.0.6", "127.0.0.7", "127.0.0.1")
	b := natdHost(t, ctx, boot, "127.0.0.7", "127.0.0.6", "127.0.0.5")

	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) && circuitAddrOf(a) == nil {
		time.Sleep(250 * time.Millisecond)
	}
	if circuitAddrOf(a) == nil {
		t.Fatalf("no relay reservation through the proxy: %v", a.Addrs())
	}
	cctx, ccancel := context.WithTimeout(ctx, 20*time.Second)
	defer ccancel()
	if err := b.Connect(cctx, peer.AddrInfo{ID: a.PeerID(), Addrs: []multiaddr.Multiaddr{circuitAddrOf(a)}}); err != nil {
		t.Fatalf("connect over the relay: %v", err)
	}
	for _, c := range b.Libp2p().Network().ConnsToPeer(a.PeerID()) {
		if !strings.Contains(c.RemoteMultiaddr().String(), "p2p-circuit") {
			t.Fatalf("a direct connection slipped through: %s", c.RemoteMultiaddr())
		}
	}
	// Let the new connection's opening exchanges finish, then put traffic on
	// both legs: from here every probe timer on the path has a full interval
	// to run.
	time.Sleep(8 * time.Second)
	for _, to := range []peer.ID{relayID, b.PeerID()} {
		pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
		_, err := a.PingRTT(pctx, to)
		pcancel()
		if err != nil {
			t.Fatalf("ping before the path went dark: %v", err)
		}
	}

	px.dark()
	gone := time.Now()
	var aAt, bAt time.Duration
	for time.Since(gone) < 60*time.Second && (aAt == 0 || bAt == 0) {
		if aAt == 0 && !a.HasConnection(b.PeerID()) {
			aAt = time.Since(gone)
		}
		if bAt == 0 && !b.HasConnection(a.PeerID()) {
			bAt = time.Since(gone)
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("the path went dark; the device behind it noticed after %s, the other after %s (0s: not within a minute)",
		aAt.Round(100*time.Millisecond), bAt.Round(100*time.Millisecond))
	const limit = 25 * time.Second
	if aAt == 0 || aAt > limit {
		t.Errorf("the device behind the dark path still counted its peer connected after %s", limit)
	}
	if bAt == 0 || bAt > limit {
		t.Errorf("the other device still counted its peer connected after %s", limit)
	}
}
