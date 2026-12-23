package pages

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"reflect"
	"testing"
)

// pairRun runs the handshake's key agreements as the two sides would and
// returns both sides' P and the frames.
func pairRun(t *testing.T, secret [SecretSize]byte, mode Mode) (scannerP, issuerP [KeySize]byte, f PairFrames) {
	t.Helper()
	sc, err := NewPairScanner()
	if err != nil {
		t.Fatal(err)
	}
	sn, _ := Challenge()
	in, _ := Challenge()
	f = PairFrames{Mode: mode, KID: KID(secret[:]), ScannerNonce: sn, IssuerNonce: in,
		IssuerPeer: "12D3KooWIssuer", ScannerPeer: "12D3KooWScanner", EncapKey: sc.EncapKey(), ScannerX: sc.X()}
	issuerP, err = PairIssue(&f, secret)
	if err != nil {
		t.Fatal(err)
	}
	scannerP, err = sc.Finish(f, secret)
	if err != nil {
		t.Fatal(err)
	}
	return scannerP, issuerP, f
}

// TestPairKeyMatchesAndBindsEveryFrame (§10 slice 5): the pair key is the
// same on both sides, and differs when any value of either frame differs
// as one side saw it (the code id, the mode, either challenge, either
// device id, either side's ML-KEM or X25519 value).
func TestPairKeyMatchesAndBindsEveryFrame(t *testing.T) {
	var secret [SecretSize]byte
	rand.Read(secret[:])
	sP, iP, f := pairRun(t, secret, ModeMeet)
	if sP != iP {
		t.Fatal("the two sides derived different pair keys")
	}
	var zero [KeySize]byte
	if sP == zero {
		t.Fatal("a zero pair key")
	}
	// Recompute from the same secrets with one frame value changed: each
	// change gives another key. The secrets are taken from a fresh run so
	// the comparison is of the transcript alone.
	sc, _ := NewPairScanner()
	g := f
	g.EncapKey, g.ScannerX = sc.EncapKey(), sc.X()
	P0, err := PairIssue(&g, secret)
	if err != nil {
		t.Fatal(err)
	}
	ks, _ := sc.dk.Decapsulate(g.Ciphertext)
	xs, _ := x25519(sc.x, g.IssuerX)
	if PairKey(g, [KeySize]byte(ks), xs, secret) != P0 {
		t.Fatal("recomputing gave another key")
	}
	flip := func(b []byte) []byte { c := bytes.Clone(b); c[0] ^= 1; return c }
	changes := map[string]func(*PairFrames){
		"code id":         func(h *PairFrames) { h.KID = flip(h.KID) },
		"mode":            func(h *PairFrames) { h.Mode = ModeLink },
		"scanner nonce":   func(h *PairFrames) { h.ScannerNonce = flip(h.ScannerNonce) },
		"issuer nonce":    func(h *PairFrames) { h.IssuerNonce = flip(h.IssuerNonce) },
		"issuer device":   func(h *PairFrames) { h.IssuerPeer += "x" },
		"scanner device":  func(h *PairFrames) { h.ScannerPeer += "x" },
		"encap key":       func(h *PairFrames) { h.EncapKey = flip(h.EncapKey) },
		"scanner x25519":  func(h *PairFrames) { h.ScannerX = flip(h.ScannerX) },
		"ciphertext":      func(h *PairFrames) { h.Ciphertext = flip(h.Ciphertext) },
		"issuer x25519":   func(h *PairFrames) { h.IssuerX = flip(h.IssuerX) },
		"peers swapped":   func(h *PairFrames) { h.IssuerPeer, h.ScannerPeer = h.ScannerPeer, h.IssuerPeer },
		"nonces swapped":  func(h *PairFrames) { h.IssuerNonce, h.ScannerNonce = h.ScannerNonce, h.IssuerNonce },
		"x25519 swapped":  func(h *PairFrames) { h.IssuerX, h.ScannerX = h.ScannerX, h.IssuerX },
		"code id dropped": func(h *PairFrames) { h.KID = nil },
	}
	for name, change := range changes {
		h := g
		change(&h)
		if PairKey(h, [KeySize]byte(ks), xs, secret) == P0 {
			t.Errorf("changing the %s left the pair key the same", name)
		}
	}
	// And each secret.
	var other [SecretSize]byte
	rand.Read(other[:])
	if PairKey(g, [KeySize]byte(ks), xs, other) == P0 {
		t.Error("another code secret gave the same key")
	}
	// A scanner given a ciphertext or an X25519 key other than the
	// issuer's derives another key, or refuses.
	bad := g
	bad.IssuerX = flip(g.IssuerX)
	if P, err := sc.Finish(bad, secret); err == nil && P == P0 {
		t.Error("a changed issuer X25519 key gave the same key")
	}
	bad = g
	bad.Ciphertext = flip(g.Ciphertext)
	if P, err := sc.Finish(bad, secret); err == nil && P == P0 {
		t.Error("a changed ciphertext gave the same key") // ML-KEM's implicit rejection
	}
}

