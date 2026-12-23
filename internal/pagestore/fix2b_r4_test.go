package pagestore

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// Tests of the 2b box run, round 3 (BOX-RUNS-2b-r3.txt): there is one
// store format and no upgrade (no store of an earlier shape was released),
// and the sorter's files never leave --dir (D2).

// dirState is every name under dir with its size, and store.db's hash.
func dirState(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		out = append(out, p+" "+fi.Mode().String()+" "+strconv.FormatInt(fi.Size(), 10))
		return nil
	})
	sort.Strings(out)
	b, err := os.ReadFile(filepath.Join(dir, "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(b)
	return strings.Join(out, "\n") + "\n" + hex.EncodeToString(h[:])
}

// TestOldShapeRefused: a database in the shape of an earlier, unreleased
// build (slice 2a, in WAL or rollback mode; slice 2b before its fix round,
// whose tokenfloor had no key) is refused at open with ErrOldStore, and
// the open creates nothing: no table, no row, no tmp directory, no other
// file, store.db byte for byte the same. A store of the current shape
// reopens.
func TestOldShapeRefused(t *testing.T) {
	cur := strings.ReplaceAll(schema, "tokenfloor (k INTEGER PRIMARY KEY CHECK (k = 0), period INTEGER NOT NULL, key BLOB)",
		"tokenfloor (k INTEGER PRIMARY KEY CHECK (k = 0), period INTEGER NOT NULL)")
	if cur == schema {
		t.Fatal("the test's tokenfloor no longer matches schema")
	}
	for _, c := range []struct{ name, schema, dsn string }{
		{"2a wal", schema2a, "?_pragma=journal_mode(WAL)"},
		{"2a rollback", schema2a, ""},
		{"2b tokenfloor without key", cur, "?_pragma=journal_mode(WAL)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			clk := newClock()
			dir := t.TempDir()
			os.Chmod(dir, 0o700)
			path := filepath.Join(dir, "store.db")
			db, err := sql.Open("sqlite", "file:"+path+c.dsn)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(c.schema); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`INSERT INTO alloc (id, pub, seq, touched) VALUES (x'01', x'02', 4, 5)`); err != nil {
				t.Fatal(err)
			}
			db.Close()
			before := dirState(t, dir)
			for i := 0; i < 2; i++ {
				st, err := open(testConfig(dir, clk), []byte("node"))
				if !errors.Is(err, ErrOldStore) {
					if st != nil {
						st.Close()
					}
					t.Fatalf("start %d: an old store opened (%v)", i, err)
				}
				if !strings.Contains(err.Error(), "earlier unreleased build; delete it") {
					t.Errorf("the refusal does not say what to do: %v", err)
				}
			}
			if after := dirState(t, dir); after != before {
				t.Fatalf("the refused open changed the directory:\nbefore\n%s\nafter\n%s", before, after)
			}
		})
	}
	clk := newClock()
	dir := t.TempDir()
	for i := 0; i < 2; i++ {
		st, err := open(testConfig(dir, clk), []byte("node"))
		if err != nil {
			t.Fatalf("a store of the current shape, start %d: %v", i, err)
		}
		if _, err := st.NewCode(); err != nil {
			t.Fatal(err)
		}
		st.Close()
	}
}

// fillDue writes n small objects, due ones whose put is past retention.
func fillDue(t *testing.T, st *Store, clk *clock, n, due int) {
	t.Helper()
	tx, err := st.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	slot := make([]byte, 32)
	h := make([]byte, 32)
	for i := 0; i < n; i++ {
		if i%30 == 0 {
			rand.Read(slot)
		}
		rand.Read(h)
		put := clk.Now().Unix()
		if i < due {
			put -= 40 * 86400
		}
		if _, err := tx.Exec(`INSERT INTO obj (rowid, slot, name, hash, size, put, data) VALUES (?, ?, ?, ?, 8, ?, x'0102030405060708')`,
			randomRowid(), slot, hex.EncodeToString(h), h, put); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// watchTemp records SQLite's temporary files this process opens while run
// runs: the last seen, and any outside dir/tmp.
func watchTemp(dir string, run func() error) (seen, bad string, err error) {
	var s, b atomic.Value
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
				s.Store(l)
				if !strings.HasPrefix(l, filepath.Join(dir, "tmp")+"/") {
					b.Store(l)
				}
			}
		}
	}()
	err = run()
	close(stop)
	<-done
	seen, _ = s.Load().(string)
	bad, _ = b.Load().(string)
	return seen, bad, err
}

