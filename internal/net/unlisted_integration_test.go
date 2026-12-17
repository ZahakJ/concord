package net

// Two unlisted nodes find each other through a rendezvous by peer ID, while a
// listed node and a stranger running a DHT server on the same rendezvous never
// connect to either, never see their addresses in the listing, and are never
// dialled by their lookups. A control proves the stranger IS handed out as a
// "closer peer", so the last assertion cannot pass for the wrong reason.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	drouting "github.com/libp2p/go-libp2p/p2p/discovery/routing"
	"github.com/libp2p/go-libp2p/p2p/security/noise"

	"github.com/ZahakJ/concord/internal/identity"
)

// connLog records every peer that ever held a connection to a host.
type connLog struct {
	mu   sync.Mutex
	seen map[peer.ID]bool
}

func watchConns(h host.Host) *connLog {
	l := &connLog{seen: map[peer.ID]bool{}}
	h.Network().Notify(&network.NotifyBundle{ConnectedF: func(_ network.Network, c network.Conn) {
		l.mu.Lock()
		l.seen[c.RemotePeer()] = true
		l.mu.Unlock()
	}})
	return l
}

func (l *connLog) had(p peer.ID) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seen[p]
}

// strangerServer is a stock libp2p node running a DHT server, connected to the
// rendezvous, and listed under the Concord key like any listed node.
func strangerServer(t *testing.T, ctx context.Context, rdv peer.AddrInfo) (host.Host, *dht.IpfsDHT, *connLog) {
	t.Helper()
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"), libp2p.Security(noise.ID, noise.New))
	if err != nil {
		t.Fatal(err)
	}
	log := watchConns(h)
	kd, err := dht.New(h, dht.Mode(dht.ModeServer), dht.BootstrapPeers(rdv))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kd.Close(); _ = h.Close() })
	if err := h.Connect(ctx, rdv); err != nil {
		t.Fatal(err)
	}
	_ = kd.Bootstrap(ctx)
	// Listed, like any listed node: an unlisted node's discovery will be
	// offered it and must not dial it.
	go func() {
		for ctx.Err() == nil {
			if _, err := drouting.NewRoutingDiscovery(kd).Advertise(ctx, DefaultRendezvous); err == nil {
				return
			}
			time.Sleep(500 * time.Millisecond)
		}
	}()
	return h, kd, log
}

