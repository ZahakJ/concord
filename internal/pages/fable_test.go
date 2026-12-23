package pages

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"math/bits"
	"slices"
	"testing"
	"time"
)

// The door header carries a value keyed by O, so a holder of the door bytes
// and a list of candidates cannot confirm who is in T (review F1).
func TestDoorHeadKeyedByOwner(t *testing.T) {
	O := newKey()
	victim := ContactID(sha256.Sum256([]byte("victim account key")))
	T := Removed{victim: 1}
	b, err := BuildDoor(DoorInput{Owner: O, Ring: RingPage, Epoch: 9, Removed: T, Members: members(3), Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	d, err := ParseDoor(b, doorSlot(O, RingPage))
	if err != nil {
		t.Fatal(err)
	}
	// The attacker's tests: the old unkeyed header, with every counter a
	// candidate could have, and the same HKDF under a guessed key.
	for ctr := uint32(1); ctr <= 8; ctr++ {
		guess := Removed{victim: ctr}.Hash()
		if [THashSize]byte(guess[:THashSize]) == d.THead {
			t.Fatalf("the header is the unkeyed hash of T (counter %d)", ctr)
		}
		if HeadOf([KeySize]byte{}, RingPage, 9, guess) == d.THead {
			t.Fatal("the header does not depend on O")
		}
	}
	empty := Removed{}.Hash()
	if [THashSize]byte(empty[:THashSize]) == d.THead {
		t.Fatal("the header is an unkeyed hash")
	}
	if HeadOf(O, RingPage, 9, T.Hash()) != d.THead {
		t.Fatal("the owner cannot recompute its own header")
	}
}

func TestDoorHeadSeparatesOwnersEpochsRings(t *testing.T) {
	empty := Removed{}.Hash()
	O1, O2 := newKey(), newKey()
	seen := map[[THashSize]byte]string{}
	for name, h := range map[string][THashSize]byte{
		"owner 1":        HeadOf(O1, RingPage, 5, empty),
		"owner 2":        HeadOf(O2, RingPage, 5, empty),
		"owner 1 e 6":    HeadOf(O1, RingPage, 6, empty),
		"owner 1 card":   HeadOf(O1, RingCard, 5, empty),
		"owner 1, T set": HeadOf(O1, RingPage, 5, Removed{ContactID{1}: 1}.Hash()),
	} {
		if prev, dup := seen[h]; dup {
			t.Errorf("%s and %s share a header", name, prev)
		}
		seen[h] = name
	}
	// Two epochs with one T make two doors with different headers on the wire.
	ms := members(2)
	var heads [][THashSize]byte
	for _, e := range []uint32{5, 6} {
		b, _ := BuildDoor(DoorInput{Owner: O1, Ring: RingPage, Epoch: e, Removed: Removed{}, Members: ms, Version: 1})
		d, err := ParseDoor(b, doorSlot(O1, RingPage))
		if err != nil {
			t.Fatal(err)
		}
		heads = append(heads, d.THead)
	}
	if heads[0] == heads[1] {
		t.Fatal("two epochs with one T carry one header")
	}
}

// A code whose mode byte was flipped in transit decodes fine, but the
// handshake fails on both sides, and the pair key differs (review F2).
func TestFlippedModeFailsBothSides(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	issued, err := NewCode(ModeLink, testPeerID(t), nil, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(issued.Encode()[len(codePrefix):])
	if err != nil {
		t.Fatal(err)
	}
	raw[0] = byte(ModeMeet) // Mallory upgrades a link code to "met"
	scanned, err := DecodeCode(codePrefix+base64.RawURLEncoding.EncodeToString(raw), now)
	if err != nil {
		t.Fatal(err)
	}
	if scanned.Mode != ModeMeet || !bytes.Equal(scanned.Secret, issued.Secret) {
		t.Fatal("test setup: the flip should only change the mode")
	}
	sn, _ := Challenge()
	in, _ := Challenge()
	const iss, scn = "issuer-device", "scanner-device"
	// The issuer judges the scanner's proof by its own record; the scanner
	// judges the issuer's by the byte it decoded.
	if ProofEqual(IssuerProof(issued.Secret, issued.Mode, sn, in, iss, scn), IssuerProof(scanned.Secret, scanned.Mode, sn, in, iss, scn)) {
		t.Error("scanner accepts an issuer proof made for another mode")
	}
	if ProofEqual(ScannerProof(scanned.Secret, scanned.Mode, sn, in, iss, scn), ScannerProof(issued.Secret, issued.Mode, sn, in, iss, scn)) {
		t.Error("issuer accepts a scanner proof made for another mode")
	}
	// And an unflipped pair still agrees.
	if !ProofEqual(ScannerProof(issued.Secret, issued.Mode, sn, in, iss, scn), ScannerProof(issued.Secret, issued.Mode, sn, in, iss, scn)) {
		t.Error("matching modes disagree")
	}
	// The transcript, so P, differs too.
	f := PairFrames{Mode: issued.Mode, KID: KID(issued.Secret), ScannerNonce: sn, IssuerNonce: in, IssuerPeer: iss, ScannerPeer: scn}
	g := f
	g.Mode = scanned.Mode
	if bytes.Equal(f.Transcript(), g.Transcript()) {
		t.Error("the transcript does not carry the mode")
	}
}

// No input panics (review F9). Keys are [32]byte, so the compiler holds the
// length; what is left is a zero value, a nil slice or hostile bytes.
func TestNoInputPanics(t *testing.T) {
	var zero [KeySize]byte
	var slot Slot
	for _, b := range [][]byte{nil, {}, {0}, make([]byte, 31), make([]byte, 5848), make([]byte, 4096), make([]byte, 65536)} {
		if _, err := ParseDoor(b, slot); err == nil {
			t.Error("ParseDoor accepted junk")
		}
		if _, err := ParseRoom(b, slot); err == nil {
			t.Error("ParseRoom accepted junk")
		}
		if _, err := OpenChunk(zero, nil, b, [32]byte{}); err == nil {
			t.Error("OpenChunk accepted junk")
		}
		if _, err := OpenPicture(b, Media{Key: "AAAA", Blob: "zz"}); err == nil {
			t.Error("OpenPicture accepted junk")
		}
		if _, err := DecodeRemoved(b); err == nil && len(b) != 0 && b[0] != 0 {
			t.Error("DecodeRemoved accepted junk")
		}
		DecodeCode(string(b), time.Now())
		ParseChunk(b)
		ProofEqual(b, b)
		KID(b)
		proof(b, roleIssuer, b)
	}
	// Zero-value keys and zero-value parsed types.
	var d Door
	if _, ok := d.Open(zero); ok {
		t.Error("a zero Door opened")
	}
	if _, err := d.Notice(zero); err == nil {
		t.Error("a zero Door gave a notice")
	}
	var r Room
	if _, err := r.Open(zero); err == nil {
		t.Error("a zero Room opened")
	}
	if _, err := BuildDoor(DoorInput{Ring: RingPage, Members: []Member{{}}}); err != nil {
		t.Errorf("a zero owner key and pair key: %v", err)
	}
	if _, err := BuildRoom(RoomInput{Ring: RingPage}); err != nil {
		t.Errorf("a zero owner key: %v", err)
	}
	AllocationSigner(zero, nil)
	PairKey(PairFrames{}, zero, zero, [SecretSize]byte{})
	AssemblePage(PageInput{})
	AssemblePage(PageInput{Ring: RingPage, Door: &d})
	if _, err := NewCode(ModeMeet, "", nil, nil, time.Now()); err != nil {
		t.Logf("NewCode with empty peer: %v", err)
	}
}

// Review F6: highest-counter-wins undoes a concurrent shut-out, and the
// device whose act lost is told.
func TestFlippedReportsLostActs(t *testing.T) {
	c, d := ContactID{1}, ContactID{2}
	a, b := Removed{}, Removed{}
	a.ShutOut(c)
	a.LetBack(c) // device A: out, then back in: counter 2
	b.ShutOut(c) // device B, not having heard: out, counter 1
	b.ShutOut(d) // and another contact, which nobody undid
	m, err := Merge(a, b)
	if err != nil || m.Out(c) || !m.Out(d) {
		t.Fatalf("merge: %v, out(c)=%v out(d)=%v", err, m.Out(c), m.Out(d))
	}
	if got := Flipped(b, m); len(got) != 1 || got[0] != c {
		t.Errorf("B should be told about c only, got %v", got)
	}
	if got := Flipped(a, m); len(got) != 1 || got[0] != d {
		t.Errorf("A learns d is out, got %v", got)
	}
	if got := Flipped(m, m); len(got) != 0 {
		t.Errorf("no change reported as a flip: %v", got)
	}
	// Absent against zero is not a flip; absent against odd is.
	if got := Flipped(Removed{c: 0}, Removed{}); len(got) != 0 {
		t.Errorf("zero vs absent: %v", got)
	}
	if got := Flipped(Removed{}, Removed{c: 1}); len(got) != 1 {
		t.Errorf("absent vs out: %v", got)
	}
}

// Review F8: a ring's first epoch is random and below 2^31.
func TestStartEpoch(t *testing.T) {
	seen := map[uint32]bool{}
	var high bool
	for range 200 {
		e := StartEpoch()
		if e >= 1<<31 {
			t.Fatalf("epoch %d is not below 2^31", e)
		}
		high = high || e >= 1<<30
		seen[e] = true
	}
	if len(seen) < 190 || !high {
		t.Fatalf("not random: %d distinct, upper half seen: %v", len(seen), high)
	}
}

// Review F5: a full removed set fails open for that contact: ShutOut refuses
// and the next door still holds a row for them. The caller must leave them
// out of Members.
func TestRemovedFullFailsOpen(t *testing.T) {
	T := Removed{}
	for i := range MaxRemoved {
		var id ContactID
		id[0], id[1] = byte(i), byte(i>>8)
		if ok, err := T.ShutOut(id); !ok || err != nil {
			t.Fatalf("shut-out %d: %v %v", i, ok, err)
		}
	}
	late := ContactID{0xff, 0xff, 0xff}
	ms := members(2)
	ms[0].ID = late
	if _, err := T.ShutOut(late); err != ErrRemovedFull {
		t.Fatalf("err = %v", err)
	}
	O := newKey()
	build := func(ms []Member) *Door {
		b, err := BuildDoor(DoorInput{Owner: O, Ring: RingPage, Epoch: 1, Removed: T, Members: ms, Version: 1})
		if err != nil {
			t.Fatal(err)
		}
		d, err := ParseDoor(b, doorSlot(O, RingPage))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if _, ok := build(ms).Open(ms[0].Pair); !ok {
		t.Fatal("a refused shut-out should leave the contact in (fails open)")
	}
	if _, ok := build(ms[1:]).Open(ms[0].Pair); ok {
		t.Fatal("leaving the contact out of Members must keep them out")
	}
}

// Review test gap 7: the room head, an older chunk and a picture, built by
// vectors.py with fixed nonces, open and match in Go. They pin the layouts,
// labels and associated data of the three objects whose nonces are random.
func TestSealedObjectVectors(t *testing.T) {
	v, h := loadVectors(t)
	O := [KeySize]byte(h("O"))
	ring, e := Ring(v["ring"].(float64)), uint32(v["epoch"].(float64))
	T := Removed{ContactID(fill(1)): 1, ContactID(fill(2)): 2}
	tHash := T.Hash()
	S := RingSecret(O, ring, e, tHash)
	roomPub := RoomSigner(O, ring, e, tHash).Public().(ed25519.PublicKey)

	r, err := ParseRoom(h("room_bytes"), SlotOf(roomPub))
	if err != nil {
		t.Fatal(err)
	}
	if r.Epoch != e || r.Version != uint64(v["room_version"].(float64)) || r.Expiry != uint32(v["room_expiry"].(float64)) {
		t.Errorf("room header: %+v", r)
	}
	body, err := r.Open(S)
	if err != nil {
		t.Fatal(err)
	}
	if len(body.Older) != 1 || !bytes.Equal(body.Older[0][:], h("room_older_name")) ||
		len(body.First.Items) != 1 || body.First.Items[0].Text != "hi" {
		t.Errorf("room body: %+v", body)
	}

	c, err := OpenChunk(S, roomPub, h("chunk_obj"), [32]byte(mustHex(t, v["chunk_name"].(string))))
	if err != nil || len(c.Items) != 1 || c.Items[0].Text != "older" {
		t.Errorf("chunk: %v %+v", err, c)
	}

	pt, err := pad(h("picture_data"), 64<<10-chunkOverhead)
	if err != nil {
		t.Fatal(err)
	}
	blob := sealPicturePlain(h("picture_key"), h("picture_nonce"), pt)
	sum := sha256.Sum256(blob)
	if hex.EncodeToString(sum[:]) != v["picture_sha256"].(string) || len(blob) != int(v["picture_size"].(float64)) {
		t.Errorf("picture blob %x, want %s", sum, v["picture_sha256"])
	}
	m := Media{Blob: v["picture_sha256"].(string), Key: base64.RawURLEncoding.EncodeToString(h("picture_key")), Type: "png"}
	if got, err := OpenPicture(blob, m); err != nil || string(got) != "picture" {
		t.Errorf("open picture: %v %q", err, got)
	}
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// resignDoor puts the owner's door key and a fresh signature on door-sized
// bytes, so a mutation gets past the slot and signature checks to the fields.
func resignDoor(b []byte, W ed25519.PrivateKey) []byte {
	if !slices.Contains(DoorSizes, len(b)) {
		return b
	}
	b = bytes.Clone(b)
	copy(b, W.Public().(ed25519.PublicKey))
	n := len(b) - ed25519.SignatureSize
	copy(b[n:], ed25519.Sign(W, sigMsg(labelDoorSig, b[:n])))
	return b
}

func resignRoom(b []byte, W ed25519.PrivateKey) []byte {
	if !slices.Contains(RoomSizes, len(b)) {
		return b
	}
	b = bytes.Clone(b)
	copy(b, W.Public().(ed25519.PublicKey))
	n := len(b) - ed25519.SignatureSize
	copy(b[n:], ed25519.Sign(W, sigMsg(labelRoomSig, b[:n])))
	return b
}

// Review test gap 3: rows must be in strictly rising order, and a validly
// re-signed door with two rows swapped, or one row twice, is refused.
func TestRowOrderRefusedWhenSigned(t *testing.T) {
	O := newKey()
	b, err := BuildDoor(DoorInput{Owner: O, Ring: RingPage, Epoch: 3, Members: members(5), Version: 2, Expiry: 9})
	if err != nil {
		t.Fatal(err)
	}
	W, slot := DoorSigner(O, RingPage), doorSlot(O, RingPage)
	if _, err := ParseDoor(resignDoor(b, W), slot); err != nil {
		t.Fatalf("control: the door re-signed unchanged: %v", err)
	}
	row := func(b []byte, i int) []byte { return b[doorHeader+i*RowSize : doorHeader+(i+1)*RowSize] }
	swapped := bytes.Clone(b)
	r0, r1 := bytes.Clone(row(b, 0)), bytes.Clone(row(b, 1))
	copy(row(swapped, 0), r1)
	copy(row(swapped, 1), r0)
	if _, err := ParseDoor(resignDoor(swapped, W), slot); err == nil {
		t.Error("a door with two rows swapped was accepted")
	}
	dup := bytes.Clone(b)
	copy(row(dup, 1), r0)
	if _, err := ParseDoor(resignDoor(dup, W), slot); err == nil {
		t.Error("a door with a duplicated row was accepted")
	}
	// Last two rows, too.
	last := len(b) - ed25519.SignatureSize - noticeSize
	n := (last - doorHeader) / RowSize
	sw := bytes.Clone(b)
	a, c := bytes.Clone(row(b, n-2)), bytes.Clone(row(b, n-1))
	copy(row(sw, n-2), c)
	copy(row(sw, n-1), a)
	if _, err := ParseDoor(resignDoor(sw, W), slot); err == nil {
		t.Error("a door with its last two rows swapped was accepted")
	}
}

// Review test gap 1: a door is not a room by its label, not by its size.
// Room-sized bytes signed with the door key and the door label are refused by
// ParseRoom, while the same bytes under the room label are accepted: the
// label is the only difference.
func TestDoorLabelIsNotARoom(t *testing.T) {
	O := newKey()
	W := DoorSigner(O, RingPage)
	slot := doorSlot(O, RingPage)
	for _, size := range RoomSizes {
		b := make([]byte, size)
		copy(b, W.Public().(ed25519.PublicKey))
		n := size - ed25519.SignatureSize
		copy(b[n:], ed25519.Sign(W, sigMsg(labelRoomSig, b[:n])))
		if _, err := ParseRoom(b, slot); err != nil {
			t.Fatalf("control (%d): the room label should pass: %v", size, err)
		}
		copy(b[n:], ed25519.Sign(W, sigMsg(labelDoorSig, b[:n])))
		if _, err := ParseRoom(b, slot); err == nil {
			t.Errorf("room-sized bytes signed with the door label were accepted as a room (%d)", size)
		}
	}
}

// Review test gap 4: a pair key from one owner's door opens nothing in
// another owner's door that holds no row for it.
func TestPairKeyOpensNothingInAnotherOwnersDoor(t *testing.T) {
	A, B := newKey(), newKey()
	shared := members(1)[0]
	other := members(3)
	da, _ := BuildDoor(DoorInput{Owner: A, Ring: RingPage, Epoch: 1, Members: append([]Member{shared}, other...), Version: 1})
	db, _ := BuildDoor(DoorInput{Owner: B, Ring: RingPage, Epoch: 1, Members: other, Version: 1})
	pa, err := ParseDoor(da, doorSlot(A, RingPage))
	if err != nil {
		t.Fatal(err)
	}
	pb, err := ParseDoor(db, doorSlot(B, RingPage))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := pa.Open(shared.Pair); !ok {
		t.Fatal("control: the member opens its own owner's door")
	}
	if _, ok := pb.Open(shared.Pair); ok {
		t.Fatal("a pair key opened another owner's door")
	}
	// Nor does A's door open under a row key made for B's slot: a door that
	// is parsed at the wrong slot is refused.
	if _, err := ParseDoor(da, doorSlot(B, RingPage)); err == nil {
		t.Fatal("a door parsed at another owner's slot")
	}
}

// Review test gap 5: the code id depends on every bit of the secret and gives
// none of it away.
func TestKIDLooksRandom(t *testing.T) {
	secret := make([]byte, SecretSize)
	var flips, trials int
	for i := range 64 {
		rand.Read(secret)
		kid := KID(secret)
		if len(kid) != 8 {
			t.Fatalf("kid is %d bytes", len(kid))
		}
		for w := 0; w+4 <= len(kid); w++ {
			if bytes.Contains(secret, kid[w:w+4]) {
				t.Fatalf("the id %x holds bytes of the secret %x", kid, secret)
			}
		}
		other := bytes.Clone(secret)
		other[i%SecretSize] ^= 1 << (i % 8)
		k2 := KID(other)
		for j := range kid {
			flips += bits.OnesCount8(kid[j] ^ k2[j])
		}
		trials++
	}
	if avg := float64(flips) / float64(trials); avg < 24 || avg > 40 {
		t.Fatalf("one flipped secret bit changed %.1f of 64 id bits on average", avg)
	}
}
