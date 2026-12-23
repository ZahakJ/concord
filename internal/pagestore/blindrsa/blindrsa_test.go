package blindrsa

import (
	"bufio"
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"math/big"
	"os"
	"strings"
	"sync"
	"testing"

	"filippo.io/bigmod"
)

// vector is one test vector of RFC 9474 Appendix A.
type vector struct {
	name string
	v    map[string][]byte
}

// rfcVectors reads testdata/rfc9474-appendix-a.txt: Appendix A of RFC 9474,
// lines 829 to 1427 of https://www.rfc-editor.org/rfc/rfc9474.txt, copied
// verbatim. Each "A.n." heading starts a vector; "key = hex" lines and
// their continuation lines are its values.
func rfcVectors(t testing.TB) []vector {
	t.Helper()
	f, err := os.Open("testdata/rfc9474-appendix-a.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var vs []vector
	var key string
	var hexes map[string]*strings.Builder
	flush := func() {
		if hexes == nil {
			return
		}
		v := vector{name: vs[len(vs)-1].name, v: map[string][]byte{}}
		for k, b := range hexes {
			raw, err := hex.DecodeString(b.String())
			if err != nil {
				t.Fatalf("%s %s: %v", v.name, k, err)
			}
			v.v[k] = raw
		}
		vs[len(vs)-1] = v
	}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "A.") && strings.Contains(line, "Test Vector"):
			flush()
			vs = append(vs, vector{name: line})
			hexes = map[string]*strings.Builder{}
			key = ""
		case hexes == nil || line == "":
			key = ""
		case strings.HasSuffix(line, " =") || strings.Contains(line, " = "):
			// "salt =" (empty) in A.2 and A.4, "msg_prefix =" in A.3 and A.4.
			k, val, _ := strings.Cut(line, " =")
			key = k
			hexes[key] = &strings.Builder{}
			hexes[key].WriteString(strings.TrimSpace(val))
		case key != "":
			hexes[key].WriteString(line)
		}
	}
	flush()
	return vs
}

func keyOf(t testing.TB, v map[string][]byte) *rsa.PrivateKey {
	t.Helper()
	e := new(big.Int).SetBytes(v["e"]).Int64()
	k := &rsa.PrivateKey{
		PublicKey: rsa.PublicKey{N: new(big.Int).SetBytes(v["n"]), E: int(e)},
		D:         new(big.Int).SetBytes(v["d"]),
		Primes:    []*big.Int{new(big.Int).SetBytes(v["p"]), new(big.Int).SetBytes(v["q"])},
	}
	if err := k.Validate(); err != nil {
		t.Fatal(err)
	}
	k.Precompute()
	return k
}

