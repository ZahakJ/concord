package net

// The media relay over the topology it exists for: a phone and a desktop
// behind two NATs (BlockedIPs) whose only libp2p path is a circuit through the
// rendezvous. The phone's TURN client reaches the desktop's embedded relay
// through a tunnel stream on that circuit, the desktop's through its loopback
// listener, and datagrams cross both ways.

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/pion/logging"
	"github.com/pion/turn/v4"

	"github.com/ZahakJ/concord/internal/mediarelay"
)

func relayTURNClient(t *testing.T, g mediarelay.Grant) (*turn.Client, net.PacketConn) {
	t.Helper()
	addr := strings.TrimSuffix(strings.TrimPrefix(g.URL, "turn:"), "?transport=tcp")
	tc, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	lf := logging.NewDefaultLoggerFactory()
	lf.DefaultLogLevel = logging.LogLevelDisabled
	cl, err := turn.NewClient(&turn.ClientConfig{
		TURNServerAddr: addr, STUNServerAddr: addr,
		Username: g.Username, Password: g.Credential, Realm: "concord",
		Conn: turn.NewSTUNConn(tc), LoggerFactory: lf,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := cl.Listen(); err != nil {
		t.Fatal(err)
	}
	rc, err := cl.Allocate()
	if err != nil {
		t.Fatalf("allocate via %s: %v", g.URL, err)
	}
	t.Cleanup(func() { _ = rc.Close(); cl.Close() })
	return cl, rc
}

func TestMediaRelayOverCircuit(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	boot := relayRendezvous(t, ctx)
	phone := natdHost(t, ctx, boot, "127.0.0.2", "127.0.0.3")
	desk := natdHost(t, ctx, boot, "127.0.0.3", "127.0.0.2")

	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) && circuitAddrOf(desk) == nil {
		time.Sleep(250 * time.Millisecond)
	}
	if circuitAddrOf(desk) == nil {
		t.Fatalf("desk has no relay reservation: %v", desk.Addrs())
	}
	cctx, ccancel := context.WithTimeout(ctx, 20*time.Second)
	defer ccancel()
	if err := phone.Connect(cctx, peer.AddrInfo{ID: desk.PeerID(), Addrs: []multiaddr.Multiaddr{circuitAddrOf(desk)}}); err != nil {
		t.Fatalf("connect over the circuit: %v", err)
	}
	if phone.HasDirect(desk.PeerID()) {
		t.Fatal("a direct connection slipped through the simulated NAT")
	}

	const ch = "call-channel"
	srv := mediarelay.NewServer(mediarelay.Config{
		Self:  desk.PeerID(),
		Gate:  func(p peer.ID) bool { return p == phone.PeerID() },
		Admit: func(p peer.ID, c string) error { return nil },
	})
	defer srv.Close()
	desk.ServeMediaRelay(srv.HandleStream)

	// Identify publishes the handler: the phone learns the desk serves.
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && !phone.ServesMediaRelay(desk.PeerID()) {
		time.Sleep(100 * time.Millisecond)
	}
	if !phone.ServesMediaRelay(desk.PeerID()) {
		t.Fatal("the phone never learned that the desk serves a media relay")
	}

	cl := &mediarelay.Client{
		Open:   func(ctx context.Context, p peer.ID) (network.Stream, error) { return phone.OpenMediaRelay(ctx, p) },
		Direct: phone.HasDirect,
	}
	defer cl.Close()
	pg, err := cl.Grant(ctx, desk.PeerID(), ch)
	if err != nil {
		t.Fatalf("grant over the circuit: %v", err)
	}
	if !pg.Circuit {
		t.Fatal("a grant over a circuit was not marked as one")
	}
	dg, err := srv.LocalGrant(ch)
	if err != nil {
		t.Fatal(err)
	}
	if !dg.Circuit {
		t.Fatal("the desk's call was not marked as riding a circuit")
	}
	pc, prc := relayTURNClient(t, pg)
	dc, drc := relayTURNClient(t, dg)
	if err := pc.CreatePermission(drc.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	if err := dc.CreatePermission(prc.LocalAddr()); err != nil {
		t.Fatal(err)
	}

	// 50 packets a second each way for two seconds, the shape of a voice call.
	const n = 100
	for _, d := range []struct {
		name     string
		from, to net.PacketConn
	}{{"phone to desk", prc, drc}, {"desk to phone", drc, prc}} {
		got := make(chan int, 1)
		go func() {
			buf := make([]byte, 1500)
			k := 0
			for k < n {
				_ = d.to.SetReadDeadline(time.Now().Add(3 * time.Second))
				if _, _, err := d.to.ReadFrom(buf); err != nil {
					break
				}
				k++
			}
			got <- k
		}()
		pkt := make([]byte, 160)
		for i := 0; i < n; i++ {
			copy(pkt, fmt.Sprintf("%04d", i))
			_, _ = d.from.WriteTo(pkt, d.to.LocalAddr())
			time.Sleep(20 * time.Millisecond)
		}
		if k := <-got; k < n*9/10 {
			t.Fatalf("%s: %d of %d datagrams arrived", d.name, k, n)
		}
	}
	for _, c := range desk.Libp2p().Network().ConnsToPeer(phone.PeerID()) {
		if !mediarelay.OnCircuit(c) {
			t.Fatalf("the tunnel did not ride the circuit: %s", c.RemoteMultiaddr())
		}
	}
	if st := srv.Stats(); st.Streams != 1 || st.Allocations != 2 {
		t.Fatalf("relay stats %+v", st)
	}
}
