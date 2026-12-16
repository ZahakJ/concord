package mls

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/thomas-vilte/mls-go/ciphersuite"
	"github.com/thomas-vilte/mls-go/framing"
	"github.com/thomas-vilte/mls-go/group"
	"github.com/thomas-vilte/mls-go/keypackages"
	"github.com/thomas-vilte/mls-go/storage/file"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/pqwelcome"
)

// stored is a sealing engine kept under dir, with what a test needs to open
// it again and to speak for it outside the engine.
type stored struct {
	Engine
	dir  string
	pub  []byte
	priv ed25519.PrivateKey
}

func storedEngine(t *testing.T, dir string) *stored {
	t.Helper()
	id, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	s := &stored{dir: dir, pub: []byte(id.PublicKey()), priv: id.PrivateKey()}
	s.reopen(t)
	return s
}

func (s *stored) reopen(t *testing.T) {
	t.Helper()
	if s.Engine != nil {
		_ = s.Engine.Close()
	}
	e, err := NewPersistent(s.pub, s.priv, s.dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Engine = e
	t.Cleanup(func() { _ = e.Close() })
}

// privateCommit is what a member that kept its leaf's word could still send
// in place of a public commit: a commit adding kp, encrypted as a private
// message, made from s's stored state with s's key. s itself does not move.
func (s *stored) privateCommit(t *testing.T, gid GroupID, kp []byte) []byte {
	t.Helper()
	ctx := context.Background()
	fs, err := file.NewStore(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	state, err := fs.LoadGroupState(ctx, group.NewGroupID(gid))
	if err != nil {
		t.Fatal(err)
	}
	g, err := group.UnmarshalGroupState(state)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := keypackages.UnmarshalKeyPackage(kp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.AddMember(parsed); err != nil {
		t.Fatal(err)
	}
	sk := ciphersuite.NewEd25519SignaturePrivateKey(s.priv)
	sc, err := g.CommitWithFormat(sk, sk.PublicKey(), nil, framing.WireFormatPrivateMessage)
	if err != nil {
		t.Fatal(err)
	}
	pm, err := framing.Encrypt(framing.EncryptParams{
		AuthContent:      sc.AuthenticatedContent(),
		SenderLeafIndex:  uint32(g.OwnLeafIndex()),
		CipherSuite:      g.CipherSuite(),
		SenderDataSecret: g.EpochSecrets().SenderDataSecret,
		SecretTree:       g.SecretTree(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return framing.NewMLSMessagePrivate(pm).Marshal()
}

func epochOf(t *testing.T, e Engine, gid GroupID) uint64 {
	t.Helper()
	n, err := e.Epoch(context.Background(), gid)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// ---- a commit the member cannot read in the clear is judged all the same ----

// A private commit used to pass the member's check unread: an unsealed join
// in a group whose every leaf seals was applied, and the group still read
// protected. It is now judged on the decrypted, resolved proposals.
func TestMemberJudgesAPrivateCommit(t *testing.T) {
	ctx := context.Background()
	alice := sealing(t)
	bob := storedEngine(t, t.TempDir())
	gid := mustCreate(t, alice)
	admit(t, gid, alice, bob)
	if s := pqOf(t, alice, gid); !s.Protected {
		t.Fatalf("not protected to begin with: %+v", s)
	}
	before := epochOf(t, alice, gid)

	// An unsealed join of a joiner that offered, in a group that seals.
	if err := alice.ApplyCommit(ctx, gid, bob.privateCommit(t, gid, mustKP(t, sealing(t)))); !errors.Is(err, ErrPQDowngrade) {
		t.Fatalf("private unsealed join of a sealing joiner: %v", err)
	}
	if got := epochOf(t, alice, gid); got != before {
		t.Fatalf("the refused commit moved the epoch %d -> %d", before, got)
	}
	if s := pqOf(t, alice, gid); !s.Protected {
		t.Fatalf("a refused commit changed the record: %+v", s)
	}

	// An unsealed join of an older build: applied, and the group says open.
	if err := alice.ApplyCommit(ctx, gid, bob.privateCommit(t, gid, mustKP(t, classical(t)))); err != nil {
		t.Fatal(err)
	}
	if got := epochOf(t, alice, gid); got != before+1 {
		t.Fatalf("epoch %d, want %d", got, before+1)
	}
	if s := pqOf(t, alice, gid); s.Protected || s.Why != pqWhyClassical {
		t.Fatalf("a private classical join left the group %+v", s)
	}
}

// An Add sent on its own and committed by reference is a join too.
func TestMemberJudgesAnAddByReference(t *testing.T) {
	ctx := context.Background()
	alice, bob, carol := sealing(t), sealing(t), sealing(t)
	gid := mustCreate(t, alice)
	admit(t, gid, alice, bob)
	admit(t, gid, alice, carol, bob)

	proposal, err := bob.(*mlsEngine).c.ProposeAddMember(ctx, gid, mustKP(t, classical(t)))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []Engine{alice, carol} {
		if err := e.(*mlsEngine).c.ProcessPublicMessage(ctx, gid, proposal); err != nil {
			t.Fatal(err)
		}
	}
	// Alice's raw client commits it: the Add travels by reference.
	commit, _, err := alice.(*mlsEngine).c.CommitPendingProposals(ctx, gid)
	if err != nil {
		t.Fatal(err)
	}
	msg, _ := framing.UnmarshalMLSMessage(commit)
	pub, _ := msg.AsPublic()
	c, _ := group.UnmarshalCommit(pub.Content.Body.(framing.CommitBody).Data)
	for _, p := range c.Proposals {
		if p.Proposal != nil && p.Proposal.Type == group.ProposalTypeAdd {
			t.Fatal("the Add went by value; this test needs it by reference")
		}
	}
	if s := pqOf(t, carol, gid); !s.Protected {
		t.Fatalf("not protected to begin with: %+v", s)
	}
	if err := carol.ApplyCommit(ctx, gid, commit); err != nil {
		t.Fatal(err)
	}
	if s := pqOf(t, carol, gid); s.Protected || s.Why != pqWhyClassical {
		t.Fatalf("a classical join by reference left the group %+v", s)
	}
}

// ---- the record is stored before the group moves toward open ----

func failWrites(t *testing.T) func() {
	t.Helper()
	saved := pqWriteFile
	pqWriteFile = func(string, []byte) error { return errors.New("injected: disk full") }
	restore := func() { pqWriteFile = saved }
	t.Cleanup(restore)
	return restore
}

func TestMemberStoresOpenBeforeTheEpochOrNotAtAll(t *testing.T) {
	ctx := context.Background()
	alice := sealing(t)
	bob := storedEngine(t, t.TempDir())
	gid := mustCreate(t, alice)
	admit(t, gid, alice, bob)
	before := epochOf(t, bob, gid)

	commit, _, err := alice.Invite(ctx, gid, mustKP(t, classical(t)))
	if err != nil {
		t.Fatal(err)
	}
	restore := failWrites(t)
	if err := bob.ApplyCommit(ctx, gid, commit); err == nil {
		t.Fatal("applied an unsealed join whose record could not be stored")
	}
	if got := epochOf(t, bob, gid); got != before {
		t.Fatalf("epoch moved %d -> %d with the record unstored", before, got)
	}
	if s := pqOf(t, bob, gid); !s.Protected {
		t.Fatalf("record after a refused commit: %+v", s)
	}
	restore()

	if err := bob.ApplyCommit(ctx, gid, commit); err != nil {
		t.Fatal(err)
	}
	bob.reopen(t)
	if got := epochOf(t, bob, gid); got != before+1 {
		t.Fatalf("after restart epoch %d, want %d", got, before+1)
	}
	if s := pqOf(t, bob, gid); s.Protected || s.Why != pqWhyClassical {
		t.Fatalf("after restart: %+v", s)
	}
}

func TestCommitterStoresOpenBeforeTheCommitOrNotAtAll(t *testing.T) {
	ctx := context.Background()
	alice := storedEngine(t, t.TempDir())
	gid := mustCreate(t, alice)
	before := epochOf(t, alice, gid)
	kp := mustKP(t, classical(t))

	restore := failWrites(t)
	if _, _, err := alice.Invite(ctx, gid, kp); err == nil {
		t.Fatal("Invite: committed an unsealed join whose record could not be stored")
	}
	if _, _, _, err := alice.AddMembers(ctx, gid, [][]byte{kp}); err == nil {
		t.Fatal("AddMembers: committed an unsealed join whose record could not be stored")
	}
	if got := epochOf(t, alice, gid); got != before {
		t.Fatalf("epoch moved %d -> %d", before, got)
	}
	if s := pqOf(t, alice, gid); !s.Protected {
		t.Fatalf("record: %+v", s)
	}
	restore()

	if _, _, err := alice.Invite(ctx, gid, kp); err != nil {
		t.Fatal(err)
	}
	alice.reopen(t)
	if s := pqOf(t, alice, gid); s.Protected || s.Why != pqWhyClassical {
		t.Fatalf("after restart: %+v", s)
	}
}

func TestJoinerStoresOpenBeforeTheGroupOrNotAtAll(t *testing.T) {
	ctx := context.Background()
	old := classical(t)
	carol := storedEngine(t, t.TempDir())
	gid := mustCreate(t, old)
	_, welcome, err := old.Invite(ctx, gid, mustKP(t, carol))
	if err != nil {
		t.Fatal(err)
	}
	restore := failWrites(t)
	if _, err := carol.JoinAs(ctx, welcome, gid); err == nil {
		t.Fatal("joined classically with the record unstored")
	}
	if _, err := carol.Epoch(ctx, gid); !errors.Is(err, ErrGroupNotFound) {
		t.Fatal("the refused join stored a group:", err)
	}
	restore()
	if _, err := carol.JoinAs(ctx, welcome, gid); err != nil {
		t.Fatal(err)
	}
	carol.reopen(t)
	if s := pqOf(t, carol, gid); s.Protected || s.Why != pqWhyMember {
		t.Fatalf("after restart: %+v", s)
	}
}

// A failed write leaves the record as it was, in memory too.
func TestAFailedWriteChangesNothing(t *testing.T) {
	p := newPQ(true, t.TempDir())
	gid := GroupID("g")
	if err := p.set(gid, PQState{Protected: true}); err != nil {
		t.Fatal(err)
	}
	failWrites(t)
	if _, err := p.open(gid, pqWhyClassical); err == nil {
		t.Fatal("open reported success with the write failing")
	}
	if s := p.get(gid); !s.Protected {
		t.Fatalf("in memory after a failed write: %+v", s)
	}
}

// ---- racing commits seal different keys ----

func TestRacingSealedCommitsSealDifferentKeys(t *testing.T) {
	ctx := context.Background()
	alice, bob := sealing(t), sealing(t)
	gid := mustCreate(t, alice)
	admit(t, gid, alice, bob)
	carol, dave := sealing(t), sealing(t)
	kpC, kpD := mustKP(t, carol), mustKP(t, dave)

	// Both commit from the same epoch, each admitting its own joiner.
	commitA, wA, err := alice.Invite(ctx, gid, kpC)
	if err != nil {
		t.Fatal(err)
	}
	_, wB, err := bob.Invite(ctx, gid, kpD)
	if err != nil {
		t.Fatal(err)
	}
	open := func(w, kp []byte, e Engine) pqwelcome.Content {
		t.Helper()
		b, ok, err := parseBundle(w)
		if !ok || err != nil {
			t.Fatalf("not a sealed welcome: %v", err)
		}
		c, err := e.(*mlsEngine).pq.keysFor(kp).Open(b.seals[sha256.Sum256(kp)], pqwelcome.Binding{GroupID: gid, KeyPackage: kp})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	cC, cD := open(wA, kpC, carol), open(wB, kpD, dave)
	if cC.Epoch != cD.Epoch {
		t.Fatalf("not a race: epochs %d and %d", cC.Epoch, cD.Epoch)
	}
	if bytes.Equal(cC.Secret, cD.Secret) {
		t.Fatal("two commits from one epoch sealed the same key to different joiners")
	}

	// The commit's Add carries the key package byte for byte, so the
	// context every member derives is the hash of what the joiner made.
	msg, _ := framing.UnmarshalMLSMessage(commitA)
	pub, _ := msg.AsPublic()
	c, _ := group.UnmarshalCommit(pub.Content.Body.(framing.CommitBody).Data)
	var props []*group.Proposal
	for _, p := range c.Proposals {
		if p.Proposal != nil {
			props = append(props, p.Proposal)
		}
	}
	h := sha256.Sum256(kpC)
	if got := group.AddedKeyPackagesContext(props); !bytes.Equal(got, h[:]) {
		t.Fatalf("context %x, want SHA-256 of the key package %x", got, h)
	}

	// Alice's commit still works for Carol.
	if _, err := carol.JoinAs(ctx, wA, gid); err != nil {
		t.Fatal(err)
	}
	everyoneTalks(t, gid, alice, carol)
}

// A commit admitting several joiners seals one key to all of them, and
// every member derives it from the whole set.
func TestTheSealedKeyBindsEveryJoiner(t *testing.T) {
	ctx := context.Background()
	alice, bob := sealing(t), sealing(t)
	gid := mustCreate(t, alice)
	admit(t, gid, alice, bob)
	c1, c2 := sealing(t), sealing(t)
	kp1, kp2 := mustKP(t, c1), mustKP(t, c2)
	commit, w, _, err := alice.AddMembers(ctx, gid, [][]byte{kp1, kp2})
	if err != nil {
		t.Fatal(err)
	}
	b, _, _ := parseBundle(w)
	o1, err := c1.(*mlsEngine).pq.keysFor(kp1).Open(b.seals[sha256.Sum256(kp1)], pqwelcome.Binding{GroupID: gid, KeyPackage: kp1})
	if err != nil {
		t.Fatal(err)
	}
	o2, err := c2.(*mlsEngine).pq.keysFor(kp2).Open(b.seals[sha256.Sum256(kp2)], pqwelcome.Binding{GroupID: gid, KeyPackage: kp2})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(o1.Secret, o2.Secret) {
		t.Fatal("joiners of one commit were sealed different keys")
	}
	if err := bob.ApplyCommit(ctx, gid, commit); err != nil {
		t.Fatal(err)
	}
	for _, j := range []struct {
		e  Engine
		kp []byte
	}{{c1, kp1}, {c2, kp2}} {
		if _, err := j.e.JoinAs(ctx, WelcomeFor(w, j.kp), gid); err != nil {
			t.Fatal(err)
		}
	}
	everyoneTalks(t, gid, alice, bob, c1, c2)
}
