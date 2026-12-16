package mls

// The post-quantum welcome. docs/POST-QUANTUM.md is the design; this file is
// the engine's half of it and internal/pqwelcome the seal.
//
// What it does. A key package made here carries an offer (two fresh public
// keys, ML-KEM-768 and X25519) and its leaf lists extPQWelcome among the
// extension types it understands. A commit made here that admits such key
// packages names an external pre-shared key (RFC 9420 section 8.4) whose
// value is an exporter value of the epoch the commit leaves, so the new epoch
// depends on a secret every member can derive and no recorder of the join
// holds; each joiner is given that value under its offer. The welcome
// travels as a bundle: the seals, then the MLS welcome.
//
// Who can take it. A member has to derive the value to follow the commit,
// and a build from before this file cannot. So a commit is sealed only when
// every other leaf of the tree says its device seals; otherwise the join is
// classical, as it always was, and the group is marked open (PQ).
//
// What it refuses. When every leaf says so, a join that could have been
// sealed must be: a commit that admits a key package that offered, and a
// welcome to a joiner that offered, are refused unsealed. ErrPQDowngrade.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	upstream "github.com/thomas-vilte/mls-go"
	"github.com/thomas-vilte/mls-go/group"
	"github.com/thomas-vilte/mls-go/keypackages"
	"github.com/thomas-vilte/mls-go/schedule"

	"github.com/ZahakJ/concord/internal/pqwelcome"
)

// extPQWelcome is the MLS extension type of the offer in a key package, and
// the capability a leaf lists to say its device seals welcomes. It is in the
// range RFC 9420 section 17.3 reserves for private use.
//
// The capability names the derivation of pqLabel, so it changes when that
// does. 0xF051 was the capability of v1 ("concord pq welcome v1", with an
// empty exporter context): a device that lists only it cannot follow a v2
// sealing commit, and is read as a device that does not seal at all.
const extPQWelcome uint16 = 0xF052

// pqLabel is both the id of the pre-shared key a sealing commit names and
// the exporter label its value is derived under, with the key packages the
// commit adds as the context (group.AddedKeyPackagesContext):
//
//	psk = MLS-Exporter("concord pq welcome v2", SHA-256(kp)... sorted, 32)   of the epoch left
//
// v1 had an empty context, so two commits racing from one epoch named the
// same value; it never shipped.
const pqLabel = "concord pq welcome v2"

// ErrPQDowngrade is the refusal of a welcome or a commit that should have
// been sealed and was not. Nothing was stored or applied.
var ErrPQDowngrade = errors.New("mls: a welcome that should be post-quantum sealed is not")

// Options chooses what an engine does beyond the defaults.
type Options struct {
	// Classical makes the engine behave as builds before the post-quantum
	// welcome did: no offer, no capability, no seal, no refusal. It exists
	// so tests can put an older build in a group; the product never sets it.
	Classical bool
}

// NewWith is New or NewPersistent (dir != "") with Options.
func NewWith(credential []byte, signingKey ed25519.PrivateKey, dir string, o Options) (Engine, error) {
	return newEngineWith(credential, signingKey, dir, o)
}

// PQState is what this device knows about a group's standing against a
// recorder with a quantum computer.
type PQState struct {
	// Protected: the group was made by a build that seals, and every member
	// since joined through a sealed welcome, as far as this device's own
	// record and its committer's word go back. A recording of the group's
	// traffic then opens only to someone who breaks both X25519 and
	// ML-KEM-768, or who takes a member's device.
	Protected bool `json:"protected"`
	// Why is why not, when it is not.
	Why string `json:"why,omitempty"`
}

// The reasons a group is open.
const (
	pqWhyNoRecord  = "no record: the group was made or joined before this device kept one"
	pqWhyClassical = "a member joined through a welcome that was not sealed"
	pqWhyCommitter = "the member who admitted this device could not vouch for the group's past"
	pqWhyMember    = "a member's device runs a build that cannot follow a sealed join"
)

// ---- the offer ----

