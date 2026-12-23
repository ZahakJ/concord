package pagestore

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"

	"github.com/ZahakJ/concord/internal/pages"
)

func sb(s pages.Slot) []byte { return s[:] }

// signedReq builds a request signed by priv for node, so a test can bend
// one field at a time.
func signedReq(c *Client, verb string, priv ed25519.PrivateKey, name string, version uint64, body []byte) Request {
	r := Request{Verb: verb, Name: name, Version: version, Expiry: c.expiry()}
	if verb == VerbOpen {
		r.Kind = "code"
	}
	Sign(&r, []byte(c.Node), priv, body)
	return r
}

// verbCase is one signed verb against a live allocation and slot.
type verbCase struct {
	verb string
	key  func(o *owner) ed25519.PrivateKey
	name func(o *owner, body []byte) string
	body func(t *testing.T, o *owner) []byte
}

func verbCases(n *node) []verbCase {
	return []verbCase{
		{VerbOpen, func(o *owner) ed25519.PrivateKey { return o.A }, func(*owner, []byte) string { return "" },
			func(t *testing.T, o *owner) []byte {
				code, err := n.st.NewCode()
				if err != nil {
					t.Fatal(err)
				}
				return []byte(code)
			}},
		{VerbRenew, func(o *owner) ed25519.PrivateKey { return o.A }, func(*owner, []byte) string { return "" }, func(*testing.T, *owner) []byte { return nil }},
		{VerbPut, func(o *owner) ed25519.PrivateKey { return o.W }, func(_ *owner, b []byte) string { return ObjectName(b) }, func(t *testing.T, _ *owner) []byte { return blob(t, 1000) }},
		{VerbDel, func(o *owner) ed25519.PrivateKey { return o.W }, func(*owner, []byte) string { return "x" }, func(*testing.T, *owner) []byte { return nil }},
		{VerbDrop, func(o *owner) ed25519.PrivateKey { return o.W }, func(*owner, []byte) string { return "" }, func(*testing.T, *owner) []byte { return nil }},
	}
}

// TestVerbsRefuseWrongKey: §10 slice 2, "every verb with a wrong key is
// refused". A request whose signature is by another key than the one it
// names, or by a key that holds no allocation or slot, is refused.
func TestVerbsRefuseWrongKey(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	stranger := newKey(t)
	for _, vc := range verbCases(n) {
		body := vc.body(t, o)
		// Signed by a stranger but naming the owner's key.
		r := signedReq(c, vc.verb, stranger, vc.name(o, body), 1<<40, body)
		r.Key = pub(vc.key(o))
		wantRefused(t, c.send(ctx(t), r, body))
		// Signed by a stranger naming itself: it holds nothing here. (open
		// is the exception: a stranger with a code may open its own.)
		if vc.verb != VerbOpen {
			r = signedReq(c, vc.verb, stranger, vc.name(o, body), 1<<40, body)
			if err := c.send(ctx(t), r, body); err == nil {
				t.Fatalf("%s by a key with nothing here was taken", vc.verb)
			}
		}
	}
	// slot: A signs, but the claim is not by W.
	w2 := newKey(t)
	sl := pages.SlotOf(pub(w2))
	r := Request{Verb: VerbSlot, Name: hex.EncodeToString(sl[:]), Version: 1 << 40, Expiry: c.expiry()}
	r.Claim = ed25519.Sign(stranger, ClaimMessage([]byte(c.Node), pub(w2), pub(o.A), r.Version, r.Expiry))
	Sign(&r, []byte(c.Node), o.A, pub(w2))
	wantCode(t, c.send(ctx(t), r, pub(w2)), CodeRefused)
	// A contact who knows a W.pub cannot take its slot: it has no W.
	other := newOwner(t, []byte(n.h.ID()))
	code, _ := n.st.NewCode()
	if err := c.Open(ctx(t), other.A, "code", []byte(code), 1); err != nil {
		t.Fatal(err)
	}
	r = Request{Verb: VerbSlot, Name: hex.EncodeToString(sl[:]), Version: 2, Expiry: c.expiry()}
	Sign(&r, []byte(c.Node), other.A, pub(w2))
	wantCode(t, c.send(ctx(t), r, pub(w2)), CodeRefused)
	// A head signed by another key than the slot's is refused.
	if err := c.PutHead(ctx(t), o.W, newOwner(t, nil).room(t, 1), 1); err == nil {
		t.Fatal("a head signed by another key was taken")
	}
	if _, err := c.Get(ctx(t), o.slot(), HeadName, 1<<20); err != ErrRefused {
		t.Fatalf("after refusals the slot has a head: %v", err)
	}
}

