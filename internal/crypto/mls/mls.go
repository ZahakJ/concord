// Package mls is Concord's group end-to-end encryption engine (part of layer 1).
//
// It wraps the vetted pure-Go MLS implementation (github.com/thomas-vilte/mls-go,
// RFC 9420) behind a small Engine interface. MLS gives a Concord "guild" a
// continuously-ratcheted shared group key with forward secrecy and
// post-compromise security: every message is encrypted under the current group
// epoch, and adding/removing members rekeys the group. Ciphertext is what we
// publish over gossipsub, so relays and non-members learn nothing.
//
// Keeping the engine behind an interface is deliberate (see plan risk #1): if
// the upstream library ever needs replacing, only this package changes.
//
// Cipher suite: CS1 (MLS_128_DHKEMX25519_AES128GCM_SHA256_Ed25519). We pick the
// Ed25519 suite so the MLS credential identity matches Concord's Ed25519
// account keys.
package mls

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"

	upstream "github.com/thomas-vilte/mls-go"
	"github.com/thomas-vilte/mls-go/ciphersuite"
	"github.com/thomas-vilte/mls-go/credentials"
	"github.com/thomas-vilte/mls-go/framing"
	"github.com/thomas-vilte/mls-go/group"
	"github.com/thomas-vilte/mls-go/keypackages"
	filestore "github.com/thomas-vilte/mls-go/storage/file"
)

// cipherSuite is the fixed suite for all Concord groups.
const cipherSuite = ciphersuite.MLS128DHKEMX25519

// quietLogger silences the upstream library's INFO-level chatter; Concord owns
// its own logging and must never let per-message epoch/identity details leak to
// stdout.
var quietLogger = slog.New(slog.NewTextHandler(io.Discard, nil))

// ErrGroupNotFound means this engine's storage holds no state for that group
// id. Re-exported so callers can classify the condition with errors.Is instead
// of matching on the message text, and so nothing above this package has to
// import the upstream library to ask a question about its own guilds.
//
// It is an ordinary condition, not a corruption: a group whose state has not
// arrived yet, or has been lost while its database rows survived, reads exactly
// like this — see rosterUnavailable in internal/app.
var ErrGroupNotFound = upstream.ErrGroupNotFound

// ErrWrongGroup is JoinAs's refusal of a welcome for a group other than the
// one named. Nothing was stored.
var ErrWrongGroup = upstream.ErrWrongGroup

// GroupID identifies an MLS group (a Concord guild).
type GroupID []byte

func (g GroupID) String() string { return fmt.Sprintf("%x", []byte(g)) }

// Message is a decrypted application message and the authenticated identity of
// the member who sent it. SenderID is that member's credential — in Concord,
// their Ed25519 account public key.
type Message struct {
	Plaintext []byte
	SenderID  []byte
	// SenderLeaf and SenderKey name the leaf that sent the message: its index
	// and the signature key that leaf holds in our current tree. SenderKey is
	// empty when the leaf could not be read back.
	SenderLeaf uint32
	SenderKey  []byte
	// SenderLeafID is the credential the sender's leaf node carries in our
	// current tree. It differs from SenderID only when a commit has replaced
	// that leaf's credential since the leaf was added.
	SenderLeafID []byte
}

