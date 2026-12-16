package pqwelcome

import (
	"bytes"
	"crypto/ecdh"
	"crypto/mlkem"
	"crypto/mlkem/mlkemtest"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
)

// det is fixed test input: the first n bytes of SHA-512 over a label.
func det(label string, n int) []byte {
	sum := sha512.Sum512([]byte("concord pqw test vector " + label))
	return sum[:n]
}

func fixedKeys(t testing.TB, who string) *Keys {
	t.Helper()
	x, err := ecdh.X25519().NewPrivateKey(det(who+" x25519", 32))
	if err != nil {
		t.Fatal(err)
	}
	dk, err := mlkem.NewDecapsulationKey768(det(who+" mlkem", 64))
	if err != nil {
		t.Fatal(err)
	}
	return newKeys(x, dk)
}

var (
	vecBinding = Binding{GroupID: []byte("group id of the vector"), KeyPackage: []byte("the joiner's key package, whole")}
	vecContent = Content{Epoch: 7, Flags: FlagClean, Secret: det("resumption secret", 32)}
)

func fixedEncap(ek *mlkem.EncapsulationKey768) ([]byte, []byte) {
	ss, ct, err := mlkemtest.Encapsulate768(ek, det("encapsulation", 32))
	if err != nil {
		panic(err)
	}
	return ss, ct
}

func vectorSeal(t testing.TB, label string) []byte {
	t.Helper()
	eph, err := ecdh.X25519().NewPrivateKey(det("ephemeral", 32))
	if err != nil {
		t.Fatal(err)
	}
	s, err := seal(label, fixedKeys(t, "joiner").Offer(), vecBinding, vecContent, eph, fixedEncap, det("nonce", 12))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func sameContent(a, b Content) bool {
	return a.Epoch == b.Epoch && a.Flags == b.Flags && bytes.Equal(a.Secret, b.Secret)
}

func TestRoundTrip(t *testing.T) {
	k, err := NewKeys()
	if err != nil {
		t.Fatal(err)
	}
	if len(k.Offer()) != OfferSize {
		t.Fatalf("offer is %d bytes, want %d", len(k.Offer()), OfferSize)
	}
	c := Content{Epoch: 1 << 40, Flags: 0, Secret: det("s", 32)}
	b := Binding{GroupID: []byte("g"), KeyPackage: []byte("kp")}
	s, err := Seal(k.Offer(), b, c)
	if err != nil {
		t.Fatal(err)
	}
	if len(s) != SealSize || SealSize != 1190 {
		t.Fatalf("seal is %d bytes, SealSize %d", len(s), SealSize)
	}
	got, err := k.Open(s, b)
	if err != nil || !sameContent(got, c) {
		t.Fatal(got, err)
	}
	// Two seals of the same content share nothing after the version byte.
	s2, _ := Seal(k.Offer(), b, c)
	if bytes.Equal(s[1:33], s2[1:33]) || bytes.Equal(s[headerSize:], s2[headerSize:]) {
		t.Fatal("two seals repeat an ephemeral key or a ciphertext")
	}
}

// A seal from fixed inputs must not change, so a change to the format or the
// key schedule is deliberate. testdata/seal_go.hex holds it, and
// testdata/vector.py (Python's cryptography, no Concord code) opens that file
// and recomputes every step.
func TestVector(t *testing.T) {
	s := vectorSeal(t, Label)
	if os.Getenv("PQW_WRITE_VECTOR") == "1" {
		_ = os.WriteFile("testdata/seal_go.hex", []byte(hex.EncodeToString(s)+"\n"), 0o644)
		_ = os.WriteFile("testdata/offer_go.hex", []byte(hex.EncodeToString(fixedKeys(t, "joiner").Offer())+"\n"), 0o644)
	}
	sum := sha256.Sum256(s)
	const want = "65545f29715f43c84d898090b4bee4acb64dc50b6856cca9ec1802d1a01ce713" // also opened by testdata/vector.py
	if got := hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("seal changed: sha256 %s, %d bytes", got, len(s))
	}
	file, err := os.ReadFile("testdata/seal_go.hex")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(file)) != hex.EncodeToString(s) {
		t.Fatal("testdata/seal_go.hex does not match the vector")
	}
	got, err := fixedKeys(t, "joiner").Open(s, vecBinding)
	if err != nil || !sameContent(got, vecContent) {
		t.Fatal(got, err)
	}
}

// testdata/seal_python.hex was sealed by testdata/vector.py to the same
// fixed offer.
func TestOpensPythonSeal(t *testing.T) {
	file, err := os.ReadFile("testdata/seal_python.hex")
	if err != nil {
		t.Fatal(err)
	}
	s, err := hex.DecodeString(strings.TrimSpace(string(file)))
	if err != nil {
		t.Fatal(err)
	}
	got, err := fixedKeys(t, "joiner").Open(s, vecBinding)
	if err != nil {
		t.Fatal(err)
	}
	want := Content{Epoch: 9, Flags: 0, Secret: det("python secret", 32)}
	if !sameContent(got, want) {
		t.Fatalf("python seal opened to %+v", got)
	}
}

