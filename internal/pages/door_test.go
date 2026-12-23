package pages

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	mrand "math/rand/v2"
	"slices"
	"testing"
)

func newKey() (k [KeySize]byte) {
	rand.Read(k[:])
	return k
}

func members(n int) []Member {
	ms := make([]Member, n)
	for i := range ms {
		rand.Read(ms[i].ID[:])
		ms[i].Pair = newKey()
	}
	return ms
}

func doorSlot(O [KeySize]byte, ring Ring) Slot {
	return SlotOf(DoorSigner(O, ring).Public().(ed25519.PublicKey))
}

func roomSlot(O [KeySize]byte, ring Ring, e uint32, T Removed) Slot {
	return SlotOf(RoomSigner(O, ring, e, T.Hash()).Public().(ed25519.PublicKey))
}

// Two devices holding the same (e, T) and the same contacts, listed in any
// order, make the same door byte for byte; a different T gives a different
// secret, room and door.
func TestDoorByteIdentical(t *testing.T) {
	O := newKey()
	ms := members(70)
	T := Removed{ms[3].ID: 1, ms[5].ID: 2}
	notes := [32]byte{1}
	in := DoorInput{Owner: O, Ring: RingPage, Epoch: 12, Removed: T, Members: ms,
		Version: 40, Expiry: 1_900_000_000, Notice: []byte("stores and reach"), Notes: &notes}
	a, err := BuildDoor(in)
	if err != nil {
		t.Fatal(err)
	}

	shuffled := slices.Clone(ms)
	mrand.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
	in2 := in
	in2.Members = shuffled
	in2.Removed = merge(Removed{}, T) // another device's copy of the same set
	in2.Owner = O                     // another device holding the same secret
	b, err := BuildDoor(in2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Fatal("same (e, T) and contacts gave two doors")
	}

	T2 := merge(T, Removed{ms[9].ID: 1})
	in3 := in
	in3.Removed = T2
	c, _ := BuildDoor(in3)
	if bytes.Equal(a, c) {
		t.Fatal("different T gave the same door")
	}
	if RingSecret(O, RingPage, 12, T.Hash()) == RingSecret(O, RingPage, 12, T2.Hash()) {
		t.Fatal("different T gave the same secret")
	}
	if roomSlot(O, RingPage, 12, T) == roomSlot(O, RingPage, 12, T2) {
		t.Fatal("different T gave the same room")
	}
	// A reader sees a fork: one epoch, two removed-set hashes.
	da, _ := ParseDoor(a, doorSlot(O, RingPage))
	dc, _ := ParseDoor(c, doorSlot(O, RingPage))
	if da.Epoch != dc.Epoch || da.THead == dc.THead {
		t.Fatal("a fork is not visible in the headers")
	}
}

// A door opens for each member and for nobody else: not a contact shut out,
// not a stranger, not a member's pair key from another owner's door.
func TestDoorOpensForMembersOnly(t *testing.T) {
	O := newKey()
	ms := members(130)
	T := Removed{}
	out := map[ContactID]bool{}
	for _, i := range []int{0, 17, 64, 129} {
		shut(T, ms[i].ID)
		out[ms[i].ID] = true
	}
	shut(T, ms[40].ID)
	T.LetBack(ms[40].ID) // let back: in again
	const e = 5
	b, err := BuildDoor(DoorInput{Owner: O, Ring: RingPage, Epoch: e, Removed: T, Members: ms,
		Version: 1, Expiry: 2_000_000_000, Notice: []byte("notice")})
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != DoorSizes[1] {
		t.Fatalf("126 members in a door of %d bytes", len(b))
	}
	d, err := ParseDoor(b, doorSlot(O, RingPage))
	if err != nil {
		t.Fatal(err)
	}
	wantS := RingSecret(O, RingPage, e, T.Hash())
	wantRoom := roomSlot(O, RingPage, e, T)
	for _, m := range ms {
		got, ok := d.Open(m.Pair)
		if out[m.ID] {
			if ok {
				t.Fatalf("a contact shut out opened the door")
			}
			continue
		}
		if !ok || got.S != wantS || got.Room != wantRoom {
			t.Fatalf("a member could not open the door: ok=%v", ok)
		}
		n, err := d.Notice(got.S)
		if err != nil || string(n) != "notice" {
			t.Fatalf("notice: %q %v", n, err)
		}
	}
	for range 200 {
		if _, ok := d.Open(newKey()); ok {
			t.Fatal("a stranger opened the door")
		}
	}
	// Another owner's door, with the same members, is refused at this slot.
	other, _ := BuildDoor(DoorInput{Owner: newKey(), Ring: RingPage, Epoch: e, Members: ms})
	if _, err := ParseDoor(other, doorSlot(O, RingPage)); err == nil {
		t.Fatal("another owner's door passed at this slot")
	}
	if _, err := ParseDoor(b, doorSlot(O, RingCard)); err == nil {
		t.Fatal("the page door passed as the card door")
	}
	if _, err := d.Notice(newKey()); err == nil {
		t.Fatal("a stranger opened the notice")
	}
}

