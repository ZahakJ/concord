package app

// Social slice 4a, fix round 3: the tests of FIXCHECK-4a-r2-fable.md's
// residual (a) and P1-P8, and of the mutants that survived it (G3b, G3e,
// G3f, G8b, G8c, G8d). In process, no listener, no network, no Social
// switch in the process env: page_test.go's world.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

const r3Day = 24 * time.Hour

// r3OwnClock gives d a clock of its own: its requests are signed with that
// clock and checked against the world's, as a real store checks them. It
// returns the device's clock and a tick that moves both.
func r3OwnClock(t *testing.T, w *pgWorld, d *pgDevice) (*pgClock, func(time.Duration)) {
	t.Helper()
	dc := &pgClock{t: w.clk.Now()}
	d.s.pg.now = dc.Now
	shims := map[string]*pgSrv{}
	d.s.pg.device = func(path string) (pageDevice, error) {
		srv := w.stores[path]
		if srv == nil {
			return nil, errors.New("no such store")
		}
		sh := shims[path]
		if sh == nil || sh.st != srv.st {
			sh = &pgSrv{t: t, clk: dc, node: srv.node, path: srv.path, st: srv.st}
			shims[path] = sh
		}
		sh.down = srv.down
		return pgDev{sh}, nil
	}
	return dc, func(dur time.Duration) { w.clk.add(dur); dc.add(dur) }
}

// r3Read is a reader of the page ring with slice 1's memory of the last
// page it accepted (pages.Seen).
func r3Read(t *testing.T, srv *pgSrv, O, P [pages.KeySize]byte, now time.Time, last *pages.Seen) (*pages.Page, error) {
	t.Helper()
	dw := pages.DoorSigner(O, pages.RingPage)
	dslot := pages.SlotOf(dw.Public().(ed25519.PublicKey))
	b := srv.get(dslot, pagestore.HeadName)
	if b == nil {
		return nil, errors.New("no door")
	}
	d, err := pages.ParseDoor(b, dslot)
	if err != nil {
		return nil, err
	}
	e, ok := d.Open(P)
	if !ok {
		return nil, pages.ErrNoRow
	}
	room := srv.get(e.Room, pagestore.HeadName)
	r, err := pages.ParseRoom(room, e.Room)
	if err != nil {
		return nil, err
	}
	body, err := r.Open(e.S)
	if err != nil {
		return nil, err
	}
	objs := map[[32]byte][]byte{}
	for _, n := range body.Older {
		objs[n] = srv.get(e.Room, hex.EncodeToString(n[:]))
	}
	return pages.AssemblePage(pages.PageInput{Ring: pages.RingPage, Door: d, P: P, Room: room, Objects: objs, Now: now, Last: last})
}

// r3Disk is a store on a directory of its own, so it can be backed up and
// restored.
type r3Disk struct {
	srv *pgSrv
	dir string
}

func r3DiskStore(t *testing.T, w *pgWorld) *r3Disk {
	srv := &pgSrv{t: t, clk: w.clk, node: newPgID(t)}
	srv.path = "/p2p/" + newPgID(t).String() + "/p2p-circuit/p2p/" + srv.node.String()
	d := &r3Disk{srv: srv, dir: t.TempDir()}
	d.open(t, d.dir)
	t.Cleanup(func() { srv.st.Close() })
	w.stores[srv.path] = srv
	return d
}

func (d *r3Disk) open(t *testing.T, dir string) {
	st, err := pagestore.Open(pagestore.Config{Dir: dir, MaxDisk: 64 * pagestore.AllocBytes, DailyBytes: 30e9, Now: d.srv.clk.Now, Getenv: pgOn}, []byte(d.srv.node))
	if err != nil {
		t.Fatal(err)
	}
	d.srv.st = st
}

func (d *r3Disk) backup(t *testing.T) string {
	d.srv.st.Close()
	to := t.TempDir()
	r2CopyDir(t, d.dir, to)
	d.open(t, d.dir)
	return to
}

func (d *r3Disk) restore(t *testing.T, from string) {
	d.srv.st.Close()
	d.open(t, from)
	d.dir = from
}

// r3Pair is two devices of one account, a contact and two posts; b has a
// clock of its own.
type r3Pair struct {
	w    *pgWorld
	srv  *pgSrv
	a, b *pgDevice
	O, P [pages.KeySize]byte
	dc   *pgClock
	tick func(time.Duration)
}

func r3FastPair(t *testing.T) *r3Pair {
	w, srv, a, b := pgPair(t)
	_, P := pgContact(t, a)
	ctx := context.Background()
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "first"}); err != nil {
		t.Fatal(err)
	}
	w.clk.add(time.Minute)
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "second"}); err != nil {
		t.Fatal(err)
	}
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	p := &r3Pair{w: w, srv: srv, a: a, b: b, O: a.owner(), P: P}
	p.dc, p.tick = r3OwnClock(t, w, b)
	p.tick(time.Hour)
	return p
}

// days runs n days of both devices' daily refresh with Notes between them
// and counts the days bad() held after a's refresh.
func (p *r3Pair) days(t *testing.T, n int, bad func() bool) int {
	count := 0
	for day := 1; day <= n; day++ {
		p.tick(r3Day)
		if err := pfxRefresh(t, p.a); err != nil {
			t.Fatalf("a, day %d: %v", day, err)
		}
		p.a.tell(t, p.b)
		if bad() {
			count++
		}
		if err := pfxRefresh(t, p.b); err != nil {
			t.Fatalf("b, day %d: %v", day, err)
		}
		p.b.tell(t, p.a)
	}
	return count
}

