// Package secrettree implements the MLS Secret Tree according to RFC 9420 §9.
//
// The secret tree is derived from the encryption_secret (from the key schedule, RFC §8)
// and is used to derive encryption keys and nonces for application and handshake messages.
//
// RFC 9420 §9:
//
//	Each leaf in the tree corresponds to a group member. Each leaf maintains
//	two independent ratchets:
//	  - handshake_ratchet: for Proposal and Commit messages
//	  - application_ratchet: for ApplicationData messages
//
// From these ratchets, per-generation keys and nonces are derived:
//   - application_key[j], application_nonce[j]
//   - handshake_key[j], handshake_nonce[j]
package secrettree

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/thomas-vilte/mls-go/ciphersuite"
	"github.com/thomas-vilte/mls-go/internal/tls"
)

// Tree represents the secret tree for a group epoch as defined in RFC 9420 §9.
//
// The tree is rooted at the encryption_secret and derives leaf secrets for
// each group member. Each leaf maintains independent ratchets for handshake
// and application messages.
//
// RFC 9420 §9, Figure 25:
//
//	encryption_secret
//	    │
//	    ├─► Leaf 0 ──► ratchets for member 0
//	    ├─► Leaf 1 ──► ratchets for member 1
//	    └─► ...
//
// Concord change (see THIRD-PARTY-NOTICES.md): the tree follows the deletion
// schedule of RFC 9420 §9.2. It used to keep encryption_secret, and every
// leaf_secret it had derived, for the whole epoch, in memory and in the
// stored state. Whoever read that state could derive every sender's ratchet
// from generation 0 and open every message of the epoch, however long ago it
// was sent; in a group whose membership does not change the epoch is the
// group's whole life. Now a node's secret is deleted as soon as its two
// children are derived, and a leaf_secret as soon as its two ratchet roots
// are. What is held is the secrets of subtrees nobody has sent from yet
// (nodes) and each sender's ratchet at its current generation (leafCache):
// enough for every message still to come, and for none that has been read.
type Tree struct {
	cs ciphersuite.CipherSuite
	// nodes holds the secret of every subtree not yet expanded, by its path
	// from the root: "" is encryption_secret itself, and each further
	// character is a step 'l' or 'r'. A leaf's path that is present holds
	// that leaf's leaf_secret, not yet used.
	nodes map[string]*ciphersuite.Secret
	// epochID names the epoch this tree belongs to (the hash of its
	// encryption_secret, which opens nothing). The out-of-order window is
	// matched to its epoch by it (pastsecrets.go).
	epochID    [32]byte
	leafCount  uint32
	generation uint64
	leafCache  map[uint32]*LeafSecret // persisted per-leaf ratchet state
}

// LeafSecret holds the per-leaf ratchet state as defined in RFC 9420 §9.1.
//
// Each leaf maintains two separate ratchets for message type separation:
//   - handshakeRatchetSecret: for Proposal and Commit messages (handshake)
//   - applicationRatchetSecret: for ApplicationData messages (application)
//
// RFC 9420 §9.1 separates handshake and application ratchets so that compromising
// application keys does not affect handshake security.
//
// RFC 9420 §9.1, Figure 26:
//
//	leaf_secret
//	    │
//	    ├─ HKDF-Expand-Label("handshake") ──► handshake_ratchet_root
//	    │                                      │
//	    │                                      ├─ gen 0: key[0], nonce[0]
//	    │                                      ├─ gen 1: key[1], nonce[1]
//	    │                                      └─ ...
//	    │
//	    └─ HKDF-Expand-Label("application") ──► application_ratchet_root
//	                                           │
//	                                           ├─ gen 0: key[0], nonce[0]
//	                                           ├─ gen 1: key[1], nonce[1]
//	                                           └─ ...
//
// The ratchet advances forward-only (generation increases monotonically).
// To move to generation G, call ratchetTo(G) or use Advance() for sequential steps.
// cachedGenSecret holds the ratchet secrets for a past generation to support
// out-of-order message decryption (RFC 9420 §9.2).
type cachedGenSecret struct {
	application *ciphersuite.Secret
	handshake   *ciphersuite.Secret
}

// LeafState holds the serializable per-leaf ratchet state.
type LeafState struct {
	Generation     uint64 `json:"generation"`
	SequenceNumber uint64 `json:"sequence_number"`
	// LeafSecret is read from states written before the deletion schedule
	// and never written: it re-derives the leaf's ratchets from generation 0.
	LeafSecret        []byte `json:"leaf_secret,omitempty"`
	ApplicationSecret []byte `json:"application_secret"`
	HandshakeSecret   []byte `json:"handshake_secret"`
}

