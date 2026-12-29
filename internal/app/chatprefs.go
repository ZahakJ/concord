package app

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/store"
)

// Pinned and archived chats. A "chat" is a direct conversation, 1:1 or group,
// identified by its channel id (the same id read state uses). Pins keep a chat
// at the top of the list in an order the user picked; archiving moves it out of
// the main list. A new message from someone else brings an archived chat back
// (resurfaceChat), unless the chat is muted on this device: the rule most
// messengers follow, so an archived friend is never lost.
//
// A guild can be archived too. Its record lives under guildPrefKey(id)
// ("guild:" + id), a key no channel id can take, in the same table with the
// same privacy and the same sync. An archived guild stays archived until the
// user unarchives it; nothing that arrives brings it back. Membership, history
// and keys are untouched: archiving is a view of the account's own, never a
// fact about the guild, and it never reaches guild state.
//
// A guild channel can be pinned too (the sidebar's Pinned section): the same
// record, the same privacy, its own cap. The two kinds share one order-key
// space; each list sorts only its own kind, so that is harmless.
//
// PRIVACY: this is the account's own business. It is held in the encrypted
// store, shown to every UI session of this backend, and propagated to the
// account's OTHER devices the way read markers are (readstate.go): a
// chat_prefs message on the Notes self-group's meta topic, plus the own-device
// hello. It is never published to any chat, guild, rendezvous or relay, and the
// hello field is only offered to a proven device of this account.
//
// Conflicts: each of the two facts (pinned+order, archived) is last-writer-wins
// on its own stamp (UnixMilli), stamps capped at readSkew-like bound
// store.ChatPrefSkew ahead of the local clock, ties broken on content so every
// device lands on the same answer. Cleared facts keep their row as a
// tombstone, so a late older change cannot resurrect them.

// MaxPinnedChats is the pin cap for direct chats.
const MaxPinnedChats = 10

// MaxPinnedChannels is the pin cap for guild channels.
const MaxPinnedChannels = 12

// Pin kinds: what a pin record is about, for the per-kind cap.
const (
	pinNone = iota
	pinDirect
	pinChannel
)

// helloChatPrefs bounds how many records one hello carries (newest stamps).
const helloChatPrefs = 256

// OnChatPrefs registers a callback fired whenever pins or archive state change,
// locally or from another device.
func (s *Service) OnChatPrefs(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onChatPrefs = append(s.onChatPrefs, fn)
}

func (s *Service) emitChatPrefs() {
	s.mu.RLock()
	cbs := append([]func(){}, s.onChatPrefs...)
	s.mu.RUnlock()
	for _, fn := range cbs {
		fn()
	}
}

// ChatPrefs returns every chat's pin/archive record.
func (s *Service) ChatPrefs() (map[string]store.ChatPref, error) {
	return s.store.ChatPrefs()
}

// isDirectChat: a known, non-Notes direct conversation's channel.
func (s *Service) isDirectChat(chatID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	gid, ok := s.channelToGuild[chatID]
	if !ok {
		return false
	}
	g, ok := s.guilds[gid]
	return ok && g.Kind == "dm" && !isNotesGuild(*g, s.PublicKey())
}

// pinKind says what chatID is to the pin rules: a direct chat, a guild
// channel the sidebar lists (not a thread, which belongs to its forum), or
// neither (Notes, unknown ids).
func (s *Service) pinKind(chatID string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	gid, ok := s.channelToGuild[chatID]
	if !ok {
		return pinNone
	}
	g, ok := s.guilds[gid]
	if !ok {
		return pinNone
	}
	if g.Kind == "dm" {
		if isNotesGuild(*g, s.PublicKey()) {
			return pinNone
		}
		return pinDirect
	}
	for _, c := range g.Channels {
		if c.ID == chatID {
			if c.Parent != "" || c.Type == "thread" {
				return pinNone
			}
			return pinChannel
		}
	}
	return pinNone
}

// stampAfter is a stamp that beats an existing one even if our clock is behind.
func stampAfter(prev int64) int64 {
	at := time.Now().UnixMilli()
	if at <= prev {
		at = prev + 1
	}
	return at
}