// Engine is Concord's group-encryption abstraction. The MLS implementation is
// the default; an alternative engine (e.g. a simpler sender-keys scheme) could
// satisfy the same interface without touching callers.
type Engine interface {
	// KeyPackage returns a fresh MLS KeyPackage for this member to publish so
	// others can add them to a group.
	KeyPackage(ctx context.Context) ([]byte, error)

	// CreateGroup starts a new group owned by this member and returns its ID.
	CreateGroup(ctx context.Context) (GroupID, error)

	// CreateGroupWithID is CreateGroup under an id the caller chooses. It
	// fails, and changes nothing, if the device already holds a group under
	// that id.
	CreateGroupWithID(ctx context.Context, gid GroupID) (GroupID, error)

	// Invite adds the member identified by memberKeyPackage. It returns a
	// commit (which every *existing* member other than the inviter must apply
	// via ApplyCommit) and a welcome (delivered to the new member, who calls
	// Join). The inviter's own state is advanced in place.
	Invite(ctx context.Context, gid GroupID, memberKeyPackage []byte) (commit, welcome []byte, err error)

	// AddMembers admits several key packages in ONE epoch: a single commit for
	// every existing member to apply, and a single welcome addressed to all the
	// joiners at once (each finds its own secret in it). accepted holds the
	// indexes of the key packages that made it in, in the order given.
	//
	// A key package that cannot be admitted — malformed, expired, or belonging
	// to a leaf that is still in the tree — is DROPPED rather than allowed to
	// fail the batch, which is what makes a queue of joiners safe to commit
	// together. err is returned only when nothing could be admitted or the
	// commit itself failed; in both cases the group is left exactly as it was.
	AddMembers(ctx context.Context, gid GroupID, memberKeyPackages [][]byte) (commit, welcome []byte, accepted []int, err error)

	// Join enters a group from a welcome message and returns the group ID.
	Join(ctx context.Context, welcome []byte) (GroupID, error)

	// JoinAs is Join for a caller that knows which group it is joining. If
	// the welcome is for any other group nothing is stored — no group state
	// is created or replaced — and it fails.
	JoinAs(ctx context.Context, welcome []byte, want GroupID) (GroupID, error)

	// ApplyCommit advances an existing member to the epoch produced by a commit
	// from another member.
	ApplyCommit(ctx context.Context, gid GroupID, commit []byte) error

	// CommitSender returns the credential (Concord account public key) of the
	// member who authored a commit, read from the commit's public MLS framing
	// WITHOUT applying it. Callers gate membership changes on the committer's
	// authority before advancing the group — the commit is signed by this
	// member's leaf, so the identity is cryptographically bound. Errors if the
	// commit is not a member-authored public message or the sender leaf is not a
	// current member (e.g. a commit for an epoch we haven't reached).
	CommitSender(ctx context.Context, gid GroupID, commit []byte) ([]byte, error)

	// VerifyCommit checks a commit WITHOUT applying it: a member's commit for
	// this group at our current epoch, signed by its sender's leaf in our tree
	// and carrying this epoch's membership tag. It is how a member that cannot
	// apply a commit (its own lost commit, A3 of the restore design) can still
	// tell a real one from bytes a peer made up.
	VerifyCommit(ctx context.Context, gid GroupID, commit []byte) error

	// VerifyOwnCommit is VerifyCommit for a commit this member's own leaf
	// made: the sender must be this member's leaf index in our tree, with this
	// member's own signature key.
	VerifyOwnCommit(ctx context.Context, gid GroupID, commit []byte) error

	// Remove evicts the member with the given credential, returning a commit
	// that every remaining member must apply. After it takes effect the removed
	// member can no longer decrypt new messages (post-compromise security).
	Remove(ctx context.Context, gid GroupID, memberCredential []byte) (commit []byte, err error)

	// RemovedBy returns the credential identities a commit evicts, read from
	// the commit's own inline Remove proposals resolved against the roster we
	// hold NOW — without applying it, and without needing to be able to.
	//
	// It exists because a member cannot process the commit that removes it: the
	// key schedule needs a leaf that the commit blanked, so ApplyCommit fails
	// and the group state stays at the old epoch, still listing the member as
	// present. Without this, "I was removed" and "I missed an epoch" are the
	// same observation, and the client that was thrown out cannot tell which
	// happened to it.
	RemovedBy(ctx context.Context, gid GroupID, commit []byte) ([][]byte, error)

	// Encrypt seals plaintext under the current group key.
	Encrypt(ctx context.Context, gid GroupID, plaintext []byte) ([]byte, error)

	// Decrypt opens a group ciphertext, returning the plaintext and sender.
	Decrypt(ctx context.Context, gid GroupID, ciphertext []byte) (*Message, error)

	// Members lists the credential identities currently in the group.
	Members(ctx context.Context, gid GroupID) ([][]byte, error)

	// Epoch returns the group's current MLS epoch. Commits advance the epoch by
	// one and must be applied gaplessly, so comparing epochs tells two members
	// exactly which commits one of them is missing (the basis of history sync's
	// commit backfill).
	Epoch(ctx context.Context, gid GroupID) (uint64, error)

	// Export derives length bytes from the current epoch's exporter secret
	// (RFC 9420 §8.5) under label, and names the epoch they belong to. Every
	// member at that epoch derives the same bytes; a member at any other
	// epoch, and anyone outside the group, cannot.
	Export(ctx context.Context, gid GroupID, label string, length int) (epoch uint64, secret []byte, err error)

	// PQ reports whether a recording of the group's traffic is closed to a
	// quantum computer, as far as this device knows (pq.go).
	PQ(ctx context.Context, gid GroupID) (PQState, error)

	// AdmissionBatches sorts key packages into the commits they can share:
	// indexes into kps, one slice for each AddMembers call (pq.go).
	AdmissionBatches(ctx context.Context, gid GroupID, kps [][]byte) [][]int

	// leafEngine: single leaves of the current tree (leaves.go).
	leafEngine

	// Close releases engine resources.
	Close() error
}

// mlsEngine is the mls-go-backed implementation of Engine.
type mlsEngine struct {
	c *upstream.Client
	// commitMu serializes every operation that MINTS a commit. The upstream
	// client already serializes each of its own calls per group, which is
	// enough while one call is one whole commit — but AddMembers is several
	// calls (stage each add, then commit them), and the upstream commit path
	// sweeps up EVERY stored proposal. A Remove landing between two of those
	// calls would carry the half-staged adds out on its own commit and return
	// no welcome for them: members added to the tree that nobody can reach,
	// forever. This mutex is what makes the staged window indivisible.
	//
	// It is also held while a commit from another member is applied and while
	// a welcome is joined: either moves the group and clears its staged
	// proposals, and a sealing commit seals to the joiners it staged, so a
	// group that moved under a half-staged batch would seal the new epoch's
	// key to a joiner its commit no longer carries.
	commitMu sync.Mutex
	// pq is the post-quantum welcome's state (pq.go).
	pq *pqEngine
}

