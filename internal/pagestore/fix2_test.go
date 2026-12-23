package pagestore

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	p2pcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/pages"
)

// Tests for the fix check of 2a (FIXCHECK-2a.md). Each names its finding.

// TestIdleNegotiationIsCut (finding 1, the fix check's repro): one peer on
// one connection opens far more streams than the transient scope holds and
// never names a protocol. An honest get, a new peer's get and the owner's
// put still go through at once, and the idle streams are cut at the
// negotiation deadline.
func TestIdleNegotiationIsCut(t *testing.T) {
	prev := negotiateWait
	negotiateWait = 2 * time.Second
	t.Cleanup(func() { negotiateWait = prev })
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	if err := c.PutHead(ctx(t), o.W, o.room(t, 1), 1); err != nil {
		t.Fatal(err)
	}
	// Above the transient scope's inbound streams on any box this runs on
	// (625 on 32 GB), from one peer, saying nothing.
	evil := n.client(clk)
	if err := evil.H.Connect(ctx(t), n.h.Peerstore().PeerInfo(n.h.ID())); err != nil {
		t.Fatal(err)
	}
	opened := time.Now()
	var idle []network.Stream
	for i := 0; i < 1000; i++ {
		st, err := evil.H.Network().NewStream(ctx(t), n.h.ID())
		if err != nil {
			break
		}
		idle = append(idle, st)
	}
	defer func() {
		for _, st := range idle {
			st.Reset()
		}
	}()
	if len(evil.H.Network().ConnsToPeer(n.h.ID())) != 1 {
		t.Fatal("the idle streams are not on one connection")
	}
	quick := func(what string, f func(context.Context) error) {
		t.Helper()
		c, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := f(c); err != nil {
			t.Fatalf("%s while one peer holds idle streams: %v", what, err)
		}
	}
	quick("honest get", func(cx context.Context) error {
		_, err := c.Get(cx, o.slot(), HeadName, 1<<20)
		return err
	})
	quick("a new peer's get", func(cx context.Context) error {
		_, err := n.client(clk).Get(cx, o.slot(), HeadName, 1<<20)
		return err
	})
	quick("the owner's put", func(cx context.Context) error { return c.PutHead(cx, o.W, o.room(t, 2), 2) })
	// The first idle stream, which the store took, is cut at the
	// deadline: whatever negotiation said first, it then ends in an error.
	st := idle[0]
	_ = st.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.Copy(io.Discard, st); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("an idle stream was not cut: %v", err)
	}
	if d := time.Since(opened); d > negotiateWait+2*time.Second {
		t.Fatalf("an idle stream was held %v, past the negotiation deadline %v", d, negotiateWait)
	}
	// One peer's ceiling is well under the transient scope's.
	l := storeLimits().ToPartialLimitConfig()
	if p, tr := int(l.PeerDefault.StreamsInbound), int(l.Transient.StreamsInbound); p != peerStreams || p*4 > tr {
		t.Fatalf("a peer may open %d inbound streams, the transient scope %d", p, tr)
	}
}

// TestClientHonoursContextOnSilentStore (finding 3): a store that takes
// the stream and never negotiates does not hold the caller past its
// context, whether the context has a deadline or is cancelled.
func TestClientHonoursContextOnSilentStore(t *testing.T) {
	priv, _, err := p2pcrypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	silent, err := NewHost(priv, []string{testListen})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { silent.Close() })
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	silent.Network().SetStreamHandler(func(s network.Stream) { <-hold; s.Reset() })
	cpriv, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
	ch, err := NewHost(cpriv, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ch.Close() })
	ch.Peerstore().AddAddrs(silent.ID(), silent.Addrs(), peerstore.PermanentAddrTTL)
	c := &Client{H: ch, Node: silent.ID()}
	var slot pages.Slot
	within := func(what string, cx context.Context) {
		t.Helper()
		done := make(chan error, 1)
		start := time.Now()
		go func() { _, err := c.Get(cx, slot, HeadName, 1<<20); done <- err }()
		select {
		case err := <-done:
			if err == nil {
				t.Fatalf("%s: a silent store answered", what)
			}
			if d := time.Since(start); d > 2*time.Second {
				t.Fatalf("%s: held %v", what, d)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: Get still blocked after 5 s", what)
		}
	}
	dl, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	within("deadline", dl)
	cc, cancel2 := context.WithCancel(context.Background())
	time.AfterFunc(500*time.Millisecond, cancel2)
	within("cancel", cc)
}

