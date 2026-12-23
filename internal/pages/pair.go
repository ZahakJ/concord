package pages

import "github.com/ZahakJ/concord/internal/hybrid"

// PairFrames is what the two code frames of SOCIAL §3.7 carry that the pair
// key is bound to: the code's id and mode and both challenges, both device ids, the
// scanner's ephemeral ML-KEM-768 encapsulation key and X25519 key, and the
// issuer's ciphertext and X25519 key.
type PairFrames struct {
	Mode                      Mode // the issuer's record; the scanner's is the decoded byte
	KID                       []byte
	ScannerNonce, IssuerNonce []byte
	IssuerPeer, ScannerPeer   string
	EncapKey                  []byte // ML-KEM-768, from the scanner
	ScannerX                  []byte // X25519, from the scanner
	Ciphertext                []byte // ML-KEM-768, from the issuer
	IssuerX                   []byte // X25519, from the issuer
}

// Transcript is the hybrid salt: every value of both frames, each length
// prefixed, under the pair label.
func (f PairFrames) Transcript() []byte {
	return hybrid.Transcript([]byte(labelPair), f.KID, []byte{byte(f.Mode)}, f.ScannerNonce, f.IssuerNonce,
		[]byte(f.IssuerPeer), []byte(f.ScannerPeer), f.EncapKey, f.ScannerX, f.Ciphertext, f.IssuerX)
}

// PairKey is P = hybrid.Derive(salt = transcript, "concord page pair v1",
// ML-KEM secret, X25519 secret, code key). The code's secret is 16 bytes and
// hybrid.Derive takes 32-byte secrets, so it enters as
// HKDF(secret, "concord page code v1"), 32 bytes (recorded in SOCIAL §3.7).
func PairKey(f PairFrames, kemSecret, x25519Secret [KeySize]byte, codeSecret [SecretSize]byte) [KeySize]byte {
	codeKey := kdf(codeSecret[:], KeySize, labelCodeKey)
	defer clear(codeKey)
	var P [KeySize]byte
	copy(P[:], hybrid.Derive(f.Transcript(), labelPair, kemSecret[:], x25519Secret[:], codeKey))
	return P
}
