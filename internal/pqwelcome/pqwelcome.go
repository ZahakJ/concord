// Package pqwelcome carries one MLS secret to a joiner so that a recording of
// the join stays closed against a quantum computer.
//
// An MLS Welcome hands the joiner the new epoch's joiner secret under HPKE to
// an X25519 key. A recorder who later breaks X25519 has that secret, and with
// it the epoch and every epoch after. MLS already has the remedy: a commit may
// name a pre-shared key (RFC 9420 section 8.4), and the epoch's keys then
// depend on both. Concord's admitting commit names an exporter value of the
// epoch it leaves (section 8.5), which every member can derive and no
// recorder can, and this package gives that value to the joiner under
// ML-KEM-768 and X25519 together. docs/POST-QUANTUM.md has the argument and its limits.
//
// The joiner makes an Offer with each key package: two fresh public keys,
// used for one join and then dropped. The committer seals to it:
//
//	off   len   field
//	0     1     0x01
//	1     32    ephemeral X25519 public key E
//	33    1088  ML-KEM-768 ciphertext to the offer's encapsulation key
//	1121  12    AES-256-GCM nonce
//	1133  41    AES-256-GCM ciphertext of epoch(8) | flags(1) | secret(32)
//	1174  16    tag
//
//	key  = hybrid.Derive(salt, Label, ML-KEM secret, X25519(E, offer))
//	salt = hybrid.Transcript(Label, group id, SHA-256(key package),
//	                         offer X25519, offer ML-KEM key, E, ciphertext)
//	AAD  = "concord pqw v1" 0x00 header(1133 bytes)
//
// The transcript ties a seal to one key package of one group, so a seal
// copied beside another welcome does not open.
package pqwelcome

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"

	"github.com/ZahakJ/concord/internal/hybrid"
)

const (
	// Label is the KDF label and the transcript's first part.
	Label    = "concord pq welcome v1"
	adPrefix = "concord pqw v1\x00"

	version = 0x01

	// OfferSize is the length of an offer: version, X25519 key, ML-KEM key.
	OfferSize = 1 + 32 + mlkem.EncapsulationKeySize768 // 1217

	// SecretSize is the length of the secret a seal carries.
	SecretSize = 32

	offEph     = 1
	offCT      = offEph + 32
	offNonce   = offCT + mlkem.CiphertextSize768
	nonceSize  = 12
	headerSize = offNonce + nonceSize // 1133
	bodySize   = 8 + 1 + SecretSize   // 41
	tagSize    = 16
	// SealSize is the length of a seal.
	SealSize = headerSize + bodySize + tagSize // 1190
)

// FlagClean is set by a committer whose own record says the group has been
// protected since it was made: every member before this one joined through a
// seal. It is the committer's word, no more; a joiner that has no reason to
// trust the committer with the conversation has no conversation to protect.
const FlagClean = 0x01

var (
	// ErrMalformed means an offer or a seal has the wrong shape.
	ErrMalformed = errors.New("pqwelcome: malformed")
	// ErrOpen means a seal did not open: not for this offer, this key
	// package or this group, or damaged.
	ErrOpen = errors.New("pqwelcome: seal does not open")
)

// Keys is the private half of an offer. It is made with a key package and
// dropped when that key package's welcome has been joined.
type Keys struct {
	x     *ecdh.PrivateKey
	kem   *mlkem.DecapsulationKey768
	offer []byte
}

// NewKeys makes a fresh offer.
func NewKeys() (*Keys, error) {
	x, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	dk, err := mlkem.GenerateKey768()
	if err != nil {
		return nil, err
	}
	return newKeys(x, dk), nil
}

func newKeys(x *ecdh.PrivateKey, dk *mlkem.DecapsulationKey768) *Keys {
	o := make([]byte, 0, OfferSize)
	o = append(o, version)
	o = append(o, x.PublicKey().Bytes()...)
	o = append(o, dk.EncapsulationKey().Bytes()...)
	return &Keys{x: x, kem: dk, offer: o}
}

// Offer is the public half, as it travels in the key package.
func (k *Keys) Offer() []byte { return append([]byte(nil), k.offer...) }

// CheckOffer reports whether b is an offer this build can seal to.
func CheckOffer(b []byte) error {
	_, _, err := parseOffer(b)
	return err
}

