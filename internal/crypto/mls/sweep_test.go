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

// groupStateFile is the one group state under dir, parsed.
func groupStateFile(t *testing.T, dir string) (string, map[string]json.RawMessage) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "*.bin"))
	for _, f := range files {
		raw, _ := os.ReadFile(f)
		var st map[string]json.RawMessage
		if json.Unmarshal(raw, &st) == nil && st["secret_tree"] != nil {
			return f, st
		}
	}
	t.Fatalf("no group state among %v", files)
	return "", nil
}

// Review 37, S1 follow-up. A group stored by a build before 0.69.15 keeps
// encryption_secret until the group is next saved, and an idle conversation
// is not saved. The sweep at start rewrites it: afterwards the file holds no
// root, cannot open the messages already read, still reads new ones, and a
// second start reads no state again.
func TestSweepRewritesAnIdleGroupsOlderState(t *testing.T) {
	ctx := context.Background()
	bobDir := filepath.Join(t.TempDir(), "bob")
	alice, _ := engineForNewMember(t)
	bobID, _ := identity.Generate()
	bobCred := []byte(bobID.PublicKey())
	open := func() Engine {
		e, err := NewPersistent(bobCred, bobID.PrivateKey(), bobDir)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	bob := open()
	gid, _ := alice.CreateGroup(ctx)
	kp, _ := bob.KeyPackage(ctx)
	_, welcome, err := alice.Invite(ctx, gid, kp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bob.Join(ctx, welcome); err != nil {
		t.Fatal(err)
	}
	_ = bob.Close()
	// Nothing read yet: the stored tree is the root alone. Keep it.
	statePath, st := groupStateFile(t, bobDir)
	var tree struct {
		Nodes map[string][]byte `json:"nodes"`
	}
	if err := json.Unmarshal(st["secret_tree"], &tree); err != nil || len(tree.Nodes[""]) == 0 {
		t.Fatalf("expected an unexpanded tree, got %s (%v)", st["secret_tree"], err)
	}
	root := tree.Nodes[""]

	// Bob reads three messages; then his state is written back the way a
	// build before 0.69.15 kept it: the root in the tree and in the epoch
	// secrets, beside the ratchet positions.
	bob = open()
	var sent [][]byte
	for _, text := range []string{"one", "two", "three"} {
		ct, _ := alice.Encrypt(ctx, gid, []byte(text))
		sent = append(sent, ct)
		if m, err := bob.Decrypt(ctx, gid, ct); err != nil || string(m.Plaintext) != text {
			t.Fatalf("bob reads %q: %v", text, err)
		}
	}
	_ = bob.Close()
	_, st = groupStateFile(t, bobDir)
	var cur map[string]json.RawMessage
	_ = json.Unmarshal(st["secret_tree"], &cur)
	delete(cur, "nodes")
	delete(cur, "epoch_id")
	cur["encryption_secret"], _ = json.Marshal(root)
	st["secret_tree"], _ = json.Marshal(cur)
	var es map[string]json.RawMessage
	_ = json.Unmarshal(st["epoch_secrets"], &es)
	es["encryption_secret"], _ = json.Marshal(root)
	st["epoch_secrets"], _ = json.Marshal(es)
	old, _ := json.Marshal(st)
	if err := os.WriteFile(statePath, old, 0o600); err != nil {
		t.Fatal(err)
	}
	rootB64, _ := json.Marshal(root)
	rootB64 = bytes.Trim(rootB64, `"`)

	// Start: the sweep runs before anything is said in the group.
	bob = open()
	n, err := SweepStoredGroups(ctx, bob, bobDir)
	if err != nil || n != 1 {
		t.Fatalf("sweep: rewrote %d, %v; want 1", n, err)
	}
	raw, _ := os.ReadFile(statePath)
	if bytes.Contains(raw, rootB64) || bytes.Contains(raw, []byte(`"encryption_secret"`)) {
		t.Fatal("the idle group's root is still on disk after the sweep")
	}
	ct, _ := alice.Encrypt(ctx, gid, []byte("four"))
	if m, err := bob.Decrypt(ctx, gid, ct); err != nil || string(m.Plaintext) != "four" {
		t.Fatalf("after the sweep bob cannot read a new message: %v", err)
	}
	_ = bob.Close()

	// A second start reads nothing again.
	bob = open()
	t.Cleanup(func() { _ = bob.Close() })
	if n, err := SweepStoredGroups(ctx, bob, bobDir); err != nil || n != 0 {
		t.Fatalf("second sweep: rewrote %d, %v; want 0", n, err)
	}
	_ = bob.Close()

	// And the rewritten state, with its ratchet positions cut out, does not
	// open what was read before.
	_, st = groupStateFile(t, bobDir)
	_ = json.Unmarshal(st["secret_tree"], &cur)
	delete(cur, "leaf_states")
	st["secret_tree"], _ = json.Marshal(cur)
	edited, _ := json.Marshal(st)
	_ = os.WriteFile(statePath, edited, 0o600)
	thief := open()
	t.Cleanup(func() { _ = thief.Close() })
	for i, ct := range sent {
		if m, err := thief.Decrypt(ctx, gid, ct); err == nil {
			t.Errorf("the swept state opened message %d again: %q", i+1, m.Plaintext)
		}
	}
}