// maxOffers bounds the private halves kept for key packages whose welcome
// never came. Past it the oldest offer goes, and its key package with it
// (keyPackagePQ): a key package whose offer is gone can no longer be joined,
// sealed or not, rather than be joined without the seal it asked for.
const maxOffers = 256

type pqEngine struct {
	on bool

	mu     sync.Mutex
	offers map[[32]byte]*pqwelcome.Keys
	order  [][32]byte // oldest first
	state  map[string]PQState
	path   string // "" for an engine that stores nothing
}

func newPQ(on bool, dir string) *pqEngine {
	p := &pqEngine{on: on, offers: map[[32]byte]*pqwelcome.Keys{}, state: map[string]PQState{}}
	if dir != "" {
		p.path = filepath.Join(dir, "pq-state.json")
		if raw, err := os.ReadFile(p.path); err == nil {
			_ = json.Unmarshal(raw, &p.state)
			if p.state == nil {
				p.state = map[string]PQState{}
			}
		}
	}
	return p
}

// remember keeps the private half of a key package's offer. It returns the
// hashes of the key packages whose offers it let go to stay under maxOffers.
func (p *pqEngine) remember(kp []byte, k *pqwelcome.Keys) (dropped [][32]byte) {
	h := sha256.Sum256(kp)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.offers[h] = k
	p.order = append(p.order, h)
	for len(p.order) > maxOffers {
		delete(p.offers, p.order[0])
		dropped = append(dropped, p.order[0])
		p.order = p.order[1:]
	}
	return dropped
}

func (p *pqEngine) keysFor(kp []byte) *pqwelcome.Keys {
	h := sha256.Sum256(kp)
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.offers[h]
}

func (p *pqEngine) forget(kp []byte) {
	h := sha256.Sum256(kp)
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.offers, h)
	p.order = slices.DeleteFunc(p.order, func(x [32]byte) bool { return x == h })
}

func (p *pqEngine) get(gid GroupID) PQState {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s, ok := p.state[hex.EncodeToString(gid)]; ok {
		return s
	}
	return PQState{Why: pqWhyNoRecord}
}

// pqWriteFile writes the state file; tests swap it to make a write fail.
var pqWriteFile = writeFileDurable

// writeFileDurable replaces path with raw so that a crash leaves either the
// old file or the new one, and the new one is on disk when it returns.
func writeFileDurable(path string, raw []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	// The rename is on disk only once the directory is: a crash before that
	// may bring back the old file, so a failure here is a failed write.
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	if err := d.Sync(); err != nil {
		_ = d.Close()
		return err
	}
	return d.Close()
}

// set records a group's state and stores it. If it cannot be stored the
// record is left as it was and the error returned.
//
// The order of a record and the group it describes is what keeps a crash
// or a failed write from leaving a group called protected that is not: a
// change toward open is stored before the group moves, and the operation
// refused if it cannot be; a change toward protected is stored after, so
// that losing it leaves the group called open.
func (p *pqEngine) set(gid GroupID, s PQState) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := hex.EncodeToString(gid)
	old, had := p.state[key]
	if had && old == s {
		return nil
	}
	if s == (PQState{Why: pqWhyNoRecord}) {
		delete(p.state, key)
	} else {
		p.state[key] = s
	}
	if p.path == "" {
		return nil
	}
	err := func() error {
		raw, err := json.Marshal(p.state)
		if err != nil {
			return err
		}
		return pqWriteFile(p.path, raw)
	}()
	if err != nil {
		if had {
			p.state[key] = old
		} else {
			delete(p.state, key)
		}
		return fmt.Errorf("mls: store post-quantum state: %w", err)
	}
	return nil
}

// open marks a group open, keeping the first reason, and stores it. It
// returns the state before, for undo if the operation it precedes fails.
func (p *pqEngine) open(gid GroupID, why string) (PQState, error) {
	prev := p.get(gid)
	if prev.Protected || prev.Why == pqWhyNoRecord {
		return prev, p.set(gid, PQState{Why: why})
	}
	return prev, nil
}