// New creates an in-memory MLS engine. credential is the member's identity (in
// Concord, its Ed25519 account public key); signingKey is the deterministic
// Ed25519 key used to sign MLS messages — supplying it (rather than letting the
// library generate a random one) is what lets a restarted member keep signing.
// Group state is lost on exit; use NewPersistent for durability.
func New(credential []byte, signingKey ed25519.PrivateKey) (Engine, error) {
	return newEngineWith(credential, signingKey, "", Options{})
}

// NewPersistent creates an MLS engine backed by on-disk storage under dir. With
// a deterministic signingKey, a restarted member recovers both its group state
// (from disk) and its signing key (re-supplied), so it can receive AND send.
func NewPersistent(credential []byte, signingKey ed25519.PrivateKey, dir string) (Engine, error) {
	return newEngineWith(credential, signingKey, dir, Options{})
}

// storageFor is the storage an engine under a directory uses; tests swap it
// to make a write fail.
var storageFor = func(fs *filestore.Store) (group.GroupStorage, group.KeyStore) { return fs, fs }

func newEngineWith(credential []byte, signingKey ed25519.PrivateKey, dir string, o Options) (Engine, error) {
	if len(credential) == 0 {
		return nil, fmt.Errorf("mls: credential must not be empty")
	}
	if len(signingKey) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("mls: signingKey must be a %d-byte ed25519 key", ed25519.PrivateKeySize)
	}
	opts := []upstream.ClientOption{
		upstream.WithLogger(quietLogger),
		// Deterministic signing key: reproduced identically on every start, so
		// signing survives restarts and binds the MLS leaf to the account key.
		upstream.WithEd25519SignatureKey(credential, signingKey),
	}
	if !o.Classical {
		opts = append(opts,
			// Every leaf this device writes says it seals welcomes, and the
			// key a sealing commit names is derived, never stored (pq.go).
			upstream.WithAdvertisedExtensions(extPQWelcome),
			upstream.WithExporterPSK([]byte(pqLabel), pqLabel),
		)
	}
	if dir != "" {
		fs, err := filestore.NewStore(dir)
		if err != nil {
			return nil, fmt.Errorf("mls: open storage %q: %w", dir, err)
		}
		gs, ks := storageFor(fs)
		opts = append(opts, upstream.WithStorage(gs, ks))
	}
	c, err := upstream.NewClient(credential, cipherSuite, opts...)
	if err != nil {
		return nil, fmt.Errorf("mls: new client: %w", err)
	}
	return &mlsEngine{c: c, pq: newPQ(!o.Classical, dir)}, nil
}

func (e *mlsEngine) KeyPackage(ctx context.Context) ([]byte, error) {
	if e.pq.on {
		return e.keyPackagePQ(ctx)
	}
	return e.c.FreshKeyPackageBytes(ctx)
}

func (e *mlsEngine) CreateGroup(ctx context.Context) (GroupID, error) {
	gid, err := e.c.CreateGroup(ctx)
	if err != nil {
		return nil, fmt.Errorf("mls: create group: %w", err)
	}
	e.created(gid)
	return GroupID(gid), nil
}

func (e *mlsEngine) CreateGroupWithID(ctx context.Context, gid GroupID) (GroupID, error) {
	out, err := e.c.CreateGroupWithID(ctx, gid)
	if err != nil {
		return nil, fmt.Errorf("mls: create group: %w", err)
	}
	e.created(out)
	return GroupID(out), nil
}

// created records a group this engine made: its first epoch was never on a
// wire, so a sealing engine starts it protected.
// A record that cannot be stored leaves the group called open.
func (e *mlsEngine) created(gid []byte) {
	if e.pq.on {
		_ = e.pq.set(gid, PQState{Protected: true})
	}
}

func (e *mlsEngine) Invite(ctx context.Context, gid GroupID, kp []byte) (commit, welcome []byte, err error) {
	e.commitMu.Lock()
	defer e.commitMu.Unlock()
	if err := e.discardOrphanProposals(ctx, gid); err != nil {
		return nil, nil, fmt.Errorf("mls: invite member: %w", err)
	}
	pqOffered := false
	var epoch0 uint64
	if e.pq.on {
		offer, oErr := offerOf(kp)
		if oErr != nil {
			return nil, nil, fmt.Errorf("mls: invite member: %w", oErr)
		}
		pqOffered = offer != nil
		if epoch0, err = e.c.Epoch(ctx, gid); err != nil {
			return nil, nil, fmt.Errorf("mls: invite member: %w", err)
		}
		if offer != nil && e.canSeal(ctx, gid) {
			if _, err := e.c.ProposeAddMember(ctx, gid, kp); err != nil {
				_ = e.discardOrphanProposals(ctx, gid)
				return nil, nil, fmt.Errorf("mls: invite member: %w", err)
			}
			commit, welcome, err = e.commitSealed(ctx, gid, epoch0, [][]byte{kp}, [][]byte{offer})
			if err != nil {
				return nil, nil, fmt.Errorf("mls: invite member: %w", err)
			}
			return commit, welcome, nil
		}
	}
	undo, err := e.openedBy(gid, pqOffered)
	if err != nil {
		return nil, nil, fmt.Errorf("mls: invite member: %w", err)
	}
	commit, welcome, err = e.c.InviteMember(ctx, gid, kp)
	if err != nil {
		e.undoIfUnmoved(ctx, gid, epoch0, undo)
		return nil, nil, fmt.Errorf("mls: invite member: %w", err)
	}
	return commit, welcome, nil
}