// TestRowKeySealsOnePlaintext: no row key ever seals two plaintexts. Doors
// are built across owners, rings, epochs, removed sets, versions, notices
// and member sets, including the mutual case where the owner and a contact
// each put the same P in their own door; every row key seen is mapped to
// the plaintext it sealed, and none maps to two.
func TestRowKeySealsOnePlaintext(t *testing.T) {
	owners := [][KeySize]byte{newKey(), newKey()}
	ms := members(6)
	shared := ms[0].Pair // the pair key between owners[0] and owners[1]
	sealed := map[[KeySize]byte][]byte{}
	ids := []ContactID{ms[1].ID, ms[2].ID}
	for oi, O := range owners {
		mem := slices.Clone(ms)
		if oi == 1 {
			mem = []Member{{ID: ContactID(fill(0xee)), Pair: shared}, ms[3], ms[4]}
		}
		for _, ring := range []Ring{RingCard, RingPage} {
			for e := uint32(0); e < 4; e++ {
				for ti, T := range []Removed{{}, {ids[0]: 1}, {ids[0]: 2}, {ids[0]: 1, ids[1]: 1}} {
					for v := uint64(0); v < 3; v++ {
						notice := []byte{byte(v), byte(ti)}
						b, err := BuildDoor(DoorInput{Owner: O, Ring: ring, Epoch: e, Removed: T,
							Members: mem[:min(len(mem), 2+int(v))], Version: v, Expiry: uint32(v), Notice: notice})
						if err != nil {
							t.Fatal(err)
						}
						d, err := ParseDoor(b, doorSlot(O, ring))
						if err != nil {
							t.Fatal(err)
						}
						for _, m := range mem {
							k := RowKey(m.Pair, d.Slot, d.Epoch, d.THead, d.MHead, d.Version)
							got, ok := d.Open(m.Pair)
							if !ok {
								continue
							}
							pt := append(got.S[:], got.Room[:]...)
							if prev, seen := sealed[k]; seen && !bytes.Equal(prev, pt) {
								t.Fatalf("row key %x sealed two plaintexts", k[:8])
							}
							sealed[k] = pt
						}
					}
				}
			}
		}
	}
	if len(sealed) < 50 {
		t.Fatalf("only %d row keys exercised", len(sealed))
	}
}

func TestDoorRefusesBadInput(t *testing.T) {
	O := newKey()
	ms := members(3)
	for name, in := range map[string]DoorInput{
		"unknown ring": {Owner: O, Ring: 9, Members: ms},
		"duplicate id": {Owner: O, Ring: RingPage, Members: []Member{ms[0], ms[0]}},
		"shared pair":  {Owner: O, Ring: RingPage, Members: []Member{ms[0], {ID: ms[1].ID, Pair: ms[0].Pair}}},
		"long notice":  {Owner: O, Ring: RingPage, Notice: make([]byte, MaxNotice+1)},
		"too many":     {Owner: O, Ring: RingPage, Members: members(MaxContacts + 1)},
	} {
		if _, err := BuildDoor(in); err == nil {
			t.Errorf("%s: built", name)
		}
	}
	if _, err := BuildDoor(DoorInput{Owner: O, Ring: RingPage, Members: members(MaxContacts), Notice: make([]byte, MaxNotice)}); err != nil {
		t.Fatalf("a full door: %v", err)
	}
}

