package pagestore

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	p2pcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
)

// Tests for the second fix check of 2a (FIXCHECK-2a-r2.md). Each names its
// finding, or the surviving mutant it kills.

// fromAddrs makes the store see each listed peer as coming from a direct
// address. Every test listens on 127.0.0.1, which no address key or count
// covers, so the address is named here (remoteHook).
func fromAddrs(t *testing.T, by map[peer.ID]string) {
	t.Helper()
	var mu sync.Mutex
	f := func(c network.Conn) ma.Multiaddr {
		mu.Lock()
		a, ok := by[c.RemotePeer()]
		mu.Unlock()
		if ok {
			return ma.StringCast(a)
		}
		return c.RemoteMultiaddr()
	}
	remoteHook.Store(&f)
	t.Cleanup(func() { remoteHook.Store(nil) })
}

// stalledGet asks for an object (or the table of heads) on a new stream
// and reads nothing past the reply's header: the store holds the reply in
// memory until the stream's deadline.
func stalledGet(t *testing.T, c *Client, req Request) network.Stream {
	t.Helper()
	st := rawStream(t, c)
	t.Cleanup(func() { st.Reset() })
	if err := writeHeader(st, req); err != nil {
		t.Fatal(err)
	}
	return st
}

// within runs f with a deadline of d and fails if it errs.
func within(t *testing.T, what string, d time.Duration, f func(context.Context) error) {
	t.Helper()
	cx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	start := time.Now()
	if err := f(cx); err != nil {
		t.Fatalf("%s: %v after %v", what, err, time.Since(start).Round(time.Millisecond))
	}
}

// TestReadersCannotStopTheOwner (r2 finding 2; mutants "put's page key
// off", "put and get share a key"): two identities hold 12 replies of a
// page's 5 MiB objects and read nothing. The page's readers' key is full,
// and yet its owner's head put and object put, and a read of another
// page, go through at once.
func TestReadersCannotStopTheOwner(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	a, b := newOwner(t, []byte(n.h.ID())), newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, a)
	setup(t, n, c, b)
	if err := c.PutHead(ctx(t), a.W, a.room(t, 1), 1); err != nil {
		t.Fatal(err)
	}
	objs := [][]byte{blob(t, MaxObject), blob(t, MaxObject)}
	for i, o := range objs {
		if err := c.Put(ctx(t), a.W, o, uint64(10+i)); err != nil {
			t.Fatal(err)
		}
	}
	objB := blob(t, 64<<10)
	if err := c.Put(ctx(t), b.W, objB, 10); err != nil {
		t.Fatal(err)
	}
	evil := []*Client{n.client(clk), n.client(clk)}
	for i := 0; i < 12; i++ {
		stalledGet(t, evil[i%2], Request{Verb: VerbGet, Slot: sb(a.slot()), Name: ObjectName(objs[i%2]), Max: MaxObject})
	}
	readers := "g:r:" + string(idOf(pub(a.A)))
	for i := 0; n.st.mem.held(readers) < groupMax; i++ {
		if i > 200 {
			t.Fatalf("the stalled readers hold %d of the page's readers' %d", n.st.mem.held(readers), groupMax)
		}
		time.Sleep(10 * time.Millisecond)
	}
	within(t, "the owner's head put", time.Second, func(cx context.Context) error { return c.PutHead(cx, a.W, a.room(t, 2), 2) })
	within(t, "the owner's put", time.Second, func(cx context.Context) error { return c.Put(cx, a.W, blob(t, 1<<10), 20) })
	within(t, "a read of another page", time.Second, func(cx context.Context) error {
		got, err := n.client(clk).Get(cx, b.slot(), ObjectName(objB), 1<<20)
		if err == nil && !bytes.Equal(got, objB) {
			err = errors.New("wrong bytes")
		}
		return err
	})
	if h := n.st.mem.held(readers); h > groupMax {
		t.Fatalf("the page's readers hold %d, past %d", h, groupMax)
	}
}

