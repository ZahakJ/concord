package app

// Social slice 4a, fix round 2 (FIXCHECK-4a-fable, N1-N8, and the fix
// check's surviving mutants). In process, no listener, no network, no
// Social switch in the process env: page_test.go's world.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

func r2Texts(t *testing.T, w *pgWorld, srv *pgSrv, O, P [pages.KeySize]byte) []string {
	t.Helper()
	pg, _, err := pgRead(t, srv, O, pages.RingPage, P, w.clk.Now())
	if err != nil {
		return []string{"<reader: " + err.Error() + ">"}
	}
	return pgTexts(pg)
}

func r2PostID(t *testing.T, d *pgDevice, text string) string {
	t.Helper()
	for id, p := range d.s.pg.st.posts {
		if p.Item.Text == text {
			return id
		}
	}
	t.Fatalf("no post %q", text)
	return ""
}

func r2Stores(t *testing.T, d *pgDevice) []PageStoreView {
	t.Helper()
	v, err := d.s.PageStores()
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func r2DoorVersion(t *testing.T, srv *pgSrv, O [pages.KeySize]byte, ring pages.Ring) uint64 {
	t.Helper()
	dw := pages.DoorSigner(O, ring)
	sl := pages.SlotOf(dw.Public().(ed25519.PublicKey))
	d, err := pages.ParseDoor(srv.get(sl, pagestore.HeadName), sl)
	if err != nil {
		t.Fatal(err)
	}
	return d.Version
}

func r2OwnerVersion(t *testing.T, srv *pgSrv, O [pages.KeySize]byte) uint64 {
	t.Helper()
	o, err := pages.ParseOwner(srv.get(pages.OwnerSlot(O), pagestore.HeadName), pages.OwnerSlot(O))
	if err != nil {
		t.Fatal(err)
	}
	return o.Version
}

// TestPageR2TwoStoresVersionsDiffer (N1): on a page with two stores whose
// door versions differ, each store's head goes at that store's stored
// version plus one, so a new contact, a post and an erase reach both, at
// once and on every later publish.
func TestPageR2TwoStoresVersionsDiffer(t *testing.T) {
	w := newPgWorld(t)
	s1, s2 := w.store(), w.store()
	a := w.device()
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, s1.path, s1.code()); err != nil {
		t.Fatal(err)
	}
	_, P1 := pgContact(t, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if err := a.s.PageAddStore(ctx, s2.path, s2.code()); err != nil {
		t.Fatal(err)
	}
	O := a.owner()
	if v1, v2 := r2DoorVersion(t, s1, O, pages.RingPage), r2DoorVersion(t, s2, O, pages.RingPage); v1 == v2 {
		t.Fatalf("setup: both stores hold the door at version %d", v1)
	}
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "one"}); err != nil {
		t.Fatal(err)
	}
	w.clk.add(time.Minute)
	_, P2 := pgContact(t, a)
	if err := a.publish(t); err != nil {
		t.Fatalf("publish after a new contact, two stores: %v", err)
	}
	for i, srv := range []*pgSrv{s1, s2} {
		if _, _, err := pgRead(t, srv, O, pages.RingPage, P2, w.clk.Now()); err != nil {
			t.Errorf("store %d: the new contact cannot open the door: %v", i+1, err)
		}
	}
	w.clk.add(time.Minute)
	id, err := a.s.PagePost(ctx, PagePostInput{Text: "two"})
	if err != nil {
		t.Fatalf("a post after the door change: %v", err)
	}
	for i, srv := range []*pgSrv{s1, s2} {
		if got := r2Texts(t, w, srv, O, P1); !slices.Equal(got, []string{"one", "two"}) {
			t.Errorf("store %d after the post: %v", i+1, got)
		}
	}
	w.clk.add(time.Minute)
	if err := a.s.PageErase(ctx, id); err != nil {
		t.Fatalf("an erase after the door change: %v", err)
	}
	w.clk.add(time.Minute)
	if err := a.s.PageErase(ctx, r2PostID(t, a, "one")); err != nil {
		t.Fatalf("erase of the first post: %v", err)
	}
	for i, srv := range []*pgSrv{s1, s2} {
		if got := r2Texts(t, w, srv, O, P1); len(got) != 0 {
			t.Errorf("store %d still serves erased posts: %v", i+1, got)
		}
	}
	for _, v := range r2Stores(t, a) {
		if v.Rollback {
			t.Errorf("store %s flagged as rolled back on an honest page", v.ID)
		}
	}
}

