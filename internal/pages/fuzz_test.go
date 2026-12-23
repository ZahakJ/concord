package pages

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"testing"
)

// These targets get past the signature and hash checks, which a mutated
// input would otherwise never survive: each re-signs a mutated head with the
// test key, recomputes a chunk's or picture's name, or seals fuzzed
// plaintext under the real key. So the fields, the row order, the padding and
// the parsers behind them are what is fuzzed (review test gap 2).

// FuzzParseDoor fuzzes a door as a patch over a real one (fix round 4b):
// base picks one of two real doors (the second's notice is a store list,
// slice 4b, so ParseNotice is reached through Door.Stores), size one of
// DoorSizes (the door cut or padded to it), and patch is written over it
// at at. The door is then re-signed. A door is 5.8 to 37 KiB and parses
// only at those sizes: fuzzing it whole, the fuzzer minimized each new
// input for its whole -fuzzminimizetime (60 s) at a signature per try, and
// showed 0 execs/s from about 2,000 runs on (the stall). A patch stays
// small, and any door of a listed size is still one patch away.
func FuzzParseDoor(f *testing.F) {
	O := newKey()
	ms := members(3)
	W, slot := DoorSigner(O, RingPage), doorSlot(O, RingPage)
	b, _ := BuildDoor(DoorInput{Owner: O, Ring: RingPage, Epoch: 5, Members: ms, Version: 7, Expiry: 99, Notice: []byte("x")})
	nb, _ := EncodeNotice([]StoreClaim{{Node: []byte("node"), Key: [TokenKeyIDSize]byte(rep(1, 32))}})
	b2, _ := BuildDoor(DoorInput{Owner: O, Ring: RingPage, Epoch: 5, Members: ms, Version: 8, Expiry: 99, Notice: nb})
	bases := [][]byte{b, b2}
	f.Add(uint8(0), uint8(0), uint16(0), []byte(nil))
	f.Add(uint8(1), uint8(0), uint16(0), []byte(nil))
	f.Add(uint8(0), uint8(1), uint16(0), []byte(nil))
	// Two rows swapped.
	sw := append(bytes.Clone(b[doorHeader+RowSize:doorHeader+2*RowSize]), b[doorHeader:doorHeader+RowSize]...)
	f.Add(uint8(0), uint8(0), uint16(doorHeader), sw)
	f.Add(uint8(1), uint8(0), uint16(0), b[:100])
	f.Fuzz(func(t *testing.T, base, size uint8, at uint16, patch []byte) {
		d0 := bases[int(base)%len(bases)]
		b := make([]byte, DoorSizes[int(size)%len(DoorSizes)])
		copy(b, d0)
		if off := int(at) % len(b); len(patch) > 0 {
			copy(b[off:], patch)
		}
		b = resignDoor(b, W)
		d, err := ParseDoor(b, slot)
		if err != nil {
			return
		}
		// What got through is in order and opens or does not, never panics.
		for i := 1; i < len(d.rows)/RowSize; i++ {
			if bytes.Compare(d.row(i-1), d.row(i)) >= 0 {
				t.Fatal("rows out of order were accepted")
			}
		}
		for _, m := range ms {
			if e, ok := d.Open(m.Pair); ok {
				d.Notice(e.S)
				if cs, err := d.Stores(e.S); err == nil {
					if again, err := EncodeNotice(cs); err != nil || len(cs) > MaxNoticeStores {
						t.Fatalf("a store list was read that does not encode: %v", err)
					} else if n, _ := d.Notice(e.S); !bytes.Equal(again, n) {
						t.Fatal("a store list was read that is not its one encoding")
					}
				}
			}
		}
	})
}

func FuzzParseRoom(f *testing.F) {
	O := newKey()
	T := Removed{}
	W, slot := RoomSigner(O, RingPage, 0, T.Hash()), roomSlot(O, RingPage, 0, T)
	S := RingSecret(O, RingPage, 0, T.Hash())
	b, _ := BuildRoom(RoomInput{Owner: O, Ring: RingPage, Removed: T, First: Chunk{Items: someItems(2, 10)}})
	b2, _ := BuildRoom(RoomInput{Owner: O, Ring: RingPage, Removed: T, Version: 9, First: Chunk{Items: someItems(30, 400)}})
	bases := [][]byte{b, b2}
	body, _ := pad(append([]byte{0}, `{"items":[]}`...), 100)
	f.Add(uint8(0), uint8(0), uint16(0), []byte(nil), uint8(0), body)
	f.Add(uint8(1), uint8(1), uint16(40), []byte{1, 2, 3}, uint8(1), []byte{})
	f.Add(uint8(0), uint8(2), uint16(0), b[:64], uint8(2), []byte{0, 0, 0, 1, 0})
	// The target fuzzes a patch over a real room, and the room's size as a
	// number of its own (SOCIAL §10, slice 5, N6): an earlier target took
	// the size from the input's length, so every byte the minimizer took
	// away moved the input off a room size, lost the coverage and cost a
	// signature, and the fuzzer stalled in minimization (4b fix round F12,
	// the same cause in FuzzParseDoor). ParseRoom and the format are
	// unchanged.
	f.Fuzz(func(t *testing.T, base, size uint8, at uint16, patch []byte, bodySize uint8, body []byte) {
		// 1: a real room, patched, re-signed, so the header fields, the seal
		// and the padding are reached.
		r0 := bases[int(base)%len(bases)]
		mb := make([]byte, RoomSizes[int(size)%len(RoomSizes)])
		copy(mb, r0)
		if off := int(at) % len(mb); len(patch) > 0 {
			copy(mb[off:], patch)
		}
		if r, err := ParseRoom(resignRoom(mb, W), slot); err == nil {
			r.Open(S)
		}
		// 2: fuzzed plaintext sealed and signed correctly, so the padding and
		// the body parser are reached through Open.
		rs := RoomSizes[int(bodySize)%len(RoomSizes)]
		pt := make([]byte, rs-roomOverhead)
		copy(pt, body)
		key := RoomKey(S)
		out := append([]byte(nil), W.Public().(ed25519.PublicKey)...)
		out = append(out, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 2)
		nonce := randomNonce()
		out = append(out, nonce...)
		out = aead(key[:]).Seal(out, nonce, pt, out[:roomHeader])
		out = append(out, ed25519.Sign(W, sigMsg(labelRoomSig, out))...)
		r, err := ParseRoom(out, slot)
		if err != nil {
			t.Fatalf("a correctly signed room was refused: %v", err)
		}
		if rb, err := r.Open(S); err == nil && (len(rb.Older) > maxOlder || !rb.First.valid()) {
			t.Fatal("accepted an invalid body")
		}
	})
}

