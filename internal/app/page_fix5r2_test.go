package app

// Social slice 5, fix round 2 (fix check 5): each finding's test, and the
// tests that kill the check's surviving mutants.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

// pgRestart is the read state a new process starts with: nothing in
// memory but what the claim kept.
func pgRestart(d *pgDevice) {
	_ = d.s.PageScreenClose()
	rd := &d.s.pg.rd
	rd.mu.Lock()
	rd.sess, rd.cache, rd.meter, rd.bench, rd.sticky, rd.cmp = nil, nil, nil, nil, nil, nil
	rd.mu.Unlock()
}

// pgMismatchSetup is the setup of TestPageReadDailyCompareCatchesMismatch:
// the store of the day (s1) serves a's door naming no key; s2's newer door
// names another key for s2 than r holds.
func pgMismatchSetup(t *testing.T) (n *pg5Net, r *pgDevice, aInR string, s1, s2 *pgSrv) {
	n = newPg5Net(t)
	s1, s2 = n.store(), n.store()
	a := n.account(s1, s2)
	r = n.account(s2)
	_, aInR = pgConnect(t, a, r, pages.ModeLink)
	pgPost(t, a, "one")
	s1.down = true
	n.clk.add(time.Minute)
	pgTakeKey(t, a, s2, pgKey(2, 2))
	_ = a.publish(t)
	s1.down = false
	pgTakeKey(t, r, s2, pgKey(1, 1))
	pgStick(r, aInR, s1)
	return
}

// TestPageCompareRunsAtClose (fix round 5 r2, M-1): a screen closed
// before the day's compare came runs it at the close, so a short visit
// still catches the key-mismatch; it runs once: the timer firing after
// the close, and a later visit that day, ask nothing more.
func TestPageCompareRunsAtClose(t *testing.T) {
	n, r, aInR, s1, s2 := pgMismatchSetup(t)
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	if ws, _ := r.s.PageWarnings(); slices.Contains(pgKinds(ws), PageWarnKeyMismatch) {
		t.Fatal("setup: the read itself saw the key")
	}
	g := pgReadGets(s1, s2)
	if err := r.s.PageScreenClose(); err != nil {
		t.Fatal(err)
	}
	d := pgReadGets(s1, s2)
	if d[0] != g[0] || d[1] != g[1]+1 {
		t.Fatalf("the close asked s1 %d and s2 %d times; want 0 and 1 (the door)", d[0]-g[0], d[1]-g[1])
	}
	if ws, _ := r.s.PageWarnings(); !slices.Contains(pgKinds(ws), PageWarnKeyMismatch) {
		t.Fatalf("a short visit lost the compare: %v", pgKinds(ws))
	}
	for _, f := range r.cmps {
		f() // the timer, firing after the close
	}
	if e := pgReadGets(s1, s2); e[0] != d[0] || e[1] != d[1] {
		t.Fatalf("the timer after the close asked s1 %d and s2 %d times", e[0]-d[0], e[1]-d[1])
	}
	n.clk.add(time.Minute)
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	g = pgReadGets(s1, s2)
	_ = r.s.PageScreenClose()
	if e := pgReadGets(s1, s2); e[0] != g[0] || e[1] != g[1] || len(r.cmps) != 1 {
		t.Fatalf("a second visit's close asked %v more, %d compares set", []int{e[0] - g[0], e[1] - g[1]}, len(r.cmps))
	}
}