// TreeState holds the full serializable state of a Tree, including per-leaf ratchet
// positions. Used by MarshalFull/UnmarshalFull to persist and restore the tree without
// nonce reuse on application messages.
type TreeState struct {
	// EncryptionSecret is read from states written before the deletion
	// schedule and never written (see Tree).
	EncryptionSecret []byte `json:"encryption_secret,omitempty"`
	// Nodes are the secrets of the subtrees not yet expanded, by path, and
	// EpochID the tree's epoch name. A state that has EpochID is in the
	// current form, whether or not any node is left.
	Nodes      map[string][]byte    `json:"nodes,omitempty"`
	EpochID    []byte               `json:"epoch_id,omitempty"`
	LeafCount  uint32               `json:"leaf_count"`
	Generation uint64               `json:"generation"`
	LeafStates map[uint32]LeafState `json:"leaf_states,omitempty"`
}

// maxCachedGenerations is the maximum number of past generations to retain
// for out-of-order delivery. RFC 9420 §9.2 leaves this as a local decision.
const maxCachedGenerations = 2048

// MaxGenerationJump is how far ahead of a leaf's current generation a frame
// may name its own: 2^20 ratchet steps, about a second of HKDF. A frame
// further ahead is refused before any key is derived.
const MaxGenerationJump = 1 << 20

// ErrGenerationTooFar is a frame whose generation is beyond MaxGenerationJump.
// It never becomes readable, so callers drop it instead of retrying it.
var ErrGenerationTooFar = errors.New("secrettree: generation too far ahead")

// LeafSecret tracks the per-leaf secret ratchets used for message protection.
type LeafSecret struct {
	cs                       ciphersuite.CipherSuite
	leafIndex                uint32
	generation               uint64 // current ratchet generation (both ratchets stay in sync)
	handshakeRatchetSecret   *ciphersuite.Secret
	applicationRatchetSecret *ciphersuite.Secret
	sequenceNumber           uint64 // message counter (separate from ratchet generation)
	// secretCache retains ratchet secrets for past generations to support
	// out-of-order decryption. Entries are evicted when the cache exceeds
	// maxCachedGenerations to bound memory usage.
	secretCache map[uint32]*cachedGenSecret
	// usedApplicationGenerations / usedHandshakeGenerations track which generations
	// have already been decrypted per ratchet type. RFC 9420 §9.2 requires replay
	// protection, and the two ratchets are independent (each starts at generation 0),
	// so they must be tracked separately to avoid false replay errors when e.g. a
	// handshake message and an application message both use generation 0.
	usedApplicationGenerations map[uint32]struct{}
	usedHandshakeGenerations   map[uint32]struct{}
}

// NewTree creates a new secret tree from an encryption secret and cipher suite.
//
// The encryption_secret is derived from the key schedule (RFC 9420 §8) using:
//
//	encryption_secret = DeriveSecret(epoch_secret, "encryption")
//
// The tree initializes with generation 0 and creates leaf secrets on-demand
// when LeafForIndex is called.
//
// Parameters:
//   - encryptionSecret: The root secret from the key schedule (MUST NOT be nil)
//   - leafCount: Number of leaves (group members) in the tree (MUST be > 0)
//   - cs: Cipher suite for HKDF operations
//
// Returns an error if encryptionSecret is nil or leafCount is zero.
func NewTree(encryptionSecret *ciphersuite.Secret, leafCount uint32, cs ciphersuite.CipherSuite) (*Tree, error) {
	if encryptionSecret == nil {
		return nil, fmt.Errorf("encryption_secret is nil")
	}
	if leafCount == 0 {
		return nil, fmt.Errorf("leaf_count must be > 0")
	}
	return newTreeFromRoot(encryptionSecret.Clone(), leafCount, 0, cs), nil
}

// newTreeFromRoot builds a tree that holds only its root, which becomes the
// tree's own: the caller passes a copy.
func newTreeFromRoot(root *ciphersuite.Secret, leafCount uint32, generation uint64, cs ciphersuite.CipherSuite) *Tree {
	return &Tree{
		cs:         cs,
		nodes:      map[string]*ciphersuite.Secret{"": root},
		epochID:    sha256.Sum256(root.AsSlice()),
		leafCount:  leafCount,
		generation: generation,
		leafCache:  make(map[uint32]*LeafSecret),
	}
}

// LeafCount returns the number of leaves in the tree.
func (t *Tree) LeafCount() uint32 { return t.leafCount }

// Generation returns the current epoch generation of the tree.
func (t *Tree) Generation() uint64 { return t.generation }

// IncrementGeneration increments the epoch generation counter.
func (t *Tree) IncrementGeneration() { t.generation++ }