func parseOffer(b []byte) (*ecdh.PublicKey, *mlkem.EncapsulationKey768, error) {
	if len(b) != OfferSize || b[0] != version {
		return nil, nil, ErrMalformed
	}
	x, err := ecdh.X25519().NewPublicKey(b[1:33])
	if err != nil {
		return nil, nil, ErrMalformed
	}
	ek, err := mlkem.NewEncapsulationKey768(b[33:])
	if err != nil {
		return nil, nil, ErrMalformed
	}
	return x, ek, nil
}

// Content is what a seal carries.
type Content struct {
	// Epoch is the epoch whose exporter value Secret is: the one the
	// admitting commit leaves.
	Epoch  uint64
	Flags  byte
	Secret []byte
}

// Binding is what a seal is tied to.
type Binding struct {
	GroupID    []byte
	KeyPackage []byte // the joiner's key package, whole
}

func (b Binding) salt(label string, offer, eph, ct []byte) []byte {
	kp := sha256.Sum256(b.KeyPackage)
	return hybrid.Transcript([]byte(label), b.GroupID, kp[:], offer[1:33], offer[33:], eph, ct)
}

type encapsulator func(*mlkem.EncapsulationKey768) (ss, ct []byte)

// Seal seals c to offer.
func Seal(offer []byte, b Binding, c Content) ([]byte, error) {
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return seal(Label, offer, b, c, eph, func(ek *mlkem.EncapsulationKey768) ([]byte, []byte) {
		return ek.Encapsulate()
	}, nonce)
}

// gcmFor derives the seal's key and returns the AEAD keyed with it. The key
// bytes are wiped once the cipher has expanded them; the caller wipes the
// shared secrets.
func gcmFor(salt []byte, label string, ssK, ssX []byte) (cipher.AEAD, error) {
	key := hybrid.Derive(salt, label, ssK, ssX)
	defer clear(key)
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

// seal takes its label, ephemeral key, encapsulation and nonce as parameters
// so the tests can pin a vector and build the wrong-label twin; Seal always
// passes Label and fresh randomness.
func seal(label string, offer []byte, b Binding, c Content, eph *ecdh.PrivateKey, encap encapsulator, nonce []byte) ([]byte, error) {
	x, ek, err := parseOffer(offer)
	if err != nil {
		return nil, err
	}
	if len(c.Secret) != SecretSize || len(nonce) != nonceSize {
		return nil, ErrMalformed
	}
	ssX, err := eph.ECDH(x)
	if err != nil {
		return nil, ErrMalformed
	}
	defer clear(ssX)
	ssK, ct := encap(ek)
	defer clear(ssK)
	epub := eph.PublicKey().Bytes()
	aead, err := gcmFor(b.salt(label, offer, epub, ct), label, ssK, ssX)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, SealSize)
	out = append(out, version)
	out = append(out, epub...)
	out = append(out, ct...)
	out = append(out, nonce...)
	body := make([]byte, 0, bodySize)
	defer clear(body[:bodySize])
	body = binary.BigEndian.AppendUint64(body, c.Epoch)
	body = append(body, c.Flags)
	body = append(body, c.Secret...)
	return aead.Seal(out, nonce, body, append([]byte(adPrefix), out...)), nil
}

// Open opens a seal made to this offer for the same binding.
func (k *Keys) Open(sealed []byte, b Binding) (Content, error) {
	if len(sealed) != SealSize || sealed[0] != version {
		return Content{}, ErrMalformed
	}
	epub, ct := sealed[offEph:offCT], sealed[offCT:offNonce]
	nonce := sealed[offNonce:headerSize]
	eph, err := ecdh.X25519().NewPublicKey(epub)
	if err != nil {
		return Content{}, ErrOpen
	}
	ssX, err := k.x.ECDH(eph)
	if err != nil {
		return Content{}, ErrOpen
	}
	defer clear(ssX)
	ssK, err := k.kem.Decapsulate(ct)
	if err != nil {
		return Content{}, ErrOpen
	}
	defer clear(ssK)
	aead, err := gcmFor(b.salt(Label, k.offer, epub, ct), Label, ssK, ssX)
	if err != nil {
		return Content{}, err
	}
	body, err := aead.Open(nil, nonce, sealed[headerSize:], append([]byte(adPrefix), sealed[:headerSize]...))
	defer clear(body)
	if err != nil || len(body) != bodySize {
		return Content{}, ErrOpen
	}
	return Content{
		Epoch:  binary.BigEndian.Uint64(body[:8]),
		Flags:  body[8],
		Secret: append([]byte(nil), body[9:]...),
	}, nil
}
