package app

// Social slice 4a, fix round 4: the tests of FIXCHECK-4a-r3.md's Q1 and
// Q3 and of its test gaps (the fork drop, the Rollback flag's clear
// conditions). In process, no listener, no network, no Social switch in
// the process env: page_test.go's world.

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

// r4Hook changes what one device's write sessions get back from a store:
// a Drop or an own read may be answered by the hook instead.
type r4Hook struct {
	drop   func(k ed25519.PublicKey) error
	getOwn func(sl pages.Slot, name string) error
}

type r4Dev struct {
	pgDev
	h *r4Hook
}

func (d r4Dev) OpenWrite(ctx context.Context) (pageConn, error) {
	c, err := d.pgDev.OpenWrite(ctx)
	if err != nil {
		return nil, err
	}
	return r4Conn{c.(*pgConn), d.h}, nil
}

type r4Conn struct {
	*pgConn
	h *r4Hook
}

func (c r4Conn) Drop(ctx context.Context, k ed25519.PrivateKey, v uint64) error {
	if c.h.drop != nil {
		if err := c.h.drop(k.Public().(ed25519.PublicKey)); err != nil {
			return err
		}
	}
	return c.pgConn.Drop(ctx, k, v)
}

func (c r4Conn) GetOwn(ctx context.Context, k ed25519.PrivateKey, name string, max int64) ([]byte, error) {
	if c.h.getOwn != nil {
		if err := c.h.getOwn(pages.SlotOf(k.Public().(ed25519.PublicKey)), name); err != nil {
			return nil, err
		}
	}
	return c.pgConn.GetOwn(ctx, k, name, max)
}

// r4Hooked routes d's sessions through h.
func r4Hooked(w *pgWorld, d *pgDevice, h *r4Hook) {
	d.s.pg.device = func(path string) (pageDevice, error) {
		srv := w.stores[path]
		if srv == nil {
			return nil, fmt.Errorf("no such store")
		}
		return r4Dev{pgDev{srv}, h}, nil
	}
}

func r4Slot(k ed25519.PrivateKey) pages.Slot { return pages.SlotOf(k.Public().(ed25519.PublicKey)) }

// ---- Q1: the clock follows a revision only up to pageRevMerge ----

// TestPageR4CeilingEdgeHoldsDevices (Q1; the checker's
// TestFc3CeilingEdgeSplitsDevices): a revision written at the ceiling by
// a holder of O is merged, but raises no device's clock past
// pageRevMerge, so the next erase is merged by the sibling and the post
// does not come back.
func TestPageR4CeilingEdgeHoldsDevices(t *testing.T) {
	w, srv, a, b := pgPair(t)
	pgContact(t, a)
	ctx := context.Background()
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	id, err := a.s.PagePost(ctx, PagePostInput{Text: "to erase"})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	w.clk.add(time.Minute)
	edge := r2PutOwnerItem(t, srv, a.owner(), pageRevCeiling, w.clk.Now())
	w.clk.add(time.Minute)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*pgDevice{a, b} {
		st := d.s.pg.st
		if st.self.Clock > pageRevMerge {
			t.Errorf("a revision at the ceiling moved a clock to %d, above pageRevMerge %d", st.self.Clock, pageRevMerge)
		}
		if st.gone[edge] == nil {
			t.Error("the erase at the ceiling was not merged")
		}
		if st.self.RefusedRevs != 0 {
			t.Errorf("refused %d revisions at the ceiling", st.self.RefusedRevs)
		}
	}
	w.clk.add(time.Minute)
	if err := a.s.PageErase(ctx, id); err != nil {
		t.Fatal(err)
	}
	w.clk.add(time.Minute)
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	if b.s.pg.st.posts[id] != nil {
		t.Errorf("after one revision at the ceiling, the sibling refuses the erase (refused %d revisions)", b.s.pg.st.self.RefusedRevs)
	}
	w.clk.add(time.Minute)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if a.s.pg.st.posts[id] != nil {
		t.Error("the device that erased holds the post again")
	}
	// An edit made after it is merged by the sibling too.
	id2, err := b.s.PagePost(ctx, PagePostInput{Text: "before"})
	if err != nil {
		t.Fatal(err)
	}
	w.clk.add(time.Minute)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if err := a.s.PageEdit(ctx, id2, "after"); err != nil {
		t.Fatal(err)
	}
	w.clk.add(time.Minute)
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	if p := b.s.pg.st.posts[id2]; p == nil || p.Item.Text != "after" {
		t.Errorf("the sibling did not take an edit made after the revision at the ceiling: %+v", p)
	}
	if b.s.pg.st.self.RefusedRevs != 0 {
		t.Errorf("the sibling refused %d revisions", b.s.pg.st.self.RefusedRevs)
	}
}