// LeafForIndex returns a LeafSecret for the given leaf index (RFC 9420 §9, Figure 25).
// Each call creates a fresh LeafSecret starting at ratchet generation t.generation.
// The leaf secret is derived as:
//
//	leaf_secret = NavigateTree(encryption_secret, leaf_index)
//	handshake_ratchet = DeriveSecret(leaf_secret, "handshake")
//	application_ratchet = DeriveSecret(leaf_secret, "application")
//
// For single-member groups (leafCount == 1), the encryption_secret itself
// is used as the leaf_secret (no tree navigation needed).
//
// Parameters:
//   - leafIndex: The index of the leaf (0 <= leafIndex < leafCount)
//
// Returns an error if leafIndex is out of range.
func (t *Tree) LeafForIndex(leafIndex uint32) (*LeafSecret, error) {
	if leafIndex >= t.leafCount {
		return nil, fmt.Errorf("leaf index %d out of range [0, %d)", leafIndex, t.leafCount)
	}

	// Return cached leaf if available — preserves ratchet state (generation,
	// sequenceNumber) across successive encrypt/decrypt calls on the same leaf.
	if ls, ok := t.leafCache[leafIndex]; ok {
		return ls, nil
	}

	// The leaf_secret is taken out of the tree, with every node above it
	// (takeLeafSecret), and deleted below once its two ratchet roots exist.
	leafSecret, err := t.takeLeafSecret(leafIndex)
	if err != nil {
		return nil, err
	}
	defer leafSecret.SecureZero()

	// RFC 9420 §9, Figure 26: derive two ratchet roots from leaf_secret
	handshakeRatchetSecret, err := leafSecret.DeriveSecret(t.cs, "handshake")
	if err != nil {
		return nil, fmt.Errorf("deriving handshake ratchet secret: %w", err)
	}

	applicationRatchetSecret, err := leafSecret.DeriveSecret(t.cs, "application")
	if err != nil {
		return nil, fmt.Errorf("deriving application ratchet secret: %w", err)
	}

	// Advance both ratchets to the tree's current epoch generation.
	ls := &LeafSecret{
		cs:                       t.cs,
		leafIndex:                leafIndex,
		generation:               0,
		handshakeRatchetSecret:   handshakeRatchetSecret,
		applicationRatchetSecret: applicationRatchetSecret,
		sequenceNumber:           0,
	}
	if err := ls.ratchetTo(uint32(t.generation)); err != nil {
		return nil, fmt.Errorf("advancing to epoch generation %d: %w", t.generation, err)
	}
	t.leafCache[leafIndex] = ls
	return ls, nil
}

// MarshalFull exports the full persisted state of the secret tree, including
// initialized per-leaf ratchet state. Past-generation caches are intentionally
// excluded to preserve forward secrecy.
func (t *Tree) MarshalFull() *TreeState {
	if t == nil {
		return nil
	}

	state := &TreeState{
		EpochID:    append([]byte(nil), t.epochID[:]...),
		LeafCount:  t.leafCount,
		Generation: t.generation,
		LeafStates: make(map[uint32]LeafState, len(t.leafCache)),
	}
	if len(t.nodes) > 0 {
		state.Nodes = make(map[string][]byte, len(t.nodes))
		for path, secret := range t.nodes {
			state.Nodes[path] = cloneSecretBytes(secret)
		}
	}

	for leafIndex, leaf := range t.leafCache {
		if leaf == nil {
			continue
		}
		state.LeafStates[leafIndex] = LeafState{
			Generation:        leaf.generation,
			SequenceNumber:    leaf.sequenceNumber,
			ApplicationSecret: cloneSecretBytes(leaf.applicationRatchetSecret),
			HandshakeSecret:   cloneSecretBytes(leaf.handshakeRatchetSecret),
		}
	}

	if len(state.LeafStates) == 0 {
		state.LeafStates = nil
	}

	return state
}

// deriveLeafSecret derives the leaf secret for a given leaf index using
// RFC 9420 §9 tree navigation on a left-balanced binary tree.
//
// The algorithm navigates from the root to the target leaf by repeatedly
// dividing the tree in half:
//   - If target leaf is in the left half (pos < 2^k): derive with "left" label
//   - If target leaf is in the right half: derive with "right" label and adjust position
//
// This produces a unique path for each leaf, ensuring leaf isolation:
//
//	Example: 8 leaves, reaching leaf 5
//	Root ──► "right" (pos=5 >= 4) ──► "right" (pos=1 >= 2) ──► "left" (pos=1 < 2) ──► Leaf 5
//
// Why left-balanced? This structure minimizes tree depth for any N, ensuring
// O(log N) HKDF operations to reach any leaf.
//
// Parameters:
//   - leafIndex: Target leaf index (0-based)
//
// Returns the derived leaf secret.
func (t *Tree) deriveLeafSecret(leafIndex uint32) *ciphersuite.Secret {
	secret, err := t.takeLeafSecret(leafIndex)
	if err != nil {
		return nil
	}
	return secret
}

// leafPath is the path from the root to a leaf: one 'l' or 'r' per level.
func (t *Tree) leafPath(leafIndex uint32) string {
	var path []byte
	n, pos := t.leafCount, leafIndex
	for n > 1 {
		k := prevPow2(n) // largest power-of-2 strictly less than n
		if pos < k {
			path = append(path, 'l')
			n = k
		} else {
			path = append(path, 'r')
			pos -= k
			n -= k
		}
	}
	return string(path)
}