// TestPageR2RestoredStoreHeals (N1): a store restored from a backup shows
// heads below what this device put there. The store is flagged, and the
// next publish writes every head at the store's own version plus one and
// puts every object again: the store serves the page as it is, pictures
// included, and the picture of a post erased after the backup goes.
func TestPageR2RestoredStoreHeals(t *testing.T) {
	w := newPgWorld(t)
	srv := &pgSrv{t: t, clk: w.clk, node: newPgID(t)}
	srv.path = "/p2p/" + newPgID(t).String() + "/p2p-circuit/p2p/" + srv.node.String()
	dir := t.TempDir()
	open := func(d string) {
		st, err := pagestore.Open(pagestore.Config{Dir: d, MaxDisk: 64 * pagestore.AllocBytes, DailyBytes: 30e9, Now: w.clk.Now, Getenv: pgOn}, []byte(srv.node))
		if err != nil {
			t.Fatal(err)
		}
		srv.st = st
	}
	open(dir)
	t.Cleanup(func() { srv.st.Close() })
	w.stores[srv.path] = srv
	a := w.device()
	_, P := pgContact(t, a)
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "in the backup", Pictures: [][]byte{pgJPEG(t, 300, 200)}}); err != nil {
		t.Fatal(err)
	}
	erasedPic := a.s.pg.st.posts[r2PostID(t, a, "in the backup")].Item.Media[0].Blob
	srv.st.Close()
	backup := t.TempDir()
	r2CopyDir(t, dir, backup)
	open(dir)
	w.clk.add(time.Minute)
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "after the backup", Pictures: [][]byte{pgJPEG(t, 310, 200)}}); err != nil {
		t.Fatal(err)
	}
	w.clk.add(time.Minute)
	if err := a.s.PageErase(ctx, r2PostID(t, a, "in the backup")); err != nil {
		t.Fatal(err)
	}
	newPic := a.s.pg.st.posts[r2PostID(t, a, "after the backup")].Item.Media[0].Blob
	// The disk dies; the operator restores the backup.
	srv.st.Close()
	open(backup)
	O := a.owner()
	if got := r2Texts(t, w, srv, O, P); !slices.Equal(got, []string{"in the backup"}) {
		t.Fatalf("setup: the restored store serves %v", got)
	}
	w.clk.add(time.Minute)
	if err := a.publish(t); err != nil {
		t.Fatalf("the first publish after the restore: %v", err)
	}
	if got := r2Texts(t, w, srv, O, P); !slices.Equal(got, []string{"after the backup"}) {
		t.Errorf("one publish after the restore the store serves %v", got)
	}
	bslot := pages.SlotOf(pages.BlobSigner(O).Public().(ed25519.PublicKey))
	if srv.get(bslot, newPic) == nil {
		t.Error("the picture of a post made after the backup is not on the store again")
	}
	if srv.get(bslot, erasedPic) != nil {
		t.Error("the picture of a post erased after the backup is still on the restored store")
	}
	flagged := false
	for _, v := range r2Stores(t, a) {
		flagged = flagged || v.Rollback
	}
	if !flagged {
		t.Error("the restored store is not flagged")
	}
	// And it stays whole: a post the next day goes out with no error.
	w.clk.add(24 * time.Hour)
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "the next day"}); err != nil {
		t.Fatalf("a post after the heal: %v", err)
	}
	if got := r2Texts(t, w, srv, O, P); !slices.Equal(got, []string{"after the backup", "the next day"}) {
		t.Errorf("after the heal the store serves %v", got)
	}
}