func r3Code(err error) string {
	var we *pagestore.WriterError
	if errors.As(err, &we) {
		return we.Code
	}
	return ""
}

// ---- residual (a): erases are kept while the owner slot has room ----

// TestPageR3AwayDeviceErasesOnReturn (residual a, H1): a device closed for
// 75 days that still holds a post erased meanwhile reads the erase when it
// comes back, and erases: nothing goes back to the store, to the contact,
// or to the device that erased it.
func TestPageR3AwayDeviceErasesOnReturn(t *testing.T) {
	w, srv, a, b := pgPair(t)
	_, P := pgContact(t, a)
	ctx := context.Background()
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "kept"}); err != nil {
		t.Fatal(err)
	}
	w.clk.add(time.Minute)
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "erased while b was away", Pictures: [][]byte{pgJPEG(t, 300, 200)}}); err != nil {
		t.Fatal(err)
	}
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	O := a.owner()
	id := r2PostID(t, a, "erased while b was away")
	pic := a.s.pg.st.posts[id].Item.Media[0].Blob
	bslot := pages.SlotOf(pages.BlobSigner(O).Public().(ed25519.PublicKey))
	w.clk.add(time.Hour)
	if err := a.s.PageErase(ctx, id); err != nil {
		t.Fatal(err)
	}
	for day := 1; day <= 75; day++ {
		w.clk.add(r3Day)
		if err := pfxRefresh(t, a); err != nil {
			t.Fatalf("a, day %d: %v", day, err)
		}
	}
	a.tell(t, b)
	if err := pfxRefresh(t, b); err != nil {
		t.Fatalf("b's refresh: %v", err)
	}
	if got := r2Texts(t, w, srv, O, P); !slices.Equal(got, []string{"kept"}) {
		t.Errorf("75 days after the erase, the device that was away put the post back: the contact reads %v", got)
	}
	if srv.get(bslot, pic) != nil {
		t.Error("the erased post's picture is on the store again")
	}
	if slices.Contains(b.posts(t), "erased while b was away") {
		t.Error("the device that was away still holds the erased post")
	}
	w.clk.add(r3Day)
	if err := pfxRefresh(t, a); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(a.posts(t), "erased while b was away") {
		t.Errorf("the device that erased the post holds it again: %v", a.posts(t))
	}
}

// TestPageR3GoneKeptWhileRoom (residual a, H1): erases are never forgotten
// for their age; past the owner slot's room only the oldest erases of
// posts that would have expired by now go, and the owner slot, when it
// cannot list them all, leaves those out first.
func TestPageR3GoneKeptWhileRoom(t *testing.T) {
	w := newPgWorld(t)
	a := w.device()
	if err := pfxEnsure(t, a); err != nil {
		t.Fatal(err)
	}
	done, err := a.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	st := a.s.pg.st
	now := w.clk.Now()
	old := now.Add(-400 * r3Day).UnixMilli()
	type g struct {
		id  string
		rev int64
		exp int64
	}
	var expired, endless []g
	for i := 0; i < pages.MaxOwnerItems; i++ {
		x := g{id: pages.NewID(), rev: old + int64(i)}
		if i%2 == 0 {
			x.exp = now.Add(-r3Day).Unix() // its post would have gone by now
			expired = append(expired, x)
		} else {
			endless = append(endless, x)
		}
		st.gone[x.id] = &pageGone{Rev: x.rev, At: x.rev / 1000, Exp: x.exp}
	}
	// Far under the room: nothing goes, however old.
	if err := a.s.pageExpire(); err != nil {
		t.Fatal(err)
	}
	if len(st.gone) != pages.MaxOwnerItems {
		t.Fatalf("at the slot's room, %d of %d erases kept", len(st.gone), pages.MaxOwnerItems)
	}
	// Ten posts more than the room: the ten oldest erases of expired posts go.
	for i := 0; i < 10; i++ {
		id := pages.NewID()
		st.posts[id] = &pagePost{Item: pages.Item{ID: id, At: now.Unix(), Text: "p"}, Rev: now.UnixMilli()}
	}
	if err := a.s.pageExpire(); err != nil {
		t.Fatal(err)
	}
	for i, x := range expired {
		if (st.gone[x.id] == nil) != (i < 10) {
			t.Errorf("expired erase %d (oldest first): kept %v", i, st.gone[x.id] != nil)
		}
	}
	for _, x := range endless {
		if st.gone[x.id] == nil {
			t.Fatal("an erase of a post with no end was forgotten")
		}
	}
	// With only endless erases past the room, none goes.
	for _, x := range expired {
		delete(st.gone, x.id)
	}
	for i := 0; i < pages.MaxOwnerItems; i++ {
		id := pages.NewID()
		st.posts[id] = &pagePost{Item: pages.Item{ID: id, At: now.Unix(), Text: "p"}, Rev: now.UnixMilli()}
		if len(st.posts) > pages.MaxOwnerItems {
			break
		}
	}
	n := len(st.gone)
	if err := a.s.pageExpire(); err != nil {
		t.Fatal(err)
	}
	if len(st.gone) != n {
		t.Errorf("past the room, %d erases of endless posts were forgotten", n-len(st.gone))
	}
	// The owner slot leaves out expired erases before older endless ones.
	for k := range st.posts {
		delete(st.posts, k)
	}
	st.gone = map[string]*pageGone{}
	newExp := pages.NewID()
	st.gone[newExp] = &pageGone{Rev: now.UnixMilli(), Exp: now.Add(-time.Hour).Unix()}
	for i := 0; i < pages.MaxOwnerItems; i++ {
		st.gone[pages.NewID()] = &pageGone{Rev: old + int64(i)}
	}
	body := a.s.pageOwnerBody(map[pages.Ring]bool{pages.RingCard: true, pages.RingPage: true}, nil)
	if len(body.Items) != pages.MaxOwnerItems {
		t.Fatalf("owner slot lists %d items", len(body.Items))
	}
	if slices.ContainsFunc(body.Items, func(it pages.OwnerItem) bool { return it.ID == newExp }) {
		t.Error("the owner slot kept the newest erase of an expired post over an older endless one")
	}
}

