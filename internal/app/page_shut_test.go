package app

// Slice 6: shutting a contact out and letting them back (SOCIAL §10, item 6).

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

var shutCtx = context.Background()

// shutOwner is one account on n with count devices in one Notes group, its
// page on stores, every device holding it.
func shutOwner(t *testing.T, n *pg5Net, count int, stores ...*pgSrv) []*pgDevice {
	t.Helper()
	w := newPgWorld(t)
	w.clk, w.stores = n.clk, n.stores
	k, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := k.GetPublic().Raw()
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPublicKey(k.GetPublic())
	if err != nil {
		t.Fatal(err)
	}
	var devs []*pgDevice
	for range count {
		d := w.device()
		d.s.myCredential, d.s.pg.pair.self = raw, id.String()
		devs = append(devs, d)
	}
	for _, h := range stores {
		if err := devs[0].s.PageAddStore(shutCtx, h.path, h.code()); err != nil {
			t.Fatal(err)
		}
	}
	if err := devs[0].s.PageSetCard(shutCtx, "Ana", "me"); err != nil {
		t.Fatal(err)
	}
	for _, d := range devs[1:] {
		devs[0].hand(t, d)
		if err := d.publish(t); err != nil {
			t.Fatal(err)
		}
	}
	return devs
}

// hand puts from's newest record before each of to, without emptying from's
// outbox.
func (from *pgDevice) hand(t *testing.T, to ...*pgDevice) {
	t.Helper()
	r := from.lastRecord(t)
	for _, o := range to {
		if err := o.s.applyPageRecordFrom(from.key, r.clone()); err != nil {
			t.Fatal(err)
		}
	}
}

// shutReader is another account connected to d: its id in d's table, d's in
// its own, and the pair key.
func shutReader(t *testing.T, n *pg5Net, d *pgDevice, name string) (r *pgDevice, rInD, dInR string, P [pages.KeySize]byte) {
	t.Helper()
	r = n.account(n.store())
	if err := r.s.PageSetCard(shutCtx, name, ""); err != nil {
		t.Fatal(err)
	}
	rInD, dInR = pgConnect(t, d, r, pages.ModeLink)
	_, P, ok := d.s.pg.st.contacts[rInD].ContactKey()
	if !ok {
		t.Fatal("no pair key")
	}
	return r, rInD, dInR, P
}

// shutRow is the reader's row in the door a store serves.
func shutRow(t *testing.T, srv *pgSrv, O [pages.KeySize]byte, ring pages.Ring, P [pages.KeySize]byte) (pages.Entry, *pages.Door, bool) {
	t.Helper()
	slot := shutDoorSlot(O, ring)
	d, err := pages.ParseDoor(srv.get(slot, pagestore.HeadName), slot)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := d.Open(P)
	return e, d, ok
}

func shutDoorSlot(O [pages.KeySize]byte, ring pages.Ring) pages.Slot {
	return pages.SlotOf(pages.DoorSigner(O, ring).Public().(ed25519.PublicKey))
}

func shutOf(t *testing.T, d *pgDevice, contact string) *PageShutPerson {
	t.Helper()
	all, err := d.s.PageShutStatus()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range all {
		if p.ID == contact {
			return &p
		}
	}
	return nil
}

func shutCounter(t *testing.T, d *pgDevice, contact string, ring pages.Ring) uint32 {
	t.Helper()
	cid, ok := pageContactID(contact)
	if !ok {
		t.Fatal("not a contact id")
	}
	return d.s.pg.st.self.Rec.ring(ring).removed()[cid]
}

func shutEpochs(d *pgDevice) [2]uint32 {
	return [2]uint32{d.s.pg.st.self.Rec.ring(pages.RingCard).Epoch, d.s.pg.st.self.Rec.ring(pages.RingPage).Epoch}
}

func shutStoreHas(p *PageShutPerson, srv *pgSrv) bool {
	return slices.Contains(p.Stores, PageShutStore{ID: srv.node.String(), Has: true})
}

// shutRec is every write a store took.
type shutRec struct {
	slot pages.Slot
	body []byte
}

func shutRecord(srv *pgSrv) *[]shutRec {
	var got []shutRec
	srv.seen = func(verb string, k ed25519.PublicKey, body []byte) {
		if verb == pagestore.VerbPut {
			got = append(got, shutRec{pages.SlotOf(k), bytes.Clone(body)})
		}
	}
	return &got
}