// undoIfUnmoved runs undo (openedBy's) for a commit that failed, but only if
// the stored group is still at epoch0. A failed commit is not proof that
// nothing was stored: the group state may have been written and a later
// write of the same persist failed. A record put back over a group that did
// move would call it protected after an unsealed join; one left open over a
// group that did not move costs nothing but the word.
func (e *mlsEngine) undoIfUnmoved(ctx context.Context, gid GroupID, epoch0 uint64, undo func()) {
	if !e.pq.on {
		return
	}
	now, err := e.c.Epoch(context.WithoutCancel(ctx), gid)
	if err == nil && now == epoch0 {
		undo()
	}
}

// openedBy records, before the commit is made, that a join made here will
// not be sealed, and why: a joiner that offered was held back by a member
// that could not have followed; otherwise the joiner did not offer. If the
// record cannot be stored the commit must not be made. undo puts the record
// back; call it only through undoIfUnmoved.
func (e *mlsEngine) openedBy(gid GroupID, offered bool) (undo func(), err error) {
	if !e.pq.on {
		return func() {}, nil
	}
	why := pqWhyClassical
	if offered {
		why = pqWhyMember
	}
	prev, err := e.pq.open(gid, why)
	if err != nil {
		return nil, err
	}
	return func() { e.pq.undo(gid, prev) }, nil
}

// commitSealed commits the Adds already staged for kps as a sealing commit:
// it names the pre-shared key derived from the epoch being left, and wraps
// the welcome with a seal of that key for each joiner. Caller holds commitMu.
// On failure nothing is left staged; the group has not moved unless the error
// is the missing welcome.
//
// epoch0 is the epoch the group stood at before the first Add was staged.
// The seals go to kps, so before anything is sealed the group must still be
// at epoch0 with exactly kps staged: a group that moved in between has lost
// some staged Adds (a merged commit clears the store), and the key of the
// commit about to be made would be sealed to a joiner it does not carry.
// Then nothing is committed and errStagingMoved returned; the caller may try
// again.
func (e *mlsEngine) commitSealed(ctx context.Context, gid GroupID, epoch0 uint64, kps, offers [][]byte) (commit, welcome []byte, err error) {
	clean := e.pq.get(gid).Protected
	if err := e.stagedAre(ctx, gid, epoch0, kps); err != nil {
		_ = e.discardOrphanProposals(ctx, gid)
		return nil, nil, err
	}
	epoch, secret, err := e.c.ProposeExporterPSK(ctx, gid, []byte(pqLabel))
	if err != nil {
		_ = e.discardOrphanProposals(ctx, gid)
		return nil, nil, err
	}
	// The key's only use here is to be sealed to the joiners.
	defer clear(secret)
	if epoch != epoch0 {
		_ = e.discardOrphanProposals(ctx, gid)
		return nil, nil, errStagingMoved
	}
	// The seals are made before the commit: they need only the key and the
	// epoch, and a seal that cannot be made must stop the commit, not follow
	// it. A commit that has merged here and is then dropped for want of a
	// welcome would leave this device alone on an epoch nobody else reaches.
	b, err := e.sealJoiners(gid, kps, offers, epoch, secret, clean)
	if err != nil {
		_ = e.discardOrphanProposals(ctx, gid)
		return nil, nil, err
	}
	commit, mlsWelcome, err := e.c.CommitPendingProposals(ctx, gid)
	if err != nil {
		_ = e.discardOrphanProposals(ctx, gid)
		return nil, nil, err
	}
	if len(mlsWelcome) == 0 {
		return nil, nil, fmt.Errorf("mls: commit of %d adds produced no welcome", len(kps))
	}
	b.welcome = mlsWelcome
	return commit, b.marshal(nil), nil
}

// errStagingMoved is a sealing commit refused because the group moved, or
// its staged Adds changed, after the first Add was staged. Nothing was
// committed.
var errStagingMoved = errors.New("mls: the group moved while its adds were staged; nothing was committed")

// stagedAre checks that the group stands at epoch0 and that the Adds staged
// on it are exactly kps: as many, and the same key packages.
func (e *mlsEngine) stagedAre(ctx context.Context, gid GroupID, epoch0 uint64, kps [][]byte) error {
	epoch, pending, err := e.c.PendingAdds(ctx, gid)
	if err != nil {
		return err
	}
	if epoch != epoch0 || len(pending) != len(kps) {
		return errStagingMoved
	}
	want := make(map[[32]byte]int, len(kps))
	for _, kp := range kps {
		h, err := keyPackageSum(kp)
		if err != nil {
			return err
		}
		want[h]++
	}
	for _, kp := range pending {
		h := sha256.Sum256(kp)
		if want[h] == 0 {
			return errStagingMoved
		}
		want[h]--
	}
	return nil
}

