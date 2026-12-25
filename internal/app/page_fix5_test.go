package app

// Social slice 5, fix round (review 5): each finding's test, and the
// tests that kill the review's surviving mutants.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

func pgReadGets(srvs ...*pgSrv) []int {
	var out []int
	for _, s := range srvs {
		s.mu.Lock()
		out = append(out, s.readGets)
		s.mu.Unlock()
	}
	return out
}

// TestPageReadOneStorePerRead (M4): a contact on three stores. Every read
// of a day asks one store, the store of the day, and the others nothing;
// the daily compare is set once a day, not run at the read.
func TestPageReadOneStorePerRead(t *testing.T) {
	n := newPg5Net(t)
	s1, s2, s3 := n.store(), n.store(), n.store()
	a, r := n.account(s1, s2, s3), n.account(s1)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	pgPost(t, a, "hello")
	before := pgReadGets(s1, s2, s3)
	var store string
	for i := range 5 {
		v, err := pgRead5(t, r, aInR, pages.RingPage)
		if err != nil || !slices.Equal(pgItemTexts(v), []string{"hello"}) {
			t.Fatalf("read %d: %+v %v", i, v, err)
		}
		if store != "" && v.Store != store {
			t.Fatalf("read %d from %s, the store of the day is %s", i, v.Store, store)
		}
		store = v.Store
		n.clk.add(time.Minute)
	}
	after := pgReadGets(s1, s2, s3)
	asked := 0
	for i, s := range []*pgSrv{s1, s2, s3} {
		if after[i] > before[i] {
			asked++
			if s.node.String() != store {
				t.Fatalf("%s was asked; the store of the day is %s", s.node, store)
			}
		}
	}
	if asked != 1 {
		t.Fatalf("five reads asked %d stores (gets %v → %v)", asked, before, after)
	}
	if len(r.cmps) != 1 {
		t.Fatalf("%d compares set on one day", len(r.cmps))
	}
	n.clk.add(24 * time.Hour)
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	if len(r.cmps) != 2 {
		t.Fatalf("%d compares set over two days", len(r.cmps))
	}
}

// TestPageReadDailyCompareCatchesMismatch (M4): the store of the day
// serves a door naming no token key for a store; another of the
// contact's stores holds a newer door naming another key than the
// reader's. The read sees nothing; the day's compare fetches the other
// store's door, only the door, and the key-mismatch is caught.
func TestPageReadDailyCompareCatchesMismatch(t *testing.T) {
	n := newPg5Net(t)
	s1, s2 := n.store(), n.store()
	a, r := n.account(s1, s2), n.account(s2)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	pgPost(t, a, "one")
	s1.down = true // s2 alone gets the door naming a's key
	n.clk.add(time.Minute)
	pgTakeKey(t, a, s2, pgKey(2, 2))
	_ = a.publish(t)
	s1.down = false
	pgTakeKey(t, r, s2, pgKey(1, 1))
	pgStick(r, aInR, s1)
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	if ws, _ := r.s.PageWarnings(); slices.Contains(pgKinds(ws), PageWarnKeyMismatch) {
		t.Fatal("setup: the store of the day's door already names the key")
	}
	if len(r.cmps) != 1 {
		t.Fatalf("%d compares set", len(r.cmps))
	}
	g := pgReadGets(s1, s2)
	r.cmps[0]()
	d := pgReadGets(s1, s2)
	if d[0] != g[0] || d[1] != g[1]+1 {
		t.Fatalf("the compare asked s1 %d and s2 %d times; want 0 and 1 (the door)", d[0]-g[0], d[1]-g[1])
	}
	if ws, _ := r.s.PageWarnings(); !slices.Contains(pgKinds(ws), PageWarnKeyMismatch) {
		t.Fatalf("the compare did not catch the mismatch: %v", pgKinds(ws))
	}
}