// TestPairRecordedX25519Revealed (§10 slice 5): a recording of the whole
// handshake, with both X25519 private keys and even the code's secret
// revealed later, does not give the pair key: the ML-KEM secret is
// missing, and nothing in the frames gives it.
func TestPairRecordedX25519Revealed(t *testing.T) {
	var secret [SecretSize]byte
	rand.Read(secret[:])
	sc, err := NewPairScanner()
	if err != nil {
		t.Fatal(err)
	}
	sn, _ := Challenge()
	in, _ := Challenge()
	f := PairFrames{Mode: ModeLink, KID: KID(secret[:]), ScannerNonce: sn, IssuerNonce: in,
		IssuerPeer: "i", ScannerPeer: "s", EncapKey: sc.EncapKey(), ScannerX: sc.X()}
	P, err := PairIssue(&f, secret)
	if err != nil {
		t.Fatal(err)
	}
	// The recorder holds f (every frame) and, revealed, the scanner's
	// X25519 private key, so the X25519 secret; and the code secret.
	xs, err := x25519(sc.x, f.IssuerX)
	if err != nil {
		t.Fatal(err)
	}
	// What it can try for the ML-KEM secret: anything in the frames, or
	// nothing.
	var zero [KeySize]byte
	guesses := [][KeySize]byte{zero, xs}
	for _, b := range [][]byte{f.EncapKey, f.Ciphertext, f.ScannerX, f.IssuerX} {
		var g [KeySize]byte
		copy(g[:], b)
		guesses = append(guesses, g)
	}
	for i, g := range guesses {
		if PairKey(f, g, xs, secret) == P {
			t.Fatalf("guess %d of the ML-KEM secret gave the pair key", i)
		}
	}
	// Another decapsulation key (the recorder's own) gives another secret:
	// ML-KEM's implicit rejection, not an error.
	other, _ := NewPairScanner()
	if ks, err := other.dk.Decapsulate(f.Ciphertext); err == nil && PairKey(f, [KeySize]byte(ks), xs, secret) == P {
		t.Fatal("another ML-KEM key opened the ciphertext")
	}
	// With the real ML-KEM secret it is P: the test above is not vacuous.
	ks, _ := sc.dk.Decapsulate(f.Ciphertext)
	if PairKey(f, [KeySize]byte(ks), xs, secret) != P {
		t.Fatal("the real secrets do not give P")
	}
}

// TestPairRefusesBadKeys: a wrong-size ML-KEM key, a wrong-size or
// low-order X25519 key, and a short ciphertext are refused, not used.
func TestPairRefusesBadKeys(t *testing.T) {
	var secret [SecretSize]byte
	sc, _ := NewPairScanner()
	base := PairFrames{KID: []byte{1}, EncapKey: sc.EncapKey(), ScannerX: sc.X()}
	cases := map[string]func(*PairFrames){
		"short encap key": func(f *PairFrames) { f.EncapKey = f.EncapKey[:100] },
		"short x25519":    func(f *PairFrames) { f.ScannerX = f.ScannerX[:31] },
		"zero x25519":     func(f *PairFrames) { f.ScannerX = make([]byte, 32) },
	}
	for name, c := range cases {
		f := base
		c(&f)
		if _, err := PairIssue(&f, secret); !errors.Is(err, ErrPair) {
			t.Errorf("%s: %v", name, err)
		}
	}
	f := base
	if _, err := PairIssue(&f, secret); err != nil {
		t.Fatal(err)
	}
	g := f
	g.Ciphertext = g.Ciphertext[:10]
	if _, err := sc.Finish(g, secret); !errors.Is(err, ErrPair) {
		t.Errorf("short ciphertext: %v", err)
	}
	g = f
	g.IssuerX = make([]byte, 32)
	if _, err := sc.Finish(g, secret); !errors.Is(err, ErrPair) {
		t.Errorf("zero issuer x25519: %v", err)
	}
	_ = ecdh.X25519()
}

