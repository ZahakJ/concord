package bridge

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/mediatok"
	"github.com/ZahakJ/concord/internal/store"
)

// A blocked member's pictures leave the gallery as their messages leave the
// feed, and everyone else's keep their order and their fields.
func TestMediaViewsLeaveOutBlockedSenders(t *testing.T) {
	items := []store.MediaItem{
		{MessageID: "1", Sender: []byte("alice"), Sent: 3, Item: mediatok.Item{Kind: mediatok.Photo, BlobID: "b1", W: 4, H: 3, Flags: mediatok.FlagSpoiler}},
		{MessageID: "2", Sender: []byte("mallory"), Sent: 2, Item: mediatok.Item{Kind: mediatok.Photo, BlobID: "b2"}},
		{MessageID: "3", Sender: []byte("bob"), Sent: 1, Item: mediatok.Item{Ord: 2, Kind: mediatok.Video, BlobID: "b3", Mime: "video/mp4", Size: 9}},
	}
	got := mediaViews(blockList{"mallory": true}, items)
	if len(got) != 2 || got[0].MessageID != "1" || got[1].MessageID != "3" {
		t.Fatalf("views %+v", got)
	}
	if !got[0].Spoiler || got[0].W != 4 || got[0].Kind != 1 {
		t.Fatalf("photo view %+v", got[0])
	}
	if got[1].Ord != 2 || got[1].Kind != 2 || got[1].Mime != "video/mp4" || got[1].Size != 9 || got[1].Spoiler {
		t.Fatalf("video view %+v", got[1])
	}
	if all := mediaViews(blockList{}, items); len(all) != 3 {
		t.Fatalf("unblocked: %d views", len(all))
	}
}

// The feed's "unsigned copy" facts travel with a gallery item.
func TestMediaViewsCarryUnsignedCopy(t *testing.T) {
	got := mediaViews(blockList{}, []store.MediaItem{
		{MessageID: "1", Sender: []byte("alice"), Unverified: true, Guest: true, Item: mediatok.Item{Kind: mediatok.Photo}},
		{MessageID: "2", Sender: []byte("bob"), Item: mediatok.Item{Kind: mediatok.Photo}},
	})
	if len(got) != 2 || !got[0].Unverified || !got[0].Guest || got[1].Unverified || got[1].Guest {
		t.Fatalf("views %+v", got)
	}
}

// The chat viewer's two calls: MediaFind gives a feed picture's place, and
// from there MediaPage reads the older items and MediaNewer the newer ones,
// neither with a blocked sender's.
func TestMediaFindAndNewerWalkWithoutBlockedSenders(t *testing.T) {
	b := slotBridge(t)
	g, err := b.CreateGuild("walk")
	if err != nil {
		t.Fatal(err)
	}
	ch := g.Channels[0].ID
	for i := range 4 {
		data := "data:image/png;base64," + base64.StdEncoding.EncodeToString(fmt.Appendf(nil, "picture %d", i))
		if _, err := b.SendAttachment(ch, data, 4, 3, "", false, "", "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	page, err := b.MediaPage(ch, int(mediatok.TabVisual), "", 10)
	if err != nil || len(page.Items) != 4 {
		t.Fatalf("the gallery: %d items, %v", len(page.Items), err)
	}
	fourth, third, second, first := page.Items[0], page.Items[1], page.Items[2], page.Items[3]

	// The third becomes another member's, written behind the service's back.
	mallory := bytes.Repeat([]byte{7}, 32)
	db, err := sql.Open("sqlite", filepath.Join(os.Getenv("CONCORD_HOME"), "concord.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA busy_timeout=5000; UPDATE messages SET sender = ? WHERE id = ?`, mallory, third.MessageID); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	find := func(it MediaItemView) MediaPlaceView {
		t.Helper()
		at, err := b.MediaFind(ch, it.MessageID, "", it.BlobID)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	newer := func(cursor string, limit int) MediaPageView {
		t.Helper()
		p, err := b.MediaNewer(ch, int(mediatok.TabVisual), cursor, limit)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	ids := func(items []MediaItemView) (out []string) {
		for _, it := range items {
			out = append(out, it.MessageID)
		}
		return out
	}

	at := find(second)
	if at.Item == nil || at.Item.MessageID != second.MessageID || at.Item.BlobID != second.BlobID {
		t.Fatalf("found %+v, want the second picture", at.Item)
	}
	if got := fmt.Sprint(ids(newer(at.Cursor, 10).Items)); got != fmt.Sprint([]string{third.MessageID, fourth.MessageID}) {
		t.Fatalf("newer than the second, nobody blocked: %s", got)
	}
	if find(third).Item == nil {
		t.Fatal("the third picture has a place while its sender is not blocked")
	}

	if err := b.BlockUser(identity.FingerprintOf(mallory)); err != nil {
		t.Fatal(err)
	}
	if got := find(third); got.Item != nil || got.Cursor != "" {
		t.Fatalf("a blocked sender's picture has a place: %+v", got)
	}
	if got := fmt.Sprint(ids(newer(at.Cursor, 10).Items)); got != fmt.Sprint([]string{fourth.MessageID}) {
		t.Fatalf("newer than the second: %s, want the fourth alone", got)
	}
	older, err := b.MediaPage(ch, int(mediatok.TabVisual), at.Cursor, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(ids(older.Items)); got != fmt.Sprint([]string{first.MessageID}) {
		t.Fatalf("older than the second: %s, want the first alone", got)
	}
	// A page that held only blocked items is empty and still says where to
	// read on, or the walk would end there.
	p := newer(at.Cursor, 1)
	if len(p.Items) != 0 || p.Next == "" {
		t.Fatalf("a page of one blocked item: %d items, next %q", len(p.Items), p.Next)
	}
	if got := fmt.Sprint(ids(newer(p.Next, 1).Items)); got != fmt.Sprint([]string{fourth.MessageID}) {
		t.Fatalf("read on past the blocked item: %s", got)
	}

	gone := second
	gone.BlobID = first.BlobID
	if got := find(gone); got.Item != nil {
		t.Fatalf("a picture the message does not hold was found: %+v", got.Item)
	}
}
