package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/pagenet"
	"github.com/ZahakJ/concord/internal/pages"
)

// ---- slice 4b fix round: the blind review's findings (REVIEW-4b M1-M4,
// L1-L6) and its surviving mutants (SOCIAL §10, "Slice 4b as built",
// fix items) ----

// pgWayTok is a token way whose key is taken and whose spend waits: each
// step is taken and is not the last.
type pgWayTok struct{ pgTokDev }

func (d pgWayTok) TokenStep(context.Context, ed25519.PrivateKey, uint64, uint64) (time.Time, bool, error) {
	d.tk.mu.Lock()
	d.tk.steps++
	d.tk.mu.Unlock()
	return d.srv.clk.Now().Add(3 * time.Hour), false, nil
}

// withWay gives d the token way tk on srv, whose spend waits; other
// stores are reached as before. The caller admits one of them before the
// way begins (slice 5, N2); with no other store given, a home store is
// made and admitted here.
func withWay(d *pgDevice, srv *pgSrv, tk *pgTok, others ...*pgSrv) {
	auto := len(others) == 0
	if auto {
		others = []*pgSrv{newPgSrv(srv.t, srv.clk)}
	}
	d.s.pg.device = func(path string) (pageDevice, error) {
		for _, o := range others {
			if o.path == path {
				return pgDev{o}, nil
			}
		}
		return pgWayTok{pgTokDev{pgDev{srv}, tk}}, nil
	}
	if auto {
		pgHome(srv.t, d, others[0])
	}
}

func pgSteps(tk *pgTok) int {
	tk.mu.Lock()
	defer tk.mu.Unlock()
	return tk.steps
}

// pgLinkP pairs a and b as pgLink does and also returns the pair key.
func pgLinkP(t *testing.T, a, b *pgDevice) (bInA, aInB string, P [pages.KeySize]byte) {
	t.Helper()
	var ia, ib pages.ContactID
	rand.Read(P[:])
	rand.Read(ia[:])
	rand.Read(ib[:])
	pgAddContact(t, a, ib, P)
	pgAddContact(t, b, ia, P)
	return contactKey(ib), contactKey(ia), P
}

func pgAddContact(t *testing.T, d *pgDevice, id pages.ContactID, P [pages.KeySize]byte) {
	t.Helper()
	done, err := d.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	err = d.s.pageAddContact(id, P, true)
	done()
	if err != nil {
		t.Fatal(err)
	}
}

func pgDue(d *pgDevice) { d.s.pageDue(context.Background()) }

// TestPageCrossSlotRollback (M1; the review's probe): a store serves a
// contact's older door of the other ring, a slot not read before. It
// changes nothing: the floor is the highest version taken from any of the
// contact's slots, and the key-mismatch stays.
func TestPageCrossSlotRollback(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv := newPgSrv(t, clk)
	a, r := pgAccount(t, clk, srv), pgAccount(t, clk, srv)
	aInR, _ := pgLink(t, r, a)
	pgTakeKey(t, r, srv, pgKey(1, 1))
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	psl, oldPage := pgDoor(srv, a.owner(), pages.RingPage) // names srv, zeros
	pgTakeKey(t, a, srv, pgKey(2, 2))
	clk.add(time.Minute)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	csl, card := pgDoor(srv, a.owner(), pages.RingCard)
	if ws := pgTake(t, r, aInR, srv, a, pages.RingCard); !slices.Contains(pgKinds(ws), PageWarnKeyMismatch) {
		t.Fatalf("setup: no mismatch %v", pgKinds(ws))
	}
	// The same door again is no news.
	if _, err := r.s.PageContactDoor(aInR, csl, card); err != nil {
		t.Fatalf("the same door again: %v", err)
	}
	// The other ring's door at the same version is not above it either.
	_, page := pgDoor(srv, a.owner(), pages.RingPage)
	dc, err := pages.ParseDoor(card, csl)
	if err != nil {
		t.Fatal(err)
	}
	dp, err := pages.ParseDoor(page, psl)
	if err != nil || dp.Version != dc.Version {
		t.Fatalf("setup: page ring door %v, card %d", err, dc.Version)
	}
	if _, err := r.s.PageContactDoor(aInR, psl, page); !errors.Is(err, ErrPageOldDoor) {
		t.Fatalf("the other ring's door at the same version: %v", err)
	}
	if _, err := r.s.PageContactDoor(aInR, psl, oldPage); !errors.Is(err, ErrPageOldDoor) {
		t.Fatalf("an older door of the other ring: %v", err)
	}
	if ws, _ := r.s.PageWarnings(); !slices.Contains(pgKinds(ws), PageWarnKeyMismatch) {
		t.Fatalf("an older door of the other ring erased the mismatch: %v", pgKinds(ws))
	}
}

