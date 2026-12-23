package pagestore

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

// Social slice 4a, fix round 3: the own part of the egress cap. Hosts
// listen on 127.0.0.1:0 only (TestMain).

// TestOwnFloorPerAllocation (P4, H6). Each live allocation keeps a floor
// of the own part (half the part over the live allocations), as readers
// keep one per page: one owner reading its own object in a loop is
// refused before it spends the others' floors, and an owner who did
// nothing still reads its own head that day.
func TestOwnFloorPerAllocation(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	cfg.DailyBytes = 400_000_000 // own part 20,000,000: below ownDaily
	n := startNode(t, cfg)
	c := n.client(clk)
	loud := newOwner(t, []byte(n.h.ID()))
	quiet := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, loud)
	setup(t, n, c, quiet)
	small := blob(t, 4_000)
	if err := c.Put(ctx(t), quiet.W, small, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetOwn(ctx(t), quiet.W, ObjectName(small), 1<<20); err != nil {
		t.Fatalf("setup: the quiet owner's own read: %v", err)
	}
	// The loud owner reads its own objects, largest first, until each is
	// refused.
	reads, bytes := 0, 0
	for i, size := range []int{1_000_000, 100_000, 4_000} {
		obj := blob(t, size)
		if err := c.Put(ctx(t), loud.W, obj, uint64(10+i)); err != nil {
			t.Fatal(err)
		}
		for j := 0; j < 400; j++ {
			if _, err := c.GetOwn(ctx(t), loud.W, ObjectName(obj), 1<<21); err != nil {
				wantCode(t, err, CodeBusy)
				break
			}
			reads++
			bytes += size
		}
	}
	_, _, _, part := n.st.eg.split()
	t.Logf("cap %d a day: own part %d, one allocation may take %d; the loud owner made %d own reads, %d bytes", cfg.DailyBytes, part, int64(ownDaily), reads, bytes)
	_, err := c.GetOwn(ctx(t), quiet.W, ObjectName(small), 1<<20)
	var we *WriterError
	if errors.As(err, &we) && we.Code == CodeBusy {
		t.Errorf("one owner's own reads spent the store's own part; another owner's read of its own 4,000-byte object is refused busy")
	} else if err != nil {
		t.Fatalf("the quiet owner's read: %v", err)
	}
	if int64(bytes) > part-part/4 {
		t.Errorf("the loud owner read %d of an own part of %d with another allocation live: past its share", bytes, part)
	}
}

// TestOwnColumnAddedToOldStore (G7a). A store.db from before the own part:
// the ALTER TABLE gives it the column when it opens. A database with the day's three totals and no own column must open, keep
// its totals (each held to its new part), take own reads and count them,
// and open a second time.
func TestOwnColumnAddedToOldStore(t *testing.T) {
	clk := newClock()
	dir := t.TempDir()
	cfg := testConfig(dir, clk)
	cfg.DailyBytes = 2_000_000 // heads 200,000; shared 800,000 (was 900,000); pool 900,000; own 100,000
	n := startNode(t, cfg)
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	obj := blob(t, 30_000)
	if err := c.Put(ctx(t), o.W, obj, 10); err != nil {
		t.Fatal(err)
	}
	n.stop()

	// The database as a build before round 2 left it: no own column, the
	// day's shared total at the old shared part (900,000).
	path := filepath.Join(dir, "store.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	day := clk.Now().UTC().Unix() / 86400
	for _, q := range []string{
		`DROP TABLE egress`,
		`CREATE TABLE egress (k INTEGER PRIMARY KEY CHECK (k = 0), day INTEGER NOT NULL, heads INTEGER NOT NULL, shared INTEGER NOT NULL, floors INTEGER NOT NULL)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO egress (k, day, heads, shared, floors) VALUES (0, ?, 150000, 900000, 5000)`, day); err != nil {
		t.Fatal(err)
	}
	var cols int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('egress') WHERE name = 'own'`).Scan(&cols); err != nil || cols != 0 {
		t.Fatalf("setup: own column %d %v", cols, err)
	}
	db.Close()

	n2 := startNode(t, cfg)
	u := n2.st.eg.used()
	t.Logf("old store.db opened: the day's totals %v", u)
	if u[0] != 150_000 || u[2] != 5_000 || u[3] != 0 {
		t.Errorf("the day's totals were not kept: %v", u)
	}
	if u[1] != 800_000 {
		t.Errorf("the shared total %d is not held to the new shared part 800,000", u[1])
	}
	if sum := u[0] + u[1] + u[2] + u[3]; sum > cfg.DailyBytes {
		t.Errorf("totals %v are past the cap", u)
	}
	c2 := n2.client(clk)
	reads := 0
	for ; reads < 10; reads++ {
		if _, err := c2.GetOwn(ctx(t), o.W, ObjectName(obj), 1<<20); err != nil {
			wantCode(t, err, CodeBusy)
			break
		}
	}
	if reads != 3 {
		t.Errorf("%d own reads of 30,000 from an own part of 100,000 on the upgraded store, want 3", reads)
	}
	n2.stop()
	n3 := startNode(t, cfg)
	if got := n3.st.eg.used()[3]; got < 90_000 || got > 100_000 {
		t.Errorf("own total after the second open: %d, want 90,000 or its mark", got)
	}
	u3 := n3.st.eg.used()
	if sum := u3[0] + u3[1] + u3[2] + u3[3]; sum > cfg.DailyBytes {
		t.Errorf("after the second open the totals %v are past the cap %d", u3, cfg.DailyBytes)
	}
	n3.stop()
}