// TestPageShutOldKeysOpenNothingSealedLater (§10 item 6): after a shut-out,
// everything the removed contact held (its pair key, both rings' secrets and
// room slots) opens none of what the owner writes afterwards, neither from a
// recording of every write nor at the store; a contact who stays opens it.
func TestPageShutOldKeysOpenNothingSealedLater(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a := shutOwner(t, n, 1, s)[0]
	_, gone, _, Pg := shutReader(t, n, a, "Gil")
	q, _, aInQ, Pq := shutReader(t, n, a, "Quin")
	pgPost(t, a, "before")
	O := a.owner()
	old := map[pages.Ring]pages.Entry{}
	for _, ring := range pageRings {
		e, _, ok := shutRow(t, s, O, ring, Pg)
		if !ok {
			t.Fatal("no row before the shut-out")
		}
		old[ring] = e
	}

	rec := shutRecord(s)
	if err := a.s.PageShutOut(shutCtx, gone); err != nil {
		t.Fatal(err)
	}
	// The act publishes by itself: no post or tick is needed for the door.
	for _, ring := range pageRings {
		if _, _, ok := shutRow(t, s, O, ring, Pg); ok {
			t.Fatalf("ring %d: the door at the store still has their row", ring)
		}
	}
	for _, text := range []string{"later one", "later two"} {
		pgPost(t, a, text+" "+string(bytes.Repeat([]byte("x"), 3000))) // past one chunk
	}
	if err := a.s.PageSetCard(shutCtx, "Ana Later", ""); err != nil {
		t.Fatal(err)
	}

	stillOpens := 0
	opensWithOld := func(slot pages.Slot, body []byte) {
		if d, err := pages.ParseDoor(body, slot); err == nil {
			if _, ok := d.Open(Pg); ok {
				t.Fatal("a door written after the shut-out has a row for them")
			}
			if _, ok := d.Open(Pq); ok {
				stillOpens++
			}
			return
		}
		for _, e := range old {
			if r, err := pages.ParseRoom(body, slot); err == nil {
				if _, err := r.Open(e.S); err == nil {
					t.Fatal("a room written after the shut-out opens with an old secret")
				}
				continue
			}
			for _, ring := range pageRings {
				roomPub := pages.RoomSigner(O, ring, a.s.pg.st.self.Rec.ring(ring).Epoch, a.s.pg.st.self.Rec.ring(ring).removed().Hash()).Public().(ed25519.PublicKey)
				if _, err := pages.OpenChunk(e.S, roomPub, body, [32]byte(shutName(body))); err == nil {
					t.Fatal("a chunk written after the shut-out opens with an old secret")
				}
			}
		}
	}
	if len(*rec) == 0 {
		t.Fatal("nothing recorded")
	}
	for _, w := range *rec {
		opensWithOld(w.slot, w.body)
	}
	if stillOpens == 0 {
		t.Fatal("no door recorded opens for the contact who stays")
	}
	// At the store: the doors have no row, and the old rooms are gone.
	for _, ring := range pageRings {
		if _, _, ok := shutRow(t, s, O, ring, Pg); ok {
			t.Fatalf("ring %d: still a row", ring)
		}
		if b := s.get(old[ring].Room, pagestore.HeadName); b != nil {
			t.Fatalf("ring %d: the old room is still served", ring)
		}
		e, _, ok := shutRow(t, s, O, ring, Pq)
		if !ok || e.S == old[ring].S {
			t.Fatalf("ring %d: the contact who stays: row %v, same secret %v", ring, ok, e.S == old[ring].S)
		}
	}
	v, err := pgRead5(t, q, aInQ, pages.RingPage)
	if err != nil || len(v.Items) != 3 {
		t.Fatalf("the contact who stays reads %v: %v", v, err)
	}
}

func shutName(body []byte) []byte {
	b, _ := hex.DecodeString(pagestore.ObjectName(body))
	return b
}

// TestPageShutReadersFollowWithOneRead (§10 item 6): a remaining reader is
// told nothing and asked nothing: its next read is the gets an ordinary read
// makes, the door giving it the new secret.
func TestPageShutReadersFollowWithOneRead(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a := shutOwner(t, n, 1, s)[0]
	_, gone, _, _ := shutReader(t, n, a, "Gil")
	q, _, aInQ, _ := shutReader(t, n, a, "Quin")
	pgPost(t, a, "before")
	read := func() (int, []string) {
		was := s.readGets
		v, err := pgRead5(t, q, aInQ, pages.RingPage)
		if err != nil {
			t.Fatal(err)
		}
		return s.readGets - was, pgItemTexts(v)
	}
	ordinary, _ := read()
	if err := a.s.PageShutOut(shutCtx, gone); err != nil {
		t.Fatal(err)
	}
	pgPost(t, a, "after")
	gets, texts := read()
	if gets != ordinary || !slices.Contains(texts, "after") {
		t.Fatalf("the read after took %d gets, an ordinary one %d: %v", gets, ordinary, texts)
	}
}

// TestPageShutClockEpochWithoutRemoval (§10 item 6): the 30-day epoch runs
// with nobody shut out.
func TestPageShutClockEpochWithoutRemoval(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a := shutOwner(t, n, 1, s)[0]
	_, _, _, P := shutReader(t, n, a, "Quin")
	pgPost(t, a, "kept")
	was := shutEpochs(a)
	n.clk.add(29 * 24 * time.Hour)
	a.s.pageDue(shutCtx)
	if got := shutEpochs(a); got != was {
		t.Fatalf("turned early: %v from %v", got, was)
	}
	n.clk.add(3 * 24 * time.Hour)
	a.s.pageDue(shutCtx)
	got := shutEpochs(a)
	if got[0] != was[0]+1 || got[1] != was[1]+1 {
		t.Fatalf("epochs %v after 32 days, from %v", got, was)
	}
	_, d, ok := shutRow(t, s, a.owner(), pages.RingPage, P)
	if !ok || d.Epoch != got[1] {
		t.Fatalf("door epoch %d, row %v", d.Epoch, ok)
	}
	if st, err := a.s.PageShutStatus(); err != nil || len(st) != 0 {
		t.Fatalf("status with nobody shut out: %v %v", st, err)
	}
}

// TestPageShutRacingDevicesSameDoors (§10 item 6): two devices that hold one
// act publish its epoch to different stores and leave identical doors.
func TestPageShutRacingDevicesSameDoors(t *testing.T) {
	n := newPg5Net(t)
	s1, s2 := n.store(), n.store()
	devs := shutOwner(t, n, 2, s1, s2)
	a, b := devs[0], devs[1]
	_, gone, _, Pg := shutReader(t, n, a, "Gil")
	_, _, _, Pq := shutReader(t, n, a, "Quin")
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	s1.down, s2.down = true, true
	if err := a.s.PageShutOut(shutCtx, gone); err != nil {
		t.Fatal(err)
	}
	a.hand(t, b)
	n.clk.add(25 * time.Hour) // another day: the epoch's day is the record's
	s1.down = false
	a.s.pageDue(shutCtx)
	s1.down, s2.down = true, false
	b.s.pageDue(shutCtx)
	s1.down = false
	O := a.owner()
	for _, ring := range pageRings {
		d1 := s1.get(shutDoorSlot(O, ring), pagestore.HeadName)
		d2 := s2.get(shutDoorSlot(O, ring), pagestore.HeadName)
		if !bytes.Equal(d1, d2) {
			t.Fatalf("ring %d: the two stores hold different doors", ring)
		}
		if _, _, ok := shutRow(t, s2, O, ring, Pg); ok {
			t.Fatalf("ring %d: a row for the one shut out", ring)
		}
		if _, _, ok := shutRow(t, s2, O, ring, Pq); !ok {
			t.Fatalf("ring %d: no row for the one who stays", ring)
		}
	}
}