// TestPageR3SlowClockEraseHolds (P6, closed with residual a): an erase
// made with the date far behind, on a page quiet for 80 days, is not past
// any life when it is made: it holds.
func TestPageR3SlowClockEraseHolds(t *testing.T) {
	p := r3FastPair(t)
	ctx := context.Background()
	p.days(t, 80, func() bool { return false })
	p.dc.add(-200 * r3Day)
	if err := p.b.s.PageErase(ctx, r2PostID(t, p.b, "second")); r3Code(err) != pagestore.CodeExpired {
		t.Fatalf("setup: the store's answer to a request signed 200 days behind: %v", err)
	}
	p.dc.add(200 * r3Day)
	p.tick(10 * time.Minute)
	if err := p.b.publish(t); err != nil {
		t.Fatal(err)
	}
	if n := p.days(t, 10, func() bool { return slices.Contains(r2Texts(t, p.w, p.srv, p.O, p.P), "second") }); n > 0 {
		t.Errorf("the erase made with the date behind was forgotten: the contact read the post on %d of 10 days", n)
	}
	if slices.Contains(p.b.posts(t), "second") || slices.Contains(p.a.posts(t), "second") {
		t.Error("a device holds the erased post again")
	}
}

// ---- P1: revisions merged up to half the range ----

// TestPageR3FastClockOnceMerged (P1, H2): one act made while b's date was
// 30 days ahead (refused by the store, published once the date is right)
// is merged by the sibling: the erase holds, the edit holds, and a contact
// b takes a week later reads the page.
func TestPageR3FastClockOnceMerged(t *testing.T) {
	ctx := context.Background()
	t.Run("erase", func(t *testing.T) {
		p := r3FastPair(t)
		p.dc.add(30 * r3Day)
		if err := p.b.s.PageErase(ctx, r2PostID(t, p.b, "second")); r3Code(err) != pagestore.CodeExpired {
			t.Fatalf("setup: %v", err)
		}
		p.dc.add(-30 * r3Day)
		p.tick(10 * time.Minute)
		if err := p.b.publish(t); err != nil {
			t.Fatal(err)
		}
		if n := p.days(t, 35, func() bool { return slices.Contains(r2Texts(t, p.w, p.srv, p.O, p.P), "second") }); n > 0 {
			t.Errorf("the erase was undone by the sibling on %d of 35 days", n)
		}
		if p.a.s.pg.st.self.RefusedRevs != 0 {
			t.Errorf("the sibling refused %d revisions", p.a.s.pg.st.self.RefusedRevs)
		}
	})
	t.Run("edit", func(t *testing.T) {
		p := r3FastPair(t)
		p.dc.add(30 * r3Day)
		// To b, 30 days with no record and a store that will not let it read
		// its door is a device that may be behind: it asks, and this is the yes.
		if err := p.b.s.PageEditUnheard(ctx, r2PostID(t, p.b, "second"), "second, edited"); r3Code(err) != pagestore.CodeExpired {
			t.Fatalf("setup: %v", err)
		}
		p.dc.add(-30 * r3Day)
		p.tick(10 * time.Minute)
		if err := p.b.publish(t); err != nil {
			t.Fatal(err)
		}
		if n := p.days(t, 35, func() bool { return slices.Contains(r2Texts(t, p.w, p.srv, p.O, p.P), "second") }); n > 0 {
			t.Errorf("the text from before the edit came back on %d of 35 days", n)
		}
	})
	t.Run("later contact", func(t *testing.T) {
		p := r3FastPair(t)
		p.dc.add(30 * r3Day)
		if err := p.b.s.PageSetCardUnheard(ctx, "a name", "a note"); r3Code(err) != pagestore.CodeExpired {
			t.Fatalf("setup: %v", err)
		}
		p.dc.add(-30 * r3Day)
		p.tick(10 * time.Minute)
		if err := p.b.publish(t); err != nil {
			t.Fatal(err)
		}
		p.days(t, 7, func() bool { return false })
		_, P2 := pgContact(t, p.b)
		if err := p.b.publish(t); err != nil {
			t.Fatal(err)
		}
		if n := p.days(t, 28, func() bool {
			_, _, err := pgRead(t, p.srv, p.O, pages.RingPage, P2, p.w.clk.Now())
			return err != nil
		}); n > 0 {
			t.Errorf("a contact taken a week after the one wrong-clock act was shut out on %d of 28 days", n)
		}
	})
}

// r3PutOwnerBody rewrites the owner slot, as a holder of O, with edit
// applied to its body.
func r3PutOwnerBody(t *testing.T, srv *pgSrv, O [pages.KeySize]byte, now time.Time, edit func(*pages.OwnerBody)) {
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
	nb.Contacts = slices.Clone(body.Contacts)
	nb.Items = slices.Clone(body.Items)
	edit(&nb)
	sort.Slice(nb.Contacts, func(i, j int) bool { return nb.Contacts[i].ID < nb.Contacts[j].ID })
	slices.SortFunc(nb.Items, func(x, y pages.OwnerItem) int { return strings.Compare(x.ID, y.ID) })
	head, err := pages.BuildOwner(pages.OwnerInput{Owner: O, Version: o.Version + 1,
		Expiry: uint32(pagestore.RoundExpiry(now.Add(pageRoomLife).Unix())), Body: nb})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.PutHead(ctx, ow, head, o.Version+1); err != nil {
		t.Fatal(err)
	}
}

