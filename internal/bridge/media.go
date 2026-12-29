package bridge

import (
	"strconv"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/mediatok"
	"github.com/ZahakJ/concord/internal/store"
)

// MediaItemView is one gallery entry as the UI draws it: the message it
// belongs to, and the attachment read out of that message's body (the same
// fields lib/attachments.js parses from a token, so a tile can be opened
// through the feed's own fetch paths).
type MediaItemView struct {
	MessageID  string `json:"messageId"`
	ChannelID  string `json:"channelId"`
	Sender     string `json:"sender"`
	SenderName string `json:"senderName"`
	Sent       string `json:"sent"`
	Expires    int64  `json:"expires,omitempty"` // unix seconds
	Ord        int    `json:"ord"`
	Kind       int    `json:"kind"` // 1 photo, 2 video, 3 file
	BlobID     string `json:"blobId"`
	Keys       string `json:"keys"`
	Subtype    string `json:"subtype,omitempty"`
	W          int    `json:"w,omitempty"`
	H          int    `json:"h,omitempty"`
	Spoiler    bool   `json:"spoiler,omitempty"`
	Name       string `json:"name,omitempty"`
	Desc       string `json:"desc,omitempty"`
	Size       int64  `json:"size,omitempty"`
	Mime       string `json:"mime,omitempty"`
	// Unverified and Guest are the message's, for the feed's "unsigned copy"
	// mark (frontend lib/unsigned.js).
	Unverified bool `json:"unverified,omitempty"`
	Guest      bool `json:"guest,omitempty"`
	// Local: the blob is on this device. Set by RecentMedia only, whose tiles
	// draw a picture only when it is.
	Local bool `json:"local,omitempty"`
	// Archived: an item of the imported archive. ArchiveChannel and
	// ArchiveID name the archived message, and Nano is its exact time, for
	// the jump to it (a JSON number would lose the nanoseconds).
	Archived       bool   `json:"archived,omitempty"`
	ArchiveChannel string `json:"archiveChannel,omitempty"`
	ArchiveID      string `json:"archiveId,omitempty"`
	Nano           string `json:"nano,omitempty"`
}

// MediaPageView is one page and where the next starts ("" at the end).
type MediaPageView struct {
	Items []MediaItemView `json:"items"`
	Next  string          `json:"next"`
}

// MediaPage is one page of a conversation's gallery: tab 1 photos and
// videos, tab 2 files. Blocked senders' items are left out, as their
// messages are in the feed.
func (b *Bridge) MediaPage(channelID string, tab int, cursor string, limit int) (MediaPageView, error) {
	svc, err := b.service()
	if err != nil {
		return MediaPageView{}, err
	}
	items, next, err := svc.MediaPage(channelID, mediatok.Tab(tab), cursor, limit)
	if err != nil {
		return MediaPageView{}, err
	}
	return MediaPageView{Items: mediaViews(svc, items), Next: next}, nil
}

// MediaNewer is MediaPage toward the present: the items newer than cursor,
// the oldest of them first.
func (b *Bridge) MediaNewer(channelID string, tab int, cursor string, limit int) (MediaPageView, error) {
	svc, err := b.service()
	if err != nil {
		return MediaPageView{}, err
	}
	items, next, err := svc.MediaNewer(channelID, mediatok.Tab(tab), cursor, limit)
	if err != nil {
		return MediaPageView{}, err
	}
	return MediaPageView{Items: mediaViews(svc, items), Next: next}, nil
}

// MediaPlaceView is one feed picture's place in its conversation's gallery:
// the entry itself (absent when the gallery does not list it) and the cursor
// it stands at, from which MediaPage reads older items and MediaNewer newer.
type MediaPlaceView struct {
	Item   *MediaItemView `json:"item,omitempty"`
	Cursor string         `json:"cursor,omitempty"`
}