// headsRows writes k live slots with heads straight to the disk, so the
// table of heads is k entries.
func headsRows(t *testing.T, st *Store, now int64, k int) {
	t.Helper()
	alloc := bytes.Repeat([]byte{9}, 16)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO alloc (id, pub, seq, touched) VALUES (?, ?, 1, ?)`, []any{alloc, make([]byte, 32), now}},
		{`INSERT INTO slot (id, alloc, pub, hver, hchanged, hhash)
			WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
			SELECT randomblob(16), ?, zeroblob(32), 1, ?, randomblob(16) FROM n`, []any{k, alloc, now}},
		{`INSERT INTO obj (slot, name, hash, size, put, data) SELECT id, 'head', randomblob(32), 1, ?, x'00' FROM slot WHERE alloc = ?`, []any{now, alloc}},
	} {
		if _, err := st.db.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
}

// TestStrangersCannotBlockHeads (r2 finding 2, the heads key; mutant
// "heads one store-wide key"): with a table of 7,500 heads (300,000
// bytes, more than a stream's window), 21 strangers each stall one
// `heads` and read nothing. They held one key every reader of the table
// shared (the fix check filled its 10 MiB with 12,000 heads; here the key
// is 3 MiB, so the run is short); now each holds its own, and an honest
// reader's `heads` is served.
func TestStrangersCannotBlockHeads(t *testing.T) {
	clk := newClock()
	// The tables' key would be full past 3 MiB: ten stalled tables.
	n := startNodeWith(t, testConfig(t.TempDir(), clk), func(l *limits) { l.group = 3 << 20 })
	const k = 7_500 // 300,000 bytes, past the stream's window
	headsRows(t, n.st, clk.Now().Unix(), k)
	for i := 0; i < 21; i++ {
		stalledGet(t, n.client(clk), Request{Verb: VerbHeads, Since: "all", Max: 1 << 20})
	}
	for i := 0; n.st.mem.Used() < 21*k*headEntrySz; i++ {
		if i > 1000 {
			t.Fatalf("21 stalled tables hold %d", n.st.mem.Used())
		}
		time.Sleep(10 * time.Millisecond)
	}
	within(t, "an honest heads", 10*time.Second, func(cx context.Context) error {
		es, err := n.client(clk).Heads(cx, "all", 1<<20)
		if err == nil && len(es) != k {
			err = errors.New("short table")
		}
		return err
	})
}

// TestAddressKeyIsAttached (r2 finding 3; mutants "address key never
// attached", "address cap huge", "address cap not enforced"): three
// identities from one direct address, on three pages, stall a reply each;
// the address holds at most its cap, a fourth identity from that address
// finds no room, and a reader from another address is served at once.
func TestAddressKeyIsAttached(t *testing.T) {
	clk := newClock()
	n := startNodeWith(t, testConfig(t.TempDir(), clk), func(l *limits) {
		l.netw, l.memWait = 2<<20, 500*time.Millisecond
	})
	c := n.client(clk)
	var pagesOf []*owner
	var objs [][]byte
	for i := 0; i < 4; i++ {
		o := newOwner(t, []byte(n.h.ID()))
		setup(t, n, c, o)
		obj := blob(t, 1<<20)
		if err := c.Put(ctx(t), o.W, obj, 10); err != nil {
			t.Fatal(err)
		}
		pagesOf, objs = append(pagesOf, o), append(objs, obj)
	}
	evil := []*Client{n.client(clk), n.client(clk), n.client(clk), n.client(clk)}
	other := n.client(clk)
	by := map[peer.ID]string{other.H.ID(): "/ip4/198.51.100.4/tcp/4001"}
	for _, e := range evil {
		by[e.H.ID()] = "/ip4/203.0.113.7/tcp/4001"
	}
	fromAddrs(t, by)
	for i := 0; i < 3; i++ {
		stalledGet(t, evil[i], Request{Verb: VerbGet, Slot: sb(pagesOf[i].slot()), Name: ObjectName(objs[i]), Max: 1 << 20})
	}
	const key = "n:203.0.113.7/32"
	for i := 0; n.st.mem.held(key) < 2<<20; i++ {
		if i > 200 {
			t.Fatalf("one address holds %d, want its cap of 2 MiB", n.st.mem.held(key))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := evil[3].Get(ctx(t), pagesOf[3].slot(), ObjectName(objs[3]), 1<<20); err == nil {
		t.Fatal("a fourth identity from a full address was served")
	}
	within(t, "a reader from another address", time.Second, func(cx context.Context) error {
		_, err := other.Get(cx, pagesOf[3].slot(), ObjectName(objs[3]), 1<<20)
		return err
	})
	if h := n.st.mem.held(key); h > 2<<20 {
		t.Fatalf("one address holds %d, past its cap", h)
	}
}

// TestUnreadyStreamsPerAddress (r2 finding 1): three identities from one
// direct address open eight streams each and say nothing. The address
// holds unreadyPerNet of them; the rest are reset at once, not at the
// negotiation deadline; a peer from another address is served at once.
func TestUnreadyStreamsPerAddress(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	if err := c.PutHead(ctx(t), o.W, o.room(t, 1), 1); err != nil {
		t.Fatal(err)
	}
	evil := []*Client{n.client(clk), n.client(clk), n.client(clk)}
	other := n.client(clk)
	by := map[peer.ID]string{other.H.ID(): "/ip4/198.51.100.4/tcp/4001"}
	for _, e := range evil {
		by[e.H.ID()] = "/ip4/203.0.113.7/tcp/4001"
	}
	fromAddrs(t, by)
	var idle []network.Stream
	for _, e := range evil {
		if err := e.H.Connect(ctx(t), n.h.Peerstore().PeerInfo(n.h.ID())); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < peerStreams; i++ {
			st, err := e.H.Network().NewStream(ctx(t), n.h.ID())
			if err != nil {
				t.Fatal(err)
			}
			idle = append(idle, st)
			t.Cleanup(func() { st.Reset() })
		}
	}
	reset := 0
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, st := range idle {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = st.SetReadDeadline(time.Now().Add(time.Second))
			_, err := io.Copy(io.Discard, st)
			var ne net.Error
			if err != nil && !(errors.As(err, &ne) && ne.Timeout()) {
				mu.Lock()
				reset++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if want := len(idle) - unreadyPerNet; reset != want {
		t.Fatalf("one address opened %d silent streams; %d were reset within a second, want %d", len(idle), reset, want)
	}
	within(t, "a get from another address", time.Second, func(cx context.Context) error {
		_, err := other.Get(cx, o.slot(), HeadName, 1<<20)
		return err
	})
}

// TestStreamCapsOnTheSmallestBox (r2 finding 1; mutants "per-peer streams
// 64", "per-peer streams 128", "negotiation wait 10 minutes"): the caps
// against the resource manager's table on the smallest box (1 GB: an
// eighth of it, 128 MiB, is the table's unscaled base). Filling the
// transient scope every new stream waits in takes sixteen peer ids, or
// eight direct addresses; SOCIAL.md says these numbers.
func TestStreamCapsOnTheSmallestBox(t *testing.T) {
	sc := storeScaling()
	l := sc.Scale(smallestBox, 1024).ToPartialLimitConfig()
	tr := int(l.Transient.StreamsInbound)
	if tr != 128 {
		t.Fatalf("the smallest box's transient scope takes %d inbound streams; SOCIAL.md says 128", tr)
	}
	if p := int(l.PeerDefault.StreamsInbound); p != peerStreams || tr/p != 16 {
		t.Fatalf("a peer may open %d inbound streams: the transient scope's %d is %d peers, want 16", p, tr, tr/p)
	}
	if tr/unreadyPerNet != 8 {
		t.Fatalf("an address may hold %d silent streams: the transient scope's %d is %d addresses, want 8", unreadyPerNet, tr, tr/unreadyPerNet)
	}
	if negotiateWait != 3*time.Second || defaultLimits.head != 5*time.Second {
		t.Fatalf("silent phases %v to negotiate, %v for the header; SOCIAL.md says 3 s and 5 s", negotiateWait, defaultLimits.head)
	}
	// The 1 GB box's own scaling is that table.
	if l2 := sc.Scale(1<<30/8, 1024).ToPartialLimitConfig(); l2.Transient.StreamsInbound != l.Transient.StreamsInbound {
		t.Fatal("a 1 GB box does not get the base table")
	}
}

// TestHeaderWaitIsShort (r2 finding 1): a stream that names the protocol
// and sends no header is cut at the header wait, not at a step.
func TestHeaderWaitIsShort(t *testing.T) {
	clk := newClock()
	n := startNodeWith(t, testConfig(t.TempDir(), clk), func(l *limits) { l.head = 500 * time.Millisecond })
	st := rawStream(t, n.client(clk))
	defer st.Reset()
	start := time.Now()
	_ = st.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.Copy(io.Discard, st); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("a silent stream was not cut: %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("a silent stream was held %v, header wait 500 ms", d)
	}
}

// TestCheckpointOffTheWriteLock (r2 finding 4): with a reader holding the
// write-ahead log, head puts return at once instead of waiting behind a
// checkpoint, and the replaced heads still leave the disk once the reader
// lets go, without another erasure to ask for it (the checkpointer tries
// again).
func TestCheckpointOffTheWriteLock(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	n := startNode(t, cfg)
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	h1 := o.room(t, 1)
	if err := c.PutHead(ctx(t), o.W, h1, 1); err != nil {
		t.Fatal(err)
	}
	settle(t, n.st)
	// Another connection holds a read transaction open: no checkpoint can
	// finish past it.
	rdb, err := sql.Open("sqlite", "file:"+filepath.Join(cfg.Dir, "store.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer rdb.Close()
	tx, err := rdb.Begin()
	if err != nil {
		t.Fatal(err)
	}
	var k int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM obj`).Scan(&k); err != nil {
		t.Fatal(err)
	}
	for v := uint64(2); v <= 6; v++ {
		start := time.Now()
		if err := c.PutHead(ctx(t), o.W, o.room(t, v), v); err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d > 600*time.Millisecond {
			t.Fatalf("head put %d took %v with a reader on the log", v, d)
		}
	}
	// Past the first try of the last erasure and a retry or two: a
	// checkpointer that gave up after one try would leave it there.
	time.Sleep(3 * ckEvery)
	if !onDisk(diskOf(t, cfg.Dir), h1) {
		t.Fatal("a checkpoint finished past the reader; the test proves nothing")
	}
	tx.Rollback()
	settle(t, n.st)
	if onDisk(diskOf(t, cfg.Dir), h1) {
		t.Fatal("a replaced head is still on the disk after the reader left")
	}
}

