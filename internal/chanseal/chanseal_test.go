package chanseal

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"testing"
)

type acct struct {
	fpr  string
	priv ed25519.PrivateKey
}

func newAccts(t testing.TB, n int) ([]acct, []Recipient) {
	t.Helper()
	as := make([]acct, n)
	rs := make([]Recipient, n)
	for i := range as {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		as[i] = acct{fmt.Sprintf("F%05d", i), priv}
		rs[i] = Recipient{Fingerprint: as[i].fpr, AccountKey: pub}
	}
	return as, rs
}

func TestFrameRoundTrip(t *testing.T) {
	k, _ := NewKey()
	b, err := Seal(k, "g1", "c1", []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if !IsSealed(b) {
		t.Fatal("not recognised as sealed")
	}
	if got, want := len(b)-len("hello"), Overhead("c1"); got != want {
		t.Fatalf("overhead %d, Overhead says %d", got, want)
	}
	t.Logf("overhead for a 20-char channel id: %d bytes", Overhead("01234567890123456789"))
	var probe map[string]any
	if json.Unmarshal(b, &probe) == nil {
		t.Fatal("a sealed frame decodes as JSON; an older build would not drop it")
	}
	ch, id, ok := Peek(b)
	if !ok || ch != "c1" || id != IDOf(k) {
		t.Fatalf("peek = %q %x %v", ch, id, ok)
	}
	ch, pt, err := Open(k, "g1", b)
	if err != nil || ch != "c1" || string(pt) != "hello" {
		t.Fatalf("open = %q %q %v", ch, pt, err)
	}
	// Other key, other guild: refused.
	k2, _ := NewKey()
	if _, _, err := Open(k2, "g1", b); err == nil {
		t.Fatal("opened under another key")
	}
	if _, _, err := Open(k, "g2", b); err == nil {
		t.Fatal("opened for another guild")
	}
}

// A frame moved to another channel, or with any byte of its body flipped,
// does not open.
func TestFrameTamper(t *testing.T) {
	k, _ := NewKey()
	b, _ := Seal(k, "g1", "c1", []byte("the quick brown fox"))
	f, _ := parseFrame(b)
	moved := f
	moved.Ch = "c2"
	mb := moved.marshal()
	if _, _, err := Open(k, "g1", mb); err == nil {
		t.Fatal("frame moved to another channel opened")
	}
	for _, field := range []*[]byte{&f.N, &f.C} {
		for i := 0; i < len(*field); i++ {
			for bit := 0; bit < 8; bit++ {
				orig := (*field)[i]
				(*field)[i] ^= 1 << bit
				if _, _, err := Open(k, "g1", f.marshal()); err == nil {
					t.Fatalf("flipped bit %d of byte %d opened", bit, i)
				}
				(*field)[i] = orig
			}
		}
	}
	// The key id is checked before the AEAD.
	f.K[0] ^= 1
	if _, _, err := Open(k, "g1", f.marshal()); err == nil {
		t.Fatal("frame with a foreign key id opened")
	}
}

func TestPlainMessageIsNotSealed(t *testing.T) {
	for _, b := range []string{`{"id":"m1","x":1}`, `{}`, ``, "\x00CS\x01", "\x00CS\x01\x00"} {
		if _, _, ok := Peek([]byte(b)); ok {
			t.Fatalf("%s peeked as sealed", b)
		}
	}
}

func TestGrantUnwrap(t *testing.T) {
	as, rs := newAccts(t, 5)
	k, _ := NewKey()
	g, err := Mint(k, "g1", "c1", rs[:3], as[0].priv, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Verify(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		got, err := g.Unwrap(as[i].fpr, as[i].priv)
		if err != nil || got != k {
			t.Fatalf("recipient %d: %v", i, err)
		}
	}
	// Not a recipient.
	if _, err := g.Unwrap(as[3].fpr, as[3].priv); err != ErrNotForUs {
		t.Fatalf("outsider: %v", err)
	}
	// An outsider who claims a recipient's fingerprint gets nothing: the wrap
	// is to the recipient's key.
	if _, err := g.Unwrap(as[1].fpr, as[4].priv); err == nil {
		t.Fatal("wrap opened under another account key")
	}
}

// Every bit of a grant is covered: flipping any byte of its signed fields
// breaks the signature, and a re-signed grant with a swapped key fails the id
// check.
func TestGrantTamper(t *testing.T) {
	as, rs := newAccts(t, 2)
	k, _ := NewKey()
	g, _ := Mint(k, "g1", "c1", rs, as[0].priv, 7)
	raw, _ := json.Marshal(g)
	for i := range raw {
		mut := append([]byte(nil), raw...)
		mut[i] ^= 0x01
		var h Grant
		if json.Unmarshal(mut, &h) != nil {
			continue
		}
		if h.Verify() == nil {
			// Survived the signature: the mutation must have been a no-op on the
			// decoded value (JSON whitespace / case-folded key).
			hb, _ := json.Marshal(&h)
			if !bytes.Equal(hb, raw) {
				t.Fatalf("mutated byte %d still verifies", i)
			}
		}
	}
	// The minter cannot re-use a key id for a different key: unwrap checks it.
	k2, _ := NewKey()
	g2, _ := Mint(k2, "g1", "c1", rs, as[0].priv, 7)
	g2.KeyID = g.KeyID
	g2.Sig = ed25519.Sign(as[0].priv, g2.signingBytes())
	if _, err := g2.Unwrap(as[1].fpr, as[1].priv); err == nil {
		t.Fatal("key id reused for another key")
	}
}

func TestMintRefusesDuplicates(t *testing.T) {
	as, rs := newAccts(t, 2)
	k, _ := NewKey()
	if _, err := Mint(k, "g", "c", []Recipient{rs[0], rs[0]}, as[0].priv, 0); err == nil {
		t.Fatal("duplicate recipient accepted")
	}
}

func TestEd25519ToX25519Matches(t *testing.T) {
	for i := 0; i < 50; i++ {
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		x, err := X25519FromEd25519(pub)
		if err != nil {
			t.Fatal(err)
		}
		xp, _ := X25519PrivateFromEd25519(priv)
		if !bytes.Equal(xp.PublicKey().Bytes(), x.Bytes()) {
			t.Fatal("public conversion disagrees with private")
		}
	}
}

func BenchmarkSeal1KB(b *testing.B) {
	k, _ := NewKey()
	msg := bytes.Repeat([]byte("a"), 1024)
	b.ReportAllocs()
	for b.Loop() {
		_, _ = Seal(k, "guild-0123456789", "chan-0123456789", msg)
	}
}

func BenchmarkOpen1KB(b *testing.B) {
	k, _ := NewKey()
	f, _ := Seal(k, "guild-0123456789", "chan-0123456789", bytes.Repeat([]byte("a"), 1024))
	b.ReportAllocs()
	for b.Loop() {
		_, _, _ = Open(k, "guild-0123456789", f)
	}
}

func BenchmarkMint2000(b *testing.B) {
	as, rs := newAccts(b, 2000)
	k, _ := NewKey()
	for b.Loop() {
		_, _ = Mint(k, "g", "c", rs, as[0].priv, 0)
	}
}

func BenchmarkUnwrap(b *testing.B) {
	as, rs := newAccts(b, 2000)
	k, _ := NewKey()
	g, _ := Mint(k, "g", "c", rs, as[0].priv, 0)
	for b.Loop() {
		_, _ = g.Unwrap(as[1000].fpr, as[1000].priv)
	}
}

func TestGrantSize2000(t *testing.T) {
	as, rs := newAccts(t, 2000)
	k, _ := NewKey()
	g, _ := Mint(k, "g", "c", rs, as[0].priv, 0)
	raw, _ := json.Marshal(g)
	t.Logf("2000-recipient grant: %d bytes of JSON", len(raw))
	if len(raw) > 700*1024 {
		t.Fatalf("grant of 2000 does not fit a sync payload: %d", len(raw))
	}
}
