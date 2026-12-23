package pagestore

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/pages"
)

// Tests for the fixes of review 2a (Fable). Each names the finding.

func rawStream(t *testing.T, c *Client) network.Stream {
	t.Helper()
	st, err := c.H.NewStream(context.Background(), c.Node, protocol.ID(Protocol))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// waitUsed waits for the memory account to come back to want.
func waitUsed(t *testing.T, n *node, want int64) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if n.st.mem.Used() == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("memory account holds %d, want %d", n.st.mem.Used(), want)
}

// TestGetWithBodyIsRefused (F1, the review's repro): a header whose length
// does not fit its verb is reset before any body is read or any memory
// held. 60 `get`s promising 5 MiB each, from a stranger, hold nothing.
func TestGetWithBodyIsRefused(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	evil := n.client(clk)
	junk := make([]byte, 64<<10)
	for i := 0; i < 60; i++ {
		st := rawStream(t, evil)
		defer st.Reset()
		if err := writeHeader(st, Request{Verb: VerbGet, Size: MaxObject}); err != nil {
			t.Fatal(err)
		}
		_, _ = st.Write(junk)
		_ = st.SetReadDeadline(time.Now().Add(5 * time.Second))
		start := time.Now()
		var resp Response
		if err := readHeader(st, &resp); err == nil {
			t.Fatalf("a get with a body was answered: %+v", resp)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("a get with a body was not reset at its header (%v): the store read on", d)
		}
	}
	if u := n.st.mem.Used(); u != 0 {
		t.Fatalf("memory account holds %d after get bodies", u)
	}
	// Every verb's body length is held to its verb.
	for _, r := range []Request{
		{Verb: VerbGet, Size: 1}, {Verb: VerbHeads, Size: 1}, {Verb: VerbRenew, Size: 1},
		{Verb: VerbDel, Size: 1}, {Verb: VerbDrop, Size: 1}, {Verb: VerbOpen, Size: openMax + 1},
		{Verb: VerbOpen, Size: 0}, {Verb: VerbSlot, Size: 31}, {Verb: VerbSlot, Size: 33},
		{Verb: VerbPut, Size: 0}, {Verb: VerbPut, Size: MaxObject + 1}, {Verb: "nope", Size: 0},
	} {
		if bodyFits(r) {
			t.Fatalf("%s with %d bytes of body fits", r.Verb, r.Size)
		}
	}
	for _, r := range []Request{{Verb: VerbGet}, {Verb: VerbOpen, Size: 40}, {Verb: VerbSlot, Size: 32}, {Verb: VerbPut, Size: MaxObject}} {
		if !bodyFits(r) {
			t.Fatalf("%s with %d bytes of body refused", r.Verb, r.Size)
		}
	}
}