// TestPageCompareOwnSession (fix round 5 r2, M-2): the compare's door get
// on a store is made over a session of its own, not the read session of
// the screen on that store, so the store cannot join it to the reads of
// the contacts whose store of the day it is.
func TestPageCompareOwnSession(t *testing.T) {
	n := newPg5Net(t)
	x, y := n.store(), n.store()
	a, b, r := n.account(x), n.account(x, y), n.account(x)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	_, bInR := pgConnect(t, b, r, pages.ModeLink)
	pgPost(t, a, "a")
	pgPost(t, b, "b")
	pgStick(r, aInR, x)
	pgStick(r, bInR, y)
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	if _, err := pgRead5(t, r, bInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	x.mu.Lock()
	before := x.reads
	x.mu.Unlock()
	g := pgReadGets(x)
	r.s.pg.rd.mu.Lock()
	sess := r.s.pg.rd.sess[x.path]
	r.s.pg.rd.mu.Unlock()
	for _, f := range r.cmps {
		f()
	}
	x.mu.Lock()
	after := x.reads
	x.mu.Unlock()
	if pgReadGets(x)[0] != g[0]+1 || after != before+1 {
		t.Fatalf("b's compare on x: %d gets over %d new sessions; want 1 over 1", pgReadGets(x)[0]-g[0], after-before)
	}
	r.s.pg.rd.mu.Lock()
	same := r.s.pg.rd.sess[x.path] == sess && len(r.s.pg.rd.sess) == 2
	r.s.pg.rd.mu.Unlock()
	if !same {
		t.Fatal("the compare's session was kept as the screen's")
	}
}

// TestPageStickyKeptAcrossRestart (fix round 5 r2, M-3): the store of the
// day and the day's compare are kept in the claim: over a day of
// restarts one store serves the reads and the compare runs once; the next
// day both are drawn again.
func TestPageStickyKeptAcrossRestart(t *testing.T) {
	n := newPg5Net(t)
	s := []*pgSrv{n.store(), n.store(), n.store()}
	a, r := n.account(s...), n.account(s[0])
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	pgPost(t, a, "one")
	used := map[string]bool{}
	for i := range 12 {
		v, err := pgRead5(t, r, aInR, pages.RingPage)
		if err != nil {
			t.Fatal(err)
		}
		used[v.Store] = true
		pgRestart(r)
		if i == 0 {
			done, _ := r.s.pageView()
			cl := *r.s.pg.st.claims[aInR]
			done()
			if cl.Sticky == "" || pageStoreName(cl.Sticky) != v.Store || cl.CmpDay != dayStart(n.clk.Now()) {
				t.Fatalf("the claim keeps store %q (read from %s), compare day %d", cl.Sticky, v.Store, cl.CmpDay)
			}
		}
		n.clk.add(time.Minute)
	}
	if len(used) != 1 || len(r.cmps) != 1 {
		t.Fatalf("one day, 12 restarts: %d stores served reads, %d compares set", len(used), len(r.cmps))
	}
	n.clk.add(24 * time.Hour)
	if err := r.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.pageReadPlan(aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	r.s.pg.rd.mu.Lock()
	st, kept := r.s.pg.rd.sticky[aInR]
	r.s.pg.rd.mu.Unlock()
	if kept {
		t.Fatalf("the next day, after a restart, yesterday's store %s is the store of the day", st.path)
	}
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	if len(r.cmps) != 2 {
		t.Fatalf("the next day: %d compares set, want 2", len(r.cmps))
	}
}

// TestPageCompareBenchesBadReply (M2 in the compare): a store whose door
// the compare refuses from its header is benched for the contact's day.
func TestPageCompareBenchesBadReply(t *testing.T) {
	n := newPg5Net(t)
	good, bad := n.store(), n.store()
	a, r := n.account(good, bad), n.account(good)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	pgPost(t, a, "hello")
	bad.lie = func(_ pages.Slot, name string) []byte {
		if name == pagestore.HeadName {
			return make([]byte, maxDoorHead+1)
		}
		return nil
	}
	pgStick(r, aInR, good)
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	for _, f := range r.cmps {
		f()
	}
	r.s.pg.rd.mu.Lock()
	benched := r.s.pg.rd.bench[aInR][bad.path] == dayStart(n.clk.Now())
	r.s.pg.rd.mu.Unlock()
	if !benched {
		t.Fatal("the compare's too-big door did not bench its store")
	}
}

// TestPageGetNoPartial (fix round 5 r2, L-a): a get asks its kind's size
// or is not made: with less left, ErrPageMeter and no get. A reply refused
// from its header is charged all it asked.
func TestPageGetNoPartial(t *testing.T) {
	w := newPgWorld(t)
	d := w.device()
	d.s.pg.rd.cap = 1<<20 + 1000
	if _, err := d.s.pageGet(context.Background(), "c", pgErrReader{pagestore.ErrTooBig}, pages.Slot{}, "x", 1<<20); !errors.Is(err, pagestore.ErrTooBig) {
		t.Fatal(err)
	}
	if used := d.s.pg.rd.meter["c"].used; used != 1<<20 {
		t.Fatalf("a too-big reply charged %d, want the ask", used)
	}
	called := false
	_, err := d.s.pageGet(context.Background(), "c", pgFuncReader(func() { called = true }), pages.Slot{}, "x", 1001)
	if !errors.Is(err, ErrPageMeter) || called {
		t.Fatalf("1000 left, 1001 asked: %v, get made %v", err, called)
	}
	if _, err := d.s.pageGet(context.Background(), "c", pgFuncReader(func() { called = true }), pages.Slot{}, "x", 1000); err != nil || !called {
		t.Fatalf("1000 left, 1000 asked: %v, get made %v", err, called)
	}
}

// pgFuncReader calls f and answers 10 bytes.
type pgFuncReader func()

func (f pgFuncReader) Get(context.Context, pages.Slot, string, int64) ([]byte, error) {
	f()
	return make([]byte, 10), nil
}
func (pgFuncReader) Close() error { return nil }

// pgBadRoom is a's page-ring room head on srv as r opens the door,
// re-sealed so it parses (signed by the room's key) and does not open.
func pgBadRoom(t *testing.T, a, r *pgDevice, aInR string, srv *pgSrv) (room pages.Slot, b []byte) {
	t.Helper()
	done, err := r.s.pageView()
	if err != nil {
		t.Fatal(err)
	}
	_, P, _ := r.s.pg.st.contacts[aInR].ContactKey()
	sl := r.s.pg.st.claims[aInR].Grant.Door(pages.RingPage)
	done()
	d, err := pages.ParseDoor(srv.get(sl, pagestore.HeadName), sl)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := d.Open(P)
	if !ok {
		t.Fatal("no row")
	}
	b = bytes.Clone(srv.get(e.Room, pagestore.HeadName))
	rr := a.s.pg.st.self.Rec.ring(pages.RingPage)
	W := pages.RoomSigner(a.owner(), pages.RingPage, rr.Epoch, rr.removed().Hash())
	body := b[:len(b)-ed25519.SignatureSize]
	body[len(body)-1] ^= 1 // the seal's tag
	copy(b[len(body):], ed25519.Sign(W, append([]byte("concord page room head v1\x00"), body...)))
	if rm, err := pages.ParseRoom(b, e.Room); err != nil {
		t.Fatal(err)
	} else if _, err := rm.Open(e.S); err == nil {
		t.Fatal("the room still opens")
	}
	return e.Room, b
}

// TestPageReadBenchesBadReply (M2; mutants f07, f16, f17, f18): a store of
// the day that answers a door too big, a door that does not parse, a room
// that does not parse or a room that does not open is benched for the
// contact's day: the read is served by the other store, and the next read
// does not ask the benched one.
func TestPageReadBenchesBadReply(t *testing.T) {
	for _, c := range []string{"door too big", "door junk", "room junk", "room unopened"} {
		t.Run(c, func(t *testing.T) {
			n := newPg5Net(t)
			bad, good := n.store(), n.store()
			a, r := n.account(bad, good), n.account(good)
			_, aInR := pgConnect(t, a, r, pages.ModeLink)
			pgPost(t, a, "hello")
			door := r.s.pg.st.claims[aInR].Grant.Door(pages.RingPage)
			var room pages.Slot
			var bad1 []byte
			if c == "room unopened" {
				room, bad1 = pgBadRoom(t, a, r, aInR, bad)
			}
			bad.lie = func(slot pages.Slot, name string) []byte {
				if name != pagestore.HeadName {
					return nil
				}
				switch {
				case c == "door too big" && slot == door:
					return make([]byte, maxDoorHead+1)
				case c == "door junk" && slot == door:
					return bytes.Repeat([]byte{1}, 100)
				case c == "room junk" && slot != door:
					return bytes.Repeat([]byte{3}, 6000)
				case c == "room unopened" && slot == room:
					return bad1
				}
				return nil
			}
			pgStick(r, aInR, bad)
			v, err := pgRead5(t, r, aInR, pages.RingPage)
			if err != nil || v.Store != good.node.String() {
				t.Fatalf("%+v %v", v, err)
			}
			r.s.pg.rd.mu.Lock()
			benched := r.s.pg.rd.bench[aInR][bad.path] == dayStart(n.clk.Now())
			r.s.pg.rd.mu.Unlock()
			g := pgReadGets(bad)
			if _, err := r.s.PageContactPage(context.Background(), aInR, pages.RingPage); err != nil {
				t.Fatal(err)
			}
			if !benched || pgReadGets(bad)[0] != g[0] {
				t.Fatalf("benched %v; the next read asked it %d times", benched, pgReadGets(bad)[0]-g[0])
			}
		})
	}
}

// TestPageBenchedNotKeptAsStore (mutant f09): a benched store is not the
// store of the day, in memory or in the claim, though no other store
// answered: a restart does not go back to it first.
func TestPageBenchedNotKeptAsStore(t *testing.T) {
	n := newPg5Net(t)
	bad, good := n.store(), n.store()
	a, r := n.account(bad, good), n.account(good)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	pgPost(t, a, "hello")
	door := r.s.pg.st.claims[aInR].Grant.Door(pages.RingPage)
	bad.lie = func(slot pages.Slot, name string) []byte {
		if slot == door && name == pagestore.HeadName {
			return bytes.Repeat([]byte{1}, 100)
		}
		return nil
	}
	good.down = true
	pgStick(r, aInR, bad)
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err == nil {
		t.Fatal("setup: read")
	}
	r.s.pg.rd.mu.Lock()
	st, ok := r.s.pg.rd.sticky[aInR]
	r.s.pg.rd.mu.Unlock()
	done, _ := r.s.pageView()
	kept := r.s.pg.st.claims[aInR].Sticky
	done()
	if ok || kept != "" {
		t.Fatalf("the benched store is kept as the store of the day: %q, claim %q", st.path, kept)
	}
}

// TestPageReadFloorFromTakenDoor (fix round 5 r2, L-b; the check's
// TestFC5FloorForgottenNextRead): a read refused below the door it
// verified (the store of the day served the newest door, then junk) is
// followed by a read that shows nothing older either: the door taken for
// the slot is the floor.
func TestPageReadFloorFromTakenDoor(t *testing.T) {
	n := newPg5Net(t)
	s1, s2 := n.store(), n.store()
	a, r := n.account(s1, s2), n.account(s1)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	pgPost(t, a, "one")
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	pgStick(r, aInR, s1)
	s2.down = true
	n.clk.add(time.Minute)
	pgConnect(t, a, n.account(s1), pages.ModeLink)
	_, _ = a.s.PagePost(context.Background(), PagePostInput{Text: "two"}) // s2 is down
	s2.down = false
	door := r.s.pg.st.claims[aInR].Grant.Door(pages.RingPage)
	s1.lie = func(slot pages.Slot, name string) []byte {
		if name == pagestore.HeadName && slot != door {
			return bytes.Repeat([]byte{3}, 6000)
		}
		return nil
	}
	if _, err := r.s.PageContactPage(context.Background(), aInR, pages.RingPage); !errors.Is(err, pages.ErrStale) {
		t.Fatalf("setup: %v", err)
	}
	for i := range 3 {
		if v, err := r.s.PageContactPage(context.Background(), aInR, pages.RingPage); err == nil || !errors.Is(err, pages.ErrStale) {
			t.Fatalf("read %d after: %+v %v, want ErrStale", i, v, err)
		}
	}
}

// TestPageReadStaleBeforeRoom (mutant f14): a door of the floor's door
// version from an older epoch than the floor's is refused at the door,
// before its room is asked.
func TestPageReadStaleBeforeRoom(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a, r := n.account(s), n.account(s)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	pgPost(t, a, "one")
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	pl, err := r.s.pageReadPlan(aInR, pages.RingPage)
	if err != nil {
		t.Fatal(err)
	}
	d, err := pages.ParseDoor(s.get(pl.slot, pagestore.HeadName), pl.slot)
	if err != nil {
		t.Fatal(err)
	}
	floor := &pages.Seen{DoorVersion: d.Version, Epoch: d.Epoch + 1}
	g := pgReadGets(s)
	if _, err := r.s.pageReadFrom(context.Background(), aInR, pages.RingPage, pl, s.path, &floor); !errors.Is(err, pages.ErrStale) {
		t.Fatalf("%v, want ErrStale", err)
	}
	if got := pgReadGets(s)[0] - g[0]; got != 1 {
		t.Fatalf("%d gets; want 1 (the door)", got)
	}
}

// TestPageRepairDropsStoreAndBench (mutants f24, f25): a re-pair drops the
// contact's store of the day and its bench, in memory and in the claim.
func TestPageRepairDropsStoreAndBench(t *testing.T) {
	n := newPg5Net(t)
	s1, s2 := n.store(), n.store()
	a, r := n.account(s1, s2), n.account(s1)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	pgPost(t, a, "one")
	pgStick(r, aInR, s1)
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	r.s.pageBench(aInR, s2.path)
	pgStick(r, aInR, s1)
	pgConnect(t, r, a, pages.ModeLink)
	r.s.pg.rd.mu.Lock()
	_, sticky := r.s.pg.rd.sticky[aInR]
	bench := len(r.s.pg.rd.bench[aInR])
	r.s.pg.rd.mu.Unlock()
	done, _ := r.s.pageView()
	kept := r.s.pg.st.claims[aInR].Sticky
	done()
	if sticky || bench != 0 || kept != "" {
		t.Fatalf("after a re-pair: store of the day %v (claim %q), %d benched", sticky, kept, bench)
	}
}

// TestPageClaimKeysCapOldPerStore (L3; mutants f28, f29): past the cap,
// older keys are kept newest first, at most maxClaimKeysOld a store, so
// one store's many old keys cannot push out another store's.
func TestPageClaimKeysCapOldPerStore(t *testing.T) {
	x, aa, bb := newPgID(t).String(), newPgID(t).String(), newPgID(t).String()
	now := int64(5000)
	keys := []pageKey{{Node: x, Key: pgKey(9, 9), At: now}}
	for i := range 20 {
		keys = append(keys, pageKey{Node: aa, Key: pgKey(1, byte(i+1)), At: int64(900 + i)})
	}
	keys = append(keys, pageKey{Node: bb, Key: pgKey(2, 1), At: 100}, pageKey{Node: bb, Key: pgKey(2, 2), At: 101})
	out := capClaimKeys(canonKeys(keys), now)
	var gotA []int64
	nb := 0
	for _, k := range out {
		switch k.Node {
		case aa:
			gotA = append(gotA, k.At)
		case bb:
			nb++
		}
	}
	slices.SortFunc(gotA, func(p, q int64) int { return cmp.Compare(q, p) })
	if nb != 2 || !slices.Equal(gotA, []int64{919, 918}) {
		t.Fatalf("kept %v of the busy store, %d of the other", gotA, nb)
	}
}

// pgBlockErrReader holds the get until release, then fails it with err.
type pgBlockErrReader struct {
	started chan struct{}
	release chan struct{}
	err     error
}

func (r pgBlockErrReader) Get(context.Context, pages.Slot, string, int64) ([]byte, error) {
	close(r.started)
	<-r.release
	return nil, r.err
}
func (pgBlockErrReader) Close() error { return nil }

// TestPageGetRefundSameDay (L8; mutant f32): a get begun before the UTC
// day turns and failed after gives nothing back to the new day.
func TestPageGetRefundSameDay(t *testing.T) {
	w := newPgWorld(t)
	d := w.device()
	br := pgBlockErrReader{started: make(chan struct{}), release: make(chan struct{}), err: &pagestore.ReadError{Err: pagestore.ErrRefused}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = d.s.pageGet(context.Background(), "c", br, pages.Slot{}, "x", 1<<20)
	}()
	<-br.started
	w.clk.add(24 * time.Hour)
	if _, err := d.s.pageGet(context.Background(), "c", pgFuncReader(func() {}), pages.Slot{}, "x", 1<<20); err != nil {
		t.Fatal(err)
	}
	close(br.release)
	<-done
	d.s.pg.rd.mu.Lock()
	used := d.s.pg.rd.meter["c"].used
	d.s.pg.rd.mu.Unlock()
	if used != 10 {
		t.Fatalf("the new day holds %d, want 10: yesterday's get was refunded into it", used)
	}
}

// TestPagePairOffUnregisters (fix round 5 r2, L-d): the switch turned off
// while a code lives takes the page-pair handler down at the next
// exchange, not at the code's end.
func TestPagePairOffUnregisters(t *testing.T) {
	n := newPg5Net(t)
	a := n.account(n.store())
	var states []bool
	a.s.pg.pair.listen = func(on bool) { states = append(states, on) }
	if _, err := a.s.PageCodeMake(pages.ModeLink); err != nil {
		t.Fatal(err)
	}
	a.s.pg.getenv = func(string) string { return "" }
	mine, theirs := pgPipes()
	defer mine.Close()
	if err := a.s.pagePairServe(context.Background(), theirs, newPgID(t).String()); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	if !slices.Equal(states, []bool{true, false}) {
		t.Fatalf("registered %v, want [true false]", states)
	}
}

// TestPageCloseLeavesReopenedScreen: a close waits for its compares, so the
// person can open the screen again before it ends. That close must not shut
// the new visit, nor drop its sessions; and a second close of one visit
// must not cut the first one's compares short.
func TestPageCloseLeavesReopenedScreen(t *testing.T) {
	_, r, aInR, s1, s2 := pgMismatchSetup(t)
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	hits, ended := 0, false
	r.s.pg.rd.mu.Lock()
	r.s.pg.rd.sess[s1.path] = pgEndReader{r.s.pg.rd.sess[s1.path], &ended}
	r.s.pg.rd.mu.Unlock()
	s2.lie = func(pages.Slot, string) []byte {
		hits++
		if !ended {
			t.Error("the closed visit's read session is not ended before the compares")
		}
		r.s.pg.rd.mu.Lock()
		if len(r.s.pg.rd.sess) != 0 {
			t.Error("the closed visit's read sessions are kept while the compares run")
		}
		r.s.pg.rd.mu.Unlock()
		_ = r.s.PageScreenClose() // the same visit closed twice
		if !r.s.pg.rd.isOpen() {
			t.Error("a second close shut the screen under the compare")
		}
		if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
			t.Error(err)
		}
		return nil
	}
	if err := r.s.PageScreenClose(); err != nil {
		t.Fatal(err)
	}
	s2.lie = nil
	if hits != 1 {
		t.Fatalf("the close asked the other store %d times, want 1", hits)
	}
	if !r.s.pg.rd.isOpen() {
		t.Fatal("the close shut the screen opened again while it ran")
	}
	r.s.pg.rd.mu.Lock()
	held := r.s.pg.rd.sess[s1.path] != nil
	r.s.pg.rd.mu.Unlock()
	if !held {
		t.Fatal("the close dropped the new visit's read session")
	}
	_ = r.s.PageScreenClose()
	if r.s.pg.rd.isOpen() {
		t.Fatal("the new visit's own close did not shut the screen")
	}
}

// pgEndReader is a read session that notes its end.
type pgEndReader struct {
	pageReader
	ended *bool
}

func (r pgEndReader) Close() error { *r.ended = true; return r.pageReader.Close() }

func (rd *pageReadState) isOpen() bool { rd.mu.Lock(); defer rd.mu.Unlock(); return rd.open }

// TestPageCompareReachedNoneRunsAgain: a compare that reached no other
// store, or ran out of time, compared nothing. It is not the day's compare,
// in memory or in the claim: the next visit runs one, which sees the key.
func TestPageCompareReachedNoneRunsAgain(t *testing.T) {
	n, r, aInR, _, s2 := pgMismatchSetup(t)
	cmpDay := func() int64 {
		done, err := r.s.pageView()
		if err != nil {
			t.Fatal(err)
		}
		defer done()
		return r.s.pg.st.claims[aInR].CmpDay
	}
	s2.down = true
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	_ = r.s.PageScreenClose()
	if d := cmpDay(); d != 0 {
		t.Fatalf("a compare that reached no store is kept as the compare of day %d", d)
	}
	s2.down = false
	n.clk.add(time.Minute)
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	past, cancel := context.WithCancel(context.Background())
	cancel()
	if r.s.pageCompare(past, aInR, pages.RingPage, "") {
		t.Fatal("a compare whose time ran out counts as run")
	}
	_ = r.s.PageScreenClose()
	if d := cmpDay(); d != dayStart(n.clk.Now()) {
		t.Fatalf("the next visit's compare is not kept: day %d", d)
	}
	if ws, _ := r.s.PageWarnings(); !slices.Contains(pgKinds(ws), PageWarnKeyMismatch) {
		t.Fatalf("the next visit's compare did not see the key: %v", pgKinds(ws))
	}
}

// TestPageCloseReopenedRearmsCompare: a close whose compare failed while the
// screen was opened again leaves the compare to the new visit's reads.
func TestPageCloseReopenedRearmsCompare(t *testing.T) {
	_, r, aInR, _, s2 := pgMismatchSetup(t)
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	// The compare's own open is where the screen comes back, and it fails.
	dev := r.s.pg.device
	r.s.pg.device = func(path string) (pageDevice, error) {
		if path == s2.path {
			_ = r.s.PageScreenOpen()
			return nil, errors.New("unreachable")
		}
		return dev(path)
	}
	_ = r.s.PageScreenClose()
	r.s.pg.device = dev
	if !r.s.pg.rd.isOpen() {
		t.Fatal("setup: the screen was not opened again")
	}
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	if len(r.cmps) != 2 {
		t.Fatalf("%d compares set over the two visits, want 2", len(r.cmps))
	}
}

// TestPageCompareRefusedIsReached: a store that answers that it holds no
// such page was reached, so it does not leave the compare to run at every
// visit of the day.
func TestPageCompareRefusedIsReached(t *testing.T) {
	_, r, aInR, _, s2 := pgMismatchSetup(t)
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	s2.wipe()
	if !r.s.pageCompare(context.Background(), aInR, pages.RingPage, r.s.pg.rd.cmp[aInR].used) {
		t.Fatal("a compare whose store refused does not count as run")
	}
}
