package net

import (
	"context"
	"crypto/tls"
	"testing"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/quic-go/quic-go"

	"github.com/ZahakJ/concord/internal/identity"
)

// What the transport's own key exchange is, per transport, between two
// builds of this tree (docs/POST-QUANTUM.md, "The transport").
//
// QUIC is TLS 1.3 from Go's crypto/tls, which offers and prefers the hybrid
// group X25519MLKEM768 unless a curve list says otherwise; neither libp2p nor
// quic-go sets one. So a QUIC connection between two current builds is
// already hybrid, by a default nobody here chose. This test is what turns
// that default into something the tree notices losing: a dependency or a Go
// release that drops it fails here.
//
// TCP is Noise XX over X25519 and nothing else. The test states that too, so
// the document cannot drift from the code.
func TestTransportKeyExchange(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	connect := func(t *testing.T, addr string) (a, b *Host) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		idA, _ := identity.Generate()
		idB, _ := identity.Generate()
		a, err := New(ctx, Config{Identity: idA, ListenAddrs: []string{addr}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = a.Close() })
		b, err = New(ctx, Config{Identity: idB, ListenAddrs: []string{addr}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = b.Close() })
		if err := a.Libp2p().Connect(ctx, peer.AddrInfo{ID: b.Libp2p().ID(), Addrs: b.Libp2p().Addrs()}); err != nil {
			t.Fatal(err)
		}
		return a, b
	}

	t.Run("quic is hybrid", func(t *testing.T) {
		a, b := connect(t, "/ip4/127.0.0.1/udp/0/quic-v1")
		conns := a.Libp2p().Network().ConnsToPeer(b.Libp2p().ID())
		if len(conns) == 0 {
			t.Fatal("no connection")
		}
		for _, c := range conns {
			var qc *quic.Conn
			if !c.As(&qc) {
				t.Fatalf("a connection on a QUIC-only host is not QUIC: %s", c.ConnState().Transport)
			}
			st := qc.ConnectionState().TLS
			if st.Version != tls.VersionTLS13 {
				t.Fatalf("TLS version %x", st.Version)
			}
			if st.CurveID != tls.X25519MLKEM768 {
				t.Fatalf("QUIC key exchange is %v, want X25519MLKEM768", st.CurveID)
			}
		}
	})

	t.Run("tcp is noise", func(t *testing.T) {
		a, b := connect(t, "/ip4/127.0.0.1/tcp/0")
		conns := a.Libp2p().Network().ConnsToPeer(b.Libp2p().ID())
		if len(conns) == 0 {
			t.Fatal("no connection")
		}
		for _, c := range conns {
			if sec := c.ConnState().Security; sec != "/noise" {
				t.Fatalf("TCP security is %q; if TLS is now preferred, update docs/POST-QUANTUM.md and this test", sec)
			}
		}
	})
}
