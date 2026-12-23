package pages

import (
	"bytes"
	"math"
	"math/rand/v2"
	"testing"
)

func randomRemoved(r *rand.Rand, ids []ContactID) Removed {
	t := Removed{}
	for _, c := range ids {
		if r.IntN(3) > 0 {
			t[c] = uint32(r.IntN(6))
		}
	}
	return t
}

// Merges are commutative, associative and idempotent, so the order in which
// devices hear of each other does not matter.
func TestRemovedMergeCommutative(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	ids := make([]ContactID, 8)
	for i := range ids {
		ids[i] = ContactID(fill(byte(i + 1)))
	}
	for range 2000 {
		a, b, c := randomRemoved(r, ids), randomRemoved(r, ids), randomRemoved(r, ids)
		if !merge(a, b).Equal(merge(b, a)) {
			t.Fatalf("not commutative: %v %v", a, b)
		}
		if !merge(merge(a, b), c).Equal(merge(a, merge(b, c))) {
			t.Fatalf("not associative: %v %v %v", a, b, c)
		}
		if !merge(a, a).Equal(a) {
			t.Fatalf("not idempotent: %v", a)
		}
		if merge(a, b).Hash() != merge(b, a).Hash() {
			t.Fatal("merged sets hash apart")
		}
		m := merge(a, b)
		for _, id := range ids {
			if m[id] != max(a[id], b[id]) {
				t.Fatalf("merge of %d and %d gave %d", a[id], b[id], m[id])
			}
		}
	}
}

// Shut out on one device, let back on another, shut out again on the first:
// whatever order the copies meet in, the highest counter decides, and odd is
// out.
func TestRemovedHighestCounterWins(t *testing.T) {
	c := ContactID(fill(7))
	a, b := Removed{}, Removed{}

	if !shut(a, c) || a[c] != 1 || !a.Out(c) {
		t.Fatalf("shut out: %d", a[c])
	}
	if shut(a, c) {
		t.Fatal("shut out twice")
	}
	s1 := merge(a, nil)

	b = merge(b, a) // b hears of it
	if !b.LetBack(c) || b[c] != 2 || b.Out(c) {
		t.Fatalf("let back: %d", b[c])
	}
	if b.LetBack(c) {
		t.Fatal("let back twice")
	}
	s2 := merge(b, nil)

	a = merge(a, b) // a hears of it
	if !shut(a, c) || a[c] != 3 {
		t.Fatalf("shut out again: %d", a[c])
	}
	s3 := merge(a, nil)

	states := []Removed{{}, s1, s2, s3}
	perms := [][]int{{0, 1, 2, 3}, {3, 2, 1, 0}, {1, 3, 0, 2}, {2, 0, 3, 1}, {3, 1, 2, 0}, {2, 3, 1, 0}, {1, 2, 3, 0}}
	for _, p := range perms {
		m := Removed{}
		for _, i := range p {
			m = merge(m, states[i])
		}
		if m[c] != 3 || !m.Out(c) {
			t.Fatalf("order %v ended at %d", p, m[c])
		}
	}
	// Without the last act, the let-back wins over the first shut-out in
	// either order: a heal neither bars anyone for good nor brings anyone
	// back.
	if m := merge(s1, s2); m[c] != 2 || m.Out(c) {
		t.Fatalf("let back lost: %d", m[c])
	}
	if m := merge(s2, s1); m[c] != 2 || m.Out(c) {
		t.Fatalf("let back lost: %d", m[c])
	}
}

func TestRemovedCounterDoesNotWrap(t *testing.T) {
	c := ContactID(fill(1))
	x := Removed{c: math.MaxUint32}
	if x.LetBack(c) || x[c] != math.MaxUint32 || !x.Out(c) {
		t.Fatal("the last counter wrapped")
	}
	y := Removed{c: math.MaxUint32 - 1}
	if !shut(y, c) || y[c] != math.MaxUint32 {
		t.Fatal("could not reach the last counter")
	}
}

func TestRemovedEncoding(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	ids := make([]ContactID, 20)
	for i := range ids {
		for j := range ids[i] {
			ids[i][j] = byte(r.Uint32())
		}
	}
	for range 200 {
		x := randomRemoved(r, ids)
		enc := x.Encode()
		got, err := DecodeRemoved(enc)
		if err != nil || !got.Equal(x) || !bytes.Equal(got.Encode(), enc) {
			t.Fatalf("round trip: %v", err)
		}
	}
	good := Removed{ContactID(fill(1)): 1, ContactID(fill(2)): 2}.Encode()
	bad := map[string][]byte{
		"short":     good[:3],
		"truncated": good[:len(good)-1],
		"trailing":  append(bytes.Clone(good), 0),
		"zero":      Removed{}.Encode()[:0],
	}
	unsorted := bytes.Clone(good)
	copy(unsorted[4:], good[40:76])
	copy(unsorted[40:], good[4:40])
	bad["unsorted"] = unsorted
	zero := bytes.Clone(good)
	copy(zero[36:40], []byte{0, 0, 0, 0})
	bad["zero counter"] = zero
	dup := bytes.Clone(good)
	copy(dup[40:72], dup[4:36])
	bad["duplicate"] = dup
	for name, b := range bad {
		if _, err := DecodeRemoved(b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func FuzzDecodeRemoved(f *testing.F) {
	f.Add(Removed{ContactID(fill(1)): 1, ContactID(fill(2)): 2}.Encode())
	f.Add([]byte{0, 0, 0, 0})
	f.Fuzz(func(t *testing.T, b []byte) {
		x, err := DecodeRemoved(b)
		if err != nil {
			return
		}
		if !bytes.Equal(x.Encode(), b) {
			t.Fatal("a removed set has two encodings")
		}
	})
}

// merge and shut are Merge and ShutOut for sets far below the cap.
func merge(a, b Removed) Removed {
	m, err := Merge(a, b)
	if err != nil {
		panic(err)
	}
	return m
}

func shut(t Removed, c ContactID) bool {
	ok, err := t.ShutOut(c)
	if err != nil {
		panic(err)
	}
	return ok
}

func fullSet(base byte) Removed {
	t := Removed{}
	for i := range MaxRemoved {
		var c ContactID
		c[0], c[1], c[2] = base, byte(i>>8), byte(i)
		t[c] = 1
	}
	return t
}

// Review finding 4: a set is capped where it grows, so no device ever makes
// a set its other devices cannot decode.
func TestRemovedCapOnWrite(t *testing.T) {
	full := fullSet(1)
	if _, err := DecodeRemoved(full.Encode()); err != nil {
		t.Fatalf("a set at the cap does not decode: %v", err)
	}
	newcomer := ContactID(fill(0xff))
	if ok, err := full.ShutOut(newcomer); ok || err != ErrRemovedFull || full[newcomer] != 0 {
		t.Fatalf("shut-out past the cap: %v %v", ok, err)
	}
	// Contacts already in the set can still move: no new entry.
	var old ContactID
	old[0] = 1
	if !full.LetBack(old) {
		t.Fatal("let back at the cap")
	}
	if ok, err := full.ShutOut(old); !ok || err != nil {
		t.Fatalf("shut out again at the cap: %v %v", ok, err)
	}
	if _, err := Merge(full, fullSet(2)); err != ErrRemovedFull {
		t.Fatalf("merge of two full sets: %v", err)
	}
	m, err := Merge(full, full)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeRemoved(m.Encode()); err != nil {
		t.Fatalf("a merge result does not decode: %v", err)
	}
}