// TestVerbsRefuseWrongNode: a request signed for another node id is refused,
// for every verb, and a `del` recorded at a second store and replayed here
// deletes nothing (§10 slice 2; §8 "replays a del or drop").
func TestVerbsRefuseWrongNode(t *testing.T) {
	clk := newClock()
	a := startNode(t, testConfig(t.TempDir(), clk))
	b := startNode(t, testConfig(t.TempDir(), clk))
	ca, cb := a.client(clk), b.client(clk)
	o := newOwner(t, []byte(a.h.ID()))
	setup(t, a, ca, o)
	// The same owner's keys on store b (the allocation key differs by node,
	// the room key does not).
	ob := *o
	ob.A = pages.AllocationSigner(o.O, []byte(b.h.ID()))
	setup(t, b, cb, &ob)

	obj := blob(t, 4096)
	if err := ca.Put(ctx(t), o.W, obj, 10); err != nil {
		t.Fatal(err)
	}
	if err := cb.Put(ctx(t), o.W, obj, 10); err != nil {
		t.Fatal(err)
	}
	// Recorded at b: a del at version 11. Replayed at a: refused.
	del := signedReq(cb, VerbDel, o.W, ObjectName(obj), 11, nil)
	if err := cb.send(ctx(t), del, nil); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, ca.send(ctx(t), del, nil))
	if got, err := ca.Get(ctx(t), o.slot(), ObjectName(obj), 1<<20); err != nil || !bytes.Equal(got, obj) {
		t.Fatalf("a del replayed from store b deleted at store a: %v", err)
	}
	drop := signedReq(cb, VerbDrop, o.W, "", 12, nil)
	wantRefused(t, ca.send(ctx(t), drop, nil))

	// Every verb, signed for b, sent to a.
	for _, vc := range verbCases(a) {
		body := vc.body(t, o)
		r := signedReq(cb, vc.verb, vc.key(o), vc.name(o, body), 1<<40, body)
		wantRefused(t, ca.send(ctx(t), r, body))
	}
	w2 := newKey(t)
	sl := pages.SlotOf(pub(w2))
	r := Request{Verb: VerbSlot, Name: hex.EncodeToString(sl[:]), Version: 1 << 40, Expiry: cb.expiry()}
	r.Claim = ed25519.Sign(w2, ClaimMessage([]byte(cb.Node), pub(w2), pub(o.A), r.Version, r.Expiry))
	Sign(&r, []byte(cb.Node), o.A, pub(w2))
	wantRefused(t, ca.send(ctx(t), r, pub(w2)))
	head := o.room(t, 1)
	r = signedReq(cb, VerbPut, o.W, HeadName, 1, head)
	wantRefused(t, ca.send(ctx(t), r, head))
}

// TestVerbsRefuseStaleVersion: at or below the stored version every verb is
// refused, a writer is told the stored value, and nothing changes; a head
// is taken only at the stored version plus one and never at a lower epoch.
func TestVerbsRefuseStaleVersion(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o) // allocation counter 2

	// renew and slot: the allocation's counter.
	err := c.Renew(ctx(t), o.A, 2)
	wantCode(t, err, CodeStale)
	if err.(*WriterError).Version != 2 {
		t.Fatalf("stale reply says %d, want 2", err.(*WriterError).Version)
	}
	if err := c.AddSlot(ctx(t), o.A, newKey(t), 1); err == nil {
		t.Fatal("slot at a stale version was taken")
	}
	if err := c.Renew(ctx(t), o.A, 3); err != nil {
		t.Fatal(err)
	}
	// A replay of the same renew is stale.
	r := signedReq(c, VerbRenew, o.A, "", 4, nil)
	if err := c.send(ctx(t), r, nil); err != nil {
		t.Fatal(err)
	}
	wantCode(t, c.send(ctx(t), r, nil), CodeStale)
	// open: the allocation exists; a replayed open is refused.
	code, _ := n.st.NewCode()
	wantCode(t, c.Open(ctx(t), o.A, "code", []byte(code), 9), CodeRefused)

	// Heads: the stored one plus one.
	if err := c.PutHead(ctx(t), o.W, o.room(t, 5), 5); err != nil {
		t.Fatal(err)
	}
	for _, v := range []uint64{4, 5, 7} {
		err := c.PutHead(ctx(t), o.W, o.room(t, v), v)
		wantCode(t, err, CodeStale)
		if err.(*WriterError).Version != 5 {
			t.Fatalf("stale head reply says %d", err.(*WriterError).Version)
		}
	}
	// The request's version must be the head's own.
	wantCode(t, c.PutHead(ctx(t), o.W, o.room(t, 6), 7), CodeRefused)
	if err := c.PutHead(ctx(t), o.W, o.room(t, 6), 6); err != nil {
		t.Fatal(err)
	}
	// An epoch that falls: TestHeadEpochDoesNotFall.

	// put, del, drop: the slot's counter.
	obj := blob(t, 1000)
	if err := c.Put(ctx(t), o.W, obj, 100); err != nil {
		t.Fatal(err)
	}
	for _, v := range []uint64{99, 100} {
		wantCode(t, c.Put(ctx(t), o.W, blob(t, 10), v), CodeStale)
		wantCode(t, c.Del(ctx(t), o.W, ObjectName(obj), v), CodeStale)
		wantCode(t, c.Drop(ctx(t), o.W, v), CodeStale)
	}
	del := signedReq(c, VerbDel, o.W, ObjectName(obj), 101, nil)
	if err := c.send(ctx(t), del, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Put(ctx(t), o.W, obj, 102); err != nil {
		t.Fatal(err)
	}
	// The del, replayed after the object came back: stale, the object stays.
	wantCode(t, c.send(ctx(t), del, nil), CodeStale)
	if _, err := c.Get(ctx(t), o.slot(), ObjectName(obj), 1<<20); err != nil {
		t.Fatalf("a replayed del deleted: %v", err)
	}
	// A deleted head keeps its version: an old head cannot come back.
	if err := c.Del(ctx(t), o.W, HeadName, 103); err != nil {
		t.Fatal(err)
	}
	wantCode(t, c.PutHead(ctx(t), o.W, o.room(t, 6), 6), CodeStale)
	if err := c.PutHead(ctx(t), o.W, o.room(t, 7), 7); err != nil {
		t.Fatal(err)
	}
}