func r2CopyDir(t *testing.T, from, to string) {
	t.Helper()
	ents, err := os.ReadDir(from)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if e.IsDir() {
			sub := filepath.Join(to, e.Name())
			if err := os.MkdirAll(sub, 0o700); err != nil {
				t.Fatal(err)
			}
			r2CopyDir(t, filepath.Join(from, e.Name()), sub)
			continue
		}
		b, err := os.ReadFile(filepath.Join(from, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(to, e.Name()), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func r2BlobCount(d *pgDevice) int {
	n := 0
	for _, p := range d.s.pg.st.posts {
		for _, m := range p.Item.Media {
			if _, ok, _ := d.s.store.PageBlobGet(m.Blob); ok {
				n++
			}
		}
	}
	return n
}

// TestPageR2OldOwnerSlotKeepsPosts (N2): nothing is deleted on absence. A
// store that serves the first owner head it was given, to a device that was
// closed for ten weeks, makes it delete nothing: every post and picture
// stays.
func TestPageR2OldOwnerSlotKeepsPosts(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	O := a.owner()
	oslot := pages.OwnerSlot(O)
	old := srv.get(oslot, pagestore.HeadName)
	if old == nil {
		t.Fatal("setup: no owner head")
	}
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "years of posts 1", Pictures: [][]byte{pgJPEG(t, 320, 200)}}); err != nil {
		t.Fatal(err)
	}
	w.clk.add(time.Minute)
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "years of posts 2"}); err != nil {
		t.Fatal(err)
	}
	blobs := r2BlobCount(a)
	w.clk.add(71 * 24 * time.Hour)
	srv.lie = func(sl pages.Slot, name string) []byte {
		if sl == oslot && name == pagestore.HeadName {
			return old
		}
		return nil
	}
	_ = a.publish(t)
	if got := a.posts(t); len(got) != 2 {
		t.Errorf("an old owner head made the device delete posts: %v left", got)
	}
	if n := r2BlobCount(a); n != blobs {
		t.Errorf("%d of %d sealed pictures left on the device", n, blobs)
	}
}

// TestPageR2UnpublishedPostKept (N2): a post that never got out (the
// device was behind) is kept through ten weeks away and the return.
func TestPageR2UnpublishedPostKept(t *testing.T) {
	w, _, a, b := pgPair(t)
	id, _ := pgContact(t, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var P2 [pages.KeySize]byte
	rand.Read(P2[:])
	done, _ := a.s.pageReady()
	err := a.s.pageRepair(ctx, id, P2)
	done()
	if err != nil {
		t.Fatal(err)
	}
	w.clk.add(time.Minute)
	if _, err := b.s.PagePost(ctx, PagePostInput{Text: "written-on-the-train"}); !errors.Is(err, ErrPageBehind) {
		t.Fatalf("setup: b's post: %v, want ErrPageBehind", err)
	}
	w.clk.add(24 * time.Hour)
	_ = pfxRefresh(t, b)
	for day := 0; day < 71; day++ {
		w.clk.add(24 * time.Hour)
		if err := pfxRefresh(t, a); err != nil {
			t.Fatalf("a, day %d: %v", day, err)
		}
	}
	a.tell(t, b)
	_ = b.publish(t)
	if !slices.Contains(b.posts(t), "written-on-the-train") {
		t.Errorf("a post that was never published was deleted: %v", b.posts(t))
	}
}

// r2Pump hands records back and forth until both outboxes are empty, and
// says after how many rounds (0: already quiet), or -1 if not after max.
func r2Pump(t *testing.T, a, b *pgDevice, max int) int {
	for round := 0; round <= max; round++ {
		a.mu.Lock()
		na := len(a.outbox)
		a.mu.Unlock()
		b.mu.Lock()
		nb := len(b.outbox)
		b.mu.Unlock()
		if na+nb == 0 {
			return round
		}
		a.tell(t, b)
		b.tell(t, a)
	}
	return -1
}

// TestPageR2RecordsGoQuiet (N3): records are answered only when the merge
// differs from what came, and lists are canonical, so two devices with
// more stores between them than a record names, or with replaced keys
// heard in two orders, are quiet after at most two rounds, and agree.
func TestPageR2RecordsGoQuiet(t *testing.T) {
	t.Run("stores", func(t *testing.T) {
		w, _, a, b := pgPair(t)
		ctx := context.Background()
		for _, d := range []*pgDevice{a, b} {
			for i := 0; i < 2; i++ {
				srv := w.store()
				if err := d.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
					t.Fatal(err)
				}
			}
		}
		if n := r2Pump(t, a, b, 2); n < 0 {
			t.Fatalf("stores %v and %v: not quiet after two rounds", a.s.pg.st.self.Rec.Stores, b.s.pg.st.self.Rec.Stores)
		}
		if !a.s.pg.st.self.Rec.equal(b.s.pg.st.self.Rec) {
			t.Errorf("quiet but apart: %v and %v", a.s.pg.st.self.Rec.Stores, b.s.pg.st.self.Rec.Stores)
		}
	})
	t.Run("replaced", func(t *testing.T) {
		_, _, a, b := pgPair(t)
		id1, _ := pgContact(t, a)
		id2, _ := pgContact(t, a)
		if err := a.publish(t); err != nil {
			t.Fatal(err)
		}
		if err := b.publish(t); err != nil {
			t.Fatal(err)
		}
		a.tell(t, b)
		b.tell(t, a)
		ctx := context.Background()
		for i, d := range []*pgDevice{a, b} {
			var P [pages.KeySize]byte
			rand.Read(P[:])
			done, _ := d.s.pageReady()
			err := d.s.pageRepair(ctx, []pages.ContactID{id1, id2}[i], P)
			done()
			if err != nil && !errors.Is(err, errPageStale) && !errors.Is(err, ErrPageBehind) {
				t.Fatalf("re-pair on device %d: %v", i, err)
			}
		}
		if n := r2Pump(t, a, b, 2); n < 0 {
			t.Fatal("two re-pairs made apart: not quiet after two rounds")
		}
		if !a.s.pg.st.self.Rec.equal(b.s.pg.st.self.Rec) {
			t.Error("quiet but apart")
		}
		for _, rr := range a.s.pg.st.self.Rec.Rings {
			if len(rr.Replaced) != 2 || !slices.IsSortedFunc(rr.Replaced, bytes.Compare) {
				t.Errorf("ring %d: replaced %x, want two sorted", rr.Ring, rr.Replaced)
			}
		}
	})
}