func r3NewContact(rev int64) pages.OwnerContact {
	var id pages.ContactID
	var P [pages.KeySize]byte
	rand.Read(id[:])
	rand.Read(P[:])
	return pages.OwnerContact{ID: contactKey(id), Pair: base64.RawURLEncoding.EncodeToString(P[:]), Rev: rev}
}

// TestPageR3RevisionCeilingEachKind (P1; mutants G8b, G8c, G8d): a
// contact's revision, the card's revision and a post's time in a room
// above pageRevCeiling are each refused and counted and raise no clock;
// a contact 30 days ahead is merged.
func TestPageR3RevisionCeilingEachKind(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	if err := a.s.PageSetCard(ctx, "mine", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "before"}); err != nil {
		t.Fatal(err)
	}
	O := a.owner()
	st := a.s.pg.st
	cardRev := st.self.CardRev
	high := r3NewContact(pageRevCeiling + 1)
	ahead := r3NewContact(w.clk.Now().Add(30 * r3Day).UnixMilli())
	r3PutOwnerBody(t, srv, O, w.clk.Now(), func(b *pages.OwnerBody) {
		b.Contacts = append(b.Contacts, high, ahead)
		b.Card = pageRevCeiling + 1
	})
	// A room that holds a post with a time above the ceiling, which the
	// owner slot does not list.
	rr := st.self.Rec.ring(pages.RingPage)
	T := rr.removed()
	rw := pages.RoomSigner(O, pages.RingPage, rr.Epoch, T.Hash())
	rsl := pages.SlotOf(rw.Public().(ed25519.PublicKey))
	room, err := pages.ParseRoom(srv.get(rsl, pagestore.HeadName), rsl)
	if err != nil {
		t.Fatal(err)
	}
	rb, err := room.Open(pages.RingSecret(O, pages.RingPage, rr.Epoch, T.Hash()))
	if err != nil {
		t.Fatal(err)
	}
	far := pages.Item{ID: pages.NewID(), At: pageRevCeiling/1000 + 1, Text: "from the far future"}
	first := rb.First
	first.Items = append([]pages.Item{far}, first.Items...)
	head, err := pages.BuildRoom(pages.RoomInput{Owner: O, Ring: pages.RingPage, Epoch: rr.Epoch, Removed: T, Version: room.Version + 1,
		Expiry: uint32(pagestore.RoundExpiry(w.clk.Now().Add(pageRoomLife).Unix())), First: first, Older: rb.Older})
	if err != nil {
		t.Fatal(err)
	}
	if err := (&pgConn{srv: srv}).PutHead(ctx, rw, head, room.Version+1); err != nil {
		t.Fatal(err)
	}
	w.clk.add(time.Minute)
	if err := a.publish(t); err != nil {
		t.Fatalf("the publish that reads them: %v", err)
	}
	if st.self.RefusedRevs != 3 {
		t.Errorf("refused revisions: %d, want 3 (a contact, the card, a post's time)", st.self.RefusedRevs)
	}
	if _, ok := st.contacts[high.ID]; ok {
		t.Error("a contact above the ceiling was merged")
	}
	if _, ok := st.contacts[ahead.ID]; !ok {
		t.Error("a contact 30 days ahead was not merged")
	}
	if st.self.CardRev != cardRev {
		t.Errorf("the card's revision moved to %d", st.self.CardRev)
	}
	if st.posts[far.ID] != nil {
		t.Error("a post with a time above the ceiling was merged")
	}
	if st.self.Clock > pageRevCeiling {
		t.Errorf("the hybrid clock moved to %d", st.self.Clock)
	}
}

// ---- P5: a seed from a date ahead ----

// TestPageR3SeedFromFastClockDropped (P5): a device whose first open of a
// store was signed with its date 400 days ahead (refused `expired`) seeds
// its counter again once the date is right, so its sibling writes there.
func TestPageR3SeedFromFastClockDropped(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a, b := w.device(), w.device()
	ctx := context.Background()
	if err := pfxEnsure(t, a); err != nil {
		t.Fatal(err)
	}
	a.tell(t, b)
	dc, tick := r3OwnClock(t, w, a)
	dc.add(400 * r3Day)
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); r3Code(err) != pagestore.CodeExpired {
		t.Fatalf("setup: the store's answer to an open signed 400 days ahead: %v", err)
	}
	for _, ps := range a.s.pg.st.stores {
		if ps.Seq != 0 {
			t.Errorf("the seed of a refused open was kept: %d", ps.Seq)
		}
	}
	dc.add(-400 * r3Day)
	tick(10 * time.Minute)
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "from a"}); err != nil {
		t.Fatal(err)
	}
	a.tell(t, b)
	if err := b.publish(t); err != nil {
		t.Errorf("the sibling's first publish: %v", err)
	}
	for day := 1; day <= 3; day++ {
		tick(r3Day)
		if err := pfxRefresh(t, a); err != nil {
			t.Fatal(err)
		}
		a.tell(t, b)
		if err := pfxRefresh(t, b); err != nil {
			t.Errorf("the sibling's refresh, day %d: %v", day, err)
		}
	}
	if _, err := b.s.PagePost(ctx, PagePostInput{Text: "from b"}); err != nil {
		t.Errorf("the sibling's post: %v", err)
	}
}

