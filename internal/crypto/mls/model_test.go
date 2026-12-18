package mls

// Conformance with docs/formal/dm-handshake.spthy: the facts about the MLS layer
// that the model takes as given. Two of them (one epoch for the life of a
// stable conversation; a copied state opens what is sent afterwards) are a
// WEAKNESS the model reports as an attack trace. A change that removes it
// makes its test fail; the attack lemma is then turned into a proof, not
// deleted.

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/ZahakJ/concord/internal/identity"
)

func modelPair(t *testing.T, dir string) (alice, bob Engine, gid GroupID) {
	t.Helper()
	ctx := context.Background()
	mk := func(name string) Engine {
		id, err := identity.Generate()
		if err != nil {
			t.Fatal(err)
		}
		e, err := NewPersistent([]byte(id.PublicKey()), id.PrivateKey(), filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = e.Close() })
		return e
	}
	alice, bob = mk("alice"), mk("bob")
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
	return alice, bob, gid
}

// Model, restriction generation_once and lemma auth_message: a ciphertext
// is taken once, and messages are taken in any order.
func TestModelReplayRefusedReorderTaken(t *testing.T) {
	ctx := context.Background()
	alice, bob, gid := modelPair(t, t.TempDir())
	var cts [][]byte
	for _, m := range []string{"one", "two", "three"} {
		ct, err := alice.Encrypt(ctx, gid, []byte(m))
		if err != nil {
			t.Fatal(err)
		}
		cts = append(cts, ct)
	}
	// Reordering: the third, then the first, then the second.
	for _, i := range []int{2, 0, 1} {
		m, err := bob.Decrypt(ctx, gid, cts[i])
		if err != nil {
			t.Fatalf("message %d refused when delivered out of order: %v", i, err)
		}
		if want := []string{"one", "two", "three"}[i]; string(m.Plaintext) != want {
			t.Fatalf("message %d opened as %q", i, m.Plaintext)
		}
	}
	// Replay: none of them opens a second time.
	for i, ct := range cts {
		if _, err := bob.Decrypt(ctx, gid, ct); err == nil {
			t.Fatalf("message %d was accepted twice", i)
		}
	}
}

// The same across a restart: the record of used generations is kept in
// memory only, so what refuses a replay after a restart is the stored
// ratchet having moved past every generation already read, the last one
// included.
func TestModelReplayRefusedAfterRestart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	id, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	open := func() Engine {
		e, err := NewPersistent([]byte(id.PublicKey()), id.PrivateKey(), filepath.Join(dir, "bob"))
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	owner, _ := engineForNewMember(t)
	bob := open()
	gid, err := owner.CreateGroup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	kp, _ := bob.KeyPackage(ctx)
	_, welcome, err := owner.Invite(ctx, gid, kp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bob.Join(ctx, welcome); err != nil {
		t.Fatal(err)
	}
	var cts [][]byte
	for _, m := range []string{"one", "two"} {
		ct, err := owner.Encrypt(ctx, gid, []byte(m))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bob.Decrypt(ctx, gid, ct); err != nil {
			t.Fatal(err)
		}
		cts = append(cts, ct)
	}
	if err := bob.Close(); err != nil {
		t.Fatal(err)
	}
	bob = open()
	t.Cleanup(func() { _ = bob.Close() })
	for i, ct := range cts {
		if _, err := bob.Decrypt(ctx, gid, ct); err == nil {
			t.Fatalf("after a restart, message %d was accepted a second time", i)
		}
	}
	// And the conversation goes on.
	ct, err := owner.Encrypt(ctx, gid, []byte("three"))
	if err != nil {
		t.Fatal(err)
	}
	if m, err := bob.Decrypt(ctx, gid, ct); err != nil || string(m.Plaintext) != "three" {
		t.Fatalf("the next message after a restart did not open: %v", err)
	}
}

// Model, rule R_Redeem: a key package is made fresh for every request, so
// the init key (ik in the model) is one-time.
func TestModelKeyPackageIsOneTime(t *testing.T) {
	ctx := context.Background()
	_, bob, _ := modelPair(t, t.TempDir())
	a, err := bob.KeyPackage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b, err := bob.KeyPackage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a, b) {
		t.Fatal("two key packages from one engine are the same bytes")
	}
}

