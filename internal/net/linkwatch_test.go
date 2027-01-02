package net

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/host/autorelay"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	pbv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/pb"
	"github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/identity"
)

// kindConn is a connection reduced to what LinkKind reads.
type kindConn struct {
	network.Conn
	addr    multiaddr.Multiaddr
	limited bool
}

func (c kindConn) RemoteMultiaddr() multiaddr.Multiaddr { return c.addr }
func (c kindConn) Stat() network.ConnStats {
	var s network.ConnStats
	s.Limited = c.limited
	return s
}

// The journal's kind of a connection says how it travels and through which
// door, and never any part of the address.
func TestLinkKindNamesNoAddress(t *testing.T) {
	relayID := "12D3KooWEpWxCZQWzdfhaoLAonXHsrtPWxX1RMq5ocDFVJ5wDmje"
	cases := []struct {
		addr    string
		limited bool
		want    string
	}{
		{"/ip4/203.0.113.7/tcp/4001", false, "direct-v4 tcp"},
		{"/ip6/2001:db8::42/udp/4001/quic-v1", false, "direct-v6 quic"},
		{"/ip4/198.51.100.9/tcp/443/tls/ws", false, "direct-v4 wss"},
		{"/ip4/198.51.100.9/tcp/443/wss", false, "direct-v4 wss"},
		{"/dns4/relay.example.org/tcp/4001/p2p/" + relayID + "/p2p-circuit", false, "relay tcp"},
		{"/ip4/203.0.113.7/udp/4001/quic-v1/p2p/" + relayID + "/p2p-circuit", true, "relay quic limited"},
	}
	for _, c := range cases {
		got := LinkKind(kindConn{addr: multiaddr.StringCast(c.addr), limited: c.limited})
		if got != c.want {
			t.Errorf("LinkKind(%s) = %q, want %q", c.addr, got, c.want)
		}
		for _, leak := range []string{"203.0", "2001:", "198.51", "example", "4001", "443", relayID[:12], "/"} {
			if strings.Contains(got, leak) {
				t.Errorf("LinkKind(%s) = %q carries %q from the address", c.addr, got, leak)
			}
		}
	}
}

// Every connection that opens or closes is told, not only a peer's first and
// last (a direct link opening beside a relayed one is neither).
func TestOnConnChangeHearsEveryConnection(t *testing.T) {
	ctx := context.Background()
	idA, _ := identity.Generate()
	idB, _ := identity.Generate()
	a := newTestHost(t, idA)
	b := newTestHost(t, idB)

	var mu sync.Mutex
	heard := 0
	a.OnConnChange(func(p peer.ID) {
		if p == b.PeerID() {
			mu.Lock()
			heard++
			mu.Unlock()
		}
	})
	count := func() int { mu.Lock(); defer mu.Unlock(); return heard }

	if err := a.Connect(ctx, b.AddrInfo()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	waitFor(t, 5*time.Second, func() bool { return count() >= 1 })
	if k := a.LinkKinds(b.PeerID()); k == "" || strings.Contains(k, "127.") {
		t.Fatalf("LinkKinds = %q, want a kind and no address", k)
	}

	opened := len(a.Libp2p().Network().ConnsToPeer(b.PeerID()))
	if got := count(); got != opened {
		t.Fatalf("heard %d changes for %d connections opened", got, opened)
	}
	// And each close, the last one included, after the connection has left
	// the swarm's list, so a reader sees the state after the change.
	var kindsAtLast string
	a.OnConnChange(func(p peer.ID) {
		if p == b.PeerID() {
			mu.Lock()
			heard++
			kindsAtLast = a.LinkKinds(p)
			mu.Unlock()
		}
	})
	_ = b.Close()
	waitFor(t, 5*time.Second, func() bool { return count() >= 2*opened })
	mu.Lock()
	defer mu.Unlock()
	if kindsAtLast != "" {
		t.Fatalf("after the last close the peer still shows %q", kindsAtLast)
	}
}

// The reservation events reach the app, with a refusal's reason from a closed
// list that never repeats the error's text.
func TestRelayTracerTellsReservations(t *testing.T) {
	tr := &relayTracer{MetricsTracer: autorelay.NewMetricsTracer()}
	var got []string
	f := func(event, reason string) { got = append(got, event+"|"+reason) }
	tr.cb.Store(&f)

	tr.ReservationRequestFinished(false, nil)
	tr.ReservationRequestFinished(true, nil) // a renewal that worked says nothing
	tr.ReservationRequestFinished(false, client.ReservationError{Status: pbv2.Status_RESOURCE_LIMIT_EXCEEDED, Reason: "at /ip4/203.0.113.7"})
	tr.ReservationRequestFinished(false, fmt.Errorf("failed to connect: dial /ip4/203.0.113.7/tcp/4001: %w", errors.New("connection refused")))
	tr.ReservationRequestFinished(true, context.DeadlineExceeded)
	tr.ReservationEnded(2)

	want := []string{
		ReservationGained + "|",
		ReservationRefused + "|relay full",
		ReservationRefused + "|could not connect to the relay",
		ReservationRenewRefused + "|timed out",
		ReservationLost + "|",
		ReservationLost + "|",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("told:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, g := range got {
		if strings.Contains(g, "203.0") {
			t.Fatalf("a reason carries an address: %q", g)
		}
	}
}

func TestLinkShapeDropsCounts(t *testing.T) {
	if got := LinkShape("direct-v4 quic ×3 + relay tcp"); got != "direct-v4 quic + relay tcp" {
		t.Fatalf("LinkShape = %q", got)
	}
	if LinkShape("") != "" {
		t.Fatal("LinkShape of nothing is something")
	}
}