// TestPageReadFailoverKeepsVerifiedFloor (L1; the review's probe with the
// store of the day set): s1 serves the newest door, then junk for its
// room; s2's door is older. The read does not fall to s2's older page.
func TestPageReadFailoverKeepsVerifiedFloor(t *testing.T) {
	n := newPg5Net(t)
	s1, s2 := n.store(), n.store()
	a, r := n.account(s1, s2), n.account(s1)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	pgPost(t, a, "one")
	pgStick(r, aInR, s1)
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	s2.down = true
	n.clk.add(time.Minute)
	c := n.account(s1)
	pgConnect(t, a, c, pages.ModeLink) // a's doors gain a row: a newer door on s1 only
	_, _ = a.s.PagePost(context.Background(), PagePostInput{Text: "two"})
	s2.down = false
	door := r.s.pg.st.claims[aInR].Grant.Door(pages.RingPage)
	s1.lie = func(slot pages.Slot, name string) []byte {
		if name == pagestore.HeadName && slot != door {
			return bytes.Repeat([]byte{3}, 6000) // the room head
		}
		return nil
	}
	v, err := r.s.PageContactPage(context.Background(), aInR, pages.RingPage)
	if err == nil {
		t.Fatalf("shown %v from %s below the door this read verified", pgItemTexts(v), v.Store)
	}
	if !errors.Is(err, pages.ErrStale) {
		t.Fatalf("s2's older door: %v, want ErrStale", err)
	}
}

// TestPageReadSkipsRefusedDoor (L4): a door PageContactDoor refuses is
// not shown: a grant naming the reader's own door slots shows nothing.
func TestPageReadSkipsRefusedDoor(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a, r := n.account(s), n.account(s)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	pgPost(t, a, "theirs")
	pgPost(t, r, "mine")
	done, err := r.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	g := r.s.pg.st.claims[aInR].Grant
	for i, ring := range pageRings {
		sl := pages.SlotOf(pages.DoorSigner(r.owner(), ring).Public().(ed25519.PublicKey))
		g.Doors[i] = sl[:]
	}
	done()
	v, err := pgRead5(t, r, aInR, pages.RingPage)
	if err == nil || !errors.Is(err, ErrPageOwnDoor) {
		t.Fatalf("own doors as a contact's: %+v %v", v, err)
	}
}

// TestPageConnectRefusesOwnSlots (fix round 5): a grant naming this
// page's own door slots, or its pictures' slot, is refused at connect.
func TestPageConnectRefusesOwnSlots(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a := n.account(s)
	done, err := a.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	own, err := a.s.pageGrantOwn()
	done()
	if err != nil {
		t.Fatal(err)
	}
	other := make([]byte, 32)
	rand.Read(other)
	var P [pages.KeySize]byte
	rand.Read(P[:])
	for i, mod := range []func(g *pages.Grant){
		func(g *pages.Grant) { g.Doors[1] = bytes.Repeat([]byte{1}, pages.SlotSize) }, // card door own
		func(g *pages.Grant) { g.Doors[0] = bytes.Repeat([]byte{1}, pages.SlotSize) }, // page door own
		func(g *pages.Grant) { // the pictures' slot only
			g.Doors = [][]byte{bytes.Repeat([]byte{1}, pages.SlotSize), bytes.Repeat([]byte{2}, pages.SlotSize)}
		},
	} {
		g := own
		g.Doors = [][]byte{bytes.Clone(own.Doors[0]), bytes.Clone(own.Doors[1])}
		mod(&g)
		if _, err := a.s.pageConnected(context.Background(), other, P, &g, false); !errors.Is(err, ErrPairOwnSlots) {
			t.Fatalf("case %d: %v", i, err)
		}
	}
	if len(a.s.pg.st.contacts) != 0 {
		t.Fatal("a contact was added")
	}
}