// TestSlowBodyIsCut (finding 2): a body that moves, but below the minimum
// rate, is cut long before the exchange ceiling.
func TestSlowBodyIsCut(t *testing.T) {
	clk := newClock()
	n := startNodeWith(t, testConfig(t.TempDir(), clk), func(l *limits) {
		l.step, l.exchange = time.Second, time.Minute
	})
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	body := blob(t, 1<<20)
	req := signedReq(c, VerbPut, o.W, ObjectName(body), 10, body)
	st := rawStream(t, c)
	defer st.Reset()
	if err := writeHeader(st, req); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for sent := 0; sent < len(body); sent += 1 << 10 {
		if _, err := st.Write(body[sent : sent+1<<10]); err != nil {
			break
		}
		if time.Since(start) > 6*time.Second {
			t.Fatal("a body at 5 KiB/s was not cut")
		}
		time.Sleep(200 * time.Millisecond)
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("a slow body was held %v", d)
	}
	waitUsed(t, n, 0)
}

// TestExchangeCeiling (fix check mutant "no exchange ceiling"): a body that
// keeps every step and the rate is still cut at the ceiling.
func TestExchangeCeiling(t *testing.T) {
	clk := newClock()
	n := startNodeWith(t, testConfig(t.TempDir(), clk), func(l *limits) {
		l.step, l.exchange, l.rate = 5*time.Second, time.Second, 0
	})
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	body := blob(t, 1<<20)
	req := signedReq(c, VerbPut, o.W, ObjectName(body), 10, body)
	st := rawStream(t, c)
	defer st.Reset()
	if err := writeHeader(st, req); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for sent := 0; sent < len(body); sent += 1 << 10 {
		if _, err := st.Write(body[sent : sent+1<<10]); err != nil {
			break
		}
		if time.Since(start) > 4*time.Second {
			t.Fatal("an exchange ran past its ceiling")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("an exchange ran %v, ceiling 1 s", d)
	}
}

// TestSlowReaderNotCutWhileItReads (fix check mutant "no per-chunk write
// deadline"): a reader that keeps reading, slower than one step in all, is
// served whole: every chunk has its own deadline.
func TestSlowReaderNotCutWhileItReads(t *testing.T) {
	clk := newClock()
	n := startNodeWith(t, testConfig(t.TempDir(), clk), func(l *limits) {
		l.step, l.rate = 500*time.Millisecond, 0
	})
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	obj := blob(t, 2<<20)
	if err := c.Put(ctx(t), o.W, obj, 10); err != nil {
		t.Fatal(err)
	}
	st := rawStream(t, c)
	defer st.Reset()
	if err := writeHeader(st, Request{Verb: VerbGet, Slot: sb(o.slot()), Name: ObjectName(obj), Max: 4 << 20}); err != nil {
		t.Fatal(err)
	}
	var resp Response
	if err := readHeader(st, &resp); err != nil || !resp.Body {
		t.Fatalf("get: %+v %v", resp, err)
	}
	got := make([]byte, 0, len(obj))
	buf := make([]byte, 16<<10)
	start := time.Now()
	var rerr error
	for len(got) < len(obj) {
		_ = st.SetReadDeadline(time.Now().Add(5 * time.Second))
		m, err := st.Read(buf)
		got = append(got, buf[:m]...)
		if err != nil {
			rerr = err
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !bytes.Equal(got, obj) {
		t.Fatalf("a steady reader got %d of %d bytes in %v: %v", len(got), len(obj), time.Since(start), rerr)
	}
	if time.Since(start) < time.Second {
		t.Fatal("the read was not slower than a step; the test proves nothing")
	}
}

// TestCheapIdentitiesCannotHoldTheAccount (finding 2): many peer ids that
// read one page and stop hold at most that page's share of the account, so
// a reader of another page is served; a stranger's put holds nothing.
func TestCheapIdentitiesCannotHoldTheAccount(t *testing.T) {
	clk := newClock()
	n := startNodeWith(t, testConfig(t.TempDir(), clk), func(l *limits) {
		l.inflight, l.peer, l.group, l.memWait = 4<<20, 2<<20, 1536<<10, 300*time.Millisecond
		l.step, l.rate = 10*time.Second, 0
	})
	c := n.client(clk)
	a, b := newOwner(t, []byte(n.h.ID())), newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, a)
	setup(t, n, c, b)
	objA, objB := blob(t, 600<<10), blob(t, 600<<10)
	if err := c.Put(ctx(t), a.W, objA, 10); err != nil {
		t.Fatal(err)
	}
	if err := c.Put(ctx(t), b.W, objB, 10); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		st := rawStream(t, n.client(clk))
		defer st.Reset()
		if err := writeHeader(st, Request{Verb: VerbGet, Slot: sb(a.slot()), Name: ObjectName(objA), Max: 1 << 20}); err != nil {
			t.Fatal(err)
		}
		var resp Response
		_ = st.SetReadDeadline(time.Now().Add(5 * time.Second))
		_ = readHeader(st, &resp)
	}
	if got, err := n.client(clk).Get(ctx(t), b.slot(), ObjectName(objB), 1<<20); err != nil || !bytes.Equal(got, objB) {
		t.Fatalf("a reader of another page, with six identities stalled on one: %v", err)
	}
	allocA := "g:r:" + string(idOf(pub(a.A)))
	if h := n.st.mem.held(allocA); h == 0 || h > 1536<<10 {
		t.Fatalf("readers of one page hold %d", h)
	}
	// A stranger's put, with a hash and a signature that do not verify, is
	// read and dropped: it holds nothing while its body streams in.
	for _, st := range []network.Stream{rawStream(t, n.client(clk)), rawStream(t, n.client(clk))} {
		defer st.Reset()
		body := blob(t, 2<<20)
		sum := mustHash(body)
		if err := writeHeader(st, Request{Verb: VerbPut, Key: pub(newKey(t)), Sig: make([]byte, 64), Name: ObjectName(body), Version: 9, Expiry: clk.Now().Unix() + 60, Size: int64(len(body)), Sum: sum}); err != nil {
			t.Fatal(err)
		}
		// Its own deadline: a store that does not read a refused body
		// fails here, not at the suite's timeout.
		_ = st.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := st.Write(body[:1<<20]); err != nil {
			t.Fatalf("a stranger's body was not read: %v", err)
		}
	}
	if h := n.st.mem.held("g:small"); h != 0 {
		t.Fatalf("strangers' puts hold %d", h)
	}
	held := n.st.mem.Used()
	if held > 1536<<10 {
		t.Fatalf("the account holds %d with strangers' bodies in flight", held)
	}
}

// TestNetKey (finding 2): direct connections are held per address prefix;
// relayed and loopback ones are not.
func TestNetKey(t *testing.T) {
	for a, want := range map[string]string{
		"/ip4/203.0.113.7/tcp/1":             "n:203.0.113.7/32",
		"/ip6/2001:db8:1:2:3::9/tcp/1":       "n:2001:db8:1::/56",
		"/ip4/127.0.0.1/tcp/1":               "",
		"/ip4/203.0.113.9/tcp/1/p2p-circuit": "",
		"/ip6/::ffff:203.0.113.7/tcp/1":      "n:203.0.113.7/32",
		"/ip6/2001:db8:1:2ff:3::9/tcp/1":     "n:2001:db8:1:200::/56",
	} {
		if got := netKey(ma.StringCast(a)); got != want {
			t.Errorf("%s: %q, want %q", a, got, want)
		}
	}
}

// TestHeadsReplyIsAccounted (fix check mutant "heads reply not
// accounted"): the table of heads is held in the account before it is
// built, so an account too small for it refuses it.
func TestHeadsReplyIsAccounted(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	if err := c.PutHead(ctx(t), o.W, o.room(t, 1), 1); err != nil {
		t.Fatal(err)
	}
	n.st.mem.mu.Lock()
	n.st.mem.max = headEntrySz - 1
	n.st.mem.mu.Unlock()
	if _, err := n.client(clk).Heads(ctx(t), "all", 1<<20); err != ErrRefused {
		t.Fatalf("a table larger than the account: %v", err)
	}
	n.st.mem.mu.Lock()
	n.st.mem.max = inflightMax
	n.st.mem.mu.Unlock()
	if es, err := n.client(clk).Heads(ctx(t), "all", 1<<20); err != nil || len(es) != 1 {
		t.Fatalf("heads: %v %v", es, err)
	}
}

// TestHeadsIDVector pins the heads-id label (fix check: "HeadsID without
// its label" survived): SHA-256("concord store heads v1" 0x00 ‖ slot)[:16]
// for the slot 00 01 … 0f.
func TestHeadsIDVector(t *testing.T) {
	var slot pages.Slot
	for i := range slot {
		slot[i] = byte(i)
	}
	id := HeadsID(slot)
	if got := hex.EncodeToString(id[:]); got != "2ee0ebe305053feb849d4ba4c5cd85d1" {
		t.Fatalf("HeadsID(00..0f) = %s", got)
	}
}

// TestNewSlotRowPaysQuota (fix check mutant "new slot row free at slot
// time"): a new slot's row counts against its allocation's bytes, so an
// allocation within a row of full cannot add one.
func TestNewSlotRowPaysQuota(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	// One slot row, three 5 MiB objects and one more, to 100 bytes short.
	for i := 0; i < 3; i++ {
		if err := c.Put(ctx(t), o.W, blob(t, MaxObject), uint64(10+i)); err != nil {
			t.Fatal(err)
		}
	}
	last := AllocBytes - 100 - rowCost - 3*(MaxObject+rowCost) - rowCost
	if err := c.Put(ctx(t), o.W, blob(t, last), 13); err != nil {
		t.Fatal(err)
	}
	if used, _ := n.st.used(n.st.db, idOf(pub(o.A))); used != AllocBytes-100 {
		t.Fatalf("used %d, want %d", used, AllocBytes-100)
	}
	wantCode(t, c.AddSlot(ctx(t), o.A, newKey(t), 20), CodeQuota)
}

// TestDiskPragmas (fix check mutants "synchronous NORMAL", "no
// max_page_count", "journal_size_limit off"): the settings every
// connection of the store runs with.
func TestDiskPragmas(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	st, err := open(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, p := range []struct {
		name string
		want int64
	}{
		{"synchronous", 2}, {"secure_delete", 1}, {"journal_size_limit", 0},
		{"max_page_count", cfg.MaxDisk/4096 + 1024}, {"busy_timeout", 5000},
	} {
		var got int64
		if err := st.db.QueryRow(`PRAGMA ` + p.name).Scan(&got); err != nil || got != p.want {
			t.Errorf("%s = %d (%v), want %d", p.name, got, err, p.want)
		}
	}
	var mode string
	if err := st.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Errorf("journal_mode %q", mode)
	}
}

// TestWriteTakesTheLockAtBegin (fix check mutant "_txlock deferred"): a
// write transaction holds the write lock from its BEGIN, so a second
// process (the operator's command) waits behind it instead of slipping a
// write in between its read and its write.
func TestWriteTakesTheLockAtBegin(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	a, err := open(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := open(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	tx, err := a.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	conn, err := b.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), `PRAGMA busy_timeout=100`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), `INSERT INTO code (hash, expires) VALUES (x'00', 1)`); err == nil {
		t.Fatal("another process wrote while a write transaction was open")
	}
}

