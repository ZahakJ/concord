package pagestore

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	mrand "math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Fix check 2b round 2: R1, R2, R3, I1, I2, I4 (the reviewer's tests,
// ported).

// objRow is one row of obj as it lies in the file.
type objRow struct {
	slot, name string
	rowid      uint64
	ovfl       uint32 // first overflow page, 0 if the row has none
}

// rawObjRows reads obj's own table b-tree (leaves 0x0d, interior 0x05)
// out of the main file: for each row, its slot, name, row id and the page
// its bytes begin on past the leaf (the reviewer's r2ObjRows).
func rawObjRows(t *testing.T, path string) []objRow {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	var root int
	if err := db.QueryRow(`SELECT rootpage FROM sqlite_master WHERE type = 'table' AND name = 'obj'`).Scan(&root); err != nil {
		t.Fatal(err)
	}
	db.Close()
	f, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	psz := int(binary.BigEndian.Uint16(f[16:18]))
	if psz == 1 {
		psz = 65536
	}
	u := psz - int(f[20])
	x := u - 35
	m := (u-12)*32/255 - 23
	var out []objRow
	var walk func(pg int)
	walk = func(pg int) {
		p := f[(pg-1)*psz : pg*psz]
		h := 0
		if pg == 1 {
			h = 100
		}
		n := int(binary.BigEndian.Uint16(p[h+3:]))
		switch p[h] {
		case 0x05:
			for i := 0; i < n; i++ {
				off := int(binary.BigEndian.Uint16(p[h+12+2*i:]))
				walk(int(binary.BigEndian.Uint32(p[off:])))
			}
			walk(int(binary.BigEndian.Uint32(p[h+8:])))
		case 0x0d:
			for i := 0; i < n; i++ {
				off := int(binary.BigEndian.Uint16(p[h+8+2*i:]))
				c := p[off:]
				pl, k := rawVarint(c)
				c = c[k:]
				rowid, k := rawVarint(c)
				c = c[k:]
				var ov uint32
				if int(pl) > x {
					kk := m + (int(pl)-m)%(u-4)
					local := m
					if kk <= x {
						local = kk
					}
					ov = binary.BigEndian.Uint32(c[local:])
				}
				hs, k := rawVarint(c)
				s0, k0 := rawVarint(c[k:])
				s1, _ := rawVarint(c[k+k0:])
				l0, l1 := int(s0-12)/2, int(s1-13)/2
				body := c[hs:]
				out = append(out, objRow{slot: string(body[:l0]), name: string(body[l0 : l0+l1]), rowid: rowid, ovfl: ov})
			}
		default:
			t.Fatalf("obj page %d: type %#x", pg, p[h])
		}
	}
	walk(root)
	return out
}

// inOrder is the share of pairs of rows, taken in the order of opening,
// whose first overflow pages lie in that order too. 0.5 is chance.
func inOrder(rows []objRow, rank map[string]int) (pairs int, share float64, exact bool) {
	sort.Slice(rows, func(i, j int) bool { return rank[rows[i].slot] < rank[rows[j].slot] })
	ok := 0
	exact = true
	for i := range rows {
		for j := i + 1; j < len(rows); j++ {
			if rows[i].ovfl == rows[j].ovfl {
				continue
			}
			pairs++
			if rows[i].ovfl < rows[j].ovfl {
				ok++
			} else {
				exact = false
			}
		}
	}
	if pairs == 0 {
		return 0, 0, false
	}
	return pairs, float64(ok) / float64(pairs), exact
}

type usePage struct {
	o    *owner
	ver  uint64 // A's counter
	hver uint64 // the head's version
	seq  uint64 // W's counter for named objects
}

// useSim is a store in use, in process: pages opened in a known order with
// a token, each given its slot and a 4 KiB head at once.
type useSim struct {
	t   *testing.T
	st  *Store
	clk *clock
	tk  *Tokens
	pgs []*usePage
}

