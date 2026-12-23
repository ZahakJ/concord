package pages

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
)

// vectorDoorInput is TestDoorFixedBytes's door input, with notice as given.
func vectorDoorInput(t *testing.T, notice []byte) DoorInput {
	t.Helper()
	v, h := loadVectors(t)
	mem := []Member{{ID: ContactID(fill(1)), Pair: newKey()}} // shut out: no row
	for _, m := range v["door_members"].([]any) {
		pair := m.([]any)
		id, _ := hex.DecodeString(pair[0].(string))
		p, _ := hex.DecodeString(pair[1].(string))
		mem = append(mem, Member{ID: ContactID(id), Pair: [KeySize]byte(p)})
	}
	notes := [32]byte(rep(0x33, 32))
	return DoorInput{
		Owner: [KeySize]byte(h("O")), Ring: Ring(v["ring"].(float64)), Epoch: uint32(v["epoch"].(float64)),
		Removed: Removed{ContactID(fill(1)): 1, ContactID(fill(2)): 2},
		Members: mem, Version: uint64(v["version"].(float64)), Expiry: uint32(v["door_expiry"].(float64)),
		Notice: notice, Notes: &notes,
	}
}

func vectorClaims(t *testing.T) []StoreClaim {
	t.Helper()
	v, _ := loadVectors(t)
	var cs []StoreClaim
	for _, c := range v["notice_v1_claims"].([]any) {
		pair := c.([]any)
		n, _ := hex.DecodeString(pair[0].(string))
		k, _ := hex.DecodeString(pair[1].(string))
		cs = append(cs, StoreClaim{Node: n, Key: [TokenKeyIDSize]byte(k)})
	}
	return cs
}

// TestNoticeVectors (slice 4b item 1): the version-1 store list, encoded
// from claims given out of order, is vectors.py's bytes; the door that
// carries it is vectors.py's door; and a member opens it back to the same
// claims, sorted.
func TestNoticeVectors(t *testing.T) {
	v, h := loadVectors(t)
	claims := vectorClaims(t)
	notice, err := EncodeNotice(claims)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(notice, h("notice_v1")) {
		t.Fatalf("notice = %x\nwant     %x", notice, h("notice_v1"))
	}
	in := vectorDoorInput(t, notice)
	b, err := BuildDoor(in)
	if err != nil {
		t.Fatal(err)
	}
	if got := sha256.Sum256(b); hex.EncodeToString(got[:]) != v["door_v1_sha256"] {
		t.Fatalf("door sha256 = %x, want %s", got, v["door_v1_sha256"])
	}
	if got := b[len(b)-ed25519.SignatureSize-noticeSize:][:NonceSize]; !bytes.Equal(got, h("notice_v1_nonce")) {
		t.Fatalf("notice nonce = %x", got)
	}
	d, err := ParseDoor(b, doorSlot(in.Owner, in.Ring))
	if err != nil {
		t.Fatal(err)
	}
	e, ok := d.Open(in.Members[2].Pair)
	if !ok {
		t.Fatal("no row")
	}
	got, err := d.Stores(e.S)
	if err != nil || len(got) != 3 {
		t.Fatalf("stores %v %v", got, err)
	}
	for i := 1; i < len(got); i++ {
		if claimCompare(got[i-1], got[i]) >= 0 {
			t.Fatal("claims not sorted")
		}
	}
	again, _ := EncodeNotice(got)
	if !bytes.Equal(again, notice) {
		t.Fatal("parsed claims do not encode to the same bytes")
	}
}

// TestNoticeOldVectorRefused (slice 4b item 1, the stated reason): the
// slice-1 door vector still parses and opens, byte for byte as before; its
// notice ("stores: alpha, beta", which slice 1 gave no format) is refused
// as a store list, and an empty notice (every door slice 4a wrote) names
// no store.
func TestNoticeOldVectorRefused(t *testing.T) {
	v, h := loadVectors(t)
	in := vectorDoorInput(t, h("door_notice"))
	b, err := BuildDoor(in)
	if err != nil {
		t.Fatal(err)
	}
	if got := sha256.Sum256(b); hex.EncodeToString(got[:]) != v["door_sha256"] {
		t.Fatal("the slice-1 door vector changed")
	}
	d, err := ParseDoor(b, doorSlot(in.Owner, in.Ring))
	if err != nil {
		t.Fatal(err)
	}
	e, _ := d.Open(in.Members[2].Pair)
	if n, err := d.Notice(e.S); err != nil || !bytes.Equal(n, h("door_notice")) {
		t.Fatalf("old notice %q %v", n, err)
	}
	if _, err := d.Stores(e.S); !errors.Is(err, ErrNotice) {
		t.Fatalf("an unversioned notice was read as stores: %v", err)
	}
	in.Notice = nil
	b, _ = BuildDoor(in)
	d, _ = ParseDoor(b, doorSlot(in.Owner, in.Ring))
	if cs, err := d.Stores(e.S); err != nil || cs != nil {
		t.Fatalf("empty notice: %v %v", cs, err)
	}
}

