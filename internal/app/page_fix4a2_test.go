package app

// Fix round 4a: the review's probes, second file (see page_fix4a_test.go).

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

// H2c. §3.8: after a re-pair no door opens with the old pair key, and the
// new key opens the next one. The contact's revision is a wall clock too:
// a contact made on a device whose clock is ten minutes fast, re-paired a
// minute later on the other device, gets a revision below the one in the
// owner slot. The sync before the re-pair's own publish puts the old key
// back in the table; with the old key's id in the record's replaced list
// every door is then ErrReplacedKey, on every device, for good.
func TestPageFixRepairLosesToFastClock(t *testing.T) {
	w, srv, a, b := pgPair(t)
	b.s.pg.now = func() time.Time { return w.clk.Now().Add(10 * time.Minute) }
	id, P1 := pgContact(t, b)
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	if err := a.publish(t); err != nil { // a learns the contact
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "before the re-pair"}); err != nil {
		t.Fatal(err)
	}
	O := a.owner()
	if _, _, err := pgRead(t, srv, O, pages.RingPage, P1, w.clk.Now()); err != nil {
		t.Fatalf("setup: %v", err)
	}
	w.clk.add(time.Minute)
	var P2 [pages.KeySize]byte
	rand.Read(P2[:])
	done, _ := a.s.pageReady()
	err := a.s.pageRepair(ctx, id, P2)
	done()
	if err != nil {
		t.Errorf("pageRepair: %v (ErrReplacedKey: %v)", err, errors.Is(err, pages.ErrReplacedKey))
	}
	a.tell(t, b)
	w.clk.add(time.Minute)
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "after the re-pair"}); err != nil {
		t.Errorf("a post after the re-pair: %v (ErrReplacedKey: %v)", err, errors.Is(err, pages.ErrReplacedKey))
	}
	_ = b.publish(t)
	if c := a.s.pg.st.contacts[contactKey(id)]; true {
		if _, p, _ := c.ContactKey(); p != P2 {
			t.Errorf("the contact table of the device that took the re-pair holds the old pair key again")
		}
	}
	if pg, _, err := pgRead(t, srv, O, pages.RingPage, P2, w.clk.Now()); err != nil {
		t.Errorf("the new pair key opens nothing: %v", err)
	} else if !slices.Contains(pgTexts(pg), "after the re-pair") {
		t.Errorf("the new pair key reads %v", pgTexts(pg))
	}
	if pg, _, err := pgRead(t, srv, O, pages.RingPage, P1, w.clk.Now()); err == nil {
		t.Errorf("the replaced pair key still opens the door and reads %v", pgTexts(pg))
	}
}

// M (which page lives). As built, item 4: of two pages made apart the
// earlier-born wins, whole. "Born" is the making device's wall clock, and a
// device makes a page whenever it has no record (Notes is live gossip: a
// device linked yesterday has none until a sibling next speaks). A device
// with a clock behind the real page's birth (a dead clock battery, a wrong
// date) that posts once replaces O on every device that hears it: the
// page every contact follows is no longer written, and no device keeps
// the old O to go back to.
func TestPageFixBackwardClockReplacesThePage(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	_, P := pgContact(t, a)
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "a year of posts"}); err != nil {
		t.Fatal(err)
	}
	O1 := a.owner()
	a.mu.Lock()
	a.outbox = nil // b was not there to hear
	a.mu.Unlock()

	w.clk.add(48 * time.Hour)
	b := w.device() // linked later; has heard no record
	b.s.pg.now = func() time.Time { return time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC) }
	_, _ = b.s.PagePost(ctx, PagePostInput{Text: "first post from the new device"}) // no store yet: kept, record told
	b.tell(t, a)

	if a.owner() != O1 {
		t.Errorf("the account's page was replaced by one made two days later on a device with a wrong clock")
	}
	w.clk.add(time.Minute)
	_, _ = a.s.PagePost(ctx, PagePostInput{Text: "for my contacts"})
	pg, _, err := pgRead(t, srv, O1, pages.RingPage, P, w.clk.Now())
	if err != nil {
		t.Errorf("a contact of the page: %v", err)
	} else if !slices.Contains(pgTexts(pg), "for my contacts") {
		t.Errorf("a contact of the page no longer gets its owner's posts: it reads %v", pgTexts(pg))
	}
}