// ErrLeafSecretConsumed is a leaf whose leaf_secret was already taken and
// whose ratchet state is not in the tree: nothing can derive it again.
var ErrLeafSecretConsumed = errors.New("secrettree: leaf secret already consumed")

// takeLeafSecret removes a leaf's leaf_secret from the tree and returns it.
// It walks down from the deepest node still held on the leaf's path; at each
// step both children are derived and kept and the parent is deleted (RFC
// 9420 §9.2), so afterwards nothing in the tree derives this leaf_secret.
// The caller deletes what it is given.
func (t *Tree) takeLeafSecret(leafIndex uint32) (*ciphersuite.Secret, error) {
	if leafIndex >= t.leafCount {
		return nil, fmt.Errorf("leaf index %d out of range [0, %d)", leafIndex, t.leafCount)
	}
	path := t.leafPath(leafIndex)
	at := -1
	for i := len(path); i >= 0; i-- {
		if _, ok := t.nodes[path[:i]]; ok {
			at = i
			break
		}
	}
	if at < 0 {
		return nil, ErrLeafSecretConsumed
	}
	nh := t.cs.HashLength()
	for ; at < len(path); at++ {
		parent := t.nodes[path[:at]]
		left, err := parent.KdfExpandLabel("tree", []byte("left"), nh)
		if err != nil {
			return nil, fmt.Errorf("deriving tree node: %w", err)
		}
		right, err := parent.KdfExpandLabel("tree", []byte("right"), nh)
		if err != nil {
			left.SecureZero()
			return nil, fmt.Errorf("deriving tree node: %w", err)
		}
		t.nodes[path[:at]+"l"] = left
		t.nodes[path[:at]+"r"] = right
		parent.SecureZero()
		delete(t.nodes, path[:at])
	}
	secret := t.nodes[path]
	delete(t.nodes, path)
	return secret, nil
}

// prevPow2 returns the largest power of 2 strictly less than n (n > 1).
func prevPow2(n uint32) uint32 {
	p := uint32(1)
	for p*2 < n {
		p *= 2
	}
	return p
}

// ratchetTo advances both ratchets (handshake and application) to the target generation.
//
// This is the core forward secrecy mechanism. The ratchet evolves as:
//
//	ratchet_secret[j+1] = HKDF-Expand-Label(ratchet_secret[j], "secret", j, Nh)
//
// where j is the current generation and Nh is the hash output length (32 for SHA-256).
//
// RFC 9420 §9.1, Figure 27:
//
//	ratchet[0] ──► Derive("secret", 0) ──► ratchet[1]
//	                                          │
//	                                          ├─► key[1], nonce[1]
//	                                          │
//	                                          └─► Derive("secret", 1) ──► ratchet[2]
//	                                                                        │
//	                                                                        └─► key[2], nonce[2]
//
// Forward secrecy: Once advanced from generation j to j+1, the secrets for
// generation j are irrecoverably lost (unless explicitly retained).
//
// Parameters:
//   - gen: Target generation (MUST be >= current generation)
//
// Returns an error if gen < current generation (can't go backwards).
// This is a no-op if already at the target generation.
func (ls *LeafSecret) ratchetTo(gen uint32) error {
	// A frame names its own generation, so a member can name 2^32-1 and make
	// the receiver run the ratchet four billion steps (about an hour of HKDF,
	// under the group's lock) before the AEAD fails. No honest sender gets
	// that far ahead of what a receiver has seen.
	if uint64(gen) > ls.generation+MaxGenerationJump {
		return fmt.Errorf("%w: %d is %d past the current %d", ErrGenerationTooFar, gen, uint64(gen)-ls.generation, ls.generation)
	}
	if uint64(gen) < ls.generation {
		// Past generation: must be in the cache for out-of-order decryption.
		if _, ok := ls.secretCache[gen]; ok {
			return nil // cached — key derivation will use secretCache[gen]
		}
		return fmt.Errorf("generation %d already advanced past (current: %d)", gen, ls.generation)
	}
	nh := ls.cs.HashLength()
	for ls.generation < uint64(gen) {
		g := uint32(ls.generation)
		genBytes := uint32ToBytes(g)

		next, err := ls.applicationRatchetSecret.KdfExpandLabel("secret", genBytes, nh)
		if err != nil {
			return fmt.Errorf("advance application ratchet (gen %d): %w", g, err)
		}
		nextHs, err := ls.handshakeRatchetSecret.KdfExpandLabel("secret", genBytes, nh)
		if err != nil {
			next.SecureZero()
			return fmt.Errorf("advance handshake ratchet (gen %d): %w", g, err)
		}

		// Cache secrets at generation g before advancing, for out-of-order delivery.
		if ls.secretCache == nil {
			ls.secretCache = make(map[uint32]*cachedGenSecret)
		}
		if len(ls.secretCache) < maxCachedGenerations {
			// Clone secrets before zeroing so cache holds the gen-g value.
			ls.secretCache[g] = &cachedGenSecret{
				application: ls.applicationRatchetSecret.Clone(),
				handshake:   ls.handshakeRatchetSecret.Clone(),
			}
		}

		ls.applicationRatchetSecret.SecureZero() // RFC §9.2: delete consumed secret
		ls.applicationRatchetSecret = next
		ls.handshakeRatchetSecret.SecureZero() // RFC §9.2: delete consumed secret
		ls.handshakeRatchetSecret = nextHs

		ls.generation++
	}
	return nil
}