// TestTakeOverLeavesTheDisk (fix check 2a mutant "slot take-over not
// checkpointed"): a slot taken over from an expired allocation keeps
// nothing of it on the disk.
func TestTakeOverLeavesTheDisk(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	n := startNode(t, cfg)
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	old := blob(t, 64<<10)
	if err := c.Put(ctx(t), o.W, old, 10); err != nil {
		t.Fatal(err)
	}
	clk.Add((Retention + 3600) * time.Second)
	o2 := newOwner(t, []byte(n.h.ID()))
	code, err := n.st.NewCode()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Open(ctx(t), o2.A, "code", []byte(code), 1); err != nil {
		t.Fatal(err)
	}
	settle(t, n.st)
	if !onDisk(diskOf(t, cfg.Dir), old) {
		t.Fatal("the check cannot see the expired allocation's object")
	}
	if err := c.AddSlot(ctx(t), o2.A, o.W, 2); err != nil {
		t.Fatalf("take over: %v", err)
	}
	settle(t, n.st)
	if onDisk(diskOf(t, cfg.Dir), old) {
		t.Fatal("a slot taken over keeps its old object on the disk")
	}
}

// TestOperatorCloseKeepsTheNodeMark (r2 finding 5): an operator's command
// opened beside a running node, and closed after the node has served,
// does not write its stale totals over the node's mark.
func TestOperatorCloseKeepsTheNodeMark(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	cfg.DailyBytes = 1_000_000
	op, err := open(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := open(cfg, []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	alloc, slot := bytes.Repeat([]byte{1}, 16), bytes.Repeat([]byte{2}, 16)
	obj := blob(t, 1000)
	now := clk.Now().Unix()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO alloc (id, pub, seq, touched) VALUES (?, ?, 1, ?)`, []any{alloc, make([]byte, 32), now}},
		{`INSERT INTO slot (id, alloc, pub) VALUES (?, ?, ?)`, []any{slot, alloc, make([]byte, 32)}},
		{`INSERT INTO obj (slot, name, hash, size, put, data) VALUES (?, ?, ?, ?, ?, ?)`, []any{slot, ObjectName(obj), mustHash(obj), len(obj), now, obj}},
	} {
		if _, err := st.db.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 10; i++ {
		if resp, _ := st.Handle(Request{Verb: VerbGet, Slot: slot, Name: ObjectName(obj), Max: 1 << 20}, nil, "r"); !resp.Body {
			t.Fatal("read refused")
		}
	}
	mark := func() int64 {
		var sh int64
		if err := st.db.QueryRow(`SELECT shared FROM egress WHERE k = 0`).Scan(&sh); err != nil {
			t.Fatal(err)
		}
		return sh
	}
	before := mark()
	if before < 10_000 {
		t.Fatalf("the node's mark is %d after serving 10,000", before)
	}
	if err := op.Close(); err != nil {
		t.Fatal(err)
	}
	if after := mark(); after != before {
		t.Fatalf("an operator's command moved the node's mark from %d to %d", before, after)
	}
	// What a restart of the node would load, if it died now.
	again, err := open(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, sh, _ := again.Spent(hex.EncodeToString(alloc)); sh < 10_000 {
		t.Fatalf("a restart would count %d for 10,000 served", sh)
	}
	again.Close()
}

// TestStopClosesTheHostFirst (r2 finding 5): a node stopped with a reply
// in flight that its reader is not reading stops at once, and the day's
// total on the disk is what was sent, not the whole reply. The store
// closed first, and then waited for the stalled reply or wrote it as
// charged in full.
func TestStopClosesTheHostFirst(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	n := startNode(t, cfg)
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	obj := blob(t, MaxObject)
	if err := c.Put(ctx(t), o.W, obj, 10); err != nil {
		t.Fatal(err)
	}
	stalledGet(t, n.client(clk), Request{Verb: VerbGet, Slot: sb(o.slot()), Name: ObjectName(obj), Max: MaxObject})
	for i := 0; ; i++ {
		if _, sh, _ := n.st.Spent(idHex(o)); sh == MaxObject {
			break
		}
		if i > 200 {
			t.Fatal("the stalled get was not charged")
		}
		time.Sleep(10 * time.Millisecond)
	}
	h, st := n.h, n.st
	n.close()
	n.h = nil // stopped here, not by the cleanup
	done := make(chan struct{})
	start := time.Now()
	go func() { stopNode(h, st); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the node did not stop within 5 s with a reply in flight")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("the node took %v to stop", d)
	}
	again, err := open(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if _, sh, _ := again.Spent(idHex(o)); sh >= MaxObject/2 {
		t.Fatalf("a reply cut by the stop was written as %d of %d", sh, MaxObject)
	}
}

// TestClockHoldSurvivesRestart (r2 finding 6): a store that starts with
// its clock a year past its last GC holds the GC, deleting nothing.
func TestClockHoldSurvivesRestart(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	st, err := open(cfg, []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	alloc, slot := bytes.Repeat([]byte{1}, 16), bytes.Repeat([]byte{2}, 16)
	obj := blob(t, 1000)
	now := clk.Now().Unix()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO alloc (id, pub, seq, touched) VALUES (?, ?, 1, ?)`, []any{alloc, make([]byte, 32), now}},
		{`INSERT INTO slot (id, alloc, pub) VALUES (?, ?, ?)`, []any{slot, alloc, make([]byte, 32)}},
		{`INSERT INTO obj (slot, name, hash, size, put, data) VALUES (?, ?, ?, ?, ?, ?)`, []any{slot, ObjectName(obj), mustHash(obj), len(obj), now, obj}},
	} {
		if _, err := st.db.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	attach := func(st *Store) chan error {
		priv, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
		h, err := NewHost(priv, nil) // dial-only: it listens nowhere
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.Close() })
		errs := make(chan error, 64)
		st.Attach(context.Background(), h, func(err error) { errs <- err })
		return errs
	}
	attach(st)
	for i := 0; ; i++ {
		var last int64
		if st.db.QueryRow(`SELECT last FROM gc WHERE k = 0`).Scan(&last) == nil && last == now {
			break
		}
		if i > 200 {
			t.Fatal("the first GC was not recorded")
		}
		time.Sleep(10 * time.Millisecond)
	}
	st.Close()
	clk.Add(400 * 24 * time.Hour)
	st, err = open(cfg, []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	errs := attach(st)
	select {
	case err := <-errs:
		if !strings.Contains(err.Error(), "GC held") {
			t.Fatalf("first GC after the restart: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the first GC after a restart with the clock a year ahead was not held")
	}
	var rows int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM obj`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("a restart with the clock a year ahead left %d objects", rows)
	}
}

// TestBodyIsHashedAgain (Sum; mutant "header Sum trusted after the body"):
// a valid header for one body, followed by another body of the same
// length, is refused after the body and stores nothing.
func TestBodyIsHashedAgain(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	signed, swapped := blob(t, 64<<10), blob(t, 64<<10)
	req := signedReq(c, VerbPut, o.W, ObjectName(signed), 10, signed)
	st := rawStream(t, c)
	defer st.Reset()
	_ = st.SetDeadline(time.Now().Add(10 * time.Second))
	if err := writeHeader(st, req); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Write(swapped); err != nil {
		t.Fatal(err)
	}
	_ = st.CloseWrite()
	var resp Response
	if err := readHeader(st, &resp); err == nil && resp.OK {
		t.Fatal("a body swapped under a signed header was taken")
	}
	var k int
	if err := n.st.db.QueryRow(`SELECT COUNT(*) FROM obj WHERE data = ? OR name = ?`, swapped, ObjectName(signed)).Scan(&k); err != nil || k != 0 {
		t.Fatalf("a swapped body left %d rows", k)
	}
	// The same header with its own body is taken.
	if err := c.Put(ctx(t), o.W, signed, 11); err != nil {
		t.Fatal(err)
	}
}

// TestPutRefusedBeforeItsBody (mutants "pre-check skips the slot",
// "pre-check skips expiry", "a put with no Sum accepted before its
// body"): a put whose signature holds but whose slot is not a live one,
// whose expiry has passed, or which carries no Sum, holds no byte of its
// body while the body streams in.
func TestPutRefusedBeforeItsBody(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	body := blob(t, 2<<20)
	stranger := signedReq(c, VerbPut, newKey(t), ObjectName(body), 10, body)
	expired := Request{Verb: VerbPut, Name: ObjectName(body), Version: 10, Expiry: clk.Now().Unix() - 10}
	Sign(&expired, []byte(n.h.ID()), o.W, body)
	noSum := signedReq(c, VerbPut, o.W, ObjectName(body), 10, body)
	noSum.Sum = nil
	for what, req := range map[string]Request{"a stranger's own key": stranger, "past its expiry": expired, "no Sum": noSum} {
		n.st.mem.resetPeak()
		st := rawStream(t, n.client(clk))
		_ = st.SetDeadline(time.Now().Add(10 * time.Second))
		if err := writeHeader(st, req); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Write(body[:1<<20]); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		time.Sleep(200 * time.Millisecond)
		if p := n.st.mem.maxUsed(); p != 0 {
			t.Errorf("a put with %s held %d bytes of its body", what, p)
		}
		st.Reset()
	}
}

// slowRead reads st at about rate bytes a second, until it ends or has
// read n bytes or the guard passes, and returns what it read and when it
// ended.
func slowRead(st network.Stream, n int, rate int, guard time.Duration) (int, time.Duration, error) {
	start := time.Now()
	buf := make([]byte, rate/10)
	got := 0
	for got < n && time.Since(start) < guard {
		_ = st.SetReadDeadline(time.Now().Add(5 * time.Second))
		m, err := io.ReadFull(st, buf[:min(len(buf), n-got)])
		got += m
		if err != nil {
			return got, time.Since(start), err
		}
		time.Sleep(100 * time.Millisecond)
	}
	return got, time.Since(start), nil
}

// TestReplyMinimumRate (mutant "reply with no minimum rate"): a reader
// that keeps every step but reads below the minimum rate is cut long
// before it has the whole object.
func TestReplyMinimumRate(t *testing.T) {
	clk := newClock()
	n := startNodeWith(t, testConfig(t.TempDir(), clk), func(l *limits) {
		l.step, l.rate, l.exchange = 4*time.Second, 512<<10, time.Minute
	})
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	obj := blob(t, 1<<20)
	if err := c.Put(ctx(t), o.W, obj, 10); err != nil {
		t.Fatal(err)
	}
	st := stalledGet(t, n.client(clk), Request{Verb: VerbGet, Slot: sb(o.slot()), Name: ObjectName(obj), Max: 1 << 20})
	var resp Response
	if err := readHeader(st, &resp); err != nil || !resp.Body {
		t.Fatalf("get: %+v %v", resp, err)
	}
	// 64 KiB/s: half a stream window (when the reader's window update is
	// sent) in 2 s, within the 4 s step; an eighth of the minimum rate.
	got, d, err := slowRead(st, len(obj), 64<<10, 12*time.Second)
	if err == nil || got >= len(obj) {
		t.Fatalf("a reader at an eighth of the minimum rate read %d of %d in %v", got, len(obj), d)
	}
	if d > 9*time.Second {
		t.Fatalf("a reader below the minimum rate was cut only after %v", d)
	}
}

// TestDrainMinimumRate (mutant "drain with no minimum rate"): a refused
// put's body, read and dropped, must keep the minimum rate too.
func TestDrainMinimumRate(t *testing.T) {
	clk := newClock()
	n := startNodeWith(t, testConfig(t.TempDir(), clk), func(l *limits) {
		l.step, l.rate, l.exchange = 2*time.Second, 256<<10, time.Minute
	})
	body := blob(t, 1<<20)
	st := rawStream(t, n.client(clk))
	defer st.Reset()
	if err := writeHeader(st, Request{Verb: VerbPut, Key: pub(newKey(t)), Sig: make([]byte, 64), Name: ObjectName(body),
		Version: 9, Expiry: clk.Now().Unix() + 60, Size: int64(len(body)), Sum: mustHash(body)}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for sent := 0; sent < len(body); sent += 8 << 10 {
		_ = st.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := st.Write(body[sent : sent+8<<10]); err != nil {
			if d := time.Since(start); d > 9*time.Second {
				t.Fatalf("a refused body below the minimum rate was cut only after %v", d)
			}
			return
		}
		time.Sleep(125 * time.Millisecond) // 64 KiB/s
	}
	// The whole body went: was it read to the end?
	_ = st.CloseWrite()
	_ = st.SetReadDeadline(time.Now().Add(3 * time.Second))
	var resp Response
	if readHeader(st, &resp) == nil {
		t.Fatalf("a refused body at a quarter of the minimum rate was read whole in %v", time.Since(start))
	}
}
