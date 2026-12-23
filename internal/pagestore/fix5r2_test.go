package pagestore

// Social slice 5 fix round 2 (fix check 5, L-c): a get that fails before
// its request is written says no body crossed; one that fails after it
// says nothing, so the reader charges all it asked.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"

	"github.com/ZahakJ/concord/internal/pages"
)

func r2Hosts(t *testing.T) (srv host.Host, c *Client) {
	t.Helper()
	mk := func() host.Host {
		h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"), libp2p.Transport(tcp.NewTCPTransport), libp2p.Security(noise.ID, noise.New))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.Close() })
		return h
	}
	srv, cli := mk(), mk()
	if err := cli.Connect(context.Background(), peer.AddrInfo{ID: srv.ID(), Addrs: srv.Addrs()}); err != nil {
		t.Fatal(err)
	}
	return srv, &Client{H: cli, Node: srv.ID()}
}

func TestClientGetUnsentCountsZero(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var slot pages.Slot
	name := strings.Repeat("ab", 32)

	// No handler: the protocol is refused before the request is written.
	_, c := r2Hosts(t)
	_, err := c.Get(ctx, slot, name, 1<<20)
	if n, ok := ReadCount(err); err == nil || !ok || n != 0 || errors.Is(err, ErrRefused) {
		t.Fatalf("before the request: %v, count %d %v; want a ReadError of 0", err, n, ok)
	}

	// The request read, then the stream reset: what crossed is not known.
	srv, c := r2Hosts(t)
	srv.SetStreamHandler(Protocol, func(s network.Stream) {
		var req Request
		_ = readHeader(s, &req)
		_ = s.Reset()
	})
	_, err = c.Get(ctx, slot, name, 1<<20)
	if _, ok := ReadCount(err); err == nil || ok {
		t.Fatalf("after the request: %v, count said %v; want no count", err, ok)
	}
}