// TestPageOwnDoorRefused (M2): this page's own doors, of either ring, and
// a door slot of a page that lost to it, open with the pair key held for a
// contact (one P on both sides) and are refused; the contact names
// nothing.
func TestPageOwnDoorRefused(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv, other := newPgSrv(t, clk), newPgSrv(t, clk)
	a, b := pgAccount(t, clk, srv), pgAccount(t, clk, other)
	bInA, _ := pgLink(t, a, b)
	pgTakeKey(t, a, srv, pgKey(3, 3))
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	for _, ring := range pageRings {
		sl, own := pgDoor(srv, a.owner(), ring)
		if ws, err := a.s.PageContactDoor(bInA, sl, own); !errors.Is(err, ErrPageOwnDoor) {
			t.Fatalf("ring %d: this page's own door: %v %v", ring, err, pgKinds(ws))
		}
	}
	var O2 [pages.KeySize]byte
	rand.Read(O2[:])
	a.s.pg.st.lost[hex.EncodeToString(O2[:])] = &pageRecord{O: O2[:]}
	sl := pages.SlotOf(pages.DoorSigner(O2, pages.RingPage).Public().(ed25519.PublicKey))
	if _, err := a.s.PageContactDoor(bInA, sl, nil); !errors.Is(err, ErrPageOwnDoor) {
		t.Fatalf("a lost page's door slot: %v", err)
	}
	if cl := a.s.pg.st.claims[bInA]; cl != nil {
		t.Fatalf("the contact names %+v", cl)
	}
	if ws, _ := a.s.PageWarnings(); !slices.Equal(pgKinds(ws), []string{PageWarnStoreAlone}) {
		t.Fatalf("%v", pgKinds(ws))
	}
}

// TestPageDoorSignerPinned (M2): a contact's door slots are bound at its
// first two doors (card and page ring). A door that opens with the pair
// key from a third slot (another page of the contact's) changes nothing,
// and the contact is shown as key-changed, with no store.
func TestPageDoorSignerPinned(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv, mine := newPgSrv(t, clk), newPgSrv(t, clk)
	a, r := pgAccount(t, clk, srv), pgAccount(t, clk, mine)
	aInR, _, P := pgLinkP(t, r, a)
	pgTakeKey(t, a, srv, pgKey(6, 6))
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	pgTake(t, r, aInR, srv, a, pages.RingCard)
	psl, pdoor := pgDoor(srv, a.owner(), pages.RingPage)
	if _, err := r.s.PageContactDoor(aInR, psl, pdoor); err != nil && !errors.Is(err, ErrPageOldDoor) {
		t.Fatal(err)
	}
	want := slices.Clone(r.s.pg.st.claims[aInR].Stores)
	// Another page holding the same pair key for r: a third signer.
	c := pgAccount(t, clk, srv)
	var rid pages.ContactID
	rand.Read(rid[:])
	pgAddContact(t, c, rid, P)
	pgTakeKey(t, c, srv, pgKey(6, 7))
	clk.add(time.Minute)
	if err := c.publish(t); err != nil {
		t.Fatal(err)
	}
	csl, cdoor := pgDoor(srv, c.owner(), pages.RingCard)
	if _, err := r.s.PageContactDoor(aInR, csl, cdoor); !errors.Is(err, ErrPageDoorMoved) {
		t.Fatalf("a third signer: %v", err)
	}
	if got := r.s.pg.st.claims[aInR].Stores; !slices.EqualFunc(got, want, pageKeyEqual) {
		t.Fatalf("a third signer changed what the contact names: %v", got)
	}
	ws, _ := r.s.PageWarnings()
	if !slices.Equal(pgKinds(ws), []string{PageWarnKeyChanged}) || ws[0].Store != "" || !slices.Equal(ws[0].Contacts, []string{aInR}) {
		t.Fatalf("%+v", ws)
	}
	// Kept across a reload.
	r.s.pg.mu.Lock()
	r.s.pg.st = nil
	r.s.pg.mu.Unlock()
	if ws, _ := r.s.PageWarnings(); !slices.Equal(pgKinds(ws), []string{PageWarnKeyChanged}) {
		t.Fatalf("after a reload: %v", pgKinds(ws))
	}
}

