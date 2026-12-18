package hybrid

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func filled(label string) []byte {
	h := sha256.Sum256([]byte(label))
	return h[:]
}

// A fixed vector pins the combiner, so a change to it cannot slip by.
// Inputs are derived at run time from labels.
func TestDeriveVector(t *testing.T) {
	got := Derive(filled("salt"), "ferry test", filled("kem"), filled("x1"), filled("x2"))
	const want = "08ebd4e1a980c0f49c4604b8f8bc40cddd1023795dab2b10f0d5e0fb55bf5acc" // computed independently with Python hmac
	if hex.EncodeToString(got) != want {
		t.Fatalf("combiner output changed: %x", got)
	}
}

// The key depends on every input: each secret, the salt and the label.
func TestDeriveDependsOnEverything(t *testing.T) {
	base := Derive(filled("salt"), "l", filled("kem"), filled("x"))
	variants := [][]byte{
		Derive(filled("salt2"), "l", filled("kem"), filled("x")),
		Derive(filled("salt"), "l2", filled("kem"), filled("x")),
		Derive(filled("salt"), "l", filled("kem2"), filled("x")),
		Derive(filled("salt"), "l", filled("kem"), filled("x2")),
		Derive(filled("salt"), "l", filled("x"), filled("kem")), // order matters
		Derive(filled("salt"), "l", filled("kem")),
	}
	for i, v := range variants {
		if bytes.Equal(v, base) {
			t.Fatalf("variant %d gives the same key", i)
		}
	}
}

func TestDeriveRejectsBadLength(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("short secret accepted")
		}
	}()
	Derive(nil, "l", filled("kem"), []byte("short"))
}

// Length prefixes keep part boundaries: ("ab","c") and ("a","bc") differ.
func TestTranscriptBoundaries(t *testing.T) {
	if bytes.Equal(Transcript([]byte("ab"), []byte("c")), Transcript([]byte("a"), []byte("bc"))) {
		t.Fatal("transcript is ambiguous")
	}
	if bytes.Equal(Transcript([]byte("a"), nil), Transcript([]byte("a"))) {
		t.Fatal("empty part not counted")
	}
}
