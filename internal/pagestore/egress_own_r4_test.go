package pagestore

import (
	"errors"
	"testing"
	"time"
)

// Social slice 4a, fix round 4: each allocation's own reads on the disk
// (Q2). Hosts listen on 127.0.0.1:0 only (TestMain).

// TestOwnUseSurvivesRestart (Q2). After a restart the same UTC day an owner
// who read nothing still reads its own head (the loud owner's use is
// counted against its own floor, not the others'), and the loud owner's
// budget is not given back. The next day both start again, and the rows
// of the day before are gone.
func TestOwnUseSurvivesRestart(t *testing.T) {
	clk := newClock()
	clk.Add(11*time.Hour + 30*time.Minute) // 23:30 UTC: the next day is near
	dir := t.TempDir()
	cfg := testConfig(dir, clk)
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
	big := blob(t, 1_000_000)
	if err := c.Put(ctx(t), loud.W, big, 11); err != nil {
		t.Fatal(err)
	}
	reads := 0
	for ; reads < 40; reads++ {
		if _, err := c.GetOwn(ctx(t), loud.W, ObjectName(big), 1<<21); err != nil {
			wantCode(t, err, CodeBusy)
			break
		}
	}
	if reads == 0 || reads == 40 {
		t.Fatalf("setup: the loud owner made %d own reads", reads)
	}
	n.stop()

	n2 := startNode(t, cfg)
	c2 := n2.client(clk)
	_, err := c2.GetOwn(ctx(t), quiet.W, ObjectName(small), 1<<20)
	var we *WriterError
	if errors.As(err, &we) && we.Code == CodeBusy {
		t.Errorf("after a restart the same day, an owner who read nothing is refused its own read (busy)")
	} else if err != nil {
		t.Fatalf("the quiet owner's read: %v", err)
	}
	if _, err := c2.GetOwn(ctx(t), loud.W, ObjectName(big), 1<<21); err == nil {
		t.Errorf("after a restart the same day, the loud owner's share was given back")
	} else {
		wantCode(t, err, CodeBusy)
	}
	var rows int
	if err := n2.st.db.QueryRow(`SELECT COUNT(*) FROM ownuse`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Errorf("ownuse rows: %d, want 2 (one per owner that read)", rows)
	}
	n2.stop()

	clk.Add(45 * time.Minute) // past UTC midnight, below the GC's clock jump
	n3 := startNode(t, cfg)
	c3 := n3.client(clk)
	if _, err := c3.GetOwn(ctx(t), loud.W, ObjectName(big), 1<<21); err != nil {
		t.Fatalf("the next day, the loud owner's own read: %v", err)
	}
	var old int
	if err := n3.st.db.QueryRow(`SELECT COUNT(*) FROM ownuse WHERE day <> ?`, clk.Now().Unix()/86400).Scan(&old); err != nil {
		t.Fatal(err)
	}
	if old != 0 {
		t.Errorf("%d ownuse rows of the day before kept", old)
	}
	n3.stop()
}

// TestOwnUseMarksWithoutClose (Q2). A store that dies without Close starts
// from each allocation's mark, which is at or above what it read and at
// most a step above: it errs toward refusing, by at most a step.
func TestOwnUseMarksWithoutClose(t *testing.T) {
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	e := newEgress(400_000_000)
	disk := map[string]int64{}
	var diskDay int64
	e.saveOwn = func(day int64, m map[string]int64) error {
		if day != diskDay {
			clear(disk)
			diskDay = day
		}
		for a, n := range m {
			disk[a] = n
		}
		return nil
	}
	_, _, _, part := e.split()
	step := part / 100
	for i := 0; i < 7; i++ {
		if _, ok := e.own(now, "a", 1_000_000, 2); !ok {
			t.Fatalf("own read %d refused", i)
		}
	}
	if got := disk["a"]; got < 7_000_000 || got > 7_000_000+step {
		t.Fatalf("a's mark on the disk %d after 7,000,000 read, step %d", got, step)
	}
	// No flush: the process died. A new account loads the marks.
	e2 := newEgress(400_000_000)
	e2.loadOwn(now, diskDay, disk)
	if got := e2.ownUsed["a"]; got != disk["a"] {
		t.Fatalf("a's use after the load %d, want its mark %d", got, disk["a"])
	}
	// The next day the rows are not taken.
	e3 := newEgress(400_000_000)
	e3.loadOwn(now.Add(24*time.Hour), diskDay, disk)
	if len(e3.ownUsed) != 0 {
		t.Fatalf("the day before's use taken: %v", e3.ownUsed)
	}
}