// TestPageR2AnswerOnlyWhenAhead (N3, mutant answer-always): a device that
// holds more than a record it receives answers it; one whose merge is the
// record it received says nothing.
func TestPageR2AnswerOnlyWhenAhead(t *testing.T) {
	_, _, a, b := pgPair(t)
	id, _ := pgContact(t, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	old := b.s.pg.st.self.Rec.clone()
	var P [pages.KeySize]byte
	rand.Read(P[:])
	done, _ := a.s.pageReady()
	err := a.s.pageRepair(context.Background(), id, P)
	done()
	if err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.outbox = nil
	a.mu.Unlock()
	if err := a.s.applyPageRecord(old); err != nil { // b's record from before the re-pair
		t.Fatal(err)
	}
	a.mu.Lock()
	n := len(a.outbox)
	a.mu.Unlock()
	if n != 1 {
		t.Fatalf("a device ahead of a record it received sent %d records, want 1", n)
	}
	a.tell(t, b) // b takes it, and has nothing to add
	b.mu.Lock()
	nb := len(b.outbox)
	b.mu.Unlock()
	if nb != 0 {
		t.Errorf("a device whose merge is the record it received answered %d times", nb)
	}
}

// TestPageR2SilentSiblingForkSettles (N4): a device whose sibling stays
// silent makes its page after the wait; when the two records meet, the
// used page wins on both devices and the losing record is kept.
func TestPageR2SilentSiblingForkSettles(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a, b := w.device(), w.device()
	if err := b.s.PageAddStore(context.Background(), srv.path, srv.code()); err != nil { // a has none: it says so
		t.Fatal(err)
	}
	b.mu.Lock()
	b.outbox = nil // a never heard of b's page
	b.mu.Unlock()
	a.s.pg.say = func(pageSay) {} // and b never hears a's ask
	if err := pfxEnsure(t, a); err != nil {
		t.Fatalf("after the wait: %v", err)
	}
	aO, bO := bytes.Clone(a.s.pg.st.self.Rec.O), bytes.Clone(b.s.pg.st.self.Rec.O)
	if bytes.Equal(aO, bO) {
		t.Fatal("setup: one page")
	}
	if r2Pump(t, a, b, 3) < 0 {
		t.Fatal("not quiet after the fork")
	}
	for i, d := range []*pgDevice{a, b} {
		if !bytes.Equal(d.s.pg.st.self.Rec.O, bO) {
			t.Errorf("device %d keeps the unused page", i)
		}
	}
	if a.s.pg.st.lost[hex.EncodeToString(aO)] == nil {
		t.Error("the losing page's record is not kept on the device that made it")
	}
}

// TestPageR2NoNotesNoPage (N8): a device that cannot tell its siblings (it
// has not joined Notes) makes no page and dials nothing.
func TestPageR2NoNotesNoPage(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	d := w.device()
	d.s.pg.siblings = nil // the real Notes path: this Service has no Notes
	if _, err := d.s.PagePost(context.Background(), PagePostInput{Text: "first"}); !errors.Is(err, ErrPageNoNotes) {
		t.Fatalf("a post before Notes: %v, want ErrPageNoNotes", err)
	}
	if err := d.s.PageAddStore(context.Background(), srv.path, srv.code()); !errors.Is(err, ErrPageNoNotes) {
		t.Fatalf("a store before Notes: %v, want ErrPageNoNotes", err)
	}
	rows, _ := d.s.store.PageRows()
	if d.s.pg.st.self != nil || len(rows) != 0 || d.dials != 0 {
		t.Errorf("before Notes: page=%v rows=%d dials=%d", d.s.pg.st.self != nil, len(rows), d.dials)
	}
}

// TestPageR2SiblingCounterFarAbove (N5): a sibling linked 400 days later
// counts far above the old device; the old device's next stale reply takes
// it there in one step, so no post and no refresh fails.
func TestPageR2SiblingCounterFarAbove(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "day 0", Pictures: [][]byte{pgJPEG(t, 300, 200)}}); err != nil {
		t.Fatal(err)
	}
	for day := 0; day < 400; day++ {
		w.clk.add(24 * time.Hour)
		if err := pfxRefresh(t, a); err != nil {
			t.Fatalf("day %d: %v", day, err)
		}
	}
	b := w.device()
	if _, err := b.s.PagePost(ctx, PagePostInput{Text: "from the new phone", Pictures: [][]byte{pgJPEG(t, 310, 200)}}); err != nil {
		t.Fatalf("setup: the new device's post: %v", err)
	}
	b.tell(t, a)
	a.tell(t, b)
	var sid string
	for k := range a.s.pg.st.stores {
		sid = k
	}
	if gap := b.s.pg.st.stores[sid].Seq - a.s.pg.st.stores[sid].Seq; gap < 1<<34 {
		t.Fatalf("setup: the new device counts only %d above the old one", gap)
	}
	for try := 0; try < 6; try++ {
		w.clk.add(time.Minute)
		if _, err := a.s.PagePost(ctx, PagePostInput{Text: "from the old laptop", Pictures: [][]byte{pgJPEG(t, 320+try, 200)}}); err != nil {
			t.Errorf("the old device's picture post %d: %v", try, err)
		}
	}
	for day := 0; day < 4; day++ {
		w.clk.add(24 * time.Hour)
		if err := pfxRefresh(t, a); err != nil {
			t.Errorf("the old device's refresh, day %d: %v", day, err)
		}
		if err := pfxRefresh(t, b); err != nil {
			t.Errorf("the new device's refresh, day %d: %v", day, err)
		}
	}
}

