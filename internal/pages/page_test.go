package pages

import (
	"bytes"
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"testing"
	"time"
)

const pageNow = 1_900_000_000

// pageOpts is how a test builds one ring's page: the owner makes the door,
// room and chunks, and a member fetches them raw.
type pageOpts struct {
	ring             Ring
	epoch            uint32
	doorVer, roomVer uint64
	first            Chunk
	older            []Chunk
	T                Removed
	doorExp, roomExp uint32                      // zero: pageNow + 100
	listed           func([][32]byte) [][32]byte // change the names the room lists
	owner            *[KeySize]byte              // the owner's O; nil for a fresh one
}

func fetchPage(t *testing.T, o pageOpts) (PageInput, [KeySize]byte) {
	t.Helper()
	O := newKey()
	if o.owner != nil {
		O = *o.owner
	}
	if o.doorExp == 0 {
		o.doorExp = pageNow + 100
	}
	if o.roomExp == 0 {
		o.roomExp = pageNow + 100
	}
	ms := members(3)
	tHash := o.T.Hash()
	S := RingSecret(O, o.ring, o.epoch, tHash)
	roomW := RoomSigner(O, o.ring, o.epoch, tHash).Public().(ed25519.PublicKey)
	var names [][32]byte
	objs := map[[32]byte][]byte{}
	for _, c := range o.older {
		obj, name, err := SealChunk(S, roomW, c)
		if err != nil {
			t.Fatal(err)
		}
		names, objs[name] = append(names, name), obj
	}
	if o.listed != nil {
		names = o.listed(names)
	}
	db, err := BuildDoor(DoorInput{Owner: O, Ring: o.ring, Epoch: o.epoch, Removed: o.T, Members: ms, Version: o.doorVer, Expiry: o.doorExp})
	if err != nil {
		t.Fatal(err)
	}
	rb, err := BuildRoom(RoomInput{Owner: O, Ring: o.ring, Epoch: o.epoch, Removed: o.T, Version: o.roomVer, Expiry: o.roomExp, First: o.first, Older: names})
	if err != nil {
		t.Fatal(err)
	}
	d, err := ParseDoor(db, doorSlot(O, o.ring))
	if err != nil {
		t.Fatal(err)
	}
	return PageInput{Ring: o.ring, Door: d, P: ms[0].Pair, Room: rb, Objects: objs, Now: time.Unix(pageNow, 0)}, O
}

func page(t *testing.T, ring Ring, epoch uint32, doorVer, roomVer uint64, first Chunk, older []Chunk) PageInput {
	t.Helper()
	in, _ := fetchPage(t, pageOpts{ring: ring, epoch: epoch, doorVer: doorVer, roomVer: roomVer, first: first, older: older})
	return in
}

func TestAssemblePage(t *testing.T) {
	first := Chunk{Items: someItems(3, 10)}
	first.Items[1].Exp = pageNow - 1 // expired: dropped
	p, err := AssemblePage(page(t, RingPage, 4, 9, 2, first, []Chunk{{Items: someItems(2, 10)}}))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Items) != 4 || p.Items[0].ID != first.Items[0].ID || p.Items[1].ID != first.Items[2].ID {
		t.Fatalf("items: %+v", p.Items)
	}
	if s := p.Seen; s.DoorVersion != 9 || s.Epoch != 4 || s.RoomVersion != 2 || s.THead == ([THashSize]byte{}) {
		t.Fatalf("seen: %+v", p.Seen)
	}
	c := page(t, RingCard, 4, 1, 1, Chunk{Card: &Card{Name: "Zed"}}, nil)
	if p, err := AssemblePage(c); err != nil || p.Card.Name != "Zed" {
		t.Fatalf("card: %v", err)
	}
}

