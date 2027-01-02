package app

import (
	"strings"
	"sync"
	"time"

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
	// fetching is each first page being asked of the members (at most
	// archiveForumFetchCap at once, in one chain), and tried when each one
	// no member served was asked, so it is asked again only after
	// pageRetryAfter. Keyed by page id, which names one page in any archive.
	fetching map[string]bool
	tried    map[string]time.Time
	// local and fetch are seams for tests: nil reads the store and asks the
	// members (chronicleChunk).
	local func(id string) ([]byte, bool, error)
	fetch func(guildID, id string) ([]byte, error)
}

// archiveForumFetchCap is how many first pages may be waiting to be asked
// of the members at once, across every board.
const archiveForumFetchCap = 24

// archivePostStats is PostStats for the posts among ids whose history is in
// the archive (mapped there by the import), with any live replies added.
//
// A device that does not hold a post's first page (a member who did not make
// the import, and has not read the post) showed the card blank. The page is
// asked of the guild's members in the background, a few at a time, and the
// post is returned in fetching until it lands or no member has it; the board
// asks again while any post is (ForumPost.ArchiveFetching).
func (s *Service) archivePostStats(guildID string, ids []string, live map[string]store.PostStats) (map[string]store.PostStats, map[string]bool) {
	m, archive, ok := s.guildChronicle(guildID)
	if !ok {
		return nil, nil
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	if len(want) == 0 {
		return nil, nil
	}
	src := map[string]string{} // source channel id -> post id
	for _, c := range m.Channels {
		if want[c.Mapped] {
			src[c.ID] = c.Mapped
		}
	}
	if len(src) == 0 {
		return nil, nil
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
	if ix.fetching == nil {
		ix.fetching, ix.tried = map[string]bool{}, map[string]time.Time{}
	}
	local := ix.local
	if local == nil {
		local = s.store.ChronicleChunkStale
	}
	out := make(map[string]store.PostStats, len(by))
	fetching := map[string]bool{}
	var missing []string
	for post, a := range by {
		st := store.PostStats{Created: a.first.FirstNano, Replies: max(a.count-1, 0), LastAt: a.last}
		op, seen := ix.opener[a.first.ID]
		if !seen {
			if ct, held, err := local(a.first.ID); err == nil && held {
				if msgs, err := openChronicleChunk(ct, a.first.Keys); err == nil && len(msgs) > 0 {
					first := msgs[0]
					op = &first
				}
				ix.opener[a.first.ID] = op // a page that will not open is not retried
				seen = true
			}
		}
		if !seen && time.Since(ix.tried[a.first.ID]) > pageRetryAfter {
			if !ix.fetching[a.first.ID] && len(ix.fetching) < archiveForumFetchCap {
				ix.fetching[a.first.ID] = true
				missing = append(missing, a.first.ID)
			}
			if ix.fetching[a.first.ID] {
				fetching[post] = true
			}
		}
		if op != nil {
			st.Created = op.Nano
			st.Opening = openingLine(op.Content)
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
	if len(missing) > 0 {
		fetch := ix.fetch
		if fetch == nil {
			fetch = func(g, id string) ([]byte, error) { return s.chronicleChunk(g, id, false) }
		}
		go s.fetchForumOpeners(guildID, missing, fetch)
	}
	return out, fetching
}

// fetchForumOpeners asks the members for first pages, one at a time. A page
// no member serves is asked for again only after pageRetryAfter.
func (s *Service) fetchForumOpeners(guildID string, ids []string, fetch func(string, string) ([]byte, error)) {
	for i, id := range ids {
		var err error
		if s.ctx.Err() == nil {
			_, err = fetch(guildID, id)
		}
		ix := &s.forumIx
		ix.mu.Lock()
		delete(ix.fetching, id)
		if err != nil || s.ctx.Err() != nil {
			ix.tried[id] = time.Now()
		}
		if s.ctx.Err() != nil {
			for _, rest := range ids[i+1:] {
				delete(ix.fetching, rest)
			}
			ix.mu.Unlock()
			return
		}
		ix.mu.Unlock()
	}
}

// pageRetryAfter is how long an archive page no member served waits before
// it is asked for again: the member who holds it may come online.
const pageRetryAfter = 2 * time.Minute

// openingLine is what a card shows of an archived opening message: its first
// line with words in it, out of a bot's card quote too, and never the line
// that stands for a file the export did not hold (that shows as the file).
func openingLine(content string) string {
	for _, l := range strings.Split(content, "\n") {
		l = strings.TrimSpace(l)
		for strings.HasPrefix(l, ">") {
			l = strings.TrimSpace(strings.TrimPrefix(l, ">"))
		}
		if l == "" || (strings.HasPrefix(l, "[attachment not exported: ") && strings.HasSuffix(l, "]")) {
			continue
		}
		return l
	}
	return ""
}
