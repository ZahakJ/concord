package main

// Review 3b's findings on the rendezvous's side, as tests. Every listener
// is 127.0.0.1:0; no rendezvous is started (the host is built from the
// options run() uses for its relay, relayOption, and nothing else of it).

import (
	"context"
	"encoding/binary"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	pbv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/pb"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/proto"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/util"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	ma "github.com/multiformats/go-multiaddr"

	cnet "github.com/ZahakJ/concord/internal/net"
	"github.com/ZahakJ/concord/internal/storerelay"
)

type addrConn struct {
	network.Conn
	a ma.Multiaddr
}

func (c addrConn) RemoteMultiaddr() ma.Multiaddr { return c.a }

// TestStorePoolClientKey (review 3b, L1): off fly the pool counts a store
// circuit under the connection's public address, and refuses one whose
// address is loopback (the HTTPS door's splice: the same caller would be a
// second key), private, link-local or a carrier's shared range (a proxy or
// a LAN: one key for everybody behind it).
func TestStorePoolClientKey(t *testing.T) {
	was := behindFly
	t.Cleanup(func() { behindFly = was })
	behindFly = false
	pool, err := storePoolFromEnv(envOf(map[string]string{"CONCORD_STORE_RELAY_NODES": testID(t).String()}))
	if err != nil || pool == nil || pool.ClientKey == nil {
		t.Fatal(pool, err)
	}
	caller := "198.51.100.7"
	for in, want := range map[string]string{
		"/ip4/" + caller + "/tcp/50000":                  caller,
		"/ip4/" + caller + "/udp/50000/quic-v1":          caller,
		"/ip6/2001:db8:1:2:3:4:5:6/tcp/1":                "2001:db8:1:2::/64",
		"/ip4/" + doorSource(caller).String() + "/tcp/1": "",
		"/ip4/127.0.0.1/tcp/1":                           "",
		"/ip6/::1/tcp/1":                                 "",
		"/ip4/10.1.2.3/tcp/1":                            "",
		"/ip4/192.168.1.2/tcp/1":                         "",
		"/ip4/172.16.0.9/tcp/1":                          "",
		"/ip4/169.254.1.1/tcp/1":                         "",
		"/ip4/100.64.0.1/tcp/1":                          "",
		"/ip6/fe80::1/tcp/1":                             "",
		"/ip6/fd00::1/tcp/1":                             "",
		"/ip4/0.0.0.0/tcp/1":                             "",
	} {
		k, ok := pool.ClientKey(addrConn{a: ma.StringCast(in)})
		if ok != (want != "") || k != want {
			t.Errorf("%s: %q %v, want %q", in, k, ok, want)
		}
	}
	if _, ok := pool.ClientKey(addrConn{a: ma.StringCast("/dns/example.com/tcp/1")}); ok {
		t.Error("a name taken as a client address")
	}
}

// TestStorePoolDefaultNumbers (review 3b, test gap 7): the budgets the
// rendezvous starts with are the ones its documentation states (10 GB a
// day, 256 MiB an address).
func TestStorePoolDefaultNumbers(t *testing.T) {
	pool, err := storePoolFromEnv(envOf(map[string]string{"CONCORD_STORE_RELAY_NODES": testID(t).String()}))
	if err != nil || pool == nil {
		t.Fatal(pool, err)
	}
	if pool.DailyBytes != 10e9 || pool.AddrDailyBytes != 256<<20 || pool.MaxPerAddr != 8 {
		t.Fatalf("%+v", pool)
	}
}