// TestRFC9474Vectors: every vector of Appendix A. A.1 is the variant this
// package is (RSABSSA-SHA384-PSS-Randomized) and runs through the public
// API end to end; the other three share its key and arithmetic and run
// through the same internals with their own salt length and preparation.
func TestRFC9474Vectors(t *testing.T) {
	vs := rfcVectors(t)
	if len(vs) != 4 {
		t.Fatalf("%d vectors in the appendix, want 4", len(vs))
	}
	for _, vec := range vs {
		t.Run(vec.name[:3], func(t *testing.T) {
			v := vec.v
			for _, k := range []string{"p", "q", "n", "e", "d", "msg", "prepared_msg", "encoded_msg", "inv", "blinded_msg", "blind_sig", "sig"} {
				if len(v[k]) == 0 {
					t.Fatalf("no %s", k)
				}
			}
			randomized := strings.Contains(vec.name, "Randomized")
			pss := !strings.Contains(vec.name, "PSSZERO")
			if want := append(append([]byte(nil), v["msg_prefix"]...), v["msg"]...); !bytes.Equal(v["prepared_msg"], want) || randomized != (len(v["msg_prefix"]) == PrefixLen) {
				t.Fatal("prepared_msg is not msg_prefix ‖ msg")
			}
			if pss != (len(v["salt"]) == SaltLen) || !pss && len(v["salt"]) != 0 {
				t.Fatalf("salt of %d bytes", len(v["salt"]))
			}
			sk, err := NewPrivateKey(keyOf(t, v))
			if err != nil {
				t.Fatal(err)
			}
			pk := sk.Public()
			if pk.Size() != 512 {
				t.Fatalf("modulus of %d bytes", pk.Size())
			}
			em, err := emsaPSSEncode(v["prepared_msg"], pk.n.BitLen()-1, v["salt"])
			if err != nil || !bytes.Equal(em, v["encoded_msg"]) {
				t.Fatalf("encoded_msg differs: %v", err)
			}
			inv, err := bigmod.NewNat().SetBytes(v["inv"], pk.n)
			if err != nil {
				t.Fatal(err)
			}
			blinded, binv, err := blind(rand.Reader, pk, v["prepared_msg"], v["salt"], inv)
			if err != nil || !bytes.Equal(blinded, v["blinded_msg"]) {
				t.Fatalf("blinded_msg differs: %v", err)
			}
			bsig, err := sk.BlindSign(blinded)
			if err != nil || !bytes.Equal(bsig, v["blind_sig"]) {
				t.Fatalf("blind_sig differs: %v", err)
			}
			sig, err := unblind(pk, bsig, inv)
			if err != nil || !bytes.Equal(sig, v["sig"]) {
				t.Fatalf("sig differs: %v", err)
			}
			h := sha512.Sum384(v["prepared_msg"])
			if err := rsa.VerifyPSS(pk.std, crypto.SHA384, h[:], v["sig"], &rsa.PSSOptions{SaltLength: len(v["salt"]), Hash: crypto.SHA384}); err != nil {
				t.Fatalf("crypto/rsa refuses the vector's sig: %v", err)
			}
			if !pss {
				return
			}
			sig, err = Finalize(pk, v["prepared_msg"], bsig, binv)
			if err != nil || !bytes.Equal(sig, v["sig"]) {
				t.Fatalf("Finalize: %v", err)
			}
			if err := Verify(pk, v["prepared_msg"], v["sig"]); err != nil {
				t.Fatal(err)
			}
			if randomized {
				if err := Verify(pk, v["msg"], v["sig"]); err == nil {
					t.Fatal("the sig verified without its prefix")
				}
			}
		})
	}
}

var (
	keyOnce sync.Once
	testSK  *PrivateKey
	testStd *rsa.PrivateKey
)

// testKey is one 2048-bit key for the package's tests.
func testKey(t testing.TB) *PrivateKey {
	t.Helper()
	keyOnce.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		testStd = k
		if testSK, err = NewPrivateKey(k); err != nil {
			panic(err)
		}
	})
	return testSK
}

func issue(t testing.TB, sk *PrivateKey, msg []byte) (prepared, sig []byte) {
	t.Helper()
	pk := sk.Public()
	prepared, err := Prepare(rand.Reader, msg)
	if err != nil {
		t.Fatal(err)
	}
	blinded, inv, err := Blind(rand.Reader, pk, prepared)
	if err != nil {
		t.Fatal(err)
	}
	bsig, err := sk.BlindSign(blinded)
	if err != nil {
		t.Fatal(err)
	}
	sig, err = Finalize(pk, prepared, bsig, inv)
	if err != nil {
		t.Fatal(err)
	}
	return prepared, sig
}