// ---- P2: one version line across stores ----

// TestPageR3ReaderTakesHealedStore (P2): after a store is restored from a
// backup ten days old and healed, a reader who read the page the day
// before takes it at once (slice 1's rule, as written).
func TestPageR3ReaderTakesHealedStore(t *testing.T) {
	w := newPgWorld(t)
	d := r3DiskStore(t, w)
	srv := d.srv
	a := w.device()
	_, P := pgContact(t, a)
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	O := a.owner()
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "before the backup"}); err != nil {
		t.Fatal(err)
	}
	backup := d.backup(t)
	for day := 1; day <= 10; day++ {
		w.clk.add(r3Day)
		if err := pfxRefresh(t, a); err != nil {
			t.Fatal(err)
		}
		if _, err := a.s.PagePost(ctx, PagePostInput{Text: fmt.Sprint("day ", day)}); err != nil {
			t.Fatal(err)
		}
		if day%3 == 0 {
			pgContact(t, a)
			if err := a.publish(t); err != nil {
				t.Fatal(err)
			}
		}
	}
	pg, err := r3Read(t, srv, O, P, w.clk.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := pg.Seen
	d.restore(t, backup)
	w.clk.add(time.Hour)
	if err := a.publish(t); err != nil {
		t.Fatalf("the heal: %v", err)
	}
	pg2, err := r3Read(t, srv, O, P, w.clk.Now(), &seen)
	if err != nil {
		t.Fatalf("the reader that saw door %d, room %d refuses the healed store: %v", seen.DoorVersion, seen.RoomVersion, err)
	}
	if !slices.Contains(pgTexts(pg2), "day 10") {
		t.Errorf("the healed store serves %v", pgTexts(pg2))
	}
}

// TestPageR3ReaderFailoverToSecondStore (P2, §6.3): a second store that was
// out of reach while the door changed three times climbs back to the
// first's version, so a reader of the first takes the second.
func TestPageR3ReaderFailoverToSecondStore(t *testing.T) {
	w := newPgWorld(t)
	s1, s2 := w.store(), w.store()
	a := w.device()
	_, P := pgContact(t, a)
	ctx := context.Background()
	for _, srv := range []*pgSrv{s1, s2} {
		if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
			t.Fatal(err)
		}
	}
	O := a.owner()
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "on both"}); err != nil {
		t.Fatal(err)
	}
	s2.down = true
	for i := 0; i < 3; i++ {
		w.clk.add(time.Hour)
		pgContact(t, a)
		_ = a.publish(t)
	}
	s2.down = false
	w.clk.add(time.Hour)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	pg1, err := r3Read(t, s1, O, P, w.clk.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := pg1.Seen
	if _, err := r3Read(t, s2, O, P, w.clk.Now(), &seen); err != nil {
		t.Fatalf("a reader of store 1 refuses store 2: %v", err)
	}
	// And they stay in step, with no climb in step: a week of posts moves
	// the room's version by about one a post, not two.
	before := seen.RoomVersion
	for day := 1; day <= 7; day++ {
		w.clk.add(r3Day)
		if err := pfxRefresh(t, a); err != nil {
			t.Fatal(err)
		}
		if _, err := a.s.PagePost(ctx, PagePostInput{Text: fmt.Sprint("later ", day)}); err != nil {
			t.Fatal(err)
		}
		pg, err := r3Read(t, s1, O, P, w.clk.Now(), &seen)
		if err != nil {
			t.Fatal(err)
		}
		seen = pg.Seen
		if _, err := r3Read(t, s2, O, P, w.clk.Now(), &seen); err != nil {
			t.Errorf("day %d: store 2 refused: %v", day, err)
		}
	}
	if grew := seen.RoomVersion - before; grew > 7+2 {
		t.Errorf("a week of seven posts moved the room %d versions: the two stores climb each other", grew)
	}
}

// TestPageR3LostHeadClimbsBack (P2): a store that was out of reach while
// the room changed more often than one session's climb, and then lost the
// room's head, takes it back at its own next version (the store keeps the
// slot's version) and climbs over the next sessions until a reader of the
// other store takes it; no session is refused.
func TestPageR3LostHeadClimbsBack(t *testing.T) {
	w := newPgWorld(t)
	s1, s2 := w.store(), w.store()
	a := w.device()
	_, P := pgContact(t, a)
	ctx := context.Background()
	for _, srv := range []*pgSrv{s1, s2} {
		if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
			t.Fatal(err)
		}
	}
	O := a.owner()
	s2.down = true
	for i := 0; i < 2*pageClimbMax; i++ {
		w.clk.add(time.Minute)
		_, _ = a.s.PagePost(ctx, PagePostInput{Text: fmt.Sprint("post ", i)})
	}
	rr := a.s.pg.st.self.Rec.ring(pages.RingPage)
	rw := pages.RoomSigner(O, pages.RingPage, rr.Epoch, rr.removed().Hash())
	big := uint64(w.clk.Now().UnixMilli()) + 10_000_000
	if err := (&pgConn{srv: s2}).Drop(ctx, rw, big); err != nil {
		t.Fatal(err)
	}
	s2.down = false
	pg1, err := r3Read(t, s1, O, P, w.clk.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := pg1.Seen
	for session := 1; ; session++ {
		if session > 3 {
			t.Fatalf("store 2 not back above room %d in three sessions", seen.RoomVersion)
		}
		w.clk.add(time.Hour)
		if err := a.publish(t); err != nil {
			t.Fatalf("session %d: %v", session, err)
		}
		if _, err := r3Read(t, s2, O, P, w.clk.Now(), &seen); err == nil {
			break
		}
	}
}

