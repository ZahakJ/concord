// Package hybrid combines a post-quantum and a classical key agreement so
// that the result is secret if either one holds.
//
// It follows the construction already reviewed for nod's seal package (in
// the spirit of X-Wing): the ML-KEM-768 shared secret comes first, then the
// X25519 shared secret(s), and the concatenation is the HKDF-SHA256 input
// keying material. The salt is a hash of the transcript, which always
// includes every X25519 public value and the ML-KEM ciphertext, so a key is
// tied to exactly the exchange that produced it.
package hybrid

import (
	"crypto/hkdf"
	"crypto/mlkem"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
)

// SecretSize is the size of every shared secret Derive accepts: ML-KEM-768
// and X25519 shared secrets are both 32 bytes, which keeps the
// concatenation unambiguous.
const SecretSize = 32

// Sizes of the ML-KEM-768 values on the wire.
const (
	EncapsulationKeySize = mlkem.EncapsulationKeySize768 // 1184
	CiphertextSize       = mlkem.CiphertextSize768       // 1088
	SeedSize             = mlkem.SeedSize                // 64
)

// Derive returns 32 bytes of HKDF-SHA256(ikm = kem ‖ x[0] ‖ x[1] ‖ ...,
// salt, info). kem is the ML-KEM shared secret; x are X25519 shared
// secrets. Every secret must be SecretSize bytes.
func Derive(salt []byte, info string, kem []byte, x ...[]byte) []byte {
	if len(kem) != SecretSize {
		panic(fmt.Sprintf("hybrid: ML-KEM secret is %d bytes", len(kem)))
	}
	ikm := make([]byte, 0, SecretSize*(1+len(x)))
	defer clear(ikm[:cap(ikm)])
	ikm = append(ikm, kem...)
	for _, s := range x {
		if len(s) != SecretSize {
			panic(fmt.Sprintf("hybrid: X25519 secret is %d bytes", len(s)))
		}
		ikm = append(ikm, s...)
	}
	k, err := hkdf.Key(sha256.New, ikm, salt, info, 32)
	if err != nil {
		panic(err)
	}
	return k
}

// Transcript hashes parts with SHA-256, each preceded by its 4-byte
// big-endian length, so no two different lists of parts hash alike.
func Transcript(parts ...[]byte) []byte {
	h := sha256.New()
	var l [4]byte
	for _, p := range parts {
		binary.BigEndian.PutUint32(l[:], uint32(len(p)))
		h.Write(l[:])
		h.Write(p)
	}
	return h.Sum(nil)
}