// ---- Q3: a chunk the store lost is put again at the next publish ----

// TestPageR4LostChunkPutAtNextPublish (Q3; the checker's
// TestFc3LostChunkWaitsForWeeklyPut): a store that lost one older chunk
// of a long room has it again after the next publish, and a reader
// assembles the page; the chunk was not read (only its presence asked).
func TestPageR4LostChunkPutAtNextPublish(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	_, P := pgContact(t, a)
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	O := a.owner()
	text := strings.Repeat("x", pages.MaxText-16)
	for i := 0; i < 50; i++ {
		w.clk.add(time.Minute)
		if _, err := a.s.PagePost(ctx, PagePostInput{Text: fmt.Sprintf("%03d %s", i, text)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r3Read(t, srv, O, P, w.clk.Now(), nil); err != nil {
		t.Fatalf("setup read: %v", err)
	}
	rr := a.s.pg.st.self.Rec.ring(pages.RingPage)
	rw := pages.RoomSigner(O, pages.RingPage, rr.Epoch, rr.removed().Hash())
	var name string
	for _, x := range a.s.pg.st.stores {
		for key := range x.Objs {
			if sl, n, _ := cutSlash(key); sl == slotHex(rw) {
				name = n
			}
		}
	}
	if name == "" {
		t.Fatal("setup: no older chunk")
	}
	big := uint64(w.clk.Now().UnixMilli()) + 10_000_000
	if err := (&pgConn{srv: srv}).Del(ctx, rw, name, big); err != nil {
		t.Fatalf("setup: delete a chunk: %v", err)
	}
	if _, err := r3Read(t, srv, O, P, w.clk.Now(), nil); err == nil {
		t.Fatal("setup: the reader still assembles the page")
	}
	var full int
	srv.gets = func(sl pages.Slot, n string, max int64) {
		if sl == r4Slot(rw) && n != pagestore.HeadName && max > 1 {
			full++
		}
	}
	w.clk.add(time.Hour)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if _, err := r3Read(t, srv, O, P, w.clk.Now(), nil); err != nil {
		t.Errorf("after the next publish a reader still cannot assemble the page: %v", err)
	}
	if srv.get(r4Slot(rw), name) == nil {
		t.Error("the lost chunk was not put again")
	}
	if full != 0 {
		t.Errorf("%d older chunks the device holds were read again", full)
	}
}

// ---- The fork drop (L2, L5, L6) ----

// r4Fork makes a fork that the desktop a loses (TestPageR3ForkLoserDropped's
// setup): the losing page aO has every slot on sA and is listed for drop.
func r4Fork(t *testing.T) (w *pgWorld, sA *pgSrv, a *pgDevice, aO [pages.KeySize]byte) {
	w = newPgWorld(t)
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
	pgContact(t, a)
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "on the desktop's page", Pictures: [][]byte{pgJPEG(t, 300, 200)}}); err != nil {
		t.Fatal(err)
	}
	aO = a.owner()
	if r2Pump(t, a, b, 6) < 0 {
		t.Fatal("not quiet after the fork")
	}
	if a.owner() == aO {
		t.Fatal("setup: the desktop's page won")
	}
	return w, sA, a, aO
}

// r4LosingHeads are the losing page's owner slot and doors, each with
// whether sA still serves its head.
func r4LosingHeads(sA *pgSrv, aO [pages.KeySize]byte) map[string]bool {
	out := map[string]bool{"owner slot": sA.get(r4Slot(pages.OwnerSigner(aO)), pagestore.HeadName) != nil}
	for _, ring := range pageRings {
		out[fmt.Sprint("door ", ring)] = sA.get(r4Slot(pages.DoorSigner(aO, ring)), pagestore.HeadName) != nil
	}
	return out
}

func r4Lost(a *pgDevice) int {
	n := 0
	for _, ps := range a.s.pg.st.stores {
		n += len(ps.Lost)
	}
	return n
}

// TestPageR4ForkLoserOwnerAndDoorsDropped (L5, L6): the losing page's
// owner slot and both doors are dropped from its store, not only its rooms
// and pictures.
func TestPageR4ForkLoserOwnerAndDoorsDropped(t *testing.T) {
	w, sA, a, aO := r4Fork(t)
	if r4Lost(a) == 0 {
		t.Fatal("setup: the losing page is not listed for drop")
	}
	before := r4LosingHeads(sA, aO)
	for k, on := range before {
		if !on {
			t.Fatalf("setup: the losing page's %s is not on its store", k)
		}
	}
	w.clk.add(time.Hour)
	_ = a.publish(t)
	for k, on := range r4LosingHeads(sA, aO) {
		if on {
			t.Errorf("the losing page's %s is still on its store", k)
		}
	}
	if r4Lost(a) != 0 {
		t.Error("the drop is still listed")
	}
}

// TestPageR4ForkLoserDropRetried (L2): a drop the store does not take now
// (busy) leaves the losing page listed, and the next publish drops it.
func TestPageR4ForkLoserDropRetried(t *testing.T) {
	w, sA, a, aO := r4Fork(t)
	if r4Lost(a) == 0 {
		t.Fatal("setup: the losing page is not listed for drop")
	}
	ownerPub := pages.OwnerSigner(aO).Public().(ed25519.PublicKey)
	h := &r4Hook{drop: func(k ed25519.PublicKey) error {
		if k.Equal(ownerPub) {
			return &pagestore.WriterError{Code: pagestore.CodeBusy}
		}
		return nil
	}}
	r4Hooked(w, a, h)
	w.clk.add(time.Hour)
	if err := a.publish(t); err == nil {
		t.Error("a failed drop was not reported")
	}
	if r4Lost(a) == 0 {
		t.Fatal("a drop the store did not take is no longer listed: it will never be tried again")
	}
	if !r4LosingHeads(sA, aO)["owner slot"] {
		t.Fatal("setup: the busy drop dropped the owner slot")
	}
	h.drop = nil
	w.clk.add(time.Hour)
	_ = a.publish(t)
	if r4LosingHeads(sA, aO)["owner slot"] {
		t.Error("the next publish did not drop the losing page's owner slot")
	}
	if r4Lost(a) != 0 {
		t.Error("the drop is still listed after it was taken")
	}
}

// ---- The Rollback flag's clear conditions (R3, R4, R5) ----

// TestPageR4RollbackFlagHolds (R3, R4, R5): a flagged store does not
// clear in a session that finds one of this device's heads missing, or
// one it could not read (busy), or reads no head at all; the session
// after, with every head read back right, clears it.
func TestPageR4RollbackFlagHolds(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(srv *pgSrv, h *r4Hook, O [pages.KeySize]byte)
	}{
		{"a head missing", func(srv *pgSrv, h *r4Hook, O [pages.KeySize]byte) {
			door := r4Slot(pages.DoorSigner(O, pages.RingPage))
			h.getOwn = func(sl pages.Slot, name string) error {
				if sl == door && name == pagestore.HeadName {
					return pagestore.ErrAbsent
				}
				return nil
			}
		}},
		{"a head not read (busy)", func(srv *pgSrv, h *r4Hook, O [pages.KeySize]byte) {
			door := r4Slot(pages.DoorSigner(O, pages.RingPage))
			srv.busy = func(sl pages.Slot, name string) bool { return sl == door && name == pagestore.HeadName }
		}},
		{"no head read", func(srv *pgSrv, h *r4Hook, O [pages.KeySize]byte) {
			srv.lie = func(sl pages.Slot, name string) []byte {
				if name == pagestore.HeadName {
					return []byte("not a head")
				}
				return nil
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
				return slices.ContainsFunc(r2Stores(t, a), func(v PageStoreView) bool { return v.Rollback })
			}
			if !flagged() {
				t.Fatal("setup: the restored store was not flagged")
			}
			h := &r4Hook{}
			r4Hooked(w, a, h)
			srv = w.stores[srv.path]
			tc.set(srv, h, a.owner())
			w.clk.add(time.Hour)
			_ = a.publish(t)
			if !flagged() {
				t.Errorf("%s: the flag cleared", tc.name)
			}
			h.getOwn, srv.busy, srv.lie = nil, nil, nil
			for i := 0; i < 2; i++ {
				w.clk.add(time.Hour)
				_ = a.publish(t)
			}
			if flagged() {
				t.Error("read back right afterwards, the store is still flagged")
			}
		})
	}
}

