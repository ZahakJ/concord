package app

import (
	"encoding/json"
	"sync"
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
	st.loaded[guildID], st.pending[guildID] = true, true
	st.mu.Unlock()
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
	st.loaded[guildID], st.pending[guildID] = true, false
	st.mu.Unlock()
	_ = s.store.DeleteSetting(histPendingKey + guildID)
	return true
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
