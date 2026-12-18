package app

import (
	"sync"
)

// An old name's card says how much it wrote and over what span
// (docs/MIGRATION-DISCORD.md 2.18): "12,345 messages · 2021 to 2026". The
// manifest carries no per-author counts, so they are read from the archive's
// pages this device holds, once per page: the index remembers which pages it
// has counted and adds only the ones that arrived since. A device that does
// not hold every page says so (Complete false), and the card then says
// nothing rather than a number that is too small.

// chronicleStatsIndex is the per-archive tally, kept on the Service.
type chronicleStatsIndex struct {
	mu      sync.Mutex
	archive string
	counted map[string]bool // chunk id -> counted
	authors map[int]*AuthorStat
}

// AuthorStat is one author's share of the archive.
type AuthorStat struct {
	Messages int   `json:"messages"`
	First    int64 `json:"first"` // unix nanoseconds
	Last     int64 `json:"last"`
}

// ChronicleStatsView is the tally the cards read, by author index.
type ChronicleStatsView struct {
	Archive string `json:"archive"`
	// Complete: every page of the archive was counted, so the numbers are the
	// archive's and not a part of it.
	Complete bool                `json:"complete"`
	Authors  map[int]*AuthorStat `json:"authors"`
}

// ChronicleAuthorStats counts each archived author's messages and their
// first and last dates, over the pages this device holds.
func (s *Service) ChronicleAuthorStats(guildID string) (ChronicleStatsView, error) {
	out := ChronicleStatsView{Authors: map[int]*AuthorStat{}}
	m, id, ok := s.guildChronicle(guildID)
	if !ok {
		return out, nil
	}
	out.Archive = id
	ids := make([]string, 0, len(m.Chunks))
	for _, r := range m.Chunks {
		ids = append(ids, r.ID)
	}
	held, _, _, err := s.store.ChronicleChunkPresence(ids)
	if err != nil {
		return out, err
	}

	ix := &s.statIx
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if ix.archive != id {
		ix.archive = id
		ix.counted = map[string]bool{}
		ix.authors = map[int]*AuthorStat{}
	}
	for _, ref := range m.Chunks {
		if ix.counted[ref.ID] || !held[ref.ID] {
			continue
		}
		ct, ok, err := s.store.ChronicleChunkStale(ref.ID)
		if err != nil || !ok {
			continue
		}
		msgs, err := openChronicleChunk(ct, ref.Keys)
		if err != nil {
			continue
		}
		for _, msg := range msgs {
			if msg.Author < 0 || msg.Author >= len(m.Authors) {
				continue
			}
			a := ix.authors[msg.Author]
			if a == nil {
				a = &AuthorStat{First: msg.Nano, Last: msg.Nano}
				ix.authors[msg.Author] = a
			}
			a.Messages++
			a.First = min(a.First, msg.Nano)
			a.Last = max(a.Last, msg.Nano)
		}
		ix.counted[ref.ID] = true
	}
	out.Complete = len(ix.counted) == len(m.Chunks)
	for k, v := range ix.authors {
		c := *v
		out.Authors[k] = &c
	}
	return out, nil
}