// TestPageShutForkSeenByReaderAndHealed (§10 item 6): two devices shut out
// different people for one epoch. A reader that meets the other branch keeps
// the page it has; once the records cross, the ring heals at a later epoch
// with the higher counter for each contact, and the reader reads again.
func TestPageShutForkSeenByReaderAndHealed(t *testing.T) {
	n := newPg5Net(t)
	s1, s2 := n.store(), n.store()
	devs := shutOwner(t, n, 2, s1, s2)
	a, b := devs[0], devs[1]
	_, x, _, Px := shutReader(t, n, a, "Xan")
	_, y, _, Py := shutReader(t, n, a, "Yui")
	q, _, aInQ, Pq := shutReader(t, n, a, "Quin")
	pgPost(t, a, "both see this")
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}

	s2.down = true
	if err := a.s.PageShutOut(shutCtx, x); err != nil {
		t.Fatal(err)
	}
	s2.down, s1.down = false, true
	if err := b.s.PageShutOut(shutCtx, y); err != nil {
		t.Fatal(err)
	}
	// The other branch gets a newer door, by one more contact: the hard case,
	// since a reader that took it as the newest would lose sight of the fork.
	n.clk.add(time.Hour)
	pgContact(t, b)
	if err := b.publish(t); err != nil {
		t.Logf("publish with a store down: %v", err)
	}
	s1.down = false
	if shutEpochs(a) != shutEpochs(b) {
		t.Fatalf("not one epoch: %v %v", shutEpochs(a), shutEpochs(b))
	}
	O := a.owner()
	_, d1, _ := shutRow(t, s1, O, pages.RingPage, Pq)
	_, d2, _ := shutRow(t, s2, O, pages.RingPage, Pq)
	if d1.Epoch != d2.Epoch || d1.THead == d2.THead || d2.Version <= d1.Version {
		t.Fatalf("not a fork with the newer door on the other branch: %d/%d %d/%d", d1.Epoch, d1.Version, d2.Epoch, d2.Version)
	}

	pgStick(q, aInQ, s1)
	v, err := pgRead5(t, q, aInQ, pages.RingPage)
	if err != nil {
		t.Fatal(err)
	}
	shown := v.Items
	// The other branch, and it alone: refused as a fork, the page kept.
	s1.down = true
	pgStick(q, aInQ, s2)
	if _, err := pgRead5(t, q, aInQ, pages.RingPage); !errors.Is(err, pages.ErrFork) {
		t.Fatalf("the other branch: %v", err)
	}
	if c := q.s.PageContactCached(aInQ, pages.RingPage); c == nil || len(c.Items) != len(shown) {
		t.Fatalf("the page shown was not kept: %v", c)
	}
	// Both stores: the branch already shown is read past the other.
	s1.down = false
	pgStick(q, aInQ, s2)
	if v, err = pgRead5(t, q, aInQ, pages.RingPage); err != nil || v.Store != s1.node.String() {
		t.Fatalf("reading both: %v %v", v, err)
	}

	a.hand(t, b)
	b.hand(t, a)
	a.hand(t, b)
	a.s.pageDue(shutCtx)
	b.s.pageDue(shutCtx)
	if shutEpochs(a) != shutEpochs(b) || shutEpochs(a)[1] <= d1.Epoch {
		t.Fatalf("healed to %v and %v from %d", shutEpochs(a), shutEpochs(b), d1.Epoch)
	}
	pgPost(t, a, "healed")
	for _, srv := range []*pgSrv{s1, s2} {
		for _, ring := range pageRings {
			_, _, xok := shutRow(t, srv, O, ring, Px)
			_, _, yok := shutRow(t, srv, O, ring, Py)
			_, _, qok := shutRow(t, srv, O, ring, Pq)
			if xok || yok || !qok {
				t.Fatalf("ring %d after the heal: x %v y %v q %v", ring, xok, yok, qok)
			}
		}
		pgStick(q, aInQ, srv)
		v, err := pgRead5(t, q, aInQ, pages.RingPage)
		if err != nil || !slices.Contains(pgItemTexts(v), "healed") {
			t.Fatalf("after the heal: %v %v", v, err)
		}
	}
}

