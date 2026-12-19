package transport

import (
	"context"
	"testing"

	"github.com/ZahakJ/concord/internal/crypto/mls"
	"github.com/ZahakJ/concord/internal/identity"
)

func mlsMember(t *testing.T) (mls.Engine, []byte) {
	t.Helper()
	id, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	cred := []byte(id.PublicKey())
	e, err := mls.New(cred, id.PrivateKey())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	return e, cred
}

// mlsDevice is a Manager keyed by a real MLS engine, with the file link on.
func mlsDevice(t *testing.T, e mls.Engine, gid mls.GroupID) (*Manager, *[][]byte) {
	t.Helper()
	ctx := context.Background()
	var got [][]byte
	m := NewManager(t.TempDir(), func(g []byte) (uint64, []byte, error) {
		return e.Export(ctx, g, ExportLabel, ExportLen)
	})
	m.SetHooks(Hooks{
		Accept: func(topic string, kind Kind, group []byte, p []byte) bool {
			if kind == KindCommit {
				if e.ApplyCommit(ctx, group, p) != nil {
					return false
				}
			} else if _, err := e.Decrypt(ctx, group, p); err != nil {
				return false
			}
			got = append(got, p)
			return true
		},
		EpochOf: mls.MessageEpoch,
	})
	m.Register(FileLink{})
	m.Carry(chTopic, gid, KindMessage)
	m.Carry(ctlKind, gid, KindCommit)
	m.Start(ctx)
	if err := m.SetEnabled("file", true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m, &got
}

// With real MLS: members at the epoch derive the same link keys; a removed
// member opens the commit that removes it, and nothing sealed after.
func TestRemovedMemberCannotReadTheNewEpoch(t *testing.T) {
	ctx := context.Background()
	alice, _ := mlsMember(t)
	bob, _ := mlsMember(t)
	carol, carolCred := mlsMember(t)

	gid, err := alice.CreateGroup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bobKP, _ := bob.KeyPackage(ctx)
	carolKP, _ := carol.KeyPackage(ctx)
	_, welcome, _, err := alice.AddMembers(ctx, gid, [][]byte{bobKP, carolKP})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bob.Join(ctx, welcome); err != nil {
		t.Fatal(err)
	}
	if _, err := carol.Join(ctx, welcome); err != nil {
		t.Fatal(err)
	}

	a, _ := mlsDevice(t, alice, gid)
	b, bGot := mlsDevice(t, bob, gid)
	c, cGot := mlsDevice(t, carol, gid)

	// Alice removes Carol, capturing her link key on both sides of the
	// commit as the app's engine wrapper does.
	a.Capture(gid)
	rm, err := alice.Remove(ctx, gid, carolCred)
	if err != nil {
		t.Fatal(err)
	}
	a.Capture(gid)
	a.Send(ctlKind, rm)
	ct, err := alice.Encrypt(ctx, gid, []byte("members only"))
	if err != nil {
		t.Fatal(err)
	}
	a.Send(chTopic, ct)

	frames, err := a.Export("file")
	if err != nil || len(frames) != 2 {
		t.Fatalf("export: %d frames, %v", len(frames), err)
	}
	for _, f := range frames {
		b.Receive("file", f)
		c.Receive("file", f)
	}
	if len(*bGot) != 2 {
		t.Fatalf("bob took %d of the commit and the message", len(*bGot))
	}
	// Carol's ring holds the old epoch: she recognises and opens the commit
	// (she cannot apply the commit that removes her, which is MLS's call)...
	ck := c.ring.Newest(gid)
	if _, err := Open(ck, frames[0]); err != nil {
		t.Fatalf("the removed member cannot open the commit that removes her: %v", err)
	}
	// ...and nothing after it: the message's tag is not one she knows, and
	// its seal does not open under any key she holds.
	day, tag, _ := header(frames[1])
	if len(c.candidates(day, tag)) != 0 {
		t.Fatal("the removed member recognises the new epoch's tag")
	}
	if _, err := Open(ck, frames[1]); err == nil {
		t.Fatal("the removed member opened a bundle of the new epoch")
	}
	if len(*cGot) != 0 {
		t.Fatalf("the removed member took %d bundles", len(*cGot))
	}
	// Keys come from the exporter: Bob and Alice now agree, Carol does not.
	ea, sa, _ := alice.Export(ctx, gid, ExportLabel, ExportLen)
	eb, sb, _ := bob.Export(ctx, gid, ExportLabel, ExportLen)
	_, sc, _ := carol.Export(ctx, gid, ExportLabel, ExportLen)
	if ea != eb || string(sa) != string(sb) || string(sa) == string(sc) {
		t.Fatal("exporter secrets do not follow membership")
	}
}
