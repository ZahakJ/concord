package app

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/mediatok"
	"github.com/ZahakJ/concord/internal/store"
)

// Paging the merged gallery visits every live and archived item once, in
// order, whatever the page size and however the two interleave.
func TestMergedMediaPagesVisitEverythingOnce(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	for round := 0; round < 200; round++ {
		var live, arc []store.MediaItem
		for i := 0; i < r.Intn(40); i++ {
			live = append(live, store.MediaItem{MessageID: fmt.Sprintf("m%03d", i), Sent: int64(r.Intn(60)), Item: mediatok.Item{Ord: r.Intn(2)}})
		}
		for i := 0; i < r.Intn(40); i++ {
			arc = append(arc, store.MediaItem{MessageID: fmt.Sprintf("arc:p:%03d", i), Sent: int64(r.Intn(60)), Item: mediatok.Item{Ord: r.Intn(2)}, Archived: true})
		}
		sort.Slice(live, func(i, j int) bool { return mediaAfter(live[i], live[j]) })
		sort.Slice(arc, func(i, j int) bool { return mediaAfter(arc[i], arc[j]) })
		// The store's pager, by the same keyset rule as its SQL.
		livePage := func(c store.MediaCursor, limit int) ([]store.MediaItem, store.MediaCursor) {
			var out []store.MediaItem
			for _, it := range live {
				if mediaBefore(it, c) {
					out = append(out, it)
					if len(out) == limit {
						break
					}
				}
			}
			if len(out) < limit {
				return out, store.MediaCursor{}
			}
			l := out[len(out)-1]
			return out, store.MediaCursor{Sent: l.Sent, MessageID: l.MessageID, Ord: l.Item.Ord}
		}
		limit := 1 + r.Intn(7)
		var got []store.MediaItem
		cur := store.MediaCursor{}
		for pages := 0; ; pages++ {
			if pages > 200 {
				t.Fatal("the pager does not end")
			}
			lp, ln := livePage(cur, limit)
			page, next := mergeMediaPage(lp, ln, arc, cur, limit)
			got = append(got, page...)
			if next.MessageID == "" {
				break
			}
			cur = next
		}
		want := append(append([]store.MediaItem{}, live...), arc...)
		sort.Slice(want, func(i, j int) bool { return mediaAfter(want[i], want[j]) })
		if len(got) != len(want) {
			t.Fatalf("round %d (limit %d): %d items, want %d", round, limit, len(got), len(want))
		}
		for i := range got {
			if got[i].MessageID != want[i].MessageID || got[i].Item.Ord != want[i].Item.Ord {
				t.Fatalf("round %d: item %d is %s/%d, want %s/%d", round, i, got[i].MessageID, got[i].Item.Ord, want[i].MessageID, want[i].Item.Ord)
			}
		}
	}
}

// Read toward the present from any item, the merged pages hold every newer
// item once, oldest first, and nothing else.
func TestMergedMediaPagesTowardThePresent(t *testing.T) {
	r := rand.New(rand.NewSource(11))
	for round := 0; round < 200; round++ {
		var live, arc []store.MediaItem
		for i := 0; i < 1+r.Intn(40); i++ {
			live = append(live, store.MediaItem{MessageID: fmt.Sprintf("m%03d", i), Sent: int64(r.Intn(60)), Item: mediatok.Item{Ord: r.Intn(2)}})
		}
		for i := 0; i < r.Intn(40); i++ {
			arc = append(arc, store.MediaItem{MessageID: fmt.Sprintf("arc:p:%03d", i), Sent: int64(r.Intn(60)), Item: mediatok.Item{Ord: r.Intn(2)}, Archived: true})
		}
		sort.Slice(live, func(i, j int) bool { return mediaAfter(live[i], live[j]) })
		sort.Slice(arc, func(i, j int) bool { return mediaAfter(arc[i], arc[j]) })
		all := append(append([]store.MediaItem{}, live...), arc...)
		sort.Slice(all, func(i, j int) bool { return mediaAfter(all[i], all[j]) })
		at := r.Intn(len(all))
		cursor := func(it store.MediaItem) store.MediaCursor {
			return store.MediaCursor{Sent: it.Sent, MessageID: it.MessageID, Ord: it.Item.Ord}
		}
		// The store's pager toward the present, by the keyset rule of its SQL.
		livePage := func(c store.MediaCursor, limit int) ([]store.MediaItem, store.MediaCursor) {
			from := store.MediaItem{MessageID: c.MessageID, Sent: c.Sent, Item: mediatok.Item{Ord: c.Ord}}
			var out []store.MediaItem
			for i := len(live) - 1; i >= 0 && len(out) < limit; i-- {
				if mediaAfter(live[i], from) {
					out = append(out, live[i])
				}
			}
			if len(out) < limit {
				return out, store.MediaCursor{}
			}
			return out, cursor(out[len(out)-1])
		}
		limit := 1 + r.Intn(7)
		var got []store.MediaItem
		cur := cursor(all[at])
		for pages := 0; ; pages++ {
			if pages > 200 {
				t.Fatal("the pager does not end")
			}
			lp, ln := livePage(cur, limit)
			page, next := mergeMediaNewer(lp, ln, arc, cur, limit)
			got = append(got, page...)
			if next.MessageID == "" {
				break
			}
			cur = next
		}
		if len(got) != at {
			t.Fatalf("round %d (limit %d): %d items newer than item %d, want %d", round, limit, len(got), at, at)
		}
		for i := range got {
			if want := all[at-1-i]; got[i].MessageID != want.MessageID || got[i].Item.Ord != want.Item.Ord {
				t.Fatalf("round %d: item %d is %s/%d, want %s/%d", round, i, got[i].MessageID, got[i].Item.Ord, want.MessageID, want.Item.Ord)
			}
		}
	}
}

