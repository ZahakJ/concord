package app

import (
	"encoding/json"
	"sync"
	"unicode/utf8"

	"github.com/ZahakJ/concord/internal/domain"
)

// Whether a guild's history has reached this device yet.
//
// A member who has just joined holds the channel list (the Welcome carries
// it) and nothing else: every row of history arrives later, from whichever
// member answers a catch-up. Until then an empty channel and a channel whose
// history is still on its way look identical, and a new member of a busy
// guild read "nothing has been said here" in channels with years in them.
// So a join marks the guild pending, and the first catch-up that runs to the
// end, readably, clears it. The mark is persisted: a member who closes the
// app a minute after joining is still owed the same honesty on the next start.
//
// Only a join sets it. A member who was already here before this existed has
// history (or has had every chance to), and an empty channel is empty.

const histPendingKey = "histpending:"

type histState struct {
	mu      sync.Mutex
	loaded  map[string]bool // guildID -> the persisted mark has been read
	pending map[string]bool
	newer   map[string]string // guildID -> what came in a format this build cannot read
}

func (s *Service) histState() *histState {
	s.histOnce.Do(func() {
		s.hist = &histState{loaded: map[string]bool{}, pending: map[string]bool{}, newer: map[string]string{}}
	})
	return s.hist
}

// markHistoryPending records that this device joined guildID and has not yet
// finished a catch-up there.
func (s *Service) markHistoryPending(guildID string) {
	st := s.histState()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.loaded[guildID], st.pending[guildID] = true, true
	_ = s.store.SetSetting(histPendingKey+guildID, "1")
}

// clearHistoryPending: a catch-up ran to the end. Reports whether anything
// changed, so the caller tells the UI only once.
func (s *Service) clearHistoryPending(guildID string) bool {
	if !s.HistoryPending(guildID) {
		return false
	}
	st := s.histState()
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.pending[guildID] {
		return false
	}
	st.pending[guildID] = false
	_ = s.store.DeleteSetting(histPendingKey + guildID)
	return true
}

// forgetHistoryState drops everything held about a guild this device left.
func (s *Service) forgetHistoryState(guildID string) {
	st := s.histState()
	st.mu.Lock()
	defer st.mu.Unlock()
	delete(st.loaded, guildID)
	delete(st.pending, guildID)
	delete(st.newer, guildID)
	_ = s.store.DeleteSetting(histPendingKey + guildID)
}

// anyHistoryPending: some guild here still waits for its history, so a member
// coming online or going away changes what its empty channels should say.
func (s *Service) anyHistoryPending() bool {
	st := s.histState()
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, p := range st.pending {
		if p {
			return true
		}
	}
	return false
}

// HistoryPending reports whether this device joined guildID and is still
// waiting for its history: an empty channel there is "loading", not "empty".
func (s *Service) HistoryPending(guildID string) bool {
	st := s.histState()
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.loaded[guildID] {
		v, _ := s.store.GetSetting(histPendingKey + guildID)
		st.loaded[guildID], st.pending[guildID] = true, v == "1"
	}
	return st.pending[guildID]
}

// HistoryPeers is how many members of guildID this device is connected to
// right now: the devices a pending history can come from. Zero means it is
// waiting for somebody to come online, which the UI says in those words.
func (s *Service) HistoryPeers(guildID string) int {
	return len(s.memberPeers(guildID))
}

// ---- formats newer than this build ----

// syncReaderFormat is the sync payload format this build reads in full. A
// responder states the lowest format a reader needs (syncPayload.MinReader);
// a reader below it has met records it would misread or drop, and says so
// instead of showing a guild with holes in it. Raise it, and the MinReader
// responders send, only when a change makes older readers wrong rather than
// merely unaware.
const syncReaderFormat = 1

// noteNewerFormat records that guildID sent this device something it cannot
// read (what: "history" or "archive"), so the UI can say "update Concord to
// see this guild's history" rather than show empty channels.
func (s *Service) noteNewerFormat(guildID, what string) {
	st := s.histState()
	st.mu.Lock()
	was := st.newer[guildID]
	st.newer[guildID] = what
	st.mu.Unlock()
	if was == "" {
		s.emitGuildUpdate()
	}
}

// clearNewerFormat withdraws the notice: a trusted member's full, readable
// answer said nothing this build cannot read. A member's word alone (a sync
// answer claiming a newer reader, a manifest it relayed) raises the notice;
// the owner's or a sync host's lowers it, so one member cannot pin it up.
func (s *Service) clearNewerFormat(guildID string) {
	st := s.histState()
	st.mu.Lock()
	was := st.newer[guildID]
	delete(st.newer, guildID)
	st.mu.Unlock()
	if was != "" {
		s.emitGuildUpdate()
	}
}

// NeedsUpdate is what this guild holds in a format newer than this build
// reads ("history", "archive"), or "" when nothing is.
func (s *Service) NeedsUpdate(guildID string) string {
	st := s.histState()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.newer[guildID]
}

// chronicleFromNewerBuild reports whether raw is a manifest for guildID, named
// as signed by signer (the guild's effective owner), whose format version is
// past the one this build reads. Its signature cannot be checked — that is the
// point, the build cannot read it — so this decides only whether to tell the
// member to update, never what to store.
func chronicleFromNewerBuild(raw []byte, guildID, signer string) bool {
	var head struct {
		Version int    `json:"v"`
		GuildID string `json:"guildId"`
		Signer  string `json:"signer"`
	}
	return json.Unmarshal(raw, &head) == nil && head.Version > chronicleVersion &&
		head.GuildID == guildID && signer != "" && head.Signer == signer
}

// ---- categories that travel with a join ----

// maxJoinCategories and maxCategoryNameRunes bound the categories an invite
// answer carries and the ones a joiner or a catch-up stores. Discord allows 50
// categories of 100 characters; these leave room and still keep a junk pile
// planted by one member from pushing an invite answer past its frame.
const (
	maxJoinCategories    = 200
	maxCategoryNameRunes = 100
	// joinAnswerBudget: the invite stream's frame is 1 MiB (net/invite.go);
	// an answer past this leaves its categories out rather than fail.
	joinAnswerBudget = 1<<20 - 64<<10
)

// acceptableCategory: a category record from another member worth storing.
func acceptableCategory(c domain.Category) bool {
	return validEntityID(c.ID) && c.Name != "" && utf8.RuneCountInString(c.Name) <= maxCategoryNameRunes
}

// joinCategories is what an invite answer carries: the acceptable ones, at
// most maxJoinCategories.
func joinCategories(cats []domain.Category) []domain.Category {
	out := make([]domain.Category, 0, min(len(cats), maxJoinCategories))
	for _, c := range cats {
		if len(out) == maxJoinCategories {
			break
		}
		if acceptableCategory(c) {
			out = append(out, c)
		}
	}
	return out
}
