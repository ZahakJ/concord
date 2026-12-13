package mediarelay

import (
	"testing"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
)

func testID(t *testing.T) peer.ID {
	t.Helper()
	_, pub, err := crypto.GenerateEd25519Key(nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// The hop of a circuit address is the peer before /p2p-circuit, never the
// far end after it; a direct address has none.
func TestCircuitHop(t *testing.T) {
	hop, far := testID(t), testID(t)
	a := multiaddr.StringCast("/ip4/203.0.113.7/tcp/4001/p2p/" + hop.String() + "/p2p-circuit/p2p/" + far.String())
	got, ok := CircuitHop(a)
	if !ok || got != hop {
		t.Fatalf("hop %v %v, want %v", got, ok, hop)
	}
	if _, ok := CircuitHop(multiaddr.StringCast("/ip4/203.0.113.7/tcp/4001/p2p/" + far.String())); ok {
		t.Fatal("a direct address has a hop")
	}
	if _, ok := CircuitHop(multiaddr.StringCast("/p2p-circuit")); ok {
		t.Fatal("a circuit with no hop named has one")
	}
}
