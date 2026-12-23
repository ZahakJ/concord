// Package blindrsa is RSABSSA-SHA384-PSS-Randomized, the blind RSA
// signature of RFC 9474 (§4, §5), and nothing else: SHA-384, MGF1 with
// SHA-384, a 48-byte salt, and the randomized preparation (a 32-byte random
// prefix).
//
// Every operation on a secret runs on filippo.io/bigmod, whose arithmetic
// is constant time: the issuer's private key (BlindSign), the blind r and
// its inverse (Blind, Finalize). The two variable-time steps bigmod has
// see only values the issuer is sent or that are independent of every
// secret (the inverse of a masked value in ctInverse; the coprimality check
// on the blinded message in blind). math/big appears only on public values:
// the modulus handed to crypto/rsa.VerifyPSS, and the key's serialisation
// (once, at load).
//
// The client calls Prepare, Blind and Finalize; the issuer calls
// BlindSign; whoever spends the token calls Verify.
package blindrsa

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"io"
	"math/big"

	"filippo.io/bigmod"
)

// Sizes.
const (
	MinBits   = 2048 // a public key under this is refused (RFC 9474 §7; brief)
	MaxBits   = 4096 // and over this, so a hostile key cannot cost a verifier more
	SaltLen   = 48   // the PSS salt: sLen of RSABSSA-SHA384-PSS-Randomized
	PrefixLen = 32   // PrepareRandomize's msg_prefix
	hashLen   = 48   // SHA-384
)

// Errors, named as RFC 9474 §4 names them.
var (
	ErrInvalidKey      = errors.New("blindrsa: invalid public key")
	ErrEncoding        = errors.New("blindrsa: encoding error")
	ErrInvalidInput    = errors.New("blindrsa: invalid input")
	ErrBlinding        = errors.New("blindrsa: blinding error")
	ErrSigningFailure  = errors.New("blindrsa: signing failure")
	ErrOutOfRange      = errors.New("blindrsa: message representative out of range")
	ErrInputSize       = errors.New("blindrsa: unexpected input size")
	ErrInvalidSig      = errors.New("blindrsa: invalid signature")
	ErrRandom          = errors.New("blindrsa: the random source failed")
	errWrongInverse    = errors.New("blindrsa: the inverse belongs to another key")
	errPrivateMismatch = errors.New("blindrsa: the private key does not match its modulus")
)

// PublicKey is an issuer's public key (n, e).
type PublicKey struct {
	n   *bigmod.Modulus
	nb  []byte // n, big-endian, no leading zero
	e   int
	std *rsa.PublicKey // the same key, for crypto/rsa.VerifyPSS
}

// NewPublicKey checks and makes a public key: n of MinBits to MaxBits bits
// with no leading zero byte and odd; e odd, at least 3 and below 2^31.
func NewPublicKey(n []byte, e int) (*PublicKey, error) {
	if len(n) == 0 || n[0] == 0 || n[len(n)-1]&1 == 0 {
		return nil, ErrInvalidKey
	}
	if e < 3 || e&1 == 0 || e > 1<<31-1 {
		return nil, ErrInvalidKey
	}
	m, err := bigmod.NewModulus(n)
	if err != nil {
		return nil, ErrInvalidKey
	}
	if m.BitLen() < MinBits || m.BitLen() > MaxBits {
		return nil, ErrInvalidKey
	}
	nb := append([]byte(nil), n...)
	return &PublicKey{n: m, nb: nb, e: e, std: &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: e}}, nil
}

// Bytes is the key's encoding: e as 4 bytes big-endian, then n.
func (pk *PublicKey) Bytes() []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(pk.e))
	return append(b, pk.nb...)
}

// ParsePublicKey reads Bytes back, with NewPublicKey's checks.
func ParsePublicKey(b []byte) (*PublicKey, error) {
	if len(b) < 4+MinBits/8 || len(b) > 4+MaxBits/8 {
		return nil, ErrInvalidKey
	}
	e := binary.BigEndian.Uint32(b[:4])
	if e > 1<<31-1 {
		return nil, ErrInvalidKey
	}
	return NewPublicKey(b[4:], int(e))
}

// Size is modulus_len: the bytes of n, of a blinded message, of a blind
// signature and of a signature.
func (pk *PublicKey) Size() int { return len(pk.nb) }