// keyPackageSum is the SHA-256 of a key package as a commit carries it.
func keyPackageSum(kp []byte) ([32]byte, error) {
	parsed, err := keypackages.UnmarshalKeyPackage(kp)
	if err != nil {
		return [32]byte{}, fmt.Errorf("mls: parse key package: %w", err)
	}
	return sha256.Sum256(parsed.Marshal()), nil
}

// maxBatchAdds caps how many joiners one commit may carry. The ceiling is not
// MLS's — a commit may hold any number of Add proposals — it is the welcome's:
// one welcome carries the ratchet tree once plus a per-joiner encrypted secret,
// and every one of those joiners downloads the whole thing. Past a few dozen
// the batch stops paying for itself and starts making a single response large
// enough to matter on a phone. Callers hand over what they have; the surplus
// simply rides the next commit.
const maxBatchAdds = 32

func (e *mlsEngine) AddMembers(ctx context.Context, gid GroupID, kps [][]byte) (commit, welcome []byte, accepted []int, err error) {
	if len(kps) == 0 {
		return nil, nil, nil, fmt.Errorf("mls: add members: no key packages")
	}
	e.commitMu.Lock()
	defer e.commitMu.Unlock()
	if err := e.discardOrphanProposals(ctx, gid); err != nil {
		return nil, nil, nil, fmt.Errorf("mls: add members: %w", err)
	}
	var epoch0 uint64
	if e.pq.on {
		if epoch0, err = e.c.Epoch(ctx, gid); err != nil {
			return nil, nil, nil, fmt.Errorf("mls: add members: %w", err)
		}
	}

	// Pre-flight, rather than staging everything and letting the commit fail.
	// The upstream proposal filter rejects an Add whose signature key already
	// sits in the tree (RFC 9420 ValSem101) — which is exactly what a joiner
	// retrying with a leaf we never cleaned up looks like — and it does so at
	// COMMIT time, where one bad joiner would take the whole queue down with
	// it. Checking here turns that into a dropped joiner, which the caller can
	// then repair on its own (evict the stale leaf, ask again) without the
	// others paying for it.
	inTree := make(map[string]bool)
	if members, mErr := e.c.ListMembers(ctx, gid); mErr == nil {
		for _, m := range members {
			if len(m.SigningKey) > 0 {
				inTree[string(m.SigningKey)] = true
			}
		}
	}
	// One welcome serves every joiner of a commit, and a joiner from an older
	// build cannot read one that names a pre-shared key. So a commit is all
	// of one kind: sealed, if the group can seal and any key package offers,
	// with the others left for a commit of their own (the app sorts a queue
	// first, see AdmissionBatches); classical otherwise.
	offers := make([][]byte, len(kps))
	refused := make([]bool, len(kps))
	sealing, heldBack := false, false
	if e.pq.on {
		canSeal := e.canSeal(ctx, gid)
		for i, kp := range kps {
			o, oErr := offerOf(kp)
			switch {
			case oErr != nil:
				// Unparseable, or it says it takes a seal and carries no
				// offer we can seal to: never admitted without one.
				refused[i] = true
			case o != nil && canSeal:
				offers[i] = o
				sealing = true
			case o != nil:
				heldBack = true
			}
		}
	}
	staged := make([]int, 0, len(kps))
	for i, kp := range kps {
		if len(staged) >= maxBatchAdds {
			break
		}
		if refused[i] || (sealing && offers[i] == nil) {
			continue
		}
		sig, sErr := signatureKeyOf(kp)
		if sErr != nil || inTree[string(sig)] {
			continue // unparseable, or a leaf (or an earlier entry in this very
			// batch) already holding that signature key
		}
		if _, pErr := e.c.ProposeAddMember(ctx, gid, kp); pErr != nil {
			continue
		}
		inTree[string(sig)] = true
		staged = append(staged, i)
	}
	if len(staged) == 0 {
		_ = e.discardOrphanProposals(ctx, gid)
		return nil, nil, nil, fmt.Errorf("mls: add members: no admissible key packages")
	}

	if sealing {
		sKPs, sOffers := make([][]byte, 0, len(staged)), make([][]byte, 0, len(staged))
		for _, i := range staged {
			sKPs, sOffers = append(sKPs, kps[i]), append(sOffers, offers[i])
		}
		commit, welcome, err = e.commitSealed(ctx, gid, epoch0, sKPs, sOffers)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("mls: commit pending adds: %w", err)
		}
		return commit, welcome, staged, nil
	}
	undo, err := e.openedBy(gid, heldBack)
	if err != nil {
		_ = e.discardOrphanProposals(ctx, gid)
		return nil, nil, nil, fmt.Errorf("mls: add members: %w", err)
	}
	commit, welcome, err = e.c.CommitPendingProposals(ctx, gid)
	if err != nil {
		e.undoIfUnmoved(ctx, gid, epoch0, undo)
		// Usually nothing was merged (the upstream commit validates before it
		// mutates), so dropping the proposals returns the group to where it
		// started and leaves the caller free to fall back to one-at-a-time
		// invites. A persist cut short may have stored the moved group; then
		// there is nothing staged to drop.
		_ = e.discardOrphanProposals(ctx, gid)
		return nil, nil, nil, fmt.Errorf("mls: commit pending adds: %w", err)
	}
	if len(welcome) == 0 {
		// Adds without a welcome would seat members nobody can reach. The
		// upstream path cannot produce this for a commit that carried Adds; the
		// check is here because the failure would be silent and permanent.
		return nil, nil, nil, fmt.Errorf("mls: commit of %d adds produced no welcome", len(staged))
	}
	return commit, welcome, staged, nil
}