// TestPageR3ClimbBounded (P2): a store restored far behind climbs at most
// pageClimbMax extra puts a session; the rest goes on at the next, until
// a reader who saw the newest page takes it.
func TestPageR3ClimbBounded(t *testing.T) {
	w := newPgWorld(t)
	d := r3DiskStore(t, w)
	srv := d.srv
	a := w.device()
	_, P := pgContact(t, a)
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	O := a.owner()
	backup := d.backup(t)
	for i := 0; i < 40; i++ {
		w.clk.add(time.Minute)
		if _, err := a.s.PagePost(ctx, PagePostInput{Text: fmt.Sprint("post ", i)}); err != nil {
			t.Fatal(err)
		}
	}
	pg, err := r3Read(t, srv, O, P, w.clk.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := pg.Seen
	d.restore(t, backup)
	heads := 0
	srv.seen = func(verb string, _ ed25519.PublicKey, body []byte) {
		if verb == pagestore.VerbPut && isHead(body) {
			heads++
		}
	}
	sessions := 0
	for {
		sessions++
		if sessions > 5 {
			t.Fatal("not climbed in five sessions")
		}
		heads = 0
		w.clk.add(time.Hour)
		if err := a.publish(t); err != nil {
			t.Fatalf("session %d: %v", sessions, err)
		}
		// Five heads at most are due in a session (two rooms, two doors, the
		// owner slot), each once, besides the climb.
		if heads > 5+pageClimbMax {
			t.Errorf("session %d put %d heads", sessions, heads)
		}
		if _, err := r3Read(t, srv, O, P, w.clk.Now(), &seen); err == nil {
			break
		}
	}
	if sessions < 3 {
		t.Errorf("a climb of about 40 versions took %d sessions, not bounded", sessions)
	}
}

// TestPageR3RoomAfterWipeAboveSeen (P2, rooms after a wipe): a wiped store
// opened again with a new code gets every head at or above what readers
// saw, rooms included (only doors had a floor), in the first session: the
// room is more versions ahead than one session's climb.
func TestPageR3RoomAfterWipeAboveSeen(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	_, P := pgContact(t, a)
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	O := a.owner()
	for i := 0; i < 2*pageClimbMax; i++ {
		w.clk.add(time.Minute)
		if _, err := a.s.PagePost(ctx, PagePostInput{Text: fmt.Sprint("post ", i)}); err != nil {
			t.Fatal(err)
		}
	}
	pg, err := r3Read(t, srv, O, P, w.clk.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := pg.Seen
	srv.wipe()
	w.clk.add(time.Hour)
	_ = a.publish(t) // finds the allocation gone: wants a code
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	if _, err := r3Read(t, srv, O, P, w.clk.Now(), &seen); err != nil {
		t.Errorf("after the wipe and a new code, a reader that saw room %d refuses the page: %v", seen.RoomVersion, err)
	}
}

// ---- P3: the losing page of a fork leaves its store ----

// TestPageR3ForkLoserDropped (P3): after a fork settles, the losing page's
// slots are dropped on its store at the next publish, so a post erased
// after the merge is not served there under the old key, and its picture
// is gone.
func TestPageR3ForkLoserDropped(t *testing.T) {
	w := newPgWorld(t)
	sA, sB := w.store(), w.store()
	a, b := w.device(), w.device()
	ctx := context.Background()
	if err := b.s.PageAddStore(ctx, sB.path, sB.code()); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.PagePost(ctx, PagePostInput{Text: "on the phone's page"}); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.outbox = nil
	b.mu.Unlock()
	w.clk.add(time.Hour)
	say := a.s.pg.say
	a.s.pg.say = func(pageSay) {}
	if err := a.s.PageAddStore(ctx, sA.path, sA.code()); err != nil {
		t.Fatal(err)
	}
	a.s.pg.say = say
	_, Pa := pgContact(t, a)
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "on the desktop's page", Pictures: [][]byte{pgJPEG(t, 300, 200)}}); err != nil {
		t.Fatal(err)
	}
	aO := a.owner()
	pic := a.s.pg.st.posts[r2PostID(t, a, "on the desktop's page")].Item.Media[0].Blob
	bslot := pages.SlotOf(pages.BlobSigner(aO).Public().(ed25519.PublicKey))
	if got := r2Texts(t, w, sA, aO, Pa); !slices.Equal(got, []string{"on the desktop's page"}) {
		t.Fatalf("setup: the desktop's contact reads %v", got)
	}
	if r2Pump(t, a, b, 6) < 0 {
		t.Fatal("not quiet after the fork")
	}
	if a.owner() == aO {
		t.Fatal("setup: the desktop's page won")
	}
	var rooms []pages.Slot
	for _, ps := range a.s.pg.st.stores {
		for _, l := range ps.Lost {
			for _, r := range l.Rooms {
				T, err := pages.DecodeRemoved(r.Removed)
				if err != nil {
					t.Fatal(err)
				}
				rw := pages.RoomSigner(aO, r.Ring, r.Epoch, T.Hash())
				rooms = append(rooms, pages.SlotOf(rw.Public().(ed25519.PublicKey)))
			}
		}
	}
	if len(rooms) == 0 {
		t.Fatal("setup: no room of the losing page listed for drop")
	}
	w.clk.add(time.Hour)
	_ = a.publish(t)
	for _, sl := range rooms {
		if sA.get(sl, pagestore.HeadName) != nil {
			t.Error("a room of the losing page is still on its store")
		}
	}
	for _, ps := range a.s.pg.st.stores {
		if len(ps.Lost) != 0 {
			t.Errorf("store %s still holds a losing page to drop", ps.Path)
		}
	}
	if got := r2Texts(t, w, sA, aO, Pa); len(got) != 0 && !strings.HasPrefix(got[0], "<reader:") {
		t.Errorf("after the merge, the losing page is still served on its store: %v", got)
	}
	if sA.get(bslot, pic) != nil {
		t.Error("the losing page's picture is still on its store")
	}
	if slices.Contains(a.posts(t), "on the desktop's page") {
		if err := a.s.PageErase(ctx, r2PostID(t, a, "on the desktop's page")); err != nil {
			t.Logf("the erase: %v", err)
		}
	}
	for day := 1; day <= 3; day++ {
		w.clk.add(r3Day)
		_ = pfxRefresh(t, a)
		if got := r2Texts(t, w, sA, aO, Pa); slices.Contains(got, "on the desktop's page") {
			t.Errorf("day %d: the erased post is served on the losing page's store", day)
		}
	}
}