// TestPageInFlightKeysNamed (M4): two people whose token ways at one store
// run at once, given two keys. Neither's key is named at its fetch; each
// is named at a refresh brought to a random time soon after, before
// either spends (their doors go to the store each already uses, home);
// each reads the other's door and is held.
func TestPageInFlightKeysNamed(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv, home := newPgSrv(t, clk), newPgSrv(t, clk)
	a, b := pgAccount(t, clk, home), pgAccount(t, clk, home)
	bInA, aInB := pgLink(t, a, b)
	ta, tb := &pgTok{key: pgKey(5, 5)}, &pgTok{key: pgKey(6, 6)}
	withWay(a, srv, ta, home)
	withWay(b, srv, tb, home)
	ctx := context.Background()
	for _, x := range []struct {
		d  *pgDevice
		tk *pgTok
	}{{a, ta}, {b, tb}} {
		pgDue(x.d) // the daily refresh is set, a day away
		if x.d.s.pg.st.self.NextRefresh < clk.Now().Add(pageKeyNameAfter+pageKeyNameSpread).Unix() {
			t.Fatal("setup: the refresh is not a day away")
		}
		if err := x.d.s.PageAddStore(ctx, srv.path, pgCS2(t, x.tk.key, clk.Now())); err != nil {
			t.Fatal(err)
		}
		pgDue(x.d) // the fetch
		ps := x.d.s.pg.st.stores[srv.node.String()]
		if pgSteps(x.tk) != 1 || !bytes.Equal(ps.Key, x.tk.key) {
			t.Fatalf("setup: %d steps, key %x", pgSteps(x.tk), ps.Key)
		}
		if len(x.d.s.pg.st.self.Rec.Keys) != 0 {
			t.Fatal("the key was named at the fetch")
		}
		at := time.Unix(ps.KeyAt, 0)
		if at.Before(clk.Now().Add(pageKeyNameAfter)) || !at.Before(clk.Now().Add(pageKeyNameAfter+pageKeyNameSpread)) {
			t.Fatalf("named at %v, fetched at %v", at, clk.Now())
		}
		if x.d.s.pg.st.self.NextRefresh != ps.KeyAt {
			t.Fatal("the refresh was not brought to the key's time")
		}
	}
	clk.add(pageKeyNameAfter + pageKeyNameSpread)
	pgDue(a)
	pgDue(b)
	for _, x := range []struct {
		d  *pgDevice
		tk *pgTok
	}{{a, ta}, {b, tb}} {
		keys := x.d.s.pg.st.self.Rec.Keys
		if len(keys) != 1 || !bytes.Equal(keys[0].Key, x.tk.key) {
			t.Fatalf("not named at the refresh: %v", keys)
		}
		if pgSteps(x.tk) != 1 {
			t.Fatal("a step before the spend's time")
		}
	}
	if ws := pgTake(t, a, bInA, home, b, pages.RingCard); !slices.Contains(pgKinds(ws), PageWarnKeyMismatch) {
		t.Fatalf("a: %v", pgKinds(ws))
	}
	if ws := pgTake(t, b, aInB, home, a, pages.RingCard); !slices.Contains(pgKinds(ws), PageWarnKeyMismatch) {
		t.Fatalf("b: %v", pgKinds(ws))
	}
	clk.add(3 * time.Hour)
	pgDue(a)
	pgDue(b)
	for _, x := range []struct {
		d  *pgDevice
		tk *pgTok
	}{{a, ta}, {b, tb}} {
		if pgSteps(x.tk) != 1 || x.d.s.pg.st.stores[srv.node.String()].Held != PageWarnKeyMismatch {
			t.Fatalf("not held: %d steps", pgSteps(x.tk))
		}
	}
}