// A cloned guild's imported pictures are in its channel's Media tab, counted
// and paged, with what the jump to the archived message needs. Before, the
// gallery read live rows only and showed none of them.
func TestArchivePicturesAreInTheMediaTab(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	g, err := a.CreateGuild("Benzene")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "export")
	_ = os.MkdirAll(dir, 0o755)
	if err := chronimport.BuildCloneTestExport(dir); err != nil {
		t.Fatal(err)
	}
	runImport(t, a, g.ID, dir)
	var general string
	a.mu.RLock()
	for _, c := range a.guilds[g.ID].Channels {
		if c.Name == "general" {
			general = c.ID
		}
	}
	a.mu.RUnlock()
	items, next, err := a.MediaPage(general, mediatok.TabVisual, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || next != "" {
		t.Fatalf("general's Media tab has %d items (next %q), want the imported picture and the sticker", len(items), next)
	}
	for _, it := range items {
		if !it.Archived || it.Item.BlobID == "" || it.ArchiveCh == "" || it.SenderName == "" || !a.store.HasAttachment(it.Item.BlobID) {
			t.Fatalf("archived item %+v", it)
		}
	}
	cs, err := a.MediaCounts(general)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range cs {
		if c.Tab == mediatok.TabVisual {
			n += c.N
		}
	}
	if n != 2 {
		t.Fatalf("the visual tab counts %d, want 2", n)
	}
	// One at a time, the same two.
	p1, c1, _ := a.MediaPage(general, mediatok.TabVisual, "", 1)
	p2, c2, _ := a.MediaPage(general, mediatok.TabVisual, c1, 1)
	if len(p1) != 1 || len(p2) != 1 || c1 == "" || p1[0].MessageID+fmt.Sprint(p1[0].Item.Ord) == p2[0].MessageID+fmt.Sprint(p2[0].Item.Ord) {
		t.Fatalf("paged: %v %q %v %q", p1, c1, p2, c2)
	}
	// Found from the feed by the archived message's own id, and from the
	// older of the two the newer one is one step toward the present.
	old := items[1]
	it, ok, err := a.MediaFind(general, "", old.ArchiveID, old.Item.BlobID)
	if err != nil || !ok || it.MessageID != old.MessageID {
		t.Fatalf("find an archived picture: %+v %v %v", it, ok, err)
	}
	cur := store.MediaCursor{Sent: it.Sent, MessageID: it.MessageID, Ord: it.Item.Ord}
	up, _, err := a.MediaNewer(general, mediatok.TabVisual, cur.String(), 10)
	if err != nil || len(up) != 1 || up[0].MessageID+fmt.Sprint(up[0].Item.Ord) != items[0].MessageID+fmt.Sprint(items[0].Item.Ord) {
		t.Fatalf("newer than the older one: %+v %v", up, err)
	}
	if _, ok, _ := a.MediaFind(general, "", old.ArchiveID, "nope"); ok {
		t.Fatal("found a blob the message does not hold")
	}
}

// The page after a point reads on towards the present in order, which is what
// the feed shows below a jump into the middle of the archive.
func TestChronicleMessagesAfterReadsOn(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	g, err := a.CreateGuild("Benzene")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "export")
	_ = os.MkdirAll(dir, 0o755)
	if err := chronimport.BuildCloneTestExport(dir); err != nil {
		t.Fatal(err)
	}
	runImport(t, a, g.ID, dir)
	m, _, ok := a.guildChronicle(g.ID)
	if !ok {
		t.Fatal("no archive")
	}
	var ch string
	for _, c := range m.Channels {
		if c.Name == "general" {
			ch = c.ID
		}
	}
	all, err := a.ChronicleMessages(g.ID, ch, 0, 100, true)
	if err != nil || len(all) < 2 {
		t.Fatalf("general's archive: %d messages (%v)", len(all), err)
	}
	after, err := a.ChronicleMessagesAfter(g.ID, ch, all[0].Nano, 100, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(all)-1 {
		t.Fatalf("after the first message: %d, want %d", len(after), len(all)-1)
	}
	for i := range after {
		if after[i].Nano != all[i+1].Nano || after[i].ID != all[i+1].ID {
			t.Fatalf("after[%d] = %v, want %v", i, after[i].ID, all[i+1].ID)
		}
	}
	if one, _ := a.ChronicleMessagesAfter(g.ID, ch, all[0].Nano, 1, true); len(one) != 1 || one[0].ID != all[1].ID {
		t.Fatalf("a page of one: %+v", one)
	}
}