// SetChatPinned pins (at the bottom of the pins) or unpins a chat or a guild
// channel.
func (s *Service) SetChatPinned(chatID string, pinned bool) error {
	kind := s.pinKind(chatID)
	if pinned && kind == pinNone {
		return fmt.Errorf("app: only direct chats and guild channels can be pinned")
	}
	all, err := s.store.ChatPrefs()
	if err != nil {
		return err
	}
	cur := all[chatID]
	if cur.Pinned == pinned && (cur.PinAt > 0 || !pinned) {
		return nil
	}
	rec := store.ChatPref{Pinned: pinned, PinAt: stampAfter(cur.PinAt)}
	if pinned {
		n, top := 0, 0.0
		for id, r := range all {
			if r.Pinned {
				if s.pinKind(id) == kind {
					n++
				}
				if r.PinKey > top {
					top = r.PinKey
				}
			}
		}
		if kind == pinDirect && n >= MaxPinnedChats {
			return fmt.Errorf("app: you can pin up to %d chats; unpin one first", MaxPinnedChats)
		}
		if kind == pinChannel && n >= MaxPinnedChannels {
			return fmt.Errorf("app: you can pin up to %d channels; unpin one first", MaxPinnedChannels)
		}
		rec.PinKey = top + 1
	}
	return s.commitChatPrefs(map[string]store.ChatPref{chatID: rec})
}

// SetChatPinOrder puts the given pinned chats in that order (first = top).
// Ids that are not pinned are ignored.
func (s *Service) SetChatPinOrder(ordered []string) error {
	all, err := s.store.ChatPrefs()
	if err != nil {
		return err
	}
	changes := map[string]store.ChatPref{}
	key := 0.0
	for _, id := range ordered {
		cur, ok := all[id]
		if !ok || !cur.Pinned {
			continue
		}
		key++
		if cur.PinKey != key {
			changes[id] = store.ChatPref{Pinned: true, PinKey: key, PinAt: stampAfter(cur.PinAt)}
		}
	}
	return s.commitChatPrefs(changes)
}

// guildPrefPrefix marks a guild's record among the chat records. Channel ids
// are hex or base32 without a colon, so the namespaces cannot meet.
const guildPrefPrefix = "guild:"

// guildPrefKey is the record key of a guild's archive state.
func guildPrefKey(guildID string) string { return guildPrefPrefix + guildID }

// isArchivableGuild: a known guild that is not a direct conversation (those
// are archived per chat, SetChatArchived).
func (s *Service) isArchivableGuild(guildID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, ok := s.guilds[guildID]
	return ok && g.Kind != "dm"
}

// SetGuildArchived archives or unarchives a guild for this account: it leaves
// the rail and its folder for one Archived entry, its badges and alerts go
// quiet, and it stays there until unarchived. Synced to the account's own
// devices only, like a chat's archive.
func (s *Service) SetGuildArchived(guildID string, archived bool) error {
	if !s.isArchivableGuild(guildID) {
		return fmt.Errorf("app: no such guild to archive")
	}
	key := guildPrefKey(guildID)
	cur, err := s.store.ChatPref(key)
	if err != nil {
		return err
	}
	if cur.Archived == archived && cur.ArchAt > 0 {
		return nil
	}
	return s.commitChatPrefs(map[string]store.ChatPref{
		key: {Archived: archived, ArchAt: stampAfter(cur.ArchAt)},
	})
}

// GuildArchived reports whether this account has archived a guild.
func (s *Service) GuildArchived(guildID string) bool {
	p, err := s.store.ChatPref(guildPrefKey(guildID))
	return err == nil && p.Archived
}