// TestPageRecordKeysFitted (L1): the record's keys are tied to its
// stores, so a record of keys for stores the page does not use evicts
// nothing (the review's probe), and past the limit the newest key of each
// store is kept, not the lowest by sort.
func TestPageRecordKeysFitted(t *testing.T) {
	_, srv, a, _ := pgPair(t)
	own := pgKey(0xf0, 7)
	pgTakeKey(t, a, srv, own)
	in := a.s.pg.st.self.Rec.clone()
	in.Keys = nil
	for i := 0; i < pages.MaxNoticeStores; i++ {
		in.Keys = append(in.Keys, pageKey{Node: newPgID(t).String(), Key: pgKey(byte(10+i), 1)})
	}
	if !in.valid() {
		t.Fatal("setup: record not valid")
	}
	if err := a.s.applyPageRecord(in); err != nil {
		t.Fatal(err)
	}
	if got := a.s.pg.st.self.Rec.Keys; len(got) != 1 || !bytes.Equal(got[0].Key, own) {
		t.Fatalf("keys for unused stores: %v", got)
	}
	// Eight older keys for the page's own store, all below own by sort.
	in = a.s.pg.st.self.Rec.clone()
	in.Keys = nil
	for i := 0; i < pages.MaxNoticeStores; i++ {
		in.Keys = append(in.Keys, pageKey{Node: srv.node.String(), Key: pgKey(byte(1+i), 1), At: int64(1 + i)})
	}
	if !in.valid() {
		t.Fatal("setup: record not valid")
	}
	if err := a.s.applyPageRecord(in); err != nil {
		t.Fatal(err)
	}
	got := a.s.pg.st.self.Rec.Keys
	if len(got) != pages.MaxNoticeStores || !slices.ContainsFunc(got, func(k pageKey) bool { return bytes.Equal(k.Key, own) }) {
		t.Fatalf("the newest key was not kept: %v", got)
	}
	if slices.ContainsFunc(got, func(k pageKey) bool { return k.At == 1 }) {
		t.Fatal("the oldest key was kept over a newer one")
	}
	if !slices.IsSortedFunc(got, pageKeyCompare) {
		t.Fatal("not in the one order")
	}
}

