package mbxseal

// Conformance with docs/formal/dm-envelope.spthy.
//
// Each test here rebuilds, from primitives and without calling the function
// under test for the step it checks, the term the Tamarin model writes for a
// value, and compares it with the bytes the code produces. If the code's
// format or key schedule drifts from the model, a test here fails; the model
// and the test are then changed together, and the proofs run again.

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/mlkem"
	"crypto/mlkem/mlkemtest"
	"crypto/sha256"
	"encoding/binary"
	"testing"
)

// lp is one length-prefixed part of hybrid.Transcript.
func lp(h interface{ Write([]byte) (int, error) }, p []byte) {
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(len(p)))
	_, _ = h.Write(l[:])
	_, _ = h.Write(p)
}

// Model, rule Seal:
//
//	ct   = pqenc(ss, EKQ)
//	salt = h(<'concord mailbox v2', XQ, EKQ, xpk(e), ct>)
//	key  = hkdf(<ss, dhss(e, XQ)>, salt, 'concord mailbox v2')
//	hdr  = <'2', xpk(e), ct, n>
//	env  = <hdr, aead(key, n, <'concord mbox v2', hdr>, pay)>
func TestModelEnvelopeTerm(t *testing.T) {
	bob := keysFor(t, "bob")
	to := bob.Public()
	eph, err := ecdh.X25519().NewPrivateKey(det("ephemeral", 32))
	if err != nil {
		t.Fatal(err)
	}
	nonce := det("nonce", 12)
	var ss, ct []byte
	env, err := sealV2(Label, to, vectorPayload, eph, func(ek *mlkem.EncapsulationKey768) ([]byte, []byte, error) {
		s, c, err := mlkemtest.Encapsulate768(ek, det("encapsulation", 32))
		ss, ct = s, c
		return s, c, err
	}, nonce)
	if err != nil {
		t.Fatal(err)
	}

	// hdr = <'2', xpk(e), ct, n>
	E := eph.PublicKey().Bytes()
	hdr := append([]byte{0x02}, E...)
	hdr = append(hdr, ct...)
	hdr = append(hdr, nonce...)
	if len(hdr) != HeaderSize {
		t.Fatalf("header is %d bytes, the model's four fields give %d", HeaderSize, len(hdr))
	}
	// salt = h(<label, XQ, EKQ, xpk(e), ct>): five parts, in this order.
	h := sha256.New()
	for _, p := range [][]byte{[]byte("concord mailbox v2"), to.X25519[:], to.KEM, E, ct} {
		lp(h, p)
	}
	salt := h.Sum(nil)
	// key = hkdf(<ss, dhss(e, XQ)>, salt, label): ML-KEM first, then X25519.
	rx, _ := ecdh.X25519().NewPublicKey(to.X25519[:])
	dh, err := eph.ECDH(rx)
	if err != nil {
		t.Fatal(err)
	}
	key, err := hkdf.Key(sha256.New, append(append([]byte(nil), ss...), dh...), salt, "concord mailbox v2", 32)
	if err != nil {
		t.Fatal(err)
	}
	// env = <hdr, aead(key, n, <'concord mbox v2', hdr>, pay)>
	blk, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(blk)
	want := gcm.Seal(append([]byte(nil), hdr...), nonce, vectorPayload, append([]byte("concord mbox v2\x00"), hdr...))
	if !bytes.Equal(env, want) {
		t.Fatal("a version 2 envelope is no longer the term docs/formal/dm-envelope.spthy models")
	}

	// Model, rule Open: the opener's salt is over ITS OWN two
	// public keys, so an envelope sealed to Bob does not open for Carol even
	// with Bob's ciphertext and ephemeral copied over (envelope_integrity).
	if _, _, err := keysFor(t, "carol").Open(env); err == nil {
		t.Fatal("an envelope opened under another account's keys")
	}
	// Each of the model's AEAD inputs is really bound: flip one byte of
	// each header field and of the body.
	for _, off := range []int{0, offEph, offCT, offNonce, HeaderSize, len(env) - 1} {
		bad := append([]byte(nil), env...)
		bad[off] ^= 1
		if p, v, err := bob.Open(bad); err == nil && v == 2 {
			t.Fatalf("envelope still opened as version 2 with byte %d changed: %q", off, p)
		}
	}
}

// Model, rule Register:
//
//	adv = <'advert', pk(sk), device, xpk(x), pqpk(dk)>, sign(adv, sk)
//
// and rule Pin_Advert: it is accepted only under the account key it names.
func TestModelAdvertTerm(t *testing.T) {
	seed := det("alice account seed", 32)
	sk := ed25519.NewKeyFromSeed(seed)
	acct := sk.Public().(ed25519.PublicKey)
	k, err := DeriveKeys(seed)
	if err != nil {
		t.Fatal(err)
	}
	device := det("alice device", 32)
	raw, err := SignAdvert(sk, device, k.Public())
	if err != nil {
		t.Fatal(err)
	}
	pub := k.Public()
	body := []byte{0x01}
	body = append(body, acct...)
	body = append(body, device...)
	body = append(body, pub.X25519[:]...)
	body = append(body, pub.KEM...)
	if !bytes.Equal(raw[:len(body)], body) || len(raw) != len(body)+ed25519.SignatureSize {
		t.Fatal("an advert is no longer the five fields the model signs")
	}
	if !ed25519.Verify(acct, append([]byte("concord mbx-pq advert v1\x00"), body...), raw[len(body):]) {
		t.Fatal("the advert's signature is not the account key's over the context and the five fields")
	}
	// Another account's key over the same fields is refused.
	other := ed25519.NewKeyFromSeed(det("mallory account seed", 32))
	forged := append(append([]byte(nil), body...), ed25519.Sign(other, append([]byte("concord mbx-pq advert v1\x00"), body...))...)
	if _, err := ParseAdvert(forged); err == nil {
		t.Fatal("an advert signed by a key other than the account it names was accepted")
	}
}

// Model, rule Register and rule Reveal_Seed: every long-term mailbox key is
// a function of the account seed and of nothing else, so the model reveals
// them together and has one mailbox key pair per account, not per device.
func TestModelMailboxKeysAreTheSeeds(t *testing.T) {
	seed := det("alice account seed", 32)
	a, _ := DeriveKeys(seed)
	b, _ := DeriveKeys(append([]byte(nil), seed...))
	if !sameBytes(a.Public(), b.Public()) {
		t.Fatal("mailbox keys are not a function of the seed alone")
	}
	c, _ := DeriveKeys(det("bob account seed", 32))
	if sameBytes(a.Public(), c.Public()) {
		t.Fatal("two seeds gave one mailbox key pair")
	}
}

func sameBytes(a, b Public) bool { return a.X25519 == b.X25519 && bytes.Equal(a.KEM, b.KEM) }