// TestPageR2CounterCeiling (N5, mutant seq-jump): a store's stale number
// moves the counter at most to the five-minute mark of the clock plus a
// day, times 1000, however often it lies; never down.
func TestPageR2CounterCeiling(t *testing.T) {
	w := newPgWorld(t)
	a := w.device()
	if err := pfxEnsure(t, a); err != nil {
		t.Fatal(err)
	}
	ps := newPageStore("x")
	wr := &pageWriter{s: a.s, ps: ps}
	var sent []uint64
	lie := func(v uint64) error {
		sent = append(sent, v)
		return &pagestore.WriterError{Code: pagestore.CodeStale, Version: math.MaxUint64}
	}
	for range 5 {
		_ = wr.counter(lie)
	}
	ceil := a.s.pageSeqCeiling()
	if ps.Seq > ceil+10 {
		t.Fatalf("a lying store moved the counter to %d, past the ceiling %d", ps.Seq, ceil)
	}
	for i := 1; i < len(sent); i++ {
		if sent[i] <= sent[i-1] {
			t.Fatalf("counter went down: %v", sent)
		}
	}
	// A number below the counter does not lower it.
	before := ps.Seq
	_ = wr.counter(func(v uint64) error { return &pagestore.WriterError{Code: pagestore.CodeStale, Version: 5} })
	if ps.Seq < before {
		t.Fatalf("counter fell from %d to %d", before, ps.Seq)
	}
}

