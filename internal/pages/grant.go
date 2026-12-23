package pages

// Connecting (SOCIAL §3.7, slice 5): the handshake's two key agreements and
// the grant each side sends sealed under the pair key.
//
// The scanner sends an ephemeral ML-KEM-768 encapsulation key and an X25519
// key; the issuer answers with the ML-KEM ciphertext and its own X25519 key.
// P = PairKey(frames, ML-KEM secret, X25519 secret, code secret). Each side's
// keys live for one handshake and are never written down, so a recording of
// the frames opens nothing even if both X25519 secrets and the code's
// secret come out later: the ML-KEM secret is still missing.
//
// Then each side sends its grant, sealed under a key from P and its role:
// who it is (its credential: the bare account key or a device certificate),
// its two door slots and its pictures' slot, its stores, the token keys it
// holds for them, and its reach. The format is new here; no slice-1 format
// changes.

import (
	"bytes"
	"crypto/ecdh"
	"crypto/mlkem"
	"crypto/rand"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

const (
	labelGrant = "concord page grant v1"
	labelAck   = "concord page ack v1"
)

// The roles a grant is sealed under, so one side's grant never opens as
// the other's.
const (
	RoleIssuer  byte = 1
	RoleScanner byte = 2
)

// Grant bounds.
const (
	// GrantSize is the padded plaintext of every grant: about 4 KiB of
	// content each way (§3.7), in one class so its size says nothing.
	GrantSize = 8 << 10
	// SealedGrantSize is a sealed grant on the wire.
	SealedGrantSize = NonceSize + GrantSize + Overhead
	// MaxGrantStores is the most stores a grant names (a page has three).
	MaxGrantStores = 3
	// MaxGrantKey is the longest token key a grant carries (a blind RSA
	// public key's encoding is well under it).
	MaxGrantKey = 1024
	// MaxGrantCred is the longest credential (a device certificate as
	// JSON).
	MaxGrantCred = 1024
	// MaxGrantReach bounds the reach's lists.
	MaxGrantReach = 8
	maxGrantPath  = 512
)

// ErrPair is a handshake value that is not well formed: a key of the wrong
// size, an X25519 key of low order, or a ciphertext ML-KEM refuses.
var ErrPair = errors.New("pages: that connection handshake is not well formed")

// GrantKey is a store's token key as the grant's sender holds it: the
// store's node id (a peer id, as a string) and the key in its blind RSA
// encoding. A contact who is given a code for that store takes the key from
// here instead of fetching it (pagenet.StartToken's contactKey), when its id
// is the code's.
type GrantKey struct {
	Node string `json:"n"`
	Key  []byte `json:"k"`
}

// GrantReach is how to reach the sender's devices when no store answers
// (§3.10): its rendezvous nodes and its devices' public keys.
type GrantReach struct {
	Rendezvous []string `json:"rv,omitempty"`
	Devices    [][]byte `json:"dev,omitempty"`
}

// Grant is what each side of a connection sends the other, sealed under
// the pair key (§3.7).
type Grant struct {
	Cred   []byte     `json:"cred"`
	Doors  [][]byte   `json:"doors"` // the card ring's door slot, then the page ring's
	Blob   []byte     `json:"blob"`
	Stores []string   `json:"stores,omitempty"` // store paths
	Keys   []GrantKey `json:"keys,omitempty"`
	Reach  GrantReach `json:"reach"`
}

// Door is the grant's door slot of a ring.
func (g *Grant) Door(r Ring) Slot {
	var s Slot
	if r.valid() && len(g.Doors) == 2 {
		copy(s[:], g.Doors[int(r)-int(RingCard)])
	}
	return s
}

// BlobSlot is the grant's pictures' slot.
func (g *Grant) BlobSlot() Slot {
	var s Slot
	copy(s[:], g.Blob)
	return s
}

func (g *Grant) valid() bool {
	if len(g.Cred) == 0 || len(g.Cred) > MaxGrantCred || len(g.Doors) != 2 || len(g.Blob) != SlotSize {
		return false
	}
	for _, d := range g.Doors {
		if len(d) != SlotSize {
			return false
		}
	}
	if bytes.Equal(g.Doors[0], g.Doors[1]) || len(g.Stores) > MaxGrantStores || len(g.Keys) > MaxGrantStores {
		return false
	}
	for _, p := range g.Stores {
		if p == "" || len(p) > maxGrantPath || strings.ContainsAny(p, "\x00\r\n") {
			return false
		}
	}
	for _, k := range g.Keys {
		if k.Node == "" || len(k.Node) > maxGrantPath || len(k.Key) == 0 || len(k.Key) > MaxGrantKey {
			return false
		}
	}
	if len(g.Reach.Rendezvous) > MaxGrantReach || len(g.Reach.Devices) > MaxGrantReach {
		return false
	}
	for _, r := range g.Reach.Rendezvous {
		if r == "" || len(r) > maxGrantPath || strings.ContainsAny(r, "\x00\r\n") {
			return false
		}
	}
	for _, d := range g.Reach.Devices {
		if len(d) != 32 {
			return false
		}
	}
	return slices.IsSorted(g.Stores) && slices.IsSortedFunc(g.Keys, func(a, b GrantKey) int { return strings.Compare(a.Node, b.Node) })
}

// grantKey is the key a grant of role is sealed under.
func grantKey(P [KeySize]byte, role byte) [KeySize]byte {
	return kdf32(P[:], labelGrant, []byte{role})
}

// SealGrant seals g under P for role (the sender's): its JSON, padded to
// GrantSize, with a random nonce, and the label and role as associated
// data. Lists must be sorted (stores by path, keys by node), so a grant
// has one encoding.
func SealGrant(P [KeySize]byte, role byte, g Grant) ([]byte, error) {
	if role != RoleIssuer && role != RoleScanner {
		return nil, ErrBad
	}
	if !g.valid() {
		return nil, ErrBad
	}
	js, err := json.Marshal(g)
	if err != nil {
		return nil, err
	}
	pt, err := pad(js, GrantSize)
	if err != nil {
		return nil, err
	}
	k := grantKey(P, role)
	nonce := randomNonce()
	return append(nonce, aead(k[:]).Seal(nil, nonce, pt, []byte(labelGrant+string([]byte{role})))...), nil
}

// OpenGrant opens a grant sealed by the side of role. It accepts only the
// bytes SealGrant writes for what it opened: one size, one encoding.
func OpenGrant(P [KeySize]byte, role byte, b []byte) (*Grant, error) {
	if len(b) != SealedGrantSize || (role != RoleIssuer && role != RoleScanner) {
		return nil, ErrBad
	}
	k := grantKey(P, role)
	pt, err := aead(k[:]).Open(nil, b[:NonceSize], b[NonceSize:], []byte(labelGrant+string([]byte{role})))
	if err != nil {
		return nil, ErrBad
	}
	js, err := unpad(pt)
	if err != nil {
		return nil, ErrBad
	}
	return parseGrant(js)
}

func parseGrant(js []byte) (*Grant, error) {
	var g Grant
	if len(js) == 0 || json.Unmarshal(js, &g) != nil || !g.valid() {
		return nil, ErrBad
	}
	if again, err := json.Marshal(g); err != nil || !bytes.Equal(again, js) {
		return nil, ErrBad
	}
	return &g, nil
}

// PairAck is the issuer's last word: 32 bytes from P under their own
// label, which only a holder of P can make, saying that it took the
// scanner's grant and added the contact. The scanner compares it in
// constant time (ProofEqual).
func PairAck(P [KeySize]byte) []byte { return kdf(P[:], 32, labelAck) }

// PairScanner is the scanner's ephemeral side of the handshake: an ML-KEM
// decapsulation key and an X25519 key, made for one handshake.
type PairScanner struct {
	dk *mlkem.DecapsulationKey768
	x  *ecdh.PrivateKey
}

// NewPairScanner makes the scanner's ephemeral keys.
func NewPairScanner() (*PairScanner, error) {
	dk, err := mlkem.GenerateKey768()
	if err != nil {
		return nil, err
	}
	x, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &PairScanner{dk: dk, x: x}, nil
}

// EncapKey is the ML-KEM-768 encapsulation key the scanner sends.
func (s *PairScanner) EncapKey() []byte { return s.dk.EncapsulationKey().Bytes() }

// X is the X25519 public key the scanner sends.
func (s *PairScanner) X() []byte { return s.x.PublicKey().Bytes() }

// Finish derives P from the issuer's answer (f.Ciphertext, f.IssuerX) and
// the frames as both sides saw them.
func (s *PairScanner) Finish(f PairFrames, codeSecret [SecretSize]byte) ([KeySize]byte, error) {
	var P [KeySize]byte
	ks, err := s.dk.Decapsulate(f.Ciphertext)
	if err != nil {
		return P, ErrPair
	}
	xs, err := x25519(s.x, f.IssuerX)
	if err != nil {
		return P, err
	}
	return PairKey(f, [KeySize]byte(ks), xs, codeSecret), nil
}

// PairIssue is the issuer's side: given the scanner's keys in f (EncapKey,
// ScannerX), it encapsulates, makes its X25519 key, fills f.Ciphertext and
// f.IssuerX, and derives P. Its keys are dropped when it returns.
func PairIssue(f *PairFrames, codeSecret [SecretSize]byte) ([KeySize]byte, error) {
	var P [KeySize]byte
	ek, err := mlkem.NewEncapsulationKey768(f.EncapKey)
	if err != nil {
		return P, ErrPair
	}
	ks, ct := ek.Encapsulate()
	x, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return P, err
	}
	xs, err := x25519(x, f.ScannerX)
	if err != nil {
		return P, err
	}
	f.Ciphertext, f.IssuerX = ct, x.PublicKey().Bytes()
	return PairKey(*f, [KeySize]byte(ks), xs, codeSecret), nil
}

func x25519(priv *ecdh.PrivateKey, pub []byte) ([KeySize]byte, error) {
	var out [KeySize]byte
	if len(pub) != 32 {
		return out, ErrPair
	}
	p, err := ecdh.X25519().NewPublicKey(pub)
	if err != nil {
		return out, ErrPair
	}
	s, err := priv.ECDH(p) // refuses a low-order point (an all-zero secret)
	if err != nil {
		return out, ErrPair
	}
	copy(out[:], s)
	return out, nil
}