// TestRoundTrip: Prepare, Blind, BlindSign, Finalize and Verify on a
// 2048-bit key; any changed byte of the message or the signature fails.
func TestRoundTrip(t *testing.T) {
	sk := testKey(t)
	pk := sk.Public()
	prepared, sig := issue(t, sk, []byte("a token"))
	if len(prepared) != PrefixLen+7 || !bytes.Equal(prepared[PrefixLen:], []byte("a token")) {
		t.Fatal("prepared is not prefix ‖ msg")
	}
	if err := Verify(pk, prepared, sig); err != nil {
		t.Fatal(err)
	}
	for i := range prepared {
		p := bytes.Clone(prepared)
		p[i] ^= 1
		if Verify(pk, p, sig) == nil {
			t.Fatalf("a message changed at %d verified", i)
		}
	}
	for _, i := range []int{0, 1, len(sig) / 2, len(sig) - 1} {
		s := bytes.Clone(sig)
		s[i] ^= 1
		if Verify(pk, prepared, s) == nil {
			t.Fatalf("a signature changed at %d verified", i)
		}
	}
	if Verify(pk, prepared, sig[1:]) == nil || Verify(pk, prepared, append(bytes.Clone(sig), 0)) == nil {
		t.Fatal("a signature of the wrong length verified")
	}
	// crypto/rsa's own verifier agrees.
	h := sha512.Sum384(prepared)
	if err := rsa.VerifyPSS(&testStd.PublicKey, crypto.SHA384, h[:], sig, &rsa.PSSOptions{SaltLength: SaltLen}); err != nil {
		t.Fatal(err)
	}
	// Another key does not verify it.
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	osk, err := NewPrivateKey(other)
	if err != nil {
		t.Fatal(err)
	}
	if Verify(osk.Public(), prepared, sig) == nil {
		t.Fatal("another key verified the signature")
	}
}

// TestBlindIsRandom: the same prepared message blinds to unrelated bytes,
// and the same message prepares to different ones.
func TestBlindIsRandom(t *testing.T) {
	pk := testKey(t).Public()
	p1, _ := Prepare(rand.Reader, []byte("m"))
	p2, _ := Prepare(rand.Reader, []byte("m"))
	if bytes.Equal(p1, p2) {
		t.Fatal("two preparations are equal")
	}
	b1, _, err := Blind(rand.Reader, pk, p1)
	if err != nil {
		t.Fatal(err)
	}
	b2, _, err := Blind(rand.Reader, pk, p1)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(b1, b2) {
		t.Fatal("two blindings are equal")
	}
}

// TestCTInverse: ctInverse is the inverse.
func TestCTInverse(t *testing.T) {
	N := testKey(t).Public().n
	one := bigmod.NewNat().SetUint(1).ExpandFor(N)
	for range 50 {
		a, err := randomNat(rand.Reader, N)
		if err != nil {
			t.Fatal(err)
		}
		r, err := ctInverse(rand.Reader, a, N)
		if err != nil {
			t.Fatal(err)
		}
		if bigmod.NewNat().ExpandFor(N).Mod(a, N).Mul(r, N).Equal(one) != 1 {
			t.Fatal("a · ctInverse(a) is not 1")
		}
	}
	// A non-unit (a multiple of p) has none.
	p := testStd.Primes[0].Bytes()
	a, err := bigmod.NewNat().SetBytes(p, N)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctInverse(rand.Reader, a, N); !errors.Is(err, ErrBlinding) {
		t.Fatalf("an inverse of p: %v", err)
	}
}

// TestBlindSignFaultCheck: a fault in the private key operation (here a
// corrupted dP, as a glitch would give) is caught by the check of RFC 9474
// §4.3 and nothing is returned, so the bad signature that would give away a
// factor of n never leaves.
func TestBlindSignFaultCheck(t *testing.T) {
	sk := testKey(t)
	bad := *sk
	bad.dP = bytes.Clone(sk.dP)
	bad.dP[len(bad.dP)-1] ^= 2
	prepared, _ := Prepare(rand.Reader, []byte("m"))
	blinded, _, err := Blind(rand.Reader, sk.Public(), prepared)
	if err != nil {
		t.Fatal(err)
	}
	out, err := bad.BlindSign(blinded)
	if !errors.Is(err, ErrSigningFailure) || out != nil {
		t.Fatalf("a faulty signature was returned: %v", err)
	}
	if _, err := sk.BlindSign(blinded); err != nil {
		t.Fatal(err)
	}
}