// TestTmpBroken (D2; the box's TestBoxTmpBroken, shrunk): --dir/tmp made
// read-only or removed while the store runs: the next reorder makes it
// right again (0700, made anew) and its sort files are inside it, none in
// TMPDIR or SQLITE_TMPDIR. --dir/tmp that cannot be made (a file in its
// place): the GC fails and says so, the deletes before the reorder stay,
// dirty stays set, writes go on, and the next GC once it can be made
// reorders.
func TestTmpBroken(t *testing.T) {
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("no /proc")
	}
	outside := t.TempDir()
	t.Setenv("SQLITE_TMPDIR", outside)
	t.Setenv("TMPDIR", outside)
	for _, how := range []string{"read-only", "removed", "a file in its place"} {
		t.Run(how, func(t *testing.T) {
			clk := newClock()
			dir := t.TempDir()
			st, err := open(testConfig(dir, clk), []byte("node"))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			fillDue(t, st, clk, 2000, 300)
			tmp := filepath.Join(dir, "tmp")
			switch how {
			case "read-only":
				os.Chmod(tmp, 0o500)
			case "removed":
				os.RemoveAll(tmp)
			default:
				os.RemoveAll(tmp)
				if err := os.WriteFile(tmp, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			count := func() (n int) {
				st.db.QueryRow(`SELECT COUNT(*) FROM obj`).Scan(&n)
				return
			}
			st.wrote()
			seen, bad, err := watchTemp(dir, st.GC)
			if bad != "" {
				t.Fatalf("a sort file outside --dir: %s", bad)
			}
			if how != "a file in its place" {
				if err != nil {
					t.Fatalf("the GC: %v", err)
				}
				if seen == "" {
					t.Fatal("no sort file seen: the test shows nothing")
				}
				fi, err := os.Stat(tmp)
				if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
					t.Fatalf("tmp after the reorder: %v %v", fi, err)
				}
				if st.dirty.Load() || count() != 1700 {
					t.Fatalf("dirty %v, %d objects", st.dirty.Load(), count())
				}
				return
			}
			if err == nil {
				t.Fatal("the GC said nothing of a tmp it cannot make")
			}
			t.Logf("the GC says: %v", err)
			if !st.dirty.Load() || count() != 1700 {
				t.Fatalf("dirty %v, %d objects: deletes lost or not marked to try again", st.dirty.Load(), count())
			}
			if _, err := st.NewCode(); err != nil {
				t.Fatalf("a write after the failed reorder: %v", err)
			}
			os.Remove(tmp)
			n := st.reorders.Load()
			if err := st.GC(); err != nil || st.dirty.Load() || st.reorders.Load() != n+1 {
				t.Fatalf("not reordered once it could be: %v dirty %v", err, st.dirty.Load())
			}
		})
	}
}

// TestTmpGoneDuringReorder (D2): the directory removed and made again
// while the reorder sorts fails the reorder (what the sorter wrote then may
// have gone elsewhere), which is rolled back, leaves dirty set, and is
// tried again.
func TestTmpGoneDuringReorder(t *testing.T) {
	clk := newClock()
	dir := t.TempDir()
	st, err := open(testConfig(dir, clk), []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fillDue(t, st, clk, 50, 0)
	tmp := filepath.Join(dir, "tmp")
	keep := filepath.Join(dir, "keep")
	afterSort = func() {
		// a rename keeps the old inode alive, so the new one differs
		os.Rename(tmp, keep)
		os.Mkdir(tmp, 0o700)
	}
	defer func() { afterSort = nil }()
	st.wrote()
	st.mu.Lock()
	err = st.reorder()
	st.mu.Unlock()
	if err == nil || !st.dirty.Load() {
		t.Fatalf("a tmp replaced during the reorder: %v, dirty %v", err, st.dirty.Load())
	}
	afterSort = nil
	st.mu.Lock()
	err = st.reorderIfDirty()
	st.mu.Unlock()
	if err != nil || st.dirty.Load() {
		t.Fatalf("the retry: %v, dirty %v", err, st.dirty.Load())
	}
}

// TestTmpTwoStores (D2): SQLite's temporary directory is one for the
// process. Two stores open in one process (the tests; a node opens one):
// each one's reorder names its own again, so its sort files are in its own
// --dir.
func TestTmpTwoStores(t *testing.T) {
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("no /proc")
	}
	clk := newClock()
	dirA, dirB := t.TempDir(), t.TempDir()
	a, err := open(testConfig(dirA, clk), []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := open(testConfig(dirB, clk), []byte("node"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	fillDue(t, a, clk, 2000, 0)
	seen, bad, err := watchTemp(dirA, func() error {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.reorder()
	})
	if err != nil || seen == "" || bad != "" {
		t.Fatalf("store A's reorder: %v, seen %q, outside its --dir %q", err, seen, bad)
	}
}