func TestAssemblePageRefusals(t *testing.T) {
	base := func() PageInput { return page(t, RingPage, 4, 9, 2, Chunk{Items: someItems(2, 5)}, nil) }
	expect := func(name string, in PageInput, want error) {
		t.Helper()
		if _, err := AssemblePage(in); !errors.Is(err, want) {
			t.Errorf("%s: got %v, want %v", name, err, want)
		}
	}

	in := base()
	in.Now = time.Unix(pageNow+101, 0)
	expect("expired", in, ErrStale)
	in, _ = fetchPage(t, pageOpts{ring: RingPage, epoch: 4, doorVer: 9, roomVer: 2, first: Chunk{Items: someItems(1, 5)}, roomExp: pageNow - 1})
	expect("room expired", in, ErrStale)

	in = base()
	thead := in.Door.THead
	in.Last = &Seen{DoorVersion: 10, Epoch: 4, THead: thead}
	expect("door version down", in, ErrStale)
	in.Last = &Seen{DoorVersion: 9, Epoch: 5, THead: thead}
	expect("epoch down", in, ErrStale)
	in.Last = &Seen{DoorVersion: 9, Epoch: 4, THead: thead, RoomVersion: 3}
	expect("room version down", in, ErrStale)
	in.Last = &Seen{DoorVersion: 9, Epoch: 3, RoomVersion: 50}
	if _, err := AssemblePage(in); err != nil {
		t.Errorf("new epoch with a lower room version: %v", err)
	}
	in.Last = &Seen{DoorVersion: 9, Epoch: 4, THead: thead, RoomVersion: 2}
	if _, err := AssemblePage(in); err != nil {
		t.Errorf("the same page again: %v", err)
	}

	// Review F3: one epoch, two removed heads is a fork, whichever branch
	// has the higher versions and whichever the reader met first.
	for _, c := range []struct {
		name             string
		doorVer, roomVer uint64
	}{{"branch with lower versions", 3, 1}, {"branch with higher versions", 30, 20}} {
		o := pageOpts{ring: RingPage, epoch: 4, doorVer: c.doorVer, roomVer: c.roomVer, first: Chunk{Items: someItems(1, 5)},
			T: Removed{ContactID(fill(1)): 1}}
		other, _ := fetchPage(t, o)
		other.Last = &Seen{DoorVersion: 9, Epoch: 4, THead: thead, RoomVersion: 2}
		expect(c.name, other, ErrFork)
	}

	// A reader with no row: shut out (not in this door) or another owner's.
	in = base()
	in.P = newKey()
	expect("no row for this key", in, ErrNoRow)

	// A room of another owner than the door's: the row names the door's
	// owner's room slot, so it is not parsed.
	in = base()
	in.Room = page(t, RingPage, 4, 9, 2, Chunk{Items: someItems(2, 5)}, nil).Room
	expect("another owner's room", in, ErrPage)

	// A room of another epoch than the door, validly signed by the room's
	// own key: the owner's slot matches, the epoch field does not.
	in, O := fetchPage(t, pageOpts{ring: RingPage, epoch: 4, doorVer: 9, roomVer: 2, first: Chunk{Items: someItems(1, 5)}})
	rb := bytes.Clone(in.Room)
	binary.BigEndian.PutUint32(rb[32:], 3)
	sig := ed25519.Sign(RoomSigner(O, RingPage, 4, Removed{}.Hash()), sigMsg(labelRoomSig, rb[:len(rb)-ed25519.SignatureSize]))
	copy(rb[len(rb)-ed25519.SignatureSize:], sig)
	in.Room = rb
	expect("room of another epoch", in, ErrPage)

	// A room naming one 500-post chunk many times: 16,000 posts.
	big := Chunk{Items: someItems(MaxPosts, 1)}
	rep31 := func(n [][32]byte) [][32]byte {
		for range 30 {
			n = append(n, n[0])
		}
		return n
	}
	in, _ = fetchPage(t, pageOpts{ring: RingPage, epoch: 4, doorVer: 1, roomVer: 1, first: Chunk{Items: someItems(1, 1)}, older: []Chunk{big}, listed: rep31})
	expect("one chunk named 31 times", in, ErrPage)
	expect("501 posts across chunks", page(t, RingPage, 4, 1, 1, Chunk{Items: someItems(1, 1)}, []Chunk{big}), ErrPage)

	// Two distinct chunks that share an id.
	a := Chunk{Items: someItems(2, 3)}
	expect("one id in two chunks", page(t, RingPage, 4, 1, 1, Chunk{Items: a.Items[:1]}, []Chunk{a}), ErrPage)

	// A chunk the room lists that is missing, or is another object. Review F4.
	in = page(t, RingPage, 4, 1, 1, Chunk{Items: someItems(1, 1)}, []Chunk{{Items: someItems(1, 2)}})
	saved := in.Objects
	in.Objects = map[[32]byte][]byte{}
	expect("a listed chunk not fetched", in, ErrPage)
	other := page(t, RingPage, 4, 1, 1, Chunk{Items: someItems(1, 1)}, []Chunk{{Items: someItems(1, 3)}})
	in.Objects = map[[32]byte][]byte{}
	for n := range saved {
		for _, obj := range other.Objects { // an older chunk that is not the one named
			in.Objects[n] = obj
		}
	}
	expect("an older chunk that is not the one named", in, ErrPage)

	expect("card in the page ring", page(t, RingPage, 4, 1, 1, Chunk{Card: &Card{Name: "x"}}, nil), ErrPage)
	expect("posts in the card ring", page(t, RingCard, 4, 1, 1, Chunk{Items: someItems(1, 1)}, nil), ErrPage)
	expect("card in an older chunk", page(t, RingCard, 4, 1, 1, Chunk{Card: &Card{Name: "x"}}, []Chunk{{Card: &Card{Name: "y"}}}), ErrPage)
}