// signatureKeyOf reads the signature key out of a key package's leaf, the
// identity the RFC's uniqueness rule is enforced against.
func signatureKeyOf(kp []byte) ([]byte, error) {
	parsed, err := keypackages.UnmarshalKeyPackage(kp)
	if err != nil {
		return nil, err
	}
	if parsed.LeafNode == nil || len(parsed.LeafNode.SignatureKeyBytes) == 0 {
		return nil, fmt.Errorf("mls: key package has no leaf signature key")
	}
	return parsed.LeafNode.SignatureKeyBytes, nil
}

// KeyPackageCredential returns the credential identity a key package's leaf
// carries: the bytes Members will report for that leaf once it is added. It
// reads the key package without verifying it. MLS only checks that a key
// package is signed by its own leaf's signature key, and says nothing about who
// the credential names, so the caller must compare this with a credential it
// has authenticated some other way before adding the leaf.
func KeyPackageCredential(kp []byte) ([]byte, error) {
	parsed, err := keypackages.UnmarshalKeyPackage(kp)
	if err != nil {
		return nil, fmt.Errorf("mls: parse key package: %w", err)
	}
	if parsed.LeafNode == nil || parsed.LeafNode.Credential == nil {
		return nil, fmt.Errorf("mls: key package has no leaf credential")
	}
	cred := parsed.LeafNode.Credential
	if cred.CredentialType != credentials.BasicCredential || len(cred.Identity) == 0 {
		return nil, fmt.Errorf("mls: key package credential is not a basic credential")
	}
	return append([]byte(nil), cred.Identity...), nil
}

// discardOrphanProposals clears anything left staged on a group before we mint
// a commit. Concord never leaves a proposal staged across a call — AddMembers
// commits or discards under commitMu, and no other path stages one — so
// anything found here survived a crash mid-batch, persisted with the group
// state. It cannot be committed safely: an orphaned Add would ride out on the
// next commit (a kick, a self-update) and seat a member with no welcome behind
// it. A commit path that cannot discard them must not commit: the error is
// returned, and the paths that only tidy up after a failure ignore it.
func (e *mlsEngine) discardOrphanProposals(ctx context.Context, gid GroupID) error {
	if err := e.c.CancelPendingProposals(ctx, gid); err != nil {
		return fmt.Errorf("discard staged proposals: %w", err)
	}
	return nil
}

func (e *mlsEngine) Join(ctx context.Context, welcome []byte) (GroupID, error) {
	var gid []byte
	var err error
	if e.pq.on {
		gid, err = e.joinPQ(ctx, welcome, nil)
	} else {
		gid, err = e.c.JoinGroup(ctx, welcome)
	}
	if err != nil {
		return nil, fmt.Errorf("mls: join group: %w", err)
	}
	return GroupID(gid), nil
}

func (e *mlsEngine) JoinAs(ctx context.Context, welcome []byte, want GroupID) (GroupID, error) {
	var gid []byte
	var err error
	if e.pq.on {
		if len(want) == 0 {
			return nil, fmt.Errorf("mls: join group: %w", upstream.ErrEmptyGroupID)
		}
		gid, err = e.joinPQ(ctx, welcome, want)
	} else {
		gid, err = e.c.JoinGroupAs(ctx, welcome, want)
	}
	if err != nil {
		return nil, fmt.Errorf("mls: join group: %w", err)
	}
	return GroupID(gid), nil
}

func (e *mlsEngine) ApplyCommit(ctx context.Context, gid GroupID, commit []byte) error {
	e.commitMu.Lock()
	defer e.commitMu.Unlock()
	if !e.pq.on {
		if err := e.c.ProcessCommit(ctx, gid, commit); err != nil {
			return fmt.Errorf("mls: process commit: %w", err)
		}
		return nil
	}
	// The commit is judged on the moved group before it is stored (pq.go,
	// judgeCommit). A refusal stores nothing; an unsealed join is recorded
	// before the group is stored, and if it cannot be, the commit is not
	// applied.
	//
	// A failure after the record is stored leaves it open, and is not undone:
	// the error does not say the group was not stored (a persist can fail
	// after the group state is written), and a group called open that did not
	// move has lost nothing but the word.
	err := e.c.ProcessCommitWith(ctx, gid, commit, func(before []group.TreeLeaf, g *group.Group) error {
		why, err := judgeCommit(before, g)
		if err != nil || why == "" {
			return err
		}
		_, err = e.pq.open(gid, why)
		return err
	})
	if err != nil {
		return fmt.Errorf("mls: process commit: %w", err)
	}
	return nil
}