// Model, lemma attack_post_compromise_recovery: messages do not move a group
// to a new epoch. A conversation whose membership does not change stays in the epoch
// its last join made.
func TestModelStableConversationIsOneEpoch(t *testing.T) {
	ctx := context.Background()
	alice, bob, gid := modelPair(t, t.TempDir())
	before, err := alice.Epoch(ctx, gid)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		from, to := alice, bob
		if i%2 == 1 {
			from, to = bob, alice
		}
		ct, err := from.Encrypt(ctx, gid, []byte("m"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := to.Decrypt(ctx, gid, ct); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range []Engine{alice, bob} {
		after, err := e.Epoch(ctx, gid)
		if err != nil {
			t.Fatal(err)
		}
		if after != before {
			t.Fatalf("epoch moved from %d to %d on messages alone: attack_post_compromise_recovery no longer describes the code; turn it into a proof", before, after)
		}
	}
}

// Model, rules Reveal_State and Reveal_State_Key with restriction
// state_holds_unused_keys: a device's stored state yields the key of every
// (leaf, generation) the device had not used when the state was read, and of
// none it had. The two halves:
//
//   - nothing in the stored state is the epoch's encryption_secret, the root
//     every key of the epoch derives from (forwardsecrecy_test.go shows the
//     consequence, that a message already read does not open);
//   - a copy of the stored state opens what is sent AFTER the copy was taken.
//     This half is a weakness, the model's attack_post_compromise_recovery.
//     When a conversation rekeys on its own, this test fails; the attack
//     lemma is then turned into the proof post_compromise_recovery.
func TestModelStoredStateHoldsNoEpochRoot(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	alice, bob, gid := modelPair(t, dir)
	for _, p := range [][2]Engine{{alice, bob}, {bob, alice}} {
		ct, err := p[0].Encrypt(ctx, gid, []byte("m"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p[1].Decrypt(ctx, gid, ct); err != nil {
			t.Fatal(err)
		}
	}
	held := regexp.MustCompile(`"encryption_secret"\s*:\s*"[A-Za-z0-9+/=_-]+"`)
	files := 0
	for _, who := range []string{"alice", "bob"} {
		_ = filepath.WalkDir(filepath.Join(dir, who), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			b, rerr := os.ReadFile(path)
			if rerr != nil {
				return nil
			}
			files++
			if held.Match(b) {
				t.Errorf("%s holds an encryption_secret: rule Reveal_State in docs/formal/dm-handshake.spthy gives the adversary less than this disk does", path)
			}
			return nil
		})
	}
	if files == 0 {
		t.Fatal("no stored state was found to look at")
	}
}

func TestModelStoredStateOpensWhatComesAfter(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	mk := func(name string) (Engine, *identity.Identity) {
		id, err := identity.Generate()
		if err != nil {
			t.Fatal(err)
		}
		e, err := NewPersistent([]byte(id.PublicKey()), id.PrivateKey(), filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = e.Close() })
		return e, id
	}
	alice, _ := mk("alice")
	bob, bobID := mk("bob")
	gid, err := alice.CreateGroup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	kp, _ := bob.KeyPackage(ctx)
	_, welcome, err := alice.Invite(ctx, gid, kp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bob.Join(ctx, welcome); err != nil {
		t.Fatal(err)
	}
	before, _ := alice.Encrypt(ctx, gid, []byte("before"))
	if _, err := bob.Decrypt(ctx, gid, before); err != nil {
		t.Fatal(err)
	}

	// Bob's stored state is copied, as someone with his disk would.
	stolen := filepath.Join(dir, "stolen")
	if err := os.CopyFS(stolen, os.DirFS(filepath.Join(dir, "bob"))); err != nil {
		t.Fatal(err)
	}
	after, err := alice.Encrypt(ctx, gid, []byte("after"))
	if err != nil {
		t.Fatal(err)
	}

	thief, err := NewPersistent([]byte(bobID.PublicKey()), bobID.PrivateKey(), stolen)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = thief.Close() })
	if _, err := thief.Decrypt(ctx, gid, before); err == nil {
		t.Fatal("a copied state opened a message its device had already read")
	}
	m, err := thief.Decrypt(ctx, gid, after)
	if err != nil {
		t.Fatalf("a copied state no longer opens a message sent after the copy (%v): the conversation rekeys now; turn attack_post_compromise_recovery in docs/formal/dm-handshake.spthy into a proof", err)
	}
	if string(m.Plaintext) != "after" {
		t.Fatalf("opened %q", m.Plaintext)
	}
}