// pgRevokedPhone is an account (acct) whose good device is on d, and a
// phone the account unlinked, as seen by seer.
func pgRevokedPhone(t *testing.T, good, seer *pgDevice) (cert []byte, phone *identity.Identity) {
	t.Helper()
	acct, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	phone, err = identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	pgBecome(t, good, acct.PublicKey(), acct.PublicKey())
	cert = acct.IssueDeviceCertFor(phone.PublicKey(), "phone", time.Now().UnixMilli()).Marshal()
	seer.s.deviceMu.Lock()
	if seer.s.peerRevoked == nil {
		seer.s.peerRevoked = map[string]bool{}
	}
	seer.s.peerRevoked[peerRevKey(acct.PublicKey(), phone.PublicKey())] = true
	seer.s.deviceMu.Unlock()
	if !seer.s.leafRevoked(cert) {
		t.Fatal("setup: the phone is not seen as revoked")
	}
	return cert, phone
}

// pgBecome makes d's credential cred, its peer id devPub's.
func pgBecome(t *testing.T, d *pgDevice, devPub, cred []byte) {
	t.Helper()
	pk, err := crypto.UnmarshalEd25519PublicKey(devPub)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPublicKey(pk)
	if err != nil {
		t.Fatal(err)
	}
	d.s.myCredential = cred
	d.s.pg.pair.self = id.String()
}

// TestPageConnectRefusesRevoked (M3; the review's probe, and its scanner
// side): an unlinked device of a contact, holding a code, can neither
// re-pair as the account (it scans a's code) nor connect (a scans its
// code); the pair key stays.
func TestPageConnectRefusesRevoked(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a, good := n.account(s), n.account(s)
	cert, phone := pgRevokedPhone(t, good, a)
	pgConnect(t, a, good, pages.ModeLink)
	var cid, before string
	for id, c := range a.s.pg.st.contacts {
		cid, before = id, c.Pair
	}
	thief := n.account(s)
	pgBecome(t, thief, phone.PublicKey(), cert)
	// The thief scans a's code: a refuses.
	errs := dialTo(thief, a)
	code, err := a.s.PageCodeMake(pages.ModeLink)
	if err != nil {
		t.Fatal(err)
	}
	_, rerr := thief.s.PageCodeRedeem(context.Background(), code, false)
	ierr := <-errs
	if rerr == nil || !errors.Is(ierr, ErrPairCred) || a.s.pg.st.contacts[cid].Pair != before {
		t.Fatalf("issuer side: scanner %v, issuer %v, pair key replaced %v", rerr, ierr, a.s.pg.st.contacts[cid].Pair != before)
	}
	// a scans the thief's code: a refuses.
	dialTo(a, thief)
	code, err = thief.s.PageCodeMake(pages.ModeLink)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.PageCodeRedeem(context.Background(), code, false); !errors.Is(err, ErrPairCred) {
		t.Fatalf("scanner side: %v", err)
	}
	if a.s.pg.st.contacts[cid].Pair != before || len(a.s.pg.st.contacts) != 1 {
		t.Fatal("scanner side: the contact changed")
	}
}

// TestPageReadFollowsNotice (L5): a contact that adds a store names it in
// its doors' notice; with the grant's store gone, the reader reads the
// new one, through the grant's relay (pageReadOpen falls to its own).
func TestPageReadFollowsNotice(t *testing.T) {
	n := newPg5Net(t)
	s1, s2 := n.store(), n.store()
	a, r := n.account(s1), n.account(s1)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	if err := a.s.PageAddStore(context.Background(), s2.path, s2.code()); err != nil {
		t.Fatal(err)
	}
	pgPost(t, a, "moved")
	r.s.pg.device = func(path string) (pageDevice, error) {
		id, err := pageStoreID(path)
		if err != nil {
			return nil, err
		}
		for _, s := range n.stores {
			if s.node.String() == id {
				return pgDev{s}, nil
			}
		}
		return nil, errors.New("no such store")
	}
	pgStick(r, aInR, s1)
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	s1.down = true
	n.clk.add(time.Minute)
	v, err := r.s.PageContactPage(context.Background(), aInR, pages.RingPage)
	if err != nil || v.Store != s2.node.String() || !slices.Equal(pgItemTexts(v), []string{"moved"}) {
		t.Fatalf("the store the notice names: %+v %v", v, err)
	}
}