// Equal says whether two keys are the same key.
func (pk *PublicKey) Equal(o *PublicKey) bool {
	return o != nil && pk.e == o.e && subtle.ConstantTimeCompare(pk.nb, o.nb) == 1
}

// PrivateKey is an issuer's private key, as the CRT values RSASP1 uses.
type PrivateKey struct {
	pub    *PublicKey
	p, q   *bigmod.Modulus
	dP, dQ []byte      // d mod (p-1), d mod (q-1), each as long as its prime
	qInv   *bigmod.Nat // q^-1 mod p
}

// NewPrivateKey takes a two-prime crypto/rsa key, which crypto/rsa has
// validated and precomputed (x509.ParsePKCS1PrivateKey, rsa.GenerateKey).
// Its values cross to bigmod as fixed-length bytes, once.
func NewPrivateKey(k *rsa.PrivateKey) (*PrivateKey, error) {
	if k == nil || len(k.Primes) != 2 || k.Precomputed.Dp == nil || k.Precomputed.Dq == nil || k.Precomputed.Qinv == nil {
		return nil, ErrInvalidKey
	}
	pub, err := NewPublicKey(k.N.Bytes(), k.E)
	if err != nil {
		return nil, err
	}
	pb := k.Primes[0].FillBytes(make([]byte, (k.Primes[0].BitLen()+7)/8))
	qb := k.Primes[1].FillBytes(make([]byte, (k.Primes[1].BitLen()+7)/8))
	P, err := bigmod.NewModulus(pb)
	if err != nil {
		return nil, ErrInvalidKey
	}
	Q, err := bigmod.NewModulus(qb)
	if err != nil {
		return nil, ErrInvalidKey
	}
	N, err := bigmod.NewModulusProduct(pb, qb)
	if err != nil || subtle.ConstantTimeCompare(N.Nat().Bytes(N), pub.nb) != 1 {
		return nil, errPrivateMismatch
	}
	// Each CRT value must fit its prime before it is written out at the
	// prime's length: FillBytes panics on one that does not (review 2b I1).
	if k.Precomputed.Dp.Sign() < 0 || k.Precomputed.Dq.Sign() < 0 || k.Precomputed.Qinv.Sign() < 0 ||
		k.Precomputed.Dp.BitLen() > P.BitLen() || k.Precomputed.Dq.BitLen() > Q.BitLen() || k.Precomputed.Qinv.BitLen() > P.BitLen() {
		return nil, ErrInvalidKey
	}
	sk := &PrivateKey{
		pub: pub, p: P, q: Q,
		dP: k.Precomputed.Dp.FillBytes(make([]byte, P.Size())),
		dQ: k.Precomputed.Dq.FillBytes(make([]byte, Q.Size())),
	}
	qinv := k.Precomputed.Qinv.FillBytes(make([]byte, P.Size()))
	if sk.qInv, err = bigmod.NewNat().SetBytes(qinv, P); err != nil {
		return nil, ErrInvalidKey
	}
	return sk, nil
}

// Public is the key's public half.
func (sk *PrivateKey) Public() *PublicKey { return sk.pub }

// rsasp1 is RSASP1 by the CRT, as crypto/internal/fips140/rsa does it:
// every step is a bigmod operation, constant time in m and in the key.
func (sk *PrivateKey) rsasp1(m *bigmod.Nat) *bigmod.Nat {
	N := sk.pub.n
	t0 := bigmod.NewNat()
	s := bigmod.NewNat().Exp(t0.Mod(m, sk.p), sk.dP, sk.p)  // m^dP mod p
	s2 := bigmod.NewNat().Exp(t0.Mod(m, sk.q), sk.dQ, sk.q) // m^dQ mod q
	s.Sub(t0.Mod(s2, sk.p), sk.p)                           // s - s2 mod p
	s.Mul(sk.qInv, sk.p)                                    // h = qInv (s - s2) mod p
	s.ExpandFor(N).Mul(t0.Mod(sk.q.Nat(), N), N)            // h q mod n
	s.Add(s2.ExpandFor(N), N)                               // s2 + h q mod n
	return s
}

