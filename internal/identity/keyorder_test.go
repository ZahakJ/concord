package identity

import (
	"crypto/ed25519"
	"encoding/hex"
	"testing"
)

// The eight small-order points of edwards25519 (canonical encodings, as in
// libsodium's blocklist), each with and without the sign bit where it is a
// distinct encoding.
var smallOrder = []string{
	"0100000000000000000000000000000000000000000000000000000000000000", // identity
	"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f", // order 2
	"0000000000000000000000000000000000000000000000000000000000000000", // order 4
	"0000000000000000000000000000000000000000000000000000000000000080",
	"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a", // order 8
	"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac03fa",
	"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05",
	"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc85",
}

func TestUsableAccountKey(t *testing.T) {
	for _, h := range smallOrder {
		b, _ := hex.DecodeString(h)
		if UsableAccountKey(ed25519.PublicKey(b)) {
			t.Errorf("small-order key %s accepted", h[:16])
		}
	}
	for range 200 {
		pub, _, _ := ed25519.GenerateKey(nil)
		if !UsableAccountKey(pub) {
			t.Fatalf("a real key was refused: %x", pub)
		}
	}
	if UsableAccountKey(make([]byte, 31)) {
		t.Fatal("a short key was accepted")
	}
}

// A certificate claiming a small-order account key does not verify, whatever
// its signature (Go's Ed25519 accepts some forgeries under such keys).
func TestDeviceCertRefusesSmallOrderAccount(t *testing.T) {
	devPub, _, _ := ed25519.GenerateKey(nil)
	for _, h := range smallOrder {
		b, _ := hex.DecodeString(h)
		c := &DeviceCert{AccountPub: b, DevicePub: devPub, DeviceName: "x", IssuedAt: 1, Sig: make([]byte, 64)}
		if c.Verify() {
			t.Fatalf("cert with small-order account key %s verified", h[:16])
		}
	}
}
