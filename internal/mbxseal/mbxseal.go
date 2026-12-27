// Package mbxseal seals mailbox envelopes: the wrapping a message gets while
// it waits on a rendezvous node for a device that is offline.
//
// Version 2 is hybrid: the key comes from ML-KEM-768 and X25519 together
// (internal/hybrid, the construction ferry and nod use), so a recording of
// the envelope stays closed unless both are broken. The envelope names no
// sender: the node sees an ephemeral key and nothing else, and the sender is
// authenticated by the MLS message inside, exactly as in version 1.
//
//	off   len   field
//	0     1     0x02
//	1     32    ephemeral X25519 public key E
//	33    1088  ML-KEM-768 ciphertext to the recipient's encapsulation key
//	1121  12    AES-256-GCM nonce
//	1133  ...   AES-256-GCM ciphertext of the payload, 16-byte tag
//
//	key  = hybrid.Derive(salt, "concord mailbox v2", ML-KEM secret, X25519(E, recipient))
//	salt = hybrid.Transcript("concord mailbox v2", recipient X25519, recipient ML-KEM key, E, ciphertext)
//	AAD  = "concord mbox v2" 0x00 header(1133 bytes)
//
// Version 1 is the nacl box of older builds: E(32) || nonce(24) || box. It is
// still read, and still sent to devices that never advertised a hybrid key.
//
// Both mailbox keys are derived from the account seed, never stored, so an
// older build that rewrites the identity file cannot lose them.
package mbxseal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha256"
	"errors"

	"golang.org/x/crypto/nacl/box"

	"github.com/ZahakJ/concord/internal/hybrid"
)

const (
	// Label is the KDF label and the transcript's first part.
	Label    = "concord mailbox v2"
	adPrefix = "concord mbox v2\x00"

	v2         = 0x02
	offEph     = 1
	offCT      = offEph + 32
	offNonce   = offCT + mlkem.CiphertextSize768
	nonceSize  = 12
	HeaderSize = offNonce + nonceSize // 1133
	tagSize    = 16
	// V2Overhead is what version 2 adds to a payload.
	V2Overhead = HeaderSize + tagSize

	v1Header   = 32 + 24
	v1Overhead = v1Header + box.Overhead
)

// ErrNotForUs means an envelope did not open: not ours, damaged, or forged.
var ErrNotForUs = errors.New("mailbox envelope does not open")

// Public is a device's mailbox public key pair.
type Public struct {
	X25519 [32]byte
	KEM    []byte // ML-KEM-768 encapsulation key, 1184 bytes; nil for a classical-only device
}

// Keys is this account's mailbox private key pair.
type Keys struct {
	x   *ecdh.PrivateKey
	kem *mlkem.DecapsulationKey768
	pub Public
}

// Info strings for the two derivations. The X25519 one is the version 1
// derivation unchanged, so the classical key is the one older builds publish.
const (
	infoX25519 = "concord-mbx-enc-v1"
	infoMLKEM  = "concord-mbx-mlkem-v1"
)

// DeriveKeys derives both mailbox keys from the 32-byte account seed.
func DeriveKeys(accountSeed []byte) (*Keys, error) {
	xs, err := hkdf.Key(sha256.New, accountSeed, nil, infoX25519, 32)
	if err != nil {
		return nil, err
	}
	ks, err := hkdf.Key(sha256.New, accountSeed, nil, infoMLKEM, mlkem.SeedSize)
	if err != nil {
		return nil, err
	}
	x, err := ecdh.X25519().NewPrivateKey(xs)
	if err != nil {
		return nil, err
	}
	dk, err := mlkem.NewDecapsulationKey768(ks)
	if err != nil {
		return nil, err
	}
	k := &Keys{x: x, kem: dk}
	copy(k.pub.X25519[:], x.PublicKey().Bytes())
	k.pub.KEM = dk.EncapsulationKey().Bytes()
	return k, nil
}

// Public returns the public halves.
func (k *Keys) Public() Public {
	return Public{X25519: k.pub.X25519, KEM: append([]byte(nil), k.pub.KEM...)}
}