// Review finding 8: a parsed head keeps its own bytes.
func TestParsedHeadsOwnTheirBytes(t *testing.T) {
	O := newKey()
	ms := members(2)
	T := Removed{}
	db, err := BuildDoor(DoorInput{Owner: O, Ring: RingPage, Epoch: 1, Removed: T, Members: ms, Version: 1, Notice: []byte("n")})
	if err != nil {
		t.Fatal(err)
	}
	d, err := ParseDoor(db, doorSlot(O, RingPage))
	if err != nil {
		t.Fatal(err)
	}
	clear(db)
	e, ok := d.Open(ms[0].Pair)
	if !ok {
		t.Fatal("row lost when the caller's buffer was cleared")
	}
	if n, err := d.Notice(e.S); err != nil || string(n) != "n" {
		t.Fatalf("notice lost: %v", err)
	}
	rb, err := BuildRoom(RoomInput{Owner: O, Ring: RingPage, Epoch: 1, Removed: T, First: Chunk{Items: someItems(1, 3)}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := ParseRoom(rb, e.Room)
	if err != nil {
		t.Fatal(err)
	}
	clear(rb)
	if _, err := r.Open(e.S); err != nil {
		t.Fatalf("room lost when the caller's buffer was cleared: %v", err)
	}
}

// Review N2: three checks of AssemblePage that the cases above reach only
// behind another check. Each case here gets past every other check, so it
// fails if its own is removed.
func TestAssemblePageIsolatedChecks(t *testing.T) {
	// A door past its expiry while its room is still live: only the door's
	// expiry check refuses it.
	t.Run("door expired, room live", func(t *testing.T) {
		in, _ := fetchPage(t, pageOpts{ring: RingPage, epoch: 4, doorVer: 9, roomVer: 2, first: Chunk{Items: someItems(1, 5)},
			doorExp: pageNow - 1, roomExp: pageNow + 100})
		if _, err := AssemblePage(in); !errors.Is(err, ErrStale) {
			t.Fatalf("got %v, want ErrStale", err)
		}
	})

	// One empty chunk listed twice in the card ring: no posts and no card,
	// so neither the id check nor the post count can see it; only the
	// names check does.
	t.Run("empty chunk listed twice", func(t *testing.T) {
		twice := func(n [][32]byte) [][32]byte { return append(n, n[0]) }
		in, _ := fetchPage(t, pageOpts{ring: RingCard, epoch: 4, doorVer: 1, roomVer: 1, first: Chunk{Card: &Card{Name: "Zed"}},
			older: []Chunk{{}}, listed: twice})
		if _, err := AssemblePage(in); !errors.Is(err, ErrPage) {
			t.Fatalf("got %v, want ErrPage", err)
		}
	})

	// A room whose epoch field is not the door's, made with the owner's key
	// so that everything else holds: signed by the room key the row names,
	// sealed under the row's ring secret with the altered header as its
	// associated data. Only the owner can make it; the check is defence in
	// depth against an owner device that writes the wrong field.
	t.Run("room epoch is not the door's", func(t *testing.T) {
		in, O := fetchPage(t, pageOpts{ring: RingPage, epoch: 4, doorVer: 9, roomVer: 2, first: Chunk{Items: someItems(1, 5)}})
		tHash := Removed{}.Hash()
		S := RingSecret(O, RingPage, 4, tHash)
		key := RoomKey(S)
		rb := bytes.Clone(in.Room)
		nonce := rb[roomHeader : roomHeader+NonceSize]
		ct := rb[roomHeader+NonceSize : len(rb)-ed25519.SignatureSize]
		pt, err := aead(key[:]).Open(nil, nonce, ct, rb[:roomHeader])
		if err != nil {
			t.Fatal(err)
		}
		binary.BigEndian.PutUint32(rb[32:], 3)
		out := bytes.Clone(rb[:roomHeader+NonceSize])
		out = aead(key[:]).Seal(out, nonce, pt, out[:roomHeader])
		out = append(out, ed25519.Sign(RoomSigner(O, RingPage, 4, tHash), sigMsg(labelRoomSig, out))...)
		if len(out) != len(in.Room) {
			t.Fatal("size changed")
		}
		in.Room = out
		r, err := ParseRoom(out, roomSlot(O, RingPage, 4, Removed{}))
		if err != nil || r.Epoch != 3 {
			t.Fatalf("the crafted room should parse with epoch 3: %v", err)
		}
		if _, err := r.Open(S); err != nil {
			t.Fatalf("the crafted room should open: %v", err)
		}
		if _, err := AssemblePage(in); !errors.Is(err, ErrPage) {
			t.Fatalf("got %v, want ErrPage", err)
		}
	})
}

// Review N3: a zero clock would turn off every expiry; it is refused.
func TestAssemblePageZeroNow(t *testing.T) {
	in, _ := fetchPage(t, pageOpts{ring: RingPage, epoch: 4, doorVer: 9, roomVer: 2, first: Chunk{Items: someItems(1, 5)},
		doorExp: pageNow - 1, roomExp: pageNow - 1})
	in.Now = time.Time{}
	if _, err := AssemblePage(in); !errors.Is(err, ErrPage) {
		t.Fatalf("zero Now: got %v, want ErrPage", err)
	}
	// An unset int64 of unix seconds, any clock before it (review N123
	// finding 3), a dead clock counting from 1970, and anything before the
	// floor (round 2 finding 2).
	for _, s := range []int64{0, -1, -5, -pageNow, 1, 300, 946684800, MinClock - 1} {
		in.Now = time.Unix(s, 0)
		if _, err := AssemblePage(in); !errors.Is(err, ErrPage) {
			t.Fatalf("Now at unix %d: got %v, want ErrPage", s, err)
		}
	}
	in.Now = time.Unix(0, 999999999) // under a second past 1970
	if _, err := AssemblePage(in); !errors.Is(err, ErrPage) {
		t.Fatalf("Now just past unix 0: got %v, want ErrPage", err)
	}
	// The floor itself is a clock: the page, expired at pageNow - 1, is
	// fresh then and opens.
	in.Now = time.Unix(MinClock, 0)
	if _, err := AssemblePage(in); err != nil {
		t.Fatalf("Now at MinClock: %v", err)
	}
	if time.Unix(MinClock, 0).UTC() != time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) {
		t.Fatal("MinClock is not 2026-01-01 UTC")
	}
	in.Now = time.Unix(pageNow, 0) // the same page with a clock is stale
	if _, err := AssemblePage(in); !errors.Is(err, ErrStale) {
		t.Fatalf("got %v, want ErrStale", err)
	}
}
