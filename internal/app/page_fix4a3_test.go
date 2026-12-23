package app

// Fix round 4a: tests for the mutants the review found surviving
// (fork-heal, born, room-expiry-mark, door-expiry-start, owner-rev-merge,
// contact-rev) and for the ask of M3.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

// pfxEnsure makes d's page, as the first call of the owner does.
func pfxEnsure(t *testing.T, d *pgDevice) error {
	t.Helper()
	done, err := d.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	return d.s.pageEnsure()
}

// TestPageForkHealsAtNextEpoch: two devices that shut a different contact
// out at one epoch (the fork of §3.6) both heal at e+1 with both out, so a
// door of the old epoch with either set is never written again.
func TestPageForkHealsAtNextEpoch(t *testing.T) {
	w := newPgWorld(t)
	a := w.device()
	if err := pfxEnsure(t, a); err != nil {
		t.Fatal(err)
	}
	var x, y pages.ContactID
	rand.Read(x[:])
	rand.Read(y[:])
	sib := a.s.pg.st.self.Rec.clone()
	rr := a.s.pg.st.self.Rec.ring(pages.RingPage)
	e := rr.Epoch + 1
	T := rr.removed()
	if ok, err := T.ShutOut(x); !ok || err != nil {
		t.Fatal(ok, err)
	}
	rr.Removed, rr.Epoch = T.Encode(), e
	sr := sib.ring(pages.RingPage)
	T2 := sr.removed()
	if ok, err := T2.ShutOut(y); !ok || err != nil {
		t.Fatal(ok, err)
	}
	sr.Removed, sr.Epoch = T2.Encode(), e
	if err := a.s.applyPageRecord(sib); err != nil {
		t.Fatal(err)
	}
	got := a.s.pg.st.self.Rec.ring(pages.RingPage)
	if got.Epoch != e+1 {
		t.Errorf("a fork at epoch %d healed at %d, want %d", e, got.Epoch, e+1)
	}
	if !got.removed().Out(x) || !got.removed().Out(y) {
		t.Error("the healed set lacks one side's removal")
	}
}

// TestPageRecordWinner: of two pages made apart, a used one wins; between
// two unused ones the earlier birth; the loser's record is kept in a row
// that a reload still has.
func TestPageRecordWinner(t *testing.T) {
	w := newPgWorld(t)
	a := w.device()
	if err := pfxEnsure(t, a); err != nil {
		t.Fatal(err)
	}
	mine := a.s.pg.st.self.Rec.clone()
	if mine.Used {
		t.Fatal("setup: a page with no store or contact is used")
	}
	other := func(born int64, used bool) pageRecord {
		r := mine.clone()
		rand.Read(r.O)
		r.Born, r.Used = born, used
		return r
	}
	later := other(mine.Born+1000, false)
	if err := a.s.applyPageRecord(later); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.s.pg.st.self.Rec.O, mine.O) {
		t.Fatal("an unused page born later won over the earlier one")
	}
	earlier := other(mine.Born-1000, false)
	if err := a.s.applyPageRecord(earlier); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.s.pg.st.self.Rec.O, earlier.O) {
		t.Fatal("an unused page born earlier did not win")
	}
	used := other(mine.Born+5000, true)
	if err := a.s.applyPageRecord(used); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.s.pg.st.self.Rec.O, used.O) {
		t.Fatal("a used page born later lost to an unused one")
	}
	if !pageRecordWins(used, earlier) || pageRecordWins(earlier, used) {
		t.Fatal("pageRecordWins: used does not beat unused")
	}
	a.s.pg.st = nil // reload from the file
	done, err := a.s.pageView()
	if err != nil {
		t.Fatal(err)
	}
	lost := a.s.pg.st.lost
	done()
	for _, r := range []pageRecord{mine, earlier} {
		if lost[hex.EncodeToString(r.O)] == nil {
			t.Errorf("the losing record %x is not kept", r.O[:4])
		}
	}
}