// TestPageShutLetBackReadsFromThatEpoch (§10 item 6): a contact let back has
// a row again from the new epoch, never one in the epochs between, and the
// rooms of those are gone from the store. What is still on the page is read,
// whenever it was posted: the page is one thing.
func TestPageShutLetBackReadsFromThatEpoch(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a := shutOwner(t, n, 1, s)[0]
	g, gone, aInG, P := shutReader(t, n, a, "Gil")
	pgPost(t, a, "before")
	if _, err := pgRead5(t, g, aInG, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	O := a.owner()
	was, _, _ := shutRow(t, s, O, pages.RingPage, P)
	if err := a.s.PageShutOut(shutCtx, gone); err != nil {
		t.Fatal(err)
	}
	rec := shutRecord(s)
	pgPost(t, a, "during")
	between := a.s.pg.st.self.Rec.ring(pages.RingPage)
	bEpoch, bT := between.Epoch, between.removed()
	S := pages.RingSecret(O, pages.RingPage, bEpoch, bT.Hash())
	room := pages.SlotOf(pages.RoomSigner(O, pages.RingPage, bEpoch, bT.Hash()).Public().(ed25519.PublicKey))
	if _, err := pgRead5(t, g, aInG, pages.RingPage); !errors.Is(err, pages.ErrNoRow) {
		t.Fatalf("while shut out: %v", err)
	}
	if err := a.s.PageLetBack(shutCtx, gone); err != nil {
		t.Fatal(err)
	}
	for _, ring := range pageRings {
		if got := shutCounter(t, a, gone, ring); got != 2 {
			t.Fatalf("ring %d counter %d", ring, got)
		}
	}
	now, d, ok := shutRow(t, s, O, pages.RingPage, P)
	if !ok || d.Epoch != bEpoch+1 || now.S == was.S || now.S == S {
		t.Fatalf("row %v at epoch %d (between %d)", ok, d.Epoch, bEpoch)
	}
	// Their keys then and now open nothing of the epoch between.
	for _, w := range *rec {
		if w.slot != room {
			continue
		}
		r, err := pages.ParseRoom(w.body, w.slot)
		if err != nil {
			continue
		}
		for _, secret := range [][pages.KeySize]byte{was.S, now.S} {
			if _, err := r.Open(secret); err == nil {
				t.Fatal("a room of the epoch between opens")
			}
		}
	}
	if s.get(room, pagestore.HeadName) != nil {
		t.Fatal("the room of the epoch between is still served")
	}
	v, err := pgRead5(t, g, aInG, pages.RingPage)
	if err != nil || !slices.Contains(pgItemTexts(v), "before") || !slices.Contains(pgItemTexts(v), "during") {
		t.Fatalf("let back reads %v: %v", v, err)
	}
	if p := shutOf(t, a, gone); p != nil {
		t.Fatalf("a settled let-back is still listed: %+v", p)
	}
}

// TestPageShutStaleDeviceAsksBeforePosting (§10 item 6, §3.6 "The case that
// remains"): a device with no record from a sibling for more than 14 days
// that can verify no door of its own holds a post and an edit until told to
// send them; anything less posts as ever.
func TestPageShutStaleDeviceAsksBeforePosting(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	devs := shutOwner(t, n, 2, s)
	a, b := devs[0], devs[1]
	b.s.pg.say = func(pageSay) {} // the sibling is silent
	old, err := b.s.PagePost(shutCtx, PagePostInput{Text: "old"})
	if err != nil {
		t.Fatal(err)
	}
	n.clk.add(14 * 24 * time.Hour)
	s.down = true
	// Fourteen days is still within what Notes mail covers.
	if _, err := b.s.PagePost(shutCtx, PagePostInput{Text: "day fourteen"}); errors.Is(err, ErrPageUnheard) {
		t.Fatal("held at exactly 14 days")
	}
	n.clk.add(time.Second)
	s.down = false
	// Past it, but the store shows this page's own door.
	if _, err := b.s.PagePost(shutCtx, PagePostInput{Text: "door verified"}); err != nil {
		t.Fatalf("with its own door verified: %v", err)
	}
	s.down = true
	was := b.posts(t)
	if _, err := b.s.PagePost(shutCtx, PagePostInput{Text: "held"}); !errors.Is(err, ErrPageUnheard) {
		t.Fatalf("stale, no door: %v", err)
	}
	if err := b.s.PageEdit(shutCtx, old, "held edit"); !errors.Is(err, ErrPageUnheard) {
		t.Fatalf("stale edit: %v", err)
	}
	if got := b.posts(t); !slices.Equal(got, was) {
		t.Fatalf("a held post was kept: %v", got)
	}
	// Asked, and with a yes: kept, to go out when a store answers.
	if _, err := b.s.PagePost(shutCtx, PagePostInput{Text: "yes", Unheard: true}); errors.Is(err, ErrPageUnheard) {
		t.Fatal("held after the yes")
	}
	if err := b.s.PageEditUnheard(shutCtx, old, "old, edited"); errors.Is(err, ErrPageUnheard) {
		t.Fatal("edit held after the yes")
	}
	if got := b.posts(t); !slices.Contains(got, "yes") || !slices.Contains(got, "old, edited") {
		t.Fatalf("after the yes: %v", got)
	}
	// A door that does not verify is no door: junk, or an expired one.
	s.down = false
	slot := shutDoorSlot(b.owner(), pages.RingCard)
	s.lie = func(sl pages.Slot, name string) []byte { return []byte("not a door") }
	if _, err := b.s.PagePost(shutCtx, PagePostInput{Text: "junk"}); !errors.Is(err, ErrPageUnheard) {
		t.Fatalf("junk doors: %v", err)
	}
	s.lie = nil
	keep := map[pages.Slot][]byte{slot: s.get(slot, pagestore.HeadName)}
	ps := shutDoorSlot(b.owner(), pages.RingPage)
	keep[ps] = s.get(ps, pagestore.HeadName)
	n.clk.add(40 * 24 * time.Hour)
	s.lie = func(sl pages.Slot, name string) []byte { return keep[sl] }
	if _, err := b.s.PagePost(shutCtx, PagePostInput{Text: "expired"}); !errors.Is(err, ErrPageUnheard) {
		t.Fatalf("expired doors: %v", err)
	}
	s.lie = nil
	// A record from a sibling is hearing: no question, store or none.
	s.down = true
	done, err := a.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	a.s.pageTellNotes()
	done()
	a.hand(t, b)
	if _, err := b.s.PagePost(shutCtx, PagePostInput{Text: "heard"}); errors.Is(err, ErrPageUnheard) {
		t.Fatal("held after a sibling's record")
	}
}

// TestPageShutSingleDeviceNeverAsks: with no other device there is nobody to
// have missed.
func TestPageShutSingleDeviceNeverAsks(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a := shutOwner(t, n, 1, s)[0]
	pgPost(t, a, "one")
	n.clk.add(60 * 24 * time.Hour)
	s.down = true
	if _, err := a.s.PagePost(shutCtx, PagePostInput{Text: "two"}); errors.Is(err, ErrPageUnheard) {
		t.Fatal("a single device was asked")
	}
}

// TestPageShutStaleDeviceDoorBehind: a store that shows only a door older
// than this device's own epoch tells it nothing.
func TestPageShutStaleDeviceDoorBehind(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	devs := shutOwner(t, n, 2, s)
	b := devs[1]
	b.s.pg.say = func(pageSay) {}
	_, x, _, _ := shutReader(t, n, b, "Xan")
	pgPost(t, b, "one")
	s.down = true
	if err := b.s.PageShutOut(shutCtx, x); err != nil {
		t.Fatal(err)
	}
	s.down = false
	n.clk.add(15 * 24 * time.Hour)
	// The store still holds the doors from before the act.
	if _, err := b.s.PagePost(shutCtx, PagePostInput{Text: "two"}); !errors.Is(err, ErrPageUnheard) {
		t.Fatalf("with only an older door: %v", err)
	}
}

// TestPageShutCrashBeforePublish (§10 item 6): the device stops after the
// act is written and before anything is sent. Started again, the first tick
// publishes it.
func TestPageShutCrashBeforePublish(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a := shutOwner(t, n, 1, s)[0]
	_, gone, _, P := shutReader(t, n, a, "Gil")
	pgPost(t, a, "before")
	O := a.owner()
	was := shutEpochs(a)
	notes := a.s.pg.notes
	a.s.pg.notes = func(pageRecord) { panic("the device stops here") }
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the act did not reach Notes")
			}
		}()
		_ = a.s.PageShutOut(shutCtx, gone)
	}()
	if _, _, ok := shutRow(t, s, O, pages.RingPage, P); !ok {
		t.Fatal("the store was written before the stop")
	}
	a.s.pg.st, a.s.pg.notes = nil, notes // a new start: only the file
	n.clk.add(time.Minute)
	a.s.pageDue(shutCtx)
	if got := shutEpochs(a); got[0] != was[0]+1 || got[1] != was[1]+1 {
		t.Fatalf("epochs %v from %v", got, was)
	}
	for _, ring := range pageRings {
		if _, _, ok := shutRow(t, s, O, ring, P); ok {
			t.Fatalf("ring %d: still a row after the restart", ring)
		}
	}
	if p := shutOf(t, a, gone); p == nil || !p.Out || !p.Done || p.Name != "" && p.Name != "Gil" {
		t.Fatalf("status %+v", p)
	}
}