// undo puts back a state open replaced, when the operation it was stored
// for did not happen: the stored group shows it did not, not merely the
// operation's error (mls.go, undoIfUnmoved). A failure leaves the group
// called open: no harm.
func (p *pqEngine) undo(gid GroupID, prev PQState) {
	_ = p.set(gid, prev)
}

// offerOf returns the offer a key package carries, or nil if it carries
// none. A key package whose leaf lists the capability must carry a
// well-formed offer under a valid signature; one that does not is an error,
// so that it is refused and never admitted without a seal.
func offerOf(kp []byte) ([]byte, error) {
	parsed, err := keypackages.UnmarshalKeyPackage(kp)
	if err != nil {
		return nil, fmt.Errorf("mls: parse key package: %w", err)
	}
	return offerOfParsed(parsed)
}

func offerOfParsed(parsed *keypackages.KeyPackage) ([]byte, error) {
	if parsed.LeafNode == nil || parsed.LeafNode.Capabilities == nil ||
		!slices.Contains(parsed.LeafNode.Capabilities.Extensions, extPQWelcome) {
		return nil, nil
	}
	var offer []byte
	for _, x := range parsed.Extensions {
		if uint16(x.Type) == extPQWelcome {
			if offer != nil {
				return nil, errors.New("mls: key package carries two offers")
			}
			offer = x.Data
		}
	}
	if offer == nil {
		return nil, errors.New("mls: key package says it takes a sealed welcome and carries no offer")
	}
	if err := pqwelcome.CheckOffer(offer); err != nil {
		return nil, fmt.Errorf("mls: key package offer: %w", err)
	}
	if err := parsed.Verify(cipherSuite); err != nil {
		return nil, fmt.Errorf("mls: key package signature: %w", err)
	}
	return offer, nil
}

// OffersPQ reports whether a key package asks for a sealed welcome.
func OffersPQ(kp []byte) bool {
	o, err := offerOf(kp)
	return err == nil && o != nil
}

// ---- the bundle ----

// A sealed welcome travels as
//
//	"CPQW" | 0x01 | len(group id)(2) | group id | n(2) |
//	n × ( SHA-256(key package)(32) | seal(1190) ) | MLS welcome
//
// An MLS message begins 0x00 0x01, so a bundle is never mistaken for one.
var bundleMagic = []byte{'C', 'P', 'Q', 'W', 0x01}

const bundleEntry = 32 + pqwelcome.SealSize

type bundle struct {
	gid     []byte
	seals   map[[32]byte][]byte
	welcome []byte
}

func (b *bundle) marshal(only *[32]byte) []byte {
	out := append([]byte(nil), bundleMagic...)
	out = binary.BigEndian.AppendUint16(out, uint16(len(b.gid)))
	out = append(out, b.gid...)
	keys := make([][32]byte, 0, len(b.seals))
	for h := range b.seals {
		if only == nil || h == *only {
			keys = append(keys, h)
		}
	}
	slices.SortFunc(keys, func(x, y [32]byte) int { return bytes.Compare(x[:], y[:]) })
	out = binary.BigEndian.AppendUint16(out, uint16(len(keys)))
	for _, h := range keys {
		out = append(out, h[:]...)
		out = append(out, b.seals[h]...)
	}
	return append(out, b.welcome...)
}

// parseBundle reads a bundle. ok is false for anything that does not begin
// with the magic; a bundle that begins with it and is cut short is an error.
func parseBundle(raw []byte) (b *bundle, ok bool, err error) {
	if !bytes.HasPrefix(raw, bundleMagic) {
		return nil, false, nil
	}
	bad := errors.New("mls: malformed sealed welcome")
	r := raw[len(bundleMagic):]
	if len(r) < 2 {
		return nil, true, bad
	}
	n := int(binary.BigEndian.Uint16(r))
	r = r[2:]
	if len(r) < n+2 || n == 0 {
		return nil, true, bad
	}
	b = &bundle{gid: append([]byte(nil), r[:n]...), seals: map[[32]byte][]byte{}}
	r = r[n:]
	count := int(binary.BigEndian.Uint16(r))
	r = r[2:]
	if count == 0 || count > maxBatchAdds || len(r) < count*bundleEntry {
		return nil, true, bad
	}
	for i := 0; i < count; i++ {
		var h [32]byte
		copy(h[:], r[:32])
		b.seals[h] = append([]byte(nil), r[32:bundleEntry]...)
		r = r[bundleEntry:]
	}
	if len(r) == 0 {
		return nil, true, bad
	}
	b.welcome = append([]byte(nil), r...)
	return b, true, nil
}