func (e *mlsEngine) VerifyCommit(ctx context.Context, gid GroupID, commit []byte) error {
	if err := e.c.VerifyCommit(ctx, gid, commit); err != nil {
		return fmt.Errorf("mls: verify commit: %w", err)
	}
	return nil
}

func (e *mlsEngine) VerifyOwnCommit(ctx context.Context, gid GroupID, commit []byte) error {
	if err := e.c.VerifyOwnCommit(ctx, gid, commit); err != nil {
		return fmt.Errorf("mls: verify own commit: %w", err)
	}
	return nil
}

func (e *mlsEngine) CommitSender(ctx context.Context, gid GroupID, commit []byte) ([]byte, error) {
	msg, err := framing.UnmarshalMLSMessage(commit)
	if err != nil {
		return nil, fmt.Errorf("mls: parse commit: %w", err)
	}
	// Concord frames commits as PublicMessages (see commitCurrentState upstream),
	// so the sender leaf index is in the clear — no group secrets required.
	pub, ok := msg.AsPublic()
	if !ok {
		return nil, fmt.Errorf("mls: commit is not a public message")
	}
	if pub.Content.Sender.Type != framing.SenderTypeMember {
		return nil, fmt.Errorf("mls: commit sender is not a group member")
	}
	leaf := pub.Content.Sender.LeafIndex
	members, err := e.c.ListMembers(ctx, gid)
	if err != nil {
		return nil, fmt.Errorf("mls: list members: %w", err)
	}
	for _, m := range members {
		if m.LeafIndex == leaf {
			return append([]byte(nil), m.Identity...), nil
		}
	}
	return nil, fmt.Errorf("mls: commit sender leaf %d is not a current member", leaf)
}

// RemovedBy reads a commit's Remove proposals and names who they evict.
//
// Everything it needs is in the clear: Concord frames commits as PublicMessages
// and the upstream Remove path carries its proposal INLINE (by value, not by
// reference), so the leaf indexes are readable by anyone holding the commit.
// Turning an index into an identity is the one part that needs local state, and
// the state it needs is the roster BEFORE the commit — which is exactly the
// roster a member who cannot apply the commit still has.
//
// A proposal carried by reference is skipped rather than guessed at: we would
// have to already hold the proposal to resolve it, and a caller acting on
// "removes nobody" is safe in a way that one acting on a guess is not.
func (e *mlsEngine) RemovedBy(ctx context.Context, gid GroupID, commit []byte) ([][]byte, error) {
	msg, err := framing.UnmarshalMLSMessage(commit)
	if err != nil {
		return nil, fmt.Errorf("mls: parse commit: %w", err)
	}
	pub, ok := msg.AsPublic()
	if !ok {
		return nil, fmt.Errorf("mls: commit is not a public message")
	}
	body, ok := pub.Content.Body.(framing.CommitBody)
	if !ok {
		return nil, fmt.Errorf("mls: message is not a commit")
	}
	// Only a commit framed at the epoch we are STANDING ON says anything about
	// where we stand. A commit for an older epoch has already been superseded —
	// we advanced past it, and the route we took may well have been a welcome
	// that put us back in the group. That is not a corner case: the re-add path
	// evicts a stale leaf and re-adds it in two commits, so the eviction half
	// arrives after the welcome has already seated us, and reading it as a
	// removal would throw us out of a group we are demonstrably in.
	//
	// Answering "nobody" here is also the honest reading for a commit from the
	// FUTURE: the leaf indexes in it belong to a tree we have not built yet, and
	// resolving them against the one we hold would name the wrong person.
	epoch, err := e.c.Epoch(ctx, gid)
	if err != nil {
		return nil, fmt.Errorf("mls: epoch: %w", err)
	}
	if pub.Content.Epoch != epoch {
		return nil, nil
	}
	c, err := group.UnmarshalCommit(body.Data)
	if err != nil {
		return nil, fmt.Errorf("mls: parse commit body: %w", err)
	}
	var leaves []uint32
	for _, p := range c.Proposals {
		if p.Proposal == nil || p.Proposal.Type != group.ProposalTypeRemove || p.Proposal.Remove == nil {
			continue
		}
		leaves = append(leaves, uint32(p.Proposal.Remove.Removed))
	}
	if len(leaves) == 0 {
		return nil, nil
	}
	members, err := e.c.ListMembers(ctx, gid)
	if err != nil {
		return nil, fmt.Errorf("mls: list members: %w", err)
	}
	byLeaf := make(map[uint32][]byte, len(members))
	for _, m := range members {
		byLeaf[m.LeafIndex] = m.Identity
	}
	out := make([][]byte, 0, len(leaves))
	for _, leaf := range leaves {
		if id, ok := byLeaf[leaf]; ok {
			out = append(out, append([]byte(nil), id...))
		}
	}
	return out, nil
}

