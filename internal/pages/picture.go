package pages

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
)

// A picture is a sealed blob named by the hash of its ciphertext, padded to
// a multiple of 64 KiB, at most one object's 5 MiB (SOCIAL §3.3, §3.4):
//
//	nonce 24 ‖ XChaCha20-Poly1305(key, nonce, padded picture)
//
// The key is fresh for every picture and travels in the post's Media.
const (
	PictureUnit     = 64 << 10
	MaxObject       = 5 << 20
	MaxPictureBytes = MaxObject - chunkOverhead - 4

	labelPictureAD = "concord page picture v1"
)

// PictureSize is the size of the sealed blob for a picture of n bytes.
func PictureSize(n int) int {
	need := chunkOverhead + 4 + n
	return (need + PictureUnit - 1) / PictureUnit * PictureUnit
}

// SealPicture seals a cleaned picture (the caller runs it through imgmeta and
// imgscale first) and returns the blob and the Media that opens it.
func SealPicture(data []byte, typ string, w, h int) (blob []byte, m Media, err error) {
	if len(data) > MaxPictureBytes {
		return nil, Media{}, ErrTooLong
	}
	size := PictureSize(len(data))
	pt, err := pad(data, size-chunkOverhead)
	if err != nil {
		return nil, Media{}, err
	}
	key := make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		panic("pages: no randomness: " + err.Error())
	}
	blob = sealPicturePlain(key, randomNonce(), pt)
	sum := sha256.Sum256(blob)
	m = Media{Blob: hex.EncodeToString(sum[:]), Key: base64.RawURLEncoding.EncodeToString(key), Type: typ, W: w, H: h}
	if !m.valid() {
		return nil, Media{}, ErrBad
	}
	return blob, m, nil
}

// sealPicturePlain is the seal of an already padded picture, with the nonce
// given: nonce ‖ XChaCha20-Poly1305(key, nonce, pt, label). The nonce is
// random in SealPicture; a test pins the layout with a fixed one.
func sealPicturePlain(key, nonce, pt []byte) []byte {
	return aead(key).Seal(bytes.Clone(nonce), nonce, pt, []byte(labelPictureAD))
}

// OpenPicture checks a fetched blob against the Media that names it and
// returns the picture inside.
func OpenPicture(blob []byte, m Media) ([]byte, error) {
	if !m.valid() || len(blob) == 0 || len(blob)%PictureUnit != 0 || len(blob) > MaxObject {
		return nil, ErrBad
	}
	sum := sha256.Sum256(blob)
	if hex.EncodeToString(sum[:]) != m.Blob {
		return nil, ErrBad
	}
	key, _ := base64.RawURLEncoding.DecodeString(m.Key)
	pt, err := aead(key).Open(nil, blob[:NonceSize], blob[NonceSize:], []byte(labelPictureAD))
	if err != nil {
		return nil, ErrBad
	}
	return unpad(pt)
}