// TestPageShutNotSavedNotSent: an act that cannot be written is not made and
// nothing goes out.
func TestPageShutNotSavedNotSent(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a := shutOwner(t, n, 1, s)[0]
	_, gone, _, _ := shutReader(t, n, a, "Gil")
	was := shutEpochs(a)
	told := len(a.outbox)
	rec := shutRecord(s)
	a.s.store.Close()
	if err := a.s.PageShutOut(shutCtx, gone); err == nil {
		t.Fatal("an act that was not saved was reported done")
	}
	if len(*rec) != 0 || len(a.outbox) != told || shutEpochs(a) != was || shutCounter(t, a, gone, pages.RingPage) != 0 {
		t.Fatalf("writes %d, records %d, epochs %v", len(*rec), len(a.outbox)-told, shutEpochs(a))
	}
}

// TestPageShutStoreDownThenBackWithOldDoor (§10 item 6): a store that is
// down during the act keeps the old door. The act is not called done until
// that store serves the new one, and the publish is tried again within the
// hour.
func TestPageShutStoreDownThenBackWithOldDoor(t *testing.T) {
	n := newPg5Net(t)
	s1, s2 := n.store(), n.store()
	a := shutOwner(t, n, 1, s1, s2)[0]
	_, gone, _, P := shutReader(t, n, a, "Gil")
	pgPost(t, a, "before")
	s2.down = true
	if err := a.s.PageShutOut(shutCtx, gone); err != nil {
		t.Fatal(err)
	}
	p := shutOf(t, a, gone)
	if p == nil || !p.Out || p.Done || !shutStoreHas(p, s1) || shutStoreHas(p, s2) || len(p.Stores) != 2 {
		t.Fatalf("with a store down: %+v", p)
	}
	if next := a.s.pg.st.self.NextRefresh; next > n.clk.Now().Add(time.Hour).Unix() {
		t.Fatalf("tried again only in %ds", next-n.clk.Now().Unix())
	}
	s2.down = false
	if _, _, ok := shutRow(t, s2, a.owner(), pages.RingPage, P); !ok {
		t.Fatal("the down store does not hold the old door")
	}
	if p := shutOf(t, a, gone); p.Done {
		t.Fatal("done before the store was reached")
	}
	n.clk.add(time.Hour)
	a.s.pageDue(shutCtx)
	if p := shutOf(t, a, gone); p == nil || !p.Done || !shutStoreHas(p, s2) {
		t.Fatalf("after the retry: %+v", p)
	}
	for _, ring := range pageRings {
		if _, _, ok := shutRow(t, s2, a.owner(), ring, P); ok {
			t.Fatalf("ring %d: the store that came back still has their row", ring)
		}
	}
	// A clock epoch a store has not seen yet takes nothing back.
	s2.down = true
	n.clk.add(31 * 24 * time.Hour)
	a.s.pageDue(shutCtx)
	if p := shutOf(t, a, gone); p == nil || !p.Done {
		t.Fatalf("after a clock epoch with a store down: %+v", p)
	}
}