// ---- The kept erase time, to the day ----

// TestPageR4ErasedKeptToTheDay: an erase is kept, here and in the owner
// slot, at its UTC day, not its millisecond, and a sibling learns it so.
func TestPageR4ErasedKeptToTheDay(t *testing.T) {
	w, _, a, b := pgPair(t)
	ctx := context.Background()
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	w.clk.add(5*time.Hour + 7*time.Minute + 3*time.Second)
	id, err := a.s.PagePost(ctx, PagePostInput{Text: "to erase"})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	w.clk.add(time.Minute)
	if err := a.s.PageErase(ctx, id); err != nil {
		t.Fatal(err)
	}
	w.clk.add(time.Minute)
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	for i, d := range []*pgDevice{a, b} {
		g := d.s.pg.st.gone[id]
		if g == nil {
			t.Fatalf("device %d: no erase kept", i)
		}
		if g.Rev%86_400_000 != 0 || g.At%86_400 != 0 {
			t.Errorf("device %d keeps the erase at %d ms (at %d s), not its day", i, g.Rev, g.At)
		}
		if d.s.pg.st.posts[id] != nil {
			t.Errorf("device %d holds the erased post", i)
		}
	}
}

// TestPageR4EditAboveMergeLine (Q1): the card written high by a holder of
// O (between pageRevMerge and the ceiling, and at the ceiling) can still be
// edited: the edit is above it, or ties at the ceiling, so every device
// ends on one card; no sibling refuses it, and no clock passes
// pageRevMerge.
func TestPageR4EditAboveMergeLine(t *testing.T) {
	for _, rev := range []int64{pageRevCeiling - 10, pageRevCeiling} {
		t.Run(fmt.Sprint(rev), func(t *testing.T) {
			w, srv, a, b := pgPair(t)
			ctx := context.Background()
			if err := a.s.PageSetCard(ctx, "first", ""); err != nil {
				t.Fatal(err)
			}
			if err := b.publish(t); err != nil {
				t.Fatal(err)
			}
			w.clk.add(time.Minute)
			r3PutOwnerBody(t, srv, a.owner(), w.clk.Now(), func(o *pages.OwnerBody) { o.Card = rev })
			for _, d := range []*pgDevice{a, b} {
				w.clk.add(time.Minute)
				if err := d.publish(t); err != nil {
					t.Fatal(err)
				}
				if d.s.pg.st.self.CardRev != rev {
					t.Fatalf("setup: the card's revision %d, want %d", d.s.pg.st.self.CardRev, rev)
				}
			}
			w.clk.add(time.Minute)
			if err := a.s.PageSetCard(ctx, "second", ""); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				for _, d := range []*pgDevice{b, a} {
					w.clk.add(time.Minute)
					if err := d.publish(t); err != nil {
						t.Fatal(err)
					}
				}
			}
			ca, cb := a.s.pg.st.self.Card, b.s.pg.st.self.Card
			if ca == nil || cb == nil || ca.Name != cb.Name {
				t.Errorf("the devices hold two cards: %+v, %+v", ca, cb)
			}
			if rev < pageRevCeiling && (cb == nil || cb.Name != "second") {
				t.Errorf("the edit of a card below the ceiling lost: %+v", cb)
			}
			for i, d := range []*pgDevice{a, b} {
				st := d.s.pg.st
				if st.self.Clock > pageRevMerge+100 { // a step for each own act, no more
					t.Errorf("device %d: clock %d, past pageRevMerge by more than its acts", i, st.self.Clock)
				}
				if st.self.RefusedRevs != 0 {
					t.Errorf("device %d refused %d revisions", i, st.self.RefusedRevs)
				}
			}
		})
	}
}

// TestPageR4LearnedEraseKeptToTheDay: an erase learned from an owner slot
// written to the millisecond (a build before this round) is kept at its
// day.
func TestPageR4LearnedEraseKeptToTheDay(t *testing.T) {
	w, srv, a, _ := pgPair(t)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	w.clk.add(time.Minute)
	ms := w.clk.Now().UnixMilli() + 12_345
	id := r2PutOwnerItem(t, srv, a.owner(), ms, w.clk.Now())
	w.clk.add(time.Minute)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	g := a.s.pg.st.gone[id]
	if g == nil {
		t.Fatal("the erase was not learned")
	}
	if g.Rev != pageGoneDay(ms) || g.At != pageGoneDay(ms)/1000 {
		t.Errorf("a learned erase is kept at %d ms (at %d s), want its day %d", g.Rev, g.At, pageGoneDay(ms))
	}
}
