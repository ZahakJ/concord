package pages

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

func ownerContact(i int) OwnerContact {
	var id ContactID
	rand.Read(id[:])
	P := newKey()
	return OwnerContact{ID: base64.RawURLEncoding.EncodeToString(id[:]), Pair: base64.RawURLEncoding.EncodeToString(P[:]), Rev: int64(i + 1)}
}

// TestOwnerVectors (slice 4: the owner slot's head format, with fixed
// vectors): owner_vectors.py builds a head apart from the Go code, with a
// fixed nonce; Go builds the same bytes, parses them at the slot the
// vectors name, and opens the body.
func TestOwnerVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/owner_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	h := func(k string) []byte {
		b, err := hex.DecodeString(v[k].(string))
		if err != nil {
			t.Fatal(k, err)
		}
		return b
	}
	O := [KeySize]byte(h("O"))
	if got := OwnerSigner(O).Public().(ed25519.PublicKey); !bytes.Equal(got, h("owner_pub")) {
		t.Fatalf("owner pub %x", got)
	}
	if s := OwnerSlot(O); !bytes.Equal(s[:], h("owner_slot")) {
		t.Fatalf("owner slot %x", s)
	}
	if k := OwnerSealKey(O); !bytes.Equal(k[:], h("owner_seal")) {
		t.Fatalf("owner seal %x", k)
	}
	body, err := parseOwnerBody([]byte(v["body_json"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	head, err := buildOwner(OwnerInput{Owner: O, Version: uint64(v["version"].(float64)), Expiry: uint32(v["expiry"].(float64)), Body: *body}, h("nonce"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(head, h("head")) {
		t.Fatal("the Go owner head is not the vector's")
	}
	if sum := sha256.Sum256(head); hex.EncodeToString(sum[:]) != v["head_sha256"] || len(head) != int(v["head_size"].(float64)) {
		t.Fatal("size or hash")
	}
	o, err := ParseOwner(h("head"), OwnerSlot(O))
	if err != nil {
		t.Fatal(err)
	}
	if o.Version != 9 || o.Expiry != 2000000100 {
		t.Fatalf("parsed %d %d", o.Version, o.Expiry)
	}
	got, err := o.Open(O)
	if err != nil {
		t.Fatal(err)
	}
	if got.Card != 5 || len(got.Contacts) != 1 || !got.Contacts[0].Met || len(got.Items) != 2 || !got.Items[1].Gone {
		t.Fatalf("opened %+v", got)
	}
	id, P, ok := got.Contacts[0].ContactKey()
	var wantP [KeySize]byte
	for i := range wantP {
		wantP[i] = byte(32 + i)
	}
	if !ok || id != ContactID(fill(1)) || P != wantP {
		t.Fatal("contact key")
	}
}

// TestOwnerRoundTrip: the head comes only in OwnerSizes, opens under O and
// nothing else, is refused at any other slot, and every altered byte is
// refused.
func TestOwnerRoundTrip(t *testing.T) {
	O := newKey()
	slot := OwnerSlot(O)
	var sizes []int
	for _, n := range []int{0, 20, 300, 1500} {
		var b OwnerBody
		for i := range n {
			b.Contacts = append(b.Contacts, ownerContact(i))
		}
		head, err := BuildOwner(OwnerInput{Owner: O, Version: 3, Expiry: 77, Body: b})
		if err != nil {
			if n == 1500 && errors.Is(err, ErrBad) { // past MaxOwnerContacts
				continue
			}
			t.Fatal(n, err)
		}
		sizes = append(sizes, len(head))
		o, err := ParseOwner(head, slot)
		if err != nil {
			t.Fatal(err)
		}
		got, err := o.Open(O)
		if err != nil || len(got.Contacts) != n {
			t.Fatal(n, err)
		}
		if _, err := o.Open(newKey()); err == nil {
			t.Fatal("opened under another O")
		}
		if _, err := ParseOwner(head, OwnerSlot(newKey())); err == nil {
			t.Fatal("parsed at another slot")
		}
	}
	for _, s := range sizes {
		if !slices.Contains(OwnerSizes, s) {
			t.Fatalf("size %d", s)
		}
	}
	if !slices.Equal(sizes, []int{4 << 10, 4 << 10, 64 << 10}) {
		t.Fatalf("sizes %v", sizes)
	}
	head, _ := BuildOwner(OwnerInput{Owner: O, Version: 1, Body: OwnerBody{Card: 2}})
	for i := range head {
		bad := bytes.Clone(head)
		bad[i] ^= 0x40
		if _, err := ParseOwner(bad, slot); err == nil {
			t.Fatalf("byte %d altered and accepted", i)
		}
	}
}

// TestOwnerNotADoorOrRoom: the owner head's label keeps it from passing as
// a room of the same size, and a room from passing as an owner head.
func TestOwnerNotADoorOrRoom(t *testing.T) {
	O := newKey()
	W := OwnerSigner(O)
	head, _ := BuildOwner(OwnerInput{Owner: O, Version: 1, Body: OwnerBody{Card: 1}})
	if _, err := ParseRoom(head, OwnerSlot(O)); err == nil {
		t.Fatal("an owner head parsed as a room")
	}
	room, _ := BuildRoom(RoomInput{Owner: O, Ring: RingPage, First: Chunk{Items: someItems(1, 3)}})
	if _, err := ParseOwner(resignRoom(room, W), OwnerSlot(O)); err == nil {
		t.Fatal("a room signed by W_owner parsed as an owner head")
	}
}

// TestOwnerBodyRefusals: the body has one encoding and its limits.
func TestOwnerBodyRefusals(t *testing.T) {
	c := ownerContact(0)
	for name, b := range map[string]OwnerBody{
		"negative card": {Card: -1},
		"bad id":        {Contacts: []OwnerContact{{ID: "x", Pair: c.Pair}}},
		"short pair":    {Contacts: []OwnerContact{{ID: c.ID, Pair: "AAAA"}}},
		"twice":         {Contacts: []OwnerContact{c, c}},
		"negative rev":  {Contacts: []OwnerContact{{ID: c.ID, Pair: c.Pair, Rev: -2}}},
		"item id":       {Items: []OwnerItem{{ID: "a b"}}},
		"item twice":    {Items: []OwnerItem{{ID: "a"}, {ID: "a"}}},
		"item rev":      {Items: []OwnerItem{{ID: "a", Rev: -1}}},
		"too many":      {Items: make([]OwnerItem, MaxOwnerItems+1)},
	} {
		if _, err := BuildOwner(OwnerInput{Owner: newKey(), Body: b}); err == nil {
			t.Errorf("%s: built", name)
		}
	}
	for _, raw := range []string{
		`{"card":1}`,
		`{"card":1} `,
		`{"Card":1}`,
		`{"card":1,"card":2}`,
		`{"card":1,"x":1}`,
		`{"c":null}`,
		`{"i":[{"id":"a","r":1,"g":false}]}`,
	} {
		_, err := parseOwnerBody([]byte(raw))
		if (err == nil) != (raw == `{"card":1}`) {
			t.Errorf("%s: %v", raw, err)
		}
	}
}

// TestMediaPreview: slice 4's preview field. A Media without it is the
// JSON slice 1 wrote; with it, the preview is checked; a preview of a
// preview is refused.
func TestMediaPreview(t *testing.T) {
	_, m, err := SealPicture([]byte("full"), "jpeg", 4, 4)
	if err != nil {
		t.Fatal(err)
	}
	_, pv, _ := SealPicture([]byte("small"), "jpeg", 1, 1)
	it := Item{ID: "a", At: 1, Media: []Media{m}}
	js, _ := Chunk{Items: []Item{it}}.encode()
	if strings.Contains(string(js), "pv") {
		t.Fatal("a Media with no preview wrote one")
	}
	m.Pv = &pv
	it.Media = []Media{m}
	js, err = Chunk{Items: []Item{it}}.encode()
	if err != nil {
		t.Fatal(err)
	}
	c, err := ParseChunk(js)
	if err != nil || c.Items[0].Media[0].Pv == nil || c.Items[0].Media[0].Pv.Blob != pv.Blob {
		t.Fatal("the preview did not come back", err)
	}
	pv2 := pv
	pv2.Pv = &pv
	m.Pv = &pv2
	it.Media = []Media{m}
	if _, err := (Chunk{Items: []Item{it}}).encode(); err == nil {
		t.Fatal("a preview with a preview was written")
	}
	bad := pv
	bad.Type = "gif"
	m.Pv = &bad
	it.Media = []Media{m}
	if _, err := (Chunk{Items: []Item{it}}).encode(); err == nil {
		t.Fatal("an invalid preview was written")
	}
}

func resignOwner(b []byte, W ed25519.PrivateKey) []byte {
	if !slices.Contains(OwnerSizes, len(b)) {
		return b
	}
	b = bytes.Clone(b)
	copy(b, W.Public().(ed25519.PublicKey))
	n := len(b) - ed25519.SignatureSize
	copy(b[n:], ed25519.Sign(W, sigMsg(labelOwnerSig, b[:n])))
	return b
}

// FuzzParseOwner (slice 4: the owner head's parser is fuzzed). A mutated
// head is re-signed, so the header is reached; fuzzed plaintext is sealed
// under the real key, so the padding and the body parser are reached.
func FuzzParseOwner(f *testing.F) {
	O := newKey()
	W, slot := OwnerSigner(O), OwnerSlot(O)
	b, _ := BuildOwner(OwnerInput{Owner: O, Version: 2, Expiry: 5, Body: OwnerBody{Card: 1, Contacts: []OwnerContact{ownerContact(0)}, Items: []OwnerItem{{ID: "a", Rev: 1}}}})
	js, _ := OwnerBody{Items: []OwnerItem{{ID: "b", Rev: 3, Gone: true}}}.encode()
	f.Add(b, js)
	f.Add(b[:64], []byte{})
	f.Fuzz(func(t *testing.T, b, body []byte) {
		if o, err := ParseOwner(resignOwner(b, W), slot); err == nil {
			o.Open(O)
		}
		size := OwnerSizes[len(body)%len(OwnerSizes)]
		pt := make([]byte, size-ownerOverhead)
		copy(pt, body)
		key := OwnerSealKey(O)
		out := append([]byte(nil), W.Public().(ed25519.PublicKey)...)
		out = append(out, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 2)
		nonce := randomNonce()
		out = append(out, nonce...)
		out = aead(key[:]).Seal(out, nonce, pt, out[:ownerHeader])
		out = append(out, ed25519.Sign(W, sigMsg(labelOwnerSig, out))...)
		o, err := ParseOwner(out, slot)
		if err != nil {
			t.Fatalf("a correctly signed owner head was refused: %v", err)
		}
		if ob, err := o.Open(O); err == nil {
			if !ob.valid() {
				t.Fatal("accepted an invalid body")
			}
			again, _ := ob.encode()
			if u, _ := unpad(pt); !bytes.Equal(again, u) {
				t.Fatal("a body has two readings")
			}
		}
	})
}

// TestOwnerJunk: ParseOwner refuses junk of every size and never panics;
// a zero Owner opens nothing.
func TestOwnerJunk(t *testing.T) {
	var slot Slot
	for _, n := range []int{0, 1, 43, 147, 148, 4096, 16384, 65536, 262144} {
		if _, err := ParseOwner(make([]byte, n), slot); err == nil {
			t.Errorf("%d zero bytes parsed", n)
		}
	}
	var o Owner
	if _, err := o.Open(newKey()); err == nil {
		t.Error("a zero Owner opened")
	}
}