// TestBlindSignRange: a blinded message must be modulus_len bytes and
// below n.
func TestBlindSignRange(t *testing.T) {
	sk := testKey(t)
	pk := sk.Public()
	n := pk.nb
	nm1 := new(big.Int).Sub(new(big.Int).SetBytes(n), big.NewInt(1)).FillBytes(make([]byte, len(n)))
	for name, c := range map[string]struct {
		in   []byte
		want error
	}{
		"n":          {n, ErrOutOfRange},
		"all ones":   {bytes.Repeat([]byte{0xff}, len(n)), ErrOutOfRange},
		"short":      {n[1:], ErrInputSize},
		"long":       {append([]byte{0}, n...), ErrInputSize},
		"empty":      {nil, ErrInputSize},
		"n-1 is in":  {nm1, nil},
		"zero is in": {make([]byte, len(n)), nil},
	} {
		_, err := sk.BlindSign(c.in)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// TestKeySizes: a public key under 2048 bits, or over 4096, is refused, as
// are an even n, an even or tiny e, and a padded n.
func TestKeySizes(t *testing.T) {
	small, err := rsa.GenerateKey(rand.Reader, 1024)
	if err == nil {
		if _, err := NewPrivateKey(small); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("a 1024-bit key: %v", err)
		}
		if _, err := NewPublicKey(small.N.Bytes(), small.E); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("a 1024-bit public key: %v", err)
		}
	}
	odd := func(bits int) []byte {
		b := make([]byte, (bits+7)/8)
		for i := range b {
			b[i] = 0xa5
		}
		b[0] = byte(0xff >> (8*len(b) - bits))
		b[len(b)-1] |= 1
		return b
	}
	for name, c := range map[string]struct {
		n  []byte
		e  int
		ok bool
	}{
		"2047 bits":  {odd(2047), 65537, false},
		"2048 bits":  {odd(2048), 65537, true},
		"4096 bits":  {odd(4096), 65537, true},
		"4097 bits":  {odd(4097), 65537, false},
		"even n":     {append(odd(2048)[:255], 0x02), 65537, false},
		"padded n":   {append([]byte{0}, odd(2048)...), 65537, false},
		"e = 1":      {odd(2048), 1, false},
		"e even":     {odd(2048), 65536, false},
		"e = 2^31":   {odd(2048), 1 << 31, false},
		"empty n":    {nil, 65537, false},
		"e = 3 ok":   {odd(2048), 3, true},
		"no modulus": {[]byte{1}, 65537, false},
	} {
		pk, err := NewPublicKey(c.n, c.e)
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
		if err == nil {
			back, err := ParsePublicKey(pk.Bytes())
			if err != nil || !back.Equal(pk) {
				t.Errorf("%s: no round trip: %v", name, err)
			}
		}
	}
}

// TestFinalizeRefuses: a blind signature that is not the issuer's, of the
// wrong length or over n, or an inverse made for another key, gives no
// signature.
func TestFinalizeRefuses(t *testing.T) {
	sk := testKey(t)
	pk := sk.Public()
	prepared, _ := Prepare(rand.Reader, []byte("m"))
	blinded, inv, err := Blind(rand.Reader, pk, prepared)
	if err != nil {
		t.Fatal(err)
	}
	bsig, err := sk.BlindSign(blinded)
	if err != nil {
		t.Fatal(err)
	}
	wrong := bytes.Clone(bsig)
	wrong[10] ^= 1
	if _, err := Finalize(pk, prepared, wrong, inv); !errors.Is(err, ErrInvalidSig) {
		t.Errorf("a changed blind signature: %v", err)
	}
	if _, err := Finalize(pk, prepared, bsig[1:], inv); !errors.Is(err, ErrInputSize) {
		t.Errorf("a short blind signature: %v", err)
	}
	if _, err := Finalize(pk, prepared, pk.nb, inv); !errors.Is(err, ErrInvalidSig) {
		t.Errorf("n as a blind signature: %v", err)
	}
	if _, err := Finalize(pk, append([]byte{1}, prepared...), bsig, inv); !errors.Is(err, ErrInvalidSig) {
		t.Errorf("another message: %v", err)
	}
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	osk, _ := NewPrivateKey(other)
	_, oinv, err := Blind(rand.Reader, osk.Public(), prepared)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Finalize(pk, prepared, bsig, oinv); err == nil {
		t.Error("an inverse of another key")
	}
	if _, err := Finalize(pk, prepared, bsig, nil); err == nil {
		t.Error("no inverse")
	}
	if _, err := Finalize(pk, prepared, bsig, inv); err != nil {
		t.Fatal(err)
	}
}

