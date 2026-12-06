package mbxseal

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/mlkem"
	"crypto/mlkem/mlkemtest"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"io"
	"os"
	"strings"
	"testing"

	"golang.org/x/crypto/curve25519"
	xhkdf "golang.org/x/crypto/hkdf"
)

// det derives fixed test inputs from labels at run time, so no key material
// sits in the source.
func det(label string, n int) []byte {
	h := sha512.Sum512([]byte("concord mbx test vector " + label))
	return h[:n]
}

func keysFor(t *testing.T, label string) *Keys {
	t.Helper()
	k, err := DeriveKeys(det(label+" account seed", 32))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// The X25519 half must be the key version 1 builds derive and publish, or
// an old peer's envelopes would stop opening after the update.
func TestX25519MatchesVersion1Derivation(t *testing.T) {
	seed := det("v1 compat", 32)
	var priv [32]byte
	_, _ = io.ReadFull(xhkdf.New(sha256.New, seed, nil, []byte("concord-mbx-enc-v1")), priv[:])
	pub, err := curve25519.X25519(priv[:], curve25519.Basepoint)
	if err != nil {
		t.Fatal(err)
	}
	k, err := DeriveKeys(seed)
	if err != nil {
		t.Fatal(err)
	}
	if kp := k.Public(); !bytes.Equal(kp.X25519[:], pub) {
		t.Fatal("X25519 mailbox key differs from the version 1 derivation")
	}
	if len(k.Public().KEM) != mlkem.EncapsulationKeySize768 {
		t.Fatal("no ML-KEM key")
	}
	// Deterministic: the same seed gives the same ML-KEM key on every device.
	k2, _ := DeriveKeys(seed)
	if !bytes.Equal(k.Public().KEM, k2.Public().KEM) {
		t.Fatal("ML-KEM key not reproducible from the seed")
	}
}

func TestRoundTrips(t *testing.T) {
	b := keysFor(t, "bob")
	env, err := Seal(b.Public(), []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if env[0] != 0x02 || len(env) != V2Overhead+5 {
		t.Fatalf("not a version 2 envelope: %d bytes", len(env))
	}
	p, v, err := b.Open(env)
	if err != nil || v != 2 || string(p) != "hello" {
		t.Fatal(p, v, err)
	}
	env1, err := SealV1(b.Public().X25519, []byte("old"))
	if err != nil {
		t.Fatal(err)
	}
	p, v, err = b.Open(env1)
	if err != nil || v != 1 || string(p) != "old" {
		t.Fatal(p, v, err)
	}
	// Someone else's keys open neither.
	c := keysFor(t, "carol")
	if _, _, err := c.Open(env); err == nil {
		t.Fatal("v2 opened by the wrong recipient")
	}
	if _, _, err := c.Open(env1); err == nil {
		t.Fatal("v1 opened by the wrong recipient")
	}
	// Seal refuses a device with no ML-KEM key instead of falling back.
	if _, err := Seal(Public{X25519: b.Public().X25519}, []byte("x")); err == nil {
		t.Fatal("Seal fell back for a classical-only device")
	}
}

// One version 1 envelope in 256 begins with 0x02. It must still open as
// version 1 even though it is first tried as version 2.
func TestV1StartingWith02(t *testing.T) {
	b := keysFor(t, "bob")
	payload := bytes.Repeat([]byte("p"), V2Overhead) // long enough to look like v2
	for i := 0; i < 5000; i++ {
		env, err := SealV1(b.Public().X25519, payload)
		if err != nil {
			t.Fatal(err)
		}
		if env[0] != 0x02 {
			continue
		}
		p, v, err := b.Open(env)
		if err != nil || v != 1 || !bytes.Equal(p, payload) {
			t.Fatal("v1 envelope starting with 0x02 did not open as v1", v, err)
		}
		return
	}
	t.Skip("no v1 envelope began with 0x02 in 5000 tries")
}

// ---- fixed vector ----

var vectorPayload = []byte(`{"g":"Z3JvdXA=","c":"Zml4ZWQ="}`)

func vectorEnvelope(t *testing.T, label string) []byte {
	t.Helper()
	b := keysFor(t, "bob")
	eph, err := ecdh.X25519().NewPrivateKey(det("ephemeral", 32))
	if err != nil {
		t.Fatal(err)
	}
	env, err := sealV2(label, b.Public(), vectorPayload, eph, func(ek *mlkem.EncapsulationKey768) ([]byte, []byte, error) {
		return mlkemtest.Encapsulate768(ek, det("encapsulation", 32))
	}, det("nonce", 12))
	if err != nil {
		t.Fatal(err)
	}
	return env
}

// A version 2 envelope from fixed inputs must not change, so a change to the
// format or key schedule is deliberate. testdata/v2_go.hex holds it, and
// testdata/vector.py (a second implementation, Python's cryptography) opens
// that file and recomputes every step independently.
func TestV2Vector(t *testing.T) {
	env := vectorEnvelope(t, Label)
	if os.Getenv("MBX_WRITE_VECTOR") == "1" {
		_ = os.WriteFile("testdata/v2_go.hex", []byte(hex.EncodeToString(env)+"\n"), 0o644)
	}
	sum := sha256.Sum256(env)
	const want = "879b993d262a72b5bdd1e11c79ab6045baaff5b954ac45866f407bfc4180a753" // also opened by testdata/vector.py
	if got := hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("version 2 envelope changed: sha256 %s, %d bytes", got, len(env))
	}
	file, err := os.ReadFile("testdata/v2_go.hex")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(file)) != hex.EncodeToString(env) {
		t.Fatal("testdata/v2_go.hex does not match the vector")
	}
	p, v, err := keysFor(t, "bob").Open(env)
	if err != nil || v != 2 || !bytes.Equal(p, vectorPayload) {
		t.Fatal(v, err)
	}
}