// WelcomeFor cuts a welcome AddMembers returned down to what one joiner
// needs: its own seal and the MLS welcome. A welcome that is not sealed, or
// holds no seal for that key package, is returned as it is.
func WelcomeFor(welcome, keyPackage []byte) []byte {
	b, ok, err := parseBundle(welcome)
	if !ok || err != nil {
		return welcome
	}
	h := sha256.Sum256(keyPackage)
	if _, ok := b.seals[h]; !ok || len(b.seals) == 1 {
		return welcome
	}
	return b.marshal(&h)
}

// ---- making ----

func (e *mlsEngine) keyPackagePQ(ctx context.Context) ([]byte, error) {
	k, err := pqwelcome.NewKeys()
	if err != nil {
		return nil, fmt.Errorf("mls: post-quantum offer: %w", err)
	}
	kp, err := e.c.FreshKeyPackageBytes(ctx, keypackages.WithExtension(extPQWelcome, k.Offer()))
	if err != nil {
		return nil, err
	}
	// An offer and its key package go together: the upstream client keeps
	// every pending key package, so one whose offer was let go is dropped
	// there too. joinPQ would refuse it anyway (it reads the offer from the
	// key package, not from this record); this keeps the two stores the
	// same size.
	for _, h := range e.pq.remember(kp, k) {
		e.c.DropPendingKeyPackage(h)
	}
	return kp, nil
}

// sealJoiners makes the seal for each joiner of a commit about to be made:
// a bundle that lacks only the MLS welcome. clean is whether the group was
// protected before this commit.
func (e *mlsEngine) sealJoiners(gid GroupID, kps [][]byte, offers [][]byte, epoch uint64, secret []byte, clean bool) (*bundle, error) {
	var flags byte
	if clean {
		flags = pqwelcome.FlagClean
	}
	b := &bundle{gid: gid, seals: map[[32]byte][]byte{}}
	for i, kp := range kps {
		s, err := pqwelcome.Seal(offers[i], pqwelcome.Binding{GroupID: gid, KeyPackage: kp},
			pqwelcome.Content{Epoch: epoch, Flags: flags, Secret: secret})
		if err != nil {
			return nil, fmt.Errorf("mls: seal welcome: %w", err)
		}
		b.seals[sha256.Sum256(kp)] = s
	}
	return b, nil
}

// ---- joining ----

