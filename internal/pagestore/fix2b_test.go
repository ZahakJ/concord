package pagestore

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Tests of the 2b fix round (REVIEW-2b-fable.md). The first three are the
// reviewer's proofs of F2, F3 and F4, turned round: each passed on 0607af57
// and showed the finding, and each fails there now.

func inProcessTokenStore(t *testing.T, clk *clock, node string) *Store {
	t.Helper()
	cfg := testConfig(t.TempDir(), clk)
	cfg.Token, cfg.Tokens = true, testTokens(t, 0)
	st, err := open(cfg, []byte(node))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// openWith opens an allocation in process under a new A with cred.
func openWith(t *testing.T, st *Store, clk *clock, cred []byte) (ed25519.PrivateKey, Response) {
	t.Helper()
	_, a, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	req := Request{Verb: VerbOpen, Kind: "token", Version: 1, Expiry: clk.Now().Add(5 * time.Minute).Unix()}
	Sign(&req, st.node, a, cred)
	resp, _ := st.Handle(req, cred, "s")
	return a, resp
}

// TestClockStepNoDoubleSpend (F4; the reviewer's
// TestReviewClockStepDoubleSpend): a clock six minutes fast runs across a
// period boundary, the GC runs (the move is under clockJump, so it is not
// held), and the clock is stepped back. The spent set of the period is
// still there, and the token is refused.
func TestClockStepNoDoubleSpend(t *testing.T) {
	clk := newClock()
	st := inProcessTokenStore(t, clk, "node")
	p := Period(clk.Now())
	end := time.Unix(int64(p+1)*TokenPeriod, 0)
	clk.Add(end.Sub(clk.Now()) - 5*time.Minute)
	g := gcClock{}
	if err := st.gcTick(&g); err != nil {
		t.Fatal(err)
	}
	tok := localToken(t, testTokens(t, 0), st.node, p)
	if _, r := openWith(t, st, clk, tok); !r.OK {
		t.Fatalf("first open: %+v", r)
	}
	if _, r := openWith(t, st, clk, tok); r.OK {
		t.Fatal("double spend with no clock move")
	}
	clk.Add(6 * time.Minute)
	if err := st.gcTick(&g); err != nil {
		t.Fatalf("the GC was held: %v", err)
	}
	if spentRows(t, st) != 1 {
		t.Fatal("the GC dropped the spent set of the period that just ended")
	}
	clk.Add(-6 * time.Minute)
	if _, r := openWith(t, st, clk, tok); r.OK {
		t.Fatal("the spent token opened a second allocation after a six-minute clock step")
	}
}

// TestTokenKeyFloodStarvesNobody (F2; the reviewer's
// TestReviewTokenKeyDrainsHeads): one identity loops `tokenkey` on eight
// streams. It gets one a minute; a new device's `tokenkey` and a reader's
// `heads` are still answered.
func TestTokenKeyFloodStarvesNobody(t *testing.T) {
	clk := newClock()
	cfg := tokenConfig(t, clk)
	cfg.DailyBytes = 26_000_400 // heads tenth: one 40-byte table and 10,000 keys
	n := startNode(t, cfg)
	stranger, reader := n.client(clk), n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	if err := reader.Open(ctx(t), o.A, "token", localToken(t, testTokens(t, 0), []byte(n.h.ID()), Period(clk.Now())), 1); err != nil {
		t.Fatal(err)
	}
	if err := reader.AddSlot(ctx(t), o.A, o.W, 2); err != nil {
		t.Fatal(err)
	}
	if err := reader.PutHead(ctx(t), o.W, o.room(t, 1), 1); err != nil {
		t.Fatal(err)
	}
	if es, err := reader.Heads(ctx(t), "all", 1<<20); err != nil || len(es) != 1 {
		t.Fatalf("heads before: %v %d", err, len(es))
	}
	want := [16]byte(testTokens(t, 0).id[:16])
	began := time.Now()
	var wg sync.WaitGroup
	var got, refused atomic.Int64
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Since(began) < 3*time.Second && got.Load() < 10_000 {
				if _, _, err := stranger.TokenKey(context.Background(), want); err != nil {
					refused.Add(1)
					continue
				}
				got.Add(1)
			}
		}()
	}
	wg.Wait()
	t.Logf("one identity: %d keys, %d refused", got.Load(), refused.Load())
	if got.Load() != 1 {
		t.Fatalf("one identity fetched the key %d times within a minute", got.Load())
	}
	if _, _, err := n.client(clk).TokenKey(ctx(t), want); err != nil {
		t.Fatalf("a new device's tokenkey: %v", err)
	}
	clk.Add(2 * time.Minute)
	if _, err := reader.Heads(ctx(t), "all", 1<<20); err != nil {
		t.Fatalf("a reader's heads: %v", err)
	}
	if h, _, _ := n.st.Spent(""); h != 2*headEntrySz {
		t.Fatalf("the heads tenth paid %d bytes, want two tables", h)
	}
}