func (e *mlsEngine) Remove(ctx context.Context, gid GroupID, memberCredential []byte) ([]byte, error) {
	e.commitMu.Lock()
	defer e.commitMu.Unlock()
	// An Add left staged would ride out on this commit, unsealed and with no
	// welcome behind it: no commit without the discard.
	if err := e.discardOrphanProposals(ctx, gid); err != nil {
		return nil, fmt.Errorf("mls: remove member: %w", err)
	}
	commit, err := e.c.RemoveMember(ctx, gid, memberCredential)
	if err != nil {
		return nil, fmt.Errorf("mls: remove member: %w", err)
	}
	return commit, nil
}

func (e *mlsEngine) Encrypt(ctx context.Context, gid GroupID, plaintext []byte) ([]byte, error) {
	// Under commitMu, so a send never lands inside an add's staged window.
	// AddMembers stages its adds and commits them under this lock; a send
	// that slipped in between saw the staged adds and was refused with
	// "cannot send application data while proposals are pending". That is
	// what a new member's first direct message hit: the conversation was
	// created, its add was being committed, and the message went in the
	// middle (walkthrough, dm-first-after-invite). Waiting for the commit
	// sends the message on the epoch the peer joins at.
	e.commitMu.Lock()
	defer e.commitMu.Unlock()
	ct, err := e.c.SendMessage(ctx, gid, plaintext)
	if err != nil && upstream.IsPendingProposals(err) {
		// Under the lock nothing is mid-batch: anything still staged is an
		// orphan a crash left behind (discardOrphanProposals), and it would
		// refuse every send to this group until the next commit.
		if derr := e.discardOrphanProposals(ctx, gid); derr == nil {
			ct, err = e.c.SendMessage(ctx, gid, plaintext)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("mls: encrypt: %w", err)
	}
	return ct, nil
}

func (e *mlsEngine) Decrypt(ctx context.Context, gid GroupID, ciphertext []byte) (*Message, error) {
	rm, err := e.c.ReceiveMessage(ctx, gid, ciphertext)
	if err != nil {
		return nil, fmt.Errorf("mls: decrypt: %w", err)
	}
	m := &Message{Plaintext: rm.Plaintext, SenderID: rm.SenderIdentity, SenderLeaf: rm.SenderLeafIdx}
	if l, ok, lErr := e.c.TreeLeafAt(ctx, gid, rm.SenderLeafIdx); lErr == nil && ok {
		m.SenderKey = l.SignatureKey
		m.SenderLeafID = l.Credential
	}
	return m, nil
}

func (e *mlsEngine) Members(ctx context.Context, gid GroupID) ([][]byte, error) {
	members, err := e.c.ListMembers(ctx, gid)
	if err != nil {
		return nil, fmt.Errorf("mls: list members: %w", err)
	}
	out := make([][]byte, 0, len(members))
	for _, m := range members {
		out = append(out, m.Identity)
	}
	return out, nil
}

func (e *mlsEngine) Epoch(ctx context.Context, gid GroupID) (uint64, error) {
	epoch, err := e.c.Epoch(ctx, gid)
	if err != nil {
		return 0, fmt.Errorf("mls: epoch: %w", err)
	}
	return epoch, nil
}

func (e *mlsEngine) Export(ctx context.Context, gid GroupID, label string, length int) (uint64, []byte, error) {
	// The epoch is read on both sides of the export: a commit applied in
	// between would otherwise pair one epoch's number with the next one's
	// secret, and the caller would seal under a key it then files wrongly.
	for range 3 {
		before, err := e.c.Epoch(ctx, gid)
		if err != nil {
			return 0, nil, fmt.Errorf("mls: export: %w", err)
		}
		secret, err := e.c.Export(ctx, gid, label, nil, length)
		if err != nil {
			return 0, nil, fmt.Errorf("mls: export: %w", err)
		}
		after, err := e.c.Epoch(ctx, gid)
		if err != nil {
			return 0, nil, fmt.Errorf("mls: export: %w", err)
		}
		if before == after {
			return after, secret, nil
		}
	}
	return 0, nil, fmt.Errorf("mls: export: the epoch kept moving")
}

// MessageEpoch reads the epoch an MLS message was framed in. Both framings
// carry it in the clear, so it needs no group state.
func MessageEpoch(msg []byte) (uint64, error) {
	m, err := framing.UnmarshalMLSMessage(msg)
	if err != nil {
		return 0, fmt.Errorf("mls: parse message: %w", err)
	}
	if pub, ok := m.AsPublic(); ok {
		return pub.Content.Epoch, nil
	}
	if priv, ok := m.AsPrivate(); ok {
		return priv.Epoch, nil
	}
	return 0, fmt.Errorf("mls: not a group message")
}

func (e *mlsEngine) Close() error { return e.c.Close() }