// The key must depend on both secrets: a seal whose key was derived with
// either half replaced does not open.
func TestBothHalvesMatter(t *testing.T) {
	k := fixedKeys(t, "joiner")
	eph, _ := ecdh.X25519().NewPrivateKey(det("ephemeral", 32))
	zeroKEM := func(ek *mlkem.EncapsulationKey768) ([]byte, []byte) {
		_, ct := fixedEncap(ek)
		return make([]byte, 32), ct
	}
	s, err := seal(Label, k.Offer(), vecBinding, vecContent, eph, zeroKEM, det("nonce", 12))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Open(s, vecBinding); !errors.Is(err, ErrOpen) {
		t.Fatal("opened with the ML-KEM secret replaced:", err)
	}
	// The X25519 half: the right ML-KEM key beside another X25519 key.
	mixed := k.Offer()
	copy(mixed[1:33], fixedKeys(t, "other").Offer()[1:33])
	s, err = Seal(mixed, vecBinding, vecContent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Open(s, vecBinding); !errors.Is(err, ErrOpen) {
		t.Fatal("opened with the X25519 half wrong:", err)
	}
	// And the ML-KEM half the same way.
	mixed = k.Offer()
	copy(mixed[33:], fixedKeys(t, "other").Offer()[33:])
	s, _ = Seal(mixed, vecBinding, vecContent)
	if _, err := k.Open(s, vecBinding); !errors.Is(err, ErrOpen) {
		t.Fatal("opened with the ML-KEM half wrong:", err)
	}
}

// Every twin differs from the vector in one thing, and none opens.
func TestNegativeTwins(t *testing.T) {
	k := fixedKeys(t, "joiner")
	good := vectorSeal(t, Label)
	if _, err := k.Open(good, vecBinding); err != nil {
		t.Fatal(err)
	}
	t.Run("another group", func(t *testing.T) {
		b := vecBinding
		b.GroupID = []byte("another group")
		if _, err := k.Open(good, b); !errors.Is(err, ErrOpen) {
			t.Fatal(err)
		}
	})
	t.Run("another key package", func(t *testing.T) {
		b := vecBinding
		b.KeyPackage = []byte("another key package")
		if _, err := k.Open(good, b); !errors.Is(err, ErrOpen) {
			t.Fatal(err)
		}
	})
	t.Run("another label", func(t *testing.T) {
		if _, err := k.Open(vectorSeal(t, "concord mailbox v2"), vecBinding); !errors.Is(err, ErrOpen) {
			t.Fatal(err)
		}
	})
	t.Run("another joiner", func(t *testing.T) {
		if _, err := fixedKeys(t, "other").Open(good, vecBinding); !errors.Is(err, ErrOpen) {
			t.Fatal(err)
		}
	})
	t.Run("every byte", func(t *testing.T) {
		for i := range good {
			bad := append([]byte(nil), good...)
			bad[i] ^= 0x01
			if _, err := k.Open(bad, vecBinding); err == nil {
				t.Fatalf("opened with byte %d changed", i)
			}
		}
	})
	t.Run("lengths", func(t *testing.T) {
		for _, bad := range [][]byte{nil, good[:SealSize-1], append(append([]byte(nil), good...), 0)} {
			if _, err := k.Open(bad, vecBinding); !errors.Is(err, ErrMalformed) {
				t.Fatal(len(bad), err)
			}
		}
	})
}

func TestOfferChecks(t *testing.T) {
	good := fixedKeys(t, "joiner").Offer()
	if err := CheckOffer(good); err != nil {
		t.Fatal(err)
	}
	wrongVersion := append([]byte(nil), good...)
	wrongVersion[0] = 0x02
	// An ML-KEM key with a coefficient out of range is refused by FIPS 203's
	// input check; all-ones is such a key.
	badKEM := append([]byte(nil), good...)
	for i := 33; i < len(badKEM)-32; i++ {
		badKEM[i] = 0xff
	}
	for name, bad := range map[string][]byte{
		"empty": nil, "short": good[:OfferSize-1], "long": append(append([]byte(nil), good...), 0),
		"version": wrongVersion, "ml-kem key": badKEM,
	} {
		if err := CheckOffer(bad); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := Seal(bad, vecBinding, vecContent); err == nil {
			t.Errorf("%s: sealed to it", name)
		}
	}
	if _, err := Seal(good, vecBinding, Content{Secret: make([]byte, 31)}); !errors.Is(err, ErrMalformed) {
		t.Error("sealed a short secret:", err)
	}
}

func BenchmarkNewKeys(b *testing.B) {
	for b.Loop() {
		if _, err := NewKeys(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSeal(b *testing.B) {
	offer := fixedKeys(b, "joiner").Offer()
	for b.Loop() {
		if _, err := Seal(offer, vecBinding, vecContent); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkOpen(b *testing.B) {
	k := fixedKeys(b, "joiner")
	s, _ := Seal(k.Offer(), vecBinding, vecContent)
	for b.Loop() {
		if _, err := k.Open(s, vecBinding); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMLKEM768Encapsulate(b *testing.B) {
	dk, _ := mlkem.GenerateKey768()
	ek := dk.EncapsulationKey()
	for b.Loop() {
		ek.Encapsulate()
	}
}

func BenchmarkMLKEM768Decapsulate(b *testing.B) {
	dk, _ := mlkem.GenerateKey768()
	_, ct := dk.EncapsulationKey().Encapsulate()
	for b.Loop() {
		if _, err := dk.Decapsulate(ct); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMLKEM768GenerateKey(b *testing.B) {
	for b.Loop() {
		if _, err := mlkem.GenerateKey768(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkX25519(b *testing.B) {
	k, _ := ecdh.X25519().NewPrivateKey(det("a", 32))
	p, _ := ecdh.X25519().NewPrivateKey(det("b", 32))
	for b.Loop() {
		if _, err := k.ECDH(p.PublicKey()); err != nil {
			b.Fatal(err)
		}
	}
}