// TestRandomFails: a random source that fails gives an error, never a
// fixed value.
func TestRandomFails(t *testing.T) {
	pk := testKey(t).Public()
	empty := bytes.NewReader(nil)
	if _, err := Prepare(empty, []byte("m")); !errors.Is(err, ErrRandom) {
		t.Error(err)
	}
	if _, _, err := Blind(empty, pk, []byte("m")); !errors.Is(err, ErrRandom) {
		t.Error(err)
	}
	// Salt, then the inverse, then the unit of ctInverse: each read fails.
	for _, n := range []int{SaltLen + 3, SaltLen + pk.Size() + 3} {
		if _, _, err := Blind(bytes.NewReader(make([]byte, n)), pk, []byte("m")); !errors.Is(err, ErrRandom) {
			t.Errorf("after %d bytes: %v", n, err)
		}
	}
}

func FuzzParsePublicKey(f *testing.F) {
	f.Add(testKey(f).Public().Bytes())
	f.Add([]byte{0, 1, 0, 1})
	f.Fuzz(func(t *testing.T, b []byte) {
		pk, err := ParsePublicKey(b)
		if err != nil {
			return
		}
		if !bytes.Equal(pk.Bytes(), b) {
			t.Fatal("no round trip")
		}
		if pk.n.BitLen() < MinBits || pk.n.BitLen() > MaxBits || pk.e < 3 || pk.e&1 == 0 {
			t.Fatal("a bad key parsed")
		}
	})
}

// FuzzBlindSign: any input either is refused or signs to something that
// raises back to it.
func FuzzBlindSign(f *testing.F) {
	sk := testKey(f)
	f.Add(make([]byte, sk.Public().Size()))
	f.Add(sk.Public().nb)
	f.Fuzz(func(t *testing.T, b []byte) {
		s, err := sk.BlindSign(b)
		if err != nil {
			return
		}
		e := big.NewInt(int64(sk.pub.e))
		if new(big.Int).Exp(new(big.Int).SetBytes(s), e, sk.pub.std.N).Cmp(new(big.Int).SetBytes(b)) != 0 {
			t.Fatal("s^e is not the input")
		}
	})
}

// FuzzVerify: no signature but the issued one verifies.
func FuzzVerify(f *testing.F) {
	sk := testKey(f)
	prepared, sig := issue(f, sk, []byte("m"))
	f.Add(prepared, sig)
	f.Fuzz(func(t *testing.T, p, s []byte) {
		if Verify(sk.Public(), p, s) == nil && !(bytes.Equal(p, prepared) && bytes.Equal(s, sig)) {
			t.Fatal("a forgery verified")
		}
	})
}

// TestBlindRefusesNonUnit: an encoded message that shares a factor with n
// is refused ("invalid input", RFC 9474 §4.2 step 5). Only a bad key gives
// one: here n = 3x, so about a third of all messages do.
func TestBlindRefusesNonUnit(t *testing.T) {
	for {
		x, err := rand.Prime(rand.Reader, 2047)
		if err != nil {
			t.Fatal(err)
		}
		n := new(big.Int).Mul(x, big.NewInt(3))
		if n.BitLen() != 2049 {
			continue
		}
		pk, err := NewPublicKey(n.Bytes(), 65537)
		if err != nil {
			t.Fatal(err)
		}
		invalid := 0
		for range 40 {
			p, _ := Prepare(rand.Reader, []byte("m"))
			if _, _, err := Blind(rand.Reader, pk, p); errors.Is(err, ErrInvalidInput) {
				invalid++
			}
		}
		if invalid == 0 {
			t.Fatal("no message sharing a factor with n was refused")
		}
		return
	}
}
