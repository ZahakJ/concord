package app

import (
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/ZahakJ/concord/internal/mediatok"
	"github.com/ZahakJ/concord/internal/store"
)

// The imported archive in a channel's Media tab.
//
// The gallery's own index (store media_index) is built from live message rows;
// an archive's messages live in sealed pages and never become rows, so a
// guild cloned from Discord showed none of its 20,000 photos there. This is
// the archive's half: each page this device holds is opened once, its
// pictures and files are kept in memory (a token and a few numbers each, a
// couple of megabytes for Benzene), and MediaPage and MediaCounts merge them
// with the live items in one newest-first order under one cursor.
//
// Every device that holds the archive builds it from the pages it holds,
// exactly as search and the Pins tab do: the importer holds every page, and
// a member's gallery grows as pages arrive. Nothing new is written to disk,
// so no token (which carries its picture's key) is stored outside its sealed
// page.

// archiveMediaPrefix starts the message id of an archived gallery item:
// "arc:" + page id + ":" + the message's index on the page. It sorts after
// any live message id of the same nanosecond, which is all a cursor needs.
const archiveMediaPrefix = "arc:"

type archiveMediaEntry struct {
	idx    int // the message's index on its page
	nano   int64
	author int
	msgID  string // the source message id, for the jump
	item   mediatok.Item
}

type archiveMediaIndex struct {
	// warmed is the archive whose held pages warmArchiveMedia has opened.
	warmed  sync.Map // archive id -> true
	mu      sync.Mutex
	archive string
	scanned map[string]bool                // page id -> opened
	items   map[string][]archiveMediaEntry // page id -> its pictures and files
}

// archiveMediaIx returns the index for archive, locked; the caller unlocks.
func (s *Service) archiveMediaIx(archive string) *archiveMediaIndex {
	ix := &s.medIx
	ix.mu.Lock()
	if ix.archive != archive {
		ix.archive = archive
		ix.scanned = map[string]bool{}
		ix.items = map[string][]archiveMediaEntry{}
	}
	return ix
}

// archiveToken wraps a chunk's bare token as a body carries it, the form
// mediatok parses (frontend lib/chronicle.js archiveToken does the same).
func wrapArchiveToken(tok string) string {
	switch {
	case strings.HasPrefix(tok, "concord://attach/"):
		return "![image](" + tok + ")"
	case strings.HasPrefix(tok, "concord://file/"):
		return "[file](" + tok + ")"
	}
	return tok
}

// archiveMedia is the archived pictures and files whose history sits under
// the live channel, newest first in the gallery's (sent, id, ord) order, of
// one tab, or of every tab when tab is 0. Pages are opened only the first time
// they are seen here.
func (s *Service) archiveMedia(channelID string, tab mediatok.Tab) []store.MediaItem {
	guildID, ok := s.channelGuild(channelID)
	if !ok {
		return nil
	}
	m, archive, ok := s.guildChronicle(guildID)
	if !ok {
		return nil
	}
	sources := map[string]bool{}
	for _, c := range m.Channels {
		if c.Mapped == channelID {
			sources[c.ID] = true
		}
	}
	if len(sources) == 0 {
		return nil
	}
	ix := s.archiveMediaIx(archive)
	defer ix.mu.Unlock()
	var out []store.MediaItem
	for _, ref := range m.Chunks {
		if !sources[ref.Channel] {
			continue
		}
		if !ix.scanned[ref.ID] {
			ct, held, err := s.store.ChronicleChunkStale(ref.ID)
			if err != nil || !held {
				continue // not here yet; opened once it is
			}
			msgs, err := openChronicleChunk(ct, ref.Keys)
			if err != nil {
				continue
			}
			var es []archiveMediaEntry
			for i, msg := range msgs {
				if len(msg.Attach) == 0 {
					continue
				}
				body := make([]string, len(msg.Attach))
				for j, t := range msg.Attach {
					body[j] = wrapArchiveToken(t)
				}
				for _, it := range mediatok.Parse(strings.Join(body, "\n")) {
					es = append(es, archiveMediaEntry{idx: i, nano: msg.Nano, author: msg.Author, msgID: msg.ID, item: it})
				}
			}
			ix.scanned[ref.ID] = true
			if len(es) > 0 {
				ix.items[ref.ID] = es
			}
		}
		for _, e := range ix.items[ref.ID] {
			if tab != 0 && mediatok.TabOf(e.item.Kind) != tab {
				continue
			}
			mi := store.MediaItem{
				MessageID: archiveMediaPrefix + ref.ID + ":" + strconv.Itoa(e.idx),
				ChannelID: channelID,
				Sent:      e.nano,
				Item:      e.item,
				Archived:  true,
				ArchiveCh: ref.Channel,
				ArchiveID: e.msgID,
			}
			if e.author >= 0 && e.author < len(m.Authors) {
				mi.SenderName = m.Authors[e.author].Name
			}
			out = append(out, mi)
		}
	}
	sort.Slice(out, func(i, j int) bool { return mediaAfter(out[i], out[j]) })
	return out
}

