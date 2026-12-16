package mls

import (
	"bytes"
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	upstream "github.com/thomas-vilte/mls-go"
	"github.com/thomas-vilte/mls-go/ciphersuite"
	"github.com/thomas-vilte/mls-go/framing"
	"github.com/thomas-vilte/mls-go/group"
	"github.com/thomas-vilte/mls-go/keypackages"
	"github.com/thomas-vilte/mls-go/schedule"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/pqwelcome"
)

// ---- the three kinds of device in these tests ----

// sealing is this build. classical stands for a build from before the
// post-quantum welcome. liar says in its leaf that it seals, and never does:
// what a downgrade would have to look like, since nothing else can produce a
// leaf that says so beside a join that is not sealed.

func pqEngineFor(t *testing.T, o Options, dir string) (Engine, []byte) {
	t.Helper()
	id, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	e, err := NewWith([]byte(id.PublicKey()), id.PrivateKey(), dir, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	return e, []byte(id.PublicKey())
}

func sealing(t *testing.T) Engine   { e, _ := pqEngineFor(t, Options{}, ""); return e }
func classical(t *testing.T) Engine { e, _ := pqEngineFor(t, Options{Classical: true}, ""); return e }

func liar(t *testing.T) Engine {
	t.Helper()
	id, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	c, err := upstream.NewClient([]byte(id.PublicKey()), cipherSuite,
		upstream.WithLogger(quietLogger),
		upstream.WithEd25519SignatureKey([]byte(id.PublicKey()), id.PrivateKey()),
		upstream.WithAdvertisedExtensions(extPQWelcome))
	if err != nil {
		t.Fatal(err)
	}
	e := &mlsEngine{c: c, pq: newPQ(false, "")}
	t.Cleanup(func() { _ = e.Close() })
	return e
}

func mustKP(t *testing.T, e Engine) []byte {
	t.Helper()
	kp, err := e.KeyPackage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return kp
}

func mustCreate(t *testing.T, e Engine) GroupID {
	t.Helper()
	gid, err := e.CreateGroup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return gid
}

// admit has committer add joiner, every member in others apply the commit,
// and joiner join. It returns the commit and the welcome.
func admit(t *testing.T, gid GroupID, committer, joiner Engine, others ...Engine) (commit, welcome []byte) {
	t.Helper()
	ctx := context.Background()
	commit, welcome, err := committer.Invite(ctx, gid, mustKP(t, joiner))
	if err != nil {
		t.Fatalf("invite: %v", err)
	}
	for i, o := range others {
		if err := o.ApplyCommit(ctx, gid, commit); err != nil {
			t.Fatalf("member %d apply: %v", i, err)
		}
	}
	if _, err := joiner.JoinAs(ctx, welcome, gid); err != nil {
		t.Fatalf("join: %v", err)
	}
	return commit, welcome
}

// everyoneTalks has each engine send one message that every other reads.
func everyoneTalks(t *testing.T, gid GroupID, es ...Engine) {
	t.Helper()
	ctx := context.Background()
	for i, from := range es {
		msg := []byte{'m', byte('0' + i)}
		ct, err := from.Encrypt(ctx, gid, msg)
		if err != nil {
			t.Fatalf("member %d encrypt: %v", i, err)
		}
		for j, to := range es {
			if i == j {
				continue
			}
			m, err := to.Decrypt(ctx, gid, ct)
			if err != nil || !bytes.Equal(m.Plaintext, msg) {
				t.Fatalf("member %d could not read member %d: %v", j, i, err)
			}
		}
	}
}

func pqOf(t *testing.T, e Engine, gid GroupID) PQState {
	t.Helper()
	s, err := e.PQ(context.Background(), gid)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func isBundle(w []byte) bool { return bytes.HasPrefix(w, bundleMagic) }

// commitNamesTheKey reports whether a commit carries the sealing
// pre-shared key proposal.
func commitNamesTheKey(t *testing.T, commit []byte) bool {
	t.Helper()
	msg, err := framing.UnmarshalMLSMessage(commit)
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := msg.AsPublic()
	c, err := group.UnmarshalCommit(pub.Content.Body.(framing.CommitBody).Data)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range c.Proposals {
		if p.Proposal != nil && p.Proposal.Type == group.ProposalTypePreSharedKey && isSealPSK(p.Proposal.PreSharedKey.PskID) {
			return true
		}
	}
	return false
}

// ---- hybrid works ----

func TestSealedJoinTwoAndThree(t *testing.T) {
	alice, bob, carol := sealing(t), sealing(t), sealing(t)
	gid := mustCreate(t, alice)
	if s := pqOf(t, alice, gid); !s.Protected {
		t.Fatalf("a group this build made starts %+v", s)
	}

	commit, welcome := admit(t, gid, alice, bob)
	if !isBundle(welcome) || !commitNamesTheKey(t, commit) {
		t.Fatal("the first join was not sealed")
	}
	everyoneTalks(t, gid, alice, bob)

	// Bob admits Carol: a member that joined through a seal seals in turn,
	// and Alice follows the commit from her own state.
	commit, welcome = admit(t, gid, bob, carol, alice)
	if !isBundle(welcome) || !commitNamesTheKey(t, commit) {
		t.Fatal("the second join was not sealed")
	}
	everyoneTalks(t, gid, alice, bob, carol)

	for i, e := range []Engine{alice, bob, carol} {
		if s := pqOf(t, e, gid); !s.Protected {
			t.Errorf("member %d: %+v", i, s)
		}
	}
}

// The property itself, as far as a test can show it: everything the classical
// exchange gives a joiner (its key package's private keys and the MLS
// welcome) does not open the epoch. A recorder that breaks X25519 holds
// exactly that.
func TestTheWelcomeDoesNotOpenWithoutTheSealedKey(t *testing.T) {
	ctx := context.Background()
	alice := sealing(t)
	gid := mustCreate(t, alice)

	// Bob is an upstream client here, so the test can hand his key package's
	// private half to the join directly, with and without the key.
	id, _ := identity.Generate()
	bob, err := upstream.NewClient([]byte(id.PublicKey()), cipherSuite, upstream.WithLogger(quietLogger),
		upstream.WithEd25519SignatureKey([]byte(id.PublicKey()), id.PrivateKey()),
		upstream.WithAdvertisedExtensions(extPQWelcome))
	if err != nil {
		t.Fatal(err)
	}
	defer bob.Close()
	offerKeys, kp := offerKeyPackage(t, bob)

	_, welcome, err := alice.Invite(ctx, gid, kp)
	if err != nil {
		t.Fatal(err)
	}
	b, ok, err := parseBundle(welcome)
	if !ok || err != nil {
		t.Fatal("not a bundle", err)
	}

	// 1. The MLS welcome alone: refused for want of the key.
	if _, err := bob.JoinGroupAs(ctx, b.welcome, gid); !upstream.IsWelcomeMissingPSK(err) {
		t.Fatalf("joined, or failed otherwise, without the key: %v", err)
	}
	// 2. With a wrong key: the epoch it derives is not the group's.
	wrong := upstream.JoinOptions{ExternalPSK: func([]byte) ([]byte, []byte, bool) {
		return []byte(pqLabel), make([]byte, 32), true
	}}
	if _, err := bob.JoinGroupWith(ctx, b.welcome, gid, wrong); err == nil {
		t.Fatal("joined with a wrong key")
	}
	if _, err := bob.Epoch(ctx, gid); !errors.Is(err, upstream.ErrGroupNotFound) {
		t.Fatal("a failed join stored a group:", err)
	}
	// 3. With the key from the seal: joins, and reads Alice.
	h := sha256.Sum256(kp)
	content, err := offerKeys.Open(b.seals[h], sealBinding(gid, kp))
	if err != nil {
		t.Fatal(err)
	}
	right := upstream.JoinOptions{ExternalPSK: func([]byte) ([]byte, []byte, bool) {
		return []byte(pqLabel), content.Secret, true
	}}
	if _, err := bob.JoinGroupWith(ctx, b.welcome, gid, right); err != nil {
		t.Fatal(err)
	}
	ct, _ := alice.Encrypt(ctx, gid, []byte("hello"))
	if m, err := bob.ReceiveMessage(ctx, gid, ct); err != nil || string(m.Plaintext) != "hello" {
		t.Fatal(err)
	}
}

// The key a sealing commit names is MLS-Exporter("concord pq welcome v2",
// context, 32) of the epoch it leaves, where context is the SHA-256 of each
// key package the commit adds, sorted and concatenated. This recomputes RFC
// 9420 sections 8 and 8.5 with HKDF alone and pins the result, so the label,
// the context and their encoding cannot move unnoticed.
func TestSealKeyVector(t *testing.T) {
	exporterSecret := sha256.Sum256([]byte("concord pq welcome test: exporter secret"))
	h1 := sha256.Sum256([]byte("key package one"))
	h2 := sha256.Sum256([]byte("key package two"))
	ctxBytes := append(append([]byte(nil), h1[:]...), h2[:]...)
	if bytes.Compare(h1[:], h2[:]) > 0 {
		ctxBytes = append(append([]byte(nil), h2[:]...), h1[:]...)
	}
	got, err := schedule.Exporter(ciphersuite.NewSecretForCS(cipherSuite, exporterSecret[:]), cipherSuite,
		schedule.ExporterLabel(pqLabel), ctxBytes, group.ExporterPSKSize)
	if err != nil {
		t.Fatal(err)
	}
	expandWithLabel := func(secret []byte, label string, context []byte, n int) []byte {
		full := "MLS 1.0 " + label
		info := binary.BigEndian.AppendUint16(nil, uint16(n))
		info = append(append(info, byte(len(full))), full...)
		info = append(append(info, byte(len(context))), context...)
		out, err := hkdf.Expand(sha256.New, secret, string(info), n)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	derived := expandWithLabel(exporterSecret[:], pqLabel, nil, 32)
	ctxHash := sha256.Sum256(ctxBytes)
	want := expandWithLabel(derived, "exported", ctxHash[:], 32)
	if !bytes.Equal(got, want) {
		t.Fatalf("exporter %x, recomputed %x", got, want)
	}
	const pinned = "d6d19272be2b9ad081c6ee703ecdfb165c2cc8302b67a46601942dfea43a2176"
	if hex.EncodeToString(got) != pinned {
		t.Fatalf("the sealing key for the fixed exporter secret changed: %x", got)
	}
}

// Nothing of the key is stored: not by the committer, not by a member that
// followed the commit, not by the joiner.
func TestTheSealedKeyIsNotStored(t *testing.T) {
	dir := t.TempDir()
	alice, _ := pqEngineFor(t, Options{}, filepath.Join(dir, "a"))
	bob, _ := pqEngineFor(t, Options{}, filepath.Join(dir, "b"))
	carol, _ := pqEngineFor(t, Options{}, filepath.Join(dir, "c"))
	gid := mustCreate(t, alice)
	admit(t, gid, alice, bob)
	admit(t, gid, alice, carol, bob)
	everyoneTalks(t, gid, alice, bob, carol)
	for _, who := range []string{"a", "b", "c"} {
		files, _ := filepath.Glob(filepath.Join(dir, who, "*.bin"))
		if len(files) == 0 {
			t.Fatal("no stored state for", who)
		}
		for _, f := range files {
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(raw, []byte(pqLabel)) {
				t.Errorf("%s: stored state names the sealing key", who)
			}
			if strings.Contains(string(raw), `"stored_proposals":[{`) {
				t.Errorf("%s: a proposal was left staged", who)
			}
		}
	}
}

func TestPQStateAndSealingSurviveARestart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	id, _ := identity.Generate()
	open := func() Engine {
		e, err := NewPersistent([]byte(id.PublicKey()), id.PrivateKey(), dir)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	alice := open()
	bob, carol := sealing(t), sealing(t)
	gid := mustCreate(t, alice)
	admit(t, gid, alice, bob)
	_ = alice.Close()

	alice = open()
	defer alice.Close()
	if s := pqOf(t, alice, gid); !s.Protected {
		t.Fatalf("after a restart: %+v", s)
	}
	_, welcome := admit(t, gid, alice, carol, bob)
	if !isBundle(welcome) {
		t.Fatal("a restarted committer did not seal")
	}
	everyoneTalks(t, gid, alice, bob, carol)
	if _, err := alice.PQ(ctx, GroupID("no such group")); err == nil {
		t.Fatal("PQ answered for a group the engine does not hold")
	}
}

// ---- a downgrade is refused when both sides seal ----

func TestJoinerRefusesAnUnsealedWelcomeFromAGroupThatSeals(t *testing.T) {
	ctx := context.Background()
	mallory, bob := liar(t), sealing(t)
	gid := mustCreate(t, mallory)
	kp := mustKP(t, bob)
	_, welcome, err := mallory.Invite(ctx, gid, kp)
	if err != nil {
		t.Fatal(err)
	}
	if isBundle(welcome) {
		t.Fatal("the liar sealed")
	}
	if _, err := bob.JoinAs(ctx, welcome, gid); !errors.Is(err, ErrPQDowngrade) {
		t.Fatalf("joined an unsealed welcome from a group whose every leaf says it seals: %v", err)
	}
	if _, err := bob.Epoch(ctx, gid); !errors.Is(err, ErrGroupNotFound) {
		t.Fatal("the refused join stored a group:", err)
	}
	// Join without a named group is held to the same rule.
	if _, err := bob.Join(ctx, welcome); !errors.Is(err, ErrPQDowngrade) {
		t.Fatalf("Join: %v", err)
	}
	// The key package is still good: a sealed welcome for it joins.
	alice := sealing(t)
	gid2 := mustCreate(t, alice)
	_, sealed, err := alice.Invite(ctx, gid2, kp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bob.JoinAs(ctx, sealed, gid2); err != nil {
		t.Fatal(err)
	}
}

func TestMemberRefusesAnUnsealedCommitFromAGroupThatSeals(t *testing.T) {
	ctx := context.Background()
	alice, mallory, carol := sealing(t), liar(t), sealing(t)
	// Mallory's key package says it seals and carries no offer, so Alice
	// would refuse to admit it; Mallory's own group seats Alice instead.
	gid := mustCreate(t, mallory)
	if _, w, err := mallory.Invite(ctx, gid, mustKP(t, alice)); err != nil {
		t.Fatal(err)
	} else if _, err := joinUnchecked(ctx, alice, w, gid); err != nil {
		t.Fatal(err)
	}
	before, _ := alice.Epoch(ctx, gid)

	commit, _, err := mallory.Invite(ctx, gid, mustKP(t, carol))
	if err != nil {
		t.Fatal(err)
	}
	if commitNamesTheKey(t, commit) {
		t.Fatal("the liar sealed")
	}
	if err := alice.ApplyCommit(ctx, gid, commit); !errors.Is(err, ErrPQDowngrade) {
		t.Fatalf("applied an unsealed join in a group whose every leaf says it seals: %v", err)
	}
	if after, _ := alice.Epoch(ctx, gid); after != before {
		t.Fatalf("the refused commit moved the epoch %d -> %d", before, after)
	}
}

// joinUnchecked has a sealing engine take a welcome as a build without the
// downgrade check would: the join is not judged and nothing is recorded. It
// is how a test puts a sealing member in the liar's group at all, since the
// liar's welcome is never sealed and the check refuses it.
func joinUnchecked(ctx context.Context, e Engine, welcome []byte, gid GroupID) (GroupID, error) {
	m := e.(*mlsEngine)
	m.pq.on = false
	defer func() { m.pq.on = true }()
	return m.JoinAs(ctx, welcome, gid)
}

func TestSealedWelcomeTamperedOrStripped(t *testing.T) {
	ctx := context.Background()
	alice, bob := sealing(t), sealing(t)
	gid := mustCreate(t, alice)
	kp := mustKP(t, bob)
	_, welcome, err := alice.Invite(ctx, gid, kp)
	if err != nil {
		t.Fatal(err)
	}
	b, _, _ := parseBundle(welcome)
	h := sha256.Sum256(kp)

	refused := func(name string, w []byte) {
		t.Helper()
		if _, err := bob.JoinAs(ctx, w, gid); err == nil {
			t.Fatalf("%s: joined", name)
		}
		if _, err := bob.Epoch(ctx, gid); !errors.Is(err, ErrGroupNotFound) {
			t.Fatalf("%s: stored a group: %v", name, err)
		}
	}
	// The seals taken off: the MLS welcome names a key Bob was not given.
	refused("stripped", b.welcome)
	// A seal from another join of the same joiner beside this welcome.
	other := mustCreate(t, alice)
	kp2 := mustKP(t, bob)
	_, w2, _ := alice.Invite(ctx, other, kp2)
	b2, _, _ := parseBundle(w2)
	swapped := &bundle{gid: b.gid, welcome: b.welcome, seals: map[[32]byte][]byte{h: b2.seals[sha256.Sum256(kp2)]}}
	refused("another join's seal", swapped.marshal(nil))
	// One bit of the seal.
	bad := append([]byte(nil), b.seals[h]...)
	bad[len(bad)-1] ^= 1
	refused("a changed seal", (&bundle{gid: b.gid, welcome: b.welcome, seals: map[[32]byte][]byte{h: bad}}).marshal(nil))
	// A bundle cut short.
	refused("cut short", welcome[:len(bundleMagic)+5])
	// The bundle for another group id.
	if _, err := bob.JoinAs(ctx, welcome, other); !errors.Is(err, ErrWrongGroup) {
		t.Fatalf("joined a bundle for another group: %v", err)
	}
	// And untouched, it joins.
	if _, err := bob.JoinAs(ctx, welcome, gid); err != nil {
		t.Fatal(err)
	}
	everyoneTalks(t, gid, alice, bob)
}

// Past maxOffers the oldest offer is let go. Its key package must not then
// be joinable without a seal: before, the join read "no offer on record" as
// "did not offer" and took an unsealed welcome from a group that seals.
func TestAKeyPackagePastTheOfferCapFailsClosed(t *testing.T) {
	ctx := context.Background()
	bob := sealing(t)
	old := mustKP(t, bob)
	for i := 0; i < maxOffers; i++ {
		mustKP(t, bob)
	}
	if bob.(*mlsEngine).pq.keysFor(old) != nil {
		t.Fatal("the oldest offer was kept past the cap")
	}

	// Neither a sealed welcome nor an unsealed one joins it: the key package
	// went with its offer.
	alice, mallory := sealing(t), liar(t)
	gidA, gidM := mustCreate(t, alice), mustCreate(t, mallory)
	_, sealedW, err := alice.Invite(ctx, gidA, old)
	if err != nil || !isBundle(sealedW) {
		t.Fatal("invite:", err)
	}
	if _, err := bob.JoinAs(ctx, sealedW, gidA); err == nil {
		t.Fatal("joined a sealed welcome to a key package whose offer is gone")
	}
	_, plainW, err := mallory.Invite(ctx, gidM, old)
	if err != nil || isBundle(plainW) {
		t.Fatal("invite:", err)
	}
	if _, err := bob.JoinAs(ctx, plainW, gidM); err == nil {
		t.Fatal("joined an unsealed welcome to a key package whose offer is gone")
	}
	for _, gid := range []GroupID{gidA, gidM} {
		if _, err := bob.Epoch(ctx, gid); !errors.Is(err, ErrGroupNotFound) {
			t.Fatal("a refused join stored a group:", err)
		}
	}

	// And if only the record goes, the key package still says it offered,
	// so the unsealed welcome is a downgrade.
	carol := sealing(t)
	kp := mustKP(t, carol)
	carol.(*mlsEngine).pq.forget(kp)
	gid := mustCreate(t, mallory)
	_, plainW, err = mallory.Invite(ctx, gid, kp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := carol.JoinAs(ctx, plainW, gid); !errors.Is(err, ErrPQDowngrade) {
		t.Fatalf("an unsealed welcome to a key package that offered, with no record: %v", err)
	}

	// The newest key packages are untouched.
	gidB := mustCreate(t, alice)
	_, w, err := alice.Invite(ctx, gidB, mustKP(t, bob))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bob.JoinAs(ctx, w, gidB); err != nil {
		t.Fatal(err)
	}
	if !pqOf(t, bob, gidB).Protected {
		t.Fatal("not protected:", pqOf(t, bob, gidB))
	}
}

// A key package that says it takes a sealed welcome and carries no usable
// offer is not admitted at all: admitting it classically would be the
// downgrade.
func TestKeyPackageThatSaysItSealsAndCannotIsNotAdmitted(t *testing.T) {
	ctx := context.Background()
	alice, mallory := sealing(t), liar(t)
	gid := mustCreate(t, alice)
	kp := mustKP(t, mallory) // capability, no offer
	if OffersPQ(kp) {
		t.Fatal("a key package with no offer offers")
	}
	if _, _, err := alice.Invite(ctx, gid, kp); err == nil {
		t.Fatal("Invite admitted it")
	}
	if _, _, _, err := alice.AddMembers(ctx, gid, [][]byte{kp}); err == nil {
		t.Fatal("AddMembers admitted it")
	}
	if e, _ := alice.Epoch(ctx, gid); e != 0 {
		t.Fatal("the group moved")
	}
	// Beside a good one, it is dropped and the good one is sealed in.
	bob := sealing(t)
	_, welcome, accepted, err := alice.AddMembers(ctx, gid, [][]byte{kp, mustKP(t, bob)})
	if err != nil || len(accepted) != 1 || accepted[0] != 1 || !isBundle(welcome) {
		t.Fatal(accepted, err)
	}
	if _, err := bob.JoinAs(ctx, welcome, gid); err != nil {
		t.Fatal(err)
	}
}

// ---- mixed versions still talk ----

func TestOlderCommitterNewJoiner(t *testing.T) {
	old, bob := classical(t), sealing(t)
	gid := mustCreate(t, old)
	_, welcome := admit(t, gid, old, bob)
	if isBundle(welcome) {
		t.Fatal("an older build sealed")
	}
	everyoneTalks(t, gid, old, bob)
	if s := pqOf(t, bob, gid); s.Protected || s.Why != pqWhyMember {
		t.Fatalf("%+v", s)
	}
}

func TestNewCommitterOlderJoiner(t *testing.T) {
	alice, old := sealing(t), classical(t)
	gid := mustCreate(t, alice)
	commit, welcome := admit(t, gid, alice, old)
	if isBundle(welcome) || commitNamesTheKey(t, commit) {
		t.Fatal("sealed to a joiner that did not offer")
	}
	everyoneTalks(t, gid, alice, old)
	if s := pqOf(t, alice, gid); s.Protected || s.Why != pqWhyClassical {
		t.Fatalf("%+v", s)
	}
}

// A group with one older member: no join is sealed while it is there,
// because it could not follow the commit; joins seal again once it is gone;
// and the group stays marked open, since its past was recorded in the clear.
func TestAnOlderMemberHoldsSealingBackUntilItLeaves(t *testing.T) {
	ctx := context.Background()
	alice, old, carol, dave := sealing(t), classical(t), sealing(t), sealing(t)
	oldCred := func() []byte {
		gid := mustCreate(t, old)
		m, _ := old.Members(ctx, gid)
		return m[0]
	}()
	gid := mustCreate(t, alice)
	admit(t, gid, alice, old)

	commit, welcome := admit(t, gid, alice, carol, old)
	if isBundle(welcome) || commitNamesTheKey(t, commit) {
		t.Fatal("sealed a join an older member has to follow")
	}
	everyoneTalks(t, gid, alice, old, carol)
	if s := pqOf(t, carol, gid); s.Protected || s.Why != pqWhyMember {
		t.Fatalf("carol: %+v", s)
	}

	// The older member admits someone too, and the others follow.
	erin := sealing(t)
	admit(t, gid, old, erin, alice, carol)
	everyoneTalks(t, gid, alice, old, carol, erin)

	rm, err := alice.Remove(ctx, gid, oldCred)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []Engine{carol, erin} {
		if err := e.ApplyCommit(ctx, gid, rm); err != nil {
			t.Fatal(err)
		}
	}
	commit, welcome = admit(t, gid, carol, dave, alice, erin)
	if !isBundle(welcome) || !commitNamesTheKey(t, commit) {
		t.Fatal("did not seal once every member could follow")
	}
	everyoneTalks(t, gid, alice, carol, dave, erin)
	for i, e := range []Engine{alice, carol, dave, erin} {
		if s := pqOf(t, e, gid); s.Protected {
			t.Errorf("member %d calls a group with a classical past protected", i)
		}
	}
}

// A device that updates keeps the leaf its older build made, which does not
// say it seals. It can still seal what it commits, and its first commit
// rewrites its leaf to say so.
func TestAnUpdatedDeviceSealsAndThenSaysSo(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	id, _ := identity.Generate()
	cred := []byte(id.PublicKey())
	before, err := NewWith(cred, id.PrivateKey(), dir, Options{Classical: true})
	if err != nil {
		t.Fatal(err)
	}
	gid := mustCreate(t, before)
	_ = before.Close()

	alice, err := NewPersistent(cred, id.PrivateKey(), dir) // the update
	if err != nil {
		t.Fatal(err)
	}
	defer alice.Close()
	says := func(e Engine) bool {
		ls, err := e.(*mlsEngine).c.TreeLeaves(ctx, gid)
		if err != nil {
			t.Fatal(err)
		}
		return allSeal(ls, nil)
	}
	if says(alice) {
		t.Fatal("the older build's leaf says it seals")
	}
	if s := pqOf(t, alice, gid); s.Protected || s.Why != pqWhyNoRecord {
		t.Fatalf("a group from before the update: %+v", s)
	}
	bob, carol := sealing(t), sealing(t)
	_, welcome := admit(t, gid, alice, bob)
	if !isBundle(welcome) {
		t.Fatal("the updated device did not seal")
	}
	// A commit by a group's only member carries no path (RFC 9420 section
	// 12.4), so that one did not rewrite her leaf. Her next one does.
	if says(alice) {
		t.Fatal("a commit with no path rewrote the committer's leaf")
	}
	_, welcome = admit(t, gid, alice, carol, bob)
	if !isBundle(welcome) {
		t.Fatal("the updated device did not seal its second join")
	}
	if !says(alice) || !says(bob) || !says(carol) {
		t.Fatal("after a commit with a path the updated device's leaf does not say it seals")
	}
	everyoneTalks(t, gid, alice, bob, carol)
	// Sealed, and still not called protected: Alice cannot vouch for what
	// came before, and tells the joiners so.
	for _, e := range []Engine{bob, carol} {
		if s := pqOf(t, e, gid); s.Protected || s.Why != pqWhyCommitter {
			t.Fatalf("%+v", s)
		}
	}
}

// One welcome serves every joiner of a commit, so sealed and older joiners
// go in separate commits; AdmissionBatches says which.
func TestMixedQueueIsTwoCommits(t *testing.T) {
	ctx := context.Background()
	alice, bob, old, carol := sealing(t), sealing(t), classical(t), sealing(t)
	gid := mustCreate(t, alice)
	kps := [][]byte{mustKP(t, bob), mustKP(t, old), mustKP(t, carol)}
	batches := alice.AdmissionBatches(ctx, gid, kps)
	if len(batches) != 2 || len(batches[0]) != 2 || batches[0][0] != 0 || batches[0][1] != 2 || batches[1][0] != 1 {
		t.Fatalf("batches %v", batches)
	}
	// Handed the whole queue anyway, the engine seals the ones that offered
	// and leaves the other for the next call.
	_, welcome, accepted, err := alice.AddMembers(ctx, gid, kps)
	if err != nil || len(accepted) != 2 || accepted[0] != 0 || accepted[1] != 2 {
		t.Fatal(accepted, err)
	}
	b, ok, _ := parseBundle(welcome)
	if !ok || len(b.seals) != 2 {
		t.Fatal("not a bundle of two seals")
	}
	// Each joiner is sent its own seal, and joins from either form.
	forBob := WelcomeFor(welcome, kps[0])
	if bb, _, _ := parseBundle(forBob); len(bb.seals) != 1 || len(forBob) >= len(welcome) {
		t.Fatal("WelcomeFor did not cut the bundle down")
	}
	if _, err := bob.JoinAs(ctx, forBob, gid); err != nil {
		t.Fatal(err)
	}
	if _, err := carol.JoinAs(ctx, welcome, gid); err != nil {
		t.Fatal(err)
	}
	// WelcomeFor leaves alone what is not a bundle, or not this joiner's.
	if w := WelcomeFor([]byte("plain"), kps[0]); string(w) != "plain" {
		t.Fatal("changed a plain welcome")
	}
	if w := WelcomeFor(welcome, kps[1]); !bytes.Equal(w, welcome) {
		t.Fatal("cut a bundle for a joiner it holds no seal for")
	}

	// Now the older one: a classical commit the two new members follow.
	commit, plain, accepted, err := alice.AddMembers(ctx, gid, kps[1:2])
	if err != nil || len(accepted) != 1 || isBundle(plain) {
		t.Fatal(accepted, err)
	}
	for _, e := range []Engine{bob, carol} {
		if err := e.ApplyCommit(ctx, gid, commit); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.JoinAs(ctx, plain, gid); err != nil {
		t.Fatal(err)
	}
	everyoneTalks(t, gid, alice, bob, old, carol)
	// A queue of one kind, or a group that cannot seal, is one batch.
	if b := alice.AdmissionBatches(ctx, gid, [][]byte{mustKP(t, bob), mustKP(t, old)}); len(b) != 1 {
		t.Fatalf("a group with an older member split a queue: %v", b)
	}
	if b := classical(t).AdmissionBatches(ctx, gid, kps); len(b) != 1 || len(b[0]) != 3 {
		t.Fatalf("an older build split a queue: %v", b)
	}
}

// An older build is handed a key package with an offer in it, and a leaf
// that lists a capability it has never heard of. It must take both as it
// takes any key package.
func TestOlderBuildReadsANewKeyPackage(t *testing.T) {
	old, bob := classical(t), sealing(t)
	kp := mustKP(t, bob)
	if !OffersPQ(kp) {
		t.Fatal("no offer in a sealing build's key package")
	}
	if _, err := VerifiedKeyPackageKey(kp); err != nil {
		t.Fatal(err)
	}
	if _, err := KeyPackageCredential(kp); err != nil {
		t.Fatal(err)
	}
	if OffersPQ(mustKP(t, old)) {
		t.Fatal("an older build's key package offers")
	}
	gid := mustCreate(t, old)
	admit(t, gid, old, bob)
}

// ---- sizes, for docs/POST-QUANTUM.md ----

func TestPQSizes(t *testing.T) {
	ctx := context.Background()
	size := func(mk func(*testing.T) Engine) (kp, commit, welcome int) {
		a, b := mk(t), mk(t)
		gid := mustCreate(t, a)
		k := mustKP(t, b)
		c, w, err := a.Invite(ctx, gid, k)
		if err != nil {
			t.Fatal(err)
		}
		return len(k), len(c), len(w)
	}
	ck, cc, cw := size(classical)
	sk, sc, sw := size(sealing)
	t.Logf("two-member join    key package  commit  welcome")
	t.Logf("classical          %11d  %6d  %7d", ck, cc, cw)
	t.Logf("sealed             %11d  %6d  %7d", sk, sc, sw)
	t.Logf("added by sealing   %11d  %6d  %7d", sk-ck, sc-cc, sw-cw)
	if sk-ck > 1230 || sc-cc > 1300 || sw-cw > 1320 {
		t.Fatal("a sealed join costs more than a key, a ciphertext and a proposal")
	}
	// A message costs nothing more.
	a, b := sealing(t), sealing(t)
	gid := mustCreate(t, a)
	admit(t, gid, a, b)
	ca, cb := classical(t), classical(t)
	cgid := mustCreate(t, ca)
	admit(t, cgid, ca, cb)
	m := bytes.Repeat([]byte("x"), 100)
	s1, _ := a.Encrypt(ctx, gid, m)
	s2, _ := ca.Encrypt(ctx, cgid, m)
	if len(s1) != len(s2) {
		t.Fatalf("a message in a sealed group is %d bytes, in a classical one %d", len(s1), len(s2))
	}
	t.Logf("a 100-byte message: %d bytes in both", len(s1))
}

func benchJoin(b *testing.B, o Options) {
	ctx := context.Background()
	mk := func() Engine {
		id, _ := identity.Generate()
		e, err := NewWith([]byte(id.PublicKey()), id.PrivateKey(), "", o)
		if err != nil {
			b.Fatal(err)
		}
		return e
	}
	alice := mk()
	for b.Loop() {
		bob := mk()
		gid, _ := alice.CreateGroup(ctx)
		kp, err := bob.KeyPackage(ctx)
		if err != nil {
			b.Fatal(err)
		}
		_, w, err := alice.Invite(ctx, gid, kp)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := bob.JoinAs(ctx, w, gid); err != nil {
			b.Fatal(err)
		}
		_ = bob.Close()
	}
}

func BenchmarkJoinClassical(b *testing.B) { benchJoin(b, Options{Classical: true}) }
func BenchmarkJoinSealed(b *testing.B)    { benchJoin(b, Options{}) }

// ---- helpers for the test that plays the joiner by hand ----

func sealBinding(gid GroupID, kp []byte) pqwelcome.Binding {
	return pqwelcome.Binding{GroupID: gid, KeyPackage: kp}
}

// offerKeyPackage makes a key package with an offer on an upstream client,
// and returns the offer's private half.
func offerKeyPackage(t *testing.T, c *upstream.Client) (*pqwelcome.Keys, []byte) {
	t.Helper()
	k, err := pqwelcome.NewKeys()
	if err != nil {
		t.Fatal(err)
	}
	kp, err := c.FreshKeyPackageBytes(context.Background(), keypackages.WithExtension(extPQWelcome, k.Offer()))
	if err != nil {
		t.Fatal(err)
	}
	return k, kp
}