// FuzzOpenGrant: a grant opens only as SealGrant writes it (one size, one
// encoding), and what opens is valid and seals again to an equal grant.
// The target patches a real sealed grant's plaintext, then seals it right,
// so the padding and the parser are reached past the AEAD.
func FuzzOpenGrant(f *testing.F) {
	P := newKey()
	g := Grant{Cred: rep(3, 32), Doors: [][]byte{rep(1, SlotSize), rep(2, SlotSize)}, Blob: rep(4, SlotSize),
		Stores: []string{"/p2p/a/p2p-circuit/p2p/b"}, Keys: []GrantKey{{Node: "b", Key: rep(5, 300)}},
		Reach: GrantReach{Rendezvous: []string{"/dns4/x/tcp/1/p2p/y"}, Devices: [][]byte{rep(6, 32)}}}
	js, _ := json.Marshal(g)
	f.Add(uint16(0), []byte(nil), false)
	f.Add(uint16(8), []byte(`"cred":"AAAA"`), false)
	f.Add(uint16(4), js[:20], true)
	f.Fuzz(func(t *testing.T, at uint16, patch []byte, raw bool) {
		pt, _ := pad(js, GrantSize)
		if raw {
			pt = make([]byte, GrantSize)
		}
		if off := int(at) % len(pt); len(patch) > 0 {
			copy(pt[off:], patch)
		}
		k := grantKey(P, RoleScanner)
		nonce := randomNonce()
		b := append(nonce, aead(k[:]).Seal(nil, nonce, pt, []byte(labelGrant+string([]byte{RoleScanner})))...)
		got, err := OpenGrant(P, RoleScanner, b)
		if err != nil {
			return
		}
		again, err := SealGrant(P, RoleScanner, *got)
		if err != nil {
			t.Fatalf("an opened grant does not seal again: %v", err)
		}
		back, err := OpenGrant(P, RoleScanner, again)
		if err != nil || !reflect.DeepEqual(back, got) {
			t.Fatal("a grant is not its one encoding")
		}
		if _, err := OpenGrant(P, RoleIssuer, b); err == nil {
			t.Fatal("a scanner's grant opened as the issuer's")
		}
	})
}

func FuzzOpenChunk(f *testing.F) {
	S := newKey()
	pub := ed25519.PublicKey(newKeyBytes())
	obj, _, _ := SealChunk(S, pub, Chunk{Items: someItems(1, 5)})
	js, _ := Chunk{Items: someItems(2, 5)}.encode()
	f.Add(obj, js)
	f.Add(obj[:100], []byte{})
	f.Fuzz(func(t *testing.T, obj, pt []byte) {
		// 1: a mutated object under its own recomputed name, so the hash check
		// passes and the seal is what refuses it.
		OpenChunk(S, pub, obj, sha256.Sum256(obj))
		// 2: fuzzed plaintext sealed under the real key, so unpad and
		// ParseChunk are reached.
		size := RoomSizes[len(pt)%len(RoomSizes)]
		p := make([]byte, size-chunkOverhead)
		copy(p, pt)
		key := RoomKey(S)
		nonce := randomNonce()
		sealed := aead(key[:]).Seal(nonce, nonce, p, sigMsg(labelChunkAD, pub))
		c, err := OpenChunk(S, pub, sealed, sha256.Sum256(sealed))
		if err == nil && !c.valid() {
			t.Fatal("accepted an invalid chunk")
		}
	})
}

func FuzzOpenPicture(f *testing.F) {
	blob, _, _ := SealPicture([]byte("picture"), "jpeg", 2, 3)
	f.Add(blob[:200], []byte("data"))
	f.Add(blob, []byte{})
	key := bytes.Repeat([]byte{9}, KeySize)
	f.Fuzz(func(t *testing.T, b, pt []byte) {
		// 1: a mutated blob under its recomputed name and a valid key.
		sum := sha256.Sum256(b)
		med := Media{Blob: hex.EncodeToString(sum[:]), Key: base64.RawURLEncoding.EncodeToString(key), Type: "png"}
		OpenPicture(b, med)
		// 2: fuzzed plaintext sealed under that key, so unpad is reached.
		p := make([]byte, PictureUnit-chunkOverhead)
		copy(p, pt)
		sealed := sealPicturePlain(key, randomNonce(), p)
		sum = sha256.Sum256(sealed)
		med.Blob = hex.EncodeToString(sum[:])
		got, err := OpenPicture(sealed, med)
		if err == nil {
			if again, perr := pad(got, len(p)); perr != nil || !bytes.Equal(again, p) {
				t.Fatal("a picture has two readings")
			}
		}
	})
}