// TestPageShutStoreServingOldDoorIsNotDone: a store that says yes to the put
// and goes on serving the old door has not taken the act.
func TestPageShutStoreServingOldDoorIsNotDone(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a := shutOwner(t, n, 1, s)[0]
	_, gone, _, _ := shutReader(t, n, a, "Gil")
	pgPost(t, a, "before")
	O := a.owner()
	old := map[pages.Slot][]byte{}
	for _, ring := range pageRings {
		slot := shutDoorSlot(O, ring)
		old[slot] = s.get(slot, pagestore.HeadName)
	}
	s.lie = func(sl pages.Slot, name string) []byte { return old[sl] }
	if err := a.s.PageShutOut(shutCtx, gone); err != nil {
		t.Fatal(err)
	}
	if p := shutOf(t, a, gone); p == nil || p.Done || shutStoreHas(p, s) {
		t.Fatalf("a store serving the old door: %+v", p)
	}
	// It goes back after having served the new one.
	s.lie = nil
	a.s.pageDue(shutCtx)
	n.clk.add(2 * time.Hour)
	a.s.pageDue(shutCtx)
	if p := shutOf(t, a, gone); p == nil || !p.Done {
		t.Fatalf("honest again: %+v", p)
	}
	s.lie = func(sl pages.Slot, name string) []byte { return old[sl] }
	_ = a.publish(t)
	if p := shutOf(t, a, gone); p == nil || p.Done {
		t.Fatalf("gone back to the old door: %+v", p)
	}
}

// TestPageShutDevicesNotHeard (§3.6 rule 3): the device that made the act
// lists the account's other devices until each has sent a record holding it;
// a device that adopts it says so, though its record then equals the
// sender's.
func TestPageShutDevicesNotHeard(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	devs := shutOwner(t, n, 3, s)
	a, b, c := devs[0], devs[1], devs[2]
	_, gone, _, _ := shutReader(t, n, a, "Gil")
	if err := a.s.PageShutOut(shutCtx, gone); err != nil {
		t.Fatal(err)
	}
	waiting := func() []string {
		p := shutOf(t, a, gone)
		if p == nil {
			return nil
		}
		var out []string
		for _, w := range p.Waiting {
			out = append(out, w.ID)
		}
		return out
	}
	if got := waiting(); !slices.Equal(got, []string{b.key, c.key}) {
		t.Fatalf("waiting %v", got)
	}
	b.outbox = nil
	act := a.lastRecord(t)
	if err := b.s.applyPageRecordFrom(a.key, act.clone()); err != nil {
		t.Fatal(err)
	}
	if len(b.outbox) == 0 {
		t.Fatal("the device that adopted the epoch said nothing")
	}
	b.hand(t, a)
	if got := waiting(); !slices.Equal(got, []string{c.key}) {
		t.Fatalf("after b: %v", got)
	}
	// It goes quiet: the record back changes nothing and is not answered.
	a.outbox = nil
	b.hand(t, a)
	if len(a.outbox) != 0 {
		t.Fatal("an equal record was answered")
	}
	// An unlinked device is waited for no longer.
	c.gone = true
	if got := waiting(); len(got) != 0 {
		t.Fatalf("after c was unlinked: %v", got)
	}
	// And b, which adopted it, shows where it has landed without waiting.
	if p := shutOf(t, b, gone); p == nil || !p.Out || len(p.Waiting) != 0 || p.Done {
		t.Fatalf("b before it publishes: %+v", p)
	}
	b.s.pageDue(shutCtx)
	if p := shutOf(t, b, gone); p == nil || !p.Done {
		t.Fatalf("b after it publishes: %+v", p)
	}
}

// TestPageShutLostActWarnsUntilAnswered: this device shuts a contact out
// while another, not having heard, shuts them out and lets them back. The
// higher counter lets them in, and this device says so until answered: by
// acting again, or by letting it stand.
func TestPageShutLostActWarnsUntilAnswered(t *testing.T) {
	for _, again := range []bool{true, false} {
		n := newPg5Net(t)
		s := n.store()
		devs := shutOwner(t, n, 2, s)
		a, b := devs[0], devs[1]
		_, x, _, P := shutReader(t, n, a, "Xan")
		if err := a.publish(t); err != nil {
			t.Fatal(err)
		}
		if err := b.publish(t); err != nil {
			t.Fatal(err)
		}
		s.down = true
		if err := a.s.PageShutOut(shutCtx, x); err != nil {
			t.Fatal(err)
		}
		if err := b.s.PageShutOut(shutCtx, x); err != nil {
			t.Fatal(err)
		}
		if err := b.s.PageLetBack(shutCtx, x); err != nil {
			t.Fatal(err)
		}
		s.down = false
		b.hand(t, a)
		p := shutOf(t, a, x)
		if p == nil || !p.Lost || p.Out || p.Done {
			t.Fatalf("a after the merge: %+v", p)
		}
		a.s.pg.st = nil // the warning is in the file
		if _, err := a.s.PageShutStatus(); err != nil {
			t.Fatal(err)
		}
		a.s.pageDue(shutCtx)
		if p := shutOf(t, a, x); p == nil || !p.Lost {
			t.Fatalf("the warning went by itself: %+v", p)
		}
		if again {
			if err := a.s.PageShutOut(shutCtx, x); err != nil {
				t.Fatal(err)
			}
			if p := shutOf(t, a, x); p == nil || p.Lost || !p.Out || !p.Done {
				t.Fatalf("shut out again: %+v", p)
			}
			if got := shutCounter(t, a, x, pages.RingPage); got != 3 {
				t.Fatalf("counter %d", got)
			}
			if _, _, ok := shutRow(t, s, a.owner(), pages.RingPage, P); ok {
				t.Fatal("still a row")
			}
			continue
		}
		if err := a.s.PageKeepAsItIs(x); err != nil {
			t.Fatal(err)
		}
		if p := shutOf(t, a, x); p != nil {
			t.Fatalf("let stand: %+v", p)
		}
	}
}

