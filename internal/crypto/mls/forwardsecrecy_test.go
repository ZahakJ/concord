package mls

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ZahakJ/concord/internal/identity"
)

// The state a device keeps for a group must not open a message the device
// has already read. Bob reads three of Alice's messages; then his stored
// state is taken as it lies on disk and worked on by someone who wants the
// first message back: the per-sender ratchet positions are cut out, so that
// an engine opened on the copy would have to derive Alice's ratchet again
// from the start. Before the secret tree followed RFC 9420 §9.2 the state
// held the epoch's encryption_secret (three times over), the engine derived
// the ratchet from it, and the first message opened. In a conversation whose
// membership never changes the epoch is the whole conversation, so that was
// every message ever sent in it.
func TestStoredStateDoesNotOpenAMessageAlreadyRead(t *testing.T) {
	ctx := context.Background()
	bobDir := filepath.Join(t.TempDir(), "bob")

	alice, _ := engineForNewMember(t)
	bobID, _ := identity.Generate()
	bobCred := []byte(bobID.PublicKey())
	bob, err := NewPersistent(bobCred, bobID.PrivateKey(), bobDir)
	if err != nil {
		t.Fatal(err)
	}

	gid, err := alice.CreateGroup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	kp, err := bob.KeyPackage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, welcome, err := alice.Invite(ctx, gid, kp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bob.Join(ctx, welcome); err != nil {
		t.Fatal(err)
	}
	var sent [][]byte
	for _, text := range []string{"one", "two", "three"} {
		ct, err := alice.Encrypt(ctx, gid, []byte(text))
		if err != nil {
			t.Fatal(err)
		}
		sent = append(sent, ct)
		m, err := bob.Decrypt(ctx, gid, ct)
		if err != nil || string(m.Plaintext) != text {
			t.Fatalf("bob reads %q: %v", text, err)
		}
	}
	// Bob has also sent, so both leaves of the tree have been derived.
	fromBob, err := bob.Encrypt(ctx, gid, []byte("mine"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := alice.Decrypt(ctx, gid, fromBob); err != nil {
		t.Fatal(err)
	}
	if err := bob.Close(); err != nil {
		t.Fatal(err)
	}

	// The state as it lies on disk.
	files, _ := filepath.Glob(filepath.Join(bobDir, "*.bin"))
	var statePath string
	var state map[string]json.RawMessage
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var st map[string]json.RawMessage
		if json.Unmarshal(raw, &st) == nil && st["secret_tree"] != nil {
			statePath, state = f, st
		}
	}
	if statePath == "" {
		t.Fatalf("no group state among %v", files)
	}
	// It names no encryption_secret and no leaf_secret anywhere.
	raw, _ := os.ReadFile(statePath)
	for _, name := range []string{`"encryption_secret"`, `"leaf_secret"`} {
		if bytes.Contains(raw, []byte(name)) {
			t.Errorf("the stored state holds %s", name)
		}
	}

	// The attempt: forget where each sender's ratchet stands, and read again.
	var tree map[string]json.RawMessage
	if err := json.Unmarshal(state["secret_tree"], &tree); err != nil {
		t.Fatal(err)
	}
	delete(tree, "leaf_states")
	state["secret_tree"], _ = json.Marshal(tree)
	edited, _ := json.Marshal(state)
	if err := os.WriteFile(statePath, edited, 0o600); err != nil {
		t.Fatal(err)
	}
	thief, err := NewPersistent(bobCred, bobID.PrivateKey(), bobDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = thief.Close() })
	for i, ct := range sent {
		if m, err := thief.Decrypt(ctx, gid, ct); err == nil {
			t.Errorf("the stored state opened message %d again: %q", i+1, m.Plaintext)
		}
	}
}

// A state written before the deletion schedule holds the root. Loading it
// and saving it again leaves no root behind, and the conversation goes on.
func TestAnOlderStoredStateLosesItsRootOnTheNextSave(t *testing.T) {
	ctx := context.Background()
	bobDir := filepath.Join(t.TempDir(), "bob")
	alice, _ := engineForNewMember(t)
	bobID, _ := identity.Generate()
	bobCred := []byte(bobID.PublicKey())
	bob, err := NewPersistent(bobCred, bobID.PrivateKey(), bobDir)
	if err != nil {
		t.Fatal(err)
	}
	gid, _ := alice.CreateGroup(ctx)
	kp, _ := bob.KeyPackage(ctx)
	_, welcome, err := alice.Invite(ctx, gid, kp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bob.Join(ctx, welcome); err != nil {
		t.Fatal(err)
	}
	if err := bob.Close(); err != nil {
		t.Fatal(err)
	}
	// Bob has read nothing yet, so his stored tree is the root alone: write
	// it back the way an older build stored it.
	files, _ := filepath.Glob(filepath.Join(bobDir, "*.bin"))
	var statePath string
	var state map[string]json.RawMessage
	for _, f := range files {
		raw, _ := os.ReadFile(f)
		var st map[string]json.RawMessage
		if json.Unmarshal(raw, &st) == nil && st["secret_tree"] != nil {
			statePath, state = f, st
		}
	}
	if statePath == "" {
		t.Fatalf("no group state among %v", files)
	}
	var tree struct {
		Nodes      map[string][]byte `json:"nodes"`
		LeafCount  uint32            `json:"leaf_count"`
		Generation uint64            `json:"generation"`
	}
	if err := json.Unmarshal(state["secret_tree"], &tree); err != nil || len(tree.Nodes[""]) == 0 {
		t.Fatalf("expected an unexpanded tree, got %s (%v)", state["secret_tree"], err)
	}
	root := tree.Nodes[""]
	state["secret_tree"], _ = json.Marshal(map[string]any{
		"encryption_secret": root, "leaf_count": tree.LeafCount, "generation": tree.Generation,
	})
	old, _ := json.Marshal(state)
	if err := os.WriteFile(statePath, old, 0o600); err != nil {
		t.Fatal(err)
	}

	bob2, err := NewPersistent(bobCred, bobID.PrivateKey(), bobDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bob2.Close() })
	ct, _ := alice.Encrypt(ctx, gid, []byte("hello"))
	if m, err := bob2.Decrypt(ctx, gid, ct); err != nil || string(m.Plaintext) != "hello" {
		t.Fatalf("an older state no longer reads: %v", err)
	}
	reply, err := bob2.Encrypt(ctx, gid, []byte("hi"))
	if err != nil {
		t.Fatal(err)
	}
	if m, err := alice.Decrypt(ctx, gid, reply); err != nil || string(m.Plaintext) != "hi" {
		t.Fatalf("alice cannot read the reply: %v", err)
	}
	raw, _ := os.ReadFile(statePath)
	if bytes.Contains(raw, []byte(`"encryption_secret"`)) {
		t.Errorf("the root is still in the stored state after a save")
	}
	rootJSON, _ := json.Marshal(root)
	if bytes.Contains(raw, bytes.Trim(rootJSON, `"`)) {
		t.Errorf("the root's bytes are still in the stored state")
	}
}

// A conversation whose membership does not change stays in one epoch however
// much is said in it: Concord commits only to add or remove a member. This
// test records that, because it is the limit docs/VS-SIGNAL.md states: keys
// taken from a device open what is sent afterwards until the membership next
// changes. When conversations start to rekey on their own, this test changes
// with them.
func TestAConversationWithTheSameMembersStaysInOneEpoch(t *testing.T) {
	ctx := context.Background()
	alice, _ := engineForNewMember(t)
	bob, _ := engineForNewMember(t)
	gid, _ := alice.CreateGroup(ctx)
	kp, _ := bob.KeyPackage(ctx)
	_, welcome, err := alice.Invite(ctx, gid, kp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bob.Join(ctx, welcome); err != nil {
		t.Fatal(err)
	}
	before, err := alice.Epoch(ctx, gid)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		ct, err := alice.Encrypt(ctx, gid, []byte("ping"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bob.Decrypt(ctx, gid, ct); err != nil {
			t.Fatal(err)
		}
		ct, err = bob.Encrypt(ctx, gid, []byte("pong"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := alice.Decrypt(ctx, gid, ct); err != nil {
			t.Fatal(err)
		}
	}
	a, _ := alice.Epoch(ctx, gid)
	b, _ := bob.Epoch(ctx, gid)
	if a != before || b != before {
		t.Fatalf("the epoch moved from %d to %d and %d after 200 messages; update docs/VS-SIGNAL.md", before, a, b)
	}
}
