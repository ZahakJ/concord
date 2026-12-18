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

// The ratchet secret of a generation is deleted as soon as that generation's
// application message has been sealed or opened, not when the next message
// from the same sender moves the ratchet on. Before ConsumeApplication the
// stored state kept the secret of the LAST message each sender had sent, so
// a copy of the state opened that message, and a restarted device took a
// replay of it.
func TestAConsumedGenerationIsDeletedAtOnce(t *testing.T) {
	cs := ciphersuite.MLS128DHKEMX25519
	keyAt := func(gen uint32) []byte {
		tree, _ := NewTree(deletionTestSecret(), 2, cs)
		ls, _ := tree.LeafForIndex(0)
		k, err := ls.ApplicationKey(gen)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}

	// A receiver opens generations 0, 1 and 2 in order.
	tree, _ := NewTree(deletionTestSecret(), 2, cs)
	ls, _ := tree.LeafForIndex(0)
	for gen := uint32(0); gen <= 2; gen++ {
		k, err := ls.ApplicationKey(gen)
		if err != nil || !bytes.Equal(k, keyAt(gen)) {
			t.Fatalf("generation %d: wrong key (%v)", gen, err)
		}
		if _, err := ls.ApplicationNonce(gen); err != nil {
			t.Fatal(err)
		}
		if err := ls.MarkGenerationUsed(gen, false); err != nil {
			t.Fatal(err)
		}
	}
	// In memory: no generation it has opened can be derived again.
	for gen := uint32(0); gen <= 2; gen++ {
		if _, err := ls.ApplicationKey(gen); err == nil {
			t.Fatalf("generation %d derived again in memory after it was used", gen)
		}
	}
	// From the stored state: the same, the last one included, and the next
	// generation is the right one.
	again, err := UnmarshalFull(tree.MarshalFull(), cs)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := again.LeafForIndex(0)
	if err != nil {
		t.Fatal(err)
	}
	for gen := uint32(0); gen <= 2; gen++ {
		if _, err := rs.ApplicationKey(gen); err == nil {
			t.Fatalf("generation %d derived from the stored state after it was used", gen)
		}
	}
	if k, err := rs.ApplicationKey(3); err != nil || !bytes.Equal(k, keyAt(3)) {
		t.Fatalf("generation 3 after a reload: wrong key (%v)", err)
	}

	// Out of order: 5 arrives before 4. Generation 4 waits in the window and
	// opens once; neither opens a second time.
	tree, _ = NewTree(deletionTestSecret(), 2, cs)
	ls, _ = tree.LeafForIndex(0)
	for _, gen := range []uint32{5, 4} {
		k, err := ls.ApplicationKey(gen)
		if err != nil || !bytes.Equal(k, keyAt(gen)) {
			t.Fatalf("generation %d out of order: wrong key (%v)", gen, err)
		}
		if _, err := ls.ApplicationNonce(gen); err != nil {
			t.Fatal(err)
		}
		if err := ls.MarkGenerationUsed(gen, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, gen := range []uint32{4, 5} {
		if _, err := ls.ApplicationKey(gen); err == nil {
			t.Fatalf("generation %d derived again after it was used out of order", gen)
		}
	}
	// A generation skipped and not yet arrived is still there.
	if k, err := ls.ApplicationKey(2); err != nil || !bytes.Equal(k, keyAt(2)) {
		t.Fatalf("a generation still awaited was lost: %v", err)
	}

	// A sender: after sealing with generation 0 its stored state does not
	// derive generation 0, and it goes on with generation 1.
	tree, _ = NewTree(deletionTestSecret(), 2, cs)
	ls, _ = tree.LeafForIndex(0)
	seq := ls.NextSequenceNumber()
	if _, err := ls.ApplicationKey(uint32(seq)); err != nil {
		t.Fatal(err)
	}
	if _, err := ls.ApplicationNonce(uint32(seq)); err != nil {
		t.Fatal(err)
	}
	ls.ConsumeApplication(uint32(seq))
	again, _ = UnmarshalFull(tree.MarshalFull(), cs)
	rs, _ = again.LeafForIndex(0)
	if _, err := rs.ApplicationKey(0); err == nil {
		t.Fatal("a sender's stored state derives the generation it last sealed with")
	}
	if next := rs.NextSequenceNumber(); next != 1 {
		t.Fatalf("the sender's next generation is %d, want 1", next)
	}
	if k, err := rs.ApplicationKey(1); err != nil || !bytes.Equal(k, keyAt(1)) {
		t.Fatalf("the sender's next key is wrong: %v", err)
	}
}