// TestNoticeOneEncoding: every way off the one encoding is refused, by the
// encoder and by the parser.
func TestNoticeOneEncoding(t *testing.T) {
	node := rep(7, 38)
	k1, k2 := [TokenKeyIDSize]byte(rep(1, 32)), [TokenKeyIDSize]byte(rep(2, 32))
	good, err := EncodeNotice([]StoreClaim{{Node: node, Key: k2}, {Node: node, Key: k1}})
	if err != nil {
		t.Fatal(err)
	}
	if cs, err := ParseNotice(good); err != nil || len(cs) != 2 || cs[0].Key != k1 {
		t.Fatalf("%v %v", cs, err)
	}
	for name, cs := range map[string][]StoreClaim{
		"twice":     {{Node: node, Key: k1}, {Node: node, Key: k1}},
		"no node":   {{Key: k1}},
		"long node": {{Node: rep(1, MaxNodeID+1)}},
		"too many": {{Node: rep(1, 1)}, {Node: rep(2, 1)}, {Node: rep(3, 1)}, {Node: rep(4, 1)}, {Node: rep(5, 1)},
			{Node: rep(6, 1)}, {Node: rep(7, 1)}, {Node: rep(8, 1)}, {Node: rep(9, 1)}},
	} {
		if _, err := EncodeNotice(cs); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
	if b, err := EncodeNotice(nil); err != nil || b != nil {
		t.Fatal("no claims is not the empty notice")
	}
	swapped := append([]byte{1, 2}, good[2+1+38+32:]...)
	swapped = append(swapped, good[2:2+1+38+32]...)
	bad := map[string][]byte{
		"version 2":  append([]byte{2}, good[1:]...),
		"count 0":    {1, 0},
		"count high": append([]byte{1, 3}, good[2:]...),
		"count 9":    append([]byte{1, 9}, good[2:]...),
		"trailing":   append(bytes.Clone(good), 0),
		"short":      good[:len(good)-1],
		"order":      swapped,
		"node 0":     append([]byte{1, 1, 0}, rep(0, 32)...),
		"node 65":    append(append([]byte{1, 1, 65}, rep(1, 65)...), rep(0, 32)...),
		"one byte":   {1},
		// Fix round 4b (the review's mutants k and l): a claim twice, and
		// nine well-formed claims in order.
		"twice": append(append([]byte{1, 2}, good[2:2+1+38+32]...), good[2:2+1+38+32]...),
		"nine":  nineClaims(),
	}
	for name, b := range bad {
		if _, err := ParseNotice(b); !errors.Is(err, ErrNotice) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// nineClaims is a version-1 body of nine distinct claims, sorted: one past
// MaxNoticeStores, every claim well formed.
func nineClaims() []byte {
	b := []byte{1, MaxNoticeStores + 1}
	for i := range MaxNoticeStores + 1 {
		b = append(b, 1, byte(i+1))
		b = append(b, rep(byte(i), TokenKeyIDSize)...)
	}
	return b
}

// TestNoticeNamesNothingInClear (SOCIAL §10, "Required before the token
// switch": no door names a key id or node id in the clear). The door's
// bytes hold neither a node id nor a key id of its notice, nor any 16
// bytes of them.
func TestNoticeNamesNothingInClear(t *testing.T) {
	claims := vectorClaims(t)
	notice, _ := EncodeNotice(claims)
	b, err := BuildDoor(vectorDoorInput(t, notice))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range claims {
		for _, part := range [][]byte{c.Node[len(c.Node)-16:], c.Key[:16], c.Key[16:]} {
			if bytes.Contains(b, part) {
				t.Fatalf("the door holds %x in the clear", part)
			}
		}
	}
}

// FuzzParseNotice: whatever parses has one encoding, the one it came in.
func FuzzParseNotice(f *testing.F) {
	good, _ := EncodeNotice([]StoreClaim{{Node: rep(7, 38), Key: [TokenKeyIDSize]byte(rep(1, 32))}, {Node: rep(8, 2)}})
	f.Add(good)
	f.Add([]byte{})
	f.Add([]byte("stores: alpha, beta"))
	f.Fuzz(func(t *testing.T, b []byte) {
		cs, err := ParseNotice(b)
		if err != nil {
			return
		}
		again, err := EncodeNotice(cs)
		if err != nil || !bytes.Equal(again, b) {
			t.Fatalf("%x parsed but encodes as %x (%v)", b, again, err)
		}
	})
}