// TestIdleStreamsDoNotStarve (F2, the review's repro): headers that promise
// bodies and send none hold almost nothing, so an honest get and put go
// through. Bodies are accounted as they arrive.
func TestIdleStreamsDoNotStarve(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	if err := c.PutHead(ctx(t), o.W, o.room(t, 1), 1); err != nil {
		t.Fatal(err)
	}
	// Four peers, 6 or 7 streams each: one peer may hold at most
	// peerStreams.
	evils := []*Client{n.client(clk), n.client(clk), n.client(clk), n.client(clk)}
	for i := 0; i < 26; i++ {
		st := rawStream(t, evils[i%4])
		defer st.Reset()
		if err := writeHeader(st, Request{Verb: VerbPut, Size: MaxObject}); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(500 * time.Millisecond)
	if u := n.st.mem.Used(); u > 26*firstChunk {
		t.Fatalf("26 promises hold %d bytes", u)
	}
	if _, err := n.client(clk).Get(ctx(t), o.slot(), HeadName, 1<<20); err != nil {
		t.Fatalf("honest get: %v", err)
	}
	if err := c.Put(ctx(t), o.W, blob(t, 1<<20), 10); err != nil {
		t.Fatalf("honest put: %v", err)
	}
}

// TestStrangerCannotSpendFloors (F3a, the review's repro): the table of
// heads names slots by HeadsID, which `get` does not take, so a stranger who
// reads it names no page and spends no floor; a contact's reads go through.
func TestStrangerCannotSpendFloors(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	cfg.DailyBytes = 1_000_000
	n := startNode(t, cfg)
	c := n.client(clk)
	var owners []*owner
	for range 3 {
		o := newOwner(t, []byte(n.h.ID()))
		setup(t, n, c, o)
		if err := c.PutHead(ctx(t), o.W, o.room(t, 1), 1); err != nil {
			t.Fatal(err)
		}
		owners = append(owners, o)
	}
	stranger := n.client(clk)
	es, err := stranger.Heads(ctx(t), "all", 1<<20)
	if err != nil || len(es) != 3 {
		t.Fatalf("heads: %v %v", es, err)
	}
	for _, e := range es {
		for i := 0; i < 300; i++ {
			st := rawStream(t, stranger)
			if err := writeHeader(st, Request{Verb: VerbGet, Slot: e.ID[:], Name: HeadName, Max: 1 << 20}); err != nil {
				t.Fatal(err)
			}
			var resp Response
			if err := readHeader(st, &resp); err != nil {
				t.Fatal(err)
			}
			st.Reset()
			if !resp.OK {
				break
			}
			if i == 0 {
				t.Fatal("a get by a heads entry was served")
			}
		}
	}
	if _, sh, _ := n.st.Spent(idHex(owners[0])); sh != 0 || n.st.SpentFloors() != 0 {
		t.Fatalf("the stranger spent %d shared, %d floors", sh, n.st.SpentFloors())
	}
	for i, o := range owners {
		if _, err := n.client(clk).Get(ctx(t), o.slot(), HeadName, 1<<20); err != nil {
			t.Fatalf("page %d, a contact's read: %v", i, err)
		}
		// And the contact finds its slot in the table by hashing it.
		if !slices.ContainsFunc(es, func(e HeadEntry) bool { return e.ID == HeadsID(o.slot()) }) {
			t.Fatalf("page %d is not in the table under its HeadsID", i)
		}
		if slices.ContainsFunc(es, func(e HeadEntry) bool { return bytes.Equal(e.ID[:], sb(o.slot())) }) {
			t.Fatalf("page %d is in the table under its raw slot", i)
		}
	}
}

// TestHeadsSortedByID (as-built item 11): the table is sorted by the name a
// reader looks up, not by time of change or of write.
func TestHeadsSortedByID(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	var want [][16]byte
	for range 8 {
		o := newOwner(t, []byte(n.h.ID()))
		setup(t, n, c, o)
		if err := c.PutHead(ctx(t), o.W, o.room(t, 1), 1); err != nil {
			t.Fatal(err)
		}
		want = append(want, HeadsID(o.slot()))
		clk.Add(time.Minute)
	}
	es, err := n.client(clk).Heads(ctx(t), "all", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var got [][16]byte
	for _, e := range es {
		got = append(got, e.ID)
	}
	slices.SortFunc(want, func(a, b [16]byte) int { return bytes.Compare(a[:], b[:]) })
	if !slices.Equal(got, want) {
		t.Fatalf("table order\n%x\nwant\n%x", got, want)
	}
}

// TestHeadsSkipExpiredHeads: a head untouched for 35 days is not listed,
// though its allocation was renewed and GC has not run.
func TestHeadsSkipExpiredHeads(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o, live := newOwner(t, []byte(n.h.ID())), newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	setup(t, n, c, live)
	if err := c.PutHead(ctx(t), o.W, o.room(t, 1), 1); err != nil {
		t.Fatal(err)
	}
	clk.Add(30 * 24 * time.Hour)
	if err := c.Renew(ctx(t), o.A, 10); err != nil {
		t.Fatal(err)
	}
	if err := c.PutHead(ctx(t), live.W, live.room(t, 1), 1); err != nil {
		t.Fatal(err)
	}
	clk.Add(5*24*time.Hour + time.Second)
	es, err := n.client(clk).Heads(ctx(t), "all", 1<<20)
	if err != nil || len(es) != 1 || es[0].ID != HeadsID(live.slot()) {
		t.Fatalf("heads lists an expired head: %v %v", es, err)
	}
}

// TestInflightAccountBoundsMemory (F1, F2, as-built item 2): a body is
// held in the account as it arrives and a reply before it is read, so
// nothing past the account is ever held: a put or a get larger than the
// room is refused, one within it goes through, and the account is empty
// after.
func TestInflightAccountBoundsMemory(t *testing.T) {
	clk := newClock()
	n := startNodeWith(t, testConfig(t.TempDir(), clk), func(l *limits) {
		l.inflight, l.peer, l.group, l.memWait = 256<<10, 256<<10, 256<<10, 200*time.Millisecond
	})
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	if err := c.Put(ctx(t), o.W, blob(t, 300<<10), 10); err == nil {
		t.Fatal("a put larger than the account went through")
	}
	small := blob(t, 100<<10)
	if err := c.Put(ctx(t), o.W, small, 11); err != nil {
		t.Fatal(err)
	}
	// A get is held at the object's size: put a large one with room, then
	// read it with none.
	big := blob(t, 200<<10)
	n.st.mem.mu.Lock()
	n.st.mem.max, n.st.mem.caps = 1<<30, [3]int64{1 << 30, 1 << 30, 1 << 30}
	n.st.mem.mu.Unlock()
	if err := c.Put(ctx(t), o.W, big, 12); err != nil {
		t.Fatal(err)
	}
	n.st.mem.mu.Lock()
	n.st.mem.max, n.st.mem.caps = 150<<10, [3]int64{150 << 10, 150 << 10, 150 << 10}
	n.st.mem.mu.Unlock()
	if _, err := c.Get(ctx(t), o.slot(), ObjectName(big), 1<<20); err != ErrRefused {
		t.Fatalf("a reply larger than the account: %v", err)
	}
	if got, err := c.Get(ctx(t), o.slot(), ObjectName(small), 1<<20); err != nil || !bytes.Equal(got, small) {
		t.Fatalf("a reply within the account: %v", err)
	}
	waitUsed(t, n, 0)
	// One peer cannot take the whole account: its own ceiling is lower.
	p, q := []acct{{"p", kindPeer}}, []acct{{"q", kindPeer}}
	if !n.st.mem.take(p, 150<<10, 0) || n.st.mem.take(p, 1, 0) {
		t.Fatal("the account's ceiling")
	}
	n.st.mem.give(p, 150<<10)
	n.st.mem.mu.Lock()
	n.st.mem.max, n.st.mem.caps = 1<<20, [3]int64{100 << 10, 1 << 20, 1 << 20}
	n.st.mem.mu.Unlock()
	if !n.st.mem.take(p, 100<<10, 0) || n.st.mem.take(p, 1, 0) || !n.st.mem.take(q, 1, 0) {
		t.Fatal("the per-peer ceiling")
	}
}

// TestStalledExchangeIsCut (F2, F15): every step of an exchange must move
// within its deadline. A body that stops is cut and its memory given back;
// a reader that stops reading is cut and is charged only for what left
// (F3b).
func TestStalledExchangeIsCut(t *testing.T) {
	clk := newClock()
	n := startNodeWith(t, testConfig(t.TempDir(), clk), func(l *limits) { l.step = 400 * time.Millisecond })
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	obj := blob(t, 4<<20)
	if err := c.Put(ctx(t), o.W, obj, 10); err != nil {
		t.Fatal(err)
	}
	// A body that stalls.
	evil := n.client(clk)
	st := rawStream(t, evil)
	defer st.Reset()
	if err := writeHeader(st, Request{Verb: VerbPut, Size: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	_, _ = st.Write(make([]byte, 10<<10))
	start := time.Now()
	_ = st.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := st.Read(make([]byte, 1)); err == nil {
		t.Fatal("a stalled body was answered")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("a stalled body held its stream %v", d)
	}
	waitUsed(t, n, 0)
	// A reader that stalls after the reply's header.
	st2 := rawStream(t, evil)
	defer st2.Reset()
	if err := writeHeader(st2, Request{Verb: VerbGet, Slot: sb(o.slot()), Name: ObjectName(obj), Max: 8 << 20}); err != nil {
		t.Fatal(err)
	}
	var resp Response
	if err := readHeader(st2, &resp); err != nil || !resp.Body {
		t.Fatalf("get: %+v %v", resp, err)
	}
	time.Sleep(1500 * time.Millisecond) // the server is cut off by now
	waitUsed(t, n, 0)
	_, sh, _ := n.st.Spent(idHex(o))
	if sh <= 0 || sh >= int64(len(obj))/2 {
		t.Fatalf("a reader that took a little of %d bytes was charged %d", len(obj), sh)
	}
}

// TestFloorsNeverPassThePool (F4): allocations that open during the day,
// each read to its floor, never take more than the floor pool in all.
func TestFloorsNeverPassThePool(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	cfg.DailyBytes = 1_000_000 // heads 100,000; shared 400,000; pool 450,000; own 50,000
	n := startNode(t, cfg)
	c := n.client(clk)
	served := int64(0)
	for i := 0; i < 6; i++ {
		o := newOwner(t, []byte(n.h.ID()))
		setup(t, n, c, o)
		obj := blob(t, 10_000)
		if err := c.Put(ctx(t), o.W, obj, 10); err != nil {
			t.Fatal(err)
		}
		for {
			resp, _ := n.st.Handle(Request{Verb: VerbGet, Slot: sb(o.slot()), Name: ObjectName(obj), Max: 1 << 20}, nil, "loop")
			if !resp.OK {
				break
			}
			served += resp.Size
		}
	}
	if served > 900_000 || n.st.SpentFloors() > 450_000 {
		t.Fatalf("served %d, floors %d: past the cap", served, n.st.SpentFloors())
	}
}

// TestEgressSurvivesRestart (F4, as-built item 10): the day's spending is
// on the disk, so a restart does not give the cap back.
func TestEgressSurvivesRestart(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	cfg.DailyBytes = 1_000_000
	n := startNode(t, cfg)
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	obj := blob(t, 50_000)
	if err := c.Put(ctx(t), o.W, obj, 10); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if _, err := c.Get(ctx(t), o.slot(), ObjectName(obj), 1<<20); err != nil {
			t.Fatal(err)
		}
	}
	_, before, _ := n.st.Spent(idHex(o))
	n.stop()
	n2 := startNode(t, cfg)
	if _, after, _ := n2.st.Spent(idHex(o)); after < before {
		t.Fatalf("a restart gave back egress: %d before, %d after", before, after)
	}
	// Spending more than the shared half, across a restart, is refused.
	c2 := n2.client(clk)
	reads := 0
	for ; reads < 100; reads++ {
		if _, err := c2.Get(ctx(t), o.slot(), ObjectName(obj), 1<<20); err != nil {
			break
		}
	}
	if total := int64(5+reads) * 50_000; total > 900_000 {
		t.Fatalf("served %d across a restart, cap 900,000", total)
	}
	// A new day starts afresh. The store is stopped before the clock
	// moves, and read with no GC loop: a store that starts a day after its
	// last GC holds its first GC and says so (TestClockHoldSurvivesRestart),
	// which is right, and which this test used to race (fix check 2b: the
	// clock moved under n2's loop, and n3's loop reported the hold, or not,
	// by whether its first run came before the test ended).
	n2.stop()
	clk.Add(24 * time.Hour)
	st3, err := open(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st3.Close()
	if _, sh, _ := st3.Spent(idHex(o)); sh != 0 {
		t.Fatalf("yesterday's spending carried over: %d", sh)
	}
}

// diskOf reads every file in dir and below it (tmp, where SQLite's
// sorter writes), while the store runs.
func diskOf(t *testing.T, dir string) []byte {
	t.Helper()
	var disk []byte
	filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		disk = append(disk, b...)
		return nil
	})
	return disk
}

// settle waits until the store's checkpointer has nothing asked of it and
// is not working: every erasure asked for so far has been checkpointed.
func settle(t *testing.T, st *Store) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if st.ckTried.Load() >= st.ckAsked.Load() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the checkpointer did not settle within 2 s")
}

// onDisk reports whether any of a few pieces of obj is in the files.
func onDisk(disk, obj []byte) bool {
	for _, off := range []int{100, len(obj) / 3, len(obj) / 2, len(obj) - 200} {
		if bytes.Contains(disk, obj[off:off+48]) {
			return true
		}
	}
	return false
}

// TestErasedBytesLeaveTheDisk (F8; review mutants "del deletes nothing",
// "drop / rm leave the objects", "GC keeps an expired object",
// "secure_delete off"): what `del`, `drop`, `store rm`, `store block` and
// the GC erase is gone from the database file and the write-ahead log of a
// store that is still running, not only after a clean stop.
func TestErasedBytesLeaveTheDisk(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	n := startNode(t, cfg)
	c := n.client(clk)
	o, gone := newOwner(t, []byte(n.h.ID())), newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	setup(t, n, c, gone)
	w2 := newKey(t)
	if err := c.AddSlot(ctx(t), o.A, w2, 3); err != nil {
		t.Fatal(err)
	}
	delObj, dropObj, rmObj, blockObj, oldObj, keptObj := blob(t, 64<<10), blob(t, 64<<10), blob(t, 64<<10), blob(t, 64<<10), blob(t, 64<<10), blob(t, 64<<10)
	for i, p := range []struct {
		w   ed25519.PrivateKey
		obj []byte
	}{{o.W, delObj}, {w2, dropObj}, {gone.W, rmObj}, {o.W, blockObj}, {o.W, oldObj}} {
		if err := c.Put(ctx(t), p.w, p.obj, uint64(10+i)); err != nil {
			t.Fatal(err)
		}
	}
	// The check sees objects that are there.
	settle(t, n.st)
	if !onDisk(diskOf(t, cfg.Dir), delObj) {
		t.Fatal("the check cannot see a stored object")
	}
	// Each verb's erasure is checked at once, before the next verb could
	// checkpoint for it (fix check 2a: "del" and "rm" without their own
	// checkpoint survived when every check came after the last verb).
	erasedNow := func(what string, obj []byte) {
		t.Helper()
		settle(t, n.st)
		if onDisk(diskOf(t, cfg.Dir), obj) {
			t.Errorf("an object erased by %s is still on the disk of the running store", what)
		}
		var rows int
		if err := n.st.db.QueryRow(`SELECT COUNT(*) FROM obj WHERE hash = ?`, mustHash(obj)).Scan(&rows); err != nil || rows != 0 {
			t.Errorf("an object erased by %s still has its row", what)
		}
	}
	if err := c.Del(ctx(t), o.W, ObjectName(delObj), 1<<40); err != nil {
		t.Fatal(err)
	}
	erasedNow("del", delObj)
	if err := c.Drop(ctx(t), w2, 1<<40); err != nil {
		t.Fatal(err)
	}
	erasedNow("drop", dropObj)
	if err := n.st.Remove(idHex(gone)); err != nil {
		t.Fatal(err)
	}
	erasedNow("rm", rmObj)
	if err := n.st.Block(ObjectName(blockObj)); err != nil {
		t.Fatal(err)
	}
	erasedNow("block", blockObj)
	settle(t, n.st)
	if !onDisk(diskOf(t, cfg.Dir), oldObj) {
		t.Fatal("an object not yet expired is not on the disk")
	}
	// oldObj is not put again for 35 days; the allocation stays live.
	clk.Add(30 * 24 * time.Hour)
	if err := c.Put(ctx(t), o.W, keptObj, 1<<41); err != nil {
		t.Fatal(err)
	}
	clk.Add(5*24*time.Hour + time.Second)
	if err := n.st.GC(); err != nil {
		t.Fatal(err)
	}
	settle(t, n.st)
	disk := diskOf(t, cfg.Dir)
	for what, obj := range map[string][]byte{"del": delObj, "drop": dropObj, "rm": rmObj, "block": blockObj, "GC": oldObj} {
		if onDisk(disk, obj) {
			t.Errorf("an object erased by %s is still on the disk of the running store", what)
		}
		var rows int
		if err := n.st.db.QueryRow(`SELECT COUNT(*) FROM obj WHERE hash = ?`, mustHash(obj)).Scan(&rows); err != nil || rows != 0 {
			t.Errorf("an object erased by %s still has its row", what)
		}
	}
	if !onDisk(disk, keptObj) {
		t.Fatal("the live object is not on the disk")
	}
	if _, err := c.Get(ctx(t), o.slot(), ObjectName(delObj), 1<<20); err != ErrRefused {
		t.Fatalf("a deleted object was served: %v", err)
	}
}

func mustHash(b []byte) []byte {
	h, _ := hex.DecodeString(ObjectName(b))
	return h
}

// TestDroppedSlotRowsGo (F5, F8): a dropped slot's row counts against its
// allocation's bytes, and goes 35 days after the drop.
func TestDroppedSlotRowsGo(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	for i := range 20 {
		w := newKey(t)
		if err := c.AddSlot(ctx(t), o.A, w, uint64(10+i)); err != nil {
			t.Fatal(err)
		}
		if err := c.Drop(ctx(t), w, 1); err != nil {
			t.Fatal(err)
		}
	}
	as, err := n.st.List()
	if err != nil || len(as) != 1 || as[0].Slots != 1 || as[0].Bytes != 21*rowCost {
		t.Fatalf("list: %+v %v", as, err)
	}
	for range 2 {
		clk.Add(20 * 24 * time.Hour)
		if err := c.Renew(ctx(t), o.A, uint64(clk.Now().Unix())); err != nil {
			t.Fatal(err)
		}
	}
	if err := n.st.GC(); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := n.st.db.QueryRow(`SELECT COUNT(*) FROM slot`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("%d slot rows after GC, want the live one", rows)
	}
}

// TestHeadPutPaysQuota: a head is held to the allocation's bytes like any
// object.
func TestHeadPutPaysQuota(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	for i := range 3 {
		if err := c.Put(ctx(t), o.W, blob(t, MaxObject), uint64(10+i)); err != nil {
			t.Fatal(err)
		}
	}
	left := AllocBytes - 3*MaxObject - 4*rowCost - rowCost // slot row, 3 objects, and the next
	if err := c.Put(ctx(t), o.W, blob(t, left-100), 20); err != nil {
		t.Fatal(err)
	}
	wantCode(t, c.PutHead(ctx(t), o.W, o.room(t, 1), 1), CodeQuota)
}

// TestSlotHeldElsewhereRefused: a slot a live allocation holds cannot be
// taken by another allocation, even with W's own claim.
func TestSlotHeldElsewhereRefused(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o, o2 := newOwner(t, []byte(n.h.ID())), newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	setup(t, n, c, o2)
	if err := c.PutHead(ctx(t), o.W, o.room(t, 1), 1); err != nil {
		t.Fatal(err)
	}
	wantCode(t, c.AddSlot(ctx(t), o2.A, o.W, 10), CodeRefused)
	if _, err := c.Get(ctx(t), o.slot(), HeadName, 1<<20); err != nil {
		t.Fatalf("the slot's head after a take-over attempt: %v", err)
	}
	var holder []byte
	if err := n.st.db.QueryRow(`SELECT alloc FROM slot WHERE id = ?`, sb(o.slot())).Scan(&holder); err != nil || !bytes.Equal(holder, idOf(pub(o.A))) {
		t.Fatal("the slot changed hands")
	}
}

// TestRemovalNotToldWithoutClaim: after `store rm`, an allocation that
// knows a removed slot's W.pub but cannot sign W's claim is told nothing
// of the removal.
func TestRemovalNotToldWithoutClaim(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o, b := newOwner(t, []byte(n.h.ID())), newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	setup(t, n, c, b)
	if err := n.st.Remove(idHex(o)); err != nil {
		t.Fatal(err)
	}
	wpub := pub(o.W)
	sl := pages.SlotOf(wpub)
	req := Request{Verb: VerbSlot, Name: hex.EncodeToString(sl[:]), Version: 10, Expiry: c.expiry(), Claim: make([]byte, ed25519.SignatureSize)}
	Sign(&req, []byte(c.Node), b.A, wpub)
	wantCode(t, c.send(ctx(t), req, wpub), CodeRefused)
}

// TestSignatureBindsBodyNameVerb: the signature covers the body of `open`,
// the name of `del`, and the verb.
func TestSignatureBindsBodyNameVerb(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	// open: signed over one code, sent with another.
	o2 := newOwner(t, []byte(n.h.ID()))
	code1, _ := n.st.NewCode()
	code2, _ := n.st.NewCode()
	r := signedReq(c, VerbOpen, o2.A, "", 1, []byte(code1))
	wantRefused(t, c.send(ctx(t), r, []byte(code2)))
	if err := c.Open(ctx(t), o2.A, "code", []byte(code2), 1); err != nil {
		t.Fatalf("the other code was spent: %v", err)
	}
	// del: signed for one name, sent for another.
	keep := blob(t, 1000)
	if err := c.Put(ctx(t), o.W, keep, 10); err != nil {
		t.Fatal(err)
	}
	r = signedReq(c, VerbDel, o.W, ObjectName(blob(t, 10)), 20, nil)
	r.Name = ObjectName(keep)
	wantRefused(t, c.send(ctx(t), r, nil))
	// verb: a del of nothing, replayed as a drop.
	r = signedReq(c, VerbDel, o.W, "", 21, nil)
	r.Verb = VerbDrop
	wantRefused(t, c.send(ctx(t), r, nil))
	if got, err := c.Get(ctx(t), o.slot(), ObjectName(keep), 1<<20); err != nil || !bytes.Equal(got, keep) {
		t.Fatalf("the object after bent requests: %v", err)
	}
}

// TestVersionCeiling (F14): a version above 2^62 is refused by rule.
func TestVersionCeiling(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	wantCode(t, c.Put(ctx(t), o.W, blob(t, 10), maxVersion+1), CodeRefused)
	wantCode(t, c.Renew(ctx(t), o.A, maxVersion+1), CodeRefused)
	if err := c.Put(ctx(t), o.W, blob(t, 10), maxVersion); err != nil {
		t.Fatalf("version 2^62: %v", err)
	}
}

// TestFullNotToldToStrangers (F10): on a full store, a junk code gets the
// plain refusal and a good code is told `full` and not spent.
func TestFullNotToldToStrangers(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	cfg.MaxDisk = AllocBytes
	n := startNode(t, cfg)
	c := n.client(clk)
	setup(t, n, c, newOwner(t, []byte(n.h.ID())))
	late := newOwner(t, []byte(n.h.ID()))
	wantCode(t, c.Open(ctx(t), late.A, "code", []byte("CS1-AAAAAAAAAAAAAAAAAAAAAAAAAA"), 1), CodeRefused)
	code, _ := n.st.NewCode()
	wantCode(t, c.Open(ctx(t), late.A, "code", []byte(code), 1), CodeFull)
	var codes int
	if err := n.st.db.QueryRow(`SELECT COUNT(*) FROM code`).Scan(&codes); err != nil || codes != 1 {
		t.Fatalf("a full store spent the code: %d", codes)
	}
}

// TestHeadsSessionsTableNeverRefuses (F9): a full table of sessions drops
// its oldest entry; an honest session is never refused for room.
func TestHeadsSessionsTableNeverRefuses(t *testing.T) {
	clk := newClock()
	st, err := open(testConfig(t.TempDir(), clk), []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := clk.Now().Unix()
	for i := 0; i < maxSessions; i++ {
		st.heads[strconv.Itoa(i)] = now - int64(i%30)
	}
	if !st.headsTurn("honest", now) {
		t.Fatal("an honest session was refused by a full table")
	}
	if len(st.heads) > maxSessions {
		t.Fatalf("the table grew to %d", len(st.heads))
	}
	if st.headsTurn("honest", now+1) {
		t.Fatal("the rate was not kept")
	}
}

// TestFind (F11): the operator maps a reported slot or object hash to the
// allocation to remove.
func TestFind(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	obj := blob(t, 100)
	if err := c.Put(ctx(t), o.W, obj, 10); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{hex.EncodeToString(sb(o.slot())), ObjectName(obj)} {
		ids, err := n.st.Find(q)
		if err != nil || len(ids) != 1 || ids[0] != idHex(o) {
			t.Fatalf("find %s: %v %v", q, ids, err)
		}
	}
	if _, err := n.st.Find("zz"); err == nil {
		t.Fatal("find took junk")
	}
}

// TestHostRunsNoIdentify (F7): the store serves its one protocol and
// nothing else, the client host serves none, and neither learns the other's
// build or addresses.
func TestHostRunsNoIdentify(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	time.Sleep(200 * time.Millisecond)
	if ps := n.h.Mux().Protocols(); !slices.Equal(ps, []protocol.ID{Protocol}) {
		t.Fatalf("the store serves %v", ps)
	}
	if ps := c.H.Mux().Protocols(); len(ps) != 0 {
		t.Fatalf("the client serves %v", ps)
	}
	for _, k := range []string{"AgentVersion", "ProtocolVersion"} {
		if v, err := n.h.Peerstore().Get(c.H.ID(), k); err == nil {
			t.Fatalf("the store learned the client's %s: %v", k, v)
		}
		if v, err := c.H.Peerstore().Get(n.h.ID(), k); err == nil {
			t.Fatalf("the client learned the store's %s: %v", k, v)
		}
	}
	if as := n.h.Peerstore().Addrs(c.H.ID()); len(as) != 0 {
		t.Fatalf("the store holds the client's addresses %v", as)
	}
}

// TestRelayedSessionsNotKeyedOnRelayIP (F6): many sessions through one
// relay are not held to one address's limits, while direct connections
// from one address still are. The resource manager is asked directly; no
// connection is made.
func TestRelayedSessionsNotKeyedOnRelayIP(t *testing.T) {
	rm, err := newResourceManager()
	if err != nil {
		t.Fatal(err)
	}
	defer rm.Close()
	rk, err := NodeKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	relay, err := peer.IDFromPrivateKey(rk)
	if err != nil {
		t.Fatal(err)
	}
	circuit := ma.StringCast("/ip4/203.0.113.9/tcp/4001/p2p/" + relay.String() + "/p2p-circuit")
	for i := 0; i < 40; i++ {
		sc, err := rm.OpenConnection(network.DirInbound, false, circuit)
		if err != nil {
			t.Fatalf("relayed session %d refused: %v", i+1, err)
		}
		defer sc.Done()
	}
	direct := ma.StringCast("/ip4/203.0.113.7/tcp/5555")
	var refused bool
	for i := 0; i < 20; i++ {
		sc, err := rm.OpenConnection(network.DirInbound, true, direct)
		if err != nil {
			refused = true
			break
		}
		defer sc.Done()
	}
	if !refused {
		t.Fatal("one direct address took 20 connections")
	}
}

// TestNodeKeyIsPrivate (F16; review mutant "node.key world-readable"): the
// node key is 0600 in a 0700 directory, even a directory that was looser.
func TestNodeKeyIsPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "node")
	if err := os.MkdirAll(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	k1, err := NodeKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, "node.key"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("node.key mode %v", fi.Mode())
	}
	di, err := os.Stat(dir)
	if err != nil || di.Mode().Perm() != 0o700 {
		t.Fatalf("node dir mode %v", di.Mode())
	}
	k2, err := NodeKey(dir)
	if err != nil || !k1.Equals(k2) {
		t.Fatal("the key changed on a second load")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("left behind: %v", entries)
	}
}