// testdata/v2_python.hex was sealed by testdata/vector.py, not by this
// package, to the same fixed recipient.
func TestOpensPythonEnvelope(t *testing.T) {
	file, err := os.ReadFile("testdata/v2_python.hex")
	if err != nil {
		t.Fatal(err)
	}
	env, err := hex.DecodeString(strings.TrimSpace(string(file)))
	if err != nil {
		t.Fatal(err)
	}
	p, v, err := keysFor(t, "bob").Open(env)
	if err != nil || v != 2 || string(p) != "sealed by the python implementation" {
		t.Fatal(string(p), v, err)
	}
}

// ---- negative twins of the vector ----

func TestV2NegativeTwins(t *testing.T) {
	b := keysFor(t, "bob")
	env := vectorEnvelope(t, Label)
	other := func() []byte { // a second valid envelope to the same recipient
		e, err := Seal(b.Public(), vectorPayload)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}()
	cp := func() []byte { return append([]byte(nil), env...) }
	twins := map[string][]byte{
		"truncated by one":      env[:len(env)-1],
		"truncated to header":   env[:HeaderSize],
		"truncated mid-ct":      env[:offNonce-1],
		"empty":                 nil,
		"wrong label":           vectorEnvelope(t, "concord mailbox v1"),
		"version byte 0x01":     func() []byte { e := cp(); e[0] = 0x01; return e }(),
		"version byte 0x03":     func() []byte { e := cp(); e[0] = 0x03; return e }(),
		"ephemeral flipped":     func() []byte { e := cp(); e[offEph] ^= 1; return e }(),
		"kem ct flipped":        func() []byte { e := cp(); e[offCT+100] ^= 1; return e }(),
		"nonce flipped":         func() []byte { e := cp(); e[offNonce] ^= 1; return e }(),
		"body flipped":          func() []byte { e := cp(); e[HeaderSize] ^= 1; return e }(),
		"tag flipped":           func() []byte { e := cp(); e[len(e)-1] ^= 1; return e }(),
		"swapped ephemeral":     func() []byte { e := cp(); copy(e[offEph:offCT], other[offEph:offCT]); return e }(),
		"swapped kem ct":        func() []byte { e := cp(); copy(e[offCT:offNonce], other[offCT:offNonce]); return e }(),
		"swapped nonce":         func() []byte { e := cp(); copy(e[offNonce:HeaderSize], other[offNonce:HeaderSize]); return e }(),
		"ephemeral and ct swap": func() []byte { e := cp(); copy(e[offEph:offNonce], other[offEph:offNonce]); return e }(),
		"extra byte":            append(cp(), 0),
	}
	for name, e := range twins {
		if _, v, err := b.Open(e); err == nil {
			t.Errorf("%s: opened (version %d)", name, v)
		}
	}
	// Downgrade attempt: the ciphertext of a v2 envelope re-labelled as v1
	// bytes does not open as v1 either (different key, different layout).
	if _, _, err := b.Open(env[1:]); err == nil {
		t.Error("v2 body opened as v1")
	}
}