// TestClientChecksHash (fix check mutant "client hash check off"): an
// object named by its hash that comes back with other bytes is refused.
func TestClientChecksHash(t *testing.T) {
	priv, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
	liar, err := NewHost(priv, []string{testListen})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { liar.Close() })
	other := blob(t, 1000)
	liar.SetStreamHandler(Protocol, func(st network.Stream) {
		defer st.Close()
		var req Request
		if readHeader(st, &req) != nil {
			st.Reset()
			return
		}
		_ = writeHeader(st, Response{OK: true, Size: int64(len(other)), Body: true})
		_, _ = st.Write(other)
	})
	cpriv, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
	ch, err := NewHost(cpriv, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ch.Close() })
	ch.Peerstore().AddAddrs(liar.ID(), liar.Addrs(), peerstore.PermanentAddrTTL)
	c := &Client{H: ch, Node: liar.ID()}
	var slot pages.Slot
	if b, err := c.Get(ctx(t), slot, ObjectName(blob(t, 1000)), 1<<20); b != nil || !errors.Is(err, ErrMismatch) {
		t.Fatalf("bytes that do not match their name: %v", err)
	} else if n, ok := ReadCount(err); !ok || n != int64(len(other)) {
		t.Fatalf("a mismatch says it read %d (%v), not the %d bytes sent", n, ok, len(other))
	}
	if got, err := c.Get(ctx(t), slot, ObjectName(other), 1<<20); err != nil || !bytes.Equal(got, other) {
		t.Fatalf("bytes that match: %v", err)
	}
}