// pgBlockReader holds every get until release, and answers max bytes.
type pgBlockReader struct {
	started chan int64
	release chan struct{}
}

func (r pgBlockReader) Get(_ context.Context, _ pages.Slot, _ string, max int64) ([]byte, error) {
	r.started <- max
	<-r.release
	return make([]byte, max), nil
}
func (r pgBlockReader) Close() error { return nil }

// TestPageGetReservesMeter (L8): two gets for one contact at once cannot
// both spend what is left: the second, with less than its ask left, is
// not made (fix round 5 r2, L-a: no partial get).
func TestPageGetReservesMeter(t *testing.T) {
	w := newPgWorld(t)
	d := w.device()
	d.s.pg.rd.cap = 3 << 19 // 1.5 MiB
	rd := pgBlockReader{started: make(chan int64, 2), release: make(chan struct{})}
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := d.s.pageGet(context.Background(), "c", rd, pages.Slot{}, "x", 1<<20)
			errs <- err
		}()
	}
	asked := <-rd.started
	var second error
	select {
	case second = <-errs:
	case n := <-rd.started:
		second = fmt.Errorf("a second get was made, for %d bytes", n)
	}
	close(rd.release)
	wg.Wait()
	if asked != 1<<20 || !errors.Is(second, ErrPageMeter) || len(rd.started) != 0 || d.s.pg.rd.meter["c"].used > 3<<19 {
		t.Fatalf("two gets at once: the first asked %d, the second %v, used %d, against a day of %d", asked, second, d.s.pg.rd.meter["c"].used, 3<<19)
	}
}

// TestPageForgetKeepsMeterInFlight (L8, a re-pair during a get): what a
// get in flight reserved stays charged when the contact's pages are
// forgotten under it.
func TestPageForgetKeepsMeterInFlight(t *testing.T) {
	w := newPgWorld(t)
	d := w.device()
	rd := pgBlockReader{started: make(chan int64, 1), release: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = d.s.pageGet(context.Background(), "c", rd, pages.Slot{}, "x", 1<<20)
	}()
	<-rd.started
	d.s.pageReadForget("c")
	close(rd.release)
	<-done
	d.s.pg.rd.mu.Lock()
	m := d.s.pg.rd.meter["c"]
	d.s.pg.rd.mu.Unlock()
	if m == nil || m.used != 1<<20 {
		t.Fatalf("after a forget during a get of 1 MiB the meter holds %v", m)
	}
}