// The combiner must use both secrets: an envelope whose key was derived with
// either half zeroed does not open.
func TestBothHalvesMatter(t *testing.T) {
	b := keysFor(t, "bob")
	eph, _ := ecdh.X25519().NewPrivateKey(det("ephemeral", 32))
	zeroKEM := func(ek *mlkem.EncapsulationKey768) ([]byte, []byte, error) {
		_, ct, err := mlkemtest.Encapsulate768(ek, det("encapsulation", 32))
		return make([]byte, 32), ct, err
	}
	env, err := sealV2(Label, b.Public(), vectorPayload, eph, zeroKEM, det("nonce", 12))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.Open(env); err == nil {
		t.Fatal("opened with the ML-KEM secret replaced")
	}
	// X25519 half: seal to the right ML-KEM key but a different X25519 key.
	wrongX := b.Public()
	wrongX.X25519 = keysFor(t, "carol").Public().X25519
	env, err = Seal(wrongX, vectorPayload)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.Open(env); err == nil {
		t.Fatal("opened with the X25519 half wrong")
	}
}

// ---- advert ----

func TestAdvert(t *testing.T) {
	acct := ed25519.NewKeyFromSeed(det("account seed", 32))
	device := det("device", 32)
	k := keysFor(t, "bob")
	raw, err := SignAdvert(acct, device, k.Public())
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != AdvertSize {
		t.Fatalf("advert is %d bytes", len(raw))
	}
	a, err := ParseAdvert(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Account, acct.Public().(ed25519.PublicKey)) || !bytes.Equal(a.Device, device) ||
		a.Pub.X25519 != k.Public().X25519 || !bytes.Equal(a.Pub.KEM, k.Public().KEM) {
		t.Fatal("advert fields do not round-trip")
	}
	// Every byte is covered by the signature.
	for _, off := range []int{0, 1, 33, 65, 97, 97 + 600, advSigned - 1, advSigned, AdvertSize - 1} {
		bad := append([]byte(nil), raw...)
		bad[off] ^= 1
		if _, err := ParseAdvert(bad); err == nil {
			t.Errorf("advert with byte %d flipped verified", off)
		}
	}
	if _, err := ParseAdvert(raw[:AdvertSize-1]); err == nil {
		t.Error("truncated advert verified")
	}
	if _, err := ParseAdvert(append(append([]byte(nil), raw...), 0)); err == nil {
		t.Error("long advert verified")
	}
	// A different account cannot vouch for this one's device: swapping in
	// another account's key and signature breaks the signature.
	mallory := ed25519.NewKeyFromSeed(det("mallory", 32))
	forged, _ := SignAdvert(mallory, device, k.Public())
	swapped := append([]byte(nil), raw...)
	copy(swapped[advSigned:], forged[advSigned:])
	if _, err := ParseAdvert(swapped); err == nil {
		t.Error("advert with a swapped signature verified")
	}
	// Signed under a different context: not an advert.
	other := append([]byte(nil), raw[:advSigned]...)
	other = append(other, ed25519.Sign(acct, append([]byte("concord mbx-pq advert v0\x00"), raw[:advSigned]...))...)
	if _, err := ParseAdvert(other); err == nil {
		t.Error("advert signed under another context verified")
	}
}
