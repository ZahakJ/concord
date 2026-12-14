package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	ma "github.com/multiformats/go-multiaddr"

	cnet "github.com/ZahakJ/concord/internal/net"
)

// doorNode is a node made as main.go makes it (default resource manager,
// Concord's relay resources), behind a gateway with the door, and the
// address devices dial.
func doorNode(t *testing.T) (host.Host, peer.AddrInfo, *httptest.Server) {
	t.Helper()
	res, err := cnet.RendezvousRelayResourcesFromEnv(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	node, err := libp2p.New(
		libp2p.Security(noise.ID, noise.New),
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0/ws"),
		libp2p.EnableRelayService(relay.WithResources(res)),
		libp2p.ForceReachabilityPublic(),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { node.Close() })
	var target string
	for _, a := range node.Addrs() {
		if isLoopbackWS(a) {
			ip, _ := a.ValueForProtocol(ma.P_IP4)
			port, _ := a.ValueForProtocol(ma.P_TCP)
			target = ip + ":" + port
		}
	}
	front := httptest.NewUnstartedServer(nil)
	front.Config = guestServer("", withP2PWS(target, http.NewServeMux()))
	front.Start()
	t.Cleanup(front.Close)
	fp := front.Listener.Addr().String()
	fp = fp[strings.LastIndex(fp, ":")+1:]
	return node, peer.AddrInfo{ID: node.ID(), Addrs: []ma.Multiaddr{ma.StringCast(fmt.Sprintf("/ip4/127.0.0.1/tcp/%s/ws", fp))}}, front
}

// Review 26, W1. Devices through the door are as many addresses to the node
// as they have callers' addresses: 24 devices from 24 callers all stay
// connected and all get a relay reservation, past the relay's per-address
// cap that once took the whole door at 16.
func TestTheDoorCountsEachCallerAsItsOwnAddress(t *testing.T) {
	old := doorCaller
	doorCaller = func(r *http.Request) string { return r.RemoteAddr } // each test connection its own caller
	t.Cleanup(func() { doorCaller = old })
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	node, info, _ := doorNode(t)

	const n = 24
	connected, reserved := 0, 0
	for i := 0; i < n; i++ {
		h, err := libp2p.New(libp2p.Security(noise.ID, noise.New), libp2p.NoListenAddrs, libp2p.EnableRelay())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		if err := h.Connect(ctx, info); err != nil {
			t.Fatalf("device %d: %v", i+1, err)
		}
		time.Sleep(100 * time.Millisecond)
		if len(h.Network().ConnsToPeer(node.ID())) > 0 {
			connected++
		}
		if _, err := client.Reserve(ctx, h, info); err != nil {
			t.Errorf("device %d: reservation refused: %v", i+1, err)
		} else {
			reserved++
		}
	}
	if connected != n || reserved != n {
		t.Fatalf("of %d devices, %d connected and %d reserved", n, connected, reserved)
	}
	// And the node sees them at distinct loopback addresses, none of them 127.0.0.1.
	seen := map[string]bool{}
	for _, c := range node.Network().Conns() {
		ip, _ := c.RemoteMultiaddr().ValueForProtocol(ma.P_IP4)
		if ip == "127.0.0.1" {
			t.Errorf("a door caller reached the node from 127.0.0.1")
		}
		seen[ip] = true
	}
	if len(seen) < n-1 { // two of 24 hashes may share an address; more is not chance
		t.Errorf("%d devices arrived from only %d addresses", n, len(seen))
	}
}

// The door holds at most doorPerCaller connections per caller and
// doorTotal in all, and answers 503 past either.
func TestTheDoorCapsConnectionsPerCallerAndInAll(t *testing.T) {
	oldPer, oldTotal := doorPerCaller, doorTotal
	t.Cleanup(func() { doorPerCaller, doorTotal = oldPer, oldTotal })
	_, _, front := doorNode(t)
	addr := front.Listener.Addr().String()

	// open sends a WebSocket upgrade for "/" and returns the status line; the
	// connection stays open (held by the node) until closed.
	open := func(t *testing.T) (net.Conn, string) {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		nonce := make([]byte, 16)
		_, _ = rand.Read(nonce)
		fmt.Fprintf(c, "GET / HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: %s\r\n\r\n", base64.StdEncoding.EncodeToString(nonce))
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		line, _ := bufio.NewReader(c).ReadString('\n')
		return c, strings.TrimSpace(line)
	}
	check := func(t *testing.T, held int) {
		var conns []net.Conn
		defer func() {
			for _, c := range conns {
				c.Close()
			}
		}()
		for i := 0; i < held; i++ {
			c, line := open(t)
			conns = append(conns, c)
			if !strings.Contains(line, "101") {
				t.Fatalf("connection %d: %q, want 101", i+1, line)
			}
		}
		c, line := open(t)
		c.Close()
		if !strings.Contains(line, "503") {
			t.Fatalf("connection past the cap: %q, want 503", line)
		}
	}

	t.Run("per caller", func(t *testing.T) {
		doorPerCaller, doorTotal = 2, 100
		check(t, 2)
	})
	// The connections above are gone once closed: the door frees its slots.
	time.Sleep(200 * time.Millisecond)
	t.Run("in all", func(t *testing.T) {
		old := doorCaller
		doorCaller = func(r *http.Request) string { return r.RemoteAddr }
		t.Cleanup(func() { doorCaller = old })
		doorPerCaller, doorTotal = 100, 3
		check(t, 3)
	})
}

func TestDoorSourceIsTheCallersOwnLoopbackAddress(t *testing.T) {
	a, b := doorSource("198.51.100.7"), doorSource("203.0.113.9")
	if !a.Equal(doorSource("198.51.100.7")) {
		t.Fatal("not stable for one caller")
	}
	if a.Equal(b) {
		t.Fatal("two callers on one address")
	}
	for _, ip := range []net.IP{a, b} {
		v4 := ip.To4()
		if v4 == nil || v4[0] != 127 || ip.Equal(net.IPv4(127, 0, 0, 1)) || v4[3] == 0 || v4[3] == 255 {
			t.Fatalf("source %v is not a usable loopback address of its own", ip)
		}
	}
}