// r2PutOwnerItem writes, as a holder of O, the owner slot with one more
// item at revision rev (a tombstone of a new id).
func r2PutOwnerItem(t *testing.T, srv *pgSrv, O [pages.KeySize]byte, rev int64, now time.Time) string {
	t.Helper()
	ctx := context.Background()
	ow := pages.OwnerSigner(O)
	c := &pgConn{srv: srv}
	raw, err := c.GetOwn(ctx, ow, pagestore.HeadName, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	o, err := pages.ParseOwner(raw, pages.OwnerSlot(O))
	if err != nil {
		t.Fatal(err)
	}
	body, err := o.Open(O)
	if err != nil {
		t.Fatal(err)
	}
	nb := *body
	id := pages.NewID()
	nb.Items = append(slices.Clone(body.Items), pages.OwnerItem{ID: id, Rev: rev, Gone: true})
	slices.SortFunc(nb.Items, func(x, y pages.OwnerItem) int { return strings.Compare(x.ID, y.ID) })
	head, err := pages.BuildOwner(pages.OwnerInput{Owner: O, Version: o.Version + 1,
		Expiry: uint32(pagestore.RoundExpiry(now.Add(pageRoomLife).Unix())), Body: nb})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.PutHead(ctx, ow, head, o.Version+1); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestPageR2RevisionCeiling (N6): a revision above pageRevCeiling (half the
// range; here the top of it) is refused, counted, and does not move
// the hybrid clock: the device's next posts have sane revisions and go out.
func TestPageR2RevisionCeiling(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "before"}); err != nil {
		t.Fatal(err)
	}
	id := r2PutOwnerItem(t, srv, a.owner(), math.MaxInt64, w.clk.Now())
	w.clk.add(time.Minute)
	if err := a.publish(t); err != nil {
		t.Fatalf("the publish that reads it: %v", err)
	}
	st := a.s.pg.st
	if st.self.RefusedRevs != 1 {
		t.Errorf("refused revisions counted: %d, want 1", st.self.RefusedRevs)
	}
	if lim := w.clk.Now().Add(24 * time.Hour).UnixMilli(); st.self.Clock > lim {
		t.Errorf("the hybrid clock moved to %d, past %d", st.self.Clock, lim)
	}
	if st.gone[id] != nil {
		t.Error("the refused erase was learned")
	}
	for i, text := range []string{"after", "an hour later"} {
		w.clk.add(time.Hour)
		pid, err := a.s.PagePost(ctx, PagePostInput{Text: text})
		if err != nil {
			t.Errorf("post %d: %v", i+1, err)
		}
		if p := st.posts[pid]; p == nil || p.Rev <= 0 || p.Rev > w.clk.Now().Add(24*time.Hour).UnixMilli() {
			t.Errorf("post %d: revision %v", i+1, p)
		}
	}
}

// TestPageR2MergedRevisionRaisesClock (F1, mutant clock-saw): a revision
// merged from a sibling with a fast clock (an hour)
// raises this device's hybrid clock, so its next act is above it.
func TestPageR2MergedRevisionRaisesClock(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	ahead := w.clk.Now().Add(time.Hour).UnixMilli()
	r2PutOwnerItem(t, srv, a.owner(), ahead, w.clk.Now())
	w.clk.add(time.Minute)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if a.s.pg.st.self.Clock < ahead {
		t.Errorf("the hybrid clock is %d after merging %d", a.s.pg.st.self.Clock, ahead)
	}
	pid, err := a.s.PagePost(ctx, PagePostInput{Text: "next"})
	if err != nil {
		t.Fatal(err)
	}
	if p := a.s.pg.st.posts[pid]; p.Rev <= ahead {
		t.Errorf("a post made after merging revision %d has revision %d", ahead, p.Rev)
	}
}

// TestPageR2ReplacedAtWrittenEpoch (L7, mutant doorat-next): two re-pairs
// made apart reach one epoch; a device that already wrote a door of that
// epoch, and then hears a replaced key it did not have, starts the next
// epoch, since its door may still hold the replaced key.
func TestPageR2ReplacedAtWrittenEpoch(t *testing.T) {
	_, _, a, b := pgPair(t)
	id1, _ := pgContact(t, a)
	id2, _ := pgContact(t, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	a.tell(t, b)
	b.tell(t, a)
	e := b.s.pg.st.self.Rec.ring(pages.RingPage).Epoch
	ctx := context.Background()
	for i, d := range []*pgDevice{a, b} {
		var P [pages.KeySize]byte
		rand.Read(P[:])
		done, _ := d.s.pageReady()
		err := d.s.pageRepair(ctx, []pages.ContactID{id1, id2}[i], P)
		done()
		if err != nil && !errors.Is(err, errPageStale) && !errors.Is(err, ErrPageBehind) {
			t.Fatalf("re-pair on device %d: %v", i, err)
		}
	}
	if got := b.s.pg.st.self.DoorAt[pages.RingPage]; got != e+1 {
		t.Fatalf("setup: b wrote its last door at epoch %d, want %d", got, e+1)
	}
	b.mu.Lock()
	b.outbox = nil
	b.mu.Unlock()
	a.tell(t, b)
	if got := b.s.pg.st.self.Rec.ring(pages.RingPage).Epoch; got != e+2 {
		t.Errorf("b, with a door of epoch %d written, heard a new replaced key at that epoch and is at %d, want %d", e+1, got, e+2)
	}
}

// TestPageR2StaleRoomContentIsOlder (M2, mutants hash-bind and
// hash-older): a store whose room is older than its owner slot shows
// content whose hash is not the one the slot lists. It counts as its own
// time, not as the listed revision, so it does not replace what a device
// holds.
func TestPageR2StaleRoomContentIsOlder(t *testing.T) {
	w, srv, a, b := pgPair(t)
	ctx := context.Background()
	id, err := a.s.PagePost(ctx, PagePostInput{Text: "v0"})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.publish(t); err != nil { // b holds v0
		t.Fatal(err)
	}
	O := a.owner()
	rr := a.s.pg.st.self.Rec.ring(pages.RingPage)
	rw := pages.RoomSigner(O, pages.RingPage, rr.Epoch, rr.removed().Hash())
	rslot := pages.SlotOf(rw.Public().(ed25519.PublicKey))
	w.clk.add(time.Minute)
	if err := a.s.PageEdit(ctx, id, "v1"); err != nil {
		t.Fatal(err)
	}
	oldRoom := srv.get(rslot, pagestore.HeadName)
	w.clk.add(time.Minute)
	if err := a.s.PageEdit(ctx, id, "v2"); err != nil {
		t.Fatal(err)
	}
	srv.lie = func(sl pages.Slot, name string) []byte {
		if sl == rslot && name == pagestore.HeadName {
			return oldRoom
		}
		return nil
	}
	_ = b.publish(t)
	if p := b.s.pg.st.posts[id]; p == nil || p.Item.Text == "v1" {
		t.Errorf("b took content the owner slot's revision is not of: %+v", p)
	}
}

// TestPageR2OwnerSlotNotReadNotWrittenBlind (M1, mutants blind and
// last-put): an owner slot the store will not show now is left as it is
// when a ring is not written this session (it would be written without
// that ring's revisions); when both rings are written it goes at the last
// version this device put there plus one.
func TestPageR2OwnerSlotNotReadNotWrittenBlind(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "one"}); err != nil {
		t.Fatal(err)
	}
	O := a.owner()
	oslot := pages.OwnerSlot(O)
	srv.busy = func(sl pages.Slot, name string) bool { return sl == oslot && name == pagestore.HeadName }
	v0 := r2OwnerVersion(t, srv, O)
	// The card ring behind: not written this session.
	st := a.s.pg.st
	st.self.Seen[pages.RingCard] = st.self.Rec.ring(pages.RingCard).Epoch + 1
	w.clk.add(time.Minute)
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "two"}); !errors.Is(err, ErrPageBehind) {
		t.Fatalf("setup: %v, want ErrPageBehind", err)
	}
	if v := r2OwnerVersion(t, srv, O); v != v0 {
		t.Errorf("the owner slot, not read and a ring not written, was written: version %d, was %d", v, v0)
	}
	// Both rings written, the slot still not shown: written at the last put + 1.
	st.self.Seen[pages.RingCard] = st.self.Rec.ring(pages.RingCard).Epoch
	w.clk.add(time.Minute)
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "three"}); err != nil {
		t.Fatalf("a post with the owner slot not shown: %v", err)
	}
	if v := r2OwnerVersion(t, srv, O); v != v0+1 {
		t.Errorf("owner slot version %d, want %d", v, v0+1)
	}
}

