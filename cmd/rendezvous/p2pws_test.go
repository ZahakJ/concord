package main

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	ma "github.com/multiformats/go-multiaddr"
)

// A device on a network that lets only HTTPS out reaches the node through the
// guest gateway's port alone, and two such devices reach each other through
// the node's relay. Neither client has a listen address or any route to the
// node's libp2p port: their only way in is a WebSocket to the gateway, which
// hands it to the node's loopback listener. The gateway runs with a 1 s read
// timeout; the stream must outlive it.
func TestLibp2pThroughTheGuestGateway(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	node, err := libp2p.New(
		libp2p.Security(noise.ID, noise.New),
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0/ws"),
		libp2p.EnableRelayService(relay.WithInfiniteLimits()),
		libp2p.ForceReachabilityPublic(),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	var wsTarget string
	for _, a := range node.Addrs() {
		if isLoopbackWS(a) {
			ip, _ := a.ValueForProtocol(ma.P_IP4)
			port, _ := a.ValueForProtocol(ma.P_TCP)
			wsTarget = ip + ":" + port
		}
	}
	if wsTarget == "" {
		t.Fatalf("no loopback ws listener in %v", node.Addrs())
	}

	other := http.NewServeMux()
	other.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })
	front := httptest.NewUnstartedServer(nil)
	front.Config = guestServer("", withP2PWS(wsTarget, other))
	front.Config.ReadTimeout = time.Second
	front.Config.WriteTimeout = time.Second
	front.Start()
	defer front.Close()
	frontPort := front.Listener.Addr().String()
	frontPort = frontPort[strings.LastIndex(frontPort, ":")+1:]

	// The gateway's own routes are untouched.
	if r, err := http.Get(front.URL + "/healthz"); err != nil || r.StatusCode != 200 {
		t.Fatalf("healthz through the gateway: %v %v", r, err)
	}

	door := ma.StringCast(fmt.Sprintf("/ip4/127.0.0.1/tcp/%s/ws", frontPort))
	nodeInfo := peer.AddrInfo{ID: node.ID(), Addrs: []ma.Multiaddr{door}}
	newClient := func() host.Host {
		h, err := libp2p.New(libp2p.Security(noise.ID, noise.New), libp2p.NoListenAddrs, libp2p.EnableRelay())
		if err != nil {
			t.Fatal(err)
		}
		if err := h.Connect(ctx, nodeInfo); err != nil {
			t.Fatalf("connect to the node through the gateway: %v", err)
		}
		return h
	}
	alice := newClient()
	defer alice.Close()
	bashir := newClient()
	defer bashir.Close()

	if _, err := client.Reserve(ctx, alice, nodeInfo); err != nil {
		t.Fatalf("reserve a relay slot through the gateway: %v", err)
	}
	const proto = "/concord-test/echo/1"
	alice.SetStreamHandler(proto, func(s network.Stream) {
		defer s.Close()
		line, _ := bufio.NewReader(s).ReadString('\n')
		_, _ = s.Write([]byte("echo " + line))
	})

	// Past the gateway's read and write timeouts, the same connections still
	// carry traffic: libp2p would quietly redial a dropped one, which would
	// hide a gateway that cuts every connection after its timeout.
	connIDs := func(h host.Host) string {
		var ids []string
		for _, c := range h.Network().ConnsToPeer(node.ID()) {
			ids = append(ids, c.ID())
		}
		return strings.Join(ids, ",")
	}
	before := [2]string{connIDs(alice), connIDs(bashir)}
	time.Sleep(1500 * time.Millisecond)
	if err := alice.Connect(ctx, nodeInfo); err != nil {
		t.Fatal(err)
	}
	if _, err := alice.NewStream(ctx, node.ID(), "/libp2p/circuit/relay/0.2.0/hop"); err != nil {
		t.Fatalf("Alice's connection to the node after the gateway's timeouts: %v", err)
	}
	if err := bashir.Connect(ctx, nodeInfo); err != nil {
		t.Fatal(err)
	}
	if _, err := bashir.NewStream(ctx, node.ID(), "/libp2p/circuit/relay/0.2.0/hop"); err != nil {
		t.Fatalf("Bashir's connection to the node after the gateway's timeouts: %v", err)
	}
	if after := [2]string{connIDs(alice), connIDs(bashir)}; after != before {
		t.Fatalf("connections to the node were replaced across the gateway's timeouts: %v then %v", before, after)
	}

	circuit := door.Encapsulate(ma.StringCast("/p2p/" + node.ID().String() + "/p2p-circuit"))
	if err := bashir.Connect(ctx, peer.AddrInfo{ID: alice.ID(), Addrs: []ma.Multiaddr{circuit}}); err != nil {
		t.Fatalf("reach Alice through the relay: %v", err)
	}
	s, err := bashir.NewStream(network.WithAllowLimitedConn(ctx, "test"), alice.ID(), proto)
	if err != nil {
		t.Fatalf("stream to Alice: %v", err)
	}
	defer s.Close()
	if _, err := s.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	got, err := bufio.NewReader(s).ReadString('\n')
	if err != nil || got != "echo hello\n" {
		t.Fatalf("echo through the relay = %q, %v", got, err)
	}
}

// The node tells others its public HTTPS address, never its loopback listener.
func TestP2PWSAddrsAnnounceThePublicDoor(t *testing.T) {
	pub := p2pWSPublic("rdv.example.com")
	in := []ma.Multiaddr{
		ma.StringCast("/ip4/10.0.0.5/tcp/4001"),
		ma.StringCast("/ip4/127.0.0.1/tcp/4002/ws"),
		ma.StringCast("/ip6/::1/tcp/4002/ws"),
	}
	out := p2pWSAddrs(pub)(in)
	var got []string
	for _, a := range out {
		got = append(got, a.String())
	}
	want := []string{"/ip4/10.0.0.5/tcp/4001", "/dns/rdv.example.com/tcp/443/tls/ws"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("announced %v, want %v", got, want)
	}
	if p2pWSPublic("") != nil {
		t.Fatal("no public host, no public door")
	}
}