// L (churn). As built, item 12: a head is put again when it is missing,
// changed, or a week old. `due` also puts it again whenever the version on
// the store is not the one this device last put, that is, whenever the
// other device wrote, even the same content. Two devices therefore rewrite
// every head of the page at each other's every publish, for ever: the
// store sees a page with two writers, and every reader's doors change
// version with nothing new behind them.
func TestPageFixTwoDevicesRewriteHeads(t *testing.T) {
	w, srv, a, b := pgPair(t)
	pgContact(t, a)
	for i := 0; i < 3; i++ { // settle
		if err := a.publish(t); err != nil {
			t.Fatal(err)
		}
		if err := b.publish(t); err != nil {
			t.Fatal(err)
		}
	}
	heads := 0
	srv.seen = func(verb string, _ ed25519.PublicKey, body []byte) {
		if verb == pagestore.VerbPut && isHead(body) {
			heads++
		}
	}
	for i := 0; i < 2; i++ {
		w.clk.add(time.Minute)
		if err := a.publish(t); err != nil {
			t.Fatal(err)
		}
		if err := b.publish(t); err != nil {
			t.Fatal(err)
		}
	}
	if heads > 0 {
		t.Errorf("with nothing changed on either device, four publishes put %d heads", heads)
	}
}

// Test gap, not a finding: this one PASSES on 95366fcf. TestPagePictures
// posts a 3000x2000 photo, which the scaler re-encodes, so its "no metadata
// reached the store" holds with cleanImage taken out (mutant `no-clean`
// survives the slice's tests). A photo small enough to go out without
// scaling is where only the cleaner stands between the EXIF block and the
// store.
func TestPageFixSmallPictureLosesMetadata(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	_, P := pgContact(t, a)
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	raw := pgJPEG(t, 320, 200)
	if !bytes.Contains(raw, []byte("GPS-WHERE")) {
		t.Fatal("setup: the photo has no metadata")
	}
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "small", Pictures: [][]byte{raw}}); err != nil {
		t.Fatal(err)
	}
	pg, _, err := pgRead(t, srv, a.owner(), pages.RingPage, P, w.clk.Now())
	if err != nil || len(pg.Items) != 1 || len(pg.Items[0].Media) != 1 {
		t.Fatalf("read: %v", err)
	}
	bslot := pages.SlotOf(pages.BlobSigner(a.owner()).Public().(ed25519.PublicKey))
	m := pg.Items[0].Media[0]
	for _, mm := range []*pages.Media{&m, m.Pv} {
		if mm == nil {
			continue
		}
		pic, err := pages.OpenPicture(srv.get(bslot, mm.Blob), *mm)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(pic, []byte("GPS-WHERE")) || bytes.Contains(pic, []byte("Exif")) {
			t.Errorf("a small photo's metadata reached the store")
		}
	}
	if blob, ok, _ := a.s.store.PageBlobGet(m.Blob); ok {
		if pic, err := pages.OpenPicture(blob, m); err == nil && bytes.Contains(pic, []byte("GPS-WHERE")) {
			t.Errorf("a small photo's metadata is kept on the device")
		}
	}
}

// TestPageFixRecordLaneClassified (L9): chanaccess_lanes_test.go lists
// every guild-meta type receiveGuildMeta handles; "page_record" is the
// account's own devices' (TestEveryMetaTypeIsClassified).
func TestPageFixRecordLaneClassified(t *testing.T) {
	if c, ok := metaLanes["page_record"]; !ok || c != laneOwn {
		t.Errorf(`metaLanes["page_record"] = %q, %v: want %q`, c, ok, laneOwn)
	}
}