// The fix check's near-equivalent survivor epoch-take (H1). A sibling's
// record one or more epochs up whose removed set lacks what this device
// holds is not taken at its epoch with the merge: that epoch's doors on the
// sibling hold the smaller set, so two devices would write different doors
// at one epoch (L7) until the next exchange. Both heal at max(e)+1.
func TestPageR2HigherEpochLackingSetNotShared(t *testing.T) {
	_, _, a, _ := pgPair(t)
	id, _ := pgContact(t, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	sibling := a.s.pg.st.self.Rec.clone()
	done, _ := a.s.pageReady()
	rr := a.s.pg.st.self.Rec.ring(pages.RingPage)
	T := rr.removed()
	if ok, err := T.ShutOut(id); !ok || err != nil {
		t.Fatal(ok, err)
	}
	rr.Removed, rr.Epoch = T.Encode(), rr.Epoch+1
	if err := a.s.pageSave(); err != nil {
		t.Fatal(err)
	}
	done()
	sr := sibling.ring(pages.RingPage)
	sr.Epoch += 2 // above this device's, removed set empty
	if err := a.s.applyPageRecord(sibling); err != nil {
		t.Fatal(err)
	}
	now := a.s.pg.st.self.Rec.ring(pages.RingPage)
	if !now.removed().Out(id) {
		t.Fatalf("the merge lost the removal")
	}
	if now.Epoch <= sr.Epoch {
		t.Errorf("epoch %d with the merged set, the sibling holds epoch %d with a smaller set: two doors at one epoch", now.Epoch, sr.Epoch)
	}
}

// The fix check's survivor start-min (L7). One epoch reached by two roads
// with two starts: both devices take the earlier, so the epoch's clock
// (30 days, §3.6) and its doors' expiry count from its first start. The
// later start would let the ring's secret live past 30 days.
func TestPageR2SameEpochTakesEarlierStart(t *testing.T) {
	w, _, a, _ := pgPair(t)
	pgContact(t, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	mine := a.s.pg.st.self.Rec.ring(pages.RingPage).Start
	sibling := a.s.pg.st.self.Rec.clone()
	early := mine - 10*86400
	sibling.ring(pages.RingPage).Start = early
	if err := a.s.applyPageRecord(sibling); err != nil {
		t.Fatal(err)
	}
	if got := a.s.pg.st.self.Rec.ring(pages.RingPage).Start; got != early {
		t.Fatalf("start %d after a sibling's earlier start %d (own %d)", got, early, mine)
	}
	// The epoch turns 30 days after the earlier start, not the later.
	w.clk.add(20*24*time.Hour + time.Hour)
	done, _ := a.s.pageReady()
	turned := a.s.pageTurnClock()
	done()
	if !turned {
		t.Errorf("the epoch did not turn 30 days after its first start")
	}
}