// Advance ratchets both secrets (handshake and application) one step forward,
// providing forward secrecy.
//
// After Advance, secrets for the previous generation are overwritten and irrecoverable.
//
// RFC 9420 §9.1:
//
//	After sending a message with generation j, the sender SHOULD advance
//	the ratchet to generation j+1 and delete the secrets for generation j.
func (ls *LeafSecret) Advance() error {
	return ls.ratchetTo(uint32(ls.generation) + 1)
}

// CurrentGeneration returns the current ratchet generation.
func (ls *LeafSecret) CurrentGeneration() uint32 {
	return uint32(ls.generation)
}

// ApplicationKey derives the application content key for generation gen.
//
// RFC 9420 §9.1:
//
//	application_key[j] = HKDF-Expand-Label(
//	    application_ratchet_secret[j],
//	    "key",
//	    j,
//	    AEAD.Nk  // 16 bytes for AES-128-GCM
//	)
//
// The generation index j is included in the derivation to ensure that
// different generations produce different keys even if the ratchet state
// is somehow duplicated.
//
// Parameters:
//   - gen: Target generation (will advance ratchet if needed)
//
// Returns the 16-byte application encryption key, or an error if derivation fails.
func (ls *LeafSecret) ApplicationKey(generation uint32) ([]byte, error) {
	if err := ls.ratchetTo(generation); err != nil {
		return nil, err
	}
	secret := ls.applicationRatchetSecret
	if uint64(generation) < ls.generation {
		if cached, ok := ls.secretCache[generation]; ok {
			if cached.application == nil {
				return nil, fmt.Errorf("generation %d already used for leaf %d", generation, ls.leafIndex)
			}
			secret = cached.application
		} else {
			return nil, fmt.Errorf("application key for generation %d not in cache", generation)
		}
	}
	key, err := secret.KdfExpandLabel("key", uint32ToBytes(generation), ls.cs.AEADKeyLength())
	if err != nil {
		return nil, fmt.Errorf("deriving application key: %w", err)
	}
	return key.AsSlice(), nil
}

// ApplicationNonce derives the application content nonce for generation gen.
//
// RFC 9420 §9.1:
//
//	application_nonce[j] = HKDF-Expand-Label(
//	    application_ratchet_secret[j],
//	    "nonce",
//	    j,
//	    AEAD.Nn  // 12 bytes for GCM
//	)
//
// Parameters:
//   - gen: Target generation (will advance ratchet if needed)
//
// Returns the 12-byte nonce for AES-GCM encryption, or an error if derivation fails.
func (ls *LeafSecret) ApplicationNonce(generation uint32) ([]byte, error) {
	if err := ls.ratchetTo(generation); err != nil {
		return nil, err
	}
	secret := ls.applicationRatchetSecret
	if uint64(generation) < ls.generation {
		if cached, ok := ls.secretCache[generation]; ok {
			if cached.application == nil {
				return nil, fmt.Errorf("generation %d already used for leaf %d", generation, ls.leafIndex)
			}
			secret = cached.application
		} else {
			return nil, fmt.Errorf("application nonce for generation %d not in cache", generation)
		}
	}
	nonce, err := secret.KdfExpandLabel("nonce", uint32ToBytes(generation), ls.cs.AEADNonceLength())
	if err != nil {
		return nil, fmt.Errorf("deriving application nonce: %w", err)
	}
	return nonce.AsSlice(), nil
}