// relayNode is a host built with the options run() gives its relay
// (relayOption, the rendezvous's resources, forced public), on
// 127.0.0.1:0, and with a pool its store relay, as run() starts it. It
// returns once the host speaks the hop protocol.
func relayNode(t *testing.T, pool *storerelay.Config) host.Host {
	t.Helper()
	res := cnet.RendezvousRelayResources()
	h, err := libp2p.New(append(relayOption(pool, res),
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.Transport(tcp.NewTCPTransport),
		libp2p.Security(noise.ID, noise.New),
		libp2p.ForceReachabilityPublic(),
	)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	if pool != nil {
		sr, err := storerelay.New(h, res, *pool)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { sr.Close() })
	}
	for deadline := time.Now().Add(10 * time.Second); !slices.Contains(h.Mux().Protocols(), proto.ProtoIDv2Hop); {
		if time.Now().After(deadline) {
			t.Fatal("the relay never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return h
}

// peerHost is a dial-only host; relayClient gives it the circuit
// transport. Its resource manager refuses nothing, so a refusal is the
// relay's.
func peerHost(t *testing.T, relayClient bool) host.Host {
	t.Helper()
	r := libp2p.DisableRelay()
	if relayClient {
		r = libp2p.EnableRelay()
	}
	h, err := libp2p.New(libp2p.NoListenAddrs, libp2p.Transport(tcp.NewTCPTransport), libp2p.Security(noise.ID, noise.New),
		r, libp2p.ResourceManager(&network.NullResourceManager{}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	return h
}

const xferProto = "/test/xfer/1"

// ordinaryRelayHolds: through r, as an unlisted NAT'd peer sees it, the
// relay is the rendezvous's and not go-libp2p's default: a reservation
// carries no limit; a circuit opened without allowing a limited one moves
// 1 MiB (the default cuts at 128 KiB, and is limited); seventeen circuits
// from one peer are carried (the default stops at 16); twelve peers on
// one address reserve (the default takes 8).
func ordinaryRelayHolds(t *testing.T, r host.Host) {
	t.Helper()
	info := peer.AddrInfo{ID: r.ID(), Addrs: r.Addrs()}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	nat := peerHost(t, true)
	nat.SetStreamHandler(xferProto, func(s network.Stream) {
		defer s.Close()
		var hdr [8]byte
		if _, err := io.ReadFull(s, hdr[:]); err != nil {
			s.Reset()
			return
		}
		_, _ = io.CopyN(s, zeroes{}, int64(binary.BigEndian.Uint64(hdr[:])))
	})
	rsv, err := client.Reserve(ctx, nat, info)
	if err != nil {
		t.Fatal(err)
	}
	if rsv.LimitDuration != 0 || rsv.LimitData != 0 {
		t.Fatalf("a reservation limited to %v and %d bytes", rsv.LimitDuration, rsv.LimitData)
	}
	c := peerHost(t, true)
	if err := c.Connect(ctx, info); err != nil {
		t.Fatal(err)
	}
	c.Peerstore().AddAddr(nat.ID(), r.Addrs()[0].Encapsulate(ma.StringCast("/p2p/"+r.ID().String()+"/p2p-circuit")), peerstore.TempAddrTTL)
	s, err := c.NewStream(ctx, nat.ID(), xferProto) // no WithAllowLimitedConn
	if err != nil {
		t.Fatalf("an unlimited circuit: %v", err)
	}
	var hdr [8]byte
	binary.BigEndian.PutUint64(hdr[:], 1<<20)
	if _, err := s.Write(hdr[:]); err != nil {
		t.Fatal(err)
	}
	_ = s.SetReadDeadline(time.Now().Add(20 * time.Second))
	if n, err := io.Copy(io.Discard, s); err != nil || n != 1<<20 {
		t.Fatalf("1 MiB through a circuit: %d, %v", n, err)
	}
	raw := peerHost(t, false)
	if err := raw.Connect(ctx, info); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 17; i++ {
		hs, err := raw.NewStream(ctx, r.ID(), proto.ProtoIDv2Hop)
		if err != nil {
			t.Fatal(err)
		}
		msg := pbv2.HopMessage{Type: pbv2.HopMessage_CONNECT.Enum(), Peer: util.PeerInfoToPeerV2(peer.AddrInfo{ID: nat.ID()})}
		if err := util.NewDelimitedWriter(hs).WriteMsg(&msg); err != nil {
			t.Fatal(err)
		}
		rd := util.NewDelimitedReader(hs, 4096)
		var resp pbv2.HopMessage
		_ = hs.SetReadDeadline(time.Now().Add(10 * time.Second))
		if err := rd.ReadMsg(&resp); err != nil || resp.GetStatus() != pbv2.Status_OK {
			t.Fatalf("circuit %d from one peer: %v %v", i+1, resp.GetStatus(), err)
		}
		rd.Close()
	}
	for i := 0; i < 12; i++ {
		if _, err := client.Reserve(ctx, peerHost(t, true), info); err != nil {
			t.Fatalf("reservation %d from one address: %v", i+1, err)
		}
	}
}

type zeroes struct{}

func (zeroes) Read(b []byte) (int, error) { clear(b); return len(b), nil }

// TestStorePoolRelayNoList (review 3b, M2): with no list the node's relay
// is go-libp2p's relay service with the rendezvous's resources.
func TestStorePoolRelayNoList(t *testing.T) {
	pool, err := storePoolFromEnv(envOf(map[string]string{}))
	if err != nil || pool != nil {
		t.Fatal(pool, err)
	}
	ordinaryRelayHolds(t, relayNode(t, nil))
}

// TestStorePoolRelayWithList (review 3b, M2): with a list, an unlisted
// peer finds the ordinary relay exactly as with none.
func TestStorePoolRelayWithList(t *testing.T) {
	pool, err := storePoolFromEnv(envOf(map[string]string{"CONCORD_STORE_RELAY_NODES": testID(t).String()}))
	if err != nil || pool == nil {
		t.Fatal(pool, err)
	}
	ordinaryRelayHolds(t, relayNode(t, pool))
}