// TestPageSpendWaitsForKeyShown (L7): a way whose key came from a
// contact's grant issues at once; its spend may come before the key's
// naming time. The spend waits until a door read back from another store
// names the key (the naming brought to now); a read back that fails keeps
// it waiting.
func TestPageSpendWaitsForKeyShown(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv, home := newPgSrv(t, clk), newPgSrv(t, clk)
	a := pg5AccountOn(t, clk, home)
	var cid pages.ContactID
	var P [pages.KeySize]byte
	rand.Read(cid[:])
	rand.Read(P[:])
	pgAddContact(t, a, cid, P)
	tk := &pgTok{key: pgKey(5, 5)}
	var seen []bool
	named := func() bool {
		_, door := pgDoor(home, a.owner(), pages.RingCard)
		return len(door) > 0 && bytes.Contains(pgNoticeKeys(t, a, home, door), tk.key)
	}
	a.s.pg.device = func(path string) (pageDevice, error) {
		if path == home.path {
			return pgDev{home}, nil
		}
		return pg5IssueDev{pgTokDev{pgDev{srv}, tk}, named, &seen}, nil
	}
	// The read back fails while blind is set: the store will not show the
	// card door to its owner after it was put.
	cardKey := pages.DoorSigner(a.owner(), pages.RingCard).Public().(ed25519.PublicKey)
	var blind, put bool
	home.seen = func(verb string, k ed25519.PublicKey, _ []byte) {
		if verb == pagestore.VerbPut && k.Equal(cardKey) {
			put = true
		}
	}
	cardSlot := pages.SlotOf(cardKey)
	home.busy = func(sl pages.Slot, name string) bool { return blind && put && sl == cardSlot }
	ctx := context.Background()
	pgDue(a)
	if err := a.s.PageAddStore(ctx, srv.path, pgCS2(t, tk.key, clk.Now())); err != nil {
		t.Fatal(err)
	}
	pgDue(a) // the issue, at once (the contact's key)
	id := srv.node.String()
	ps := a.s.pg.st.stores[id]
	if pgSteps(tk) != 1 {
		t.Fatalf("setup: %d steps", pgSteps(tk))
	}
	// The naming time drawn late in its window, after the spend's.
	done, _ := a.s.pageReady()
	ps.KeyAt = clk.Now().Add(69 * time.Minute).Unix()
	a.s.pg.st.self.NextRefresh = ps.KeyAt
	done()
	clk.add(61 * time.Minute) // the spend is due, the naming is not
	pgDue(a)
	if pgSteps(tk) != 1 || ps.Held != PageWarnKeyUnnamed || ps.KeyAt != clk.Now().Unix() {
		t.Fatalf("the spend before the key was shown: %d steps, held %q, KeyAt %d", pgSteps(tk), ps.Held, ps.KeyAt-clk.Now().Unix())
	}
	_, unnamed := pgDoor(home, a.owner(), pages.RingCard)
	blind = true
	pgDue(a) // named and put on home, but not read back
	if pgSteps(tk) != 1 || len(ps.KeyShown) != 0 {
		t.Fatalf("a spend with no read back: %d steps, shown %x", pgSteps(tk), ps.KeyShown)
	}
	blind = false
	// The store answers the pass's first read with the door that names the key,
	// and the read back with the one before it: that door reads back well, and
	// does not show the key.
	reads, served := 0, 0
	home.lie = func(sl pages.Slot, name string) []byte {
		if sl != cardSlot || name != pagestore.HeadName {
			return nil
		}
		if reads++; reads == 1 {
			return nil
		}
		served++
		return unnamed
	}
	clk.add(pageUnnamedRetry)
	pgDue(a)
	if served == 0 {
		t.Fatal("setup: the old door was not read back")
	}
	if pgSteps(tk) != 1 || len(ps.KeyShown) != 0 {
		t.Fatalf("a spend on a door without the key: %d steps, shown %x", pgSteps(tk), ps.KeyShown)
	}
	home.lie = nil
	clk.add(pageUnnamedRetry)
	pgDue(a)
	// The spend: pg5IssueDev's step and the allocation's open, two counts.
	if pgSteps(tk) != 3 || len(seen) != 1 || !seen[0] || !bytes.Equal(ps.KeyShown, tk.key) {
		t.Fatalf("after the read back: %d steps, named at the spend %v", pgSteps(tk), seen)
	}
}

// pg5IssueDev is a way whose key a contact gave: the issue first (an
// hour to the spend), then the spend, which records whether the key was
// then named in the door on the other store.
type pg5IssueDev struct {
	pgTokDev
	named func() bool
	seen  *[]bool
}

func (d pg5IssueDev) TokenSpendNext() (bool, error) {
	d.tk.mu.Lock()
	defer d.tk.mu.Unlock()
	return d.tk.steps >= 1, nil
}

func (d pg5IssueDev) TokenStep(ctx context.Context, a ed25519.PrivateKey, v, rv uint64) (time.Time, bool, error) {
	d.tk.mu.Lock()
	d.tk.steps++
	n := d.tk.steps
	d.tk.mu.Unlock()
	if n == 1 {
		return d.srv.clk.Now().Add(time.Hour), false, nil
	}
	*d.seen = append(*d.seen, d.named())
	return d.pgTokDev.TokenStep(ctx, a, v, rv)
}