// HandshakeKey derives the handshake content key for generation gen.
//
// RFC 9420 §9.1:
//
//	handshake_key[j] = HKDF-Expand-Label(
//	    handshake_ratchet_secret[j],
//	    "key",
//	    j,
//	    AEAD.Nk  // 16 bytes for AES-128-GCM
//	)
//
// This key is used for encrypting Proposal and Commit messages (handshake).
// It is derived from a separate ratchet than application keys to ensure
// isolation between handshake and application message security.
//
// Parameters:
//   - gen: Target generation (will advance ratchet if needed)
//
// Returns the 16-byte handshake encryption key, or an error if derivation fails.
func (ls *LeafSecret) HandshakeKey(generation uint32) ([]byte, error) {
	if err := ls.ratchetTo(generation); err != nil {
		return nil, err
	}
	secret := ls.handshakeRatchetSecret
	if uint64(generation) < ls.generation {
		if cached, ok := ls.secretCache[generation]; ok {
			secret = cached.handshake
		} else {
			return nil, fmt.Errorf("handshake key for generation %d not in cache", generation)
		}
	}
	key, err := secret.KdfExpandLabel("key", uint32ToBytes(generation), ls.cs.AEADKeyLength())
	if err != nil {
		return nil, fmt.Errorf("deriving handshake key: %w", err)
	}
	return key.AsSlice(), nil
}

// HandshakeNonce derives the handshake content nonce for generation gen.
//
// RFC 9420 §9.1:
//
//	handshake_nonce[j] = HKDF-Expand-Label(
//	    handshake_ratchet_secret[j],
//	    "nonce",
//	    j,
//	    AEAD.Nn  // 12 bytes for GCM
//	)
//
// Parameters:
//   - gen: Target generation (will advance ratchet if needed)
//
// Returns the 12-byte nonce for handshake message encryption, or an error if derivation fails.
func (ls *LeafSecret) HandshakeNonce(generation uint32) ([]byte, error) {
	if err := ls.ratchetTo(generation); err != nil {
		return nil, err
	}
	secret := ls.handshakeRatchetSecret
	if uint64(generation) < ls.generation {
		if cached, ok := ls.secretCache[generation]; ok {
			secret = cached.handshake
		} else {
			return nil, fmt.Errorf("handshake nonce for generation %d not in cache", generation)
		}
	}
	nonce, err := secret.KdfExpandLabel("nonce", uint32ToBytes(generation), ls.cs.AEADNonceLength())
	if err != nil {
		return nil, fmt.Errorf("deriving handshake nonce: %w", err)
	}
	return nonce.AsSlice(), nil
}

// EncryptionKey derives a content encryption key for generation seqNum using
// the application ratchet.
//
// This is a convenience method that delegates to ApplicationKey for backward
// compatibility with the framing package interface.
//
// Note: RFC 9420 §9 distinguishes handshake vs application ratchets by content_type.
// This method always uses the application ratchet. For handshake messages, use
// HandshakeKey directly.
//
// Parameters:
//   - seqNum: Sequence number (used as generation index)
//
// Returns the 16-byte encryption key, or an error if derivation fails.
func (ls *LeafSecret) EncryptionKey(seqNum uint64) ([]byte, error) {
	return ls.ApplicationKey(uint32(seqNum))
}

// Nonce derives a content encryption nonce for generation seqNum using
// the application ratchet.
//
// This is a convenience method that delegates to ApplicationNonce for backward
// compatibility with the framing package interface.
//
// Parameters:
//   - seqNum: Sequence number (used as generation index)
//
// Returns the 12-byte nonce for AES-GCM, or an error if derivation fails.
func (ls *LeafSecret) Nonce(seqNum uint64) ([]byte, error) {
	return ls.ApplicationNonce(uint32(seqNum))
}

// maxAEADSequence is the maximum AEAD nonce counter for AES-GCM (2^32 − 1).
// Exceeding this risks nonce reuse per NIST SP 800-38D and RFC 9420 §15.2.
const maxAEADSequence uint64 = (1 << 32) - 1

// IsSequenceExhausted reports whether the next send would exceed the AEAD
// nonce limit, which would cause nonce reuse and break security guarantees.
// Callers must advance the epoch (commit) before sending if this returns true.
func (ls *LeafSecret) IsSequenceExhausted() bool {
	return ls.sequenceNumber > maxAEADSequence
}

// NextSequenceNumber returns the current sequence number and increments it.
func (ls *LeafSecret) NextSequenceNumber() uint64 {
	seq := ls.sequenceNumber
	ls.sequenceNumber++
	return seq
}

// MarkGenerationUsed records that generation gen has been consumed for decryption
// on the given ratchet (handshake=true or application=false).
// Returns an error if the generation was already used on that ratchet (replay detected).
// RFC 9420 §9.2: receivers MUST NOT accept a message with a generation that was
// already processed. The two ratchets are independent, so their replay windows
// are tracked separately.
func (ls *LeafSecret) MarkGenerationUsed(gen uint32, handshake bool) error {
	if handshake {
		if ls.usedHandshakeGenerations == nil {
			ls.usedHandshakeGenerations = make(map[uint32]struct{})
		}
		if _, already := ls.usedHandshakeGenerations[gen]; already {
			return fmt.Errorf("replay detected: generation %d already processed for leaf %d (handshake)", gen, ls.leafIndex)
		}
		ls.usedHandshakeGenerations[gen] = struct{}{}
	} else {
		if ls.usedApplicationGenerations == nil {
			ls.usedApplicationGenerations = make(map[uint32]struct{})
		}
		if _, already := ls.usedApplicationGenerations[gen]; already {
			return fmt.Errorf("replay detected: generation %d already processed for leaf %d", gen, ls.leafIndex)
		}
		ls.usedApplicationGenerations[gen] = struct{}{}
		ls.ConsumeApplication(gen)
	}
	return nil
}

