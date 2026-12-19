package net

import (
	"context"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"

	"github.com/ZahakJ/concord/internal/identity"
)

// TestRememberedPeerRedialledWithoutDHT: a node with no rendezvous whose
// remembered peers all sit at private addresses runs no DHT — and the startup
// dial of remembered peers lived inside the DHT's bootstrap loop, so it never
// happened. With mDNS off or unable to cross the network, a member that
// restarted came back connected to nobody, and every guild it was in went
// silent. The remembered peer must be dialled whether or not there is a DHT.
func TestRememberedPeerRedialledWithoutDHT(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	aID, _ := identity.Generate()
	a, err := New(ctx, Config{Identity: aID})
	if err != nil {
		t.Fatalf("New A: %v", err)
	}
	defer a.Close()

	var private []multiaddr.Multiaddr
	for _, m := range a.AddrInfo().Addrs {
		if manet.IsPrivateAddr(m) || manet.IsIPLoopback(m) {
			private = append(private, m)
		}
	}
	if len(private) == 0 {
		t.Skip("no private address to remember")
	}
	bID, _ := identity.Generate()
	b, err := New(ctx, Config{
		Identity:        bID,
		EnableDHT:       false, // what wantDHT decides for a LAN-only install
		RememberedPeers: []peer.AddrInfo{{ID: a.PeerID(), Addrs: private}},
	})
	if err != nil {
		t.Fatalf("New B: %v", err)
	}
	defer b.Close()

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if b.h.Network().Connectedness(a.PeerID()) == network.Connected {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("a remembered peer at a private address was never dialled")
}

// TestStaleRememberedPeerFoundByLookup: a remembered peer whose address went
// stale (it restarted, and its listen ports are new) is found by a targeted
// DHT lookup of its peer id. The rendezvous key could not be relied on to
// stand in: a provider query returns a random hundred of everyone who has
// advertised it, so with a crowded key two restarted members stayed apart and
// a call between them rang nobody. Here the two advertise under different
// keys, which is that crowd at its limit: discovery can never introduce them,
// and the stale address cannot either.
func TestStaleRememberedPeerFoundByLookup(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot, err := peer.AddrInfoFromString(relayRendezvous(t, ctx))
	if err != nil {
		t.Fatal(err)
	}
	loopback := []string{"/ip4/127.0.0.1/tcp/0"}

	bID, _ := identity.Generate()
	b, err := New(ctx, Config{
		Identity: bID, ListenAddrs: loopback, EnableDHT: true,
		BootstrapPeers: []peer.AddrInfo{*boot}, Rendezvous: "test/listing-b",
	})
	if err != nil {
		t.Fatalf("New B: %v", err)
	}
	defer b.Close()
	waitConnected(t, b, boot.ID, "B to reach the rendezvous")

	// Where B listened before its restart: nothing answers there now.
	stale := multiaddr.StringCast("/ip4/127.0.0.1/tcp/9")
	aID, _ := identity.Generate()
	a, err := New(ctx, Config{
		Identity: aID, ListenAddrs: loopback, EnableDHT: true,
		BootstrapPeers:  []peer.AddrInfo{*boot},
		Rendezvous:      "test/listing-a",
		RememberedPeers: []peer.AddrInfo{{ID: b.PeerID(), Addrs: []multiaddr.Multiaddr{stale}}},
	})
	if err != nil {
		t.Fatalf("New A: %v", err)
	}
	defer a.Close()
	waitConnected(t, a, b.PeerID(), "A to find B, remembered at a stale address, by its peer id")
}

func waitConnected(t *testing.T, h *Host, p peer.ID, what string) {
	t.Helper()
	deadline := time.Now().Add(40 * time.Second)
	for time.Now().Before(deadline) {
		if h.h.Network().Connectedness(p) == network.Connected {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