// resurfaceChat brings an archived direct chat back to the list when someone
// else writes in it, unless the chat is muted here. The unarchive is stamped
// with the message's own time (never later than now), not with the time this
// device saw it: every device that holds the message writes the same record,
// and an archive made after the message, on any device, still wins. So a
// device catching up on old messages cannot undo a newer archive.
//
// It is called only where a row first arrives here (the live ingest in
// guild.go, rows new to this device in sync.go), never on a re-emit: a
// reaction, a pin or a synced update to a row dated ahead of now would
// otherwise undo every archive made after it.
func (s *Service) resurfaceChat(m domain.Message) {
	if m.Kind != "" || m.Edited || m.Deleted || m.Expired || len(m.Sender) == 0 {
		return
	}
	s.mu.RLock()
	gid, ok := s.channelToGuild[m.ChannelID]
	var dm bool
	if ok {
		g, found := s.guilds[gid]
		dm = found && g.Kind == "dm" && !isNotesGuild(*g, s.PublicKey())
	}
	s.mu.RUnlock()
	if !dm || string(m.Sender) == string(s.PublicKey()) {
		return
	}
	// Somebody blocked brings nothing back: their message would otherwise put
	// the chat in the list again whenever they liked, the control blocking
	// took away (block.go dmReopenBlocked, the same rule for a closed chat).
	if s.SenderBlocked(m.Sender) {
		return
	}
	cur, err := s.store.ChatPref(m.ChannelID)
	if err != nil || !cur.Archived {
		return
	}
	at := min(m.Sent.UnixMilli(), time.Now().UnixMilli())
	if at <= cur.ArchAt || s.chatMutedHere(m.ChannelID, gid) {
		return
	}
	// Off the delivery path: the commit publishes to our own devices, and a
	// message handler must not wait on that.
	go func() {
		if s.ctx.Err() == nil {
			_ = s.commitChatPrefs(map[string]store.ChatPref{m.ChannelID: {Archived: false, ArchAt: at}})
		}
	}()
}

// freshInArchivedChat names the rows in msgs this device does not hold yet,
// when channelID is an archived chat: the only rows that may bring it back
// (resurfaceChat). Anything else is nil, with no lookup.
func (s *Service) freshInArchivedChat(channelID string, msgs []domain.Message) map[string]bool {
	if len(msgs) == 0 {
		return nil
	}
	if cur, err := s.store.ChatPref(channelID); err != nil || !cur.Archived {
		return nil
	}
	out := map[string]bool{}
	for _, m := range msgs {
		if _, held, err := s.store.MessageByID(m.ID); err == nil && !held {
			out[m.ID] = true
		}
	}
	return out
}

// notifsPageKey is the page value holding this device's notification levels
// (frontend lib/notifs.js): {"channels": {id: level}, "guilds": {id: level},
// "defaults": {"guilds": level, "dms": level}}, each part optional, level one of
// "all", "mentions", "none". The older "concord.mutes" map (channel id -> true)
// means "none" for a channel the newer map leaves unset.
const (
	notifsPageKey = "concord.notifs"
	mutesPageKey  = "concord.mutes"
)

// levelIn reads one stored notification level. Anything that is not a level
// counts as unset, as it does on the page (lib/notifs.js normalize).
func levelIn(levels map[string]string, id string) string {
	switch lv := levels[id]; lv {
	case "all", "mentions", "none":
		return lv
	}
	return ""
}

// chatMutedHere reports whether the page on this device has silenced a chat
// ("Nothing": no alerts, no badge), the one level that keeps an archived chat
// archived when a message arrives. It is this device's setting: a device that
// has not muted the chat brings it back, and the unarchive syncs.
func (s *Service) chatMutedHere(channelID, guildID string) bool {
	var levels struct {
		Channels map[string]string `json:"channels"`
		Guilds   map[string]string `json:"guilds"`
		Defaults map[string]string `json:"defaults"`
	}
	if v, ok, err := s.store.PageValue(notifsPageKey); err == nil && ok {
		_ = json.Unmarshal([]byte(v), &levels)
	}
	if lv := levelIn(levels.Channels, channelID); lv != "" {
		return lv == "none"
	}
	var mutes map[string]bool
	if v, ok, err := s.store.PageValue(mutesPageKey); err == nil && ok {
		_ = json.Unmarshal([]byte(v), &mutes)
	}
	if mutes[channelID] {
		return true
	}
	if lv := levelIn(levels.Guilds, guildID); lv != "" {
		return lv == "none"
	}
	// Only direct chats are archived one by one (resurfaceChat), so the default
	// that applies is the one for direct messages.
	return levels.Defaults["dms"] == "none"
}

// havePrefTarget reports whether a chat record's subject exists here: a
// guild for a guild key, a channel otherwise.
func (s *Service) havePrefTarget(id string) bool {
	if gid, ok := strings.CutPrefix(id, guildPrefPrefix); ok {
		s.mu.RLock()
		_, have := s.guilds[gid]
		s.mu.RUnlock()
		return have
	}
	return s.haveChannel(id)
}