// TestPagePairListensOnlyWithLiveCode (the page-pair leak): the issuer's
// handler is registered while a code lives, and not once it is redeemed
// or past its life.
func TestPagePairListensOnlyWithLiveCode(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a, b := n.account(s), n.account(s)
	var mu sync.Mutex
	var states []bool
	a.s.pg.pair.listen = func(on bool) {
		mu.Lock()
		states = append(states, on)
		mu.Unlock()
	}
	want := func(w ...bool) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if !slices.Equal(states, w) {
			t.Fatalf("registered %v, want %v", states, w)
		}
	}
	a.s.pagePairSync()
	want()
	pgConnect(t, a, b, pages.ModeMeet) // a code, then redeemed
	want(true, false)
	if _, err := a.s.PageCodeMake(pages.ModeMeet); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.PageCodeMake(pages.ModeLink); err != nil {
		t.Fatal(err)
	}
	want(true, false, true)
	n.clk.add(pages.ModeMeet.TTL() + time.Second)
	a.s.pagePairSync() // the meet code's end: the link code lives
	want(true, false, true)
	n.clk.add(pages.ModeLink.TTL())
	a.s.pagePairSync()
	want(true, false, true, false)
}

// ---- the review's surviving mutants ----

// TestPageSeenKeepsNewer (m03): a read that ran beside a newer one does
// not move the ring's Last back.
func TestPageSeenKeepsNewer(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a, r := n.account(s), n.account(s)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	newer := pages.Seen{DoorVersion: 10, Epoch: 1, RoomVersion: 7}
	if err := r.s.pageSeen(aInR, pages.RingPage, newer); err != nil {
		t.Fatal(err)
	}
	for _, older := range []pages.Seen{{DoorVersion: 9, Epoch: 1, RoomVersion: 9}, {DoorVersion: 10, Epoch: 1, RoomVersion: 6}} {
		if err := r.s.pageSeen(aInR, pages.RingPage, older); err != nil {
			t.Fatal(err)
		}
		if got := r.s.pg.st.claims[aInR].Seen[fmt.Sprint(pages.RingPage)]; got != newer {
			t.Fatalf("Last moved back to %+v", got)
		}
	}
}

// TestPageRepairForgetsAndKeepsMeter (m04, m10): a contact connecting
// again (a re-pair) drops the page shown of it, and keeps the day's
// meter: a used-up day stays used up.
func TestPageRepairForgetsAndKeepsMeter(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a, r := n.account(s), n.account(s)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	pgPost(t, a, "hello")
	r.s.pg.rd.cap = 1 << 20
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	if r.s.PageContactCached(aInR, pages.RingPage) == nil {
		t.Fatal("setup: nothing cached")
	}
	for i := 0; i < 500; i++ {
		if _, err := r.s.PageContactPage(context.Background(), aInR, pages.RingPage); errors.Is(err, ErrPageMeter) {
			break
		}
	}
	if _, err := r.s.PageContactPage(context.Background(), aInR, pages.RingPage); !errors.Is(err, ErrPageMeter) {
		t.Fatalf("setup: the meter is not used up: %v", err)
	}
	if again, _ := pgConnect(t, r, a, pages.ModeLink); again != "" {
		_ = again
	}
	if v := r.s.PageContactCached(aInR, pages.RingPage); v != nil {
		t.Fatal("the page shown before the re-pair is still held")
	}
	if _, err := r.s.PageContactPage(context.Background(), aInR, pages.RingPage); !errors.Is(err, ErrPageMeter) {
		t.Fatalf("the re-pair gave the day back: %v", err)
	}
}