func (e *mlsEngine) joinPQ(ctx context.Context, welcome []byte, want GroupID) (GroupID, error) {
	// A join replaces any group stored under its id, and clears what was
	// staged on it: not under a half-staged batch (commitMu).
	e.commitMu.Lock()
	defer e.commitMu.Unlock()
	inner := welcome
	b, sealed, err := parseBundle(welcome)
	if err != nil {
		return nil, err
	}
	if sealed {
		if want != nil && !bytes.Equal(b.gid, want) {
			return nil, ErrWrongGroup
		}
		inner = b.welcome
	}
	// What the seal said, for the key package the welcome turns out to be for.
	// The secrets have done their work when the join returns: the upstream
	// client keeps its own copy until it drops it, and stores none.
	opened := map[[32]byte]pqwelcome.Content{}
	defer func() {
		for _, c := range opened {
			clear(c.Secret)
		}
	}()
	jo := upstream.JoinOptions{
		ExternalPSK: func(kp []byte) ([]byte, []byte, bool) {
			if !sealed {
				return nil, nil, false
			}
			h := sha256.Sum256(kp)
			s, ok := b.seals[h]
			k := e.pq.keysFor(kp)
			if !ok || k == nil {
				return nil, nil, false
			}
			c, err := k.Open(s, pqwelcome.Binding{GroupID: b.gid, KeyPackage: kp})
			if err != nil {
				return nil, nil, false
			}
			if old, ok := opened[h]; ok {
				clear(old.Secret)
			}
			opened[h] = c
			return []byte(pqLabel), c.Secret, true
		},
	}
	var joinedKP []byte
	var after, prevState PQState
	var joinedGID, joinedAuth []byte
	wroteOpen := false
	jo.Check = func(kp []byte, g *group.Group) error {
		joinedKP = kp
		joinedGID = g.ID().AsSlice()
		joinedAuth = append([]byte(nil), g.EpochAuthenticator()...)
		prevState = e.pq.get(joinedGID)
		facts := g.JoinFacts()
		if facts == nil {
			return errors.New("mls: join: no facts about the welcome")
		}
		c, have := opened[sha256.Sum256(kp)]
		// Whether the joiner asked for a seal is read from its key package,
		// not from the record of offers: a record let go (maxOffers) or lost
		// must not turn a key package that offered into one that did not.
		offer, err := offerOf(kp)
		if err != nil {
			return err
		}
		used := false
		for _, id := range facts.PSKs {
			// The join succeeded, so the epoch was derived with the value
			// the seal gave: a wrong one fails the confirmation tag.
			if have && isSealPSK(id) && c.Epoch+1 == g.Epoch().AsUint64() {
				used = true
			}
		}
		switch {
		case used:
			after = PQState{Protected: c.Flags&pqwelcome.FlagClean != 0}
			if !after.Protected {
				after.Why = pqWhyCommitter
			}
		case offer == nil:
			after = PQState{Why: pqWhyClassical}
		case allSeal(g.TreeLeaves(), nil):
			// Not sealed, to a joiner that offered, in a group whose every
			// leaf says it seals: no honest reason. Refused.
			return ErrPQDowngrade
		default:
			// A member cannot follow a sealed join; welcomed as always.
			after = PQState{Why: pqWhyMember}
		}
		if after.Protected {
			return nil // stored after the group, below
		}
		// Open is stored before the group is, or the join refused.
		if err := e.pq.set(joinedGID, after); err != nil {
			return err
		}
		wroteOpen = true
		return nil
	}
	gid, err := e.c.JoinGroupWith(ctx, inner, want, jo)
	if err != nil {
		// The record goes back only if the group joined is shown not to be
		// stored: the error alone does not say so (mls.go, undoIfUnmoved).
		if wroteOpen {
			auth, aErr := e.c.EpochAuthenticator(context.WithoutCancel(ctx), joinedGID)
			if errors.Is(aErr, upstream.ErrGroupNotFound) ||
				(aErr == nil && len(joinedAuth) > 0 && !bytes.Equal(auth, joinedAuth)) {
				e.pq.undo(joinedGID, prevState)
			}
		}
		return nil, err
	}
	e.pq.forget(joinedKP)
	if after.Protected {
		// Lost to a crash or a failed write, the group reads open.
		_ = e.pq.set(gid, after)
	}
	return GroupID(gid), nil
}

// isSealPSK reports whether a pre-shared key id is the one a sealing commit
// names.
func isSealPSK(id group.PskID) bool {
	return schedule.PskType(id.PskType) == schedule.PskTypeExternal && string(id.ID) == pqLabel
}

// allSeal reports whether every leaf, but the one at except if given, says
// its device seals. An empty tree does not.
func allSeal(leaves []group.TreeLeaf, except *uint32) bool {
	n := 0
	for _, l := range leaves {
		if except != nil && uint32(l.Index) == *except {
			continue
		}
		if !slices.Contains(l.Extensions, extPQWelcome) {
			return false
		}
		n++
	}
	return n > 0 || except != nil
}

// canSeal reports whether a commit made here now may be sealed: every other
// member's device can follow it.
func (e *mlsEngine) canSeal(ctx context.Context, gid GroupID) bool {
	leaves, err := e.c.TreeLeaves(ctx, gid)
	if err != nil {
		return false
	}
	own, err := e.c.OwnLeafIndex(ctx, gid)
	if err != nil {
		return false
	}
	return allSeal(leaves, &own)
}