func newUseSim(t *testing.T, dir string) *useSim {
	t.Helper()
	clk := newClock()
	cfg := testConfig(dir, clk)
	cfg.Token, cfg.Tokens = true, testTokens(t, 0)
	cfg.MaxDisk = 2048 * AllocBytes
	st, err := open(cfg, []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	return &useSim{t: t, st: st, clk: clk, tk: testTokens(t, 0)}
}

func (s *useSim) do(req Request, key ed25519.PrivateKey, body []byte) Response {
	s.t.Helper()
	req.Expiry = s.clk.Now().Add(5 * time.Minute).Unix()
	Sign(&req, s.st.node, key, body)
	r, _ := s.st.Handle(req, body, "s")
	return r
}

func (s *useSim) open() *usePage {
	s.t.Helper()
	p := &usePage{o: newOwner(s.t, s.st.node), ver: 2, hver: 1}
	cred := localToken(s.t, s.tk, s.st.node, Period(s.clk.Now()))
	if r := s.do(Request{Verb: VerbOpen, Kind: "token", Version: 1}, p.o.A, cred); !r.OK {
		s.t.Fatalf("open: %+v", r)
	}
	wpub := pub(p.o.W)
	sl := p.o.slot()
	req := Request{Verb: VerbSlot, Name: hex.EncodeToString(sl[:]), Version: 2, Expiry: s.clk.Now().Add(5 * time.Minute).Unix()}
	req.Claim = ed25519.Sign(p.o.W, ClaimMessage(s.st.node, wpub, pub(p.o.A), 2, req.Expiry))
	Sign(&req, s.st.node, p.o.A, wpub)
	if r, _ := s.st.Handle(req, wpub, "s"); !r.OK {
		s.t.Fatalf("slot: %+v", r)
	}
	if r := s.do(Request{Verb: VerbPut, Name: HeadName, Version: 1}, p.o.W, p.o.room(s.t, 1)); !r.OK {
		s.t.Fatalf("head: %+v", r)
	}
	s.pgs = append(s.pgs, p)
	return p
}

func (s *useSim) renew(p *usePage) {
	s.t.Helper()
	p.ver++
	if r := s.do(Request{Verb: VerbRenew, Version: p.ver}, p.o.A, nil); !r.OK {
		s.t.Fatalf("renew: %+v", r)
	}
}

func (s *useSim) head(p *usePage) Response {
	s.t.Helper()
	p.hver++
	return s.do(Request{Verb: VerbPut, Name: HeadName, Version: p.hver}, p.o.W, p.o.room(s.t, p.hver))
}

func (s *useSim) touch(p *usePage, b []byte) {
	s.t.Helper()
	sum := sha256.Sum256(b)
	p.seq = uint64(s.clk.Now().UnixMilli())
	if r := s.do(Request{Verb: VerbPut, Name: hex.EncodeToString(sum[:]), Version: p.seq}, p.o.W, b); !r.OK {
		s.t.Fatalf("touch: %+v", r)
	}
}

func (s *useSim) gc() {
	s.t.Helper()
	if err := s.st.GC(); err != nil {
		s.t.Fatal(err)
	}
}

// TestReputMovesRows (R1): pages opened one after another, each with a
// 4 KiB head and a picture of 16 KiB kept alive by the daily touch, used
// for 30 days: renews, a new head (same size) for one in three, a touch
// each, GC between. Written over in place, the first overflow page of each
// head and picture followed the order of opening, exactly (100 % of the
// pairs; the row id, the control, about 50 %). Written again on new pages,
// it is about chance.
func TestReputMovesRows(t *testing.T) {
	const k = 30
	dir := t.TempDir()
	s := newUseSim(t, dir)
	rank := map[string]int{}
	pin := map[*usePage][]byte{}
	use := func() {
		for _, i := range mrand.Perm(len(s.pgs)) {
			p := s.pgs[i]
			s.renew(p)
			if mrand.Intn(3) == 0 {
				if r := s.head(p); !r.OK {
					t.Fatalf("head again: %+v", r)
				}
			}
			s.touch(p, pin[p])
			s.clk.Add(time.Minute)
		}
		s.gc()
	}
	for i := 0; i < k; i++ {
		p := s.open()
		sl := p.o.slot()
		rank[string(sl[:])] = i
		pin[p] = blob(t, 16<<10)
		s.touch(p, pin[p])
		s.gc()
		s.clk.Add(12 * time.Hour)
		use()
	}
	for d := 0; d < 30; d++ {
		s.clk.Add(20 * time.Hour)
		use()
	}
	s.st.Close()
	var heads, pins []objRow
	for _, r := range rawObjRows(t, filepath.Join(dir, "store.db")) {
		if r.name == HeadName {
			heads = append(heads, r)
		} else {
			pins = append(pins, r)
		}
	}
	if len(heads) != k || len(pins) != k {
		t.Fatalf("%d heads and %d pictures read from the file, want %d each", len(heads), len(pins), k)
	}
	for what, rows := range map[string][]objRow{"heads": heads, "pictures": pins} {
		pairs, share, exact := inOrder(rows, rank)
		t.Logf("%s: the file offset follows the order of opening for %4.1f%% of %d pairs (exact order: %v)", what, 100*share, pairs, exact)
		if exact || share > 0.75 {
			t.Errorf("%s: where their bytes lie gives the order of opening (%4.1f%% of %d pairs)", what, 100*share, pairs)
		}
	}
}

// TestReputWhenFull (R1): the second copy needs room. A store at
// max_page_count writes a head put again over the old one in place, and
// still refuses what would grow it.
func TestReputWhenFull(t *testing.T) {
	dir := t.TempDir()
	s := newUseSim(t, dir)
	defer s.st.Close()
	var pgs []*usePage
	for i := 0; i < 3; i++ {
		pgs = append(pgs, s.open())
	}
	// One connection, so the limit holds for every statement.
	s.st.db.SetMaxOpenConns(1)
	var n int64
	if err := s.st.db.QueryRow(`PRAGMA page_count`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if _, err := s.st.db.Exec(fmt.Sprintf(`PRAGMA max_page_count = %d`, n)); err != nil {
		t.Fatal(err)
	}
	big := blob(t, 64<<10)
	sum := sha256.Sum256(big)
	if r := s.do(Request{Verb: VerbPut, Name: hex.EncodeToString(sum[:]), Version: 9}, pgs[0].o.W, big); r.OK {
		t.Fatal("a store at max_page_count took a new object")
	}
	for _, p := range pgs {
		if r := s.head(p); !r.OK {
			t.Fatalf("a head put again on a full store: %+v", r)
		}
	}
	var hver uint64
	sl := pgs[2].o.slot()
	if err := s.st.db.QueryRow(`SELECT hver FROM slot WHERE id = ?`, sl[:]).Scan(&hver); err != nil || hver != pgs[2].hver {
		t.Fatalf("head version %d (%v), want %d", hver, err, pgs[2].hver)
	}
	var c int
	s.st.db.QueryRow(`SELECT COUNT(*) FROM obj WHERE name LIKE '~%'`).Scan(&c)
	if c != 0 {
		t.Fatalf("%d rows left under the temporary name", c)
	}
}

// tempLinks are SQLite's temporary files this process holds open.
func tempLinks() []string {
	var out []string
	es, _ := os.ReadDir("/proc/self/fd")
	for _, e := range es {
		if l, err := os.Readlink("/proc/self/fd/" + e.Name()); err == nil && strings.Contains(l, "etilqs_") {
			out = append(out, l)
		}
	}
	return out
}

// TestReorderTempInsideDir (R2): the GC's REINDEX of obj on a store of
// 2,000 objects passes the sorter's memory and writes temporary files.
// They are in --dir (Dir/tmp), not in TMPDIR or /var/tmp.
func TestReorderTempInsideDir(t *testing.T) {
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("no /proc")
	}
	outside := t.TempDir()
	t.Setenv("SQLITE_TMPDIR", outside)
	t.Setenv("TMPDIR", outside)
	clk := newClock()
	dir := t.TempDir()
	st, err := open(testConfig(dir, clk), []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tx, err := st.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	slot := make([]byte, 32)
	h := make([]byte, 32)
	for i := 0; i < 2000; i++ {
		if i%30 == 0 {
			rand.Read(slot)
		}
		rand.Read(h)
		if _, err := tx.Exec(`INSERT INTO obj (rowid, slot, name, hash, size, put, data) VALUES (?, ?, ?, ?, 8, ?, x'0102030405060708')`,
			randomRowid(), slot, hex.EncodeToString(h), h, clk.Now().Unix()); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var seen, bad atomic.Value
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			for _, l := range tempLinks() {
				seen.Store(l)
				if !strings.HasPrefix(l, filepath.Join(dir, "tmp")+"/") {
					bad.Store(l)
				}
			}
		}
	}()
	st.mu.Lock()
	err = st.reorder()
	st.mu.Unlock()
	close(stop)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	if l, _ := bad.Load().(string); l != "" {
		t.Fatalf("the reorder wrote a temporary file outside --dir: %s", l)
	}
	l, _ := seen.Load().(string)
	if l == "" {
		t.Fatal("no temporary file seen: the test shows nothing")
	}
	t.Logf("temporary file seen: %s", l)
}

// TestReorderOnlyAfterWrites (R3): the GC, held or not, reorders only
// when something was written since the last reorder; Close reorders what
// its process wrote since, so an operator's command leaves no window and
// a stopped store none either (I5).
func TestReorderOnlyAfterWrites(t *testing.T) {
	dir := t.TempDir()
	s := newUseSim(t, dir)
	p := s.open()
	n := s.st.reorders.Load()
	s.gc()
	if got := s.st.reorders.Load() - n; got != 1 {
		t.Fatalf("a GC after writes: %d reorders, want 1", got)
	}
	s.gc()
	g := gcClock{last: s.clk.Now()}
	s.clk.Add(2 * clockJump)
	if err := s.st.gcTick(&g); err == nil || g.held != 1 {
		t.Fatalf("the GC was not held: %v", err)
	}
	if got := s.st.reorders.Load() - n; got != 1 {
		t.Fatalf("a GC and a held GC with nothing written: %d reorders in all, want 1", got)
	}
	s.renew(p)
	if err := s.st.gcTick(&g); err == nil || g.held != 2 {
		t.Fatalf("the GC was not held: %v", err)
	}
	if got := s.st.reorders.Load() - n; got != 2 {
		t.Fatalf("a held GC after a renew: %d reorders in all, want 2", got)
	}

	// An operator's command from a second process: its Close reorders.
	op, err := open(testConfig(dir, s.clk), []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if _, err := op.NewCode(); err != nil {
			t.Fatal(err)
		}
	}
	for until := time.Now().Add(5 * time.Second); !op.checkpoint(); {
		if time.Now().After(until) {
			t.Fatal("checkpoint")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pg := rawPages(t, filepath.Join(dir, "store.db"), "code"); len(pg) != 1 || len(pg[0]) != 20 {
		t.Fatalf("code: %d pages", len(pg))
	}
	if err := op.Close(); err != nil {
		t.Fatal(err)
	}
	if op.reorders.Load() != 1 {
		t.Fatalf("the command's Close: %d reorders, want 1", op.reorders.Load())
	}
	wantKeyOrder(t, filepath.Join(dir, "store.db"), "code", nil)

	// A store that only read reorders nothing at Close.
	ro, err := open(testConfig(dir, s.clk), []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	if err := ro.Close(); err != nil || ro.reorders.Load() != 0 {
		t.Fatalf("a Close with nothing written: %d reorders (%v)", ro.reorders.Load(), err)
	}

	// The node's last window: pages opened after the last GC are put in
	// key order by Close.
	var opened []string
	for i := 0; i < 20; i++ {
		opened = append(opened, string(idOf(pub(s.open().o.A))))
	}
	s.st.Close()
	if sort.StringsAreSorted(opened) {
		t.Fatal("the ids came in key order: the test shows nothing")
	}
	wantKeyOrder(t, filepath.Join(dir, "store.db"), "alloc", nil)
}

// TestFloorKeyABA (I1): token key A, a clock two periods ahead past the
// hold (the spent rows of the true period go, the floor rises), the clock
// put right, a new key B as SOCIAL.md says, then key A put back: the token
// spent under A at the start does not open a second page. Key B, new, was
// the way back and opened.
func TestFloorKeyABA(t *testing.T) {
	clk := newClock()
	dir := t.TempDir()
	cfg := testConfig(dir, clk)
	cfg.Token, cfg.Tokens = true, testTokens(t, 0)
	st, err := open(cfg, []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	p := Period(clk.Now())
	tok := localToken(t, testTokens(t, 0), st.node, p)
	if _, r := openWith(t, st, clk, tok); !r.OK {
		t.Fatal("first spend")
	}
	ahead := 2 * TokenPeriod * time.Second
	clk.Add(ahead)
	if err := st.GC(); err != nil {
		t.Fatal(err)
	}
	clk.Add(-ahead)
	if err := st.GC(); err != nil {
		t.Fatal(err)
	}
	if _, r := openWith(t, st, clk, tok); r.OK {
		t.Fatal("under key A's floor the spent token opened")
	}
	st.Close()
	cfg.Tokens = testTokens(t, 1)
	st, err = open(cfg, []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.GC(); err != nil {
		t.Fatal(err)
	}
	if _, r := openWith(t, st, clk, localToken(t, testTokens(t, 1), st.node, p)); !r.OK {
		t.Fatal("a new key B did not open: the way back is shut")
	}
	if err := st.GC(); err != nil {
		t.Fatal(err)
	}
	st.Close()
	cfg.Tokens = testTokens(t, 0)
	st, err = open(cfg, []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, r := openWith(t, st, clk, tok); r.OK {
		t.Fatal("key A, then B, then A: the token spent under A at the start opened a second page")
	}
}

// TestKeyShareSmallCap (I2): at a small CONCORD_STORE_DAILY_GB one direct
// address still gets a key a day; the budget as a whole still holds.
func TestKeyShareSmallCap(t *testing.T) {
	clk := newClock()
	const keyLen = 260
	for _, gb := range []float64{0.016, 0.01, 0.001} {
		e := newEgress(int64(gb * 1e9))
		direct := 0
		for {
			if _, ok := e.key(clk.Now(), "n:203.0.113.7/32", keyLen); !ok {
				break
			}
			direct++
		}
		budget := int64(gb*1e9) / 1000
		want := 1
		if budget < keyLen {
			want = 0
		}
		if direct != want {
			t.Errorf("CONCORD_STORE_DAILY_GB=%v: one direct address got %d keys a day, want %d", gb, direct, want)
		}
	}
}

// TestKeyOrderManyPages (I4): tables and indexes of several pages, written
// in an order of random keys and reordered, pass wantKeyOrder, which judges
// them by pairs (SQLite's rebalance leaves some pages not strictly in key
// order).
func TestKeyOrderManyPages(t *testing.T) {
	clk := newClock()
	dir := t.TempDir()
	st, err := open(testConfig(dir, clk), []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	var allocs, slots []string
	for i := 0; i < 1500; i++ {
		id := make([]byte, 16)
		p := make([]byte, 32)
		rand.Read(id)
		rand.Read(p)
		if _, err := st.db.Exec(`INSERT INTO alloc (id, pub, seq, touched) VALUES (?, ?, 1, ?)`, id, p, clk.Now().Unix()); err != nil {
			t.Fatal(err)
		}
		if _, err := st.db.Exec(`INSERT INTO slot (id, alloc, pub) VALUES (?, ?, ?)`, p[:16], id, p); err != nil {
			t.Fatal(err)
		}
		allocs = append(allocs, string(id))
		slots = append(slots, string(p[:16]))
	}
	st.mu.Lock()
	err = st.reorder()
	st.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	path := filepath.Join(dir, "store.db")
	for tbl, w := range map[string][]string{"alloc": allocs, "slot": slots, "slot_alloc": allocs} {
		if len(rawPages(t, path, tbl)) < 2 {
			t.Fatalf("%s: one page; the test shows nothing", tbl)
		}
		if got := wantKeyOrder(t, path, tbl, w); got != 1500 {
			t.Errorf("%s: %d rows", tbl, got)
		}
		wantKeyOrder(t, path, tbl, nil)
	}
}

// TestFloorRaisedForEveryKey (I1): the GC drops spent rows of every key,
// so it raises every key's floor. Key A spends a token and is replaced by
// key B with no GC between; under B a clock two periods ahead drops A's
// spent row; put right, then key A put back: A's token does not open
// again.
func TestFloorRaisedForEveryKey(t *testing.T) {
	clk := newClock()
	dir := t.TempDir()
	cfg := testConfig(dir, clk)
	cfg.Token, cfg.Tokens = true, testTokens(t, 0)
	st, err := open(cfg, []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	p := Period(clk.Now())
	tok := localToken(t, testTokens(t, 0), st.node, p)
	if _, r := openWith(t, st, clk, tok); !r.OK {
		t.Fatal("first spend")
	}
	st.Close()
	cfg.Tokens = testTokens(t, 1)
	st, err = open(cfg, []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	ahead := 2 * TokenPeriod * time.Second
	clk.Add(ahead)
	if err := st.GC(); err != nil {
		t.Fatal(err)
	}
	clk.Add(-ahead)
	st.Close()
	cfg.Tokens = testTokens(t, 0)
	st, err = open(cfg, []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, r := openWith(t, st, clk, tok); r.OK {
		t.Fatal("A's spent row dropped under key B, and A's token opened again")
	}
}