// MediaFind looks up a picture shown in the feed, by its message (or, for an
// archived message, the source id) and its blob.
func (b *Bridge) MediaFind(channelID, messageID, archiveID, blobID string) (MediaPlaceView, error) {
	svc, err := b.service()
	if err != nil {
		return MediaPlaceView{}, err
	}
	it, ok, err := svc.MediaFind(channelID, messageID, archiveID, blobID)
	if err != nil || !ok {
		return MediaPlaceView{}, err
	}
	v := mediaViews(svc, []store.MediaItem{it})
	if len(v) == 0 {
		return MediaPlaceView{}, nil
	}
	cur := store.MediaCursor{Sent: it.Sent, MessageID: it.MessageID, Ord: it.Item.Ord}
	return MediaPlaceView{Item: &v[0], Cursor: cur.String()}, nil
}

// MediaCountsView is how many items each gallery tab holds.
type MediaCountsView struct {
	Visual int `json:"visual"`
	Files  int `json:"files"`
}

// MediaCounts is the size of a conversation's gallery tabs, blocked senders
// left out as MediaPage leaves out their items.
func (b *Bridge) MediaCounts(channelID string) (MediaCountsView, error) {
	svc, err := b.service()
	if err != nil {
		return MediaCountsView{}, err
	}
	cs, err := svc.MediaCounts(channelID)
	if err != nil {
		return MediaCountsView{}, err
	}
	return mediaCounts(svc, cs), nil
}

func mediaCounts(blk senderBlocker, cs []store.MediaCount) MediaCountsView {
	var v MediaCountsView
	for _, c := range cs {
		if blk.SenderBlocked(c.Sender) {
			continue
		}
		if c.Tab == mediatok.TabFiles {
			v.Files += c.N
		} else {
			v.Visual += c.N
		}
	}
	return v
}

// RecentMedia is the attach menu's "Recent" strip: up to limit (at most 12)
// items from every conversation, newest first (app.RecentMedia has the
// rules).
func (b *Bridge) RecentMedia(limit int) ([]MediaItemView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	items, err := svc.RecentMedia(limit)
	if err != nil {
		return nil, err
	}
	out := mediaViews(svc, items)
	for i := range out {
		out[i].Local = svc.MediaLocal(out[i].BlobID)
	}
	return out, nil
}

// mediaViews turns a page into what the UI draws, leaving out blocked
// senders' items as the feed leaves out their messages, and large files.
func mediaViews(blk senderBlocker, items []store.MediaItem) []MediaItemView {
	out := make([]MediaItemView, 0, len(items))
	for _, m := range items {
		if blk.SenderBlocked(m.Sender) {
			continue
		}
		// A large file (v2) has only its card in 0.69: the gallery's Save,
		// Forward and re-attach are the small-file path's and cannot open it.
		if m.Item.V == 2 {
			continue
		}
		it := m.Item
		out = append(out, MediaItemView{
			MessageID:  m.MessageID,
			ChannelID:  m.ChannelID,
			Sender:     identity.FingerprintOf(m.Sender),
			SenderName: m.SenderName,
			Sent:       time.Unix(0, m.Sent).UTC().Format("2006-01-02T15:04:05.000000000Z07:00"),
			Expires:    m.Expires,
			Ord:        it.Ord,
			Kind:       int(it.Kind),
			BlobID:     it.BlobID,
			Keys:       it.Keys,
			Subtype:    it.Subtype,
			W:          it.W,
			H:          it.H,
			Spoiler:    it.Flags&mediatok.FlagSpoiler != 0,
			Name:       it.Name,
			Desc:       it.Desc,
			Size:       it.Size,
			Mime:       it.Mime,
			Unverified: m.Unverified,
			Guest:      m.Guest,
		})
		if m.Archived {
			v := &out[len(out)-1]
			v.Sender = ""
			v.Archived, v.ArchiveChannel, v.ArchiveID = true, m.ArchiveCh, m.ArchiveID
			v.Nano = strconv.FormatInt(m.Sent, 10)
		}
	}
	return out
}

// EnsureMedia makes sure a gallery item's blob is on this device: "local",
// "fetched", or "metered" (not fetched: the connection is billed and the
// person has not asked for this one).
func (b *Bridge) EnsureMedia(channelID, blobID string, allowMetered bool) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.EnsureMedia(channelID, blobID, allowMetered)
}