// TestPageReadDropsDeadSession (m05): a read session that failed is
// dropped; the next read opens a new one.
func TestPageReadDropsDeadSession(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a, r := n.account(s), n.account(s)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	pgPost(t, a, "hello")
	if _, err := pgRead5(t, r, aInR, pages.RingPage); err != nil {
		t.Fatal(err)
	}
	opened := s.reads
	r.s.pg.rd.mu.Lock()
	sess := r.s.pg.rd.sess[s.path]
	r.s.pg.rd.mu.Unlock()
	r.s.pg.rd.mu.Lock()
	r.s.pg.rd.sess[s.path] = pgDeadReader{sess}
	r.s.pg.rd.mu.Unlock()
	if _, err := r.s.PageContactPage(context.Background(), aInR, pages.RingPage); err == nil {
		t.Fatal("setup: a dead session read")
	}
	if _, err := r.s.PageContactPage(context.Background(), aInR, pages.RingPage); err != nil || s.reads != opened+1 {
		t.Fatalf("after a dead session: %v, %d sessions opened", err, s.reads-opened)
	}
}

// pgDeadReader is a session whose stream is gone.
type pgDeadReader struct{ pageReader }

func (pgDeadReader) Get(context.Context, pages.Slot, string, int64) ([]byte, error) {
	return nil, errors.New("stream reset")
}

// TestPageClaimLegacyKeyAgesWithClaim (m12): a key in a claim written by
// 4b (no time of its own) ages with the claim: it counts while the claim
// is fresh and not after.
func TestPageClaimLegacyKeyAgesWithClaim(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a, r := n.account(s), n.account(s)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	pgTakeKey(t, r, s, pgKey(1, 1))
	done, err := r.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	cl := r.s.pg.st.claims[aInR]
	cl.Stores = []pageKey{{Node: s.node.String(), Key: pgKey(2, 2)}}
	cl.At = n.clk.Now().Unix()
	done()
	if ws, _ := r.s.PageWarnings(); !slices.Contains(pgKinds(ws), PageWarnKeyMismatch) {
		t.Fatalf("a 4b key in a fresh claim: %v", pgKinds(ws))
	}
	n.clk.add(pageClaimLife + time.Hour)
	if ws, _ := r.s.PageWarnings(); slices.Contains(pgKinds(ws), PageWarnKeyMismatch) {
		t.Fatalf("a 4b key past the claim's life: %v", pgKinds(ws))
	}
}

// TestPageContactTokenKeySkipsGone (m15): a contact no longer in the
// table gives no token key to a way.
func TestPageContactTokenKeySkipsGone(t *testing.T) {
	w := newPgWorld(t)
	a := w.device()
	pgHome(t, a, w.store())
	var cid pages.ContactID
	rand.Read(cid[:])
	var P [pages.KeySize]byte
	rand.Read(P[:])
	pgAddContact(t, a, cid, P)
	done, err := a.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	k := contactKey(cid)
	a.s.pg.st.claims[k] = &pageClaim{Grant: &pages.Grant{Keys: []pages.GrantKey{{Node: "store", Key: []byte("key")}}}}
	if got := a.s.pageContactTokenKey("store"); !bytes.Equal(got, []byte("key")) {
		t.Fatalf("setup: %q", got)
	}
	c := a.s.pg.st.contacts[k]
	c.Gone = true
	a.s.pg.st.contacts[k] = c
	if got := a.s.pageContactTokenKey("store"); got != nil {
		t.Fatalf("a gone contact's key: %q", got)
	}
}