// Concord addition (see THIRD-PARTY-NOTICES.md).
//
// ConsumeApplication is called once generation gen's application message has
// been sealed by its sender or opened by a receiver, after its key and nonce
// were derived. It deletes the application ratchet secret of gen.
//
// ratchetTo stops AT the generation it is asked for, so without this the
// secret of the last message sent or read stayed the ratchet's current one,
// in memory and in the stored state, until the next message from that sender
// moved the ratchet on. A copy of the stored state opened that message, and a
// device that restarted took a replay of it (the record of used generations
// is kept in memory only). RFC 9420 9.2: a key is deleted as soon as it has
// been used.
//
// If gen is the current generation the ratchet moves one step, exactly as
// the next message would move it: the handshake secret of gen goes to the
// in-memory window like that of any generation moved past, and the
// application secret of gen is zeroed there. If gen is a past generation
// read late from the window, its application secret is zeroed in place.
func (ls *LeafSecret) ConsumeApplication(gen uint32) {
	if uint64(gen) == ls.generation && gen != ^uint32(0) {
		if err := ls.ratchetTo(gen + 1); err != nil {
			return
		}
	}
	if cached, ok := ls.secretCache[gen]; ok && cached.application != nil {
		cached.application.SecureZero()
		cached.application = nil
	}
}

// SetSequenceNumber sets the sequence number.
func (ls *LeafSecret) SetSequenceNumber(seq uint64) {
	ls.sequenceNumber = seq
}

// DeleteLeaf zeroes all ratchet secrets for a removed or destroyed leaf (RFC 9420 §9.2).
//
// RFC 9420 §9.2 (Deletion Schedule):
//
//	When a member leaves the group (or is removed), the secrets for that
//	member's leaf SHOULD be deleted to prevent decryption of future messages.
//
// After DeleteLeaf, the leaf cannot be used to encrypt or decrypt messages.
// Any subsequent key derivation will use zeroed secrets and produce invalid keys.
func (ls *LeafSecret) DeleteLeaf() {
	if ls.handshakeRatchetSecret != nil {
		ls.handshakeRatchetSecret.SecureZero()
		ls.handshakeRatchetSecret = nil
	}
	if ls.applicationRatchetSecret != nil {
		ls.applicationRatchetSecret.SecureZero()
		ls.applicationRatchetSecret = nil
	}
	for _, cached := range ls.secretCache {
		if cached.application != nil {
			cached.application.SecureZero()
		}
		if cached.handshake != nil {
			cached.handshake.SecureZero()
		}
	}
	ls.secretCache = nil
	ls.sequenceNumber = 0
}

// Encrypt encrypts plaintext for the given sequence number using the application ratchet.
//
// RFC 9420 §9.1:
//
//	ciphertext = AEAD-Seal(application_key[seqNum], application_nonce[seqNum], plaintext, aad)
//
//nolint:gocritic // Keep separate []byte parameters for clarity
func (ls *LeafSecret) Encrypt(plaintext []byte, aad []byte, seqNum uint64) ([]byte, error) {
	key, err := ls.ApplicationKey(uint32(seqNum))
	if err != nil {
		return nil, fmt.Errorf("getting encryption key: %w", err)
	}
	nonce, err := ls.ApplicationNonce(uint32(seqNum))
	if err != nil {
		return nil, fmt.Errorf("getting nonce: %w", err)
	}
	return ciphersuite.EncryptWithCipherSuite(key, nonce, plaintext, aad, ls.cs)
}

// Decrypt decrypts a message for the given sequence number using the application ratchet.
//   - seqNum: Sequence number for key/nonce derivation
//
// Returns the decrypted plaintext, or an error if decryption fails (e.g., wrong key,
// tampered ciphertext, or mismatched AAD).
//
// RFC 9420 §9.1:
//
//	plaintext = AEAD-Open(application_key[seqNum], application_nonce[seqNum], ciphertext, aad)
//
//nolint:gocritic // Keep separate []byte parameters for clarity
func (ls *LeafSecret) Decrypt(ciphertext []byte, aad []byte, seqNum uint64) ([]byte, error) {
	key, err := ls.ApplicationKey(uint32(seqNum))
	if err != nil {
		return nil, fmt.Errorf("getting encryption key: %w", err)
	}
	nonce, err := ls.ApplicationNonce(uint32(seqNum))
	if err != nil {
		return nil, fmt.Errorf("getting nonce: %w", err)
	}
	return ciphersuite.DecryptWithCipherSuite(key, nonce, ciphertext, aad, ls.cs)
}