// TestPageShutNotReadAndClaimsDropped: the shut-out contact's page is not
// read, its doors are not taken and its claims of stores' keys hold nothing;
// it stays in the list, by name, to be let back.
func TestPageShutNotReadAndClaimsDropped(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a := shutOwner(t, n, 1, s)[0]
	g := n.account(s)
	if err := g.s.PageSetCard(shutCtx, "Gil", ""); err != nil {
		t.Fatal(err)
	}
	gInA, _ := pgConnect(t, a, g, pages.ModeLink)
	pgTakeKey(t, g, s, pgKey(1, 1))
	pgTakeKey(t, a, s, pgKey(2, 2))
	pgPost(t, g, "from gil")
	if err := g.publish(t); err != nil {
		t.Fatal(err)
	}
	if err := a.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	f := feedRefresh(t, a)
	if !slices.Contains(feedTexts(f), "from gil") {
		t.Fatalf("feed %v", feedTexts(f))
	}
	kinds := func() []string {
		ws, err := a.s.PageWarnings()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, w := range ws {
			out = append(out, w.Kind)
		}
		return out
	}
	others := func() int {
		done, err := a.s.pageReady()
		if err != nil {
			t.Fatal(err)
		}
		defer done()
		a.s.pg.st.self.Rec.Keys = nil // the contact's claim alone
		return len(a.s.pageKeyOthers(s.node.String(), a.s.pg.st.stores[s.node.String()].Key))
	}
	if !slices.Contains(kinds(), PageWarnKeyMismatch) || others() == 0 {
		t.Fatalf("before: warnings %v, other keys %d", kinds(), others())
	}
	if err := a.s.PageShutOut(shutCtx, gInA); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(kinds(), PageWarnKeyMismatch) || others() != 0 {
		t.Fatalf("after: warnings %v, other keys %d", kinds(), others())
	}
	gets := s.readGets
	for _, ring := range pageRings {
		if _, err := a.s.PageContactPage(shutCtx, gInA, ring); !errors.Is(err, ErrPageShutOut) {
			t.Fatalf("ring %d: %v", ring, err)
		}
		if a.s.PageContactCached(gInA, ring) != nil {
			t.Fatalf("ring %d: the page is still held", ring)
		}
	}
	slot := shutDoorSlot(g.owner(), pages.RingPage)
	if _, err := a.s.PageContactDoor(gInA, slot, s.get(slot, pagestore.HeadName)); !errors.Is(err, ErrPageShutOut) {
		t.Fatalf("their door: %v", err)
	}
	n.clk.add(time.Hour)
	f = feedRefresh(t, a)
	who := feedPerson(t, f, gInA)
	if !who.Shut || who.Name != "Gil" || who.Why != "" || slices.Contains(feedTexts(f), "from gil") || s.readGets != gets {
		t.Fatalf("feed after: %+v %v, %d gets", who, feedTexts(f), s.readGets-gets)
	}
	if p := shutOf(t, a, gInA); p == nil || p.Name != "Gil" {
		t.Fatalf("status %+v", p)
	}
	if err := a.s.PageLetBack(shutCtx, gInA); err != nil {
		t.Fatal(err)
	}
	if f = feedRefresh(t, a); !slices.Contains(feedTexts(f), "from gil") {
		t.Fatalf("let back: %v", feedTexts(f))
	}
}

