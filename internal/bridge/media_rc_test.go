package bridge

import (
	"testing"

	"github.com/ZahakJ/concord/internal/mediatok"
	"github.com/ZahakJ/concord/internal/store"
)

// A large file (file token v2) stays out of the gallery and the Recent strip
// in 0.69: their Save, Forward and re-attach take the small-file path, which
// cannot open it. The large-file card in the conversation is its one place.
func TestMediaViewsLeaveOutLargeFiles(t *testing.T) {
	items := []store.MediaItem{
		{MessageID: "1", Sender: []byte("alice"), Item: mediatok.Item{Kind: mediatok.Video, BlobID: "b1", Mime: "video/mp4"}},
		{MessageID: "2", Sender: []byte("alice"), Item: mediatok.Item{V: 2, Kind: mediatok.Video, BlobID: "b2", Mime: "video/mp4", Size: 100 << 20}},
	}
	got := mediaViews(blockList{}, items)
	if len(got) != 1 || got[0].MessageID != "1" {
		t.Fatalf("views %+v", got)
	}
}