// TestPageNoticeSortedBeforeCut (L2; fix round 5, L6: to slice 5's fair
// cut): a notice past MaxNoticeStores claims is the same whatever the
// record's order of stores, in the one order, and cut fairly: every store
// is in it, and what goes is the last of the store with the most keys
// (keys of one time ranked by their bytes), not a whole store.
func TestPageNoticeSortedBeforeCut(t *testing.T) {
	w := newPgWorld(t)
	a := w.device()
	done, err := a.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if err := a.s.pageEnsure(); err != nil {
		t.Fatal(err)
	}
	cmpClaim := func(x, y pages.StoreClaim) int {
		if c := bytes.Compare(x.Node, y.Node); c != 0 {
			return c
		}
		return bytes.Compare(x.Key[:], y.Key[:])
	}
	var srvs []*pgSrv
	for range maxPageStores {
		srvs = append(srvs, newPgSrv(t, w.clk))
	}
	rec := &a.s.pg.st.self.Rec
	// Seven keys for one store, none for the other two: nine claims.
	rec.Keys = nil
	for i := range 7 {
		rec.Keys = append(rec.Keys, pageKey{Node: srvs[0].node.String(), Key: pgKey(byte(1+i), 1)})
	}
	rec.Keys = canonKeys(rec.Keys)
	var want []pages.StoreClaim
	for i, s := range srvs {
		if i == 0 {
			for k := range 6 { // the seventh (pgKey(7, 1)) is cut
				want = append(want, pages.StoreClaim{Node: []byte(s.node), Key: [32]byte(pgKey(byte(1+k), 1))})
			}
			continue
		}
		want = append(want, pages.StoreClaim{Node: []byte(s.node)})
	}
	slices.SortFunc(want, cmpClaim)
	for try := range 6 {
		rec.Stores = nil
		for i := range srvs {
			rec.Stores = append(rec.Stores, srvs[(i+try)%len(srvs)].path)
		}
		if try%2 == 1 {
			slices.Reverse(rec.Stores)
		}
		got, err := pages.ParseNotice(a.s.pageNotice())
		if err != nil {
			t.Fatal(err)
		}
		if !slices.EqualFunc(got, want, func(x, y pages.StoreClaim) bool { return cmpClaim(x, y) == 0 }) {
			t.Fatalf("store order %d: the notice is not the fair cut in the one order", try)
		}
	}
}

func srvByID(srvs []*pgSrv, id string) *pgSrv {
	for _, s := range srvs {
		if s.node.String() == id {
			return s
		}
	}
	return nil
}

// TestPageClaimsAge (L3): what a contact's door named counts for
// pageClaimLife after it was taken; a contact whose doors stopped coming
// names nothing, so its key no longer silences store-alone nor holds.
func TestPageClaimsAge(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv := newPgSrv(t, clk)
	a, b := pgAccount(t, clk, srv), pgAccount(t, clk, srv)
	bInA, _ := pgLink(t, a, b)
	pgTakeKey(t, a, srv, pgKey(1, 1))
	pgTakeKey(t, b, srv, pgKey(2, 2))
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	pgTake(t, a, bInA, srv, b, pages.RingCard)
	clk.add(pageClaimLife - time.Hour)
	if ws, _ := a.s.PageWarnings(); !slices.Equal(pgKinds(ws), []string{PageWarnKeyMismatch}) {
		t.Fatalf("within its life: %v", pgKinds(ws))
	}
	clk.add(2 * time.Hour)
	if ws, _ := a.s.PageWarnings(); !slices.Equal(pgKinds(ws), []string{PageWarnStoreAlone}) {
		t.Fatalf("past its life: %v", pgKinds(ws))
	}
	done, err := a.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	others := a.s.pageKeyOthers(srv.node.String(), pgKey(1, 1))
	done()
	if len(others) != 0 {
		t.Fatalf("an old claim still compared: %x", others)
	}
}

