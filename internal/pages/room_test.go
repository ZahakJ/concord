package pages

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"slices"
	"strings"
	"testing"
)

func someItems(n, textLen int) []Item {
	its := make([]Item, n)
	for i := range its {
		its[i] = Item{ID: NewID(), At: int64(1_800_000_000 + i), Text: strings.Repeat("a", textLen)}
	}
	return its
}

func TestRoomRoundTrip(t *testing.T) {
	O := newKey()
	T := Removed{ContactID(fill(1)): 1}
	S := RingSecret(O, RingPage, 3, T.Hash())
	roomPub := RoomSigner(O, RingPage, 3, T.Hash()).Public().(ed25519.PublicKey)

	older := Chunk{Items: someItems(5, 100)}
	obj, name, err := SealChunk(S, roomPub, older)
	if err != nil {
		t.Fatal(err)
	}
	pic := Media{Blob: strings.Repeat("ab", 32), Key: base64.RawURLEncoding.EncodeToString(newKeyBytes()), Type: "jpeg", W: 10, H: 20}
	first := Chunk{Items: []Item{{ID: NewID(), At: 5, Text: "hi", Media: []Media{pic}, Exp: 99}}}
	b, err := BuildRoom(RoomInput{Owner: O, Ring: RingPage, Epoch: 3, Removed: T, Version: 8, Expiry: 77, First: first, Older: [][32]byte{name}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := ParseRoom(b, SlotOf(roomPub))
	if err != nil {
		t.Fatal(err)
	}
	if r.Epoch != 3 || r.Version != 8 || r.Expiry != 77 {
		t.Fatalf("header: %+v", r)
	}
	body, err := r.Open(S)
	if err != nil {
		t.Fatal(err)
	}
	if len(body.Older) != 1 || body.Older[0] != name || body.First.Items[0].Text != "hi" || body.First.Items[0].Media[0] != pic {
		t.Fatalf("body: %+v", body)
	}
	got, err := OpenChunk(S, r.WPub, obj, body.Older[0])
	if err != nil || len(got.Items) != 5 || got.Items[4].ID != older.Items[4].ID {
		t.Fatalf("older chunk: %v", err)
	}
	// Wrong secret, wrong room, wrong name: refused.
	if _, err := r.Open(newKey()); err == nil {
		t.Fatal("opened with another secret")
	}
	if _, err := OpenChunk(S, ed25519.PublicKey(newKeyBytes()), obj, name); err == nil {
		t.Fatal("a chunk opened for another room")
	}
	if _, err := OpenChunk(S, r.WPub, obj, [32]byte{}); err == nil {
		t.Fatal("a chunk opened under another name")
	}
	// The card ring holds a card.
	cb, err := BuildRoom(RoomInput{Owner: O, Ring: RingCard, Epoch: 3, Removed: T, First: Chunk{Card: &Card{Name: "Zed", Pic: &pic}}})
	if err != nil {
		t.Fatal(err)
	}
	cr, err := ParseRoom(cb, roomSlot(O, RingCard, 3, T))
	if err != nil {
		t.Fatal(err)
	}
	cS := RingSecret(O, RingCard, 3, T.Hash())
	if body, err := cr.Open(cS); err != nil || body.First.Card.Name != "Zed" {
		t.Fatalf("card: %v", err)
	}
}

func TestChunkRefusals(t *testing.T) {
	long := strings.Repeat("x", MaxText+1)
	m := Media{Blob: strings.Repeat("ab", 32), Key: base64.RawURLEncoding.EncodeToString(newKeyBytes()), Type: "jpeg"}
	for name, c := range map[string]Chunk{
		"long text":   {Items: []Item{{ID: "a", Text: long}}},
		"empty item":  {Items: []Item{{ID: "a"}}},
		"bad id":      {Items: []Item{{ID: "a/b", Text: "x"}}},
		"dup id":      {Items: []Item{{ID: "a", Text: "x"}, {ID: "a", Text: "y"}}},
		"many media":  {Items: []Item{{ID: "a", Media: slices.Repeat([]Media{m}, MaxMedia+1)}}},
		"bad media":   {Items: []Item{{ID: "a", Media: []Media{{Blob: "zz", Key: m.Key, Type: "jpeg"}}}}},
		"short key":   {Items: []Item{{ID: "a", Media: []Media{{Blob: m.Blob, Key: "AAAA", Type: "jpeg"}}}}},
		"gif":         {Items: []Item{{ID: "a", Media: []Media{{Blob: m.Blob, Key: m.Key, Type: "gif"}}}}},
		"long name":   {Card: &Card{Name: strings.Repeat("n", MaxName+1)}},
		"many posts":  {Items: someItems(MaxPosts+1, 1)},
		"negative ex": {Items: []Item{{ID: "a", Text: "x", Exp: -1}}},
	} {
		if _, err := c.encode(); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
	if _, err := BuildRoom(RoomInput{Owner: newKey(), Ring: RingPage, First: Chunk{Items: someItems(40, MaxText)}}); err == nil {
		t.Fatal("a first chunk over 64 KiB was built")
	}
	if _, err := BuildRoom(RoomInput{Owner: newKey(), Ring: RingPage, Older: make([][32]byte, MaxChunks)}); err == nil {
		t.Fatal("33 chunks were built")
	}
}

// Padding gives only the listed sizes, whatever the content.
func TestPaddingSizes(t *testing.T) {
	O := newKey()
	seen := map[string]map[int]bool{"room": {}, "chunk": {}, "door": {}}
	S := RingSecret(O, RingPage, 0, Removed{}.Hash())
	pub := RoomSigner(O, RingPage, 0, Removed{}.Hash()).Public().(ed25519.PublicKey)
	for n := 0; n <= 15; n++ {
		for _, textLen := range []int{1, 40, 700, 4000} {
			c := Chunk{Items: someItems(n, textLen)}
			if b, err := BuildRoom(RoomInput{Owner: O, Ring: RingPage, First: c, Older: make([][32]byte, n)}); err == nil {
				if !slices.Contains(RoomSizes, len(b)) {
					t.Fatalf("room head of %d bytes", len(b))
				}
				seen["room"][len(b)] = true
			}
			if obj, _, err := SealChunk(S, pub, c); err == nil {
				if !slices.Contains(RoomSizes, len(obj)) {
					t.Fatalf("chunk of %d bytes", len(obj))
				}
				seen["chunk"][len(obj)] = true
			}
		}
	}
	for _, n := range []int{0, 1, 63, 64, 65, 127, 128, 129, 200, 256, 257, 400, 512} {
		for _, notice := range []int{0, 500, MaxNotice} {
			b, err := BuildDoor(DoorInput{Owner: O, Ring: RingCard, Members: members(n), Notice: make([]byte, notice)})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(DoorSizes, len(b)) {
				t.Fatalf("door of %d bytes for %d rows", len(b), n)
			}
			seen["door"][len(b)] = true
		}
	}
	if len(seen["room"]) != 3 || len(seen["chunk"]) != 3 || len(seen["door"]) != 4 {
		t.Fatalf("not every class was reached: %v", seen)
	}
	if want := []int{5848, 10456, 19672, 38104}; !slices.Equal(DoorSizes, want) {
		t.Fatalf("door sizes %v, SOCIAL §3.4 says %v", DoorSizes, want)
	}
	for _, n := range []int{0, 1, 1000, PictureUnit - 44, PictureUnit - 43, 300_000, 800_000, MaxPictureBytes} {
		data := make([]byte, n)
		rand.Read(data)
		blob, m, err := SealPicture(data, "png", 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(blob)%PictureUnit != 0 || len(blob) > MaxObject || len(blob) != PictureSize(n) {
			t.Fatalf("picture of %d bytes sealed to %d", n, len(blob))
		}
		got, err := OpenPicture(blob, m)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("picture round trip: %v", err)
		}
	}
	if _, _, err := SealPicture(make([]byte, MaxPictureBytes+1), "png", 1, 1); err == nil {
		t.Fatal("a picture over 5 MiB was sealed")
	}
}

func TestPictureRefusals(t *testing.T) {
	blob, m, _ := SealPicture([]byte("picture"), "jpeg", 2, 3)
	alt := bytes.Clone(blob)
	alt[100] ^= 1
	if _, err := OpenPicture(alt, m); err == nil {
		t.Fatal("an altered blob opened")
	}
	other := m
	other.Key = base64.RawURLEncoding.EncodeToString(newKeyBytes())
	if _, err := OpenPicture(blob, other); err == nil {
		t.Fatal("a blob opened under another key")
	}
	sum := [32]byte{}
	other = m
	other.Blob = hex.EncodeToString(sum[:])
	if _, err := OpenPicture(blob, other); err == nil {
		t.Fatal("a blob opened under another name")
	}
}

// FuzzRoomBody fuzzes what sits behind the seal and the signature: the
// padded body of a room. Only the owner can sign one, but the owner's
// software may be broken or hostile, and the reader parses it anyway.
func FuzzRoomBody(f *testing.F) {
	js, _ := Chunk{Items: someItems(1, 5)}.encode()
	body := append([]byte{1}, make([]byte, 32)...)
	pt, _ := pad(append(body, js...), 512)
	f.Add(pt)
	f.Add([]byte{0, 0, 0, 0})
	f.Fuzz(func(t *testing.T, b []byte) {
		rb, err := parseRoomBody(b)
		if err != nil {
			return
		}
		if len(rb.Older) > maxOlder || !rb.First.valid() {
			t.Fatal("accepted an invalid body")
		}
	})
}

func FuzzParseChunk(f *testing.F) {
	js, _ := Chunk{Items: someItems(2, 5)}.encode()
	f.Add(js)
	f.Add([]byte(`{"card":{"name":"x","pic":{"b":"","k":"","t":"png"}}}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		c, err := ParseChunk(b)
		if err != nil {
			return
		}
		js, err := c.encode()
		if err != nil {
			t.Fatal("parsed a chunk that cannot be written back")
		}
		if !bytes.Equal(js, b) {
			t.Fatalf("parsed %q, which encodes as %q", b, js)
		}
	})
}

func FuzzUnpad(f *testing.F) {
	p, _ := pad([]byte("hello"), 64)
	f.Add(p)
	f.Fuzz(func(t *testing.T, b []byte) {
		body, err := unpad(b)
		if err != nil {
			return
		}
		again, err := pad(body, len(b))
		if err != nil || !bytes.Equal(again, b) {
			t.Fatal("padding has two readings")
		}
	})
}
