package secrettree

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/thomas-vilte/mls-go/ciphersuite"
)

// Concord addition (see THIRD-PARTY-NOTICES.md).

func deletionTestSecret() *ciphersuite.Secret {
	b := make([]byte, 32)
	for i := range b {
		b[i] = byte(i + 1)
	}
	return ciphersuite.NewSecret(b)
}

// Every leaf's keys are the ones the plain walk from the root gives, in
// whatever order the leaves are asked for, for trees of every shape up to 33
// leaves; and once every leaf has been derived the tree holds no node at all.
func TestDeletionScheduleDerivesTheSameLeaves(t *testing.T) {
	cs := ciphersuite.MLS128DHKEMX25519
	nh := cs.HashLength()
	plain := func(n, leaf uint32) []byte {
		cur := deletionTestSecret()
		pos := leaf
		for n > 1 {
			k := prevPow2(n)
			if pos < k {
				cur, _ = cur.KdfExpandLabel("tree", []byte("left"), nh)
				n = k
			} else {
				cur, _ = cur.KdfExpandLabel("tree", []byte("right"), nh)
				pos -= k
				n -= k
			}
		}
		app, _ := cur.DeriveSecret(cs, "application")
		return app.AsSlice()
	}
	for n := uint32(1); n <= 33; n++ {
		tree, err := NewTree(deletionTestSecret(), n, cs)
		if err != nil {
			t.Fatal(err)
		}
		// An order that is neither ascending nor descending.
		for i := uint32(0); i < n; i++ {
			leaf := (i*7 + 3) % n
			if n%7 == 0 {
				leaf = n - 1 - i
			}
			ls, err := tree.LeafForIndex(leaf)
			if err != nil {
				t.Fatalf("n=%d leaf=%d: %v", n, leaf, err)
			}
			if !bytes.Equal(ls.applicationRatchetSecret.AsSlice(), plain(n, leaf)) {
				t.Fatalf("n=%d leaf=%d: ratchet root differs from the plain derivation", n, leaf)
			}
		}
		if len(tree.leafCache) != int(n) {
			t.Fatalf("n=%d: %d leaves derived", n, len(tree.leafCache))
		}
		if len(tree.nodes) != 0 {
			t.Fatalf("n=%d: %d node secrets left after every leaf was derived", n, len(tree.nodes))
		}
	}
}

// After a leaf is derived, nothing the tree holds or stores derives it again:
// not the root, not a node above it, not a leaf_secret.
func TestADerivedLeafCannotBeDerivedAgain(t *testing.T) {
	cs := ciphersuite.MLS128DHKEMX25519
	tree, _ := NewTree(deletionTestSecret(), 8, cs)
	ls, err := tree.LeafForIndex(5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ls.ApplicationKey(0); err != nil {
		t.Fatal(err)
	}
	if _, err := ls.ApplicationKey(1); err != nil {
		t.Fatal(err)
	}
	state := tree.MarshalFull()
	raw, _ := json.Marshal(state)
	if bytes.Contains(raw, []byte("encryption_secret")) || bytes.Contains(raw, []byte("leaf_secret")) {
		t.Fatalf("stored state names a root or a leaf secret: %s", raw)
	}
	if _, ok := state.Nodes[""]; ok {
		t.Fatal("the root is stored after a leaf was derived from it")
	}
	// Someone holding the stored state drops the leaf's ratchet and asks again.
	delete(state.LeafStates, 5)
	again, err := UnmarshalFull(state, cs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := again.LeafForIndex(5); !errors.Is(err, ErrLeafSecretConsumed) {
		t.Fatalf("leaf 5 derived again from the stored state: %v", err)
	}
	// A leaf nobody has used is still there, and is the right one.
	fresh, _ := NewTree(deletionTestSecret(), 8, cs)
	want, _ := fresh.LeafForIndex(2)
	got, err := again.LeafForIndex(2)
	if err != nil || !bytes.Equal(got.applicationRatchetSecret.AsSlice(), want.applicationRatchetSecret.AsSlice()) {
		t.Fatalf("an unused leaf was lost: %v", err)
	}
}

// A state in the older form (root and leaf_secret stored) loads, keeps its
// ratchets, and comes out with the used leaves cut off from the root.
func TestAnOlderStateIsConvertedOnLoad(t *testing.T) {
	cs := ciphersuite.MLS128DHKEMX25519
	ref, _ := NewTree(deletionTestSecret(), 4, cs)
	leaf, _ := ref.LeafForIndex(1)
	_, _ = leaf.ApplicationKey(0)
	old := &TreeState{
		EncryptionSecret: deletionTestSecret().AsSlice(),
		LeafCount:        4,
		LeafStates: map[uint32]LeafState{1: {
			Generation:        leaf.generation,
			LeafSecret:        []byte("whatever the older build stored here"),
			ApplicationSecret: leaf.applicationRatchetSecret.AsSlice(),
			HandshakeSecret:   leaf.handshakeRatchetSecret.AsSlice(),
		}},
	}
	tree, err := UnmarshalFull(old, cs)
	if err != nil {
		t.Fatal(err)
	}
	out := tree.MarshalFull()
	if len(out.EncryptionSecret) != 0 || len(out.LeafStates[1].LeafSecret) != 0 {
		t.Fatal("the converted state still carries a root or a leaf secret")
	}
	if _, ok := out.Nodes[""]; ok {
		t.Fatal("the converted state still holds the root")
	}
	if !bytes.Equal(out.LeafStates[1].ApplicationSecret, leaf.applicationRatchetSecret.AsSlice()) {
		t.Fatal("the leaf's ratchet changed in conversion")
	}
	delete(out.LeafStates, 1)
	again, _ := UnmarshalFull(out, cs)
	if _, err := again.LeafForIndex(1); !errors.Is(err, ErrLeafSecretConsumed) {
		t.Fatalf("the used leaf can be derived again after conversion: %v", err)
	}
	if _, err := again.LeafForIndex(3); err != nil {
		t.Fatalf("an unused leaf was lost in conversion: %v", err)
	}
}