// TestPageTokenGoThenNewKeyHolds (L5): the person goes on past one other
// key; a third key named later holds the way again.
func TestPageTokenGoThenNewKeyHolds(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv := newPgSrv(t, clk)
	b, c := pgAccount(t, clk, srv), pgAccount(t, clk, srv)
	pgTakeKey(t, b, srv, pgKey(9, 9))
	pgTakeKey(t, c, srv, pgKey(9, 10))
	w := newPgWorld(t)
	w.clk = clk
	a := w.device()
	tk := &pgTok{key: pgKey(8, 8)}
	withWay(a, srv, tk)
	bInA, _ := pgLink2(t, a, b)
	cInA, _ := pgLink(t, a, c)
	for _, d := range []*pgDevice{b, c} {
		if err := d.publish(t); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.s.PageAddStore(context.Background(), srv.path, pgCS2(t, tk.key, clk.Now())); err != nil {
		t.Fatal(err)
	}
	pgTake(t, a, bInA, srv, b, pages.RingCard)
	pgDue(a)
	if pgSteps(tk) != 0 {
		t.Fatal("setup: not held")
	}
	if err := a.s.PageTokenGo(srv.node.String()); err != nil {
		t.Fatal(err)
	}
	pgDue(a)
	if pgSteps(tk) != 1 {
		t.Fatal("no step after going on")
	}
	pgTake(t, a, cInA, srv, c, pages.RingCard)
	clk.add(3 * time.Hour)
	pgDue(a)
	if pgSteps(tk) != 1 || a.s.pg.st.stores[srv.node.String()].Held != PageWarnKeyMismatch {
		t.Fatalf("a third key did not hold: %d steps", pgSteps(tk))
	}
}

// TestPageTokenWayGate (L6): slice 5 holds the conditions and offers the
// token's way (pageTokenWayOffered). With the gate shut, as in a build
// before slice 5, a CS2 code is refused with a typed error and no way
// under way is stepped.
func TestPageTokenWayGate(t *testing.T) {
	if !pageTokenWayOffered {
		t.Fatal("slice 5 holds the conditions, and the token's way is not offered")
	}
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	tk := &pgTok{key: pgKey(5, 5)}
	withTok(a, srv, tk)
	a.s.pg.tokenWayShut = true
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, pgCS2(t, tk.key, w.clk.Now())); !errors.Is(err, ErrPageTokenNotYet) {
		t.Fatalf("a CS2 code with the gate shut: %v", err)
	}
	if tk.code != "" || a.s.pg.st.stores[srv.node.String()] != nil {
		t.Fatal("the way started, or the store was added")
	}
	a.s.pg.tokenWayShut = false
	if err := a.s.PageAddStore(ctx, srv.path, pgCS2(t, tk.key, w.clk.Now())); err != nil {
		t.Fatal(err)
	}
	a.s.pg.tokenWayShut = true
	pgDue(a)
	if pgSteps(tk) != 0 {
		t.Fatal("a way was stepped with the gate shut")
	}
	a.s.pg.tokenWayShut = false
	pgDue(a)
	if pgSteps(tk) != 1 {
		t.Fatal("the control: no step with the gate open")
	}
}

// TestPageTokenHeldBySiblingKey (mutant b): a key another of the account's
// devices took for the store, in the record, holds this device's way.
func TestPageTokenHeldBySiblingKey(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	tk := &pgTok{key: pgKey(5, 5)}
	withTok(a, srv, tk)
	if err := a.s.PageAddStore(context.Background(), srv.path, pgCS2(t, tk.key, w.clk.Now())); err != nil {
		t.Fatal(err)
	}
	pgTakeKey(t, a, srv, pgKey(5, 6)) // a sibling's, through the record
	pgDue(a)
	if pgSteps(tk) != 0 || a.s.pg.st.stores[srv.node.String()].Held != PageWarnKeyMismatch {
		t.Fatalf("a sibling's key did not hold: %d steps", pgSteps(tk))
	}
}

// TestPageTokenStepsWithByCodeContact (mutant a): a contact admitted to
// the store by code names zeros, which is not another key: the way steps.
func TestPageTokenStepsWithByCodeContact(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv := newPgSrv(t, clk)
	c := pgAccount(t, clk, srv)
	w := newPgWorld(t)
	w.clk = clk
	a := w.device()
	tk := &pgTok{key: pgKey(5, 5)}
	withWay(a, srv, tk)
	cInA, _ := pgLink2(t, a, c)
	if err := c.publish(t); err != nil {
		t.Fatal(err)
	}
	if err := a.s.PageAddStore(context.Background(), srv.path, pgCS2(t, tk.key, clk.Now())); err != nil {
		t.Fatal(err)
	}
	pgTake(t, a, cInA, srv, c, pages.RingCard)
	if cl := a.s.pg.st.claims[cInA]; len(cl.Stores) != 1 || !bytes.Equal(cl.Stores[0].Key, zeroKey) {
		t.Fatalf("setup: %+v", cl)
	}
	pgDue(a)
	if pgSteps(tk) != 1 || a.s.pg.st.stores[srv.node.String()].Held != "" {
		t.Fatalf("a by-code contact held the way: %d steps", pgSteps(tk))
	}
}

