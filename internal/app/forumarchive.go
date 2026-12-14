package app

import (
	"strings"
	"sync"

	"github.com/ZahakJ/concord/internal/store"
)

// An imported forum post is a thread channel whose whole history, opening
// message included, is in the guild's archive, never in live rows. The board
// read live rows only, so every imported post's card had no opening message
// and showed "Syncing this post…" for good, on the device that holds every
// page. archivePostStats gives such a post its card from the archive: the
// time and counts from the signed index alone, and the opening message's
// author, text and picture from its first page when this device holds it.
// The page is opened once per run (archiveForumIndex).

type archiveForumIndex struct {
	mu      sync.Mutex
	archive string
	opener  map[string]*chronicleMessage // page id -> its first message (nil: none)
}

// archivePostStats is PostStats for the posts among ids whose history is in
// the archive (mapped there by the import), with any live replies added.
func (s *Service) archivePostStats(guildID string, ids []string, live map[string]store.PostStats) map[string]store.PostStats {
	m, archive, ok := s.guildChronicle(guildID)
	if !ok {
		return nil
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	if len(want) == 0 {
		return nil
	}
	src := map[string]string{} // source channel id -> post id
	for _, c := range m.Channels {
		if want[c.Mapped] {
			src[c.ID] = c.Mapped
		}
	}
	if len(src) == 0 {
		return nil
	}
	type agg struct {
		first     chronicleChunkRef
		count     int
		last      int64
		haveFirst bool
	}
	by := map[string]*agg{}
	for _, ref := range m.Chunks {
		post, ok := src[ref.Channel]
		if !ok || ref.Count == 0 {
			continue
		}
		a := by[post]
		if a == nil {
			a = &agg{}
			by[post] = a
		}
		a.count += ref.Count
		a.last = max(a.last, ref.LastNano)
		if !a.haveFirst || ref.FirstNano < a.first.FirstNano {
			a.first, a.haveFirst = ref, true
		}
	}
	ix := &s.forumIx
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if ix.archive != archive {
		ix.archive, ix.opener = archive, map[string]*chronicleMessage{}
	}
	out := make(map[string]store.PostStats, len(by))
	for post, a := range by {
		st := store.PostStats{Created: a.first.FirstNano, Replies: max(a.count-1, 0), LastAt: a.last}
		op, seen := ix.opener[a.first.ID]
		if !seen {
			if ct, held, err := s.store.ChronicleChunkStale(a.first.ID); err == nil && held {
				if msgs, err := openChronicleChunk(ct, a.first.Keys); err == nil && len(msgs) > 0 {
					first := msgs[0]
					op = &first
				}
				ix.opener[a.first.ID] = op // a page that will not open is not retried
			}
		}
		if op != nil {
			st.Created = op.Nano
			st.Opening = op.Content
			if op.Author >= 0 && op.Author < len(m.Authors) {
				st.AuthorName = m.Authors[op.Author].Name
			}
			for _, t := range op.Attach {
				if strings.HasPrefix(t, "concord://attach/") {
					st.Media = wrapArchiveToken(t)
					break
				}
			}
		}
		// Messages written live in the post since the import are replies to
		// the archived opening message, the first of them included.
		if l := live[post]; l.Created != 0 {
			st.Replies += l.Replies + 1
			st.LastAt = max(st.LastAt, l.LastAt)
			if st.Media == "" {
				st.Media = l.Media
			}
		}
		out[post] = st
	}
	return out
}
