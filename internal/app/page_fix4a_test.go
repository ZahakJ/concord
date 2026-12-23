package app

// Fix round 4a: the blind review's probes, taken in as tests (renamed).
// Each states a property SOCIAL.md gives; each failed on 95366fcf and
// passes with the fix. In process: no listener, no network, no Social
// switch in the process env, the same world page_test.go builds.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	stdimage "image"
	"image/png"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

func pfxRefresh(t *testing.T, d *pgDevice) error {
	t.Helper()
	done, err := d.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	return d.s.pageRefresh(context.Background())
}

func pfxStoreTexts(t *testing.T, w *pgWorld, srv *pgSrv, O, P [pages.KeySize]byte) []string {
	t.Helper()
	pg, _, err := pgRead(t, srv, O, pages.RingPage, P, w.clk.Now())
	if err != nil {
		t.Fatalf("reader: %v", err)
	}
	return pgTexts(pg)
}

// H1. §3.1/§3.6: "the higher counter for each contact wins"; a heal never
// brings anyone back. applyPageRecord takes a higher epoch's removed set
// whole (page.go: `a.Epoch, a.Removed, a.Start = b.Epoch, ...`), so a
// shut-out made on this device is undone by a sibling that is merely an
// epoch or two ahead and never heard of it. T is always empty in 4a (the
// removing call is slice 6), so the shut-out is made here by hand, the way
// slice 6 will: counter 1, next epoch.
func TestPageFixHigherEpochRecordDropsRemoval(t *testing.T) {
	w, srv, a, _ := pgPair(t)
	id, P := pgContact(t, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.PagePost(context.Background(), PagePostInput{Text: "for those still in"}); err != nil {
		t.Fatal(err)
	}
	O := a.owner()
	sibling := a.s.pg.st.self.Rec.clone() // what the other device holds: it never hears of the removal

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
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pgRead(t, srv, O, pages.RingPage, P, w.clk.Now()); !errors.Is(err, pages.ErrNoRow) {
		t.Fatalf("setup: the shut-out contact still reads: %v", err)
	}

	// The sibling re-paired someone and its clock epoch turned: two epochs
	// up, removed set still empty. Its record arrives over Notes.
	sibling.ring(pages.RingPage).Epoch += 2
	if err := a.s.applyPageRecord(sibling); err != nil {
		t.Fatal(err)
	}
	now := a.s.pg.st.self.Rec.ring(pages.RingPage)
	if !now.removed().Out(id) {
		t.Errorf("after a sibling's record at epoch %d the removed set no longer shuts the contact out (%d entries)", now.Epoch, len(now.removed()))
	}
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if pg, _, err := pgRead(t, srv, O, pages.RingPage, P, w.clk.Now()); err == nil {
		t.Errorf("the removed contact opens the door again and reads %v", pgTexts(pg))
	}
}

// H2a. §6.3, owner.go "an erased post stays erased". A revision is this
// device's clock in ms and is not raised over revisions it has seen. A
// sibling whose clock is two minutes fast posts; this device takes the post
// (its revision is two minutes ahead of this clock) and erases it a minute
// later: the erase's revision is below the post's, the next sync takes the
// post back from the store, and the device then holds the id both as a post
// and as an erase, which the owner slot's format refuses (ErrBad): no owner
// slot, no delete, at this publish or any later one.
func TestPageFixEraseLosesToFastClock(t *testing.T) {
	w, srv, a, b := pgPair(t)
	_, P := pgContact(t, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	b.s.pg.now = func() time.Time { return w.clk.Now().Add(2 * time.Minute) }
	id, err := b.s.PagePost(ctx, PagePostInput{Text: "posted-by-mistake-ocelot"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.publish(t); err != nil { // a takes it
		t.Fatal(err)
	}
	if !slices.Contains(a.posts(t), "posted-by-mistake-ocelot") {
		t.Fatal("setup: a did not take the post")
	}
	w.clk.add(time.Minute)
	err = a.s.PageErase(ctx, id)
	if err != nil {
		t.Errorf("PageErase: %v (ErrBad: %v)", err, errors.Is(err, pages.ErrBad))
	}
	if slices.Contains(a.posts(t), "posted-by-mistake-ocelot") {
		t.Errorf("the erased post is back on the device that erased it")
	}
	if got := pfxStoreTexts(t, w, srv, a.owner(), P); slices.Contains(got, "posted-by-mistake-ocelot") {
		t.Errorf("a contact still reads the erased post from the store: %v", got)
	}
	// And the device stays wedged: an unrelated post's publish fails too.
	w.clk.add(time.Hour)
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "later"}); err != nil {
		t.Errorf("an hour later, an unrelated post: %v (ErrBad: %v)", err, errors.Is(err, pages.ErrBad))
	}
}

// H2b. No clock skew. A post is erased on one device and published; the
// other device has not published since, still shows the post, and its
// owner fixes a typo there. The edit's revision is above the erase's: the
// post goes back on the store, the editing device holds post and erase
// under one id and can never write the owner slot again, so nothing it
// erases afterwards reaches the other device, which puts it back.
func TestPageFixEditAfterEraseWedges(t *testing.T) {
	w, srv, a, b := pgPair(t)
	_, P := pgContact(t, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id, err := a.s.PagePost(ctx, PagePostInput{Text: "regret-this-tapir"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := a.s.PagePost(ctx, PagePostInput{Text: "second-thoughts-too"})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.publish(t); err != nil { // b takes both
		t.Fatal(err)
	}
	w.clk.add(time.Minute)
	if err := a.s.PageErase(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got := pfxStoreTexts(t, w, srv, a.owner(), P); slices.Contains(got, "regret-this-tapir") {
		t.Fatalf("setup: erase did not reach the store: %v", got)
	}
	w.clk.add(time.Minute)
	err = b.s.PageEdit(ctx, id, "regret-this-tapir (typo fixed)")
	if err != nil {
		t.Errorf("edit on the device that had not heard of the erase: %v (ErrBad: %v)", err, errors.Is(err, pages.ErrBad))
	}
	if got := pfxStoreTexts(t, w, srv, a.owner(), P); slices.ContainsFunc(got, func(s string) bool { return strings.HasPrefix(s, "regret-this-tapir") }) {
		t.Errorf("an erased post is back on the store: %v", got)
	}
	// b is wedged: it erases the second post; the erase never reaches a.
	w.clk.add(time.Minute)
	err = b.s.PageErase(ctx, other)
	if err != nil {
		t.Errorf("a later erase on the same device: %v (ErrBad: %v)", err, errors.Is(err, pages.ErrBad))
	}
	w.clk.add(time.Minute)
	_ = a.publish(t)
	if got := pfxStoreTexts(t, w, srv, a.owner(), P); slices.Contains(got, "second-thoughts-too") {
		t.Errorf("a post erased on the wedged device was put back by the other: %v", got)
	}
}

// M (tombstones), changed by fix round 4a r3 (residual a, H1): an erase's
// tombstone is no longer forgotten after 70 days. It is kept while the
// owner slot has room, so 90 days on it is still here and still in the
// owner slot, for a device that comes back after any time.
func TestPageFixTombstoneNeverForgotten(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	id, err := a.s.PagePost(ctx, PagePostInput{Text: "gone soon"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.s.PageErase(ctx, id); err != nil {
		t.Fatal(err)
	}
	for day := 0; day < 90; day++ {
		w.clk.add(24 * time.Hour)
		if err := pfxRefresh(t, a); err != nil {
			t.Fatalf("day %d: %v", day, err)
		}
	}
	if g := a.s.pg.st.gone[id]; g == nil {
		t.Errorf("90 days of refreshes on, the erase's tombstone was forgotten while the owner slot had room")
	}
	body := a.s.pageOwnerBody(map[pages.Ring]bool{pages.RingCard: true, pages.RingPage: true}, nil)
	if !slices.ContainsFunc(body.Items, func(it pages.OwnerItem) bool { return it.ID == id && it.Gone }) {
		t.Errorf("90 days on, the owner slot no longer lists the erase")
	}
}

// M1. §8 "Reads in a loop": anyone who can name the door (every contact,
// every removed contact, for the life of O) can spend the page's egress on
// a store for the day. The device reads its own heads through the same
// `get`, takes the refusal for "absent", decides the store lost the page,
// forgets the versions it put, starts again at version 1 and is told
// `stale`: nothing it publishes that day (an erase included) lands.
func TestPageFixDrainedEgressBlocksOwner(t *testing.T) {
	w := newPgWorld(t)
	srv := &pgSrv{t: t, clk: w.clk, node: newPgID(t)}
	srv.path = fmt.Sprintf("/p2p/%s/p2p-circuit/p2p/%s", newPgID(t), srv.node)
	st, err := pagestore.Open(pagestore.Config{Dir: t.TempDir(), MaxDisk: 64 * pagestore.AllocBytes, DailyBytes: 4 << 20, Now: w.clk.Now, Getenv: pgOn}, []byte(srv.node))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	srv.st = st
	w.stores[srv.path] = srv

	a := w.device()
	_, P := pgContact(t, a)
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	id, err := a.s.PagePost(ctx, PagePostInput{Text: "erase-me-numbat"})
	if err != nil {
		t.Fatal(err)
	}
	O := a.owner()
	var sid string
	for k := range a.s.pg.st.stores {
		sid = k
	}
	headsBefore := len(a.s.pg.st.stores[sid].Heads)

	dslot := pages.SlotOf(pages.DoorSigner(O, pages.RingPage).Public().(ed25519.PublicKey))
	n, bytesRead := 0, 0
	for {
		b := srv.get(dslot, pagestore.HeadName)
		if b == nil {
			break
		}
		n, bytesRead = n+1, bytesRead+len(b)
		if n > 1_000_000 {
			t.Fatal("the budget never ran out")
		}
	}
	t.Logf("%d unsigned reads of the door (%d KiB) spent the page's egress for the day", n, bytesRead>>10)

	w.clk.add(time.Minute)
	err = a.s.PageErase(ctx, id)
	if err != nil {
		t.Errorf("PageErase with the page's egress spent: %v (stale: %v)", err, errors.Is(err, errPageStale))
	}
	if got := len(a.s.pg.st.stores[sid].Heads); got < headsBefore {
		t.Errorf("the device forgot the heads it put: %d kept of %d", got, headsBefore)
	}
	// The next UTC day the budget is new; the owner's device has not run
	// again yet. What does a contact read?
	w.clk.add(24 * time.Hour)
	if got := pfxStoreTexts(t, w, srv, O, P); slices.Contains(got, "erase-me-numbat") {
		t.Errorf("the next day the store still serves the erased post: %v", got)
	}
}

// M2. §3.9: per post the later revision wins. The revision travels in the
// owner slot and the content in the room, and nothing binds the two. A
// device that is behind on the page ring (ErrPageBehind: it writes no room)
// still writes the owner slot with its edit's revision; the other device
// then reads {old text from the room, new revision from the owner slot}
// and from there the two devices hold one revision with two texts, and
// each publish writes its own back: the pre-edit text keeps returning.
func TestPageFixEditRevisionWithoutContent(t *testing.T) {
	w, srv, a, b := pgPair(t)
	_, P := pgContact(t, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id, err := a.s.PagePost(ctx, PagePostInput{Text: "v1 names-a-name"})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.publish(t); err != nil { // b takes it
		t.Fatal(err)
	}
	// a's clock epoch turns; b does not hear (Notes is live gossip).
	w.clk.add(31 * 24 * time.Hour)
	if err := pfxRefresh(t, a); err != nil {
		t.Fatal(err)
	}
	w.clk.add(time.Minute)
	if err := b.s.PageEdit(ctx, id, "v2 redacted"); !errors.Is(err, ErrPageBehind) {
		t.Fatalf("setup: b's edit: %v", err)
	}
	w.clk.add(time.Minute)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	var arev, brev int64
	var atext string
	if p := a.s.pg.st.posts[id]; p != nil {
		arev, atext = p.Rev, p.Item.Text
	}
	if p := b.s.pg.st.posts[id]; p != nil {
		brev = p.Rev
	}
	if arev == brev && atext != "v2 redacted" {
		t.Errorf("a holds the edit's revision (%d) with the text from before the edit (%q)", arev, atext)
	}
	// b hears the record and publishes its edit; then a publishes.
	a.tell(t, b)
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	if got := pfxStoreTexts(t, w, srv, a.owner(), P); !slices.Equal(got, []string{"v2 redacted"}) {
		t.Fatalf("after b's publish: %v", got)
	}
	w.clk.add(time.Minute)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if got := pfxStoreTexts(t, w, srv, a.owner(), P); !slices.Equal(got, []string{"v2 redacted"}) {
		t.Errorf("after a's next publish the store serves the text from before the edit: %v", got)
	}
	if got := a.posts(t); !slices.Equal(got, []string{"v2 redacted"}) {
		t.Errorf("a still shows %v", got)
	}
}

// L (erasure, §6.4 "a seized device holds the page as it is, not as it
// was"). An edit to a post in an older chunk seals a new chunk object; the
// old one, with the text from before the edit, stays in page_blobs under a
// key the device derives, and self.Chunks keeps a digest of every chunk the
// page ever had.
func TestPageFixEditedChunkStaysOnDevice(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	first, err := a.s.PagePost(ctx, PagePostInput{Text: "before-the-edit-wombat " + strings.Repeat("x", 3800)})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		w.clk.add(time.Minute)
		if _, err := a.s.PagePost(ctx, PagePostInput{Text: fmt.Sprintf("filler %d %s", i, strings.Repeat("y", 3800))}); err != nil {
			t.Fatal(err)
		}
	}
	if len(a.s.pg.st.self.Chunks) == 0 {
		t.Fatal("setup: the page has no older chunk")
	}
	w.clk.add(time.Minute)
	if err := a.s.PageEdit(ctx, first, "after the edit"); err != nil {
		t.Fatal(err)
	}
	rr := a.s.pg.st.self.Rec.ring(pages.RingPage)
	O := a.owner()
	S := pages.RingSecret(O, pages.RingPage, rr.Epoch, rr.removed().Hash())
	roomPub := pages.RoomSigner(O, pages.RingPage, rr.Epoch, rr.removed().Hash()).Public().(ed25519.PublicKey)
	kept := 0
	for _, name := range a.s.pg.st.self.Chunks {
		obj, ok, err := a.s.store.PageBlobGet(name)
		if err != nil || !ok {
			continue
		}
		raw, _ := hex.DecodeString(name)
		c, err := pages.OpenChunk(S, roomPub, obj, [32]byte(raw))
		if err != nil {
			continue
		}
		for _, it := range c.Items {
			if strings.HasPrefix(it.Text, "before-the-edit-wombat") {
				kept++
			}
		}
	}
	if kept > 0 {
		t.Errorf("%d sealed chunk object(s) in the device's file still open to the text from before the edit", kept)
	}
	t.Logf("self.Chunks holds %d digests for a page of %d posts", len(a.s.pg.st.self.Chunks), len(a.s.pg.st.posts))
}

// pfxConn records the counter every write carries.
type pfxConn struct {
	pageConn
	now  func() time.Time
	seen *[]string
}

func (c pfxConn) note(verb string, v uint64) {
	d := int64(v) - c.now().UnixMilli()
	*c.seen = append(*c.seen, fmt.Sprintf("%s: counter = clock ms %+d", verb, d))
}
func (c pfxConn) Open(ctx context.Context, a ed25519.PrivateKey, kind string, cred []byte, v uint64) error {
	c.note("open", v)
	return c.pageConn.Open(ctx, a, kind, cred, v)
}
func (c pfxConn) Renew(ctx context.Context, a ed25519.PrivateKey, v uint64) error {
	c.note("renew", v)
	return c.pageConn.Renew(ctx, a, v)
}
func (c pfxConn) AddSlot(ctx context.Context, a, wk ed25519.PrivateKey, v uint64) error {
	c.note("slot", v)
	return c.pageConn.AddSlot(ctx, a, wk, v)
}
func (c pfxConn) Put(ctx context.Context, wk ed25519.PrivateKey, obj []byte, v uint64) error {
	c.note("put", v)
	return c.pageConn.Put(ctx, wk, obj, v)
}
func (c pfxConn) Del(ctx context.Context, wk ed25519.PrivateKey, name string, v uint64) error {
	c.note("del", v)
	return c.pageConn.Del(ctx, wk, name, v)
}

type pfxDev struct {
	pageDevice
	now  func() time.Time
	seen *[]string
}

func (d pfxDev) OpenWrite(ctx context.Context) (pageConn, error) {
	c, err := d.pageDevice.OpenWrite(ctx)
	if err != nil {
		return nil, err
	}
	return pfxConn{c, d.now, d.seen}, nil
}

// M4. 3a R3: "An expiry to the second is the device's clock offset to the
// second in every write session"; expiries were rounded to five-minute
// marks for that. Every counter the device sends (open, renew, slot, put,
// del, drop) is its clock in milliseconds: the same offset, a thousand
// times finer, in the clear, in every signed request.
func TestPageFixCountersAreTheClock(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	w.clk.add(1234567 * time.Millisecond) // a clock that is not on any mark
	var seen []string
	inner := a.s.pg.device
	a.s.pg.device = func(path string) (pageDevice, error) {
		d, err := inner(path)
		if err != nil {
			return nil, err
		}
		return pfxDev{d, w.clk.Now, &seen}, nil
	}
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "hello", Pictures: [][]byte{pgJPEG(t, 300, 200)}}); err != nil {
		t.Fatal(err)
	}
	near := 0
	for _, s := range seen {
		var verb string
		var d int64
		fmt.Sscanf(s, "%s counter = clock ms %d", &verb, &d)
		if d >= 0 && d < 1000 {
			near++
		}
	}
	if near > 0 {
		t.Errorf("%d of %d counters sent to the store are the device's clock to the millisecond (within a second above it): %v", near, len(seen), seen[:min(len(seen), 6)])
	}
}

// L (pictures). "as built": a picture is at most 2,048 pixels a side and
// re-encoded. A picture the scaler refuses (here a side past its 16,384)
// goes out as the cleaner left it: not scaled, not re-encoded, no preview,
// and its Media says a width it does not have.
func TestPageFixUnscalablePictureGoesOutAsIs(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	_, P := pgContact(t, a)
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	img := stdimage.NewGray(stdimage.Rect(0, 0, 17000, 4))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "wide", Pictures: [][]byte{buf.Bytes()}}); err != nil {
		t.Logf("refused (good): %v", err)
		return
	}
	pg, _, err := pgRead(t, srv, a.owner(), pages.RingPage, P, w.clk.Now())
	if err != nil || len(pg.Items) != 1 || len(pg.Items[0].Media) != 1 {
		t.Fatalf("read: %v", err)
	}
	m := pg.Items[0].Media[0]
	blob := srv.get(pages.SlotOf(pages.BlobSigner(a.owner()).Public().(ed25519.PublicKey)), m.Blob)
	pic, err := pages.OpenPicture(blob, m)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(pic))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width > 2048 || cfg.Width != m.W {
		t.Errorf("a %d-pixel-wide picture is on the store, unscaled; its Media says %d wide, preview %v", cfg.Width, m.W, m.Pv != nil)
	}
}

// L (sizes). An owner body at the format's own maxima (1,024 contacts,
// 2,048 revisions) must fit the largest head, or a page that reaches them
// can no longer write its owner slot.
func TestPageFixOwnerBodyAtMaxima(t *testing.T) {
	var O [pages.KeySize]byte
	O[0] = 7
	var body pages.OwnerBody
	body.Card = time.Now().UnixMilli()
	for i := 0; i < pages.MaxOwnerContacts; i++ {
		var id, p [32]byte
		id[0], id[1], p[0], p[1], p[31] = byte(i), byte(i>>8), byte(i), byte(i>>8), 1
		body.Contacts = append(body.Contacts, pages.OwnerContact{ID: base64.RawURLEncoding.EncodeToString(id[:]), Pair: base64.RawURLEncoding.EncodeToString(p[:]), Rev: time.Now().UnixMilli(), Met: true, Gone: true})
	}
	slices.SortFunc(body.Contacts, func(x, y pages.OwnerContact) int { return strings.Compare(x.ID, y.ID) })
	for i := 0; i < pages.MaxOwnerItems; i++ {
		body.Items = append(body.Items, pages.OwnerItem{ID: pages.NewID(), Rev: time.Now().UnixMilli(), Gone: true})
	}
	slices.SortFunc(body.Items, func(x, y pages.OwnerItem) int { return strings.Compare(x.ID, y.ID) })
	head, err := pages.BuildOwner(pages.OwnerInput{Owner: O, Version: 1, Expiry: uint32(time.Now().Add(time.Hour).Unix()), Body: body})
	if err != nil {
		t.Errorf("an owner body of %d contacts and %d revisions: %v", len(body.Contacts), len(body.Items), err)
		return
	}
	t.Logf("fits: %d bytes", len(head))
}