// TestPageTokenNewWayHoldsAgain (mutant r): the person went on with a key
// on one way; a new way (a new code) with the same key starts with no
// choice made, and is held again.
func TestPageTokenNewWayHoldsAgain(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv := newPgSrv(t, clk)
	b := pgAccount(t, clk, srv)
	pgTakeKey(t, b, srv, pgKey(9, 9))
	w := newPgWorld(t)
	w.clk = clk
	a := w.device()
	tk := &pgTok{key: pgKey(8, 8)}
	withWay(a, srv, tk)
	bInA, _ := pgLink2(t, a, b)
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, pgCS2(t, tk.key, clk.Now())); err != nil {
		t.Fatal(err)
	}
	pgTake(t, a, bInA, srv, b, pages.RingCard)
	pgDue(a)
	if err := a.s.PageTokenGo(srv.node.String()); err != nil {
		t.Fatal(err)
	}
	pgDue(a)
	if pgSteps(tk) != 1 {
		t.Fatal("setup: no step after going on")
	}
	if err := a.s.PageAddStore(ctx, srv.path, pgCS2(t, tk.key, clk.Now())); err != nil {
		t.Fatal(err)
	}
	pgDue(a)
	if pgSteps(tk) != 1 || a.s.pg.st.stores[srv.node.String()].Held != PageWarnKeyMismatch {
		t.Fatalf("a new way went on on the old choice: %d steps", pgSteps(tk))
	}
}

