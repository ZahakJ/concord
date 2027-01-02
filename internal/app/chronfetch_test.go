package app

import (
	"context"
	"testing"
	"time"
)

// Archive search reads only the pages this device holds, and said so only in
// messages; a member with none of them saw "no results" and no way on. The
// result now counts pages held and pages in all, and ChronicleFetchPages
// brings the rest one page a call, newest first, until none is missing; a
// page no member serves is not asked for again, so the loop ends.
func TestSearchTheRestOfTheArchive(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	b := startService(t, ctx)
	g, err := a.CreateGuild("g")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := a.InviteCode(g.ID)
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	waitMembers(t, 20*time.Second, 2, a, b)
	raw, chunks := sampleChronicle(t, a, g.ID)
	if err := a.AttachChronicle(g.ID, raw, chunks); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 25*time.Second, func() bool {
		info, _ := b.ChronicleInfo(g.ID)
		return info.ID != ""
	}, "B never learned the archive")

	res, err := b.SearchChronicle(g.ID, "quick", 50)
	if err != nil {
		t.Fatal(err)
	}
	if res.Pages != len(chunks) || res.PagesHeld != 0 || len(res.Hits) != 0 {
		t.Fatalf("before: %d of %d pages held, %d hits; want 0 of %d, none", res.PagesHeld, res.Pages, len(res.Hits), len(chunks))
	}

	// One page a call, newest first, until the core says none is left.
	calls, fetched := 0, 0
	for {
		r, err := b.ChronicleFetchPages(g.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		calls++
		fetched += r.Fetched
		if r.Fetched+r.Failed > 1 {
			t.Fatalf("one call brought %d pages", r.Fetched+r.Failed)
		}
		if r.Missing == 0 {
			break
		}
		if calls > len(chunks)+2 {
			t.Fatal("the loop does not end")
		}
	}
	if fetched != len(chunks) {
		t.Fatalf("fetched %d of %d pages", fetched, len(chunks))
	}
	res, _ = b.SearchChronicle(g.ID, "quick", 50)
	if res.PagesHeld != res.Pages || len(res.Hits) == 0 {
		t.Fatalf("after: %d of %d pages, %d hits", res.PagesHeld, res.Pages, len(res.Hits))
	}

	// With nobody to serve a page, each is tried once and the loop ends.
	c := startService(t, ctx)
	if _, err := c.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 25*time.Second, func() bool {
		info, _ := c.ChronicleInfo(g.ID)
		return info.ID != ""
	}, "C never learned the archive")
	_ = a.Close()
	_ = b.Close()
	tries := 0
	for {
		r, _ := c.ChronicleFetchPages(g.ID, 4)
		tries++
		if r.Missing == 0 || tries > len(chunks) {
			if r.Missing != 0 {
				t.Fatalf("pages nobody serves are asked for again: %+v", r)
			}
			break
		}
	}
}