// BlindSign is RFC 9474 §4.3: RSASP1 on the blinded message, then the
// fault check m = RSAVP1(pk, s) before anything is returned.
func (sk *PrivateKey) BlindSign(blinded []byte) ([]byte, error) {
	N := sk.pub.n
	if len(blinded) != sk.pub.Size() {
		return nil, ErrInputSize
	}
	m, err := bigmod.NewNat().SetBytes(blinded, N)
	if err != nil {
		return nil, ErrOutOfRange
	}
	s := sk.rsasp1(m)
	if bigmod.NewNat().ExpShortVarTime(s, uint(sk.pub.e), N).Equal(m) != 1 {
		return nil, ErrSigningFailure
	}
	return s.Bytes(N), nil
}

// Prepare is PrepareRandomize (RFC 9474 §4.1): a random 32-byte prefix,
// then msg.
func Prepare(rand io.Reader, msg []byte) ([]byte, error) {
	out := make([]byte, PrefixLen, PrefixLen+len(msg))
	if _, err := io.ReadFull(rand, out); err != nil {
		return nil, ErrRandom
	}
	return append(out, msg...), nil
}

// Inverse is the client's secret from Blind: the inverse of the blind r.
// It is used once, by Finalize, for the key it was made with.
type Inverse struct {
	pk  *PublicKey
	inv *bigmod.Nat
}

// Blind is RFC 9474 §4.2 for a prepared message.
func Blind(rand io.Reader, pk *PublicKey, prepared []byte) ([]byte, *Inverse, error) {
	salt := make([]byte, SaltLen)
	if _, err := io.ReadFull(rand, salt); err != nil {
		return nil, nil, ErrRandom
	}
	// r is uniform in [1, n); inv = r^-1 is then uniform among the units,
	// so drawing inv and inverting it to get r is the same distribution.
	inv, err := randomNat(rand, pk.n)
	if err != nil {
		return nil, nil, err
	}
	return blind(rand, pk, prepared, salt, inv)
}

// blind is Blind with the salt and the inverse given (the RFC's vectors
// give both).
func blind(rand io.Reader, pk *PublicKey, prepared, salt []byte, inv *bigmod.Nat) ([]byte, *Inverse, error) {
	N := pk.n
	em, err := emsaPSSEncode(prepared, N.BitLen()-1, salt)
	if err != nil {
		return nil, nil, err
	}
	m, err := bigmod.NewNat().SetBytes(em, N)
	if err != nil {
		return nil, nil, ErrEncoding
	}
	r, err := ctInverse(rand, inv, N)
	if err != nil {
		return nil, nil, err
	}
	x := bigmod.NewNat().ExpShortVarTime(r, uint(pk.e), N) // r^e: variable in e, which is public
	z := m.Mul(x, N)
	// is_coprime(m, n), checked on z = m·r^e: r is a unit, so gcd(z, n) =
	// gcd(m, n). The GCD is variable time, and z is what the issuer is sent
	// anyway, so its timing says nothing the issuer does not see; m's would
	// say something of the message the token carries (review 2b F6).
	if varTimeSeen != nil {
		varTimeSeen("GCDVarTime", z.Bytes(N))
	}
	if g, err := bigmod.NewNat().GCDVarTime(z, N.Nat()); err != nil || g.IsOne() != 1 {
		return nil, nil, ErrInvalidInput
	}
	return z.Bytes(N), &Inverse{pk: pk, inv: inv}, nil
}

// Finalize is RFC 9474 §4.4: unblind, then verify before returning.
func Finalize(pk *PublicKey, prepared, blindSig []byte, inv *Inverse) ([]byte, error) {
	if inv == nil || !pk.Equal(inv.pk) {
		return nil, errWrongInverse
	}
	sig, err := unblind(pk, blindSig, inv.inv)
	if err != nil {
		return nil, err
	}
	if err := Verify(pk, prepared, sig); err != nil {
		return nil, err
	}
	return sig, nil
}

// unblind is Finalize's steps 1 to 4: s = z · inv mod n.
func unblind(pk *PublicKey, blindSig []byte, inv *bigmod.Nat) ([]byte, error) {
	if len(blindSig) != pk.Size() {
		return nil, ErrInputSize
	}
	N := pk.n
	z, err := bigmod.NewNat().SetBytes(blindSig, N)
	if err != nil {
		return nil, ErrInvalidSig
	}
	return z.Mul(inv, N).Bytes(N), nil
}

