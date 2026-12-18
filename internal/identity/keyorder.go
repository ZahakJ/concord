package identity

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"math/big"
)

// UsableAccountKey reports whether an Ed25519 account key is one this
// account could really hold: 32 bytes, a point whose X25519 form exists, and
// not of small order. A small-order key verifies forged signatures (Go's
// Ed25519 accepts signatures under the identity point and its kin) and wraps
// channel keys to a shared secret of zero, so it is refused wherever an
// account key is taken on trust: device certificates, admission, and the
// recipients of a channel key.
//
// Deterministic: the X25519 form is computed exactly, and an ECDH against a
// fixed scalar is all-zero precisely for the small-order points, which Go's
// ecdh reports as an error. A point with a torsion component but large order
// is usable: clamping multiplies the torsion away.
func UsableAccountKey(pub ed25519.PublicKey) bool {
	u, ok := montgomeryU(pub)
	if !ok {
		return false
	}
	x, err := ecdh.X25519().NewPublicKey(u)
	if err != nil {
		return false
	}
	_, err = fixedProbe.ECDH(x)
	return err == nil
}

var fixedProbe = func() *ecdh.PrivateKey {
	k, err := ecdh.X25519().NewPrivateKey([]byte("concord: small order probe, v1.."))
	if err != nil {
		panic(err)
	}
	return k
}()

var fieldP = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(19))

// montgomeryU is the birational map u = (1+y)/(1-y), little-endian.
func montgomeryU(pub ed25519.PublicKey) ([]byte, bool) {
	if len(pub) != ed25519.PublicKeySize {
		return nil, false
	}
	be := make([]byte, 32)
	for i := range 32 {
		be[31-i] = pub[i]
	}
	be[0] &= 0x7f // drop the sign of x
	y := new(big.Int).SetBytes(be)
	if y.Cmp(fieldP) >= 0 {
		return nil, false
	}
	one := big.NewInt(1)
	den := new(big.Int).Sub(one, y)
	den.Mod(den, fieldP)
	if den.Sign() == 0 {
		return nil, false
	}
	den.ModInverse(den, fieldP)
	u := new(big.Int).Add(one, y)
	u.Mul(u, den).Mod(u, fieldP)
	ub := u.FillBytes(make([]byte, 32))
	for i, j := 0, 31; i < j; i, j = i+1, j-1 {
		ub[i], ub[j] = ub[j], ub[i]
	}
	return ub, true
}