// A head altered in any byte, cut short or lengthened is refused.
func TestHeadAlteredRefused(t *testing.T) {
	O := newKey()
	ms := members(3)
	T := Removed{}
	door, err := BuildDoor(DoorInput{Owner: O, Ring: RingPage, Epoch: 2, Removed: T, Members: ms, Version: 3, Expiry: 4, Notice: []byte("n")})
	if err != nil {
		t.Fatal(err)
	}
	room, err := BuildRoom(RoomInput{Owner: O, Ring: RingPage, Epoch: 2, Removed: T, Version: 3, Expiry: 4,
		First: Chunk{Items: []Item{{ID: NewID(), At: 1, Text: "hello"}}}})
	if err != nil {
		t.Fatal(err)
	}
	ds, rs := doorSlot(O, RingPage), roomSlot(O, RingPage, 2, T)
	if _, err := ParseDoor(door, ds); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseRoom(room, rs); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		b     []byte
		parse func([]byte) error
	}{
		"door": {door, func(b []byte) error { _, err := ParseDoor(b, ds); return err }},
		"room": {room, func(b []byte) error { _, err := ParseRoom(b, rs); return err }},
	} {
		for i := range c.b {
			for _, bit := range []byte{0x01, 0x80} {
				b := bytes.Clone(c.b)
				b[i] ^= bit
				if c.parse(b) == nil {
					t.Fatalf("%s: byte %d altered and accepted", name, i)
				}
			}
		}
		if c.parse(c.b[:len(c.b)-1]) == nil || c.parse(append(bytes.Clone(c.b), 0)) == nil {
			t.Fatalf("%s: a resized head was accepted", name)
		}
	}
	// A door is not a room and a room is not a door, even on one key.
	if _, err := ParseRoom(door, ds); err == nil {
		t.Fatal("a door passed as a room")
	}
}

func newKeyBytes() []byte { k := newKey(); return k[:] }

// A re-pair replaces a contact's pair key and starts e + 1. A device that has
// the new (e, T) from Notes but the old key from a stale owner slot would
// build a door whose old-key row holds the same S and room as the new door's:
// the contact's unlinked device would read the whole epoch (review N123
// round 2 finding 1). BuildDoor refuses a member whose key is in Replaced.
func TestDoorRefusesReplacedKey(t *testing.T) {
	O := newKey()
	ms := members(5)
	oldP, newP := ms[2].Pair, newKey()
	in := DoorInput{Owner: O, Ring: RingPage, Epoch: 4, Removed: Removed{}, Version: 1, Expiry: 9}

	// The hole the check closes: without it, the stale device's door hands
	// the old key the new epoch's secret and room.
	stale := slices.Clone(ms)
	good := slices.Clone(ms)
	good[2].Pair = newP
	in.Members = stale
	sb, err := BuildDoor(in)
	if err != nil {
		t.Fatal(err)
	}
	in.Members = good
	gb, err := BuildDoor(in)
	if err != nil {
		t.Fatal(err)
	}
	sd, _ := ParseDoor(sb, doorSlot(O, RingPage))
	gd, _ := ParseDoor(gb, doorSlot(O, RingPage))
	se, ok1 := sd.Open(oldP)
	ge, ok2 := gd.Open(newP)
	if !ok1 || !ok2 || se != ge {
		t.Fatal("the stale door should hand the old key the new S and room")
	}

	in.Replaced = [][KeySize]byte{MemberKeyID(newKey()), MemberKeyID(oldP)}
	in.Members = stale
	if _, err := BuildDoor(in); !errors.Is(err, ErrReplacedKey) {
		t.Fatalf("old pair key: got %v, want ErrReplacedKey", err)
	}
	in.Members = good
	b, err := BuildDoor(in)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, gb) {
		t.Fatal("Replaced changed the door's bytes")
	}
	d, _ := ParseDoor(b, doorSlot(O, RingPage))
	if _, ok := d.Open(oldP); ok {
		t.Fatal("the old pair key opens the new door")
	}
	// A shut-out contact has no row, so its old key is harmless.
	in.Members = stale
	in.Removed = Removed{ms[2].ID: 1}
	if _, err := BuildDoor(in); err != nil {
		t.Fatalf("shut-out member with a replaced key: %v", err)
	}
}

// Two contacts, or one person with two accounts, who send one pair key in a
// re-pair get a clear error, not a generic refusal (round 2 finding 6).
func TestDoorRefusesSamePair(t *testing.T) {
	ms := members(3)
	ms[2].Pair = ms[0].Pair
	in := DoorInput{Owner: newKey(), Ring: RingPage, Epoch: 4, Removed: Removed{}, Members: ms, Version: 1, Expiry: 9}
	if _, err := BuildDoor(in); !errors.Is(err, ErrSamePair) {
		t.Fatalf("got %v, want ErrSamePair", err)
	}
	in.Removed = Removed{ms[2].ID: 1} // one of them shut out: one row, fine
	if _, err := BuildDoor(in); err != nil {
		t.Fatal(err)
	}
}
