package pagestore

import (
	"bytes"
	"crypto/ed25519"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	mrand "math/rand"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/pages"
)

// TestSeizedStoreHoldsOnlyListed: after a store has opened, written, served
// and been told to remove and block, its directory holds the tables and
// columns listed in schema, none keeping an order of writing, (SOCIAL.md §6.4 and HANDIN-2a) and nothing of a
// user: no session's key or peer id, no address, no admission code, no
// owner secret, ring secret or signing key, no plaintext, and nothing the
// operator removed. The disk is read while the store runs (a seizure is not
// a clean stop) and again after it stops.
func TestSeizedStoreHoldsOnlyListed(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	n := startNode(t, cfg)
	writer := n.client(clk)
	reader := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	code, err := n.st.NewCode()
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Open(ctx(t), o.A, "code", []byte(code), 1); err != nil {
		t.Fatal(err)
	}
	if err := writer.AddSlot(ctx(t), o.A, o.W, 2); err != nil {
		t.Fatal(err)
	}
	if err := writer.PutHead(ctx(t), o.W, o.room(t, 1), 1); err != nil {
		t.Fatal(err)
	}
	pic, _, err := pages.SealPicture(bytes.Repeat([]byte("a picture "), 1000), "jpeg", 10, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Put(ctx(t), o.W, pic, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Get(ctx(t), o.slot(), HeadName, 1<<20); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Heads(ctx(t), "all", 1<<20); err != nil {
		t.Fatal(err)
	}
	gone := newOwner(t, []byte(n.h.ID()))
	setup(t, n, writer, gone)
	goneObj := blob(t, 64<<10)
	if err := writer.Put(ctx(t), gone.W, goneObj, 10); err != nil {
		t.Fatal(err)
	}
	if err := n.st.Remove(idHex(gone)); err != nil {
		t.Fatal(err)
	}
	if err := n.st.Block(ObjectName(blob(t, 10))); err != nil {
		t.Fatal(err)
	}
	unspent, _ := n.st.NewCode()

	// The tables and their columns are exactly the listed ones.
	want := map[string][]string{
		"alloc":      {"id", "pub", "seq", "touched"},
		"slot":       {"id", "alloc", "pub", "seq", "dropped", "hver", "hepoch", "hchanged", "hhash"},
		"obj":        {"slot", "name", "hash", "size", "put", "data"},
		"removed":    {"id"},
		"blocked":    {"hash"},
		"code":       {"hash", "expires"},
		"egress":     {"k", "day", "heads", "shared", "floors", "own"},
		"gc":         {"k", "last"},
		"spent":      {"hash", "period"},
		"tokenfloor": {"k", "period", "key"},
		"keyfloor":   {"key", "period"},
		"ownuse":     {"alloc", "day", "used"},
	}
	rows, err := n.st.db.Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var s string
		rows.Scan(&s)
		tables = append(tables, s)
	}
	rows.Close()
	if len(tables) != len(want) {
		t.Fatalf("tables %v", tables)
	}
	for _, tbl := range tables {
		cols, ok := want[tbl]
		if !ok {
			t.Fatalf("unlisted table %s", tbl)
		}
		r, err := n.st.db.Query(`SELECT name FROM pragma_table_info(?)`, tbl)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for r.Next() {
			var s string
			r.Scan(&s)
			got = append(got, s)
		}
		r.Close()
		if !slices.Equal(got, cols) {
			t.Fatalf("%s columns %v, want %v", tbl, got, cols)
		}
	}

	// No table keeps the order its rows were written in (review 2b F3):
	// every table has no row id, but the singletons, whose row id is 0,
	// and obj, whose row ids are drawn at random.
	for _, tbl := range tables {
		r, err := n.st.db.Query(`SELECT rowid FROM ` + tbl)
		if err != nil {
			continue
		}
		var ids []int64
		for r.Next() {
			var id int64
			r.Scan(&id)
			ids = append(ids, id)
		}
		r.Close()
		for _, id := range ids {
			switch tbl {
			case "egress", "gc", "tokenfloor":
				if id != 0 {
					t.Errorf("%s has the row id %d", tbl, id)
				}
			case "obj":
				if id < 1<<32 {
					t.Errorf("obj has the row id %d, a counter's", id)
				}
			default:
				t.Errorf("%s keeps a row id", tbl)
			}
		}
		if tbl == "obj" && len(ids) == 0 {
			t.Errorf("obj has %d rows; the check needs some", len(ids))
		}
	}

	// Every column but the sealed objects' bytes, as one buffer: no address
	// may be in any of them, in text or in binary.
	var cells []byte
	for tbl, cols := range want {
		for _, col := range cols {
			if tbl == "obj" && col == "data" {
				continue
			}
			r, err := n.st.db.Query(`SELECT CAST(` + col + ` AS BLOB) FROM ` + tbl)
			if err != nil {
				t.Fatal(err)
			}
			for r.Next() {
				var b []byte
				r.Scan(&b)
				cells = append(cells, b...)
			}
			r.Close()
		}
	}
	port := n.h.Addrs()[0]
	for what, b := range map[string][]byte{
		"an address":         []byte("127.0.0.1"),
		"an address, binary": {127, 0, 0, 1},
		"a port":             []byte(port.String()),
	} {
		if bytes.Contains(cells, b) {
			t.Errorf("a seized store's rows hold %s", what)
		}
	}
	fi, err := os.Stat(filepath.Join(cfg.Dir, "node.key"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("node.key is %v", fi.Mode())
	}

	settle(t, n.st)
	running := diskOf(t, cfg.Dir)
	n.stop()
	stopped := diskOf(t, cfg.Dir)
	for _, disk := range [][]byte{running, stopped} {
		checkSeized(t, disk, o, writer, reader, code, unspent, goneObj)
	}
}

func checkSeized(t *testing.T, disk []byte, o *owner, writer, reader *Client, code, unspent string, goneObj []byte) {
	t.Helper()
	secret := func(c string) []byte {
		b, ok := decodeCode(c)
		if !ok {
			t.Fatal("bad code")
		}
		return b
	}
	S := pages.RingSecret(o.O, pages.RingPage, o.epoch, o.T.Hash())
	never := map[string][]byte{
		"the writer's peer id":       []byte(writer.H.ID()),
		"the reader's peer id":       []byte(reader.H.ID()),
		"the writer's peer id, text": []byte(writer.H.ID().String()),
		"the reader's peer id, text": []byte(reader.H.ID().String()),
		"an address":                 []byte("127.0.0.1"),
		"an address, binary":         {127, 0, 0, 1},
		"the spent code":             []byte(code[4:12]),
		"the unspent code":           []byte(unspent[4:12]),
		"the spent code, whole":      []byte(code),
		"the spent code's secret":    secret(code),
		"the unspent code's secret":  secret(unspent),
		"O":                          o.O[:],
		"S":                          S[:],
		"A's seed":                   o.A.Seed(),
		"W's seed":                   o.W.Seed(),
		"the post's text":            []byte("hello"),
		"the picture":                []byte("a picture a picture"),
	}
	for what, b := range never {
		// The binary address is checked in the rows (above): four bytes
		// turn up by chance in sealed objects.
		if what != "an address, binary" && bytes.Contains(disk, b) {
			t.Errorf("a seized store holds %s", what)
		}
	}
	if onDisk(disk, goneObj) {
		t.Error("a seized store holds an object the operator removed")
	}
	// The sessions' public keys too.
	for _, c := range []*Client{writer, reader} {
		pk, err := c.H.Peerstore().PubKey(c.H.ID()).Raw()
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(disk, pk) {
			t.Errorf("a seized store holds a session's public key")
		}
	}
}

func idHex(o *owner) string { return hex.EncodeToString(idOf(pub(o.A))) }

// rawVarint is SQLite's 1-to-9-byte varint.
func rawVarint(b []byte) (uint64, int) {
	var v uint64
	for i := 0; i < 9 && i < len(b); i++ {
		if i == 8 {
			return v<<8 | uint64(b[i]), 9
		}
		v = v<<7 | uint64(b[i]&0x7f)
		if b[i]&0x80 == 0 {
			return v, i + 1
		}
	}
	return v, len(b)
}

// rawPages reads a WITHOUT ROWID table's b-tree out of the main file at
// path (the reviewer's fcPhysical, fix check 2b): for each of its pages,
// the first column of each row (a blob) in the order the cells lie in the
// page, from the end of the page down, which is the order SQLite wrote
// them in. No SQL can see this order; a forensic reader of the file can.
// The store must be closed or checkpointed first.
func rawPages(t *testing.T, path, table string) [][]string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	var root int
	if err := db.QueryRow(`SELECT rootpage FROM sqlite_master WHERE name = ?`, table).Scan(&root); err != nil {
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
	var out [][]string
	var walk func(pg int)
	walk = func(pg int) {
		p := f[(pg-1)*psz : pg*psz]
		h := 0
		if pg == 1 {
			h = 100
		}
		typ := p[h] // 0x0a index leaf, 0x02 index interior
		n := int(binary.BigEndian.Uint16(p[h+3:]))
		hdr := 8
		if typ == 0x02 {
			hdr = 12
		} else if typ != 0x0a {
			t.Fatalf("page %d of %s: type %#x, not an index b-tree page", pg, table, typ)
		}
		type cell struct {
			off int
			id  string
		}
		var cells []cell
		var kids []int
		for i := 0; i < n; i++ {
			off := int(binary.BigEndian.Uint16(p[h+hdr+2*i:]))
			c := p[off:]
			if typ == 0x02 {
				kids = append(kids, int(binary.BigEndian.Uint32(c)))
				c = c[4:]
			}
			_, k := rawVarint(c) // payload length
			c = c[k:]
			hs, k := rawVarint(c) // record header length
			st, _ := rawVarint(c[k:])
			if st < 12 || st%2 != 0 {
				t.Fatalf("first column is not a blob (serial type %d)", st)
			}
			l := int(st-12) / 2
			cells = append(cells, cell{off, string(c[hs : int(hs)+l])})
		}
		if typ == 0x02 {
			kids = append(kids, int(binary.BigEndian.Uint32(p[h+8:])))
		}
		sort.Slice(cells, func(i, j int) bool { return cells[i].off > cells[j].off })
		var ids []string
		for _, c := range cells {
			ids = append(ids, c.id)
		}
		out = append(out, ids)
		for _, k := range kids {
			walk(k)
		}
	}
	walk(root)
	return out
}

// wantKeyOrder fails if the raw pages of table keep the order its rows
// were written in. It returns the rows seen. A b-tree of one page must lie
// wholly in key order. On a b-tree of several pages SQLite's rebalance
// leaves some pages not strictly in key order, whatever order the rows
// came in (fix check 2b r2, I4), so it is judged by pairs of rows that
// share a page: with written (the order of writing, first columns) given,
// at most 65 % of them may lie in that order (50 % is chance; a page
// written in that order gives 100 %); without it, at least 70 % must lie
// in key order (rows written in an order of random keys give 50 %).
func wantKeyOrder(t *testing.T, path, table string, written []string) int {
	t.Helper()
	pages := rawPages(t, path, table)
	rows := 0
	for i, pg := range pages {
		rows += len(pg)
		if len(pages) == 1 && !slices.IsSorted(pg) {
			t.Errorf("%s: page %d of its b-tree holds its %d rows in an order of writing, not of key", table, i, len(pg))
		}
	}
	if len(pages) == 1 {
		return rows
	}
	at := map[string]int{}
	for i, id := range written {
		at[id] = i
	}
	inWritten, inKey, pairs, known := 0, 0, 0, 0
	for _, pg := range pages {
		for i := range pg {
			for j := i + 1; j < len(pg); j++ {
				pairs++
				if pg[i] < pg[j] {
					inKey++
				}
				a, oka := at[pg[i]]
				b, okb := at[pg[j]]
				if oka && okb && a != b {
					known++
					if a < b {
						inWritten++
					}
				}
			}
		}
	}
	if written != nil {
		if known == 0 || float64(inWritten) > 0.65*float64(known) {
			t.Errorf("%s: %d of %d same-page pairs lie in the order of writing", table, inWritten, known)
		}
	} else if float64(inKey) < 0.7*float64(pairs) {
		t.Errorf("%s: only %d of %d same-page pairs lie in key order", table, inKey, pairs)
	}
	return rows
}

// TestSeizedPagesInKeyOrder (fix check 2b, F3): allocations opened in a
// known order, each given a slot and a head at once, then renewed and
// written in a random order for days, leave the raw pages of alloc, slot,
// spent and code, and of the indexes on slot and obj, in key order once
// the GC has run. The order of opening is the link between a
// page and the code (the person) that bought it.
func TestSeizedPagesInKeyOrder(t *testing.T) {
	clk := newClock()
	dir := t.TempDir()
	cfg := testConfig(dir, clk)
	cfg.Token, cfg.Tokens = true, testTokens(t, 0)
	st, err := open(cfg, []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	tk := testTokens(t, 0)
	type page struct {
		o   *owner
		ver uint64
	}
	var pgs []*page
	use := func(p *page) {
		t.Helper()
		p.ver++
		req := Request{Verb: VerbRenew, Version: p.ver, Expiry: clk.Now().Add(5 * time.Minute).Unix()}
		Sign(&req, st.node, p.o.A, nil)
		if r, _ := st.Handle(req, nil, "s"); !r.OK {
			t.Fatalf("renew: %+v", r)
		}
	}
	for i := 0; i < 40; i++ {
		p := &page{o: newOwner(t, st.node), ver: 2}
		cred := localToken(t, tk, st.node, Period(clk.Now()))
		req := Request{Verb: VerbOpen, Kind: "token", Version: 1, Expiry: clk.Now().Add(5 * time.Minute).Unix()}
		Sign(&req, st.node, p.o.A, cred)
		if r, _ := st.Handle(req, cred, "s"); !r.OK {
			t.Fatalf("open %d: %+v", i, r)
		}
		wpub := pub(p.o.W)
		sl := p.o.slot()
		req = Request{Verb: VerbSlot, Name: hex.EncodeToString(sl[:]), Version: 2, Expiry: clk.Now().Add(5 * time.Minute).Unix()}
		req.Claim = ed25519.Sign(p.o.W, ClaimMessage(st.node, wpub, pub(p.o.A), 2, req.Expiry))
		Sign(&req, st.node, p.o.A, wpub)
		if r, _ := st.Handle(req, wpub, "s"); !r.OK {
			t.Fatalf("slot %d: %+v", i, r)
		}
		head := p.o.room(t, 1)
		req = Request{Verb: VerbPut, Name: HeadName, Version: 1, Expiry: clk.Now().Add(5 * time.Minute).Unix()}
		Sign(&req, st.node, p.o.W, head)
		if r, _ := st.Handle(req, head, "s"); !r.OK {
			t.Fatalf("head %d: %+v", i, r)
		}
		pgs = append(pgs, p)
		if _, err := st.NewCode(); err != nil {
			t.Fatal(err)
		}
		clk.Add(12 * time.Hour)
		for _, j := range mrand.Perm(len(pgs)) {
			use(pgs[j])
			clk.Add(time.Minute)
		}
	}
	if err := st.GC(); err != nil {
		t.Fatal(err)
	}
	st.Close()
	path := filepath.Join(dir, "store.db")
	var opened, slots []string
	for _, p := range pgs {
		opened = append(opened, string(idOf(pub(p.o.A))))
		sl := p.o.slot()
		slots = append(slots, string(sl[:]))
	}
	written := map[string][]string{"alloc": opened, "slot": slots, "slot_alloc": opened, "sqlite_autoindex_obj_1": slots}
	for tbl, want := range map[string]int{"alloc": 40, "slot": 40, "spent": 40, "code": 40,
		"slot_alloc": 40, "sqlite_autoindex_obj_1": 40, "obj_hash": 40} {
		if got := wantKeyOrder(t, path, tbl, written[tbl]); got != want {
			t.Errorf("%s: %d rows read from the file, want %d", tbl, got, want)
		}
	}

}