// TestHeadEpochDoesNotFall: a door of a lower epoch than the stored one is
// refused even at the next version. (A door's key is the same for every
// epoch, so this is the slot where it can happen.)
func TestHeadEpochDoesNotFall(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	o.W = pages.DoorSigner(o.O, pages.RingPage)
	setup(t, n, c, o)
	door := func(e uint32, v uint64) []byte {
		b, err := pages.BuildDoor(pages.DoorInput{Owner: o.O, Ring: pages.RingPage, Epoch: e, Removed: o.T,
			Members: []pages.Member{{ID: pages.ContactID{1}, Pair: [32]byte{2}}}, Version: v, Expiry: 1_900_000_000})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if err := c.PutHead(ctx(t), o.W, door(10, 1), 1); err != nil {
		t.Fatal(err)
	}
	wantCode(t, c.PutHead(ctx(t), o.W, door(9, 2), 2), CodeStale)
	if err := c.PutHead(ctx(t), o.W, door(11, 2), 2); err != nil {
		t.Fatal(err)
	}
	got, err := c.Get(ctx(t), o.slot(), HeadName, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if d, err := pages.ParseDoor(got, o.slot()); err != nil || d.Epoch != 11 || d.Version != 2 {
		t.Fatalf("door served: %v", err)
	}
}

// TestVerbsRefusePastExpiry: every verb past its expiry, or with an expiry
// further ahead than the store allows, is refused.
func TestVerbsRefusePastExpiry(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	w2 := newKey(t)
	for _, ahead := range []time.Duration{-time.Second, 0, MaxAhead*time.Second + time.Minute} {
		late := &Client{H: c.H, Node: c.Node, Now: clk.Now, Ahead: ahead}
		if ahead == 0 {
			// Signed now, to the next five-minute mark after five
			// minutes ahead (at most ten), then held for eleven.
			for _, vc := range verbCases(n) {
				body := vc.body(t, o)
				r := signedReq(c, vc.verb, vc.key(o), vc.name(o, body), 1<<40, body)
				clk.Add(11 * time.Minute)
				wantExpired(t, n, c.send(ctx(t), r, body))
				// Forged, it is the plain refusal: only a signer hears why.
				r.Sig[0] ^= 1
				wantRefused(t, c.send(ctx(t), r, body))
			}
			continue
		}
		for _, vc := range verbCases(n) {
			body := vc.body(t, o)
			r := signedReq(late, vc.verb, vc.key(o), vc.name(o, body), 1<<40, body)
			wantExpired(t, n, c.send(ctx(t), r, body))
		}
		wantExpired(t, n, late.AddSlot(ctx(t), o.A, w2, 1<<40))
		wantExpired(t, n, late.PutHead(ctx(t), o.W, o.room(t, 1), 1))
	}
}

// wantExpired: a request whose signature holds and whose expiry does not is
// told so, with the store's clock (review F12).
func wantExpired(t *testing.T, n *node, err error) {
	t.Helper()
	we, ok := err.(*WriterError)
	if !ok || we.Code != CodeExpired || we.Time != n.st.now().Unix() {
		t.Fatalf("got %v, want expired at the store's time", err)
	}
}

// TestFullStoreRefusesOpen: a full store refuses `open`, spends no code
// and evicts nothing.
func TestFullStoreRefusesOpen(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	cfg.MaxDisk = 2 * AllocBytes
	n := startNode(t, cfg)
	c := n.client(clk)
	var owners []*owner
	var objs [][]byte
	for range 2 {
		o := newOwner(t, []byte(n.h.ID()))
		setup(t, n, c, o)
		obj := blob(t, 64<<10)
		if err := c.Put(ctx(t), o.W, obj, 10); err != nil {
			t.Fatal(err)
		}
		owners, objs = append(owners, o), append(objs, obj)
	}
	code, _ := n.st.NewCode()
	late := newOwner(t, []byte(n.h.ID()))
	wantCode(t, c.Open(ctx(t), late.A, "code", []byte(code), 1), CodeFull)
	var codes int
	if err := n.st.db.QueryRow(`SELECT COUNT(*) FROM code`).Scan(&codes); err != nil || codes != 1 {
		t.Fatalf("a full store spent the code: %d rows", codes)
	}
	// Idle for 34 days: still full, still nothing evicted.
	clk.Add(34 * 24 * time.Hour)
	if err := n.st.GC(); err != nil {
		t.Fatal(err)
	}
	code, _ = n.st.NewCode()
	wantCode(t, c.Open(ctx(t), late.A, "code", []byte(code), 1), CodeFull)
	for i, o := range owners {
		got, err := c.Get(ctx(t), o.slot(), ObjectName(objs[i]), 1<<20)
		if err != nil || !bytes.Equal(got, objs[i]) {
			t.Fatalf("owner %d lost an object to a full store: %v", i, err)
		}
	}
	// The code was not spent: once the operator makes room, it opens.
	if err := n.st.Remove(hex.EncodeToString(idOf(pub(owners[0].A)))); err != nil {
		t.Fatal(err)
	}
	if err := c.Open(ctx(t), late.A, "code", []byte(code), 1); err != nil {
		t.Fatalf("the refused code was spent: %v", err)
	}
}

// TestBlockedHashRefused: a blocked hash is gone, refused to readers, and
// refused on any later put, in any slot.
func TestBlockedHashRefused(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o, o2 := newOwner(t, []byte(n.h.ID())), newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	setup(t, n, c, o2)
	obj := blob(t, 70<<10)
	if err := c.Put(ctx(t), o.W, obj, 10); err != nil {
		t.Fatal(err)
	}
	if err := n.st.Block(ObjectName(obj)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(ctx(t), o.slot(), ObjectName(obj), 1<<20); err != ErrRefused {
		t.Fatalf("a blocked object was served: %v", err)
	}
	wantCode(t, c.Put(ctx(t), o.W, obj, 11), CodeBlocked)
	wantCode(t, c.Put(ctx(t), o2.W, obj, 11), CodeBlocked)
	// A blocked head too.
	h := o.room(t, 1)
	if err := c.PutHead(ctx(t), o.W, h, 1); err != nil {
		t.Fatal(err)
	}
	if err := n.st.Block(ObjectName(h)); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, func() error { _, err := c.Get(ctx(t), o.slot(), HeadName, 1<<20); return err }())
	es, err := c.Heads(ctx(t), "all", 1<<20)
	if err != nil || len(es) != 0 {
		t.Fatalf("the table of heads lists a blocked head: %v %v", es, err)
	}
}

// TestRemoveReportedToWriterOnly: after `store rm` a writer who proves A or
// W is told; a reader, a writer who proves nothing, and the table of heads
// show nothing but the plain refusal or absence.
func TestRemoveReportedToWriterOnly(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o, other := newOwner(t, []byte(n.h.ID())), newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	setup(t, n, c, other)
	if err := c.PutHead(ctx(t), o.W, o.room(t, 1), 1); err != nil {
		t.Fatal(err)
	}
	if err := c.PutHead(ctx(t), other.W, other.room(t, 1), 1); err != nil {
		t.Fatal(err)
	}
	if err := n.st.Remove(hex.EncodeToString(idOf(pub(o.A)))); err != nil {
		t.Fatal(err)
	}
	// The writer is told, for each of its keys and verbs.
	wantCode(t, c.PutHead(ctx(t), o.W, o.room(t, 2), 2), CodeRemoved)
	wantCode(t, c.Put(ctx(t), o.W, blob(t, 10), 50), CodeRemoved)
	wantCode(t, c.Del(ctx(t), o.W, HeadName, 50), CodeRemoved)
	wantCode(t, c.Renew(ctx(t), o.A, 50), CodeRemoved)
	code, _ := n.st.NewCode()
	wantCode(t, c.Open(ctx(t), o.A, "code", []byte(code), 50), CodeRemoved)
	// One who cannot prove W is not.
	r := signedReq(c, VerbPut, o.W, HeadName, 2, o.room(t, 2))
	r.Sig[0] ^= 1
	wantRefused(t, c.send(ctx(t), r, o.room(t, 2)))
	// A reader gets exactly what an unknown slot gives.
	reader := n.client(clk)
	_, errRemoved := reader.Get(ctx(t), o.slot(), HeadName, 1<<20)
	_, errUnknown := reader.Get(ctx(t), pages.Slot{9}, HeadName, 1<<20)
	if errRemoved != ErrRefused || errUnknown != ErrRefused {
		t.Fatalf("reader refusals differ: %v / %v", errRemoved, errUnknown)
	}
	rawRemoved, _ := n.st.Handle(Request{Verb: VerbGet, Slot: sb(o.slot()), Name: HeadName, Max: 1 << 20}, nil, "x")
	rawUnknown, _ := n.st.Handle(Request{Verb: VerbGet, Slot: make([]byte, 16), Name: HeadName, Max: 1 << 20}, nil, "x")
	if rawRemoved != rawUnknown {
		t.Fatalf("reply to a reader shows the removal: %+v vs %+v", rawRemoved, rawUnknown)
	}
	es, err := reader.Heads(ctx(t), "all", 1<<20)
	if err != nil || len(es) != 1 || es[0].ID != HeadsID(other.slot()) {
		t.Fatalf("heads after rm: %v %v", es, err)
	}
	// The other allocation is untouched and hears nothing.
	if err := c.PutHead(ctx(t), other.W, other.room(t, 2), 2); err != nil {
		t.Fatal(err)
	}
	// The removed slot cannot be claimed again, by its owner or anyone.
	o2 := newOwner(t, []byte(n.h.ID()))
	code2, _ := n.st.NewCode()
	if err := c.Open(ctx(t), o2.A, "code", []byte(code2), 1); err != nil {
		t.Fatal(err)
	}
	wantCode(t, c.AddSlot(ctx(t), o2.A, o.W, 2), CodeRemoved)
}

// TestEgressCapKeepsFloors: reading one page in a loop spends the shared
// half and then that page's floor, and stops; a page nobody touched still
// has its whole floor. The next UTC day starts afresh.
func TestEgressCapKeepsFloors(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	cfg.DailyBytes = 1_000_000 // heads 100,000; shared 400,000; floors 450,000 / 2; own 50,000
	n := startNode(t, cfg)
	c := n.client(clk)
	hot, quiet := newOwner(t, []byte(n.h.ID())), newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, hot)
	setup(t, n, c, quiet)
	const sz = 64 << 10
	hotObj, quietObj := blob(t, sz), blob(t, sz)
	if err := c.Put(ctx(t), hot.W, hotObj, 10); err != nil {
		t.Fatal(err)
	}
	if err := c.Put(ctx(t), quiet.W, quietObj, 10); err != nil {
		t.Fatal(err)
	}
	reader := n.client(clk)
	got := 0
	for range 100 {
		if _, err := reader.Get(ctx(t), hot.slot(), ObjectName(hotObj), 1<<20); err != nil {
			wantRefused(t, err)
			break
		}
		got++
	}
	if want := 400_000/sz + 225_000/sz; got != want {
		t.Fatalf("hot page served %d times, want %d", got, want)
	}
	// The quiet page still has its floor: 225,000 bytes, three reads.
	for i := range 225_000 / sz {
		if _, err := reader.Get(ctx(t), quiet.slot(), ObjectName(quietObj), 1<<20); err != nil {
			t.Fatalf("quiet page lost its floor at read %d: %v", i, err)
		}
	}
	if _, err := reader.Get(ctx(t), quiet.slot(), ObjectName(quietObj), 1<<20); err != ErrRefused {
		t.Fatalf("quiet page read past its floor: %v", err)
	}
	// heads has its own tenth: still there.
	if _, err := reader.Heads(ctx(t), "1h", 1<<20); err != nil {
		t.Fatalf("heads spent by gets: %v", err)
	}
	clk.Add(24 * time.Hour)
	if _, err := reader.Get(ctx(t), hot.slot(), ObjectName(hotObj), 1<<20); err != nil {
		t.Fatalf("a new day did not restore egress: %v", err)
	}
}

// TestNothingSurvives35Days: an object, a head, a slot and an allocation
// are gone 35 days after the last signed put or touch, from the replies and
// from the disk; a touch in between moves the clock for what it touched.
func TestNothingSurvives35Days(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	old, kept := blob(t, 5000), blob(t, 5000)
	if err := c.Put(ctx(t), o.W, old, 10); err != nil {
		t.Fatal(err)
	}
	if err := c.PutHead(ctx(t), o.W, o.room(t, 1), 1); err != nil {
		t.Fatal(err)
	}
	clk.Add(20 * 24 * time.Hour)
	if err := c.Put(ctx(t), o.W, kept, 11); err != nil {
		t.Fatal(err)
	}
	clk.Add(15*24*time.Hour + time.Second) // old: 35 days and a second
	for _, name := range []string{ObjectName(old), HeadName} {
		if _, err := c.Get(ctx(t), o.slot(), name, 1<<20); err != ErrRefused {
			t.Fatalf("%s served after 35 days: %v", name, err)
		}
	}
	if _, err := c.Get(ctx(t), o.slot(), ObjectName(kept), 1<<20); err != nil {
		t.Fatalf("an object put 15 days ago is gone: %v", err)
	}
	clk.Add(20 * 24 * time.Hour) // everything: 35 days since the last touch
	if _, err := c.Get(ctx(t), o.slot(), ObjectName(kept), 1<<20); err != ErrRefused {
		t.Fatalf("served after 35 days untouched: %v", err)
	}
	wantCode(t, c.Renew(ctx(t), o.A, 99), CodeRefused)
	if err := n.st.GC(); err != nil {
		t.Fatal(err)
	}
	for _, tbl := range []string{"alloc", "slot", "obj"} {
		var k int
		if err := n.st.db.QueryRow(`SELECT COUNT(*) FROM ` + tbl).Scan(&k); err != nil || k != 0 {
			t.Fatalf("%s holds %d rows after 35 days untouched (%v)", tbl, k, err)
		}
	}
	// An unspent code goes too, at its own expiry.
	if _, err := n.st.NewCode(); err != nil {
		t.Fatal(err)
	}
	clk.Add(31 * 24 * time.Hour)
	if err := n.st.GC(); err != nil {
		t.Fatal(err)
	}
	var k int
	if err := n.st.db.QueryRow(`SELECT COUNT(*) FROM code`).Scan(&k); err != nil || k != 0 {
		t.Fatalf("expired codes kept: %d", k)
	}
}

// TestReplyOverCapRefusedFromHeader: a reply whose header states more than
// the reader's cap is refused from the header. An honest store sends no
// body and spends no egress; a hostile one that sends anyway is not read.
func TestReplyOverCapRefusedFromHeader(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	obj := blob(t, 200<<10)
	if err := c.Put(ctx(t), o.W, obj, 10); err != nil {
		t.Fatal(err)
	}
	if err := c.PutHead(ctx(t), o.W, o.room(t, 1), 1); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(ctx(t), o.slot(), ObjectName(obj), 64<<10); err != ErrTooBig {
		t.Fatalf("over the cap: %v", err)
	}
	if h, s, f := n.st.Spent(hex.EncodeToString(idOf(pub(o.A)))); h+s+f != 0 {
		t.Fatalf("a refused reply spent egress: %d %d %d", h, s, f)
	}
	if _, err := c.Heads(ctx(t), "all", 10); err != ErrTooBig {
		t.Fatalf("heads over the cap: %v", err)
	}

	// A hostile store: claims 100 MiB and streams without end.
	priv, _ := NodeKey(t.TempDir())
	evil, err := NewHost(priv, []string{testListen})
	if err != nil {
		t.Fatal(err)
	}
	defer evil.Close()
	sent := make(chan int64, 1)
	evil.SetStreamHandler(Protocol, func(st network.Stream) {
		var req Request
		_ = readHeader(st, &req)
		_ = writeHeader(st, Response{OK: true, Body: true, Size: 100 << 20})
		var n int64
		junk := make([]byte, 32<<10)
		for n < 100<<20 {
			k, err := st.Write(junk)
			n += int64(k)
			if err != nil {
				break
			}
		}
		sent <- n
		st.Reset()
	})
	ec := &Client{H: c.H, Node: evil.ID()}
	c.H.Peerstore().AddAddrs(evil.ID(), evil.Addrs(), time.Hour)
	start := time.Now()
	if _, err := ec.Get(ctx(t), o.slot(), "x", 64<<10); err != ErrTooBig {
		t.Fatalf("hostile header: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("refusal took %v: the body was read", d)
	}
	if k := <-sent; k >= 100<<20 {
		t.Fatalf("the hostile store pushed all %d bytes: the reader kept reading", k)
	}
	// A header within the cap followed by more: only the stated bytes are read.
	evil.SetStreamHandler(Protocol, func(st network.Stream) {
		var req Request
		_ = readHeader(st, &req)
		_ = writeHeader(st, Response{OK: true, Body: true, Size: 10})
		_, _ = st.Write(bytes.Repeat([]byte{7}, 1<<20))
		st.Close()
	})
	got, err := ec.Get(ctx(t), o.slot(), HeadName, 64<<10)
	if err != nil || len(got) != 10 {
		t.Fatalf("read %d bytes, %v", len(got), err)
	}
}

// TestRestartKeepsStore: a node restarted on its directory has the same
// node id, every object, every counter and every spent code.
func TestRestartKeepsStore(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	n := startNode(t, cfg)
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	code, _ := n.st.NewCode()
	if err := c.Open(ctx(t), o.A, "code", []byte(code), 1); err != nil {
		t.Fatal(err)
	}
	if err := c.AddSlot(ctx(t), o.A, o.W, 2); err != nil {
		t.Fatal(err)
	}
	head, obj := o.room(t, 3), blob(t, 300<<10)
	if err := c.PutHead(ctx(t), o.W, head, 3); err != nil {
		t.Fatal(err)
	}
	if err := c.Put(ctx(t), o.W, obj, 10); err != nil {
		t.Fatal(err)
	}
	id := n.h.ID()
	n.stop()

	n2 := startNode(t, cfg)
	if n2.h.ID() != id {
		t.Fatal("the node id changed across a restart")
	}
	c2 := n2.client(clk)
	if got, err := c2.Get(ctx(t), o.slot(), HeadName, 1<<20); err != nil || !bytes.Equal(got, head) {
		t.Fatalf("head after restart: %v", err)
	}
	if got, err := c2.Get(ctx(t), o.slot(), ObjectName(obj), 1<<20); err != nil || !bytes.Equal(got, obj) {
		t.Fatalf("object after restart: %v", err)
	}
	wantCode(t, c2.PutHead(ctx(t), o.W, head, 3), CodeStale)
	wantCode(t, c2.Put(ctx(t), o.W, blob(t, 10), 10), CodeStale)
	o2 := newOwner(t, []byte(id))
	wantCode(t, c2.Open(ctx(t), o2.A, "code", []byte(code), 1), CodeRefused)
	if err := c2.PutHead(ctx(t), o.W, o.room(t, 4), 4); err != nil {
		t.Fatal(err)
	}
}

// TestHeadsRateAndBudget: `heads` takes only the six spans, answers one a
// minute per session, and is paid from its own tenth: when that is spent it
// is refused, and no floor or shared byte was ever touched.
func TestHeadsRateAndBudget(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	cfg.DailyBytes = 4000 // heads tenth: 400 bytes, ten entries
	n := startNode(t, cfg)
	c := n.client(clk)
	var owners []*owner
	for range 4 {
		o := newOwner(t, []byte(n.h.ID()))
		setup(t, n, c, o)
		if err := c.PutHead(ctx(t), o.W, o.room(t, 1), 1); err != nil {
			t.Fatal(err)
		}
		owners = append(owners, o)
	}
	reader := n.client(clk)
	for _, bad := range []string{"", "2h", "1", "ALL", "1h "} {
		// The store refuses it (sent past the client's own check) ...
		if resp, _, err := reader.exchange(ctx(t), Request{Verb: VerbHeads, Since: bad, Max: 1 << 20}, nil, 1<<20); err != nil || resp.OK {
			t.Fatalf("since %q: the store answered %+v %v", bad, resp, err)
		}
		// ... and the client refuses it before it dials (slice 3).
		if _, err := reader.Heads(ctx(t), bad, 1<<20); err != ErrSpan {
			t.Fatalf("since %q: %v", bad, err)
		}
	}
	es, err := reader.Heads(ctx(t), "all", 1<<20)
	if err != nil || len(es) != 4 {
		t.Fatalf("heads: %v %v", es, err)
	}
	for _, e := range es {
		if e.Version != 1 {
			t.Fatalf("entry version %d", e.Version)
		}
	}
	// The same session within the minute: refused.
	if _, err := reader.Heads(ctx(t), "all", 1<<20); err != ErrRefused {
		t.Fatalf("second heads within a minute: %v", err)
	}
	// Another session: 160 more bytes, 320 of 400 spent.
	if _, err := n.client(clk).Heads(ctx(t), "1h", 1<<20); err != nil {
		t.Fatal(err)
	}
	clk.Add(61 * time.Second)
	// 160 more would pass 400: refused, though the session's minute is up.
	if _, err := reader.Heads(ctx(t), "all", 1<<20); err != ErrRefused {
		t.Fatalf("heads past its tenth: %v", err)
	}
	// It spent nothing else.
	for _, o := range owners {
		if h, s, f := n.st.Spent(hex.EncodeToString(idOf(pub(o.A)))); h != 320 || s != 0 || f != 0 {
			t.Fatalf("spent heads %d shared %d floor %d", h, s, f)
		}
	}
	// The span filters: an hour later, "1h" lists nothing; "1d" all four.
	clk.Add(24 * time.Hour) // a new day, a new tenth
	if err := c.PutHead(ctx(t), owners[0].W, owners[0].room(t, 2), 2); err != nil {
		t.Fatal(err)
	}
	es, err = n.client(clk).Heads(ctx(t), "1h", 1<<20)
	if err != nil || len(es) != 1 || es[0].ID != HeadsID(owners[0].slot()) || es[0].Version != 2 {
		t.Fatalf("1h after a day: %v %v", es, err)
	}
}

// TestAdmissionByCodeTokenOff: with the token off (the default), a code the
// operator minted opens one allocation, once; nothing else opens one; and
// switching the token on without a token key refuses to start.
func TestAdmissionByCodeTokenOff(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	if cfg.Token {
		t.Fatal("the token is on by default")
	}
	n := startNode(t, cfg)
	c := n.client(clk)
	code, err := n.st.NewCode()
	if err != nil {
		t.Fatal(err)
	}
	o := newOwner(t, []byte(n.h.ID()))
	if err := c.Open(ctx(t), o.A, "code", nil, 1); err == nil {
		t.Fatal("an open with no credential")
	}
	for _, bad := range []string{"CS1-AAAA", code + "A", "XX1-" + code[4:]} {
		wantCode(t, c.Open(ctx(t), o.A, "code", []byte(bad), 1), CodeRefused)
	}
	wantCode(t, c.Open(ctx(t), o.A, "token", []byte(code), 1), CodeRefused)
	// Lower case and without dashes is the same code.
	loose := []byte(string(bytes.ToLower(bytes.ReplaceAll([]byte(code[4:]), []byte("-"), nil))))
	if err := c.Open(ctx(t), o.A, "code", append([]byte("cs1-"), loose...), 1); err != nil {
		t.Fatalf("a good code: %v", err)
	}
	o2 := newOwner(t, []byte(n.h.ID()))
	wantCode(t, c.Open(ctx(t), o2.A, "code", []byte(code), 1), CodeRefused)
	// An expired code.
	code3, _ := n.st.NewCode()
	clk.Add(30*24*time.Hour + time.Second)
	wantCode(t, c.Open(ctx(t), o2.A, "code", []byte(code3), 1), CodeRefused)

	// The token switch without a token key: the store does not start.
	cfg.Token = true
	if _, err := open(cfg, nil); err == nil {
		t.Fatal("a store started with the token on and no token admission")
	}
	cfg.Tokens = codeAdmission{} // the wrong kind
	if _, err := open(cfg, nil); err == nil {
		t.Fatal("a store took a code admission as its token")
	}
}

// TestSlotAndQuotaLimits: 12 slots, 16 MiB, 5 MiB an object.
func TestSlotAndQuotaLimits(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o) // one slot
	ws := []ed25519.PrivateKey{o.W}
	for i := range MaxSlots - 1 {
		w := newKey(t)
		if err := c.AddSlot(ctx(t), o.A, w, uint64(10+i)); err != nil {
			t.Fatal(err)
		}
		ws = append(ws, w)
	}
	extra := newKey(t)
	wantCode(t, c.AddSlot(ctx(t), o.A, extra, 100), CodeQuota)
	// Dropping one makes room.
	if err := c.Drop(ctx(t), ws[11], 5); err != nil {
		t.Fatal(err)
	}
	if err := c.AddSlot(ctx(t), o.A, extra, 101); err != nil {
		t.Fatal(err)
	}
	// One object above 5 MiB.
	if err := c.Put(ctx(t), o.W, blob(t, MaxObject+1), 10); err == nil {
		t.Fatal("an object over 5 MiB was taken")
	}
	// 16 MiB across slots: three 5 MiB objects fit, a fourth does not.
	for i := range 3 {
		if err := c.Put(ctx(t), ws[i], blob(t, MaxObject), 20); err != nil {
			t.Fatal(err)
		}
	}
	// What is left counts rowCost for each of the 13 slot rows (one of them
	// dropped) and for each object, the next one included.
	left := AllocBytes - 3*MaxObject - 13*rowCost - 4*rowCost
	wantCode(t, c.Put(ctx(t), ws[3], blob(t, left+1), 20), CodeQuota)
	if err := c.Put(ctx(t), ws[3], blob(t, left), 21); err != nil {
		t.Fatal(err)
	}
	wantCode(t, c.Put(ctx(t), ws[4], blob(t, 1), 22), CodeQuota)
	// Not a hash of its bytes: refused.
	b := blob(t, 100)
	r := signedReq(c, VerbPut, ws[4], "deadbeef", 30, b)
	wantCode(t, c.send(ctx(t), r, b), CodeRefused)
	// A head that is neither a door nor a room: refused.
	wantCode(t, c.PutHead(ctx(t), ws[4], blob(t, 4096), 1), CodeRefused)
}