func testGrant() Grant {
	return Grant{Cred: rep(3, 32), Doors: [][]byte{rep(1, SlotSize), rep(2, SlotSize)}, Blob: rep(4, SlotSize),
		Stores: []string{"/p2p/a/p2p-circuit/p2p/b"}, Keys: []GrantKey{{Node: "b", Key: rep(5, 300)}},
		Reach: GrantReach{Rendezvous: []string{"/dns4/x/tcp/1/p2p/y"}, Devices: [][]byte{rep(6, 32)}}}
}

// TestGrantSealOpen: a grant opens under the pair key and the sender's
// role only, is one size whatever it holds, and an altered byte, another
// key or the other role is refused. A grant that breaks a bound does not
// seal.
func TestGrantSealOpen(t *testing.T) {
	P := newKey()
	g := testGrant()
	b, err := SealGrant(P, RoleIssuer, g)
	if err != nil {
		t.Fatal(err)
	}
	small := Grant{Cred: rep(3, 32), Doors: [][]byte{rep(1, SlotSize), rep(2, SlotSize)}, Blob: rep(4, SlotSize)}
	b2, err := SealGrant(P, RoleIssuer, small)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != SealedGrantSize || len(b2) != SealedGrantSize {
		t.Fatalf("sizes %d and %d, want %d", len(b), len(b2), SealedGrantSize)
	}
	got, err := OpenGrant(P, RoleIssuer, b)
	if err != nil || !reflect.DeepEqual(*got, g) {
		t.Fatalf("opened %+v, %v", got, err)
	}
	if got.Door(RingCard) != Slot(rep(1, SlotSize)) || got.Door(RingPage) != Slot(rep(2, SlotSize)) || got.BlobSlot() != Slot(rep(4, SlotSize)) {
		t.Fatal("slots")
	}
	if _, err := OpenGrant(P, RoleScanner, b); err == nil {
		t.Fatal("opened under the other role")
	}
	if _, err := OpenGrant(newKey(), RoleIssuer, b); err == nil {
		t.Fatal("opened under another key")
	}
	for i := 0; i < len(b); i += 997 {
		c := bytes.Clone(b)
		c[i] ^= 1
		if _, err := OpenGrant(P, RoleIssuer, c); err == nil {
			t.Fatalf("byte %d altered and opened", i)
		}
	}
	if _, err := OpenGrant(P, RoleIssuer, b[:len(b)-1]); err == nil {
		t.Fatal("a short grant opened")
	}
	bads := map[string]func(*Grant){
		"one door":      func(g *Grant) { g.Doors = g.Doors[:1] },
		"same doors":    func(g *Grant) { g.Doors[1] = g.Doors[0] },
		"short blob":    func(g *Grant) { g.Blob = g.Blob[:3] },
		"no cred":       func(g *Grant) { g.Cred = nil },
		"four stores":   func(g *Grant) { g.Stores = []string{"a", "b", "c", "d"} },
		"stores order":  func(g *Grant) { g.Stores = []string{"b", "a"} },
		"long key":      func(g *Grant) { g.Keys[0].Key = make([]byte, MaxGrantKey+1) },
		"short device":  func(g *Grant) { g.Reach.Devices = [][]byte{rep(1, 31)} },
		"newline store": func(g *Grant) { g.Stores = []string{"a\nb"} },
	}
	for name, bad := range bads {
		h := testGrant()
		bad(&h)
		if _, err := SealGrant(P, RoleIssuer, h); err == nil {
			t.Errorf("%s: sealed", name)
		}
	}
	if _, err := SealGrant(P, 7, g); err == nil {
		t.Error("an unknown role sealed")
	}
}

// TestPairAck: the issuer's last word comes only from P.
func TestPairAck(t *testing.T) {
	P := newKey()
	if !ProofEqual(PairAck(P), PairAck(P)) || ProofEqual(PairAck(P), PairAck(newKey())) {
		t.Fatal("ack")
	}
}