// ---- P4: own reads ----

// TestPageR3HeldChunksNotReadAgain (P4): a device does not read again an
// older chunk it holds by name: a long page (156 posts, 300,000 letters)
// reads well under 360 KB of its own a session.
func TestPageR3HeldChunksNotReadAgain(t *testing.T) {
	w, srv, a, b := pgPair(t)
	ctx := context.Background()
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("abcdefghijklmnopqrstuvwxyz", 77)[:2000]
	for i := 0; i < 150; i++ {
		w.clk.add(time.Minute)
		if _, err := a.s.PagePost(ctx, PagePostInput{Text: fmt.Sprint(i, " ", long)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.publish(t); err != nil { // b reads the chunks once
		t.Fatal(err)
	}
	var n int
	var size int64
	// What the store sends: an object at most the read's max (a held
	// chunk's presence read, max 1, gets its size only: fix round 4a r4, Q3).
	srv.gets = func(sl pages.Slot, name string, max int64) {
		n++
		if l := int64(len(srv.get(sl, name))); l <= max {
			size += l
		}
	}
	w.clk.add(r3Day)
	if err := pfxRefresh(t, b); err != nil {
		t.Fatal(err)
	}
	t.Logf("a long page, a daily refresh of the sibling: %d own reads, %d bytes", n, size)
	if size >= 360_000 {
		t.Errorf("a session of a long page read %d bytes of its own", size)
	}
	if size > 100_000 {
		t.Errorf("a session read %d bytes: older chunks it holds were read again", size)
	}
}

// TestPageR3OwnPartSpentSiblingErases (P4, M1): another page on the store
// reads its own head in a loop until the own part refuses it; the device
// that did not write last still reads its own heads from its floor and
// its erase reaches the store that day.
func TestPageR3OwnPartSpentSiblingErases(t *testing.T) {
	w := newPgWorld(t)
	srv := &pgSrv{t: t, clk: w.clk, node: newPgID(t)}
	srv.path = fmt.Sprintf("/p2p/%s/p2p-circuit/p2p/%s", newPgID(t), srv.node)
	st, err := pagestore.Open(pagestore.Config{Dir: t.TempDir(), MaxDisk: 64 * pagestore.AllocBytes, DailyBytes: 40e6, Now: w.clk.Now, Getenv: pgOn}, []byte(srv.node))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	srv.st = st
	w.stores[srv.path] = srv
	a, b := w.device(), w.device()
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	_, P := pgContact(t, a)
	for i := 0; i < 3; i++ {
		w.clk.add(time.Minute)
		if _, err := a.s.PagePost(ctx, PagePostInput{Text: fmt.Sprint("post ", i)}); err != nil {
			t.Fatal(err)
		}
	}
	a.tell(t, b)
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	// Another account's page on the same store.
	w2 := &pgWorld{t: t, clk: w.clk, stores: map[string]*pgSrv{srv.path: srv}}
	c := w2.device()
	if err := c.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.s.PagePost(ctx, PagePostInput{Text: strings.Repeat("x", 4000)}); err != nil {
		t.Fatal(err)
	}
	ow := pages.OwnerSigner(c.owner())
	conn := &pgConn{srv: srv}
	reads := 0
	for ; reads < 100000; reads++ {
		if _, err := conn.GetOwn(ctx, ow, pagestore.HeadName, 1<<20); err != nil {
			if r3Code(err) != pagestore.CodeBusy {
				t.Fatal(err)
			}
			break
		}
	}
	if reads == 100000 {
		t.Fatal("setup: the other page's own reads were never refused")
	}
	w.clk.add(time.Hour)
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "a wrote last"}); err != nil {
		t.Fatalf("the device that wrote last: %v", err)
	}
	w.clk.add(time.Hour)
	if err := b.s.PageErase(ctx, r2PostID(t, b, "post 0")); err != nil {
		t.Errorf("with the own part spent by another page, the sibling's erase: %v", err)
	}
	if got := r2Texts(t, w, srv, a.owner(), P); slices.Contains(got, "post 0") {
		t.Errorf("the contact still reads the erased post: %v", got)
	}
}

// ---- P7: the Rollback flag clears ----

// TestPageR3RollbackFlagClears (P7): a store restored from a backup is
// flagged and healed; the next session reads back every head at what was
// put, and the flag clears.
func TestPageR3RollbackFlagClears(t *testing.T) {
	w := newPgWorld(t)
	d := r3DiskStore(t, w)
	srv := d.srv
	a := w.device()
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	backup := d.backup(t)
	w.clk.add(time.Minute)
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "after the backup"}); err != nil {
		t.Fatal(err)
	}
	d.restore(t, backup)
	w.clk.add(time.Hour)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	flagged := func() bool {
		for _, v := range r2Stores(t, a) {
			if v.Rollback {
				return true
			}
		}
		return false
	}
	if !flagged() {
		t.Fatal("the restored store was not flagged")
	}
	w.clk.add(time.Hour)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if flagged() {
		t.Error("healed and read back right, the store is still flagged")
	}
}

