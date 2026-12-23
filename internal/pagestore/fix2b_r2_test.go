package pagestore

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// Tests of the 2b fix round's fix check (FIXCHECK-2b-fable.md): N1 to N3,
// what was left of F2 and F4, and the surviving mutants m02, m12, m13.

// TestStoreCannotNamePeriod (N1; the reviewer's TestFCStorePicksPeriod,
// turned round): a store whose clock says another period cannot get that
// period into a device's token. TokenKey refuses a store more than
// TokenSkew from the device's clock, before anything is spent; within it,
// even across a period boundary, the period is the device's own.
func TestStoreCannotNamePeriod(t *testing.T) {
	dev := newClock()      // the device's clock: right
	storeClk := newClock() // the store's: whatever the operator likes
	n := startNode(t, tokenConfig(t, storeClk))
	want := [16]byte(testTokens(t, 0).id[:16])
	truePeriod := Period(dev.Now())
	for _, tag := range []uint32{1, 7, 1000} {
		target := time.Unix(int64(truePeriod+tag)*TokenPeriod+1, 0)
		storeClk.Add(target.Sub(storeClk.Now()))
		if _, _, err := n.client(dev).TokenKey(ctx(t), want); !errors.Is(err, ErrStoreClock) {
			t.Fatalf("a store %d periods ahead: %v", tag, err)
		}
	}
	// Six minutes off either way is refused.
	for _, off := range []time.Duration{TokenSkew + time.Minute, -TokenSkew - time.Minute} {
		storeClk.Add(dev.Now().Add(off).Sub(storeClk.Now()))
		if _, _, err := n.client(dev).TokenKey(ctx(t), want); !errors.Is(err, ErrStoreClock) {
			t.Fatalf("a store %v off: %v", off, err)
		}
	}
	// The device two minutes before a boundary, the store two after: the
	// key is taken and the period is the device's.
	end := time.Unix(int64(truePeriod+1)*TokenPeriod, 0)
	dev.Add(end.Add(-2 * time.Minute).Sub(dev.Now()))
	storeClk.Add(end.Add(2 * time.Minute).Sub(storeClk.Now()))
	pk, period, err := n.client(dev).TokenKey(ctx(t), want)
	if err != nil || period != truePeriod || Period(storeClk.Now()) == truePeriod {
		t.Fatalf("across a boundary: period %d (device %d, store %d), %v", period, truePeriod, Period(storeClk.Now()), err)
	}
	r, blinded, err := NewTokenRequest(pk, []byte(n.h.ID()), period)
	if err != nil {
		t.Fatal(err)
	}
	bsig, err := testTokens(t, 0).sk.BlindSign(blinded)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := r.Finalize(bsig)
	if err != nil {
		t.Fatal(err)
	}
	if got := binary.BigEndian.Uint32(tok[:4]); got != truePeriod {
		t.Fatalf("the token names period %d, the device's is %d", got, truePeriod)
	}
}

// TestIssueRepeatsCapped (N3, and F5's expiry; the reviewer's
// TestFCIssueRepeatFlood and TestFCRepeatPastExpiry): a repeated `issue`
// gets the answer it got, from memory, not a new signature, at most
// issueRepeats times; every answer is charged; a repeat whose request
// carries another expiry than the one minted is refused.
func TestIssueRepeatsCapped(t *testing.T) {
	clk := newClock()
	st := inProcessTokenStore(t, clk, "node")
	tk := testTokens(t, 0)
	code, _ := st.NewCode()
	raw, _ := codeBytes(code)
	_, blinded, _ := NewTokenRequest(tk.Public(), st.node, Period(clk.Now()))
	body := append(bytes.Clone(raw), blinded...)
	r, first := st.Handle(Request{Verb: VerbIssue}, body, "s")
	if !r.OK || len(first) != 256 {
		t.Fatalf("issue: %+v", r)
	}
	// Any new signature would now be another key's.
	st.tokens = &Tokens{sk: testTokens(t, 1).sk, pk: tk.pk, id: tk.id}
	late := bytes.Clone(body)
	exp := binary.BigEndian.Uint32(late[tokenCodeLen-4:])
	binary.BigEndian.PutUint32(late[tokenCodeLen-4:], exp+1800)
	if r, _ := st.Handle(Request{Verb: VerbIssue}, late, "s"); r.OK {
		t.Fatal("a repeat with another expiry than the minted one was answered")
	}
	for i := 0; i < issueRepeats; i++ {
		r, again := st.Handle(Request{Verb: VerbIssue}, body, "s")
		if !r.OK || !bytes.Equal(again, first) {
			t.Fatalf("repeat %d: %v, same bytes %v", i, r.OK, bytes.Equal(again, first))
		}
	}
	if r, _ := st.Handle(Request{Verb: VerbIssue}, body, "s"); r.OK {
		t.Fatal("a repeat past the cap was answered")
	}
	if got := st.SpentIssue(); got != int64(256*(1+issueRepeats)) {
		t.Fatalf("issue charged %d bytes, want %d", got, 256*(1+issueRepeats))
	}
}