// TestTokenKeyOwnBudget (F2): `tokenkey` is one a minute per session and
// paid from its own thousandth of the cap, of which requests with no
// address key (in process, loopback, relayed) take half. Many identities
// empty that, and `heads` is untouched; a refused key spends nothing.
func TestTokenKeyOwnBudget(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	cfg.Token, cfg.Tokens = true, testTokens(t, 0)
	cfg.DailyBytes = 1000 * 6 * 260 // a key budget of six keys; three for requests with no address
	st, err := open(cfg, []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	key := func(session string) bool {
		r, out := st.Handle(Request{Verb: VerbTokenKey}, nil, session)
		return r.OK && len(out) == 260 && r.Time == clk.Now().Unix()
	}
	if !key("a") || key("a") {
		t.Fatal("one session: not one a minute")
	}
	if st.SpentKey() != 260 {
		t.Fatalf("a key cost %d bytes of its budget", st.SpentKey())
	}
	clk.Add(time.Minute)
	if !key("a") || !key("b") {
		t.Fatal("a session's next minute, or another session, refused")
	}
	if key("c") {
		t.Fatal("a fourth key past a budget of three")
	}
	if st.SpentKey() != 3*260 {
		t.Fatalf("spent %d", st.SpentKey())
	}
	if h, _, _ := st.Spent(""); h != 0 {
		t.Fatalf("tokenkey paid %d bytes from the heads tenth", h)
	}
	r, _ := st.Handle(Request{Verb: VerbHeads, Since: "all", Max: 1 << 20}, nil, "c")
	if !r.OK {
		t.Fatal("heads refused once the key budget was spent")
	}
}

// TestNoOrderOnDisk (F3; the reviewer's TestReviewAllocOrderOnDisk): five
// allocations opened in order and renewed in reverse leave nothing on the
// disk to read the order of opening from: alloc and slot have no row id,
// and obj's are random.
func TestNoOrderOnDisk(t *testing.T) {
	clk := newClock()
	st := inProcessTokenStore(t, clk, "node")
	var keys []ed25519.PrivateKey
	for i := 0; i < 5; i++ {
		a, r := openWith(t, st, clk, localToken(t, testTokens(t, 0), st.node, Period(clk.Now())))
		if !r.OK {
			t.Fatalf("open %d: %+v", i, r)
		}
		keys = append(keys, a)
		clk.Add(3 * 24 * time.Hour)
	}
	for i := len(keys) - 1; i >= 0; i-- {
		req := Request{Verb: VerbRenew, Version: 2, Expiry: clk.Now().Add(5 * time.Minute).Unix()}
		Sign(&req, st.node, keys[i], nil)
		if r, _ := st.Handle(req, nil, "s"); !r.OK {
			t.Fatalf("renew %d: %+v", i, r)
		}
		clk.Add(time.Minute)
	}
	if rows, err := st.db.Query(`SELECT id FROM alloc ORDER BY rowid`); err == nil {
		rows.Close()
		t.Fatal("SELECT id FROM alloc ORDER BY rowid: the disk keeps the order of opening")
	}
	for _, tbl := range []string{"alloc", "slot", "spent", "code", "removed", "blocked"} {
		if rows, err := st.db.Query(`SELECT rowid FROM ` + tbl); err == nil {
			rows.Close()
			t.Errorf("%s keeps a row id", tbl)
		}
	}
}

// TestObjRowidsRandom (F3): obj's row ids are not a counter: twenty puts
// in a row get row ids in no order, none below 2^32.
func TestObjRowidsRandom(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	for i := 0; i < 20; i++ {
		if err := c.Put(ctx(t), o.W, blob(t, 100), uint64(10+i)); err != nil {
			t.Fatal(err)
		}
		clk.Add(time.Second)
	}
	rows, err := n.st.db.Query(`SELECT rowid FROM obj ORDER BY put, rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		if id < 1<<32 {
			t.Fatalf("a row id of %d", id)
		}
		ids = append(ids, id)
	}
	rising := true
	for i := 1; i < len(ids); i++ {
		rising = rising && ids[i] > ids[i-1]
	}
	if len(ids) < 20 || rising {
		t.Fatalf("%d row ids, rising %v", len(ids), rising)
	}
}

// schema2a is the schema of slice 2a, as 29eb39b3 made it.
const schema2a = `
CREATE TABLE IF NOT EXISTS alloc (
	id BLOB PRIMARY KEY, pub BLOB NOT NULL, seq INTEGER NOT NULL, touched INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS slot (
	id BLOB PRIMARY KEY, alloc BLOB NOT NULL, pub BLOB NOT NULL,
	seq INTEGER NOT NULL DEFAULT 0, dropped INTEGER NOT NULL DEFAULT 0, -- unix second of the drop; 0 is live
	hver INTEGER NOT NULL DEFAULT 0, hepoch INTEGER NOT NULL DEFAULT 0,
	hchanged INTEGER NOT NULL DEFAULT 0, hhash BLOB);
CREATE INDEX IF NOT EXISTS slot_alloc ON slot(alloc);
CREATE TABLE IF NOT EXISTS obj (
	slot BLOB NOT NULL, name TEXT NOT NULL, hash BLOB NOT NULL, size INTEGER NOT NULL,
	put INTEGER NOT NULL, data BLOB NOT NULL, PRIMARY KEY (slot, name));
CREATE INDEX IF NOT EXISTS obj_hash ON obj(hash);
CREATE TABLE IF NOT EXISTS removed (id BLOB PRIMARY KEY);
CREATE TABLE IF NOT EXISTS blocked (hash BLOB PRIMARY KEY);
CREATE TABLE IF NOT EXISTS code (hash BLOB PRIMARY KEY, expires INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS egress (
	k INTEGER PRIMARY KEY CHECK (k = 0), day INTEGER NOT NULL,
	heads INTEGER NOT NULL, shared INTEGER NOT NULL, floors INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS gc (k INTEGER PRIMARY KEY CHECK (k = 0), last INTEGER NOT NULL);
`

// TestTokenKeyFileWhole (F7): token.key is written as node.key is: a start
// that dies before the key is in place leaves no token.key and no
// temporary file, and the next start makes one. A file of two keys is
// refused: a store has exactly one (F1).
func TestTokenKeyFileWhole(t *testing.T) {
	dir := t.TempDir()
	crash := errors.New("crash")
	tokenKeyLink = func(string, string) error { return crash }
	_, err := LoadTokens(dir)
	tokenKeyLink = os.Link
	if !errors.Is(err, crash) {
		t.Fatalf("LoadTokens with the link failing: %v", err)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 0 {
		t.Fatalf("left behind: %v", ents)
	}
	tk, err := LoadTokens(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, tokenKeyFile))
	if err != nil {
		t.Fatal(err)
	}
	if again, err := LoadTokens(dir); err != nil || again.ID() != tk.ID() {
		t.Fatalf("reload: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, tokenKeyFile), append(bytes.Clone(b), b...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTokens(dir); err == nil {
		t.Fatal("a file of two keys was taken")
	}
}

// TestTokenBoundToNode (F8): two nodes with one token key each take only a
// token made for them.
func TestTokenBoundToNode(t *testing.T) {
	clk := newClock()
	sa, sb := inProcessTokenStore(t, clk, "node a"), inProcessTokenStore(t, clk, "node b")
	tok := localToken(t, testTokens(t, 0), sa.node, Period(clk.Now()))
	if _, r := openWith(t, sb, clk, tok); r.OK {
		t.Fatal("node b took node a's token")
	}
	if _, r := openWith(t, sa, clk, tok); !r.OK {
		t.Fatalf("node a: %+v", r)
	}
	if _, r := openWith(t, sb, clk, localToken(t, testTokens(t, 0), sb.node, Period(clk.Now()))); !r.OK {
		t.Fatalf("node b's own: %+v", r)
	}
}

// TestCodeNamesKey (F1, F9): with the token on a code is CS2: it names the
// first 16 bytes of the token key's id and carries its expiry. A device
// that asks with it takes no other key, and a code with no key named is
// refused before anything is sent. With the token off a code is CS1.
func TestCodeNamesKey(t *testing.T) {
	clk := newClock()
	n := startNode(t, tokenConfig(t, clk))
	code, err := n.st.NewCode()
	if err != nil || !strings.HasPrefix(code, "CS2-") {
		t.Fatalf("code %q %v", code, err)
	}
	want, ok := CodeKeyID(code)
	if !ok || !bytes.Equal(want[:], testTokens(t, 0).id[:16]) {
		t.Fatal("the code does not name the key")
	}
	if exp, ok := CodeExpiry(code); !ok || exp != clk.Now().Unix()+codeLifetime {
		t.Fatalf("the code's expiry %d", exp)
	}
	c := n.client(clk)
	if pk, _, err := c.TokenKey(ctx(t), want); err != nil || !pk.Equal(testTokens(t, 0).Public()) {
		t.Fatalf("the named key: %v", err)
	}
	other := [16]byte(testTokens(t, 1).id[:16])
	if _, _, err := n.client(clk).TokenKey(ctx(t), other); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("another key: %v", err)
	}
	if _, _, err := n.client(clk).TokenKey(ctx(t), [16]byte{}); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("no key named: %v", err)
	}
	// A CS1 code names no key, and does not buy a token.
	off := startNode(t, testConfig(t.TempDir(), clk))
	cs1, _ := off.st.NewCode()
	if _, ok := CodeKeyID(cs1); ok || !strings.HasPrefix(cs1, "CS1-") {
		t.Fatalf("a CS1 code: %s", cs1)
	}
	if _, err := c.Issue(ctx(t), cs1, make([]byte, 256)); err != ErrRefused {
		t.Fatalf("issue with a CS1 code: %v", err)
	}
	// A CS2 code still opens a store whose token is off, as a code.
	if _, ok := decodeCode(code); !ok {
		t.Fatal("a CS2 code has no secret")
	}
}