// Helper functions

func uint32ToBytes(v uint32) []byte {
	return []byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}
}

// Marshal serializes the tree state to TLS presentation language format.
//
// The serialized format is:
//
//	struct {
//	    opaque encryption_secret<V>;
//	    uint32 leaf_count;
//	    uint64 generation;
//	} SecretTree;
//
// This allows the tree state to be persisted or transmitted for state synchronization.
// Note: Only the tree-level state is serialized. Leaf-specific ratchet state
// is NOT included and must be managed separately if needed.
func (t *Tree) Marshal() []byte {
	w := tls.NewWriter()
	// The root, while nothing has been derived from it; empty afterwards.
	var root []byte
	if r, ok := t.nodes[""]; ok {
		root = r.AsSlice()
	}
	w.WriteVLBytes(root)
	w.WriteUint32(t.leafCount)
	w.WriteUint64(t.generation)
	return w.Bytes()
}

// Unmarshal deserializes the tree state from TLS presentation language format.
//
// Parameters:
//   - data: The serialized tree data
//   - cs: Cipher suite for HKDF operations (must match the one used for serialization)
//
// Returns the reconstructed Tree, or an error if the data is malformed.
//
// Note: The deserialized tree will have the same encryption_secret and generation
// as the original, but leaf-specific ratchet state is NOT restored. Leaf secrets
// must be re-derived using LeafForIndex after unmarshaling.
func Unmarshal(data []byte, cs ciphersuite.CipherSuite) (*Tree, error) {
	r := tls.NewReader(data)

	encSecretBytes, err := r.ReadVLBytes()
	if err != nil {
		return nil, err
	}
	leafCount, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	generation, err := r.ReadUint64()
	if err != nil {
		return nil, err
	}

	return newTreeFromRoot(ciphersuite.NewSecretForCS(cs, encSecretBytes), leafCount, generation, cs), nil
}

// UnmarshalFull restores a Tree from a fully persisted TreeState.
func UnmarshalFull(state *TreeState, cs ciphersuite.CipherSuite) (*Tree, error) {
	if state == nil {
		return nil, fmt.Errorf("tree state is nil")
	}
	if state.LeafCount == 0 {
		return nil, fmt.Errorf("tree state leaf_count must be > 0")
	}
	var tree *Tree
	legacy := len(state.EpochID) == 0
	if legacy {
		// A state from before the deletion schedule: it holds the root. The
		// tree starts from it, and below every leaf the state has ratchets
		// for is taken out of it, as it would have been had the schedule
		// been followed from the start. The next save writes no root.
		if len(state.EncryptionSecret) == 0 {
			return nil, fmt.Errorf("tree state encryption_secret is empty")
		}
		tree = newTreeFromRoot(ciphersuite.NewSecretForCS(cs, append([]byte(nil), state.EncryptionSecret...)), state.LeafCount, state.Generation, cs)
	} else {
		if len(state.EpochID) != sha256.Size {
			return nil, fmt.Errorf("tree state epoch_id is %d bytes", len(state.EpochID))
		}
		tree = &Tree{
			cs:         cs,
			nodes:      make(map[string]*ciphersuite.Secret, len(state.Nodes)),
			leafCount:  state.LeafCount,
			generation: state.Generation,
			leafCache:  make(map[uint32]*LeafSecret),
		}
		copy(tree.epochID[:], state.EpochID)
		for path, secret := range state.Nodes {
			if len(path) > 32 || strings.Trim(path, "lr") != "" || len(secret) == 0 {
				return nil, fmt.Errorf("tree state node %q is malformed", path)
			}
			tree.nodes[path] = ciphersuite.NewSecretForCS(cs, append([]byte(nil), secret...))
		}
	}
	for leafIndex, leafState := range state.LeafStates {
		if leafIndex >= state.LeafCount {
			return nil, fmt.Errorf("leaf state index %d out of range [0, %d)", leafIndex, state.LeafCount)
		}
		leaf := &LeafSecret{
			cs:                       cs,
			leafIndex:                leafIndex,
			generation:               leafState.Generation,
			handshakeRatchetSecret:   ciphersuite.NewSecret(leafState.HandshakeSecret),
			applicationRatchetSecret: ciphersuite.NewSecret(leafState.ApplicationSecret),
			sequenceNumber:           leafState.SequenceNumber,
			secretCache:              make(map[uint32]*cachedGenSecret),
		}
		tree.leafCache[leafIndex] = leaf
		if legacy {
			if secret, err := tree.takeLeafSecret(leafIndex); err == nil {
				secret.SecureZero()
			}
		}
	}
	return tree, nil
}

func cloneSecretBytes(secret *ciphersuite.Secret) []byte {
	if secret == nil {
		return nil
	}
	return append([]byte(nil), secret.AsSlice()...)
}