// AdmissionBatches sorts key packages into the commits they can share: one
// welcome serves every joiner of a commit, and a joiner from an older build
// cannot read a sealed one. It returns indexes into kps; when the group
// cannot seal, or the key packages are all of one kind, that is one batch.
func (e *mlsEngine) AdmissionBatches(ctx context.Context, gid GroupID, kps [][]byte) [][]int {
	all := make([]int, len(kps))
	for i := range kps {
		all[i] = i
	}
	if !e.pq.on || len(kps) < 2 || !e.canSeal(ctx, gid) {
		return [][]int{all}
	}
	var sealed, plain []int
	for i, kp := range kps {
		if OffersPQ(kp) {
			sealed = append(sealed, i)
		} else {
			plain = append(plain, i)
		}
	}
	if len(sealed) == 0 || len(plain) == 0 {
		return [][]int{all}
	}
	return [][]int{sealed, plain}
}

// ---- commits from others ----

// judgeCommit is what a member makes of a commit it has just followed, from
// the tree it moved from and the group as it stands after, before anything
// is stored. It returns ErrPQDowngrade for a commit to refuse, or the reason
// to mark the group open ("" for none).
//
// The commit has been decrypted and its proposals resolved, so a private
// commit, a proposal by reference and an external join are judged like any
// other. A new leaf counts as a join whatever brought it: an Add, or a leaf
// at an index that was empty, or held another key, before. A join is sealed
// only if the epoch was derived with the sealing key; anything that cannot
// show that is a classical join.
//
// The sealing key covers only the joiners it was sealed to, which are the
// key packages the commit adds, and only those that asked for a seal could
// open one. So a sealed commit protects its joins only when every new leaf
// came in by an Add and lists the capability; any other new leaf (an Add
// without the capability, or a leaf that arrived some other way) was not
// sealed to, and the group is open.
func judgeCommit(before []group.TreeLeaf, g *group.Group) (string, error) {
	facts := g.LastCommit()
	joined, offered, sealed := false, false, false
	unsealedJoin := false // a joiner no seal could have reached
	added := map[string]bool{}
	if facts != nil {
		for _, id := range facts.PSKs {
			if isSealPSK(id) {
				sealed = true
			}
		}
		for i, exts := range facts.AddExtensions {
			joined = true
			// The capability alone counts: a key package that lists it and
			// carries a broken offer was not sealed to either.
			if slices.Contains(exts, extPQWelcome) {
				offered = true
			} else {
				unsealedJoin = true
			}
			if i < len(facts.AddSignatureKeys) {
				added[string(facts.AddSignatureKeys[i])] = true
			}
		}
	}
	was := map[group.LeafNodeIndex][]byte{}
	for _, l := range before {
		was[l.Index] = l.SignatureKey
	}
	for _, l := range g.TreeLeaves() {
		if k, ok := was[l.Index]; ok && bytes.Equal(k, l.SignatureKey) {
			continue
		}
		joined = true
		if slices.Contains(l.Extensions, extPQWelcome) {
			offered = true
		} else {
			unsealedJoin = true
		}
		if !added[string(l.SignatureKey)] {
			unsealedJoin = true
		}
	}
	switch {
	case !joined:
		return "", nil
	case sealed && !unsealedJoin:
		return "", nil
	case sealed:
		return pqWhyClassical, nil
	case offered && allSeal(before, nil):
		// Every member could have followed a sealed join, the joiner
		// asked for one, and the commit is not sealed.
		return "", ErrPQDowngrade
	case offered:
		return pqWhyMember, nil
	default:
		return pqWhyClassical, nil
	}
}

// PQ reports a group's standing (PQState).
func (e *mlsEngine) PQ(ctx context.Context, gid GroupID) (PQState, error) {
	if _, err := e.c.Epoch(ctx, gid); err != nil {
		return PQState{}, fmt.Errorf("mls: epoch: %w", err)
	}
	if !e.pq.on {
		return PQState{Why: pqWhyNoRecord}, nil
	}
	return e.pq.get(gid), nil
}
