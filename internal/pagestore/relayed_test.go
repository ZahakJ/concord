package pagestore

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"testing"
	"time"

	p2pcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/core/sec"
	"github.com/libp2p/go-libp2p/p2p/muxer/yamux"
	"github.com/libp2p/go-libp2p/p2p/net/upgrader"
	pbv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/pb"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/proto"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/util"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	ma "github.com/multiformats/go-multiaddr"
	mstream "github.com/multiformats/go-multistream"
)

type streamAddr struct{}

func (streamAddr) Network() string { return "stream" }
func (streamAddr) String() string  { return "stream" }

// streamConn is a stream as a connection, for the Noise session a peer
// offers inside a circuit it opened itself.
type streamConn struct {
	network.Stream
	local, remote ma.Multiaddr
}

func (c streamConn) LocalAddr() net.Addr           { return streamAddr{} }
func (c streamConn) RemoteAddr() net.Addr          { return streamAddr{} }
func (c streamConn) LocalMultiaddr() ma.Multiaddr  { return c.local }
func (c streamConn) RemoteMultiaddr() ma.Multiaddr { return c.remote }

// poseAsRelay is a peer x on n's direct listener that opens the stop
// protocol itself, as a relay would, says CONNECT from a new identity y,
// and, if the store answers OK, runs Noise inside as y and asks `heads`.
// It returns the stop answer (or the error before one) and whether y's
// `heads` was answered.
func poseAsRelay(t *testing.T, n *node, xk p2pcrypto.PrivKey) (pbv2.Status, error, bool) {
	t.Helper()
	x, err := NewHost(xk, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	x.Peerstore().AddAddrs(n.h.ID(), n.h.Addrs(), peerstore.PermanentAddrTTL)
	s, err := x.NewStream(ctx(t), n.h.ID(), proto.ProtoIDv2Stop)
	if err != nil {
		return 0, err, false
	}
	defer s.Reset()
	yk, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
	yid, _ := peer.IDFromPrivateKey(yk)
	if err := util.NewDelimitedWriter(s).WriteMsg(&pbv2.StopMessage{Type: pbv2.StopMessage_CONNECT.Enum(), Peer: &pbv2.Peer{Id: []byte(yid)}}); err != nil {
		return 0, err, false
	}
	var resp pbv2.StopMessage
	_ = s.SetReadDeadline(time.Now().Add(10 * time.Second))
	if err := util.NewDelimitedReader(s, 4096).ReadMsg(&resp); err != nil {
		return 0, err, false
	}
	_ = s.SetReadDeadline(time.Time{})
	if resp.GetStatus() != pbv2.Status_OK {
		return resp.GetStatus(), nil, false
	}
	muxers := []upgrader.StreamMuxer{{ID: yamux.ID, Muxer: yamux.DefaultTransport}}
	nz, err := noise.New(noise.ID, yk, muxers)
	if err != nil {
		t.Fatal(err)
	}
	rm := &network.NullResourceManager{}
	up, err := upgrader.New([]sec.SecureTransport{nz}, muxers, nil, rm, nil)
	if err != nil {
		t.Fatal(err)
	}
	tpt, err := tcp.NewTCPTransport(up, rm, nil)
	if err != nil {
		t.Fatal(err)
	}
	pc := streamConn{Stream: s,
		local:  ma.StringCast("/p2p/" + x.ID().String() + "/p2p-circuit/p2p/" + yid.String()),
		remote: ma.StringCast("/p2p/" + x.ID().String() + "/p2p-circuit/p2p/" + n.h.ID().String())}
	cc, err := up.Upgrade(ctx(t), tpt, pc, network.DirOutbound, n.h.ID(), &network.NullScope{})
	if err != nil {
		return pbv2.Status_OK, nil, false
	}
	defer cc.Close()
	ms, err := cc.OpenStream(ctx(t))
	if err != nil {
		return pbv2.Status_OK, nil, false
	}
	_ = ms.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := mstream.SelectOneOf([]protocol.ID{Protocol}, ms); err != nil {
		return pbv2.Status_OK, nil, false
	}
	if err := writeHeader(ms, Request{Verb: VerbHeads, Since: "all", Max: 1 << 20}); err != nil {
		return pbv2.Status_OK, nil, false
	}
	_ = ms.CloseWrite()
	var hr Response
	return pbv2.Status_OK, nil, readHeader(ms, &hr) == nil && hr.OK
}

// TestOnlyListedRelays (review 3a, M3; the reviewer's
// TestProbeAnyPeerIsARelay): a store that takes relayed sessions from its
// listed relays takes no stop stream from any other peer, so a peer on its
// direct listener cannot bring in an identity of its own as a "relayed"
// session. The same peer, listed, is answered: the test sees the
// difference. An empty list is refused.
func TestOnlyListedRelays(t *testing.T) {
	clk := newClock()
	listedKey, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
	listed, _ := peer.IDFromPrivateKey(listedKey)
	n := startNode(t, testConfig(t.TempDir(), clk))
	if err := AcceptRelayed(n.h, nil); !errors.Is(err, ErrNoRelays) {
		t.Fatalf("no relays: %v", err)
	}
	if err := AcceptRelayed(n.h, []peer.ID{listed}); err != nil {
		t.Fatal(err)
	}
	xk, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
	status, err, heads := poseAsRelay(t, n, xk)
	if err == nil && status == pbv2.Status_OK || heads {
		t.Fatalf("a peer the store holds no reservation at: stop answered %v, heads %v", status, heads)
	}
	status, err, heads = poseAsRelay(t, n, listedKey)
	if err != nil || status != pbv2.Status_OK || !heads {
		t.Fatalf("a listed relay: %v %v heads %v", status, err, heads)
	}
}

// TestKeepReservationSilentRelay (review 3a, L1; the reviewer's
// TestProbeKeepReservationSilentRelay): a relay that takes the stream and
// says nothing does not hold KeepReservation past its context.
func TestKeepReservationSilentRelay(t *testing.T) {
	sk, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
	silent, err := NewHost(sk, []string{testListen})
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	silent.Network().SetStreamHandler(func(s network.Stream) {}) // held, never negotiated
	hk, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
	h, err := NewHost(hk, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- KeepReservation(c, h, peer.AddrInfo{ID: silent.ID(), Addrs: silent.Addrs()}) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a reservation at a silent relay")
		}
	case <-time.After(6 * time.Second):
		t.Fatal("KeepReservation with a 2 s context had not returned after 6 s")
	}
	// And within reserveWait with no deadline of the caller's.
	prev := reserveWait
	reserveWait = time.Second
	defer func() { reserveWait = prev }()
	go func() {
		done <- KeepReservation(context.Background(), h, peer.AddrInfo{ID: silent.ID(), Addrs: silent.Addrs()})
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a reservation at a silent relay")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("KeepReservation with no deadline of its own had not returned after 5 s")
	}
}