// ---- mutants of round 2 that survived the fix check ----

// TestPageR3StoreTwoPathsLowest (G3b): one store named by two paths is
// listed by the lowest, whichever was heard first.
func TestPageR3StoreTwoPathsLowest(t *testing.T) {
	node := newPgID(t).String()
	r1, r2 := newPgID(t).String(), newPgID(t).String()
	lo, hi := "/p2p/"+r1+"/p2p-circuit/p2p/"+node, "/p2p/"+r2+"/p2p-circuit/p2p/"+node
	if hi < lo {
		lo, hi = hi, lo
	}
	for _, in := range [][]string{{hi, lo}, {lo, hi}} {
		if got := canonStores(in); !slices.Equal(got, []string{lo}) {
			t.Errorf("canonStores(%v) = %v, want the lowest path", in, got)
		}
	}
	// In a record: this device holds the store by the higher path and hears
	// the lower.
	w := newPgWorld(t)
	a := w.device()
	if err := pfxEnsure(t, a); err != nil {
		t.Fatal(err)
	}
	done, err := a.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	id, _ := pageStoreID(hi)
	a.s.pg.st.stores[id] = newPageStore(hi)
	a.s.pageAddStores(nil)
	in := a.s.pg.st.self.Rec.clone()
	done()
	in.Stores = []string{lo}
	if err := a.s.applyPageRecord(in); err != nil {
		t.Fatal(err)
	}
	if got := a.s.pg.st.self.Rec.Stores; !slices.Equal(got, []string{lo}) {
		t.Errorf("the record lists %v, want the lowest path %s", got, lo)
	}
}

func r3Keys(n int) [][]byte {
	var out [][]byte
	for i := 0; i < n; i++ {
		k := make([]byte, pages.KeySize)
		rand.Read(k)
		out = append(out, k)
	}
	slices.SortFunc(out, bytes.Compare)
	return out
}

// TestPageR3RecordFromOldBuildIsCanonical (G3e): a record in another order
// (a round-1 build kept lists as heard, duplicates included) that holds
// nothing new is not answered, and a device that takes it as its first
// record keeps it in its one form.
func TestPageR3RecordFromOldBuildIsCanonical(t *testing.T) {
	w := newPgWorld(t)
	a := w.device()
	if err := pfxEnsure(t, a); err != nil {
		t.Fatal(err)
	}
	k := r3Keys(3)
	done, err := a.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	for _, ring := range pageRings {
		a.s.pg.st.self.Rec.ring(ring).Replaced = slices.Clone(k)
	}
	in := a.s.pg.st.self.Rec.clone()
	done()
	for i := range in.Rings {
		in.Rings[i].Replaced = [][]byte{k[2], k[0], k[1], k[0]}
	}
	a.mu.Lock()
	a.outbox = nil
	a.mu.Unlock()
	if err := a.s.applyPageRecord(in.clone()); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	n := len(a.outbox)
	a.mu.Unlock()
	if n != 0 {
		t.Errorf("a record that holds nothing new, in another order, was answered %d times", n)
	}
	// A fresh device takes it as its first record.
	b := w.device()
	if err := b.s.applyPageRecord(in.clone()); err != nil {
		t.Fatal(err)
	}
	for _, rr := range b.s.pg.st.self.Rec.Rings {
		if !slices.EqualFunc(rr.Replaced, k, bytes.Equal) {
			t.Errorf("the first record taken keeps replaced keys out of their one form: %d keys", len(rr.Replaced))
		}
	}
}

// TestPageR3OwnOldRecordCanonical (G3f): a device whose own record was kept
// by a round-1 build (lists in arrival order) does not answer a record
// that is the same in its one form, and holds its own in that form after.
func TestPageR3OwnOldRecordCanonical(t *testing.T) {
	w := newPgWorld(t)
	a := w.device()
	if err := pfxEnsure(t, a); err != nil {
		t.Fatal(err)
	}
	k := r3Keys(3)
	done, err := a.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	in := a.s.pg.st.self.Rec.clone()
	for _, ring := range pageRings {
		a.s.pg.st.self.Rec.ring(ring).Replaced = [][]byte{k[1], k[2], k[0]}
	}
	if err := a.s.pageSave(); err != nil {
		t.Fatal(err)
	}
	done()
	for i := range in.Rings {
		in.Rings[i].Replaced = slices.Clone(k)
	}
	a.mu.Lock()
	a.outbox = nil
	a.mu.Unlock()
	if err := a.s.applyPageRecord(in); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	n := len(a.outbox)
	a.mu.Unlock()
	if n != 0 {
		t.Errorf("a record equal to this device's own in its one form was answered %d times", n)
	}
	for _, rr := range a.s.pg.st.self.Rec.Rings {
		if !slices.EqualFunc(rr.Replaced, k, bytes.Equal) {
			t.Error("this device's own record is not in its one form")
		}
	}
}