// mediaAfter is the gallery's order: newer first, by (sent, id, ord).
func mediaAfter(a, b store.MediaItem) bool {
	if a.Sent != b.Sent {
		return a.Sent > b.Sent
	}
	if a.MessageID != b.MessageID {
		return a.MessageID > b.MessageID
	}
	return a.Item.Ord > b.Item.Ord
}

// mediaBefore reports whether item sorts strictly after the cursor (is older),
// the keyset rule store.MediaPage applies in SQL.
func mediaBefore(it store.MediaItem, c store.MediaCursor) bool {
	if c.MessageID == "" {
		return true
	}
	if it.Sent != c.Sent {
		return it.Sent < c.Sent
	}
	if it.MessageID != c.MessageID {
		return it.MessageID < c.MessageID
	}
	return it.Item.Ord < c.Ord
}

// mergeMediaPage merges a live page (live, with liveMore if the store had
// more after it) with the archive's items of the same tab, all newest first,
// and returns at most limit items after cursor and the next cursor.
func mergeMediaPage(live []store.MediaItem, liveNext store.MediaCursor, arc []store.MediaItem, cursor store.MediaCursor, limit int) ([]store.MediaItem, store.MediaCursor) {
	// The archive's items after the cursor: a binary search, the list is sorted.
	start := sort.Search(len(arc), func(i int) bool { return mediaBefore(arc[i], cursor) })
	return mergeMedia(live, liveNext, arc[start:], limit, mediaAfter)
}

// mergeMediaNewer is mergeMediaPage for a page read toward the present: live
// is oldest first (store.MediaNewer), arc newest first as archiveMedia gives
// it, and the result is oldest first.
func mergeMediaNewer(live []store.MediaItem, liveNext store.MediaCursor, arc []store.MediaItem, cursor store.MediaCursor, limit int) ([]store.MediaItem, store.MediaCursor) {
	c := store.MediaItem{MessageID: cursor.MessageID, Sent: cursor.Sent, Item: mediatok.Item{Ord: cursor.Ord}}
	end := sort.Search(len(arc), func(i int) bool { return !mediaAfter(arc[i], c) })
	up := make([]store.MediaItem, end)
	for i := range up {
		up[i] = arc[end-1-i]
	}
	return mergeMedia(live, liveNext, up, limit, func(a, b store.MediaItem) bool { return mediaAfter(b, a) })
}

// mergeMedia merges two lists already in the order `first` gives and past the
// cursor, and returns at most limit items and the next cursor.
func mergeMedia(live []store.MediaItem, liveNext store.MediaCursor, arc []store.MediaItem, limit int, first func(a, b store.MediaItem) bool) ([]store.MediaItem, store.MediaCursor) {
	// A live page that stopped short of limit because the store ran out is
	// complete; one with a next cursor is complete only down to its last item,
	// so archive items past that wait for the next page.
	out := make([]store.MediaItem, 0, limit)
	i, j := 0, 0
	for len(out) < limit && (i < len(live) || j < len(arc)) {
		if j < len(arc) && liveNext.MessageID != "" && i == len(live) {
			break // past everything this live page covered
		}
		if i < len(live) && (j >= len(arc) || first(live[i], arc[j])) {
			out = append(out, live[i])
			i++
		} else {
			out = append(out, arc[j])
			j++
		}
	}
	more := i < len(live) || j < len(arc) || liveNext.MessageID != ""
	if !more || len(out) == 0 {
		return out, store.MediaCursor{}
	}
	last := out[len(out)-1]
	return out, store.MediaCursor{Sent: last.Sent, MessageID: last.MessageID, Ord: last.Item.Ord}
}

// warmArchiveMedia opens, in the background, the held pages of every channel
// of a guild's archive the gallery has not opened yet, once per archive and
// run, so the first open of a Media tab is a lookup (Benzene's largest
// channel took half a second cold). Started when the archive is first shown.
func (s *Service) warmArchiveMedia(guildID string) {
	m, archive, ok := s.guildChronicle(guildID)
	if !ok {
		return
	}
	if _, done := s.medIx.warmed.LoadOrStore(archive, true); done {
		return
	}
	seen := map[string]bool{}
	for _, c := range m.Channels {
		if c.Mapped == "" || seen[c.Mapped] {
			continue
		}
		seen[c.Mapped] = true
		if s.ctx.Err() != nil {
			return
		}
		s.archiveMedia(c.Mapped, 0)
	}
}