// TestPageHeadsExpiry: a room's expiry is on a five-minute mark (the
// store's grid), and a door's is the epoch's start plus pageDoorDays, not
// the time of the write, so two devices of one epoch sign one expiry.
func TestPageHeadsExpiry(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	w.clk.add(7*time.Hour + 13*time.Minute + 7*time.Second)
	if err := a.s.PageAddStore(context.Background(), srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	_, P := pgContact(t, a)
	if _, err := a.s.PagePost(context.Background(), PagePostInput{Text: "x"}); err != nil {
		t.Fatal(err)
	}
	O := a.owner()
	_, d, err := pgRead(t, srv, O, pages.RingPage, P, w.clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	start := a.s.pg.st.self.Rec.ring(pages.RingPage).Start
	if int64(d.Expiry) != start+pageDoorDays*86400 {
		t.Errorf("door expiry %d, want start %d + %d days", d.Expiry, start, pageDoorDays)
	}
	e, ok := d.Open(P)
	if !ok {
		t.Fatal("the contact has no row")
	}
	r, err := pages.ParseRoom(srv.get(e.Room, pagestore.HeadName), e.Room)
	if err != nil {
		t.Fatal(err)
	}
	if r.Expiry%pagestore.ExpiryMark != 0 {
		t.Errorf("room expiry %d is not on a five-minute mark", r.Expiry)
	}
}

// pfxTie sets both devices' clocks to one value ahead of the wall clock, so
// their next revisions are equal.
func pfxTie(t *testing.T, ds ...*pgDevice) int64 {
	t.Helper()
	c := ds[0].s.pageNow().UnixMilli() + 600_000
	for _, d := range ds {
		done, err := d.s.pageReady()
		if err != nil {
			t.Fatal(err)
		}
		d.s.pg.st.self.Clock = c
		done()
	}
	return c + 1
}

// TestPageEqualRevisionPostTie: two devices edit one post at the same
// revision; every device ends with the one of the higher content hash,
// whichever publishes first.
func TestPageEqualRevisionPostTie(t *testing.T) {
	_, _, a, b := pgPair(t)
	ctx := context.Background()
	id, err := a.s.PagePost(ctx, PagePostInput{Text: "first"})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	if got := b.posts(t); len(got) != 1 {
		t.Fatalf("setup: b holds %v", got)
	}
	rev := pfxTie(t, a, b)
	// a publishes first: its text is the lower hash, so a merge that takes
	// the later arrival at a tie ends on the wrong one.
	base := a.s.pg.st.posts[id].Item
	texts := []string{"red", "blue"}
	it0, it1 := base, base
	it0.Text, it1.Text = texts[0], texts[1]
	if bytes.Compare(pageItemHash(it0), pageItemHash(it1)) > 0 {
		texts[0], texts[1] = texts[1], texts[0]
	}
	if err := a.s.PageEdit(ctx, id, texts[0]); err != nil {
		t.Fatal(err)
	}
	if err := b.s.PageEdit(ctx, id, texts[1]); err != nil {
		t.Fatal(err)
	}
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*pgDevice{a, b} {
		p := d.s.pg.st.posts[id]
		if p.Rev != rev {
			t.Fatalf("setup: revision %d, want %d", p.Rev, rev)
		}
		if p.Item.Text != texts[1] {
			t.Errorf("a device ends with %q, want %q (higher hash)", p.Item.Text, texts[1])
		}
	}
}

// TestPageEqualRevisionContactTie: the same for a contact.
func TestPageEqualRevisionContactTie(t *testing.T) {
	_, _, a, b := pgPair(t)
	var id pages.ContactID
	var P [pages.KeySize]byte
	rand.Read(id[:])
	rand.Read(P[:])
	rev := pfxTie(t, a, b)
	mk := func(met bool) pages.OwnerContact {
		return pages.OwnerContact{ID: contactKey(id), Pair: base64.RawURLEncoding.EncodeToString(P[:]), Rev: rev, Met: met}
	}
	j0, _ := json.Marshal(mk(true))
	j1, _ := json.Marshal(mk(false))
	lo, hi := true, false
	if bytes.Compare(j0, j1) > 0 {
		lo, hi = false, true
	}
	add := func(d *pgDevice, met bool) {
		done, err := d.s.pageReady()
		if err != nil {
			t.Fatal(err)
		}
		defer done()
		if err := d.s.pageAddContact(id, P, met); err != nil {
			t.Fatal(err)
		}
	}
	add(a, lo)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	add(b, hi)
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*pgDevice{a, b} {
		c := d.s.pg.st.contacts[contactKey(id)]
		if c.Rev != rev {
			t.Fatalf("setup: revision %d, want %d", c.Rev, rev)
		}
		if c.Met != hi {
			t.Errorf("a device ends with met=%v, want %v", c.Met, hi)
		}
	}
}

// TestPageAskBeforeMaking (M3; fix round 4a r2, N4): a device with no
// record asks its siblings; it takes the record one has. Siblings that stay
// silent hold it back for the wait only: then it makes a page of its own.
func TestPageAskBeforeMaking(t *testing.T) {
	w := newPgWorld(t)
	a, _ := w.device(), w.device()
	if err := pfxEnsure(t, a); err != nil { // b answers it has none
		t.Fatal(err)
	}
	c := w.device()
	if err := pfxEnsure(t, c); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(c.s.pg.st.self.Rec.O, a.s.pg.st.self.Rec.O) {
		t.Fatal("a new device made a page of its own though a sibling has one")
	}
	d := w.device()
	d.s.pg.say = func(pageSay) {} // nobody hears it
	d.s.pg.askWait = 300 * time.Millisecond
	start := time.Now()
	if err := pfxEnsure(t, d); err != nil {
		t.Fatalf("with silent siblings, after the wait: %v", err)
	}
	if took := time.Since(start); took < d.s.pg.askWait {
		t.Fatalf("a page was made after %v, before the wait of %v ended", took, d.s.pg.askWait)
	}
	if d.s.pg.st.self == nil || bytes.Equal(d.s.pg.st.self.Rec.O, a.s.pg.st.self.Rec.O) {
		t.Fatal("no page of its own after the wait")
	}
}

// TestPageDoorVersionAboveOtherStores (4a item 6, mutant door-floor): a
// door put on a store that holds none goes above the highest version this
// device put for that ring anywhere, so a reader who saw one store's door
// is not shown a lower one on another.
func TestPageDoorVersionAboveOtherStores(t *testing.T) {
	w := newPgWorld(t)
	s1, s2 := w.store(), w.store()
	a := w.device()
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, s1.path, s1.code()); err != nil {
		t.Fatal(err)
	}
	var P [pages.KeySize]byte
	for range 3 { // each new member puts the door again
		_, P = pgContact(t, a)
		w.clk.add(time.Minute)
		if err := a.publish(t); err != nil {
			t.Fatal(err)
		}
	}
	O := a.owner()
	_, d1, err := pgRead(t, s1, O, pages.RingPage, P, w.clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.s.PageAddStore(ctx, s2.path, s2.code()); err != nil {
		t.Fatal(err)
	}
	_, d2, err := pgRead(t, s2, O, pages.RingPage, P, w.clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	if d1.Version < 3 || d2.Version <= d1.Version {
		t.Errorf("door version %d on the new store, %d on the first", d2.Version, d1.Version)
	}
}