// TestPageClaimKeysCapped (L3): a contact naming eight new keys in every
// door cannot grow its claim past maxClaimKeys; the latest door's keys
// are all kept.
func TestPageClaimKeysCapped(t *testing.T) {
	var ids []string
	for range 8 {
		ids = append(ids, newPgID(t).String())
	}
	var union []pageKey
	for door := range 20 {
		now := int64(1000 + door)
		var named []pageKey
		for i, id := range ids {
			named = append(named, pageKey{Node: id, Key: pgKey(byte(door+1), byte(i+1)), At: now})
		}
		union = capClaimKeys(canonKeys(append(named, union...)), now)
		if len(union) > maxClaimKeys {
			t.Fatalf("door %d: %d keys kept", door, len(union))
		}
		for _, k := range named {
			if !slices.ContainsFunc(union, func(x pageKey) bool { return pageKeyEqual(x, k) }) {
				t.Fatalf("door %d: a key the latest door named was cut", door)
			}
		}
	}
	if len(union) != maxClaimKeys {
		t.Fatalf("%d keys kept, want %d", len(union), maxClaimKeys)
	}
	// A latest door that names one store's several keys keeps them all,
	// above the cut for older keys (maxClaimKeysOld a store).
	now := int64(2000)
	var named []pageKey
	for i := range 5 {
		named = append(named, pageKey{Node: ids[0], Key: pgKey(99, byte(i+1)), At: now})
	}
	union = capClaimKeys(canonKeys(append(named, union...)), now)
	for _, k := range named {
		if !slices.ContainsFunc(union, func(x pageKey) bool { return pageKeyEqual(x, k) }) {
			t.Fatalf("one store's keys the latest door named were cut to the older keys' share: %v", union)
		}
	}
}

// pgErrReader answers every get with err.
type pgErrReader struct{ err error }

func (r pgErrReader) Get(context.Context, pages.Slot, string, int64) ([]byte, error) {
	return nil, r.err
}
func (pgErrReader) Close() error { return nil }

// TestPageGetCharges (H1): a get that failed costs what the reader says
// crossed the wire; one refused from the header all it asked (r2, L-a); any other
// failure all it asked, since what it cost cannot be known.
func TestPageGetCharges(t *testing.T) {
	w := newPgWorld(t)
	d := w.device()
	for _, c := range []struct {
		err  error
		want int64
	}{
		{&pagestore.ReadError{N: 5000, Err: pagestore.ErrMismatch}, 5000},
		{&pagestore.ReadError{Err: pagestore.ErrRefused}, 0},
		{pagestore.ErrTooBig, 1 << 20}, // fix round 5 r2, L-a: body may come before the reset
		{errors.New("stream reset"), 1 << 20},
		{pagestore.ErrRefused, 1 << 20}, // a reader that does not say
	} {
		d.s.pg.rd.meter = nil
		_, _ = d.s.pageGet(context.Background(), "c", pgErrReader{c.err}, pages.Slot{}, "x", 1<<20)
		if got := d.s.pg.rd.meter["c"].used; got != c.want {
			t.Fatalf("%v: charged %d, want %d", c.err, got, c.want)
		}
	}
}

// TestPageReadJunkStoreDoesNotBurnDay (M2; the review's probe with the
// store of the day set): a store answering every head with an object's
// largest size is refused from the header (a door is at most
// maxDoorHead), benched for the day, and costs the meter one door ask; the
// contact's honest store is read every time.
func TestPageReadJunkStoreDoesNotBurnDay(t *testing.T) {
	n := newPg5Net(t)
	bad, good := n.store(), n.store()
	a, r := n.account(bad, good), n.account(good)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	pgPost(t, a, "hello")
	junk := bytes.Repeat([]byte{7}, pages.MaxObject)
	bad.lie = func(_ pages.Slot, name string) []byte {
		if name == pagestore.HeadName {
			return junk
		}
		return nil
	}
	pgStick(r, aInR, bad)
	for i := range 15 {
		v, err := pgRead5(t, r, aInR, pages.RingPage)
		if err != nil || !slices.Equal(pgItemTexts(v), []string{"hello"}) || v.Store != good.node.String() {
			t.Fatalf("read %d: %+v %v", i, v, err)
		}
		n.clk.add(time.Minute)
	}
	if used := r.s.pg.rd.meter[aInR].used; used > 1<<20 || bad.sent != 0 {
		t.Fatalf("the junk store cost %d of the day; it sent %d", used, bad.sent)
	}
}