// TestGetServesOnlyTheObjectItSized (fix check mutant "get serves on a
// hash mismatch"): a head replaced between the lookup of its size and the
// read of its bytes, by one of the same size, is refused and not charged.
func TestGetServesOnlyTheObjectItSized(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	if err := c.PutHead(ctx(t), o.W, o.room(t, 1), 1); err != nil {
		t.Fatal(err)
	}
	h2 := o.room(t, 2)
	put := signedReq(c, VerbPut, o.W, HeadName, 2, h2)
	replaced := make(chan Response, 1)
	hook := func() {
		r, _ := n.st.Handle(put, h2, "owner")
		replaced <- r
	}
	getHook.Store(&hook)
	t.Cleanup(func() { getHook.Store(nil) })
	_, err := c.Get(ctx(t), o.slot(), HeadName, 1<<20)
	if r := <-replaced; !r.OK {
		t.Fatalf("the replacing put: %+v", r)
	}
	if !getRefused(err) {
		t.Fatalf("a head replaced under the read was served: %v", err)
	}
	if _, sh, _ := n.st.Spent(idHex(o)); sh != 0 {
		t.Fatalf("a refused read was charged %d", sh)
	}
}

// TestEgressExactAcrossRestarts (finding 4): a hundred clean restarts,
// each serving one read, count exactly what was served; refunds survive a
// restart; and a start that serves nothing writes no mark.
func TestEgressExactAcrossRestarts(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	cfg.DailyBytes = 1_000_000
	st, err := open(cfg, []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	// An allocation and an object, written straight to the disk: this
	// test is about the account, not the verbs.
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
	get := Request{Verb: VerbGet, Slot: slot, Name: ObjectName(obj), Max: 1 << 20}
	const runs = 100
	for i := 0; i < runs; i++ {
		if resp, _ := st.Handle(get, nil, "r"); !resp.OK || !resp.Body {
			t.Fatalf("run %d: read refused", i)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if st, err = open(cfg, []byte("node")); err != nil {
			t.Fatal(err)
		}
	}
	if h, sh, _ := st.Spent(hex.EncodeToString(alloc)); h != 0 || sh != runs*1000 || st.SpentFloors() != 0 {
		t.Fatalf("after %d restarts: heads %d, shared %d, floors %d; served %d", runs, h, sh, st.SpentFloors(), runs*1000)
	}
	// A refund (a reader that hung up) survives a clean stop.
	ch, ok := st.eg.get(clk.Now(), string(alloc), 50_000, 1)
	if !ok {
		t.Fatal("charge")
	}
	st.eg.refund(ch, 40_000)
	st.Close()
	if st, err = open(cfg, []byte("node")); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, sh, _ := st.Spent(hex.EncodeToString(alloc)); sh != runs*1000+10_000 {
		t.Fatalf("a refund was lost across a restart: shared %d, want %d", sh, runs*1000+10_000)
	}
}

// TestEgressMarksDoNotCompound (finding 4): a store that dies without
// Close starts from its marks, held to each part; a start that spends
// nothing writes nothing; and only the total that moved gets a new mark.
func TestEgressMarksDoNotCompound(t *testing.T) {
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	day := now.Unix() / 86400
	var writes [][4]int64
	e := newEgress(1_000_000) // heads 100,000; shared 400,000; pool 450,000; own 50,000
	e.save = func(d int64, m [4]int64) error { writes = append(writes, m); return nil }
	e.load(now, day, [4]int64{2_000_000, 518_500, 451_500, 60_000})
	if e.used() != [4]int64{100_000, 400_000, 450_000, 50_000} {
		t.Fatalf("marks past their parts loaded as %v", e.used())
	}
	// A hundred deaths with nothing spent move nothing.
	for i := 0; i < 100; i++ {
		e = newEgress(1_000_000)
		e.save = func(d int64, m [4]int64) error { writes = append(writes, m); return nil }
		e.load(now, day, [4]int64{1000, 2000, 3000, 0})
		e.persist()
	}
	if len(writes) != 0 {
		t.Fatalf("starts that spent nothing wrote %v", writes)
	}
	// One read from the shared half moves the shared mark only.
	if _, ok := e.get(now, "a", 10, 1); !ok {
		t.Fatal("charge")
	}
	if len(writes) != 1 || writes[0] != [4]int64{1000, 2010 + 4000, 3000, 0} {
		t.Fatalf("marks written %v", writes)
	}
}

// TestReplacedHeadAndSpentCodeLeaveTheDisk (finding 6): a head replaced by
// a newer one, and a code spent by open, are gone from the disk of the
// running store at once, not at the next GC.
func TestReplacedHeadAndSpentCodeLeaveTheDisk(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	n := startNode(t, cfg)
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	code, err := n.st.NewCode()
	if err != nil {
		t.Fatal(err)
	}
	secret, _ := decodeCode(code)
	settle(t, n.st)
	if !bytes.Contains(diskOf(t, cfg.Dir), codeHash(secret)) {
		t.Fatal("the check cannot see an unspent code")
	}
	if err := c.Open(ctx(t), o.A, "code", []byte(code), 1); err != nil {
		t.Fatal(err)
	}
	settle(t, n.st)
	if bytes.Contains(diskOf(t, cfg.Dir), codeHash(secret)) {
		t.Error("a spent code's hash is still on the disk")
	}
	if err := c.AddSlot(ctx(t), o.A, o.W, 2); err != nil {
		t.Fatal(err)
	}
	h1 := o.room(t, 1)
	if err := c.PutHead(ctx(t), o.W, h1, 1); err != nil {
		t.Fatal(err)
	}
	settle(t, n.st)
	if !onDisk(diskOf(t, cfg.Dir), h1) {
		t.Fatal("the check cannot see a head")
	}
	if err := c.PutHead(ctx(t), o.W, o.room(t, 2), 2); err != nil {
		t.Fatal(err)
	}
	settle(t, n.st)
	if onDisk(diskOf(t, cfg.Dir), h1) {
		t.Error("a replaced head is still on the disk")
	}
}

// TestOpenAndRunNodeRefuseWithoutSocial (review F16): Open and RunNode
// check the Social switch themselves, before they touch the disk or the
// network, whoever calls them. Social stays off here; the switch's on
// side is for a box with no network (HANDIN).
func TestOpenAndRunNodeRefuseWithoutSocial(t *testing.T) {
	t.Setenv(pages.SocialEnv, "")
	for _, v := range []string{"", "0", "true", "yes", "on"} {
		dir := filepath.Join(t.TempDir(), "node")
		cfg := Config{Dir: dir, MaxDisk: 64 * AllocBytes, DailyBytes: 30e9, Getenv: env(map[string]string{pages.SocialEnv: v})}
		if _, err := Open(cfg, nil); !errors.Is(err, ErrSocialOff) {
			t.Fatalf("Open with %s=%q: %v", pages.SocialEnv, v, err)
		}
		cx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := RunNode(cx, cfg, []string{testListen}, os.Stderr); !errors.Is(err, ErrSocialOff) {
			t.Fatalf("RunNode with %s=%q: %v", pages.SocialEnv, v, err)
		}
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Social off, and the store made %s", dir)
		}
	}
	// No Getenv reads the process environment, where Social is off.
	cfg := Config{Dir: filepath.Join(t.TempDir(), "node"), MaxDisk: 64 * AllocBytes, DailyBytes: 30e9}
	if _, err := Open(cfg, nil); !errors.Is(err, ErrSocialOff) {
		t.Fatalf("Open from the environment: %v", err)
	}
}

// TestClockJumpHoldsGC (review F16, the clock): a clock that moves weeks
// between two GC runs holds the GC for clockHold runs, deleting nothing;
// the GC then trusts the clock.
func TestClockJumpHoldsGC(t *testing.T) {
	clk := newClock()
	st, err := open(testConfig(t.TempDir(), clk), []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	n := &node{t: t, st: st}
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
	rows := func() int {
		var k int
		_ = n.st.db.QueryRow(`SELECT COUNT(*) FROM obj`).Scan(&k)
		return k
	}
	var g gcClock
	if err := n.st.gcTick(&g); err != nil {
		t.Fatal(err)
	}
	clk.Add(10 * time.Minute)
	if err := n.st.gcTick(&g); err != nil {
		t.Fatalf("an ordinary interval: %v", err)
	}
	clk.Add(400 * 24 * time.Hour)
	for i := 0; i < clockHold; i++ {
		if err := n.st.gcTick(&g); err == nil {
			t.Fatalf("run %d after a jump of a year ran", i+1)
		}
		if rows() != 1 {
			t.Fatal("a held GC deleted")
		}
		clk.Add(10 * time.Minute)
	}
	if err := n.st.gcTick(&g); err != nil {
		t.Fatal(err)
	}
	if rows() != 0 {
		t.Fatal("after the hold, the GC did not run")
	}
}

// TestRelayedPoolIsTheSystemScope (finding 7): the relayed pool takes as
// many sessions as the system scope lets in, which is what the doc says,
// and one direct address takes eight connections, not the rate limiter's
// sixteen (fix check mutant "per-address connection count off"). The
// resource manager is asked directly; no connection is made.
func TestRelayedPoolIsTheSystemScope(t *testing.T) {
	rm, err := newResourceManager()
	if err != nil {
		t.Fatal(err)
	}
	defer rm.Close()
	direct := ma.StringCast("/ip4/203.0.113.7/tcp/5555")
	took := 0
	for i := 0; i < 20; i++ {
		sc, err := rm.OpenConnection(network.DirInbound, false, direct)
		if err != nil {
			break
		}
		took++
		defer sc.Done()
	}
	if took != 8 {
		t.Fatalf("one direct address took %d connections, want 8", took)
	}
	// Each session is a peer of its own, as it is once its handshake is
	// done, so it leaves the transient scope.
	circuit := ma.StringCast("/ip4/203.0.113.9/tcp/4001/p2p-circuit")
	want := relayedConns(storeLimits()) - took
	relayed := 0
	for i := 0; i < want+10; i++ {
		sc, err := rm.OpenConnection(network.DirInbound, false, circuit)
		if err != nil {
			break
		}
		defer sc.Done()
		k, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
		id, _ := peer.IDFromPrivateKey(k)
		if err := sc.SetPeer(id); err != nil {
			break
		}
		relayed++
	}
	if relayed != want {
		t.Fatalf("the relayed pool took %d sessions beside %d direct, want %d (the system scope)", relayed, took, want)
	}
}
