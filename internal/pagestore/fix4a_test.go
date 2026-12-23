package pagestore

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"testing"
	"time"
)

// TestGetOwn (Social fix round 4a, M1): a slot's key reads its own slot
// with a signed get. An object the store does not hold is told apart from
// a refusal (absent); the read is paid from the allocation's own daily
// budget, so a day's shared egress spent by readers does not stop it; past
// that budget it is busy until the next day. A reader's unsigned get of a
// missing object is still the one plain refusal.
func TestGetOwn(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	room := o.room(t, 3)
	if err := c.PutHead(ctx(t), o.W, room, 3); err != nil {
		t.Fatal(err)
	}
	got, err := c.GetOwn(ctx(t), o.W, HeadName, 1<<20)
	if err != nil || !bytes.Equal(got, room) {
		t.Fatalf("own head: %v", err)
	}
	if _, err := c.GetOwn(ctx(t), o.W, "00", 1<<20); !errors.Is(err, ErrAbsent) {
		t.Fatalf("missing object: %v, want ErrAbsent", err)
	}
	if _, err := c.GetOwn(ctx(t), newKey(t), HeadName, 1<<20); !errors.Is(err, ErrAbsent) {
		t.Fatalf("a key with no slot: %v, want ErrAbsent", err)
	}
	_, err = c.Get(ctx(t), o.slot(), "00", 1<<20)
	wantGetRefused(t, err)

	// Readers spent the day's egress: the owner still reads.
	e := n.st.eg
	e.mu.Lock()
	e.headsUsed, e.shared, e.floorAll = e.cap, e.cap, e.cap
	for k := range e.floor {
		e.floor[k] = e.cap
	}
	e.mu.Unlock()
	if _, err := c.GetOwn(ctx(t), o.W, HeadName, 1<<20); err != nil {
		t.Fatalf("own read with the shared egress spent: %v", err)
	}
	// Its own budget spent: busy, until the next UTC day.
	e.mu.Lock()
	if len(e.ownUsed) != 1 {
		t.Fatalf("%d own budgets, want 1", len(e.ownUsed))
	}
	for k := range e.ownUsed {
		e.ownUsed[k] = ownDaily
	}
	e.mu.Unlock()
	wantCode(t, func() error { _, err := c.GetOwn(ctx(t), o.W, HeadName, 1<<20); return err }(), CodeBusy)
	clk.Add(24 * time.Hour)
	if _, err := c.GetOwn(ctx(t), o.W, HeadName, 1<<20); err != nil {
		t.Fatalf("own read the next day: %v", err)
	}
}

// TestGetOwnRefusesOtherKeys (fix round 4a, M1): a signed get is answered
// only for the slot of the key that signed it, and only with a good
// signature; both refusals are the reader's one plain refusal, so a
// stranger learns nothing of the slot (not even absent).
func TestGetOwnRefusesOtherKeys(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	if err := c.PutHead(ctx(t), o.W, o.room(t, 3), 3); err != nil {
		t.Fatal(err)
	}
	sl := o.slot()
	ask := func(k ed25519.PrivateKey, bad bool) Response {
		req := Request{Verb: VerbGet, Slot: sl[:], Name: HeadName, Max: 1 << 20, Expiry: c.expiry()}
		Sign(&req, []byte(c.Node), k, nil)
		if bad {
			req.Sig[0] ^= 1
		}
		resp, _, err := c.exchange(ctx(t), req, nil, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	if r := ask(o.W, false); !r.OK {
		t.Fatalf("own key: %+v", r)
	}
	if r := ask(newKey(t), false); r.OK || r.Code != "" {
		t.Fatalf("another key's get of this slot: %+v, want the plain refusal", r)
	}
	if r := ask(o.W, true); r.OK || r.Code != "" {
		t.Fatalf("a bad signature: %+v, want the plain refusal", r)
	}
}

// TestOwnReadsInsideDailyCap (fix round 4a r2, N7): owners' own reads are
// paid from the cap's own part, a twentieth of it, so what leaves the store
// in a day, own reads included, is at most the cap; the own part's total
// is on the disk, so a restart the same day does not give it back.
func TestOwnReadsInsideDailyCap(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	cfg.DailyBytes = 2_000_000 // heads 200,000; shared 800,000; pool 900,000; own 100,000
	n := startNode(t, cfg)
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	obj := blob(t, 30_000)
	if err := c.Put(ctx(t), o.W, obj, 10); err != nil {
		t.Fatal(err)
	}
	reads := 0
	for ; reads < 100; reads++ {
		if _, err := c.GetOwn(ctx(t), o.W, ObjectName(obj), 1<<20); err != nil {
			wantCode(t, err, CodeBusy)
			break
		}
	}
	if reads != 3 {
		t.Fatalf("%d own reads of 30,000 bytes from an own part of 100,000", reads)
	}
	u := n.st.eg.used()
	if u[3] != 90_000 || u[0]+u[1]+u[2]+u[3] > cfg.DailyBytes {
		t.Fatalf("the day's totals %v: own reads outside the cap", u)
	}
	n.stop()
	n2 := startNode(t, cfg)
	c2 := n2.client(clk)
	wantCode(t, func() error { _, err := c2.GetOwn(ctx(t), o.W, ObjectName(obj), 1<<20); return err }(), CodeBusy)
	if got := n2.st.eg.used()[3]; got != 90_000 {
		t.Fatalf("own total after a restart: %d, want 90,000", got)
	}
}