// SetChatArchived archives or unarchives a chat.
func (s *Service) SetChatArchived(chatID string, archived bool) error {
	if !s.isDirectChat(chatID) {
		return fmt.Errorf("app: only direct chats can be archived")
	}
	all, err := s.store.ChatPrefs()
	if err != nil {
		return err
	}
	cur := all[chatID]
	if cur.Archived == archived && cur.ArchAt > 0 {
		return nil
	}
	return s.commitChatPrefs(map[string]store.ChatPref{
		chatID: {Archived: archived, ArchAt: stampAfter(cur.ArchAt)},
	})
}

// commitChatPrefs merges local changes, then tells the UIs and our own devices.
func (s *Service) commitChatPrefs(changes map[string]store.ChatPref) error {
	sent := map[string]store.ChatPref{}
	for id, rec := range changes {
		got, changed, err := s.store.MergeChatPref(id, rec, time.Now())
		if err != nil {
			return err
		}
		if changed {
			sent[id] = got
		}
	}
	if len(sent) == 0 {
		return nil
	}
	s.emitChatPrefs()
	s.broadcastChatPrefs(sent)
	return nil
}

// applyRemoteChatPrefs folds in records authored by another of our devices
// (authenticated by the caller). It never re-broadcasts.
func (s *Service) applyRemoteChatPrefs(recs map[string]store.ChatPref) {
	changed := false
	for id, rec := range recs {
		if id == "" {
			continue
		}
		if _, ch, err := s.store.MergeChatPref(id, rec, time.Now()); err == nil && ch {
			changed = true
		}
	}
	if changed {
		s.emitChatPrefs()
	}
}

// haveChannel reports whether a channel of any guild this device holds has id.
func (s *Service) haveChannel(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, g := range s.guilds {
		for _, c := range g.Channels {
			if c.ID == id {
				return true
			}
		}
	}
	return false
}

// dropChatPrefs forgets records for chats that no longer exist.
func (s *Service) dropChatPrefs(chatIDs []string) {
	if len(chatIDs) == 0 {
		return
	}
	if err := s.store.DeleteChatPrefs(chatIDs); err == nil {
		s.emitChatPrefs()
	}
}

// broadcastChatPrefs publishes to the Notes self-group (own devices only) and
// hands the records to connected own devices over the hello stream. A
// single-device account has no Notes meta peers and pays nothing.
func (s *Service) broadcastChatPrefs(recs map[string]store.ChatPref) {
	notes, ok := s.findNotesDM()
	if !ok || s.mintBarred(notes.ID) != nil {
		return // see mintBarred: nothing goes out from a copy that cannot repair here
	}
	s.publishMeta(notes.GroupID, guildMeta{Type: "chat_prefs", ChatPrefs: recs})
	for _, p := range s.host.Peers() {
		if !s.ownDevice(p) || s.revocationFor(p) != nil {
			continue
		}
		go s.sayOwnFrame(p, helloFrame{Credential: s.myCredential, ChatPrefs: recs})
	}
}

// chatPrefsFor is what a hello offers peer p: nil for anyone who is not a
// current device of this account.
func (s *Service) chatPrefsFor(p peer.ID) map[string]store.ChatPref {
	if !s.ownDevice(p) || s.revocationFor(p) != nil {
		return nil
	}
	all, err := s.store.ChatPrefs()
	if err != nil || len(all) == 0 {
		return nil
	}
	return newestChatPrefs(all, helloChatPrefs)
}

func (s *Service) adoptOfferedChatPrefs(from peer.ID, recs map[string]store.ChatPref) {
	if len(recs) == 0 || !s.ownDevice(from) || s.revocationFor(from) != nil {
		return
	}
	s.applyRemoteChatPrefs(recs)
}

// newestChatPrefs keeps the n records with the newest stamps.
func newestChatPrefs(m map[string]store.ChatPref, n int) map[string]store.ChatPref {
	if len(m) <= n {
		return m
	}
	stamp := func(r store.ChatPref) int64 {
		if r.PinAt > r.ArchAt {
			return r.PinAt
		}
		return r.ArchAt
	}
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return stamp(m[ids[i]]) > stamp(m[ids[j]]) })
	out := make(map[string]store.ChatPref, n)
	for _, id := range ids[:n] {
		out[id] = m[id]
	}
	return out
}