func unlistedHost(t *testing.T, rdv peer.AddrInfo, contacts func() []peer.ID) *Host {
	t.Helper()
	id, _ := identity.Generate()
	h, err := New(context.Background(), Config{
		Identity:       id,
		ListenAddrs:    []string{"/ip4/127.0.0.1/tcp/0"},
		EnableDHT:      true,
		BootstrapPeers: []peer.AddrInfo{rdv},
		Unlisted:       true,
		Contacts:       contacts,
	})
	if err != nil {
		t.Fatalf("unlisted host: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func TestUnlistedNodesMeetByLookupAndStayOffTheListing(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	rdvPI, err := peer.AddrInfoFromString(rendezvousLike(t, ctx, true))
	if err != nil {
		t.Fatal(err)
	}
	rdv := *rdvPI

	stranger, strangerDHT, strangerLog := strangerServer(t, ctx, rdv)

	// A listed node on the same rendezvous: it dials every provider it finds.
	lid, _ := identity.Generate()
	listed, err := New(context.Background(), Config{
		Identity:       lid,
		ListenAddrs:    []string{"/ip4/127.0.0.1/tcp/0"},
		EnableDHT:      true,
		BootstrapPeers: []peer.AddrInfo{rdv},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listed.Close() })
	listedLog := watchConns(listed.h)

	// The two unlisted nodes know only each other's peer IDs.
	var mu sync.Mutex
	var id1, id2 peer.ID
	u1 := unlistedHost(t, rdv, func() []peer.ID { mu.Lock(); defer mu.Unlock(); return []peer.ID{id2} })
	u2 := unlistedHost(t, rdv, func() []peer.ID { mu.Lock(); defer mu.Unlock(); return []peer.ID{id1} })
	mu.Lock()
	id1, id2 = u1.PeerID(), u2.PeerID()
	mu.Unlock()
	u1.KickDiscovery()
	u2.KickDiscovery()

	start := time.Now()
	for !u1.isConnected(id2) {
		if ctx.Err() != nil {
			t.Fatal("the two unlisted nodes never connected")
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Logf("unlisted pair connected after %v", time.Since(start).Round(time.Millisecond))

	// Give the listed node and the stranger several discovery rounds.
	time.Sleep(40 * time.Second)

	// Nobody on the listing sees them.
	provs, err := drouting.NewRoutingDiscovery(strangerDHT).FindPeers(ctx, DefaultRendezvous)
	if err != nil {
		t.Fatal(err)
	}
	sawListed := false
	for p := range provs {
		if p.ID == id1 || p.ID == id2 {
			t.Fatalf("unlisted node %s appears in the listing", p.ID)
		}
		if p.ID == listed.PeerID() {
			sawListed = true
		}
	}
	if !sawListed {
		t.Fatal("control: the listed node is missing from the listing, so the check above proves nothing")
	}
	for _, u := range []peer.ID{id1, id2} {
		if listedLog.had(u) {
			t.Fatalf("listed node held a connection with unlisted %s", u)
		}
		if strangerLog.had(u) {
			t.Fatalf("stranger DHT server held a connection with unlisted %s", u)
		}
	}

	// Control: an unfiltered DHT client doing the same lookup through the same
	// rendezvous IS handed the stranger and dials it. Without this, "the
	// stranger was never dialled" could mean the stranger was never offered.
	ctl, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"), libp2p.Security(noise.ID, noise.New))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctl.Close() })
	ctlDHT, err := dht.New(ctl, dht.Mode(dht.ModeClient), dht.BootstrapPeers(rdv))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctlDHT.Close() })
	if err := ctl.Connect(ctx, rdv); err != nil {
		t.Fatal(err)
	}
	_ = ctlDHT.Bootstrap(ctx)
	// The same self-lookup and refresh the unlisted nodes run, unfiltered.
	deadline := time.Now().Add(20 * time.Second)
	for !strangerLog.had(ctl.ID()) && time.Now().Before(deadline) {
		lc, lcancel := context.WithTimeout(ctx, 5*time.Second)
		_, _ = ctlDHT.GetClosestPeers(lc, string(ctl.ID()))
		lcancel()
		time.Sleep(500 * time.Millisecond)
	}
	if !strangerLog.had(ctl.ID()) {
		t.Fatal("control: an unfiltered client never reached the stranger, so the unlisted check proves nothing")
	}
	// Now force the unlisted node through every DHT path again, after the
	// stranger is known to be handed out: a table refresh, and a lookup of a
	// contact who is nowhere. The stranger must still never hear from it.
	if kd, ok := u1.kdht.(*dht.IpfsDHT); ok {
		<-kd.ForceRefresh()
		lc, lcancel := context.WithTimeout(ctx, 10*time.Second)
		absent, _ := libp2p.New(libp2p.NoListenAddrs)
		_, _ = u1.FindPeer(lc, absent.ID())
		_ = absent.Close()
		lcancel()
	} else {
		t.Fatal("unlisted host has no DHT")
	}
	for _, u := range []peer.ID{id1, id2} {
		if strangerLog.had(u) {
			t.Fatalf("after a forced refresh, the stranger DHT server heard from unlisted %s", u)
		}
	}
	// And u1 holds connections to the rendezvous and its contact only.
	for _, p := range u1.h.Network().Peers() {
		if p != rdv.ID && p != id2 {
			t.Fatalf("unlisted node connected to %s, who is neither its rendezvous nor its contact", p)
		}
	}
	_ = stranger
}