func (k *Keys) x25519Bytes() *[32]byte {
	var b [32]byte
	copy(b[:], k.x.Bytes())
	return &b
}

// Seal seals payload for to: version 2. Callers decide when version 1 is
// allowed (SealV1); Seal never falls back on its own.
func Seal(to Public, payload []byte) ([]byte, error) {
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return sealV2(Label, to, payload, eph, func(ek *mlkem.EncapsulationKey768) ([]byte, []byte, error) {
		ss, ct := ek.Encapsulate()
		return ss, ct, nil
	}, nonce)
}

type encapsulator func(*mlkem.EncapsulationKey768) (ss, ct []byte, err error)

func transcript(label string, to Public, eph, ct []byte) []byte {
	return hybrid.Transcript([]byte(label), to.X25519[:], to.KEM, eph, ct)
}

func gcm(key []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// sealV2 takes its label as a parameter only so the tests can build the
// wrong-label twin; Seal always passes Label.
func sealV2(label string, to Public, payload []byte, eph *ecdh.PrivateKey, encap encapsulator, nonce []byte) ([]byte, error) {
	if len(to.KEM) != mlkem.EncapsulationKeySize768 || len(nonce) != nonceSize {
		return nil, errors.New("mbxseal: no post-quantum key for this device")
	}
	ek, err := mlkem.NewEncapsulationKey768(to.KEM)
	if err != nil {
		return nil, err
	}
	rx, err := ecdh.X25519().NewPublicKey(to.X25519[:])
	if err != nil {
		return nil, err
	}
	ssX, err := eph.ECDH(rx)
	if err != nil {
		return nil, err
	}
	ssK, ct, err := encap(ek)
	if err != nil {
		return nil, err
	}
	epub := eph.PublicKey().Bytes()
	key := hybrid.Derive(transcript(label, to, epub, ct), label, ssK, ssX)
	aead, err := gcm(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, V2Overhead+len(payload))
	out = append(out, v2)
	out = append(out, epub...)
	out = append(out, ct...)
	out = append(out, nonce...)
	if len(out) != HeaderSize {
		return nil, errors.New("mbxseal: bad header")
	}
	return aead.Seal(out, nonce, payload, append([]byte(adPrefix), out...)), nil
}

// SealV1 seals payload in the classical version 1 format, for a device that
// never advertised a hybrid key.
func SealV1(toX25519 [32]byte, payload []byte) ([]byte, error) {
	epk, esk, err := box.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	var nonce [24]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	out := make([]byte, 0, v1Overhead+len(payload))
	out = append(out, epk[:]...)
	out = append(out, nonce[:]...)
	return box.Seal(out, payload, &nonce, &toX25519, esk), nil
}

// Open opens an envelope of either version and reports which. A version 2
// envelope is recognised by its first byte and length; since a version 1
// envelope begins with a random key, one in 256 of them also starts with
// 0x02, so a failed version 2 open falls through to version 1. That costs
// nothing in security: each version stands on its own key.
func (k *Keys) Open(env []byte) (payload []byte, version int, err error) {
	if len(env) >= V2Overhead && env[0] == v2 {
		if p, err := k.openV2(env); err == nil {
			return p, 2, nil
		}
	}
	if p, ok := k.openV1(env); ok {
		return p, 1, nil
	}
	return nil, 0, ErrNotForUs
}

// OpenV2 opens a version 2 envelope only. A caller that must never accept
// the classical format (a persona offer, whose seal is kept in a table for
// as long as the table is) uses it in place of Open.
func (k *Keys) OpenV2(env []byte) ([]byte, error) { return k.openV2(env) }

func (k *Keys) openV2(env []byte) ([]byte, error) {
	if len(env) < V2Overhead || env[0] != v2 {
		return nil, ErrNotForUs
	}
	epub, ct := env[offEph:offCT], env[offCT:offNonce]
	nonce, body := env[offNonce:HeaderSize], env[HeaderSize:]
	eph, err := ecdh.X25519().NewPublicKey(epub)
	if err != nil {
		return nil, ErrNotForUs
	}
	ssX, err := k.x.ECDH(eph)
	if err != nil {
		return nil, ErrNotForUs
	}
	ssK, err := k.kem.Decapsulate(ct)
	if err != nil {
		return nil, ErrNotForUs
	}
	key := hybrid.Derive(transcript(Label, k.pub, epub, ct), Label, ssK, ssX)
	aead, err := gcm(key)
	if err != nil {
		return nil, err
	}
	p, err := aead.Open(nil, nonce, body, append([]byte(adPrefix), env[:HeaderSize]...))
	if err != nil {
		return nil, ErrNotForUs
	}
	return p, nil
}

func (k *Keys) openV1(env []byte) ([]byte, bool) {
	if len(env) < v1Overhead {
		return nil, false
	}
	var epk [32]byte
	var nonce [24]byte
	copy(epk[:], env[:32])
	copy(nonce[:], env[32:v1Header])
	return box.Open(nil, env[v1Header:], &nonce, &epk, k.x25519Bytes())
}

// ---- advertisement ----

// An Advert says, under the account key, that one device of the account
// opens version 2 envelopes sealed to these keys. It is per device because
// mailboxes are per device: one account may run an older build on its phone
// while its desktop is updated, and an envelope the phone cannot open is a
// message lost.
//
//	off   len   field
//	0     1     0x01
//	1     32    account Ed25519 public key
//	33    32    device key (the key the mailbox is addressed by)
//	65    32    X25519 mailbox public key
//	97    1184  ML-KEM-768 encapsulation key
//	1281  64    Ed25519 signature by the account key over
//	            "concord mbx-pq advert v1" 0x00 bytes[0:1281]
type Advert struct {
	Account ed25519.PublicKey
	Device  []byte
	Pub     Public
	Raw     []byte // the whole signed advert, for passing it on
}

const (
	advertVersion = 0x01
	advertContext = "concord mbx-pq advert v1\x00"
	advSigned     = 1 + 32 + 32 + 32 + mlkem.EncapsulationKeySize768
	// AdvertSize is the length of an advert.
	AdvertSize = advSigned + ed25519.SignatureSize // 1345
)

// SignAdvert makes this device's advert. accountKey is the account's private
// key (every device of an account holds it); device is the device key its
// mailbox is addressed by.
func SignAdvert(accountKey ed25519.PrivateKey, device []byte, pub Public) ([]byte, error) {
	if len(device) != 32 || len(pub.KEM) != mlkem.EncapsulationKeySize768 {
		return nil, errors.New("mbxseal: bad advert fields")
	}
	acct, ok := accountKey.Public().(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("mbxseal: bad account key")
	}
	b := make([]byte, 0, AdvertSize)
	b = append(b, advertVersion)
	b = append(b, acct...)
	b = append(b, device...)
	b = append(b, pub.X25519[:]...)
	b = append(b, pub.KEM...)
	sig := ed25519.Sign(accountKey, append([]byte(advertContext), b...))
	return append(b, sig...), nil
}

// ErrBadAdvert means an advert is malformed or its signature does not verify.
var ErrBadAdvert = errors.New("mailbox advert does not verify")

// ParseAdvert checks an advert's length, version, signature and keys.
func ParseAdvert(raw []byte) (*Advert, error) {
	if len(raw) != AdvertSize || raw[0] != advertVersion {
		return nil, ErrBadAdvert
	}
	acct := ed25519.PublicKey(raw[1:33])
	if !ed25519.Verify(acct, append([]byte(advertContext), raw[:advSigned]...), raw[advSigned:]) {
		return nil, ErrBadAdvert
	}
	kem := raw[97:advSigned]
	if _, err := mlkem.NewEncapsulationKey768(kem); err != nil {
		return nil, ErrBadAdvert
	}
	if _, err := ecdh.X25519().NewPublicKey(raw[65:97]); err != nil {
		return nil, ErrBadAdvert
	}
	a := &Advert{
		Account: append(ed25519.PublicKey(nil), acct...),
		Device:  append([]byte(nil), raw[33:65]...),
		Raw:     append([]byte(nil), raw...),
	}
	copy(a.Pub.X25519[:], raw[65:97])
	a.Pub.KEM = append([]byte(nil), kem...)
	return a, nil
}