// Verify is RSASSA-PSS-VERIFY (RFC 8017 §8.1.2) of sig over the prepared
// message, with SHA-384, MGF1-SHA-384 and a 48-byte salt (RFC 9474 §4.5).
// It is crypto/rsa's, on public values only.
func Verify(pk *PublicKey, prepared, sig []byte) error {
	if len(sig) != pk.Size() {
		return ErrInvalidSig
	}
	h := sha512.Sum384(prepared)
	if rsa.VerifyPSS(pk.std, crypto.SHA384, h[:], sig, &rsa.PSSOptions{SaltLength: SaltLen, Hash: crypto.SHA384}) != nil {
		return ErrInvalidSig
	}
	return nil
}

// randomNat is a uniform integer in [1, n), by rejection. A rejected draw
// is thrown away, so its timing says nothing about the one kept.
func randomNat(rand io.Reader, N *bigmod.Modulus) (*bigmod.Nat, error) {
	size, bits := N.Size(), N.BitLen()
	buf := make([]byte, size)
	for range 256 {
		if _, err := io.ReadFull(rand, buf); err != nil {
			return nil, ErrRandom
		}
		buf[0] &= byte(0xff >> (8*size - bits))
		x, err := bigmod.NewNat().SetBytes(buf, N)
		if err != nil || x.IsZero() == 1 {
			continue
		}
		return x, nil
	}
	return nil, ErrRandom
}

// varTimeSeen, when set, is given the value each variable-time step runs
// on, just before it runs. Only the tests set it, to check the values and
// not only the names (fix check 2b, b04b: an unmasked value still called t
// passed the source guard). Nil, it costs a comparison.
var varTimeSeen func(op string, v []byte)

// ctInverse is a^-1 mod n without a variable-time step on a: bigmod's only
// inverse is variable time, so it is taken of t = a·u for a fresh uniform
// unit u, which is uniform and independent of a, and a^-1 = t^-1·u. The
// steps on a are bigmod multiplications.
func ctInverse(rand io.Reader, a *bigmod.Nat, N *bigmod.Modulus) (*bigmod.Nat, error) {
	u, err := randomNat(rand, N)
	if err != nil {
		return nil, err
	}
	t := bigmod.NewNat().ExpandFor(N)
	t.Mod(a, N).Mul(u, N)
	if varTimeSeen != nil {
		varTimeSeen("InverseVarTime", t.Bytes(N))
	}
	ti, ok := bigmod.NewNat().InverseVarTime(t, N)
	if !ok {
		// a or u shares a factor with n: someone has factored n.
		return nil, ErrBlinding
	}
	return ti.Mul(u, N), nil
}

// emsaPSSEncode is EMSA-PSS-ENCODE (RFC 8017 §9.1.1) with SHA-384, MGF1
// with SHA-384 and the given salt, to emBits bits.
func emsaPSSEncode(msg []byte, emBits int, salt []byte) ([]byte, error) {
	mHash := sha512.Sum384(msg)
	emLen := (emBits + 7) / 8
	if emLen < hashLen+len(salt)+2 {
		return nil, ErrEncoding
	}
	h := sha512.New384()
	h.Write(make([]byte, 8))
	h.Write(mHash[:])
	h.Write(salt)
	H := h.Sum(nil)
	db := make([]byte, emLen-hashLen-1)
	db[len(db)-len(salt)-1] = 0x01
	copy(db[len(db)-len(salt):], salt)
	mgf1XOR(db, H)
	db[0] &= byte(0xff >> (8*emLen - emBits))
	em := append(db, H...)
	return append(em, 0xbc), nil
}

// mgf1XOR XORs out with MGF1-SHA-384(seed).
func mgf1XOR(out, seed []byte) {
	var counter [4]byte
	for done := 0; done < len(out); {
		h := sha512.New384()
		h.Write(seed)
		h.Write(counter[:])
		for _, b := range h.Sum(nil) {
			if done == len(out) {
				break
			}
			out[done] ^= b
			done++
		}
		binary.BigEndian.PutUint32(counter[:], binary.BigEndian.Uint32(counter[:])+1)
	}
}