// TestPageDoorExpiryNow (mutant d): a contact's door whose expiry is now
// is past it, and changes nothing; a second before, it is taken.
func TestPageDoorExpiryNow(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv, mine := newPgSrv(t, clk), newPgSrv(t, clk)
	a, r := pgAccount(t, clk, srv), pgAccount(t, clk, mine)
	aInR, _ := pgLink(t, r, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	sl, door := pgDoor(srv, a.owner(), pages.RingCard)
	d, err := pages.ParseDoor(door, sl)
	if err != nil {
		t.Fatal(err)
	}
	clk.add(time.Unix(int64(d.Expiry), 0).Sub(clk.Now()))
	if _, err := r.s.PageContactDoor(aInR, sl, door); !errors.Is(err, ErrPageOldDoor) {
		t.Fatalf("a door at its expiry: %v", err)
	}
	clk.add(-time.Second)
	if _, err := r.s.PageContactDoor(aInR, sl, door); err != nil {
		t.Fatalf("a door a second before its expiry: %v", err)
	}
}

// TestPageTokenGoNotHeld (box mutant guard-token-go): going on is refused
// on a way that is not held by a key-mismatch, with its key taken: one
// that steps with nothing else named (the page is told the store is
// alone) and one whose key cannot be said any more. No choice is kept.
func TestPageTokenGoNotHeld(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	tk := &pgTok{key: pgKey(5, 5)}
	withWay(a, srv, tk)
	id := srv.node.String()
	if err := a.s.PageAddStore(context.Background(), srv.path, pgCS2(t, tk.key, w.clk.Now())); err != nil {
		t.Fatal(err)
	}
	pgDue(a)
	ps := a.s.pg.st.stores[id]
	if pgSteps(tk) != 1 || !ps.Token || ps.Held != "" || !bytes.Equal(ps.Key, tk.key) {
		t.Fatalf("setup: %d steps, %+v", pgSteps(tk), ps)
	}
	if ws, _ := a.s.PageWarnings(); !slices.Equal(pgKinds(ws), []string{PageWarnStoreAlone}) {
		t.Fatalf("setup: %v", pgKinds(ws))
	}
	if err := a.s.PageTokenGo(id); !errors.Is(err, ErrPageNotHeld) {
		t.Fatalf("went on with a way not held: %v", err)
	}
	if ps := a.s.pg.st.stores[id]; len(ps.KeyOK) != 0 || len(ps.KeyOKWith) != 0 {
		t.Fatalf("a choice kept for a way not held: %+v", ps)
	}
	tk.mu.Lock()
	tk.err = pagenet.ErrStateDamaged
	tk.mu.Unlock()
	w.clk.add(3 * time.Hour)
	pgDue(a)
	ps = a.s.pg.st.stores[id]
	if pgSteps(tk) != 1 || !ps.Token || ps.Held != PageWarnKeyUnknown || !bytes.Equal(ps.Key, tk.key) {
		t.Fatalf("setup: %d steps, %+v", pgSteps(tk), ps)
	}
	if err := a.s.PageTokenGo(id); !errors.Is(err, ErrPageNotHeld) {
		t.Fatalf("went on with an unknown key: %v", err)
	}
	if ps := a.s.pg.st.stores[id]; len(ps.KeyOK) != 0 || len(ps.KeyOKWith) != 0 || ps.Held != PageWarnKeyUnknown {
		t.Fatalf("a choice kept for an unknown key: %+v", ps)
	}
}

// TestPageTokenGoOtherKeyHolds (box mutant guard-key-ok): the person went
// on with key A past the keys named then; the same way now holds key B
// while the same other key is named, and B is held again: the choice was
// for A.
func TestPageTokenGoOtherKeyHolds(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv := newPgSrv(t, clk)
	b := pgAccount(t, clk, srv)
	pgTakeKey(t, b, srv, pgKey(9, 9))
	w := newPgWorld(t)
	w.clk = clk
	a := w.device()
	tk := &pgTok{key: pgKey(8, 8)}
	withWay(a, srv, tk)
	bInA, _ := pgLink2(t, a, b)
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	id := srv.node.String()
	if err := a.s.PageAddStore(context.Background(), srv.path, pgCS2(t, tk.key, clk.Now())); err != nil {
		t.Fatal(err)
	}
	pgTake(t, a, bInA, srv, b, pages.RingCard)
	pgDue(a)
	if pgSteps(tk) != 0 || a.s.pg.st.stores[id].Held != PageWarnKeyMismatch {
		t.Fatal("setup: not held")
	}
	if err := a.s.PageTokenGo(id); err != nil {
		t.Fatal(err)
	}
	ps := a.s.pg.st.stores[id]
	if !bytes.Equal(ps.KeyOK, pgKey(8, 8)) || len(ps.KeyOKWith) != 1 || !bytes.Equal(ps.KeyOKWith[0], pgKey(9, 9)) {
		t.Fatalf("setup: the choice %+v", ps)
	}
	tk.mu.Lock()
	tk.key = pgKey(8, 9) // key B, on the same way
	tk.mu.Unlock()
	pgDue(a)
	ps = a.s.pg.st.stores[id]
	if !bytes.Equal(ps.Key, pgKey(8, 9)) {
		t.Fatalf("setup: the way's key not read: %x", ps.Key)
	}
	if others := func() [][]byte {
		done, err := a.s.pageReady()
		if err != nil {
			t.Fatal(err)
		}
		defer done()
		return a.s.pageKeyOthers(id, ps.Key)
	}(); len(others) != 1 || !bytes.Equal(others[0], pgKey(9, 9)) {
		t.Fatalf("setup: other keys named %x", others)
	}
	if pgSteps(tk) != 0 || ps.Held != PageWarnKeyMismatch {
		t.Fatalf("key B went on on the choice for key A: %d steps, held %q", pgSteps(tk), ps.Held)
	}
}