// TestPageShutBySiblingDropsWhatIsHeld: a shut-out that arrives by Notes
// takes the contact's page from this device as one made here does.
func TestPageShutBySiblingDropsWhatIsHeld(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	devs := shutOwner(t, n, 2, s)
	a, b := devs[0], devs[1]
	g, gInA, _, _ := shutReader(t, n, a, "Gil")
	pgPost(t, g, "from gil")
	if _, err := pgRead5(t, a, gInA, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	if err := b.s.PageShutOut(shutCtx, gInA); err != nil {
		t.Fatal(err)
	}
	b.hand(t, a)
	if a.s.PageContactCached(gInA, pages.RingPage) != nil {
		t.Fatal("their page is still held")
	}
	if p := shutOf(t, a, gInA); p == nil || !p.Out || p.Lost || len(p.Waiting) != 0 {
		t.Fatalf("status %+v", p)
	}
}

// TestPageShutConnectAgainStaysOut: a shut-out contact who connects again by
// code gets a new pair key and no row.
func TestPageShutConnectAgainStaysOut(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a := shutOwner(t, n, 1, s)[0]
	g, gone, _, was := shutReader(t, n, a, "Gil")
	if err := a.s.PageShutOut(shutCtx, gone); err != nil {
		t.Fatal(err)
	}
	pgConnect(t, a, g, pages.ModeLink)
	_, P, _ := a.s.pg.st.contacts[gone].ContactKey()
	if P == was {
		t.Fatal("no new pair key")
	}
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	for _, ring := range pageRings {
		if _, _, ok := shutRow(t, s, a.owner(), ring, P); ok {
			t.Fatalf("ring %d: a row after connecting again", ring)
		}
	}
	if p := shutOf(t, a, gone); p == nil || !p.Out || p.Name != "Gil" && p.Name != "" {
		t.Fatalf("status %+v", p)
	}
}

// TestPageShutFullSetDisconnects: with no room in the removed set the
// contact is kept out by having no row anywhere, and the person is told.
func TestPageShutFullSetDisconnects(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a := shutOwner(t, n, 1, s)[0]
	g, gone, _, P := shutReader(t, n, a, "Gil")
	done, err := a.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	full := pages.Removed{}
	for i := range pages.MaxRemoved {
		var id pages.ContactID
		id[0], id[1] = byte(i), byte(i>>8)
		full[id] = 2
	}
	for _, ring := range pageRings {
		a.s.pg.st.self.Rec.ring(ring).Removed = full.Encode()
	}
	err = a.s.pageSave()
	done()
	if err != nil {
		t.Fatal(err)
	}
	was := shutEpochs(a)
	if err := a.s.PageShutOut(shutCtx, gone); err != nil {
		t.Fatal(err)
	}
	if got := shutEpochs(a); got[0] != was[0]+1 || got[1] != was[1]+1 {
		t.Fatalf("epochs %v from %v", got, was)
	}
	for _, ring := range pageRings {
		if _, _, ok := shutRow(t, s, a.owner(), ring, P); ok {
			t.Fatalf("ring %d: still a row", ring)
		}
		if !slices.ContainsFunc(a.s.pg.st.self.Rec.ring(ring).replaced(), func(k [pages.KeySize]byte) bool { return k == pages.MemberKeyID(P) }) {
			t.Fatalf("ring %d: their pair key is not refused to a sibling", ring)
		}
	}
	p := shutOf(t, a, gone)
	if p == nil || !p.Full || !p.Out || !p.Done {
		t.Fatalf("status %+v", p)
	}
	if err := a.s.PageLetBack(shutCtx, gone); !errors.Is(err, ErrPageNoContact) {
		t.Fatalf("let back a disconnected contact: %v", err)
	}
	// A new code lets them in, as the screen said it would: they have a row,
	// and nothing says they are shut out.
	pgConnect(t, a, g, pages.ModeLink)
	_, P, _ = a.s.pg.st.contacts[gone].ContactKey()
	if _, _, ok := shutRow(t, s, a.owner(), pages.RingPage, P); !ok {
		t.Fatal("setup: connected again without a row")
	}
	if p := shutOf(t, a, gone); p != nil {
		t.Fatalf("in again, and still said to be out: %+v", p)
	}
}

// TestPageShutNameIsCleaned: the name kept for a contact who is not read is
// the contact's own text, and is shown only as any card's name is.
func TestPageShutNameIsCleaned(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a := shutOwner(t, n, 1, s)[0]
	_, gone, _, _ := shutReader(t, n, a, "Gil")
	a.s.pageKeepName(gone, "a\u202egnp\nb")
	if err := a.s.PageShutOut(shutCtx, gone); err != nil {
		t.Fatal(err)
	}
	want := pageCardLine("a\u202egnp\nb")
	if want == "" || strings.ContainsAny(want, "\u202e\n") {
		t.Fatalf("setup: %q", want)
	}
	if p := shutOf(t, a, gone); p == nil || p.Name != want {
		t.Fatalf("status %+v, want %q", p, want)
	}
	feed, err := a.s.PageFeedCached()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(feed.People, func(p PageFeedPerson) bool { return p.ID == gone && p.Shut && p.Name == want }) {
		t.Fatalf("feed %+v, want %q", feed.People, want)
	}
}

// TestPageShutCarriedIntoTheWinningPage: of two pages made apart, the loser's
// shut-outs come into the winner with its device.
func TestPageShutCarriedIntoTheWinningPage(t *testing.T) {
	w := newPgWorld(t)
	a, b := w.device(), w.device()
	a.gone, b.gone = true, true // neither sees the other while the pages are made
	pgContact(t, a)
	w.clk.add(time.Hour)
	x, _ := pgContact(t, b)
	if err := b.s.PageShutOut(shutCtx, contactKey(x)); err != nil {
		t.Fatal(err)
	}
	a.gone, b.gone = false, false
	if bytes.Equal(a.s.pg.st.self.Rec.O, b.s.pg.st.self.Rec.O) {
		t.Fatal("one page")
	}
	b.outbox = nil
	// a's next record, which says its page is in use (a refresh sends one).
	done, err := a.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	a.s.pageTellNotes()
	done()
	a.hand(t, b)
	if !bytes.Equal(a.s.pg.st.self.Rec.O, b.s.pg.st.self.Rec.O) {
		t.Fatal("b did not take the winning page")
	}
	for _, ring := range pageRings {
		if !b.s.pg.st.self.Rec.ring(ring).removed().Out(x) {
			t.Fatalf("ring %d: the shut-out did not come across", ring)
		}
	}
	b.hand(t, a)
	for _, ring := range pageRings {
		if !a.s.pg.st.self.Rec.ring(ring).removed().Out(x) {
			t.Fatalf("ring %d: the winner did not learn of it", ring)
		}
	}
}

// TestPageShutWhichStoresCount: "done" may skip only a store that cannot be
// serving a door from before the act.
func TestPageShutWhichStoresCount(t *testing.T) {
	d := newPgWorld(t).device()
	now := d.s.pageNow().Unix()
	fresh := &pageAct{At: now}
	old := &pageAct{At: now - (pageDoorDays+1)*86400}
	for i, c := range []struct {
		ps   pageStore
		a    *pageAct
		want bool
	}{
		{pageStore{}, fresh, true},
		{pageStore{Removed: true}, fresh, false},
		{pageStore{Token: true}, fresh, false},
		{pageStore{Token: true, Admitted: true}, fresh, true},
		{pageStore{NeedCode: true}, fresh, true}, // its door is still good
		{pageStore{NeedCode: true}, old, false},  // every older door has expired
		{pageStore{}, old, true},                 // reachable: it must show it
	} {
		if got := d.s.pageCounts(&c.ps, c.a); got != c.want {
			t.Errorf("case %d: %v", i, got)
		}
	}
}

// TestPageShutOffSaysOff: with the switch off nothing of it runs.
func TestPageShutOffSaysOff(t *testing.T) {
	w := newPgWorld(t)
	d := w.device()
	d.s.pg.getenv = func(string) string { return "" }
	_, e1 := d.s.PageShutStatus()
	for i, err := range []error{e1, d.s.PageShutOut(shutCtx, "x"), d.s.PageLetBack(shutCtx, "x"),
		d.s.PageKeepAsItIs("x"), d.s.PageEditUnheard(shutCtx, "x", "y")} {
		if !errors.Is(err, ErrSocialOff) {
			t.Fatalf("call %d with Social off: %v", i+1, err)
		}
	}
	if d.dials != 0 || d.s.pg.st != nil {
		t.Fatal("something ran")
	}
}