// TestKeyBudgetSharedByAddress (F2, and mutants m12, m13): each address
// key takes at most its share of the key budget, requests with none take
// half; a refund gives back the budget and the share; the day roll gives
// the budget back; and with the key budget empty, `issue` still answers a
// device that holds the key.
func TestKeyBudgetSharedByAddress(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	cfg.Token, cfg.Tokens = true, testTokens(t, 0)
	cfg.DailyBytes = 1000 * 260 * 128 // a key budget of 128 keys: 2 an address, 64 with none
	st, err := open(cfg, []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	e, now := st.eg, clk.Now()
	for i := 0; i < 2; i++ {
		if _, ok := e.key(now, "n:192.0.2.1/32", 260); !ok {
			t.Fatalf("key %d of an address", i)
		}
	}
	if _, ok := e.key(now, "n:192.0.2.1/32", 260); ok {
		t.Fatal("an address took more than its share")
	}
	// m13: what was not sent comes back, to the budget and to the share.
	c, ok := e.key(now, "n:192.0.2.2/32", 260)
	if !ok {
		t.Fatal("another address refused")
	}
	e.refund(c, 260)
	if st.SpentKey() != 2*260 {
		t.Fatalf("after a refund: %d spent", st.SpentKey())
	}
	for i := 0; i < 2; i++ {
		if _, ok := e.key(now, "n:192.0.2.2/32", 260); !ok {
			t.Fatal("a refunded share was not given back")
		}
	}
	for i := 0; i < 64; i++ {
		if _, ok := e.key(now, "", 260); !ok {
			t.Fatalf("no-address key %d", i)
		}
	}
	if _, ok := e.key(now, "", 260); ok {
		t.Fatal("requests with no address took more than half")
	}
	for i := 3; i < 100; i++ {
		e.key(now, fmt.Sprintf("n:192.0.2.%d/32", i), 260)
	}
	if st.SpentKey() != 128*260 {
		t.Fatalf("spent %d of a budget of %d", st.SpentKey(), 128*260)
	}
	if r, _ := st.Handle(Request{Verb: VerbTokenKey}, nil, "new"); r.OK {
		t.Fatal("a key past the budget")
	}
	// The key budget is empty: a device that holds the key buys its token.
	code, _ := st.NewCode()
	raw, _ := codeBytes(code)
	_, blinded, _ := NewTokenRequest(testTokens(t, 0).Public(), st.node, Period(clk.Now()))
	if r, sig := st.Handle(Request{Verb: VerbIssue}, append(raw, blinded...), "s"); !r.OK || len(sig) != 256 {
		t.Fatal("issue refused once the key budget was empty")
	}
	// m12: the next UTC day has the whole budget again.
	clk.Add(24 * time.Hour)
	if st.SpentKey() != 0 || st.SpentIssue() != 0 {
		t.Fatalf("the day rolled and %d key bytes, %d issue bytes are still spent", st.SpentKey(), st.SpentIssue())
	}
	if r, _ := st.Handle(Request{Verb: VerbTokenKey}, nil, "next day"); !r.OK {
		t.Fatal("the key budget did not come back with the day")
	}
}

// TestFloorNeverFallsAndFollowsKey (F4, and mutant m02): a clock two
// periods ahead raises the floor; stepped back, a GC does not lower it,
// and a token of the true period is refused. A new token key starts the
// floor again: the operator's way back.
func TestFloorNeverFallsAndFollowsKey(t *testing.T) {
	clk := newClock()
	dir := t.TempDir()
	cfg := testConfig(dir, clk)
	cfg.Token, cfg.Tokens = true, testTokens(t, 0)
	st, err := open(cfg, []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	p := Period(clk.Now())
	floor := func() int64 {
		var f int64
		if err := st.db.QueryRow(`SELECT period FROM tokenfloor WHERE k = 0`).Scan(&f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	ahead := 2 * TokenPeriod * time.Second
	clk.Add(ahead)
	if err := st.GC(); err != nil {
		t.Fatal(err)
	}
	if floor() != int64(p)+1 {
		t.Fatalf("floor %d, want %d", floor(), p+1)
	}
	clk.Add(-ahead)
	if err := st.GC(); err != nil {
		t.Fatal(err)
	}
	if floor() != int64(p)+1 {
		t.Fatalf("a GC after the step back lowered the floor to %d", floor())
	}
	if _, r := openWith(t, st, clk, localToken(t, testTokens(t, 0), st.node, p)); r.OK {
		t.Fatal("a token under the floor opened")
	}
	st.Close()
	// A new token.key: its tokens open at once, and its GC starts the
	// floor from the true clock.
	cfg.Tokens = testTokens(t, 1)
	st, err = open(cfg, []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, r := openWith(t, st, clk, localToken(t, testTokens(t, 1), st.node, p)); !r.OK {
		t.Fatalf("a new key's token under the old key's floor: %+v", r)
	}
	if err := st.GC(); err != nil {
		t.Fatal(err)
	}
	if floor() != int64(p)-1 {
		t.Fatalf("the new key's floor %d, want %d", floor(), p-1)
	}
}

// TestKeyShareByAddressOverWire (F2): the share is the address's the store
// sees the request from: three new identities from one address get two
// keys, and one from another address still gets its own.
func TestKeyShareByAddressOverWire(t *testing.T) {
	clk := newClock()
	cfg := tokenConfig(t, clk)
	cfg.DailyBytes = 1000 * 260 * 128 // 2 keys an address
	n := startNode(t, cfg)
	want := [16]byte(testTokens(t, 0).id[:16])
	one := []*Client{n.client(clk), n.client(clk), n.client(clk)}
	other := n.client(clk)
	by := map[peer.ID]string{other.H.ID(): "/ip4/198.51.100.4/tcp/4001"}
	for _, c := range one {
		by[c.H.ID()] = "/ip4/203.0.113.7/tcp/4001"
	}
	fromAddrs(t, by)
	got := 0
	for _, c := range one {
		if _, _, err := c.TokenKey(context.Background(), want); err == nil {
			got++
		}
	}
	if got != 2 {
		t.Fatalf("three identities from one address got %d keys, want its share of 2", got)
	}
	if _, _, err := other.TokenKey(ctx(t), want); err != nil {
		t.Fatalf("another address: %v", err)
	}
}

// TestHeldGCStillReorders (F3): a GC held for a clock move still writes
// the tables in key order: what it writes does not depend on the clock.
func TestHeldGCStillReorders(t *testing.T) {
	clk := newClock()
	dir := t.TempDir()
	cfg := testConfig(dir, clk)
	cfg.Token, cfg.Tokens = true, testTokens(t, 0)
	st, err := open(cfg, []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		if _, r := openWith(t, st, clk, localToken(t, testTokens(t, 0), st.node, Period(clk.Now()))); !r.OK {
			t.Fatalf("open %d: %+v", i, r)
		}
	}
	g := gcClock{last: clk.Now()}
	clk.Add(2 * clockJump)
	if err := st.gcTick(&g); err == nil || g.held != 1 {
		t.Fatalf("the GC was not held: %v", err)
	}
	// Read before Close, which reorders too (fix check 2b r2, R3).
	for until := time.Now().Add(5 * time.Second); !st.checkpoint(); {
		if time.Now().After(until) {
			t.Fatal("checkpoint")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := wantKeyOrder(t, filepath.Join(dir, "store.db"), "alloc", nil); got != 30 {
		t.Fatalf("%d rows", got)
	}
	st.Close()
}
