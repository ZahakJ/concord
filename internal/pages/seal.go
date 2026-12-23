package pages

import (
	"crypto/rand"
	"encoding/binary"
	"errors"

	"golang.org/x/crypto/chacha20poly1305"
)

// All sealing is XChaCha20-Poly1305 (SOCIAL §3.4).
const (
	NonceSize = chacha20poly1305.NonceSizeX // 24
	Overhead  = chacha20poly1305.Overhead   // 16
)

func aead(key []byte) cipherAEAD {
	a, err := chacha20poly1305.NewX(key)
	if err != nil {
		panic("pages: " + err.Error())
	}
	return a
}

type cipherAEAD interface {
	Seal(dst, nonce, plaintext, ad []byte) []byte
	Open(dst, nonce, ciphertext, ad []byte) ([]byte, error)
}

func randomNonce() []byte {
	n := make([]byte, NonceSize)
	if _, err := rand.Read(n); err != nil {
		panic("pages: no randomness: " + err.Error())
	}
	return n
}

var errPad = errors.New("pages: bad padding")

// pad lays out body as a 4-byte big-endian length, the body, and zeros, to
// exactly size bytes.
func pad(body []byte, size int) ([]byte, error) {
	if len(body) > size-4 {
		return nil, ErrTooLong
	}
	out := make([]byte, size)
	binary.BigEndian.PutUint32(out, uint32(len(body)))
	copy(out[4:], body)
	return out, nil
}

// unpad is pad's inverse. It refuses a length past the end and any filler
// that is not zero, so a padded plaintext has one reading.
func unpad(b []byte) ([]byte, error) {
	if len(b) < 4 {
		return nil, errPad
	}
	n := binary.BigEndian.Uint32(b)
	if uint64(n) > uint64(len(b)-4) {
		return nil, errPad
	}
	for _, z := range b[4+n:] {
		if z != 0 {
			return nil, errPad
		}
	}
	return b[4 : 4+n], nil
}
