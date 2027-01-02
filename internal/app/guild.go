package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ZahakJ/concord/internal/chanseal"
	"log"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/crypto/mls"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/panel"
	"github.com/ZahakJ/concord/internal/store"
	"github.com/ZahakJ/concord/internal/transport"

	"github.com/thomas-vilte/mls-go/secrettree"
)

// This file implements the guild lifecycle: creating a guild, generating and
// redeeming invites, sending messages, and the receive loops that turn inbound
// gossip into stored, decrypted messages.
//
// Membership model (MVP): the guild owner is the sole committer. Only the owner
// issues invites, which serializes MLS commits and sidesteps concurrent-commit
// conflict resolution. Any-member invites and staged-commit conflict handling
// are a later refinement.

// inviteCode is the out-of-band string a guild owner shares. It carries
// everything a joiner needs — the guild, the owner's dialable addresses, and
// the owner's rendezvous/bootstrap nodes — so pasting one code fully
// configures a fresh install (no separate "server address" step).
type inviteCode struct {
	GuildID   string   `json:"g"`
	GuildName string   `json:"n"`
	OwnerID   string   `json:"p"`           // owner libp2p peer ID
	OwnerAddr []string `json:"a"`           // owner dialable multiaddrs
	Bootstrap []string `json:"b,omitempty"` // rendezvous/relay multiaddrs
}

// inviteRequest is sent by a joiner over the invite stream. It carries the
// joiner's profile so the owner learns their display name over this reliable
// stream — a gossip announce right after joining races mesh formation and can
// be silently lost.
type inviteRequest struct {
	GuildID    string  `json:"guildId"`
	KeyPackage []byte  `json:"keyPackage"`
	Credential []byte  `json:"credential"` // joiner's account key, for retry recovery
	Profile    Profile `json:"profile"`
	// Heal marks the automatic re-add a stranded member asks for, as opposed to
	// a join a person started by pasting a code. The sender writes it, so it
	// buys no authority; what it buys is honesty from honest clients. A
	// committer may serve a join to anyone holding the code, but it serves a
	// heal only to someone its own tree already seats: a heal asks to be
	// RE-added, and an account the guild never added has nothing to be re-added
	// to. Older committers ignore the field and answer as they always did.
	Heal bool `json:"heal,omitempty"`
	// Probe marks a code pasted by a device that believes it is already a
	// seated member. It is a question ("am I still in?"), not a request to be
	// added: a committer that finds the sender's leaf live in its tree answers
	// Member and commits nothing. It must still carry a real KeyPackage, because
	// an older committer ignores the field and serves the probe as the join it
	// looks like, removing the live leaf and re-adding it; without a key package
	// that re-add would fail after the removal and leave the sender out.
	Probe bool `json:"probe,omitempty"`
	// Personal redeems a personal invite, or carries the consent that
	// follows one (pinvite.go). Older committers ignore it.
	Personal *personalRequest `json:"personal,omitempty"`
	// BotToken redeems a bot invite (botinvite.go). Older committers ignore
	// it, which is why a bot invite names its owner's device as the one to
	// dial: only that device knows the token.
	BotToken string `json:"botToken,omitempty"`
}

// inviteResponse is returned by the owner over the invite stream. Profiles is
// the roster of member profiles the owner knows (including its own), keyed by
// fingerprint, so the joiner shows real names immediately.
type inviteResponse struct {
	Welcome  []byte             `json:"welcome"`
	Guild    domain.Guild       `json:"guild"`
	Profiles map[string]Profile `json:"profiles,omitempty"`
	// Categories are the guild's sidebar categories. Without them a joiner's
	// sidebar could draw only the uncategorized channels until its first
	// catch-up landed, which on a big guild over a relay took minutes: a new
	// member saw seven channels of forty-four. Taken on the committer's word,
	// as the same records in a sync payload are. Older joiners ignore them.
	Categories []domain.Category `json:"categories,omitempty"`
	Error      string            `json:"error,omitempty"`
	// Member answers a Probe whose sender's leaf is live: nothing was
	// committed and there is no Welcome. Only ever sent in reply to a Probe,
	// which older joiners never send.
	Member bool `json:"member,omitempty"`
	// Personal tells a personal invite's redeemer whose persona it is.
	Personal *personalBlock `json:"personal,omitempty"`
}

// The two refusals that mean "you are not a member and asking again will not
// change that". They are compared as strings on the requester's side to decide
// whether to stop healing a guild and tell the person what happened, so they are
// constants rather than literals typed twice. Any other error is a transient the
// heal loop should keep retrying past.
const (
	bannedRefusal  = "you are banned from this guild"
	removedRefusal = "you were removed from this guild"
	// unseatedRefusal answers a heal from an account the committer's tree does
	// not hold: whoever "admitted" it was not seating it in this guild.
	unseatedRefusal = "you were never admitted to this guild"
)

// CreateGuild creates a new guild (a fresh MLS group) owned by this peer,
// persists it, and subscribes to its topics.
func (s *Service) CreateGuild(name string) (domain.Guild, error) {
	id, gid, err := s.foundGroup()
	if err != nil {
		return domain.Guild{}, fmt.Errorf("app: create group: %w", err)
	}
	g := domain.NewGuildWithID(id, name, gid, s.PublicKey())
	if err := s.store.SaveGuild(g); err != nil {
		return domain.Guild{}, err
	}
	s.trackGuild(&g)
	// Founded here: this device holds the guild's whole log, so its door is
	// not out of date (door.go, D2).
	s.noteGovSynced(g.ID)
	return s.offerAfter(g, nil)
}

// meetingTTL is the DEFAULT lifetime of an instant meeting: how long it
// outlives its creation before every participant's client sweeps it away on
// startup. A meeting whose guest link was minted with an explicit lifetime
// records an absolute expiry instead (meetingLife); this constant is what a
// meeting created before that existed still gets, so nothing that already
// works changes its behaviour.
const meetingTTL = 24 * time.Hour

// meetingLifetimeKey persists chosen meeting expiries. Not a column on the
// guild: an expiry only exists for the handful of meeting rooms, and the
// setting travels with the same encrypted store.
const meetingLifetimeKey = "meetings.expiry"

// meetingLifetimes are the lifetimes a guest link may be minted with, in
// hours. Deliberately a short menu rather than a free-form number: the host
// picks "office hours all week", not a duration puzzle, and a fixed set is
// also what keeps a peer from talking us into keeping a room forever.
var meetingLifetimes = []int{1, 24, 24 * 7, 24 * 30}

// maxMeetingLifetime bounds any expiry we will accept — including one a peer
// announces. Without it, one guild-meta frame could pin a room (and its
// message history) on every participant's disk indefinitely.
const maxMeetingLifetime = 31 * 24 * time.Hour

// meetingLifetime resolves a requested lifetime to a duration, refusing anything
// that is not on the menu.
func meetingLifetime(h int) (time.Duration, bool) {
	for _, allowed := range meetingLifetimes {
		if h == allowed {
			return time.Duration(h) * time.Hour, true
		}
	}
	return 0, false
}

// meetingExpiry is when a meeting disappears: the lifetime chosen when its
// guest link was minted, or the legacy fixed TTL after creation when none was
// ever chosen. Zero for a guild that is not a meeting (or is gone).
func (s *Service) meetingExpiry(guildID string) time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.meetingExpiryLocked(guildID)
}

func (s *Service) meetingExpiryLocked(guildID string) time.Time {
	g, ok := s.guilds[guildID]
	if !ok || g.Kind != "meeting" {
		return time.Time{}
	}
	if at, ok := s.meetingLife[guildID]; ok && !at.IsZero() {
		return at
	}
	return g.Created.Add(meetingTTL)
}

// setMeetingExpiry records a meeting's chosen expiry and tells the other
// participants, so everyone's sweep agrees on when the room vanishes. Members
// who don't understand the announcement simply keep the old 24h default — they
// lose the room a day in while the host (and any guest link) keeps working,
// which is a stale sidebar entry rather than a broken meeting.
func (s *Service) setMeetingExpiry(guildID string, at time.Time) {
	s.mu.Lock()
	g, ok := s.guilds[guildID]
	if !ok || g.Kind != "meeting" {
		s.mu.Unlock()
		return
	}
	groupID := g.GroupID
	s.meetingLife[guildID] = at
	s.mu.Unlock()
	s.saveMeetingLife()
	s.publishMeta(groupID, guildMeta{Type: "meeting_life", At: at.UnixMilli()})
	s.emitGuildUpdate()
}

// loadMeetingLife restores chosen meeting expiries, dropping entries for
// guilds that are gone (the startup sweep has already run).
func (s *Service) loadMeetingLife() {
	raw, err := s.store.GetSetting(meetingLifetimeKey)
	if err != nil || raw == "" {
		return
	}
	var saved map[string]int64
	if json.Unmarshal([]byte(raw), &saved) != nil {
		return
	}
	s.mu.Lock()
	for id, ms := range saved {
		if g, ok := s.guilds[id]; ok && g.Kind == "meeting" && ms > 0 {
			s.meetingLife[id] = time.UnixMilli(ms)
		}
	}
	s.mu.Unlock()
}

func (s *Service) saveMeetingLife() {
	s.mu.RLock()
	out := make(map[string]int64, len(s.meetingLife))
	for id, at := range s.meetingLife {
		if _, ok := s.guilds[id]; ok {
			out[id] = at.UnixMilli()
		}
	}
	s.mu.RUnlock()
	blob, err := json.Marshal(out)
	if err != nil {
		return
	}
	_ = s.store.SetSetting(meetingLifetimeKey, string(blob))
}

// StartMeeting spins up a TEMPORARY room — the disposable-meeting-link move:
// one click makes a disposable guild with a single channel that doubles as the call
// room (like a DM), and hands back an invite code to send to anyone. Every
// participant's client deletes it once it has expired and no call is live in
// it (sweepExpiredMeetings), so the room cleans itself up.
func (s *Service) StartMeeting() (domain.Guild, string, error) {
	id, gid, err := s.foundGroup()
	if err != nil {
		return domain.Guild{}, "", fmt.Errorf("app: create meeting group: %w", err)
	}
	g := domain.NewMeetingGuildWithID(id, "⚡ Meeting "+time.Now().Format("Jan 2, 15:04"), gid, s.PublicKey())
	if err := s.store.SaveGuild(g); err != nil {
		return domain.Guild{}, "", err
	}
	s.trackGuild(&g)
	code, err := s.InviteCode(g.ID)
	if err != nil {
		return domain.Guild{}, "", err
	}
	return g, code, nil
}

// How the running sweep paces itself. The first pass waits long enough to
// have heard a live call's heartbeat (voicePeerTTL): a device that has just
// started knows nothing of who is in a room yet, and deleting a room whose
// call outlived its expiry would take it from under everyone in it.
const (
	meetingSweepFirst = voicePeerTTL + voiceHeartbeat
	meetingSweepEvery = time.Minute
	// meetingCallGrace is how long past its expiry a live call holds a room.
	// Past it the room goes whatever the call, guests included: a heartbeat
	// any member can keep sending must not pin a room (and a guest posting
	// under the host's key) on every disk for good.
	meetingCallGrace = 24 * time.Hour
)

// runMeetingSweeper runs sweepExpiredMeetings after first and then every
// every, until ctx ends. It used to run once, at startup, so a device left
// running kept an expired room for days while one that restarted lost it at
// once, and nobody was told either way.
func (s *Service) runMeetingSweeper(ctx context.Context, first, every time.Duration) {
	go func() {
		t := time.NewTimer(first)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.sweepExpiredMeetings()
				t.Reset(every)
			}
		}
	}()
}

// sweepExpiredMeetings hard-deletes instant meetings past their expiry, on
// every participant, so nobody accumulates dead rooms. It honours the
// lifetime chosen when the guest link was minted (deleting a room whose link
// is still meant to work for another week is exactly the bug a fixed TTL
// caused), and it does not delete a room while a call is live in it: that room
// goes on the first sweep after the call ends, or meetingCallGrace past its
// expiry if the call has not ended by then.
func (s *Service) sweepExpiredMeetings() {
	now := time.Now()
	type room struct {
		id    string
		exp   time.Time
		chans []string
	}
	s.mu.RLock()
	var expired []room
	for id, g := range s.guilds {
		if g.Kind != "meeting" {
			continue
		}
		if exp := s.meetingExpiryLocked(id); now.After(exp) {
			r := room{id: id, exp: exp}
			for _, c := range g.Channels {
				r.chans = append(r.chans, c.ID)
			}
			expired = append(expired, r)
		}
	}
	s.mu.RUnlock()
	gone := 0
	for _, r := range expired {
		// The check and the mark are one step under meetingGate: a call
		// joined after the check would otherwise lose the room under it.
		s.meetingGate.Lock()
		if now.Before(r.exp.Add(meetingCallGrace)) && s.callLiveIn(r.chans) {
			s.meetingGate.Unlock()
			continue
		}
		if s.meetingClosing == nil {
			s.meetingClosing = map[string]bool{}
		}
		s.meetingClosing[r.id] = true
		s.meetingGate.Unlock()
		if h := testHookSweepDecided.Load(); h != nil {
			(*h)(r.id)
		}
		// The link goes first, while the room's channels are still known,
		// so a guest still on the page is shown out rather than left talking
		// to a room that no longer exists.
		s.dropGuestTokens(r.id)
		if s.deleteGuildLocal(r.id) == nil {
			gone++
			s.forgetEventGuestRoom(r.id)
		}
		s.meetingGate.Lock()
		delete(s.meetingClosing, r.id)
		s.meetingGate.Unlock()
	}
	if gone > 0 {
		s.saveMeetingLife() // prunes the entries of the rooms just deleted
	}
}

// errMeetingClosed refuses a call joined while its expired meeting is being
// swept.
var errMeetingClosed = errors.New("app: this meeting has ended")

// meetingClosingLocked reports whether a call may not be joined in channelID
// because the sweep is deleting its meeting, or already has: the channel is
// no longer known. Caller holds meetingGate.
func (s *Service) meetingClosingLocked(channelID string) bool {
	gid, ok := s.channelGuild(channelID)
	return !ok || s.meetingClosing[gid]
}

// testHookSweepDecided runs after the sweep has decided to delete a room and
// before it does: a test joins the room's call there.
var testHookSweepDecided atomic.Pointer[func(guildID string)]

// forgetEventGuestRoom drops the record of an event whose guest room was
// swept, so opening guest access to the event again mints a new room rather
// than stamping a link for one that is gone. Startup pruned these when the
// sweep ran only at startup (initEventGuests).
func (s *Service) forgetEventGuestRoom(roomID string) {
	s.eventGuestMu.Lock()
	dropped := false
	for id, rec := range s.eventGuests {
		if rec.MeetingGuildID == roomID {
			delete(s.eventGuests, id)
			dropped = true
		}
	}
	s.eventGuestMu.Unlock()
	if dropped {
		s.saveEventGuests()
	}
}

// callLiveIn reports whether a call is live in any of these channels as far
// as this device can tell: it is in the call itself, a browser guest it hosts
// is, or another member's presence was heard within voicePeerTTL.
func (s *Service) callLiveIn(chans []string) bool {
	now := time.Now()
	s.voiceMu.Lock()
	for _, ch := range chans {
		if _, in := s.voiceRooms[ch]; in {
			s.voiceMu.Unlock()
			return true
		}
		for _, at := range s.voicePeers[ch] {
			if now.Sub(at) < voicePeerTTL {
				s.voiceMu.Unlock()
				return true
			}
		}
	}
	s.voiceMu.Unlock()
	s.guestMu.Lock()
	var sessions []*guestSession
	for _, ch := range chans {
		sessions = append(sessions, s.guestSessions[ch]...)
	}
	s.guestMu.Unlock()
	for _, g := range sessions {
		if g.callActive() {
			return true
		}
	}
	return false
}

// Guilds returns the guilds this peer belongs to. Closed DMs stay tracked
// underneath (messages still arrive and reopen them) but are not listed.
func (s *Service) Guilds() []domain.Guild {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.Guild, 0, len(s.guilds))
	for id, g := range s.guilds {
		if s.hiddenDMs[id] {
			continue
		}
		out = append(out, g.Clone())
	}
	return out
}

// GuildLastActivity returns the newest message/update time (UnixNano) across
// all of a guild's channels, or 0 for a silent guild. Drives recency ordering
// of the DM list.
func (s *Service) GuildLastActivity(guildID string) int64 {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var chans []domain.Channel
	if ok {
		chans = append(chans, g.Channels...)
	}
	s.mu.RUnlock()
	ids := make([]string, 0, len(chans))
	for _, c := range chans {
		ids = append(ids, c.ID)
	}
	var newest int64
	for _, t := range s.ChannelsLastActivity(ids) {
		newest = max(newest, t)
	}
	return newest
}

// ChannelsLastActivity is ChannelLastActivity for many channels in one store
// round trip — the sidebar wants every channel of every guild on each refresh.
// A channel the store cannot answer for is absent, which reads as 0.
func (s *Service) ChannelsLastActivity(channelIDs []string) map[string]int64 {
	out, err := s.store.LatestTimestamps(channelIDs)
	if err != nil {
		return map[string]int64{}
	}
	return out
}

// GuildMemberAccounts lists the account fingerprints in a guild's group, our
// own included and each account once however many devices it has, from the
// roster cache the membership checks already keep. ok is false when the
// roster cannot be read. It is the cheap form of GuildMembers for a caller
// that wants people rather than credentials: GuildMembers reloads the whole
// group state on every call.
func (s *Service) GuildMemberAccounts(guildID string) (fingerprints []string, ok bool) {
	c := s.guildMemberSet(guildID)
	if c == nil {
		return nil, false
	}
	return append([]string(nil), c.list...), true
}

// Messages returns stored history for a channel (oldest first). Opening a
// channel also backfills display names from message authors we don't have a
// name for yet, so old history converges the roster and chat onto one name.
func (s *Service) Messages(channelID string, limit int) ([]domain.Message, error) {
	msgs, err := s.store.Messages(channelID, limit)
	if err == nil {
		for _, m := range msgs {
			if m.Kind == "" && m.Name != "" { // only a member's own words carry their name
				s.learnNameHint(accountFingerprintOf(m.Sender), m.Name)
			}
		}
	}
	return msgs, err
}

// UnreadRows is store.UnreadRows (the rows an exact unread count is made of).
func (s *Service) UnreadRows(channelID string, afterNano int64, limit int) ([]domain.Message, error) {
	return s.store.UnreadRows(channelID, afterNano, limit)
}

// UnreadCounts returns the per-channel count of normal messages newer than each
// channel's cursor, without decrypting any bodies.
func (s *Service) UnreadCounts(sinceNano map[string]int64) (map[string]int, error) {
	// Nothing said before the guild arrived on this device is unread here
	// (arrival.go). The caller's map is its own; floor a copy.
	floored := make(map[string]int64, len(sinceNano))
	memo := arrivalMemo{}
	for ch, since := range sinceNano {
		if arrived := s.channelArrivedNano(memo, ch); arrived > since {
			since = arrived
		}
		floored[ch] = since
	}
	sinceNano = floored
	counts, err := s.store.UnreadCounts(sinceNano)
	if err != nil || !s.hasBlocks() {
		return counts, err
	}
	// Someone is blocked, so the cheap count is now a claim the feed will not
	// back up: it counts rows the reader can never be shown, and it cannot be
	// cleared by reading, because there is nothing there to read. Left alone it
	// is a badge that ticks up forever on an empty channel — and the catch-up
	// card reads these numbers directly, with no decrypt pass behind it to
	// correct them, so it would announce new messages that do not exist.
	//
	// Only channels with something to subtract pay for the breakdown, and only
	// while a block list exists at all. One grouped statement covers them all.
	busy := make(map[string]int64, len(counts))
	for ch, n := range counts {
		if n > 0 {
			busy[ch] = sinceNano[ch]
		}
	}
	bySender, err := s.store.UnreadBySenderAll(busy)
	if err != nil {
		return counts, nil
	}
	for ch, rows := range bySender {
		n := counts[ch]
		for _, r := range rows {
			if s.SenderBlocked(r.Sender) {
				n -= r.N
			}
		}
		counts[ch] = max(n, 0)
	}
	return counts, nil
}

// MessagesBefore returns up to limit messages older than beforeNano (oldest
// first) — the older page fetched when the reader scrolls up past the initial
// window.
func (s *Service) MessagesBefore(channelID string, beforeNano int64, limit int) ([]domain.Message, error) {
	msgs, err := s.store.MessagesBefore(channelID, beforeNano, limit)
	if err == nil {
		for _, m := range msgs {
			if m.Kind == "" && m.Name != "" { // only a member's own words carry their name
				s.learnNameHint(accountFingerprintOf(m.Sender), m.Name)
			}
		}
	}
	return msgs, err
}

// MemberCount returns how many members this peer currently sees in a guild's
// MLS group. It reflects the local MLS epoch, so it doubles as a readiness
// signal: once every peer reports the same count, they share an epoch and can
// exchange messages.
func (s *Service) MemberCount(guildID string) (int, error) {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	s.mu.RUnlock()
	if !ok {
		return 0, fmt.Errorf("app: unknown guild %s", guildID)
	}
	members, err := s.mls.Members(s.ctx, g.GroupID)
	if err != nil {
		return 0, err
	}
	return len(members), nil
}

// RenameGuild changes a guild's name (owner only) and syncs it to all members.
func (s *Service) RenameGuild(guildID, name string) error {
	if err := s.mintBarred(guildID); err != nil { // see issueGovOp
		return err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("app: guild name is empty")
	}
	if !s.hasPerm(guildID, PermManageGuild) {
		return fmt.Errorf("app: you don't have permission to manage this guild")
	}
	s.mu.Lock()
	g, ok := s.guilds[guildID]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("app: unknown guild %s", guildID)
	}
	g.Name = name
	groupID := g.GroupID
	guildCopy := g.Clone()
	s.mu.Unlock()

	_ = s.store.SaveGuild(guildCopy)
	s.emitGuildUpdate()

	payload, _ := json.Marshal(guildMeta{Type: "guild_renamed", Name: name})
	if ct, err := s.mls.Encrypt(s.ctx, groupID, payload); err == nil {
		_ = s.ps.Publish(s.ctx, domain.GuildMetaTopicID(groupID), ct)
	}
	s.logGuildOp(guildID, "guild_rename", name)
	return nil
}

// SetGuildProfile updates a guild's name/icon/banner/description and announces
// them to members. Icon/banner are data-URI images (an animated GIF banner just
// works). Requires ManageGuild.
func (s *Service) SetGuildProfile(guildID, name, icon, banner, description string) error {
	if err := s.mintBarred(guildID); err != nil { // see issueGovOp
		return err
	}
	if !s.hasPerm(guildID, PermManageGuild) {
		return fmt.Errorf("app: you don't have permission to manage this guild")
	}
	name = strings.TrimSpace(name)
	if len(description) > 1000 {
		description = description[:1000]
	}
	var err error
	if icon, err = cleanImageURI(icon); err != nil {
		return err
	}
	if banner, err = cleanImageURI(banner); err != nil {
		return err
	}
	// A banner may also be a named preset from the shared library — the same
	// "preset:<id>" form profile banners already travel as, which is a dozen
	// bytes on the guild-meta topic instead of a quarter-megabyte image, and
	// which animates because it is drawn rather than decoded. The id charset is
	// deliberately narrow: this string reaches a CSS context in the client, so
	// nothing that could carry a quote or a url() gets through. An id the client
	// does not recognise simply renders as no banner.
	if banner != "" && strings.HasPrefix(banner, presetPrefix) {
		if !validPresetID(strings.TrimPrefix(banner, presetPrefix)) {
			return fmt.Errorf("app: banner preset id must be 1–32 chars of a-z, 0-9 or -")
		}
	} else if banner != "" && !validImageDataURI(banner, maxGuildImageBytes) {
		// A PREFIX check is not enough, and this is not hypothetical: the client
		// used to build an unquoted CSS url() out of this value, so a string
		// beginning "data:image/" and continuing ");background:url(http://…"
		// escaped the declaration and made every member who opened the guild
		// fetch a remote asset — an IP disclosure to whoever set the banner.
		// validImageDataURI demands the WHOLE string be a base64 raster URI, and
		// the renderer now vets it again. Both, deliberately.
		return fmt.Errorf("app: banner must be a png/jpeg/gif/webp data URI or a preset")
	}
	if icon != "" && !validImageDataURI(icon, maxGuildImageBytes) {
		return fmt.Errorf("app: icon must be a png/jpeg/gif/webp data URI")
	}
	s.mu.Lock()
	g, ok := s.guilds[guildID]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("app: unknown guild %s", guildID)
	}
	renamed := name != "" && name != g.Name
	if name != "" {
		g.Name = name
	}
	g.Icon, g.Banner, g.Description = icon, banner, description
	groupID := g.GroupID
	guildCopy := g.Clone()
	s.mu.Unlock()

	_ = s.store.SaveGuild(guildCopy)
	s.emitGuildUpdate()
	s.publishMeta(groupID, guildMeta{
		Type: "guild_profile", Name: guildCopy.Name,
		GuildIcon: icon, GuildBanner: banner, GuildDescription: description,
	})
	// Only the NAME goes in the log. This panel also carries the icon, the
	// banner and the blurb, and a row every time somebody tries a new banner is
	// noise in a screen whose value is that everything in it matters.
	if renamed {
		s.logGuildOp(guildID, "guild_rename", name)
	}
	return nil
}

// maxGuildImageBytes caps a guild icon/banner data URI so it stays under the
// gossipsub frame limit (banners are downscaled client-side).
const maxGuildImageBytes = 512 << 10 // 512 KiB

// LeaveGuild removes a guild from this peer locally. (A local action — other
// members keep the guild.) A 1:1 DM (including Notes) is special-cased,
// "Closing" it only hides the conversation — membership,
// subscriptions, and history stay intact, and it reopens (history and all)
// when either side messages again. Destroying the group here is what used to
// strand the other side typing into a conversation we could no longer see.
// Group DMs and guilds keep the hard behavior: stop tracking, delete local data.
func (s *Service) LeaveGuild(guildID string) error {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	isDM := ok && g.Kind == "dm"
	s.mu.RUnlock()
	if !ok {
		return fmt.Errorf("app: unknown guild %s", guildID)
	}
	if isDM && !s.isGroupDM(guildID) {
		// 1:1 (or membership unresolvable — hiding is the safe default: it never
		// destroys history, and a mistaken hide of a group merely resurfaces it
		// on the next message).
		s.hideDM(guildID)
		return nil
	}
	if isDM {
		// Say so before going: a group DM left in silence kept the leaver on
		// everyone's list, and kept encrypting to them. Best effort — an older
		// member ignores the word, and one offline right now does not hear it.
		s.publishMeta(g.GroupID, guildMeta{Type: "member_left", Fingerprint: s.id.Fingerprint()})
	}
	if !isDM && g.Kind == "" && s.EvictedFrom(guildID) == "" {
		first := ""
		if len(g.Channels) > 0 {
			first = g.Channels[0].ID
		}
		s.announceLeave(guildID, g.GroupID, first)
	}
	return s.deleteGuildLocal(guildID)
}

// IsGroupDM reports whether guildID is a direct conversation with more than
// two people in it, counting invitees not yet in, as isGroupDM counts them. A
// guild is never one. The bot API labels its events with it, so a script can
// tell a group DM from a private one, and so it errs the other way from
// isGroupDM: a direct conversation whose membership cannot be read is called
// a group, since calling a group private is the mistake a reader acts on.
func (s *Service) IsGroupDM(guildID string) bool {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	s.mu.RUnlock()
	if !ok || (g.Kind != "dm" && g.Kind != "group") {
		return false
	}
	others, resolved := s.dmOtherAccounts(g.GroupID)
	if !resolved {
		return true
	}
	people := map[string]bool{}
	for _, f := range others {
		people[f] = true
	}
	for _, f := range s.PendingDMInvitees(guildID) {
		people[f] = true
	}
	return len(people) > 1
}

// isGroupDM reports whether a DM has (or is gathering, counting pending
// invitees) more than one other person — accounts, not device leaves. When
// membership can't be resolved it answers false, which steers LeaveGuild to
// the non-destructive hide path.
func (s *Service) isGroupDM(guildID string) bool {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	if ok {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if !ok {
		return false
	}
	others, resolved := s.dmOtherAccounts(groupID)
	if !resolved {
		return false
	}
	people := map[string]bool{}
	for _, f := range others {
		people[f] = true
	}
	for _, f := range s.PendingDMInvitees(guildID) {
		people[f] = true
	}
	return len(people) > 1
}

// deleteGuildLocal is the hard removal: stop tracking the guild, go quiet on
// its topics, and delete its stored data (and any DM bookkeeping for it).
// Membership itself is untouched — no MLS remove/commit — because a silent
// leaf harms nobody, while a leave that mutated group crypto would put this
// path inside the comms-critical zone for no user-visible gain.
func (s *Service) deleteGuildLocal(guildID string) error {
	s.mu.Lock()
	g, ok := s.guilds[guildID]
	var chIDs []string
	var groupID []byte
	if ok {
		groupID = g.GroupID
		for _, c := range g.Channels {
			delete(s.channelToGuild, c.ID)
			chIDs = append(chIDs, c.ID)
		}
		delete(s.guilds, guildID)
		delete(s.ownerUnverified, guildID)
		delete(s.hiddenDMs, guildID)
		delete(s.dmPeers, guildID)
	}
	s.mu.Unlock()
	_ = s.store.DeleteReadState(chIDs)
	s.dropChatPrefs(append(chIDs, guildPrefKey(guildID)))
	s.forgetGuildChannelSecrets(guildID)
	s.forgetOwnerPins(guildID)
	if !ok {
		return fmt.Errorf("app: unknown guild %s", guildID)
	}
	// Tombstone BEFORE deleting the data: leaving is an intent, not just a
	// cleanup, and every automatic adoption path (a linked device's hello
	// offer, a re-link handover, a contact's pushed invite, the startup load)
	// consults this row to refuse the re-add. Written first so a crash between
	// the two writes errs on the side of staying gone — the reverse order
	// would recreate the reported bug in the crash window. An explicit
	// user-driven JoinViaInvite clears it (see there).
	_ = s.store.MarkGuildLeft(guildID)
	// Go quiet: unwind the subscriptions trackGuild opened, so a left guild's
	// frames stop arriving at all instead of being decrypted and dropped.
	s.untrackGuildTopics(groupID, chIDs)
	s.dmInviteMu.Lock()
	delete(s.pendingDMInvites, guildID)
	delete(s.linkDMs, guildID)
	delete(s.openDMs, guildID)
	s.dmInviteMu.Unlock()
	s.persistDMState()
	_ = s.store.DeleteGuild(guildID)
	s.forgetHistoryState(guildID)
	s.bridgePolicies.drop(guildID)
	s.reapOrphanFiles()
	// The arrival floor goes with the history it was floored under. It is
	// written once per guild, so a stamp that outlived the leave would floor a
	// later rejoin at the FIRST arrival, and everything said between the two
	// would come back on the rejoin's catch-up as unread news.
	s.forgetGuildArrival(guildID)
	// The owner's notes of declined requests go with the guild too.
	_ = s.store.SetSetting(declineNotesKey(guildID), "")
	s.emitGuildUpdate()
	return nil
}

// untrackGuildTopics unwinds, symmetrically, everything trackGuild (and
// watchVoice via trackGuild) subscribed for a guild: control, guild-meta, and
// each channel's message/typing/voice topics. Called only from
// deleteGuildLocal, after the guild has already been dropped from s.guilds.
func (s *Service) untrackGuildTopics(groupID []byte, chIDs []string) {
	s.offgrid.Forget(groupID)
	s.ps.Unsubscribe(domain.ControlTopicID(groupID))
	s.ps.Unsubscribe(domain.GuildMetaTopicID(groupID))
	for _, ch := range chIDs {
		// If the user was IN this room's call, stop the heartbeat goroutine.
		// The departure announce inside LeaveVoice needs channelToGuild, which
		// is already gone — acceptable: peers age us out of the roster, and a
		// guild we are leaving is not owed a goodbye frame.
		_ = s.LeaveVoice(ch)
		s.ps.Unsubscribe(domain.TopicID(groupID, ch))
		s.ps.Unsubscribe(domain.TypingTopicID(groupID, ch))
		s.voiceMu.Lock()
		watched := s.voiceWatched[ch]
		delete(s.voiceWatched, ch) // so a re-join's watchVoice re-subscribes
		s.voiceMu.Unlock()
		if watched {
			s.ps.Unsubscribe(domain.VoiceTopicID(groupID, ch))
		}
	}
}

// ErrRosterUnavailable means a guild is on disk but its MLS group state is not:
// the row, its channels and every message in it are readable from SQL, and the
// one thing that cannot be answered is who is in it.
//
// It is a SEPARATE error from "unknown guild" because the two want opposite
// treatment. An unknown guild is a bug in the caller. This is a repairable
// local gap — the group state comes back the moment a member syncs to us — and
// the guild stays perfectly usable in the meantime. Every caller that treats
// the two alike turns a missing member panel into a dead account.
var ErrRosterUnavailable = errors.New("app: this guild's membership is not readable on this device yet")

// GuildMembers returns the account public keys of a guild's current members.
//
// A guild whose group state is missing reports ErrRosterUnavailable rather than
// the MLS layer's own words. Callers must not take it as fatal: see
// rosterUnavailable in service.go for how the pairing comes apart in the first
// place, and why an unlock has to survive it.
func (s *Service) GuildMembers(guildID string) ([][]byte, error) {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	s.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("app: unknown guild %s", guildID)
	}
	members, err := s.mls.Members(s.ctx, g.GroupID)
	if err != nil && rosterUnavailable(err) {
		return nil, fmt.Errorf("%w (%s)", ErrRosterUnavailable, g.Name)
	}
	return members, err
}

// IsOwner reports whether this peer is the guild's CURRENT owner — the
// founding key only until a transfer_owner op moves the crown (govstate.go).
func (s *Service) IsOwner(guildID string) bool {
	return s.IsGuildOwner(guildID, s.id.Fingerprint())
}

// GuildOwnerFingerprint is the account fingerprint of a guild's CURRENT owner.
// Used to authenticate relayed guest messages: a "guest" message is only
// genuine if the meeting's OWNER (the host running the guest gateway) signed it.
func (s *Service) GuildOwnerFingerprint(guildID string) string {
	return s.effectiveOwner(guildID)
}

// RemoveMember evicts a member from a guild. The caller must be the owner or
// hold the manage-members permission; the resulting MLS commit is published to
// the control topic so remaining members re-key, and honest peers accept it
// because the committer-authority gate recognizes the same authorization.
func (s *Service) RemoveMember(guildID string, memberCredential []byte) error {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	s.mu.RUnlock()
	if !ok {
		return fmt.Errorf("app: unknown guild %s", guildID)
	}
	if !s.canManageMembers(guildID) {
		return fmt.Errorf("app: you don't have permission to remove members")
	}
	if err := s.mintBarred(guildID); err != nil {
		return err
	}
	// Compare on the account fingerprint so a device leaf is recognized as its
	// account (owner protection and self-check must hold across all of an
	// account's devices) — against the EFFECTIVE owner, so a transferred crown
	// protects its new head and stops shielding the old one.
	if accountFingerprintOf(memberCredential) == s.effectiveOwner(guildID) {
		return fmt.Errorf("app: the owner cannot be removed")
	}
	if bytes.Equal(accountKeyOf(memberCredential), s.PublicKey()) {
		return fmt.Errorf("app: use Leave to remove yourself")
	}
	commit, err := s.mls.Remove(s.ctx, g.GroupID, memberCredential)
	if err != nil {
		return err
	}
	s.logCommit(g.GroupID, commit)
	return s.ps.Publish(s.ctx, domain.ControlTopicID(g.GroupID), commit)
}

// AddMember drops a VERIFIED contact straight into a guild — the thing you can
// already do with a DM, and there was never a reason servers couldn't do it too.
// It mints an invite and pushes it to them over the same channel a DM invite
// uses; their client auto-accepts only because they verified US (see
// isVerifiedGuildInvite). Both halves are required: we must be allowed to invite
// here, and they must have verified us. Anyone else still needs a code.
func (s *Service) AddMember(guildID, fingerprint string) error {
	if fingerprint == "" {
		return fmt.Errorf("app: no contact given")
	}
	if !s.canManageMembers(guildID) {
		return fmt.Errorf("app: you don't have permission to invite people here")
	}
	if !s.VerifiedFingerprints()[fingerprint] {
		return fmt.Errorf("app: verify this contact first — only verified contacts can be added directly")
	}
	if s.guildHasMember(guildID, fingerprint) {
		return fmt.Errorf("app: they're already in this guild")
	}
	if s.isBanned(guildID, fingerprint) {
		return fmt.Errorf("app: they're banned from this guild — lift the ban first")
	}
	// Naming someone specifically IS the deliberate re-invite, so it lifts a
	// standing kick on the way past. Without this the owner would add a contact,
	// watch the invite go out, and then watch their own admission gate turn it
	// away on a decision they had just overruled.
	if s.isRemoved(guildID, fingerprint) {
		if err := s.ReadmitMember(guildID, fingerprint); err != nil {
			return err
		}
	}
	// A group DM gathers people the way it was created: a DM invite the
	// invitee's client redeems by itself (handleDMInvite), queued until they
	// are reachable. The guild invite below is a prompt for joining a guild —
	// a group DM offered that way never appeared anywhere for the person
	// added, while this call reported success.
	s.mu.RLock()
	g, isGuild := s.guilds[guildID]
	isDM := isGuild && g.Kind == "dm"
	s.mu.RUnlock()
	if isDM {
		if n, _ := s.MemberCount(guildID); n+len(s.PendingDMInvitees(guildID)) >= groupDMMax+1 {
			return fmt.Errorf("app: a group DM tops out at %d people", groupDMMax)
		}
		s.queueDMInvite(guildID, fingerprint)
		// No longer a 1:1: the record of whom it was opened with would name
		// the group after that one person once nobody else is seated.
		s.forgetDMPeer(guildID)
		s.emitGuildUpdate()
		return nil
	}
	// Remember the invite so we can re-push it when they come online. They do
	// not show in the roster until they accept — membership is the join, not
	// the offer. The 1:1 with them records the offer as bookkeeping.
	s.addPending(guildID, fingerprint)
	code := ""
	name := ""
	s.mu.RLock()
	if g, ok := s.guilds[guildID]; ok {
		name = g.Name
	}
	s.mu.RUnlock()
	if c, err := s.InviteCode(guildID); err == nil {
		code = c
		if pid, ok := s.peerForFingerprint(fingerprint); ok {
			s.pushGuildInvite(pid, code, name)
		}
	}
	s.noteInviteOffered(guildID, fingerprint, code)
	s.emitGuildUpdate()
	return nil
}

// InviteCode returns a shareable invite string for a guild this peer owns.
func (s *Service) InviteCode(guildID string) (string, error) {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	s.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("app: unknown guild %s", guildID)
	}
	// Only an authorized committer can actually admit a joiner: a code minted by a
	// member without ManageMembers would advance that member onto a private epoch
	// fork the moment it's redeemed (honest peers drop the unauthorized commit).
	// Refuse to hand out a code we can't honor.
	if !s.canManageMembers(guildID) {
		return "", fmt.Errorf("app: you don't have permission to invite members to this guild")
	}

	ai := s.host.AddrInfo()
	// Relay "circuit" addresses let a joiner behind a different NAT reach us
	// THROUGH the relay when our own addresses are undialable; codeAddrs adds
	// one per reservation we actually hold.
	bootstrap := LoadNetConfig(s.dataDir).Bootstrap
	addrs := codeAddrs(ai.Addrs, bootstrap)
	return encodeInviteCode(inviteCode{
		GuildID:   g.ID,
		GuildName: g.Name,
		OwnerID:   ai.ID.String(),
		OwnerAddr: addrs,
		// Embed our rendezvous nodes so the joiner is configured by the code
		// alone — one paste connects them to the same network.
		Bootstrap: bootstrap,
	}), nil
}

// ShareableInviteCode is InviteCode for a code a person will hand to someone
// else. Notes is one person's scratchpad and a 1:1 is two people's: a code for
// either let whoever held it join and read what was there, and turned the
// owner's Notes into a group they no longer had. The core's own uses of
// InviteCode (a DM inviting its other half, a linked device adopting Notes)
// stay as they are; people join a DM through AddMember, which makes it a group.
func (s *Service) ShareableInviteCode(guildID string) (string, error) {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var gc domain.Guild
	if ok {
		gc = g.Clone()
	}
	s.mu.RUnlock()
	if ok && gc.Kind == "dm" && (isNotesGuild(gc, s.PublicKey()) || !s.isGroupDM(guildID)) {
		return "", fmt.Errorf("app: Notes and one-to-one conversations can't be shared with an invite code")
	}
	code, err := s.InviteCode(guildID)
	if err == nil && ok && gc.Kind == "dm" {
		// A group DM shared on purpose: a code for it is the same guild as
		// the one-use link it may have started as, and must admit people.
		s.openLinkDM(guildID)
	}
	return code, err
}

// JoinViaInvite redeems an invite code: it contacts the owner, exchanges an MLS
// KeyPackage for a Welcome, joins the group, and subscribes to guild topics.
// offerAfter tells this account's other devices about a guild we just gained, so
// they are not stuck with whatever existed the moment they were linked.
func (s *Service) offerAfter(g domain.Guild, err error) (domain.Guild, error) {
	if err == nil {
		go s.regreetOwnDevices()
	}
	return g, err
}

// JoinViaInvite is the USER-INITIATED entry point: a human pasted this code
// (or clicked accept on a request). That is why it may lift a leave-tombstone
// where the automatic paths (joinOfferedInvite, JoinLinkedInvite, a pushed
// invite) must honour it — the human just said "I want back in", and it is the
// only voice allowed to override an earlier "get me out".
func (s *Service) JoinViaInvite(code string) (domain.Guild, error) {
	return s.joinViaInvite(code, nil)
}

// errNotAutoCode: a path that redeems a code on its own and undoes what it
// was not promised takes only a plain invite code (see joinFresh).
var errNotAutoCode = errors.New("app: not a plain invite code")

// joinFresh is JoinViaInvite for a path that redeems a code on its own (a
// pushed DM invite, a message request, a contact answer) and may undo the
// result: fresh reports whether this call created the membership, decided
// under the guild's join claim so that a join the user made at the same
// moment is never taken for this one. Only a plain invite code is taken;
// a personal invite (CP1) is refused, since nothing that arrives this way
// is one.
func (s *Service) joinFresh(code string) (g domain.Guild, fresh bool, err error) {
	if isPersonalInvite(code) {
		return domain.Guild{}, false, errNotAutoCode
	}
	g, err = s.joinViaInvite(code, &fresh)
	return g, fresh, err
}

func (s *Service) joinViaInvite(code string, fresh *bool) (domain.Guild, error) {
	// A personal invite, as a code or as either spelling of its link.
	if isPersonalInvite(code) {
		return s.JoinPersonalInvite(code)
	}
	ic, err := decodeInviteCode(strings.TrimSpace(code))
	if err != nil {
		return domain.Guild{}, err
	}
	// A guild id of any other shape than the one every client mints is
	// refused, unless it names a guild already on this device: nothing
	// that is already here may become unreachable.
	if !s.admitsInviteGuild(ic.GuildID) {
		return domain.Guild{}, errors.New("app: bad invite code")
	}
	// Cleared even if the join then fails (owner offline): the intent stands,
	// and a half-lifted state would leave the user unable to be re-offered the
	// guild they are actively trying to re-enter.
	_ = s.store.ClearGuildLeft(ic.GuildID)
	// One join per guild at a time: a concurrent duplicate reads to the owner
	// as a stale retry, which REMOVES our live leaf and re-adds it — two
	// epoch-advancing commits every member must gaplessly apply for nothing.
	// An explicit call for a guild we already hold is still served (it is the
	// owner's job to judge it — refuse a ban, re-admit a kick, re-add a
	// stranded leaf); the automatic hello path uses joinOfferedInvite, which
	// declines the redundant case entirely.
	release := s.claimJoin(ic.GuildID)
	defer release()
	if fresh != nil {
		s.mu.RLock()
		_, held := s.guilds[ic.GuildID]
		s.mu.RUnlock()
		*fresh = !held
	}
	// Believing we are a healthy member is not knowing it: a ban or kick lands
	// on our device only when its commit or op arrives, and a code pasted in
	// between used to be told "joined" while the guild had already put us out.
	// So we still ask, but as a probe: a committer that holds our leaf answers
	// "already a member" without a commit (asking as a plain join removed our
	// live leaf, re-added it, and posted a second "has joined the guild"), and
	// one that has us banned or removed says so.
	if g, ok := s.healthyMembership(ic.GuildID); ok {
		return s.redeemInvite(ic, &g)
	}
	// A bot invite carries its token to the owner's device (botinvite.go).
	if tok := botInviteToken(strings.TrimSpace(code)); tok != "" {
		var block *personalBlock
		return s.redeemInviteBody(ic, nil, nil, &block, tok)
	}
	return s.joinViaInviteLocked(ic)
}

// healthyMembership returns the guild when this device is a seated, readable
// member of it with nothing for a committer to repair.
func (s *Service) healthyMembership(guildID string) (domain.Guild, bool) {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var gc domain.Guild
	if ok {
		gc = g.Clone()
	}
	s.mu.RUnlock()
	if !ok || s.EvictedFrom(guildID) != "" || s.OutOfSync(guildID) {
		return domain.Guild{}, false
	}
	if !s.guildHasMember(guildID, s.id.Fingerprint()) {
		return domain.Guild{}, false
	}
	return gc, true
}

// joinOfferedInvite redeems a code offered by one of our own devices, joining
// only if this device is not already a healthy member. The check runs INSIDE
// the per-guild join lock: the link flow's startup redemption and the first
// hello's offer race each other with the same codes, and the loser of that
// race must become a no-op, not a duplicate join request (see JoinViaInvite
// for what a duplicate costs — and it used to be worse: each redundant join
// re-greeted our devices, which offered the codes again, a self-sustaining
// re-join loop that churned the guild epoch several times a second and
// stranded every member who dropped one commit frame).
func (s *Service) joinOfferedInvite(code string) {
	_ = s.joinOfferedInviteErr(code)
}

// joinOfferedInviteErr is joinOfferedInvite that returns why a join that was
// attempted failed. nil when the guild was joined, was already held, or was
// declined here without asking anyone (a leave-tombstone, a malformed code).
func (s *Service) joinOfferedInviteErr(code string) error {
	ic, err := decodeInviteCode(strings.TrimSpace(code))
	if err != nil || !s.admitsInviteGuild(ic.GuildID) {
		return nil
	}
	// Leave-tombstone veto, enforced RECEIVE-side: this path runs on nothing
	// but another device's say-so, and a guild the user deliberately left must
	// not ride back in on it. Only the user's own JoinViaInvite clears the
	// tombstone.
	if s.store.GuildIsLeft(ic.GuildID) {
		s.noteOfferedRetry(ic.GuildID, "")
		return nil
	}
	s.noteNotesOffer(code, ic)
	release := s.claimJoin(ic.GuildID)
	defer release()
	s.mu.RLock()
	_, already := s.guilds[ic.GuildID]
	s.mu.RUnlock()
	if already && s.guildHasMember(ic.GuildID, s.id.Fingerprint()) {
		s.noteOfferedRetry(ic.GuildID, "")
		return nil
	}
	_, err = s.joinViaInviteLocked(ic)
	// A failure here used to be the end of it. The offer arrives once per
	// connection to our other device, and that connection usually outlives
	// the reason the join failed (the owner was offline, or answered "catching
	// up", or the connection to them dropped mid-request), so a guild joined on
	// one device stayed missing from the other until one of them restarted.
	if err != nil && offeredJoinWorthRetrying(err) {
		s.noteOfferedRetry(ic.GuildID, code)
	} else {
		s.noteOfferedRetry(ic.GuildID, "")
	}
	return err
}

// offeredJoinWorthRetrying separates a join that may well work later from a
// refusal that will not change by asking again (banned, removed, not allowed).
// Only one refusal is temporary: an owner catching up on its own group state.
func offeredJoinWorthRetrying(err error) bool {
	msg := err.Error()
	if !strings.Contains(msg, "invite rejected") {
		return true
	}
	return strings.Contains(msg, "catching up")
}

// noteOfferedRetry records (code != "") or forgets (code == "") the offered
// code to try again for a guild.
func (s *Service) noteOfferedRetry(guildID, code string) {
	s.joiningMu.Lock()
	defer s.joiningMu.Unlock()
	if code == "" {
		delete(s.offeredRetry, guildID)
		return
	}
	if s.offeredRetry == nil {
		s.offeredRetry = map[string]string{}
	}
	s.offeredRetry[guildID] = code
}

// retryOfferedInvites tries again every offered code that failed for a reason
// that may since have gone away. Runs on the heal tick, in the background: a
// join to an owner who is still unreachable can take the full dial timeout,
// and the heal loop has other work. One pass at a time.
func (s *Service) retryOfferedInvites() {
	if !s.offeredRetrying.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer s.offeredRetrying.Store(false)
		s.retryOfferedInvitesNow()
	}()
}

func (s *Service) retryOfferedInvitesNow() {
	s.joiningMu.Lock()
	codes := make([]string, 0, len(s.offeredRetry))
	for _, c := range s.offeredRetry {
		codes = append(codes, c)
	}
	s.joiningMu.Unlock()
	for _, c := range codes {
		s.joinOfferedInvite(c)
	}
}

// JoinLinkedInvite redeems one of the invite codes a device-link handover
// carries (bridge.RedeemLinkCode). It is AUTOMATIC adoption — the user linked
// a device, they did not name any guild — so unlike JoinViaInvite it honours
// the leave-tombstone: a re-link of a device that still holds a guild the user
// deleted must not resurrect it. Errors are deliberately swallowed, matching
// the handover's best-effort contract (history converges via sync anyway).
func (s *Service) JoinLinkedInvite(code string) {
	s.joinOfferedInvite(code)
}

// joinViaInviteLocked is the join proper; the caller holds the guild's join
// lock (claimJoin).
func (s *Service) joinViaInviteLocked(ic inviteCode) (domain.Guild, error) {
	return s.redeemInvite(ic, nil)
}

// redeemInvite asks the code's inviter to admit us. held is the guild when
// this device believes it is already a healthy member: the request then goes
// as a Probe, and every answer that is not a verdict about us (unreachable,
// "catching up", "not authorized", unknown guild) leaves us holding what we
// held. Caller holds the guild's join lock.
func (s *Service) redeemInvite(ic inviteCode, held *domain.Guild) (domain.Guild, error) {
	g, _, err := s.redeemInviteAs(ic, held, nil)
	return g, err
}

// redeemInviteAs is redeemInvite carrying a personal invite's redemption,
// and returning what the host said about the persona.
func (s *Service) redeemInviteAs(ic inviteCode, held *domain.Guild, pers *personalRequest) (domain.Guild, *personalBlock, error) {
	var block *personalBlock
	g, err := s.redeemInviteBody(ic, held, pers, &block, "")
	return g, block, err
}

func (s *Service) redeemInviteBody(ic inviteCode, held *domain.Guild, pers *personalRequest, blockOut **personalBlock, botToken string) (domain.Guild, error) {
	// Every join path ends here, so the guild id is checked here too (a held
	// or already-known guild is always admitted; see admitsInviteGuild).
	if held == nil && !s.admitsInviteGuild(ic.GuildID) {
		return domain.Guild{}, errors.New("app: bad invite code")
	}
	probe := held != nil
	// Adopt any rendezvous nodes carried by the invite: persist them for future
	// restarts (DHT bootstrap) and connect to them right now so relayed dials
	// to a NAT'd owner can resolve during this session.
	if len(ic.Bootstrap) > 0 {
		s.adoptBootstrap(ic.Bootstrap)
	}

	owner, err := ownerAddrInfo(ic)
	if err != nil {
		return domain.Guild{}, err
	}

	kp, err := s.mls.KeyPackage(s.ctx)
	if err != nil {
		return domain.Guild{}, fmt.Errorf("app: build key package: %w", err)
	}
	reqBytes, _ := json.Marshal(inviteRequest{
		GuildID: ic.GuildID, KeyPackage: kp, Credential: s.myCredential,
		Profile: s.selfWireProfile(), Probe: probe, Personal: pers, BotToken: botToken,
	})

	// Generous timeout: a relayed/hole-punched dial to a NAT'd owner can take a
	// few seconds to establish.
	dialCtx, cancel := context.WithTimeout(s.ctx, 40*time.Second)
	defer cancel()
	respBytes, err := s.host.RequestInvite(dialCtx, owner, reqBytes)
	if err != nil {
		if probe {
			return *held, nil
		}
		if pers != nil {
			// A personal invite waits for its host (pinvite_retry.go).
			return domain.Guild{}, fmt.Errorf("%w: %v", errPinvHostUnreachable, err)
		}
		return domain.Guild{}, err
	}
	var resp inviteResponse
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		if probe {
			return *held, nil
		}
		return domain.Guild{}, fmt.Errorf("app: bad invite response: %w", err)
	}
	if probe && resp.Member && resp.Error == "" {
		return *held, nil
	}
	if resp.Error != "" {
		verdict := isEvictionRefusal(resp.Error)
		if probe && !verdict {
			return *held, nil
		}
		// A refusal that names moderation is also the guild telling us where we
		// stand, so record it: pasting the code again is exactly what someone
		// does when the app has not said why nothing works.
		s.noteEvictionRefusal(ic.GuildID, resp.Error)
		return domain.Guild{}, fmt.Errorf("app: invite rejected: %s", resp.Error)
	}
	if probe && len(resp.Welcome) == 0 {
		return *held, nil
	}
	if pers != nil {
		// What the host says about the persona is checked before anything is
		// joined: an answer this device cannot read joins nothing.
		if resp.Personal != nil {
			if err := resp.Personal.check(pers.IID); err != nil {
				return domain.Guild{}, err
			}
		}
		*blockOut = resp.Personal
	}
	if probe {
		// A Welcome in reply to a probe means the committer re-seated us: an
		// older build that does not know the probe (it has already removed our
		// leaf and re-added it, two commits nothing can take back now), or one
		// whose tree did not hold our leaf. Either way our old leaf may be gone,
		// so the Welcome must be joined exactly as a join's would be; all that
		// is spared is the second "has joined the guild", since we were in the
		// guild as far as we knew a moment ago.
		log.Printf("concord/app: guild %s: the inviter re-seated us in reply to a membership probe", ic.GuildID)
	}

	// The record the inviter sends must be the guild the code names, and its
	// channels and categories must be well formed (sanitizeChannelRefs).
	if resp.Guild.ID != ic.GuildID {
		return domain.Guild{}, fmt.Errorf("app: invite answered with a different guild")
	}
	// A record shaped as this account's Notes comes only from one of this
	// account's own devices.
	if isNotesGuild(resp.Guild, s.PublicKey()) && (!s.ownDevice(owner.ID) || s.revocationFor(owner.ID) != nil) {
		return domain.Guild{}, fmt.Errorf("app: invite answered with this account's Notes by a device that is not this account's")
	}
	sanitizeGuildRecord(&resp.Guild)
	// And the group. The join lands only in the group named here, checked
	// inside the join before anything is stored (founderpin.go joinWant):
	//   - a device that already holds the guild requires its own group, and
	//     keeps its own record whole; only the welcome is taken;
	//   - a guild with a founder-scheme group id must name, as owner, the key
	//     its group id was derived from;
	//   - a device that holds a record for the guild but is not seated (out of
	//     sync, removed, without a leaf) keeps a founder-scheme group, and the
	//     answer must name that group's founder;
	//   - a guild from before the scheme must be joined in the group its
	//     record names.
	var stored *domain.Guild
	if held == nil {
		s.mu.RLock()
		if cur, ok := s.guilds[ic.GuildID]; ok {
			c := cur.Clone()
			stored = &c
		}
		s.mu.RUnlock()
	}
	want, err := joinWant(ic.GuildID, resp.Guild, held, stored)
	if err != nil {
		return domain.Guild{}, err
	}
	if _, err := s.mls.JoinAs(s.ctx, resp.Welcome, want); err != nil {
		if errors.Is(err, mls.ErrWrongGroup) {
			return domain.Guild{}, errInviteMismatch
		}
		return domain.Guild{}, fmt.Errorf("app: join group: %w", err)
	}
	if probe {
		// The device's own record as it stands now, not as it was read before
		// the round trip, so an update that landed meanwhile is kept.
		resp.Guild = held.Clone()
		s.mu.RLock()
		if cur, ok := s.guilds[ic.GuildID]; ok && bytes.Equal(cur.GroupID, want) {
			resp.Guild = cur.Clone()
		}
		s.mu.RUnlock()
	} else {
		resp.Guild.GroupID = append([]byte(nil), want...)
	}
	// Seated again — by a committer that consulted the same governance log that
	// put us out, so this is the one event that lifts the terminal state.
	s.clearEvicted(ic.GuildID)
	// The join replaced the group state an owner's device was taken out of.
	s.clearTakenOut(ic.GuildID)
	// A welcome installs a fresh roster (this may be a REJOIN, so a cached one
	// from the previous membership could still be sitting there).
	s.forgetMemberSet(ic.GuildID)
	if err := s.store.SaveGuild(resp.Guild); err != nil {
		return domain.Guild{}, err
	}
	// Until a catch-up has run to the end, an empty channel is one whose
	// history has not arrived, not one where nothing was said (histsync.go).
	// Set before the guild is tracked, so no catch-up can finish ahead of it;
	// not for a device that already held the guild and its history.
	if held == nil {
		s.markHistoryPending(resp.Guild.ID)
	}
	g := resp.Guild
	s.trackGuild(&g)
	// The record just saved was checked against its group; the audit settles
	// any owner-unverified state left from before.
	s.auditFounder(g.ID)
	// Adopt the member roster carried by the response so real names show
	// immediately, without waiting for gossip announces.
	for fpr, p := range resp.Profiles {
		s.learnProfile(fpr, p)
	}
	for i, c := range resp.Categories {
		if i == maxJoinCategories {
			break
		}
		if acceptableCategory(c) {
			c.GuildID = g.ID
			_ = s.store.SaveCategory(c)
		}
	}
	// Keep the owner connection alive so presence and gossipsub keep flowing.
	s.host.Protect(owner.ID)
	// We are members now, which is what makes these peers worth caching — the
	// connection callback ran before that was true. See rememberMembers.
	s.rememberMembers()
	// There is a room full of people we have never met and a discovery loop
	// that may have spent the last idle hour backing off to its slowest
	// cadence. Nothing about that backoff was wrong, and none of it applies any
	// more: joining is the moment a search is most likely to find somebody.
	s.host.KickDiscovery()
	// Pull channel history from the owner right away (the peer-connect sync
	// trigger fired before we joined, so it skipped this guild).
	go s.syncGuildFromPeer(g.ID, owner.ID)
	// Tell existing members our display name (and learn theirs in reply).
	// Forced: on a REJOIN this process may still remember announcing to this
	// guild before we left, and the members who are here now have heard nothing.
	s.announceProfileForce(g.ID)
	// Announce arrival with a system message — but only for a genuine first join.
	// When this is an additional DEVICE of an account already in the guild (device
	// linking), the account has another leaf here already, so stay quiet rather
	// than posting a bogus "joined the guild" for a member who never left.
	if !probe && len(g.Channels) > 0 && s.accountLeafCount(g.GroupID) <= 1 {
		if line := joinSystemLine(g); line != "" {
			s.sendSystem(g.Channels[0].ID, line)
		}
	}
	return s.offerAfter(g, nil)
}

// claimJoin takes the per-guild join lock, returning the release. It is what
// keeps two overlapping redemptions of the same invite code (paste + hello
// offer + link redeem) from turning into duplicate join requests at the owner.
func (s *Service) claimJoin(guildID string) func() {
	s.joiningMu.Lock()
	if s.joining == nil {
		s.joining = map[string]*sync.Mutex{}
	}
	m, ok := s.joining[guildID]
	if !ok {
		m = &sync.Mutex{}
		s.joining[guildID] = m
	}
	s.joiningMu.Unlock()
	m.Lock()
	return m.Unlock
}

// accountLeafCount returns how many MLS leaves in a group belong to THIS account
// (>1 means this install's account already has another device in the group).
func (s *Service) accountLeafCount(groupID []byte) int {
	own, _, err := s.ownDeviceLeaves(groupID)
	if err != nil {
		return 0
	}
	return len(own)
}

// handleInviteRequest is the owner side of the join handshake: it adds the
// requester to the MLS group, publishes the resulting commit to existing
// members via the control topic, and returns the Welcome plus guild metadata.
func (s *Service) handleInviteRequest(ctx context.Context, from peer.ID, request []byte) ([]byte, error) {
	var req inviteRequest
	if err := json.Unmarshal(request, &req); err != nil {
		return nil, err
	}

	s.mu.RLock()
	g, ok := s.guilds[req.GuildID]
	s.mu.RUnlock()
	if !ok {
		return json.Marshal(inviteResponse{Error: "unknown guild"})
	}
	// Serving the join advances the epoch and returns a Welcome. If WE aren't an
	// authorized committer, honest peers drop our commit and the joiner forks onto
	// a private epoch chain — silently. Refuse rather than fork.
	if !s.canManageMembers(req.GuildID) {
		return json.Marshal(inviteResponse{Error: "inviter is not authorized to admit members"})
	}
	// A device that knows its own group state is stale must not mint commits:
	// they would fork the group at a dead epoch and drag the joiner onto the
	// fork. Refusing makes the requester try another committer (heals iterate
	// candidates), which is strictly better than serving them poison.
	if s.catchingUp(req.GuildID) {
		return json.Marshal(inviteResponse{Error: "inviter is catching up; ask another member"})
	}
	// A personal invite (pinvite.go). The consent and a redemption onto a
	// seated account admit nobody and are answered here; a redemption that
	// joins runs every gate below, and is spent just before admission.
	if req.Personal != nil {
		if refusal := personalShape(&req); refusal != "" {
			return json.Marshal(inviteResponse{Error: refusal})
		}
		fromPeer := len(req.Credential) > 0 && credentialBoundToPeer(req.Credential, from)
		if len(req.Personal.Accept) > 0 {
			return json.Marshal(s.handlePersonalAccept(req.GuildID, req, fromPeer))
		}
		if req.Personal.Mode == pinvModeBind {
			return json.Marshal(s.handlePersonalBind(req.GuildID, req, from.String(), fromPeer))
		}
	}

	// The leaf we would add keeps the credential inside the key package, not
	// req.Credential, so the two must be the same before the binding below
	// means anything about the leaf.
	if refusal := bindKeyPackageCredential(&req); refusal != "" {
		return json.Marshal(inviteResponse{Error: refusal})
	}
	// An account key of small order verifies forgeries and cannot receive a
	// channel key; no honest client has one (identity/keyorder.go).
	if !usableAccountKey(accountKeyOf(req.Credential)) {
		return json.Marshal(inviteResponse{Error: "this account's key is not usable"})
	}
	// Bind the claimed credential to the AUTHENTICATED caller. The libp2p PeerID
	// is the account key, so presenceFor(from) is who actually dialed us.
	// Without this, req.Credential is attacker-supplied and drives both the ban
	// check and the retry-time Remove below — letting anyone with an invite code
	// (a) evict any member by fingerprint (bad KeyPackage + Credential=victim →
	// owner-authored Remove commit) and (b) bypass the ban gate (real KeyPackage
	// + Credential=some non-banned fingerprint). Requiring Credential == caller
	// makes the Remove self-only and binds the ban check to the real joiner.
	// Bind the claimed credential to the dialing device: a bare credential to the
	// caller's account key, a device cert to the caller's device key (and the cert
	// must chain to an account). This works for both a legacy account-key PeerID
	// and a linked device's device-key PeerID.
	if !credentialBoundToPeer(req.Credential, from) {
		return json.Marshal(inviteResponse{Error: "credential does not match caller"})
	}
	// A device this account unlinked still holds a certificate that verifies
	// and names the key it dials with, so the binding above passes it. This
	// device holds the revocation and refuses it; a door held by another
	// account holds it too once the account's devices have greeted it
	// (peerrevoke.go).
	if s.leafRevoked(req.Credential) {
		return json.Marshal(inviteResponse{Error: "this device was unlinked"})
	}
	// Notes admits this account's own devices and nobody else, whatever code
	// they hold (one minted before ShareableInviteCode refused it, say). It is
	// judged here, on the credential the leaf would carry, so a request that
	// leaves its own credential out is judged too.
	if isNotesGuild(*g, s.PublicKey()) && accountFingerprintOf(req.Credential) != s.id.Fingerprint() {
		return json.Marshal(inviteResponse{Error: "unknown guild"})
	}
	// An approved agent's pairing DM admits that agent and nobody else.
	if s.pairingClosedTo(req.GuildID, accountFingerprintOf(req.Credential)) {
		return json.Marshal(inviteResponse{Error: "unknown guild"})
	}
	// Learn this joiner's device→account mapping so their PeerID resolves to the
	// account in presence/roster (a device cert; a no-op for a bare credential).
	s.learnDeviceCert(req.Credential)

	// Enforce the banlist at the gate: a banned fingerprint cannot rejoin, even
	// with a fresh invite code. This is what makes a ban survive rejoin.
	if s.isBanned(req.GuildID, accountFingerprintOf(req.Credential)) {
		return json.Marshal(inviteResponse{Error: bannedRefusal})
	}
	// And the kick tombstone, on the same footing and for the same reason.
	//
	// This is ONE door. A stranded member's re-add heal and a stranger's first
	// join arrive here as the identical request — no field distinguishes them,
	// and none could be trusted if it did, since the sender writes it. So the
	// only thing that can hold a kick is a fact the GUILD holds about the
	// caller, checked here on every member's device. Until this existed the
	// heal walked a kicked member straight back in, one beat after the toast
	// said "Member kicked".
	if s.isRemoved(req.GuildID, accountFingerprintOf(req.Credential)) {
		return json.Marshal(inviteResponse{Error: removedRefusal})
	}
	// The door (door.go). Under "invited" only an account the guild seats,
	// or a personal redemption that pinvite.go verifies below, goes further.
	// A heal and a probe are from seated accounts and pass; a new device of
	// a seated account passes, the seat being by account.
	if refusal := s.doorAdmits(req.GuildID, accountFingerprintOf(req.Credential), req.Personal != nil); refusal != "" {
		return json.Marshal(inviteResponse{Error: refusal})
	}
	// A heal from someone our tree has never seated. The way that happens is a
	// member who had already been thrown out — still holding the old epoch's
	// keys and a client that let them — welcoming a newcomer onto that dead
	// epoch: a copy of the guild only the two of them can read. The newcomer's
	// client then finds the real guild unreadable, takes itself for stranded and
	// asks a real committer to "re-add" it, and serving that request is what
	// used to fold the phantom into the guild, newcomer and all, with nobody who
	// could admit them ever having done so. A real stranded member still holds
	// a leaf here; a first-time joiner arrives as a join, not a heal.
	//
	// The owner is the exception: governance never removes the owner
	// (govstate), so a heal from the owner's account is served whether or not
	// this tree still seats it.
	if req.Heal && accountFingerprintOf(req.Credential) != s.effectiveOwner(req.GuildID) &&
		!s.guildHasMember(req.GuildID, accountFingerprintOf(req.Credential)) {
		return json.Marshal(inviteResponse{Error: unseatedRefusal})
	}
	// A probe from a device whose leaf our tree still holds, past every refusal
	// above: it is in, and saying so is the whole answer. Serving it as a join
	// would find the key package refused (the leaf is already there), remove
	// the live leaf, re-add it, and have the device announce a second arrival.
	if req.Probe && !ignoreProbes.Load() && s.leafIsLive(g.GroupID, req.Credential) {
		return json.Marshal(inviteResponse{Guild: *g, Member: true})
	}

	// A personal invite's proof, state and spend (PERSONAL-INVITES 1.4
	// steps 1 to 3 and 5), under the invite's lock until the answer is made.
	var block *personalBlock
	if req.Personal != nil {
		b, release, refusal := s.personalJoin(req, from.String())
		if refusal != "" {
			return json.Marshal(inviteResponse{Error: refusal})
		}
		defer release()
		block = b
	}

	// Bot access (BOT-ACCESS.md §7): a bot invite marks its redeemer before
	// it is admitted; with the bot rule on, a declared bot the owner has not
	// decided on waits for the owner's mark.
	if !req.Heal && !req.Probe {
		if refusal := s.botAdmission(req.GuildID, req); refusal != "" {
			return json.Marshal(inviteResponse{Error: refusal})
		}
	}

	// A DM admits a newcomer only at a device that holds a reason to (dm.go
	// dmDoorRefusal); a DM made by "Invite by link" admits the first account
	// that redeems its code and refuses the rest. A link claim is taken here,
	// after every refusal above, and handed back if the admission below
	// fails.
	refusal, releaseLink := s.dmDoorRefusal(req.GuildID, accountFingerprintOf(req.Credential))
	if refusal != "" {
		return json.Marshal(inviteResponse{Error: refusal})
	}

	// Queue behind whatever admission is in flight and ride its successor's
	// commit. One joiner at an idle guild is committed immediately; a wave
	// commits together (see admission.go, which also owns the stale-leaf retry
	// this used to do inline).
	welcome, refusal := s.admit(g, req, from)
	if refusal != "" {
		if releaseLink != nil {
			releaseLink()
		}
		return json.Marshal(inviteResponse{Error: refusal})
	}
	cats, _ := s.store.Categories(req.GuildID)
	resp := inviteResponse{
		Welcome: welcome, Guild: *g, Profiles: s.joinRoster(req.GuildID), Personal: block,
		Categories: joinCategories(cats),
	}
	out, err := json.Marshal(resp)
	// The Welcome is already minted: an answer too big for the frame would
	// seat the joiner and never tell it. The categories are the part that can
	// go; its first catch-up brings them.
	if err == nil && len(out) > joinAnswerBudget && len(resp.Categories) > 0 {
		resp.Categories = nil
		return json.Marshal(resp)
	}
	return out, err
}

// bindKeyPackageCredential makes the credential in a join request's key package
// the one every later check in handleInviteRequest judges, and returns a
// refusal when they differ.
//
// Everything that reads a member after the add (the roster, who may commit,
// who owns the guild, whose name a leaf shows) reads the credential stored in
// the leaf, and the leaf's credential is the one in the key package. MLS checks
// only that the key package is signed by its own leaf key; the credential
// beside that key is whatever the sender wrote. Without this, a requester could
// prove one credential to the committer and enter the group under another, the
// owner's included.
//
// An honest client builds both from the same bytes (Service.myCredential is
// the credential its MLS engine was made with), so they are always equal. A
// request that carries no Credential takes the key package's, so the binding
// to the caller and the ban and kick checks apply to it as well.
func bindKeyPackageCredential(req *inviteRequest) string {
	cred, err := mls.KeyPackageCredential(req.KeyPackage)
	if err != nil {
		return "invalid key package"
	}
	if len(req.Credential) == 0 {
		req.Credential = cred
		return ""
	}
	if !bytes.Equal(cred, req.Credential) {
		return "key package credential does not match caller"
	}
	return ""
}

// ignoreProbes makes this build's committers answer a Probe the way builds
// before it do, as a plain join, so a test can meet an older committer.
// Nothing in the product ever sets it.
var ignoreProbes atomic.Bool

// leafIsLive reports whether this exact leaf credential (a device, not just
// its account) is in the group's current tree.
func (s *Service) leafIsLive(groupID, cred []byte) bool {
	creds, err := s.mls.Members(s.ctx, groupID)
	if err != nil {
		return false
	}
	for _, c := range creds {
		if bytes.Equal(c, cred) {
			return true
		}
	}
	return false
}

// joinRoster is the member roster handed to a brand-new joiner: everyone's
// name, nobody's pictures except the two that are certain to be on screen
// before anything else has had time to arrive.
//
// The full roster was the biggest thing in a join. Every profile this peer had
// ever learned went out whole — an avatar is up to 64 KiB and a profile banner
// up to 256 KiB — so admitting one person to a guild of two hundred meant
// serving a few megabytes of images over a single stream, most of them
// belonging to people the joiner will not look at today, and all of it in front
// of the welcome they are actually waiting for. It scaled with the guild's
// entire history of membership, not with anything the joiner needed.
//
// What a joiner needs immediately is NAMES: a member list of fingerprints reads
// as a room full of strangers. Names are a few dozen bytes each. The pictures
// arrive on their own within seconds — every member re-announces its profile
// when a peer it has not greeted connects (publishProfile), and the digest sync
// fills in whoever stayed quiet — so the only thing withholding them costs is
// that an avatar fades in shortly after the name it belongs to.
//
// Two exceptions get their pictures up front, because they are the two faces a
// new member sees without going looking: the guild's owner, and whoever just
// admitted them.
func (s *Service) joinRoster(guildID string) map[string]Profile {
	roster := s.guildProfileRoster(guildID)
	keepWhole := map[string]bool{
		s.id.Fingerprint():        true,
		s.effectiveOwner(guildID): true,
	}
	for fpr, p := range roster {
		if !keepWhole[fpr] {
			roster[fpr] = p.withoutPictures()
		}
	}
	return roster
}

// withoutPictures strips the three fields that can each be larger than the rest
// of a profile put together: the avatar, the profile banner, and the sprite an
// orbit ring carries. Everything else — name, colours, ring and effect ids,
// mailbox key — is enum-or-text sized and stays.
func (p Profile) withoutPictures() Profile {
	p.Avatar = ""
	p.Banner = ""
	if p.Style != nil && strings.HasPrefix(p.Style.Sat, "data:") {
		style := *p.Style // copy: the roster shares the cached profile's pointer
		style.Sat = ""
		p.Style = &style
	}
	return p
}

// guildProfileRoster snapshots the profiles of one guild's members, plus our
// own, keyed by fingerprint. Shared over the invite and sync streams of THAT
// guild so names converge without depending on gossip timing.
//
// Members of that guild only. The roster used to be every profile this peer
// had ever learned, from any guild or DM, and it went to every member of every
// guild on each sync and to every joiner on each invite — so anyone in any one
// guild with you could read off the names, faces and mailbox keys of everyone
// you talk to anywhere else, including the person in a DM nobody else knows
// exists. Who you know is not the guild's business; who is in the guild is
// already known to everyone in it.
func (s *Service) guildProfileRoster(guildID string) map[string]Profile {
	members := s.guildMemberFingerprints(guildID)
	s.mu.RLock()
	out := make(map[string]Profile, len(members)+1)
	for _, fpr := range members {
		p, ok := s.profiles[fpr]
		if !ok || p.Name == "" {
			continue // don't relay someone we only know as "unknown" — it would
			// blank the name for a peer who already learned it
		}
		p.Bot = p.Bot || s.declaredBots[fpr] // so a late joiner learns it (L3)
		out[fpr] = p
	}
	s.mu.RUnlock()
	// The STORED copy, not the presentation copy: the roster is how our own
	// devices catch up over sync, and they must never adopt a now-playing
	// substitute as a manual status. Peers lose nothing — activity is ephemeral
	// and travels over live announces only.
	out[s.id.Fingerprint()] = s.selfStoredProfile()
	return out
}

// commitLogKeep and commitLogMaxAge bound the MLS commit log. A row survives if
// it is within the last commitLogKeep epochs OR younger than commitLogMaxAge —
// whichever is more generous — so a busy guild keeps a deep enough log to
// bridge anyone who was away for a normal weekend, and a quiet guild keeps its
// whole short history regardless of age.
//
// The numbers are chosen against what the log is FOR. It bridges a member who
// missed some commits; a member who has been gone longer than a month, or
// through two thousand membership changes, is not being bridged by a commit
// replay in any useful sense — they are re-added instead, which is one commit
// for the guild rather than two thousand for them (heal.go). Before this the
// log had no bound at all: every commit any peer ever made or applied stayed on
// disk forever, and CommitsAfter read the tail of it on every catch-up.
//
// Variables rather than constants so a test can shrink the horizon; nothing in
// the product ever writes them.
var (
	commitLogKeep   = 2000
	commitLogMaxAge = 30 * 24 * time.Hour
)

// pruneCommitLogs trims every tracked guild's commit log to the horizon. Runs
// on the guild anti-entropy beat — the log only grows when membership changes,
// which is rare, so there is nothing to gain from checking more often.
func (s *Service) pruneCommitLogs() {
	s.mu.RLock()
	groups := make([][]byte, 0, len(s.guilds))
	for _, g := range s.guilds {
		groups = append(groups, g.GroupID)
	}
	s.mu.RUnlock()
	cutoff := time.Now().Add(-commitLogMaxAge)
	for _, gid := range groups {
		n, err := s.store.PruneCommits(gid, commitLogKeep, cutoff)
		if err == nil && n > 0 {
			log.Printf("concord/app: pruned %d commit-log rows past the %d-epoch/%s horizon",
				n, commitLogKeep, commitLogMaxAge)
		}
	}
}

// logCommit records a commit this peer just created or applied, keyed by the
// epoch it produced (the group's current epoch, since both paths advance the
// local state in place). The log is what lets reconnecting members bridge
// missed membership changes — see sync.go.
func (s *Service) logCommit(groupID, commit []byte) {
	// Every commit this peer mints or applies passes through here, which makes
	// it the one place that always knows the roster may have moved.
	s.forgetMemberSetForGroup(groupID)
	epoch, err := s.mls.Epoch(s.ctx, groupID)
	if err != nil {
		return
	}
	_ = s.store.SaveCommit(groupID, epoch, commit)
	// And so the one place that re-reads who holds each leaf (seatcheck.go).
	if guildID := s.guildIDForGroup(groupID); guildID != "" {
		s.auditSeats(guildID, groupID)
	}
}

// SendMessage encrypts and publishes a normal chat message to a channel.
// replyTo is the ID of a message being replied to, or "".
//
// dir is the base direction the author laid the message out in — "rtl", "ltr",
// or "" for the per-line heuristic, which is what every message used before
// the composer could override it. It travels with the message because a
// message laid out one way as it was written and the other way as it is read
// is not the message anyone wrote; see domain.Message.Dir.
func (s *Service) SendMessage(channelID, content, replyTo, dir string) (domain.Message, error) {
	return s.sendAs(channelID, content, "", replyTo, "", dir)
}

// SendMessageOnce is SendMessage made safe to repeat. The client picks sendID
// once per message it means to send and passes the same one on every attempt:
// a retry after a send that timed out, failed on the way back, or was cut off
// by the page going away. The message's id is derived from it, so
//
//   - a repeat that finds the message already stored here returns it and
//     sends nothing (the store keeps a message only after it was published);
//   - two attempts racing each other are serialised, and the second finds the
//     first's row;
//   - should a copy go out twice anyway (a publish whose answer was lost
//     before the row was saved), every receiver keeps one: a message id is
//     stored once (ON CONFLICT DO NOTHING), whichever path or reconnect
//     delivers it. Older receivers behave the same way.
//
// The id is bound to this account and channel, so the same sendID used
// elsewhere names a different message.
func (s *Service) SendMessageOnce(channelID, content, replyTo, dir, sendID string) (domain.Message, error) {
	m, err := s.sendOnceAs(channelID, sendID, func(id string) (domain.Message, error) {
		return s.sendCore(channelID, content, "", replyTo, "", dir, nil, true, id)
	})
	if err == nil {
		s.dropOutboxRow(sendID, m.ID)
	}
	return m, err
}

// outboxRowKey is the page value holding the words of a message that has not
// gone out yet (frontend lib/outbox.js rowKey).
const outboxRowKey = "concord.outbox."

// settledGeneration is how many settled send ids one generation holds
// (Service.settledSends).
const settledGeneration = 4096

// dropOutboxRow deletes the words the page wrote down for a message that is
// now held here. The page does it too, once it has its answer. But one that
// was closed right after Send never gets it, and the words of a disappearing
// message then stayed behind, after the message had gone, until a page was
// opened again. While the message is only in memory (saveOwn is still trying
// the disk) the words stay: they are the one copy a crash would leave.
// saveOwnLater lets them go once it is stored.
func (s *Service) dropOutboxRow(sendID, msgID string) {
	if sendID == "" {
		return
	}
	if _, waiting := s.unsavedMessage(msgID); waiting {
		s.unsavedMu.Lock()
		_, waiting = s.unsaved[msgID]
		if waiting {
			if s.unsavedRow == nil {
				s.unsavedRow = map[string]string{}
			}
			s.unsavedRow[msgID] = sendID
		}
		s.unsavedMu.Unlock()
		if waiting {
			return
		}
	}
	// Settled before the row goes: a page write that has not yet checked the
	// set lands before the delete below, and any later one is dropped.
	s.settledMu.Lock()
	if s.settledSends == nil || len(s.settledSends) >= settledGeneration {
		s.settledOld, s.settledSends = s.settledSends, map[string]struct{}{}
	}
	s.settledSends[sendID] = struct{}{}
	s.settledMu.Unlock()
	key := outboxRowKey + sendID
	if _, there, err := s.store.PageValue(key); err == nil && !there {
		return
	}
	// A failure leaves the row to the page, which asks SentOnce about it.
	if s.store.WritePageValues(nil, []string{key}) != nil {
		return
	}
	// A message still live is checkpointed by the sweep that expires it. One
	// already gone (saveOwnLater stored it late, or a page asked after the
	// timer) has had its sweep, and the words would wait in the write-ahead
	// log for an ordinary checkpoint.
	if m, ok, err := s.store.MessageByID(msgID); err == nil && (!ok || m.Deleted || m.Expired) {
		s.store.CheckpointDeletes()
	}
}

// sendOnceAs runs a send under a client's send id: send is called with the
// message id to use ("" for a fresh one), or not at all when the message the
// id stands for already went out, in which case that message is returned.
// Without a send id, send runs as it would have.
func (s *Service) sendOnceAs(channelID, sendID string, send func(msgID string) (domain.Message, error)) (domain.Message, error) {
	if sendID == "" {
		return send("")
	}
	if len(sendID) > 128 {
		return domain.Message{}, fmt.Errorf("app: send id too long")
	}
	key, err := s.sendOnceSecret()
	if err != nil {
		return domain.Message{}, err
	}
	id := onceMessageID(key, s.PublicKey(), channelID, sendID)
	unlock := s.sendOnceLock(id)
	defer unlock()
	// Published already, its row still being written (saveOwn): it went out.
	if m, ok := s.unsavedMessage(id); ok {
		return m, nil
	}
	held, ok, err := s.store.MessageByID(id)
	if err != nil {
		// Not knowing whether it went out is no reason to send it again.
		return domain.Message{}, err
	}
	if !ok {
		// An action is no row: one this id stands for that is applied here
		// went out.
		if done, err := s.store.ActionApplied(actionKey(s.PublicKey(), id)); err != nil {
			return domain.Message{}, err
		} else if done {
			return domain.Message{ID: id, ChannelID: channelID}, nil
		}
	}
	if ok {
		if bytes.Equal(held.Sender, s.PublicKey()) && held.ChannelID == channelID {
			return held, nil
		}
		// Somebody else's message holds this id (it is keyed by a secret of
		// this install, so only by forging): this one goes under a fresh id.
		id = ""
	}
	return send(id)
}

// WordsAloneMarker is in the error of a send with files whose send id already
// went out as words without them. The page matches it (lib/outbox.js
// wordsAlone) and sends the files under a new id.
const WordsAloneMarker = "went out without its files"

var errWordsAlone = errors.New("app: this message " + WordsAloneMarker)

// sendFilesOnce is sendOnceAs for a send that carries files. An id answers for
// one message, whatever a later attempt carries, so the words of a picture
// message sent alone under its id would answer for the pictures too: the page
// holding them would take them for sent, and they never went.
func (s *Service) sendFilesOnce(channelID, sendID string, send func(msgID string) (domain.Message, error)) (domain.Message, error) {
	sent := false
	m, err := s.sendOnceAs(channelID, sendID, func(id string) (domain.Message, error) {
		m, err := send(id)
		if err == nil {
			sent = true
			if id != "" {
				s.filesSent.Store(id, true)
			}
		}
		return m, err
	})
	if err != nil {
		return m, err
	}
	if !sent && s.wordsAlone(m) {
		// The files are still to be sent, so their row stays when the words
		// that went are stored.
		s.unsavedMu.Lock()
		delete(s.unsavedRow, m.ID)
		s.unsavedMu.Unlock()
		return domain.Message{}, errWordsAlone
	}
	s.dropOutboxRow(sendID, m.ID)
	return m, nil
}

// wordsAlone reports whether a message that went out under a send id went
// without files. A deleted one is known to have had them only by filesSent;
// one sent before this session is not in it, and the answer is yes: a page
// that has the files then keeps them and the person decides, where a no would
// drop them as sent.
func (s *Service) wordsAlone(m domain.Message) bool {
	if !m.Deleted && !wordsOnly(m) {
		return false
	}
	_, withFiles := s.filesSent.Load(m.ID)
	return !withFiles
}

// wordsOnly reports whether a message's body is words and no file. A deleted
// one has no body to tell by, and is not called so (wordsAlone).
func wordsOnly(m domain.Message) bool {
	return !m.Deleted && m.Content != "" && !carriesFile(m.Content)
}

// carriesFile reports whether a message body holds a picture or file token.
func carriesFile(content string) bool {
	return snImageRe.MatchString(content) || snFileRe.MatchString(content)
}

// SentOnce reports whether the message sendID stands for in channelID has gone
// out from here. A page asks it about a message whose send it lost sight of,
// by reloading say: exact, whatever the message says and however far up the
// channel it is by now. It does not wait for a send still under way, which is
// not sent yet. withFiles asks for a message that has files: words sent alone
// under the id do not answer for them, deleted since or not (wordsAlone).
func (s *Service) SentOnce(channelID, sendID string, withFiles bool) (bool, error) {
	id, err := s.OnceMessageID(channelID, sendID)
	if err != nil {
		return false, err
	}
	m, ok := s.unsavedMessage(id)
	if !ok {
		if m, ok, err = s.store.MessageByID(id); err != nil || !ok {
			return false, err
		}
		if !bytes.Equal(m.Sender, s.PublicKey()) || m.ChannelID != channelID {
			return false, nil
		}
	}
	if !withFiles {
		return true, nil
	}
	return !s.wordsAlone(m), nil
}

// sendOnceKeySetting stores the install's send-once secret.
const sendOnceKeySetting = "sendonce.key"

// sendOnceSecret is this install's key for send-once ids, made on first use.
// A peer who sees a message id cannot tell from it which send id or channel
// it came from, or name the id a future send will take.
func (s *Service) sendOnceSecret() ([]byte, error) {
	s.sendOnceMu.Lock()
	defer s.sendOnceMu.Unlock()
	if s.sendOnceKey != nil {
		return s.sendOnceKey, nil
	}
	v, err := s.store.GetSetting(sendOnceKeySetting)
	if err != nil {
		return nil, err
	}
	if k, err := hex.DecodeString(v); err == nil && len(k) == 32 {
		s.sendOnceKey = k
		return k, nil
	}
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	if err := s.store.SetSetting(sendOnceKeySetting, hex.EncodeToString(k)); err != nil {
		return nil, err
	}
	s.sendOnceKey = k
	return k, nil
}

// onceMessageID is the message id a client's send id stands for: 16 bytes of
// an HMAC, under this install's secret, over the account, the channel and the
// send id; the shape NewID has.
func onceMessageID(key, sender []byte, channelID, sendID string) string {
	h := hmac.New(sha256.New, key)
	h.Write([]byte("concord/send-once/v2\x00"))
	h.Write(sender)
	h.Write([]byte{0})
	h.Write([]byte(channelID))
	h.Write([]byte{0})
	h.Write([]byte(sendID))
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// sendOnceLock serialises the attempts at one message.
func (s *Service) sendOnceLock(id string) func() {
	s.sendOnceMu.Lock()
	if s.sendOnce == nil {
		s.sendOnce = map[string]*sendOnceSlot{}
	}
	slot := s.sendOnce[id]
	if slot == nil {
		slot = &sendOnceSlot{}
		s.sendOnce[id] = slot
	}
	slot.users++
	s.sendOnceMu.Unlock()
	slot.mu.Lock()
	return func() {
		slot.mu.Unlock()
		s.sendOnceMu.Lock()
		if slot.users--; slot.users == 0 {
			delete(s.sendOnce, id)
		}
		s.sendOnceMu.Unlock()
	}
}

type sendOnceSlot struct {
	mu    sync.Mutex
	users int
}

// sendSystem posts a system notice (join/create) to a channel. Errors are
// swallowed since these are best-effort UI sugar.
func (s *Service) sendSystem(channelID, content string) {
	_, _ = s.send(channelID, content, "system", "")
}

// SendCallNotice posts a lightweight call event into a channel — e.g. a
// "call-missed" line when a DM ring went unanswered. It rides the normal
// encrypted message path (both sides store and render it) but, like every
// non-"" kind, never pings or counts as unread on the client.
func (s *Service) SendCallNotice(channelID, kind, content string) (domain.Message, error) {
	if kind != "call-missed" {
		return domain.Message{}, fmt.Errorf("app: bad call notice kind %q", kind)
	}
	return s.send(channelID, content, kind, "")
}

// NoteCall writes this side's own record of a DM call — "Call ended · 2m",
// or a group call it was rung for and never answered — as kind "call". It is
// stored and shown here and goes nowhere else: no publish, no mailbox, and the
// sync ingest drops the kind (store.syncedKinds), the way it drops "device".
//
// Local because the two sides of one call are two different events. Only one
// of them answered, or both did a second apart, and a shared line has to pick
// one wording for both; an older client would also render a new shared kind as
// an ordinary message from the sender. The shared "call-missed" line remains
// for the case that has to travel: a ring that nobody answered, which the
// callee may have been offline for.
func (s *Service) NoteCall(channelID, content string) (domain.Message, error) {
	if !validCallNote(content) {
		return domain.Message{}, fmt.Errorf("app: bad call note %q", content)
	}
	s.mu.RLock()
	_, ok := s.channelToGuild[channelID]
	s.mu.RUnlock()
	if !ok {
		return domain.Message{}, fmt.Errorf("app: unknown channel %s", channelID)
	}
	msg, err := domain.NewMessage(channelID, s.PublicKey(), content)
	if err != nil {
		return domain.Message{}, err
	}
	msg.Kind = "call"
	if _, err := s.store.SaveMessage(msg); err != nil {
		return domain.Message{}, err
	}
	s.emitMessage(msg)
	return msg, nil
}

// validCallNote accepts "ended:<seconds>" and "missed:<fingerprint>" — the two
// records the frontend's call machine writes (frontend/src/lib/callflow.js).
// Anything else would be free text sitting in a conversation as if it were a
// call, so it is refused rather than stored.
func validCallNote(content string) bool {
	if len(content) > 200 {
		return false
	}
	if rest, ok := strings.CutPrefix(content, "ended:"); ok {
		n, err := strconv.Atoi(rest)
		return err == nil && n >= 0
	}
	if rest, ok := strings.CutPrefix(content, "missed:"); ok {
		return rest != "" && !strings.ContainsAny(rest, " \n")
	}
	return false
}

func (s *Service) send(channelID, content, kind, replyTo string) (domain.Message, error) {
	return s.sendAs(channelID, content, kind, replyTo, "", "")
}

// sendAs is send() with an explicit author name — used only for relayed guest
// messages, which are signed by the host but spoken by someone else.
func (s *Service) sendAs(channelID, content, kind, replyTo, guestName, dir string) (domain.Message, error) {
	return s.sendAsWith(channelID, content, kind, replyTo, guestName, dir, nil)
}

// sendAsWith is sendAs with a hook that sees the finished, signed message just
// before it is published, and can stop the send by returning an error.
//
// A plain message written here by the user moves the user's own read mark
// (see sendCore). System notices, invites, call notices and relayed guest
// messages are not the user reading anything, and do not.
func (s *Service) sendAsWith(channelID, content, kind, replyTo, guestName, dir string, beforePublish func(domain.Message) error) (domain.Message, error) {
	return s.sendCore(channelID, content, kind, replyTo, guestName, dir, beforePublish, kind == "" && guestName == "", "")
}

// sendScheduled posts a message the user queued earlier. It fires whether or
// not anyone is looking, so it does not move the read mark: that would clear
// the unread badges here and on every own device, and, with read receipts on,
// report as read whatever arrived since.
func (s *Service) sendScheduled(channelID, content, replyTo string) (domain.Message, error) {
	return s.sendCore(channelID, content, "", replyTo, "", "", nil, false, "")
}

// sendCore is the one send path. markRead says whether the user is writing in
// the chat now, which means having read it up to the message.
//
// msgID, when set, is the message's id (SendMessageOnce); otherwise a fresh one.
func (s *Service) sendCore(channelID, content, kind, replyTo, guestName, dir string, beforePublish func(domain.Message) error, markRead bool, msgID string) (domain.Message, error) {
	return s.sendCoreWith(channelID, content, kind, replyTo, guestName, dir, beforePublish, markRead, msgID, nil)
}

// sendCoreWith is sendCore with prep, which may set what the author signs
// (a mirrored message's original time and origin, mirror.go) after the row is
// made and before it is signed.
func (s *Service) sendCoreWith(channelID, content, kind, replyTo, guestName, dir string, beforePublish func(domain.Message) error, markRead bool, msgID string, prep func(*domain.Message)) (domain.Message, error) {
	s.mu.RLock()
	guildID, ok := s.channelToGuild[channelID]
	var groupID []byte
	if ok {
		groupID = s.guilds[guildID].GroupID
	}
	s.mu.RUnlock()
	if !ok {
		return domain.Message{}, fmt.Errorf("app: unknown channel %s", channelID)
	}
	// A copy that fell behind and that nothing can repair encrypts to the tree
	// it was restored to, and a member removed since still holds that epoch's
	// keys. It sends nothing: edits, reactions and deletes included.
	if err := s.mintBarred(guildID); err != nil {
		return domain.Message{}, err
	}
	// Every kind that is not an action is a posted row, and the receivers'
	// gates below (deliverMessage) hold for all of them: a "system", "guest",
	// "invite" or "call-missed" row is as visible as a message. The send side
	// holds the same gates, so the sender never keeps a row nobody else will.
	posted := !isMessageAction(kind)
	// A muted member can't post new messages (moderation actions like delete are
	// still allowed).
	if posted && s.isMuted(guildID, s.id.Fingerprint()) {
		return domain.Message{}, fmt.Errorf("app: you're muted in this guild")
	}
	// Announcement channel, send side. Every other peer drops this on receive
	// anyway, so the value here is honesty: an error beats writing into a room
	// where nobody will ever see it.
	if posted && s.channelIsAnnouncement(channelID) {
		self := s.id.Fingerprint()
		if !s.memberHasPerm(guildID, self, PermManageMessages) &&
			!s.memberHasPerm(guildID, self, PermManageChannels) {
			return domain.Message{}, fmt.Errorf("app: only moderators can post in an announcement channel")
		}
	}
	// A dashboard channel takes panels only, send side (dashlock.go). The
	// owner is not exempt: the rule is what the channel is.
	if s.dashboardLocked(channelID, kind, content, replyTo) {
		return domain.Message{}, ErrDashboardPost
	}
	// A room mirrored from Discord, send side (mirrorOnlyRefuses).
	if posted && s.mirrorOnlyRefuses(guildID, channelID, s.id.Fingerprint(), time.Now()) {
		return domain.Message{}, ErrMirrorOnly
	}
	// Slow mode, send side: the composer's countdown should make this error
	// rare, but the composer is UI and this is the contract. Moderators are
	// exempt — the interval exists to pace the room, not the people running it.
	if posted {
		if wait := s.slowModeWait(guildID, channelID, s.id.Fingerprint(), kind, time.Now()); wait > 0 {
			return domain.Message{}, fmt.Errorf("app: slow mode: wait %ds", int(wait/time.Second))
		}
	}
	// A closed forum post takes no more messages. Moderators are not exempt:
	// the point of closing a thread is that the conversation is over, and a
	// moderator who wants the last word can reopen it, which leaves a trace.
	if posted && s.postIsLocked(channelID) {
		return domain.Message{}, fmt.Errorf("app: this post is closed")
	}
	// An action names a message in the channel it is sent on. Receivers refuse
	// any other target, so sending one would change only this device.
	if isMessageAction(kind) && !s.targetInChannel(replyTo, channelID) {
		return domain.Message{}, ErrTargetNotHeld
	}

	// A body, a guest's line or an edit goes out without the control
	// characters no reader has a use for (domain.CleanBody): what this peer
	// sends is the text every view will show.
	if kind == "" || kind == "guest" || kind == "edit" {
		content = domain.CleanBody(content)
		if content == "" {
			return domain.Message{}, fmt.Errorf("app: message content is empty")
		}
	}
	// Whatever sent it, a message into a chat with a disappearing timer
	// carries the timer (chattimer.go).
	if kind == "" || kind == "guest" {
		content = s.withChatTimer(channelID, content)
	}
	msg, err := domain.NewMessage(channelID, s.PublicKey(), content)
	if err != nil {
		return domain.Message{}, err
	}
	if msgID != "" {
		msg.ID = msgID
	}
	msg.Name = s.DisplayName()
	if kind == "guest" && guestName != "" {
		// A guest has no key of their own: the message is relayed under the
		// host's signature, but it is NOT the host speaking. The guest's name
		// rides in the (self-asserted, decorative) Name field and the kind marks
		// it, so every client can render them as their own author instead of
		// nesting their words under the host's.
		msg.Name = guestName
	}
	if kind == "system" && guestName != "" {
		// A system notice can also speak for something other than the member
		// whose node posted it — today, the GUILD itself announcing that a
		// channel-located calendar event is starting (events.go). Same footing
		// as the guest case: Name is display-only and self-asserted everywhere,
		// so this re-labels the line, it does not forge authorship — the
		// signature and sender stay this node's.
		msg.Name = guestName
	}
	msg.Kind = kind
	msg.ReplyTo = replyTo
	// Bounded on the way OUT as well as on the way in. The value reaches a dir
	// attribute in every recipient's DOM, and this node is the last place able
	// to guarantee it is one of the two things that means anything.
	// An edit's Dir is an instruction, not a layout: it may also say "auto",
	// which no stored row ever does. Everything else is a row.
	if kind == "edit" {
		msg.Dir = domain.EditDirToken(dir)
	} else {
		msg.Dir = domain.ValidDir(dir)
	}
	if prep != nil {
		prep(&msg)
	}
	// Sign the message as its author, before anything encrypts or stores it.
	// MLS already proves who sent this frame; the signature is what survives the
	// frame — a member serving this message back to a peer years from now attests
	// nothing, and this is what that peer checks instead of taking their word
	// (recordsig.go).
	msg.Sig = s.signMessage(msg)
	// An edit rewrites a body some earlier signature covered, so the author signs
	// the target row again in its post-edit form and sends that alongside. Only
	// the author can: the row's identity (its id, its channel, its original
	// timestamp) is fixed, and the key that signed it the first time is the one
	// every receiver will check the second.
	if kind == "edit" && replyTo != "" {
		if target, ok, err := s.store.MessageByID(replyTo); err == nil && ok && bytes.Equal(target.Sender, msg.Sender) {
			// Signed in the shape the row will END UP in, direction included:
			// Dir is inside the signing bytes, so an edit that changes it and
			// signs the old one produces a proof nobody can verify.
			signed := target
			if d, set := domain.EditDir(msg.Dir); set {
				signed.Dir = d
			}
			msg.RowSig = s.id.Sign(messageRowSigningBytes(signed, content))
		}
	}
	if beforePublish != nil {
		if err := beforePublish(msg); err != nil {
			return domain.Message{}, err
		}
	}
	payload, _ := json.Marshal(msg)
	// A restricted channel's message is sealed under its channel key first
	// (chanlane.go); every other channel's payload passes through unchanged.
	payload, err = s.sealForSend(guildID, channelID, payload, posted)
	if err != nil {
		return domain.Message{}, err
	}
	ct, err := s.mls.Encrypt(s.ctx, groupID, payload)
	if err != nil {
		return domain.Message{}, fmt.Errorf("app: encrypt: %w", err)
	}
	if err := s.ps.Publish(s.ctx, domain.TopicID(groupID, channelID), ct); err != nil {
		return domain.Message{}, err
	}
	// Also stash a sealed copy in the mailbox of any member who is offline, so
	// they receive it on reconnect even if no peer is online to sync from. For a
	// restricted channel, only members allowed in it: an excluded device gets
	// neither the envelope nor the push wake.
	// A frame of data cells is not: an offline member needs the newest value
	// when they return, which panel sync gives them, and nothing in between;
	// and a metric must not wake a phone (docs/CHANNEL-PANELS.md §11).
	if !(kind == panelCellKind && panelFrameIsData(content)) {
		s.depositsQueued.Add(1)
		go s.depositForOfflineIn(groupID, ct, guildID, channelID)
	}
	if !isMessageAction(msg.Kind) {
		s.noteSlowSend(channelID, slowKind(s.id.Fingerprint(), msg.Kind), msg.Sent)
	}
	// An action is out too, and what fails from here is only this device's
	// copy of it: applied again in the background, once (actionsonce.go).
	if isMessageAction(msg.Kind) {
		if err := s.applyAction(msg); err != nil {
			s.applyOwnLater(msg, err)
		}
		return msg, nil
	}
	// The message is out. Nothing that fails from here may say otherwise: a
	// caller told "failed" offers Retry, and a retry of a message that went
	// out is the same message twice.
	switch s.saveOwn(msg) {
	case ownSaved:
		s.emitMessage(msg)
		// Writing in a chat means having read it up to here: our own message
		// must not sit past our own read mark, here or on our other devices.
		if markRead {
			s.markReadThroughOwn(channelID, msg)
		}
	case ownPending:
		s.emitMessage(msg)
	case ownHeld:
		// The id was already stored: whatever row holds it is what this
		// device shows, and a second copy is not announced.
	}
	return msg, nil
}

type ownSave int

const (
	ownSaved   ownSave = iota // stored now
	ownPending                // not stored yet; saveOwnLater keeps trying
	ownHeld                   // the id was already stored
)

// saveOwnTries paces the first attempts at storing a message we sent: a
// busy or briefly failing disk usually clears within these.
var saveOwnTries = []time.Duration{0, 50 * time.Millisecond, 250 * time.Millisecond}

// saveOwn stores a message this device has just published.
func (s *Service) saveOwn(msg domain.Message) ownSave {
	var err error
	for _, wait := range saveOwnTries {
		time.Sleep(wait)
		var inserted bool
		if inserted, err = s.store.SaveMessage(msg); err == nil {
			if inserted {
				return ownSaved
			}
			return ownHeld
		}
	}
	log.Printf("concord/app: message %s was sent but could not be saved yet: %v; retrying in the background", msg.ID, err)
	s.unsavedMu.Lock()
	if s.unsaved == nil {
		s.unsaved = map[string]domain.Message{}
	}
	s.unsaved[msg.ID] = msg
	s.unsavedMu.Unlock()
	go s.saveOwnLater(msg)
	return ownPending
}

// saveOwnLater keeps trying to store a sent message, backing off to a try a
// minute, for as long as the service runs.
func (s *Service) saveOwnLater(msg domain.Message) {
	wait := time.Second
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(wait):
		}
		if _, err := s.store.SaveMessage(msg); err == nil {
			s.unsavedMu.Lock()
			delete(s.unsaved, msg.ID)
			sendID := s.unsavedRow[msg.ID]
			delete(s.unsavedRow, msg.ID)
			s.unsavedMu.Unlock()
			s.dropOutboxRow(sendID, msg.ID)
			return
		}
		wait = min(wait*2, time.Minute)
	}
}

// unsavedMessage is a sent message whose row is still being written, or an
// action still being applied. One whose row is held, by whichever path wrote
// it (a peer's history can bring it back before the background save's next
// try), or whose action is applied, is done, and is dropped here.
func (s *Service) unsavedMessage(id string) (domain.Message, bool) {
	s.unsavedMu.Lock()
	defer s.unsavedMu.Unlock()
	m, ok := s.unsaved[id]
	if !ok {
		return m, false
	}
	var held bool
	if isMessageAction(m.Kind) {
		held, _ = s.store.ActionApplied(actionKey(s.PublicKey(), id))
	} else {
		_, held, _ = s.store.MessageByID(id)
	}
	if held {
		delete(s.unsaved, id)
		return domain.Message{}, false
	}
	return m, true
}

// markReadThroughOwn moves the read mark up to a message we just sent, so our
// own words do not sit past our own mark, here or on our other devices. It
// never moves it past a message from anyone else that is still unread: sending
// is not reading, and a mark over that row would clear its badge and send a
// read receipt for it. With one waiting, the mark stops just short of it.
func (s *Service) markReadThroughOwn(channelID string, msg domain.Message) {
	at := msg.Sent.UnixMilli()
	prior, err := s.store.ReadMark(channelID)
	if err != nil {
		return
	}
	first, waiting, err := s.store.FirstUnseenFromOthers(channelID, prior*int64(time.Millisecond), msg.Sent.UnixNano(), msg.Sender)
	if err != nil {
		return
	}
	if waiting {
		// A mark of m covers rows sent at or before m ms.
		at = min(at, (first-1)/int64(time.Millisecond))
	}
	if at > prior {
		_, _ = s.MarkRead(channelID, at)
	}
}

// ToggleReaction adds/removes an emoji reaction on a message.
//
// sendID, when given, is the client's id for this one tap: a retry of it is
// the same action, never a second toggle that takes the reaction off again.
func (s *Service) ToggleReaction(channelID, targetID, emoji string, sendID ...string) error {
	return s.sendActionOnce(channelID, emoji, "reaction", targetID, "", oneID(sendID))
}

// wireMessageKind reports whether a message kind may arrive from a peer:
// a stored kind history sync carries (store.IsSyncedKind), or an action on a
// message. "system" is one: a member's join or event notice, sent as theirs.
func wireMessageKind(kind string) bool {
	return store.IsSyncedKind(kind) || isMessageAction(kind)
}

// actionKey is the key an applied action is held under: its sender's
// account and its id. Ids are the sender's to choose, so held globally one
// member could use up another's by sending its id first.
//
// A message row stays keyed by its bare id: that id is the key history sync,
// replies, reactions and every 0.63 peer use, so scoping it would split one
// message into two across versions. The exposure is narrower than an
// action's: a send-once id (onceMessageID) is keyed by this install's secret
// and unknown to anyone until it is published, a fresh one is random, and a
// row another sender already holds under our id makes sendOnceAs send under a
// fresh id rather than report it sent. What remains is a race against a peer
// that has not yet received a published message: a member who saw it first
// can store a row of their own under its id there, shown as theirs, never as
// the original sender's.
func actionKey(sender []byte, id string) string {
	return accountFingerprintOf(sender) + "/" + id
}

// isMessageAction reports whether a message kind acts on another message (the
// one its ReplyTo names) instead of being stored as a row of its own.
func isMessageAction(kind string) bool {
	switch kind {
	case "delete", "reaction", "edit", "pin", "tally", panelCellKind:
		return true
	}
	return false
}

// targetInChannel reports whether this device holds message targetID in
// channelID. Message ids are one key across every guild, so an action is
// matched to its target by both.
func (s *Service) targetInChannel(targetID, channelID string) bool {
	if targetID == "" || channelID == "" {
		return false
	}
	m, ok, err := s.store.MessageByID(targetID)
	return err == nil && ok && m.ChannelID == channelID
}

// applyReaction toggles a reaction in the store and re-emits the target message
// (now carrying the updated reactions) so the UI refreshes.
//
// actionID is the reaction action's own message id: a toggle applied twice is
// undone, so it is applied once per id (store.ToggleReactionOnce).
func (s *Service) applyReaction(actionID, targetID, emoji string, bySender []byte) error {
	if targetID == "" || emoji == "" {
		return nil
	}
	fpr := accountFingerprintOf(bySender)
	_, applied, err := s.store.ToggleReactionOnce(actionKey(bySender, actionID), targetID, fpr, emoji)
	if err != nil || !applied {
		return err
	}
	if m, ok, err := s.store.MessageByID(targetID); err == nil && ok {
		s.emitMessage(m)
	}
	return nil
}

// PropsTally is a guild's received-props ledger (see store.PropsTally), keyed
// by account fingerprint. Computed here, from this replica, over the same
// reaction history every member already holds — no wire format and no trust
// questions: each viewer's totals converge as reactions sync.
func (s *Service) PropsTally(guildID string) (map[string]int, error) {
	return s.store.PropsTally(guildID, accountFingerprintOf)
}

// EditMessage edits one of this peer's own messages for everyone.
// dir is the direction the author is setting on the TARGET: "rtl", "ltr",
// "auto" for back-to-per-line, or "" to leave it as it is. A direction set by a
// mis-click used to be uncorrectable without deleting and reposting.
//
// sendID, when given, makes a retried edit the same edit (ToggleReaction).
func (s *Service) EditMessage(channelID, targetID, newContent, dir string, sendID ...string) error {
	return s.sendActionOnce(channelID, newContent, "edit", targetID, dir, oneID(sendID))
}

// applyEdit updates a target message's content (if bySender authored it) and
// re-emits it so the UI refreshes.
//
// rowSig is the author's signature over the row in its edited form, carried by
// the edit action. It is checked here rather than trusted: the projection is
// rebuilt from OUR copy of the row, so a signature that verifies proves the
// author signed this exact body against this exact message, and one that does
// not is simply not stored — the edit still applies (it arrived authenticated),
// the row just stops claiming a proof it does not have.
//
// actionID is the edit's own message id. Applying an edit twice changes no
// text, but it would record the same version twice in the edit history, so an
// edit is applied once per id too.
func (s *Service) applyEdit(actionID, targetID, newContent string, bySender []byte, rowSig []byte, dirTok string) error {
	if targetID == "" || newContent == "" {
		return nil
	}
	if done, err := s.store.ActionApplied(actionKey(bySender, actionID)); err != nil || done {
		return err
	}
	newDir, setDir := domain.EditDir(dirTok)
	var keep []byte
	if len(rowSig) > 0 {
		if target, found, err := s.store.MessageByID(targetID); err == nil && found {
			if setDir {
				target.Dir = newDir
			}
			if identity.Verify(bySender, messageRowSigningBytes(target, newContent), rowSig) {
				keep = rowSig
			}
		}
	}
	ok, err := s.store.UpdateContent(targetID, bySender, newContent, keep, newDir, setDir)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	// After the change: an edit applied and not yet recorded is applied again
	// on a retry, which changes nothing but the history, and that is the lesser
	// fault than an edit recorded and never applied.
	if _, err := s.store.NoteActionApplied(actionKey(bySender, actionID)); err != nil {
		log.Printf("concord/app: edit %s applied but not recorded: %v", actionID, err)
	}
	if m, found, err := s.store.MessageByID(targetID); err == nil && found {
		s.emitMessage(m)
	}
	return nil
}

// MessageVersion is one body a message has held and when it took effect.
type MessageVersion struct {
	Content string    `json:"content"`
	At      time.Time `json:"at"`
}

// MessageVersions returns a message's edit history, oldest first (the original
// first, the current text last). An unedited message returns an empty list.
//
// It is read from this device's own copy: versions are recorded as edits
// arrive, so history only ever shows text this member already received. A
// member who joined later, or caught up by sync, holds the latest body and
// builds history from there; there is deliberately no way to ask a peer for
// versions we missed.
func (s *Service) MessageVersions(channelID, messageID string) ([]MessageVersion, error) {
	m, ok, err := s.store.MessageByID(messageID)
	if err != nil {
		return nil, err
	}
	if !ok || m.ChannelID != channelID || m.Deleted {
		return []MessageVersion{}, nil
	}
	vs, err := s.store.MessageVersions(messageID)
	if err != nil {
		return nil, err
	}
	out := make([]MessageVersion, 0, len(vs))
	for _, v := range vs {
		out = append(out, MessageVersion{Content: domain.CleanBody(v.Content), At: v.At})
	}
	return out, nil
}

// mayPin reports whether fpr may toggle a pin in the guild a channel belongs to.
// A guild's pinned strip is shared state that every member sees, so pinning
// rides ManageMessages exactly as deleting anyone else's message does — the bit
// has always been documented as "delete anyone's messages and pin", and this is
// what makes the second half of that sentence true.
//
// A DM, a group and a meeting have no roles for anyone to hold, so everyone in
// one may pin there. An unresolvable channel also passes: a pin we cannot
// attribute to a guild is not a pin we can judge, and silently dropping it
// would lose a legitimate one rather than stop an illegitimate one.
func (s *Service) mayPin(guildID, fpr string) bool {
	if guildID == "" || fpr == "" {
		return true
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	s.mu.RUnlock()
	if !ok {
		return true
	}
	switch g.Kind {
	case "dm", "group", "meeting":
		return true
	}
	return s.memberHasPerm(guildID, fpr, PermManageMessages)
}

// MessageByID returns one stored message, for a caller that holds its id and
// needs its state (a bot's "pin", which must not unpin what is pinned).
func (s *Service) MessageByID(id string) (domain.Message, bool, error) {
	return s.store.MessageByID(id)
}

// PinMessage toggles a message's pinned state for everyone in the guild.
//
// sendID, when given, makes a retried pin the same pin, not an unpin.
func (s *Service) PinMessage(channelID, targetID string, sendID ...string) error {
	s.mu.RLock()
	guildID := s.channelToGuild[channelID]
	s.mu.RUnlock()
	if !s.mayPin(guildID, s.id.Fingerprint()) {
		return fmt.Errorf("app: you need the Manage messages permission to pin")
	}
	if err := s.botPanelSkewRefusal(targetID); err != nil {
		return err
	}
	return s.sendActionOnce(channelID, "pin", "pin", targetID, "", oneID(sendID))
}

// applyPin toggles the pin locally and re-emits the message so UIs refresh.
// The pin's author is the MLS-authenticated sender of the frame, so the
// permission is re-checked HERE on every receiving device: a patched client
// that skips its own check convinces nobody, the same way applyDelete works.
func (s *Service) applyPin(actionID, targetID string, bySender []byte, channelID string) error {
	if targetID == "" {
		return nil
	}
	s.mu.RLock()
	guildID := s.channelToGuild[channelID]
	s.mu.RUnlock()
	if !s.mayPin(guildID, accountFingerprintOf(bySender)) {
		return nil
	}
	_, applied, err := s.store.TogglePinnedOnce(actionKey(bySender, actionID), targetID)
	if err != nil || !applied {
		return err
	}
	if m, ok, err := s.store.MessageByID(targetID); err == nil && ok {
		s.emitMessage(m)
	}
	return nil
}

// SearchMessages searches this peer's full local history (all guilds/channels).
// The filter is what makes a bare operator — "from:bilal" with no words after
// it — a query the store can answer: it narrows in SQL, before anything is
// decrypted, over the whole history rather than over a page of it.
func (s *Service) SearchMessages(query string, limit int, filter ...store.SearchFilter) ([]domain.Message, error) {
	return s.store.SearchMessages(query, limit, filter...)
}

// Saved messages (bookmarks): device-local, never on any wire.
func (s *Service) BookmarkMessage(messageID, channelID string) error {
	return s.store.BookmarkMessage(messageID, channelID)
}
func (s *Service) UnbookmarkMessage(messageID string) error {
	return s.store.UnbookmarkMessage(messageID)
}
func (s *Service) BookmarkedMessages() ([]domain.Message, error) {
	return s.store.BookmarkedMessages()
}

// DeleteMessage removes one of this peer's own messages for everyone.
// maxPurge bounds one /clear: a slip of the finger shouldn't be able to erase a
// channel, and each delete is its own signed message on the wire.
const maxPurge = 100

func (s *Service) DeleteMessage(channelID, targetID string) error {
	s.mu.RLock()
	guildID := s.channelToGuild[channelID]
	s.mu.RUnlock()
	if s.noModerators(guildID) {
		if m, ok, err := s.store.MessageByID(targetID); err == nil && ok && !bytes.Equal(m.Sender, s.PublicKey()) {
			return fmt.Errorf("app: in a direct message you can delete only your own messages")
		}
	}
	if err := s.botPanelSkewRefusal(targetID); err != nil {
		return err
	}
	_, err := s.send(channelID, "deleted", "delete", targetID)
	return err
}

// noModerators reports whether guildID is a direct message, one-to-one or
// with several people. CreateGroupDM makes a group DM with Kind "dm" as well;
// Kind "group" is made by no build, but mayPin and the inbox already read it as
// a DM, so it is read alike here. A DM has no moderators: its creator holds no
// power over anyone else's messages, and each person deletes only their own. A
// meeting is not one: its host moderates it as in a guild.
func (s *Service) noModerators(guildID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, ok := s.guilds[guildID]
	return ok && (g.Kind == "dm" || g.Kind == "group")
}

// PurgeMessages deletes the most recent n messages in a channel — the "/clear
// 20" moderator broom. It needs MANAGE_MESSAGES here, and every peer re-checks
// that permission when the delete arrives (see applyDelete), so a patched client
// that skips the check convinces nobody.
//
// Only actual chat is swept (normal messages and relayed guest ones): system
// notices and call records are the room's history of itself, not clutter
// someone posted.
func (s *Service) PurgeMessages(channelID string, n int) (int, error) {
	if n <= 0 {
		return 0, fmt.Errorf("app: how many messages? (e.g. /clear 10)")
	}
	if n > maxPurge {
		return 0, fmt.Errorf("app: %d at a time, max", maxPurge)
	}
	s.mu.RLock()
	guildID, ok := s.channelToGuild[channelID]
	s.mu.RUnlock()
	if !ok {
		return 0, fmt.Errorf("app: unknown channel %s", channelID)
	}
	if s.noModerators(guildID) {
		return 0, fmt.Errorf("app: in a direct message you can delete only your own messages")
	}
	if !s.hasPerm(guildID, PermManageMessages) {
		return 0, fmt.Errorf("app: you need the Manage messages permission to clear messages")
	}
	// Over-fetch: deleted tombstones and notices don't count toward n.
	msgs, err := s.store.Messages(channelID, n*4+40)
	if err != nil {
		return 0, err
	}
	var targets []string
	for i := len(msgs) - 1; i >= 0 && len(targets) < n; i-- {
		m := msgs[i]
		if m.Deleted || (m.Kind != "" && m.Kind != "guest") {
			continue
		}
		// A panel is a fixture of the channel, not clutter someone posted:
		// the broom leaves its anchor, and with it every cell. Removing a
		// panel is a deliberate delete of that one message (panels.go), which
		// is also what keeps a bot's sweep from doing what its DeleteMessage
		// is refused.
		if isPanelAnchorRow(m) {
			continue
		}
		targets = append(targets, m.ID)
	}
	for _, id := range targets {
		if err := s.DeleteMessage(channelID, id); err != nil {
			return len(targets), err
		}
	}
	return len(targets), nil
}

// applyDelete tombstones a target message and pushes the update to the UI. The
// author may delete their own; a member with ManageMessages may delete anyone's
// (the deleter is the MLS-authenticated sender, so this is enforceable).
//
// signed says the delete carried an author signature that verified against
// bySender (deliverMessage refuses one that does not verify; this device's own
// sends are always signed). Authority over someone else's message is granted
// only to a signed delete. An unsigned delete is what v0.57 and older send; it
// is accepted only as the author deleting their own message (MarkDeleted with
// force false compares the row's sender), never as a moderator's.
//
// Unsigned deletes are to be refused entirely once v0.57 and older are retired.
// Nothing enforces that yet: no build refuses a peer by version, and a build
// constant would split a guild between members that do and do not refuse. The
// switch belongs to the guild-wide minimum protocol level that the seated
// credential work proposes (a level declared per leaf, plus an owner-signed
// minimum for the guild): when that minimum excludes v0.57, deliverMessage
// drops a delete with no signature. Until then this function is the limit.
func (s *Service) applyDelete(targetID string, bySender []byte, channelID string, signed bool) {
	force := false
	s.mu.RLock()
	guildID := s.channelToGuild[channelID]
	s.mu.RUnlock()
	if signed && guildID != "" && !s.noModerators(guildID) {
		force = s.memberHasPerm(guildID, accountFingerprintOf(bySender), PermManageMessages)
	}
	deleted, ok, err := s.store.MarkDeleted(targetID, bySender, force)
	if err != nil || !ok {
		return
	}
	if s.erasesDeletedBodies(guildID) {
		if s.store.EraseContent(targetID) == nil {
			s.releaseBlobs(targetID)
		}
	} else {
		// The body stays for reveal; a large file it named does not.
		s.reapOrphanFiles()
	}
	s.emitMessage(deleted)
}

// erasesDeletedBodies reports whether this device erases the body of a
// message deleted for everyone in guildID by a live delete. (A tombstone that
// history sync brings never keeps a body; see store.UpsertSyncedMessage.)
//
// Only a device that may reveal a deleted message keeps its body: one whose
// account holds ManageMessages in a guild that has moderators (see
// RevealDeleted). Every other device erases it at rest. A direct message, one
// to one or a group, has no moderators, so there unsend actually unsends on
// every side.
//
// The decision is made once, when the delete is applied. A device that gains
// ManageMessages later has nothing to reveal for what it erased before, and a
// device that loses it keeps what it kept until Empty trash.
func (s *Service) erasesDeletedBodies(guildID string) bool {
	s.mu.RLock()
	_, ok := s.guilds[guildID]
	s.mu.RUnlock()
	if !ok {
		return false
	}
	return s.noModerators(guildID) || !s.hasPerm(guildID, PermManageMessages)
}

// ExpireMessage erases THIS device's copy of a disappearing message whose
// embedded TTL has elapsed. It is purely local (no broadcast, no permission
// check): the expiry was set by the message's own MLS-authenticated author and
// travels in the synced content, so every device independently sweeps and
// erases at the same wall-clock time — that's what makes it vanish on all sides
// without any extra coordination. Idempotent; the content is wiped for real
// (EraseContent), so an expired message leaves no recoverable trace here.
func (s *Service) ExpireMessage(channelID, messageID string) error {
	deleted, ok, err := s.store.MarkDisappeared(messageID) // labelled "disappeared", not "deleted"
	if err != nil || !ok {
		return err
	}
	if s.store.EraseContent(messageID) == nil {
		s.releaseBlobs(messageID)
	}
	deleted.Expired = true
	s.emitMessage(deleted)
	return nil
}

// EmptyTrash permanently erases the retained bodies of soft-deleted messages so
// "Show original" has nothing left to reveal. With a guildID it scopes to that
// guild's channels; empty scopes to the whole device. Returns rows scrubbed.
func (s *Service) EmptyTrash(guildID string) (int, error) {
	var channelIDs []string
	if guildID != "" {
		// An empty list means every channel to the store, so a guild this
		// device does not know, or one with no channels left, must stop here
		// rather than empty the whole device's trash (review 23).
		s.mu.RLock()
		g, ok := s.guilds[guildID]
		if ok {
			for _, c := range g.Channels {
				channelIDs = append(channelIDs, c.ID)
			}
		}
		s.mu.RUnlock()
		if !ok {
			return 0, fmt.Errorf("app: unknown guild %s", guildID)
		}
		if len(channelIDs) == 0 {
			return 0, nil
		}
	}
	withBlobs, err := s.store.DeletedWithBlobs(channelIDs)
	if err != nil {
		return 0, err
	}
	n, err := s.store.PurgeDeletedContent(channelIDs)
	if err == nil {
		for _, id := range withBlobs {
			s.releaseBlobs(id)
		}
	}
	if err == nil && n > 0 {
		s.emitGuildUpdate() // reloads messages; revealed content is now gone
	}
	return n, err
}

// RevealDeleted returns the original text of a soft-deleted GUILD message, for a
// moderator. It is gated on MANAGE_MESSAGES here, but the real protection is
// that the content only EXISTS to reveal in guilds — DM deletes erase it (see
// applyDelete), so there is nothing to return for a DM even to its participant.
// It answers only for a deleted message held in the channel it names, the
// channel whose guild the permission was checked in.
func (s *Service) RevealDeleted(channelID, messageID string) (string, error) {
	s.mu.RLock()
	guildID, ok := s.channelToGuild[channelID]
	s.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("app: unknown channel %s", channelID)
	}
	if s.noModerators(guildID) {
		return "", fmt.Errorf("app: deleted direct messages can't be recovered")
	}
	if !s.hasPerm(guildID, PermManageMessages) {
		return "", fmt.Errorf("app: only moderators can view deleted messages")
	}
	m, held, err := s.store.MessageByID(messageID)
	if err != nil {
		return "", err
	}
	if !held || m.ChannelID != channelID || !m.Deleted {
		return "", fmt.Errorf("app: no deleted message %s in this channel", messageID)
	}
	body, err := s.store.MessageContent(messageID)
	if err != nil {
		return "", err
	}
	if body == "" {
		// Erased when the delete was applied (this device could not reveal it
		// then), when history sync brought the delete, or by Empty trash.
		return "", fmt.Errorf("app: this device did not keep the deleted message")
	}
	return body, nil
}

// trackGuild records a guild in memory and subscribes to its control and
// channel topics so inbound commits and messages are processed. Every caller
// but the startup load is the guild ARRIVING on this device — a join, a
// create, a DM opened, a linked device adopting the account's guilds — and
// the moment is stamped (arrival.go) before any of its history can follow.
func (s *Service) trackGuild(g *domain.Guild) {
	s.noteGuildArrival(g)
	s.trackGuildFromDisk(g)
	// Arriving is being level: a create, or a Welcome at the group's epoch.
	s.markCaughtUp(g.ID)
}

// trackGuildFromDisk is trackGuild without the arrival stamp: the guild was
// already here when the process started.
func (s *Service) trackGuildFromDisk(g *domain.Guild) {
	s.mu.Lock()
	s.guilds[g.ID] = g
	for _, c := range g.Channels {
		s.channelToGuild[c.ID] = g.ID
	}
	// Fold any governance ops we already hold for this guild (loaded at startup
	// or from a prior sync) now that we know its owner.
	s.rebuildGovStateLocked(g.ID)
	s.mu.Unlock()
	// A direct conversation's topics go behind the gate before any of them
	// is subscribed (dmgate.go).
	s.gateDMTopics(g)
	// A founder-scheme guild's owner must match its group id (founderpin.go).
	s.auditFounder(g.ID)
	// A handover that landed while this device was off: sign the old
	// reign's access records again (ownerpin.go).
	s.maybeResign(g.ID)
	// A restricted channel this account was excluded from while it was away
	// is purged before anything from it is shown (chanlane.go).
	s.enforceExclusions(g.ID)

	// Recover which leaves are linked devices before anyone can ask us about
	// them; without this a restart makes every quiet second device a stranger.
	s.relearnDevices(g.GroupID)
	// Read who holds each leaf before any frame from them is judged
	// (seatcheck.go). Flag-only: it changes nothing in the group.
	s.auditSeats(g.ID, g.GroupID)

	groupID := g.GroupID
	guildID := g.ID

	// Control topic: apply commits from the owner as membership changes, then
	// refresh the UI so new/removed members show up live. Applied commits are
	// logged so this peer can serve them to members that missed them; a failed
	// apply means WE missed one (epoch gap), so pull the gap via history sync
	// instead of silently falling out of the ratchet.
	_ = s.ps.Subscribe(s.ctx, domain.ControlTopicID(groupID), func(_ peer.ID, data []byte) {
		s.receiveCommit(guildID, groupID, data)
	})
	if g.Kind == "" {
		s.offgrid.Carry(domain.ControlTopicID(groupID), groupID, transport.KindCommit)
	}

	// Guild-meta topic: MLS-encrypted metadata updates (e.g. new channels).
	_ = s.ps.Subscribe(s.ctx, domain.GuildMetaTopicID(groupID), func(_ peer.ID, ct []byte) {
		s.receiveGuildMeta(guildID, groupID, ct)
	})

	// Channel topics: decrypt, store, and surface inbound messages.
	for _, c := range g.Channels {
		channelID := c.ID
		_ = s.ps.Subscribe(s.ctx, domain.TopicID(groupID, channelID), func(_ peer.ID, ct []byte) {
			s.receiveCiphertext(groupID, ct)
		})
		if g.Kind == "" {
			s.offgrid.Carry(domain.TopicID(groupID, channelID), groupID, transport.KindMessage)
		}
		// Ephemeral typing signals, attributed to a member ACCOUNT — your own
		// included — or dropped (see receiveTyping: an unlearned device key
		// must never surface as an encoded stranger). Skipped entirely while the
		// app is off screen, and joined on the way back.
		s.subscribeTyping(guildID, groupID, channelID)
		// Watch voice presence for every voice channel so the sidebar shows who's
		// in a call without us having to join it. In a DM (and an instant
		// meeting) there's no dedicated voice channel — the single channel
		// doubles as the call room — so watch it too, or nobody sees the ring.
		if c.ChannelType() == "voice" || g.Kind == "dm" || g.Kind == "meeting" {
			s.watchVoice(groupID, channelID)
		}
	}
}

// receiveCommit judges and applies one commit for a guild, from gossip or from
// an off-grid link, and reports whether MLS applied it.
func (s *Service) receiveCommit(guildID string, groupID, data []byte) bool {
	// Governance gate: apply a membership commit only if its MLS author is
	// authorized to change membership for this guild (foundationally, the
	// owner). An unauthorized member cannot kick/add by publishing a commit —
	// honest peers drop it here. The author is read from the signed commit
	// framing, so it is unforgeable and independent of who relayed the gossip.
	sender, err := s.mls.CommitSender(s.ctx, groupID, data)
	if err != nil {
		// We can't resolve the author — almost always because this commit is
		// for an epoch ahead of us (its sender leaf isn't in our member list
		// yet). That's a gap, not an attack: pull it via history sync, which
		// re-validates authorization commit-by-commit.
		go s.syncGuildFromAnyPeer(guildID)
		return false
	}
	if !s.authorizedCommitter(guildID, sender) {
		return false // author resolved but not permitted: drop silently, no sync
	}
	// Before trying to apply it: is this the commit that removes US? We
	// cannot apply that one — the key schedule needs the leaf it blanks — so
	// without asking first, the only thing we would learn is that the guild
	// stopped making sense, which is indistinguishable from missing an
	// epoch. Asking is what turns "something is wrong" into "you were
	// removed", and it is safe to ask once screenCommit has checked the
	// commit's signature against the sender leaf, a member we just
	// confirmed holds manage-members.
	verdict, seats := s.screenCommit(guildID, groupID, data)
	switch verdict {
	case commitRemovesThisDevice:
		s.noteEvicted(guildID, evictedKicked)
		return false
	case commitRefused:
		return false
	case commitUnverified:
		// Not signed at our epoch: most often one we have not reached.
		// ApplyCommit would refuse it too; history sync re-validates.
		go s.syncGuildFromAnyPeer(guildID)
		return false
	}
	if err := s.mls.ApplyCommit(s.ctx, groupID, data); err == nil {
		s.recordCommitSeats(guildID, seats)
		s.logCommit(groupID, data)
		s.clearDisprovedEviction(guildID, groupID)
		// A commit is how a leaf appears, and a linked device's leaf carries
		// the certificate that says which account it belongs to. Reading it
		// only at startup (see trackGuild above) meant a device that joined
		// while we were running stayed unplaced for the whole session: its
		// PeerID resolved to its own device key, so it read as a stranger in
		// the peer list, was refused the member-only paths in recordPeer, and
		// only became itself after a restart. The roster is already in hand
		// here; re-reading it is cheap and commits are rare.
		s.relearnDevices(groupID)
		// A new device of a contact is news now, not on the next heal tick.
		go s.noteDeviceLeaves()
		// Membership just moved, which is rememberMembers' whole trigger: the
		// peer we could not place a moment ago may be a member now. Off the
		// gossip callback's goroutine — it writes contacts and flushes the
		// peer cache, and nothing here should hold up commit delivery.
		go s.rememberMembers()
		s.emitGuildUpdate()
		// The epoch just advanced. Any message that arrived moments BEFORE
		// this commit — the two travel different gossip topics, so their
		// order is luck — is sitting in the stash, readable now. Retrying
		// here is what makes the send-during-a-membership-change case
		// deliver in milliseconds instead of waiting for a history sync.
		s.retryPendingCiphertexts(groupID)
		s.offgrid.Accepted(data)
		return true
	}
	go s.syncGuildFromAnyPeer(guildID)
	return false
}

// guildMeta is an MLS-encrypted guild metadata update sent over the guild-meta
// topic so all members converge on shared state (channels, member display
// names). Only the fields relevant to Type are populated.
type guildMeta struct {
	Type    string         `json:"type"` // channel_added | channel_updated | category_added | profile | activity | nickname | guild_renamed
	Channel domain.Channel `json:"channel,omitempty"`
	// Opener is a new post's opening message, carried in its channel_added
	// (CreateThread). An older peer ignores it and gets the message from the
	// channel's own topic, or failing that from sync, as before.
	Opener *domain.Message `json:"opener,omitempty"`
	// OpenerSealed replaces Opener for a thread of a restricted channel: the
	// opening message sealed under the thread's channel key, with the grant
	// for that key in Grant (receivers take grants only for channels they
	// know, and this frame is how they learn this one). The announcement
	// itself goes to the whole guild; the opener must not (stage 7).
	OpenerSealed []byte          `json:"openerSealed,omitempty"`
	Category     domain.Category `json:"category,omitempty"`
	Fingerprint  string          `json:"fingerprint,omitempty"`
	Name         string          `json:"name,omitempty"`
	Status       string          `json:"status,omitempty"`
	Emoji        string          `json:"emoji,omitempty"`
	Color        string          `json:"color,omitempty"`
	Avatar       string          `json:"avatar,omitempty"`
	Banner       string          `json:"banner,omitempty"` // user profile banner (not the guild banner below)
	Presence     string          `json:"presence,omitempty"`
	TypingOn     *bool           `json:"typingOn,omitempty"` // typing_pref (Notes only): the account's choice, stamped by UpdatedAt
	Bio          string          `json:"bio,omitempty"`
	MailboxPub   []byte          `json:"mbx,omitempty"`
	MailboxPQ    [][]byte        `json:"mbxpq,omitempty"`     // profile: signed hybrid mailbox adverts (mailboxpq.go)
	Activity     *Activity       `json:"activity,omitempty"`  // profile + activity: structured now-playing
	Games        []Game          `json:"games,omitempty"`     // profile: curated game collection
	Color2       string          `json:"color2,omitempty"`    // profile: gradient partner color
	Frame        string          `json:"frame,omitempty"`     // profile: avatar frame enum id
	Effect       string          `json:"effect,omitempty"`    // profile: card effect enum id
	Style        *Style          `json:"style,omitempty"`     // profile: fine-grained style dials
	UpdatedAt    int64           `json:"updatedAt,omitempty"` // profile: owner's edit stamp (Profile.UpdatedAt)
	// ProfileSeal is the account-key signature over this profile, sealed so
	// only the account can open it (profilerecord.go). Members keep it to hand
	// the account its profile back after a phrase restore. Older builds neither
	// send nor read it.
	ProfileSeal []byte             `json:"pseal,omitempty"`
	CustomEmoji domain.CustomEmoji `json:"customEmoji,omitempty"`
	// Gif carries a guild GIF-pack record (gifs.go). Only the reference travels
	// here — the image itself is an encrypted attachment blob, fetched out of
	// band, because a GIF would not fit in a gossip frame.
	Gif   *GuildGif       `json:"gif,omitempty"`
	GovOp json.RawMessage `json:"govOp,omitempty"` // a signed governance op (roles/bans)
	// KeyID rides a "chan_key_bad" frame: the channel key the sender cannot
	// unwrap from its grant (chankeys.go).
	KeyID []byte `json:"keyId,omitempty"`
	// Bot rides a "profile" frame: the sender's own bot declaration (Profile.Bot).
	Bot bool `json:"bot,omitempty"`
	// Sealed is a "sealed" frame: a channel-naming meta frame (a receipt) for
	// a restricted channel, sealed under its key (chanlane.go).
	Sealed []byte `json:"sealed,omitempty"`
	// Grant is a chan_key: a signed channel-key grant (chankeys.go), verbatim,
	// for the same reason GovOp is raw. An older build ignores the type.
	Grant json.RawMessage `json:"grant,omitempty"`
	// Chronicle carries the owner-signed manifest of a history archive
	// (chronicle.go), verbatim. A RawMessage for the same reason GovOp is one:
	// the signature covers the exact bytes, and a decode-then-re-encode on the
	// way past would strip anything this build does not know about and leave a
	// record nobody could re-verify.
	Chronicle json.RawMessage `json:"chronicle,omitempty"`
	// LinkRecord carries an archive-link record verbatim (chronlink.go): the
	// owner's link_table, a member's link_claim, link_unlink or link_look. Raw for the
	// same reason as Chronicle; each proves itself, so any member may relay.
	LinkRecord json.RawMessage `json:"linkRecord,omitempty"`
	// BridgePolicy carries the owner-signed bridge policy (bridgepolicy.go),
	// and Persona a bridge-signed persona record (mirror.go), verbatim for the
	// reason Chronicle is. An older build ignores both types.
	BridgePolicy json.RawMessage `json:"bridgePolicy,omitempty"`
	Persona      json.RawMessage `json:"persona,omitempty"`
	// PersonaMap is the bridge's proposal of which persona each archive
	// author is (DISCORD-BRIDGE 15.2); LinkCheck its check of a claim's code
	// (15.5). Taken only from the bridge in force, by the owner's device.
	PersonaMap json.RawMessage `json:"personaMap,omitempty"`
	LinkCheck  json.RawMessage `json:"linkCheck,omitempty"`
	// BridgeStatus carries the bridge's signed status (bridgestatus.go).
	BridgeStatus json.RawMessage `json:"bridgeStatus,omitempty"`
	// guild_profile: icon/banner/description (Name reused from above).
	GuildIcon        string `json:"gIcon,omitempty"`
	GuildBanner      string `json:"gBanner,omitempty"`
	GuildDescription string `json:"gDesc,omitempty"`
	// read_marker (sent over the Notes self-group only — own devices): the user
	// read these channels through the given times (UnixMilli) on some device.
	// ChannelID/At is the single-marker form; Markers carries a coalesced batch.
	// meeting_life reuses At as the instant the meeting room expires.
	ChannelID string           `json:"channelId,omitempty"`
	At        int64            `json:"at,omitempty"`
	Markers   map[string]int64 `json:"markers,omitempty"`
	// call_take (Notes only): the peer id of the device taking the call in
	// ChannelID, stamped At (calltake.go).
	Device string `json:"device,omitempty"`
	// delivered: ids (in ChannelID) the sender has received and applied.
	// read_receipt: our messages in ChannelID sent after Since and up to At
	// (both UnixMilli) have been read. receipts_pref (Notes only): the
	// account's read-receipts setting. See receipts.go.
	MsgIDs   []string      `json:"msgIds,omitempty"`
	Since    int64         `json:"since,omitempty"`
	Receipts *receiptsPref `json:"receipts,omitempty"`
	// hide_marker (Notes self-group only): "Delete for me" ops, channel → ids.
	Hides []store.HideRec `json:"hides,omitempty"`
	// chat_prefs (Notes self-group only, like read_marker): the changed chats'
	// pin and archive records. Never sent to any other group.
	ChatPrefs map[string]store.ChatPref `json:"chatPrefs,omitempty"`

	// forum_tags: replace the tag palette of the forum named by ChannelID.
	// Its own type rather than a field on channel_updated, because that message
	// is built from a bare four-field Channel — folding the palette in would
	// make every "move this channel" announcement wipe the forum's tags.
	ForumTags []domain.ForumTag `json:"forumTags,omitempty"`
	// forum_banner: a FORUM's own artwork — a data URI or "preset:<id>". Named
	// distinctly from Banner above, which is a member's profile banner, because
	// the two ride the same struct and confusing them would put a member's
	// picture on a channel.
	ForumBanner string `json:"forumBanner,omitempty"`
	// channel_view: how the text channel named by ChannelID is drawn, "" or
	// "dashboard" (dashboard.go). Its own type for the reason forum_tags has
	// one: channel_updated carries a bare Channel, and a build that predates
	// views would send every move without it and clear the view on arrival.
	ChannelView string `json:"chView,omitempty"`
	// post_meta: board state for the forum post named by ChannelID. POINTERS,
	// so "field absent" is distinguishable from "field set to false" — a nil
	// PostSolved means unchanged, not reopen. Each is authorized separately
	// (see applyPostMeta): tagging and answering are the author's or a
	// moderator's, pinning is a moderator's alone.
	PostTags   *[]string `json:"ptags,omitempty"`
	PostPinned *bool     `json:"ppin,omitempty"`
	PostSolved *bool     `json:"psolved,omitempty"`
	PostLocked *bool     `json:"plock,omitempty"`

	// event_upserted carries a full calendar event — create and edit share the
	// lane, told apart on receive by whether the id is already known (events.go
	// gates each arm separately). event_removed and event_rsvp name their
	// target via EventID; RSVP is the SENDER'S OWN answer (going|maybe|no, or
	// "" to clear). Its own lane rather than a field on event_upserted, because
	// an RSVP binds to the authenticated sender while an upsert speaks for the
	// event's author — folding them together would let an author rewrite the
	// attendee list with every edit.
	Event   *domain.Event `json:"event,omitempty"`
	EventID string        `json:"eventId,omitempty"`
	RSVP    string        `json:"rsvp,omitempty"`

	// story: a Moments announce (story.go). The record is SELF-SIGNED by its
	// author — unlike most meta above, whose authority is the MLS sender
	// alone — because the same record is later re-served over history sync,
	// where the responder attests nothing.
	Story *storyRecord `json:"story,omitempty"`
	// storyDel: the author's signed retraction of one of their stories —
	// signed for the same reason the story itself is.
	StoryDel *storyDelete `json:"storyDel,omitempty"`
}

// applyProfileMeta is the receive half of a gossiped profile announce. Its own
// method (rather than a switch arm) so tests can drive the gate directly, the
// way channel renames do.
func (s *Service) applyProfileMeta(guildID, actor string, m guildMeta) {
	// A profile only speaks for its own author. The self-reported Fingerprint
	// must equal the MLS-authenticated sender, or a member could overwrite any
	// other member's cached identity — and, via MailboxPub, silently redirect
	// their offline mail. Bind it to the authenticated actor.
	if m.Fingerprint != "" && m.Fingerprint != actor {
		return
	}
	// First time we see this member: reply with our own profile so the
	// newcomer learns us too (bounded — only on genuinely new members).
	// Our own account's announce (a linked device speaking to peers) is a
	// no-op here: learnProfile never binds our own fingerprint, and devices
	// converge over the device hello, which carries the STORED profile rather
	// than this presentation copy (see selfStoredProfile).
	// Forced, because the newcomer was not there for our last announce and the
	// skip-if-unchanged rule would otherwise leave them with nothing. Bounded:
	// learnProfile reports true only for a member we had never seen.
	if s.learnProfile(actor, profileFromFrame(m)) {
		s.announceProfileForce(guildID)
	}
	if m.Bot {
		s.noteDeclaredBot(actor)
		s.autoMarkBot(guildID, actor, false)
	}
	s.keepProfileRecord(actor, profileFromFrame(m), m.ProfileSeal)
}

// profileFrame and profileFromFrame are the profile announce's encoder and its
// decoder. They sit together because they are one list read twice, and a field
// added to the struct but only to one of them is a field that travels and never
// arrives — or arrives as a blank and clears what the receiver had.
func profileFrame(p Profile, fingerprint string) guildMeta {
	return guildMeta{
		Type: "profile", Fingerprint: fingerprint,
		Name: p.Name, Status: p.Status, Emoji: p.Emoji, Color: p.Color, Avatar: p.Avatar,
		Banner: p.Banner, Presence: p.Presence, Bio: p.Bio, MailboxPub: p.MailboxPub, MailboxPQ: p.MailboxPQ,
		Activity: p.Activity, Games: p.Games,
		Color2: p.Color2, Frame: p.Frame, Effect: p.Effect, Style: p.Style,
		UpdatedAt: p.UpdatedAt, Bot: p.Bot,
	}
}

func profileFromFrame(m guildMeta) Profile {
	return Profile{
		Name: m.Name, Status: m.Status, Emoji: m.Emoji, Color: m.Color, Avatar: m.Avatar,
		Banner: m.Banner, Presence: m.Presence, Bio: m.Bio, MailboxPub: m.MailboxPub, MailboxPQ: m.MailboxPQ,
		Activity: m.Activity, Games: m.Games,
		Color2: m.Color2, Frame: m.Frame, Effect: m.Effect, Style: m.Style,
		UpdatedAt: m.UpdatedAt, Bot: m.Bot,
	}
}

// announceProfileAll broadcasts this peer's display name to every guild it is in.
func (s *Service) announceProfileAll() {
	if s.host == nil {
		return // no network (unit tests), as tellOwnDevices
	}
	s.mu.RLock()
	ids := make([]string, 0, len(s.guilds))
	for id := range s.guilds {
		ids = append(ids, id)
	}
	s.mu.RUnlock()
	for _, id := range ids {
		s.announceProfile(id)
	}
}

// profileAnnounce is what we last said about ourselves in one guild, and which
// of that guild's connected members were there to hear it.
type profileAnnounce struct {
	stamp string
	heard map[peer.ID]bool
}

func heardAll(heard map[peer.ID]bool, audience []peer.ID) bool {
	for _, p := range audience {
		if !heard[p] {
			return false
		}
	}
	return true
}

// connectedMembers lists the connected peers that belong to a guild. Unlike
// memberPeers it resolves the roster ONCE and matches presence against it,
// rather than asking the MLS engine per peer — this runs per guild on every
// connect, so a dozen guilds and twenty peers must not mean 240 group reads.
func (s *Service) connectedMembers(guildID string) []peer.ID {
	fprs := s.guildMemberFingerprints(guildID)
	if len(fprs) == 0 {
		return nil
	}
	member := make(map[string]bool, len(fprs))
	for _, f := range fprs {
		member[f] = true
	}
	var out []peer.ID
	for _, p := range s.host.Peers() {
		if member[s.presence(p).Fingerprint] {
			out = append(out, p)
		}
	}
	return out
}

// announceProfile publishes this peer's profile to one guild — unless every
// member currently connected there has already heard these exact bytes.
//
// The skip is the point. An announce carries the whole profile (an avatar up to
// 64 KiB, a profile banner up to 256 KiB), MLS-encrypted and flooded to the
// guild's mesh, and it fires on every peer CONNECT: one reconnect re-announced
// to EVERY guild, and a member who drops and redials cost every other member a
// quarter-megabyte of something they already had.
//
// What it deliberately does NOT do is skip on the content alone. A publish is a
// broadcast, so it only reaches whoever is subscribed at the time, and a member
// who was offline for the change hears nothing. Tracking who was connected for
// it makes the cost proportional to genuine ignorance rather than to churn: a
// returning member's connect still produces exactly one announce, and their
// tenth reconnect produces none.
func (s *Service) announceProfile(guildID string) { s.publishProfile(guildID, false) }

// announceProfileForce publishes regardless. Callers that need it: a member we
// have just met for the first time, a (re)join, and a re-add heal — cases where
// the group's membership or our own leaf moved under us.
func (s *Service) announceProfileForce(guildID string) { s.publishProfile(guildID, true) }

// publishProfile does the work and reports whether anything went on the wire.
func (s *Service) publishProfile(guildID string, force bool) bool {
	// A profile (name, avatar, bio) is content too; see publishMeta.
	if s.mintBarred(guildID) != nil {
		return false
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	if ok {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if !ok {
		return false
	}
	meta := profileFrame(s.selfWireProfile(), s.id.Fingerprint())
	meta.ProfileSeal = s.profileSealFor(profileFromFrame(meta))
	payload, _ := json.Marshal(meta)
	// The nickname rides along, so it is part of what "unchanged" means.
	nick := s.NickOf(guildID, s.id.Fingerprint())
	stamp := digestRaw([]byte(string(payload) + nick))
	// Whose ears are actually in the room. Strangers (rendezvous, DHT, relay
	// candidates) are excluded deliberately: they cannot read this topic, and
	// counting them would put us back to announcing on every stray dial.
	audience := s.connectedMembers(guildID)
	if !force {
		s.mu.RLock()
		prev, ok := s.announcedProfile[guildID]
		s.mu.RUnlock()
		if ok && prev.stamp == stamp && heardAll(prev.heard, audience) {
			return false
		}
	}
	ct, err := s.mls.Encrypt(s.ctx, groupID, payload)
	if err != nil {
		return false
	}
	if err := s.ps.Publish(s.ctx, domain.GuildMetaTopicID(groupID), ct); err != nil {
		return false // not published: don't record it as said
	}
	heard := make(map[peer.ID]bool, len(audience))
	for _, p := range audience {
		heard[p] = true
	}
	s.mu.Lock()
	s.announcedProfile[guildID] = profileAnnounce{stamp: stamp, heard: heard}
	s.mu.Unlock()

	// Piggyback our own per-guild nickname (if any) so new members learn it at
	// the same time they learn our profile.
	if nick != "" {
		s.publishMeta(groupID, guildMeta{Type: "nickname", Fingerprint: s.id.Fingerprint(), Name: nick})
	}
	return true
}

// SetNickname sets (or, with an empty nick, clears) this member's own display
// name inside one guild. It shadows the global profile name for that guild only.
// The change is persisted locally and announced to the other members.
// nickAllowed decides whether `actor` may set `target`'s nickname in a guild.
// You may always rename yourself. Renaming someone else needs MANAGE_MEMBERS —
// and you must outrank them, so a moderator cannot rename the owner or a peer
// of equal standing. Same shape as the kick/ban gate: authority is never
// self-asserted, it's replayed from the signed op log.
func (s *Service) nickAllowed(guildID, actor, target string) bool {
	if actor == "" || target == "" {
		return false
	}
	if actor == target {
		return true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.guilds[guildID]; !ok {
		return false
	}
	owner := s.effectiveOwnerLocked(guildID)
	st := s.govState[guildID]
	if !st.Can(owner, actor, PermManageMembers) {
		return false
	}
	if target == owner {
		return false // nobody renames the owner but the owner
	}
	return actor == owner || st.topPosition(owner, actor) > st.topPosition(owner, target)
}

// SetMemberNickname sets ANOTHER member's per-guild nickname (a moderator
// action). The same gate runs on every peer that receives it, so a client that
// skips this check convinces nobody.
func (s *Service) SetMemberNickname(guildID, fingerprint, nick string) error {
	if err := s.mintBarred(guildID); err != nil { // see publishMeta
		return err
	}
	nick = strings.TrimSpace(nick)
	nick = clampBytes(nick, maxNameBytes)
	if !s.nickAllowed(guildID, s.id.Fingerprint(), fingerprint) {
		return fmt.Errorf("app: you can't change that member's nickname")
	}
	if err := s.refuseCollidingNick(guildID, fingerprint, nick); err != nil {
		return err
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	if ok {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if !ok {
		return fmt.Errorf("app: unknown guild %q", guildID)
	}
	s.rememberNick(guildID, fingerprint, nick)
	s.publishMeta(groupID, guildMeta{Type: "nickname", Fingerprint: fingerprint, Name: nick})
	s.emitGuildUpdate()
	return nil
}

func (s *Service) SetNickname(guildID, nick string) error {
	if err := s.mintBarred(guildID); err != nil { // see publishMeta
		return err
	}
	nick = strings.TrimSpace(nick)
	nick = clampBytes(nick, maxNameBytes)
	// A nickname that would be drawn with the guard's mark is refused, with
	// the reason (nameguard.go). A profile name is global and is not.
	if err := s.refuseCollidingNick(guildID, s.id.Fingerprint(), nick); err != nil {
		return err
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	if ok {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if !ok {
		return fmt.Errorf("app: unknown guild %q", guildID)
	}
	s.rememberNick(guildID, s.id.Fingerprint(), nick)
	s.publishMeta(groupID, guildMeta{Type: "nickname", Fingerprint: s.id.Fingerprint(), Name: nick})
	s.emitGuildUpdate()
	return nil
}

// CreateChannel adds a channel to a guild and announces it (MLS-encrypted) to
// the other members so they add it too. ctype is "" (text), "voice", or
// "announcement"; category is a category ID or "".
func (s *Service) CreateChannel(guildID, name, ctype, category string) (domain.Channel, error) {
	return s.createChannelWithID(guildID, domain.NewID(), name, ctype, category, true)
}

// createChannelWithID is CreateChannel under a given id: the bridge's rooms
// take derived ids (bridgeChannelID), so two of the owner's devices adding
// the same Discord channel make one channel, not two. notice posts the
// "created this channel" line; a channel made to hold an import or a mirror
// posts none, since its history is older than the line would say.
func (s *Service) createChannelWithID(guildID, id, name, ctype, category string, notice bool) (domain.Channel, error) {
	if err := s.mintBarred(guildID); err != nil { // see issueGovOp
		return domain.Channel{}, err
	}
	if !s.hasPerm(guildID, PermManageChannels) {
		return domain.Channel{}, fmt.Errorf("app: you don't have permission to manage channels")
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	var pos int
	if ok {
		groupID = g.GroupID
		pos = len(g.Channels)
	}
	s.mu.RUnlock()
	if !ok {
		return domain.Channel{}, fmt.Errorf("app: unknown guild %s", guildID)
	}
	if strings.TrimSpace(name) == "" {
		return domain.Channel{}, fmt.Errorf("app: channel name is empty")
	}
	switch ctype {
	case "", "text", "voice", "announcement", "forum":
	default:
		return domain.Channel{}, fmt.Errorf("app: unknown channel type %q", ctype)
	}

	ch := domain.Channel{
		ID: id, GuildID: guildID, Name: strings.TrimSpace(name),
		Type: ctype, Category: category, Position: pos,
	}
	s.addChannel(guildID, ch)
	// addChannel refuses an id bound elsewhere (another guild's channel) or
	// already held; nothing is announced for a channel this device lacks
	// (review 25, G2).
	s.mu.RLock()
	bound := s.channelToGuild[ch.ID] == guildID
	s.mu.RUnlock()
	if !bound {
		return domain.Channel{}, fmt.Errorf("app: channel id %s is taken", ch.ID)
	}

	// Announce to members (encrypted so non-members never learn the channel).
	payload, _ := json.Marshal(guildMeta{Type: "channel_added", Channel: ch})
	ct, err := s.mls.Encrypt(s.ctx, groupID, payload)
	if err != nil {
		return domain.Channel{}, fmt.Errorf("app: encrypt guild meta: %w", err)
	}
	if err := s.ps.Publish(s.ctx, domain.GuildMetaTopicID(groupID), ct); err != nil {
		return domain.Channel{}, err
	}
	s.logChannelOp(guildID, "channel_create", ch.ID, ch.Name)
	// Note the creation in the new channel itself (text channels only — voice
	// channels have no chat feed).
	if notice && ch.ChannelType() != "voice" {
		s.sendSystem(ch.ID, "created this channel")
	}
	return ch, nil
}

// logChannelOp records a channel change in the moderation log. The change
// itself already happened and travelled on the guild-meta lane — this is the
// signed receipt, and it is separate for a reason: the meta lane carries
// advisory layout that any member's client applies, while the log has to be
// something a reader can check for themselves years later.
//
// Best effort on purpose. A guild whose gossip is briefly unhappy should still
// get its channel renamed; losing the audit row is a smaller failure than
// refusing the action, and the row is gossiped and synced like every other op,
// so it converges on its own.
func (s *Service) logChannelOp(guildID, kind, channelID, name string) {
	if channelID == "" {
		return
	}
	_ = s.issueGovOp(guildID, govOp{Type: kind, ChannelID: channelID, Name: name})
}

// logGuildOp is logChannelOp for the guild-wide records (rename, emoji), which
// name a thing rather than a channel.
func (s *Service) logGuildOp(guildID, kind, name string) {
	if name == "" {
		return
	}
	_ = s.issueGovOp(guildID, govOp{Type: kind, Name: name})
}

// CreateCategory adds a sidebar category and announces it to members.
func (s *Service) CreateCategory(guildID, name string) (domain.Category, error) {
	if err := s.mintBarred(guildID); err != nil { // see issueGovOp
		return domain.Category{}, err
	}
	if !s.hasPerm(guildID, PermManageChannels) {
		return domain.Category{}, fmt.Errorf("app: you don't have permission to manage channels")
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	s.mu.RUnlock()
	if !ok {
		return domain.Category{}, fmt.Errorf("app: unknown guild %s", guildID)
	}
	groupID = g.GroupID
	if strings.TrimSpace(name) == "" {
		return domain.Category{}, fmt.Errorf("app: category name is empty")
	}
	cat := domain.Category{ID: domain.NewID(), GuildID: guildID, Name: strings.TrimSpace(name)}
	_ = s.store.SaveCategory(cat)
	s.emitGuildUpdate()
	s.publishMeta(groupID, guildMeta{Type: "category_added", Category: cat})
	// Same split the channel ops use: the meta frame carries the LAYOUT, the
	// signed op records the DECISION. A category is where a community's rooms
	// live, and "who folded half the sidebar into a category called Archive"
	// is the same question as "who deleted #introductions".
	s.logChannelOp(guildID, "category_create", cat.ID, cat.Name)
	return cat, nil
}

// RenameCategory renames a sidebar category. Requires ManageChannels.
//
// Its absence was a real trap rather than a missing nicety: the only way to
// fix a typo was to delete the category and make a new one, which mints a NEW
// id and orphans every channel pointing at the old one on any peer that had
// not yet applied the removal.
func (s *Service) RenameCategory(guildID, categoryID, name string) error {
	if err := s.mintBarred(guildID); err != nil { // see issueGovOp
		return err
	}
	if !s.hasPerm(guildID, PermManageChannels) {
		return fmt.Errorf("app: you don't have permission to manage channels")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("app: category name is empty")
	}
	name = clampBytes(name, maxNameBytes)
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	s.mu.RUnlock()
	if !ok {
		return fmt.Errorf("app: unknown guild %s", guildID)
	}
	cats, err := s.store.Categories(guildID)
	if err != nil {
		return err
	}
	var cat domain.Category
	found := false
	for _, c := range cats {
		if c.ID == categoryID {
			cat, found = c, true
			break
		}
	}
	if !found {
		return fmt.Errorf("app: unknown category")
	}
	cat.Name = name
	if err := s.store.SaveCategory(cat); err != nil {
		return err
	}
	s.emitGuildUpdate()
	s.publishMeta(g.GroupID, guildMeta{Type: "category_renamed", Category: cat})
	s.logChannelOp(guildID, "category_rename", cat.ID, cat.Name)
	return nil
}

// DeleteChannel removes a channel for everyone. Requires ManageChannels.
func (s *Service) DeleteChannel(guildID, channelID string) error {
	if err := s.mintBarred(guildID); err != nil { // see issueGovOp
		return err
	}
	// A forum POST is member content — CreateThread needs no permission, so
	// requiring one to remove it would let anyone start a thread nobody but a
	// moderator could ever take back. Its author may delete it; so may a
	// moderator holding Manage Messages, which is the bit that already governs
	// removing what members wrote. Every OTHER kind of channel still needs
	// Manage Channels.
	if _, _, isPost := s.postAndForum(guildID, channelID); isPost {
		if !s.mayCuratePost(guildID, channelID, s.id.Fingerprint()) {
			return fmt.Errorf("app: only the author or a moderator can delete this post")
		}
	} else if !s.hasPerm(guildID, PermManageChannels) {
		return fmt.Errorf("app: you don't have permission to manage channels")
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	if ok {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if !ok {
		return fmt.Errorf("app: unknown guild %s", guildID)
	}
	// The name has to be read BEFORE the channel goes, or the log entry says
	// "deleted a channel" — which is the least useful half of the only question
	// anyone asks it afterwards.
	name := s.channelName(guildID, channelID)
	_, _, isPost := s.postAndForum(guildID, channelID)
	s.applyChannelRemoved(guildID, channelID)
	s.publishMeta(groupID, guildMeta{Type: "channel_removed", Channel: domain.Channel{ID: channelID}})
	// A forum post is member content, not a moderation act — anyone may start
	// one and its author may take it back — so it does not go in the log. Only
	// the destruction of a room does.
	if !isPost {
		s.logChannelOp(guildID, "channel_delete", channelID, name)
	}
	return nil
}

// channelName is a channel's current name, or "" if we do not have it.
func (s *Service) channelName(guildID, channelID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, ok := s.guilds[guildID]
	if !ok {
		return ""
	}
	for _, c := range g.Channels {
		if c.ID == channelID {
			return c.Name
		}
	}
	return ""
}

// applyChannelRemoved drops a channel locally (from any source).
// channelGuild returns the guild a channel is currently mapped to.
func (s *Service) channelGuild(channelID string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, ok := s.channelToGuild[channelID]
	return g, ok
}

// channelInGuild reports whether a channel is known to belong to guildID. Used
// to scope inbound guild-meta store mutations so a member of one guild cannot
// touch another guild's channel by naming its ID.
func (s *Service) channelInGuild(channelID, guildID string) bool {
	g, ok := s.channelGuild(channelID)
	return ok && g == guildID
}

// channelByID returns a copy of one channel record, or the zero value.
func (s *Service) channelByID(guildID, channelID string) domain.Channel {
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, ok := s.guilds[guildID]
	if !ok {
		return domain.Channel{}
	}
	for _, c := range g.Channels {
		if c.ID == channelID {
			return c
		}
	}
	return domain.Channel{}
}

// channelNameLimit is how many bytes a channel's name may be.
//
// A thread's name is a forum post's TITLE — the one channel name an ordinary
// member writes, and a sentence rather than a label. It gets the title budget;
// everything else keeps the sidebar-sized 80. Both are byte budgets because
// that is what goes on the wire, and both are enforced with clampBytes or a
// refusal, never a raw slice.
func channelNameLimit(c domain.Channel) int {
	if c.ChannelType() == "thread" {
		return maxTitleBytes
	}
	return 80
}

func (s *Service) applyChannelRemoved(guildID, channelID string) {
	s.mu.Lock()
	if g, ok := s.guilds[guildID]; ok {
		out := g.Channels[:0]
		for _, c := range g.Channels {
			if c.ID != channelID {
				out = append(out, c)
			}
		}
		g.Channels = out
		delete(s.channelToGuild, channelID)
	}
	s.mu.Unlock()
	_ = s.store.DeleteChannel(channelID)
	s.forgetChannelSecrets(channelID)
	s.sealedWaiting.dropChannel(channelID)
	s.reapOrphanFiles()
	_ = s.store.DeleteReadState([]string{channelID})
	s.dropChatPrefs([]string{channelID})
	s.emitGuildUpdate()
}

// DeleteCategory removes a category (its channels stay, un-categorized).
// Requires ManageChannels.
func (s *Service) DeleteCategory(guildID, categoryID string) error {
	if err := s.mintBarred(guildID); err != nil { // see issueGovOp
		return err
	}
	if !s.hasPerm(guildID, PermManageChannels) {
		return fmt.Errorf("app: you don't have permission to manage channels")
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	if ok {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if !ok {
		return fmt.Errorf("app: unknown guild %s", guildID)
	}
	// The name has to be read BEFORE the removal, or the audit row records a
	// deletion with a blank where the only useful half of it goes.
	name := ""
	if cats, err := s.store.Categories(guildID); err == nil {
		for _, c := range cats {
			if c.ID == categoryID {
				name = c.Name
				break
			}
		}
	}
	s.applyCategoryRemoved(guildID, categoryID)
	s.publishMeta(groupID, guildMeta{Type: "category_removed", Category: domain.Category{ID: categoryID}})
	s.logChannelOp(guildID, "category_delete", categoryID, name)
	return nil
}

// applyCategoryRemoved drops a category locally and un-categorizes its channels.
//
// Positions are per category, so a channel at the top of a category is at 0,
// and dropping it into the uncategorized list as it was put it between
// channels already there ("general, news, general…"). The orphans now follow
// the existing uncategorized channels, in their old order. Every peer holds the
// same positions, so every peer that runs this lands on the same order.
func (s *Service) applyCategoryRemoved(guildID, categoryID string) {
	type moved struct {
		id, typ, topic string
		pos            int
	}
	var out []moved
	s.mu.Lock()
	if g, ok := s.guilds[guildID]; ok {
		next := 0
		var orphans []int
		for i := range g.Channels {
			c := g.Channels[i]
			switch {
			case c.Category == categoryID:
				orphans = append(orphans, i)
			case c.Category == "" && c.Parent == "" && c.Position >= next:
				next = c.Position + 1
			}
		}
		sort.SliceStable(orphans, func(a, b int) bool {
			ca, cb := g.Channels[orphans[a]], g.Channels[orphans[b]]
			if ca.Position != cb.Position {
				return ca.Position < cb.Position
			}
			return ca.ID < cb.ID
		})
		for _, i := range orphans {
			g.Channels[i].Category = ""
			g.Channels[i].Position = next
			next++
			c := g.Channels[i]
			out = append(out, moved{c.ID, c.Type, c.Topic, c.Position})
		}
	}
	s.mu.Unlock()
	for _, m := range out {
		_ = s.store.UpdateChannelMeta(m.id, m.typ, "", m.pos, m.topic)
	}
	_ = s.store.DeleteCategory(guildID, categoryID)
	s.emitGuildUpdate()
}

// SetChannelMeta changes a channel's type/category/position/topic and announces it.
// validChannelType reports whether a channel type is one we know how to render.
// The type now travels on channel_updated whenever anyone converts a channel,
// so it's worth saying explicitly what's allowed rather than storing whatever
// string turns up: an unknown type renders as nothing in particular, and a peer
// with ManageChannels shouldn't be able to put a channel into a state the UI
// has no case for. "" is accepted and means text, as it always has.
func validChannelType(t string) bool {
	switch t {
	case "", "text", "voice", "announcement", "forum", "thread":
		return true
	}
	return false
}

func (s *Service) SetChannelMeta(guildID, channelID, ctype, category string, position int, topic string) error {
	if err := s.mintBarred(guildID); err != nil { // see issueGovOp
		return err
	}
	if !s.hasPerm(guildID, PermManageChannels) {
		return fmt.Errorf("app: you don't have permission to manage channels")
	}
	if !validChannelType(ctype) {
		return fmt.Errorf("app: unknown channel type %q", ctype)
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	if ok {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if !ok {
		return fmt.Errorf("app: unknown guild %s", guildID)
	}
	topic = strings.TrimSpace(topic)
	wasCategory, wasTopic, wasType, wasPosition := "", "", "", 0
	var links []string
	s.mu.RLock()
	for _, c := range g.Channels {
		if c.ID == channelID {
			wasCategory, wasTopic, wasType, wasPosition = c.Category, c.Topic, c.ChannelType(), c.Position
			links = slices.Clone(c.Links)
		}
	}
	s.mu.RUnlock()
	_ = s.store.UpdateChannelMeta(channelID, ctype, category, position, topic)
	unviewed, viewedCh := false, domain.Channel{}
	s.mu.Lock()
	for i := range g.Channels {
		if g.Channels[i].ID == channelID {
			g.Channels[i].Type = ctype
			g.Channels[i].Category = category
			g.Channels[i].Position = position
			g.Channels[i].Topic = topic
			if g.Channels[i].View != "" {
				sanitizeChannelView(&g.Channels[i]) // a view lives only on text
				unviewed = g.Channels[i].View == ""
				viewedCh = g.Channels[i]
			}
		}
	}
	s.mu.Unlock()
	if unviewed {
		_ = s.store.UpdateChannelForumMeta(viewedCh)
	}
	if ctype == "voice" {
		s.watchVoice(groupID, channelID) // idempotent; see receiveGuildMeta
	}
	s.emitGuildUpdate()
	// The ops go out before the frame: a receiver settles from its log right
	// after applying the frame, and an op that arrived second would have it
	// put the old type back for a moment.
	//
	// Only a MOVE is worth a row. This call is also how a drag within a category
	// settles positions and how a topic gets edited, and a log that prints a
	// line every time somebody nudges a channel up two places is a log nobody
	// reads. The category is what changes who can find the channel.
	//
	// The move and the topic are also what a member who was offline catches up
	// from: the meta frame reaches only who is online, the log reaches everyone
	// (channelname.go). So the move says where to, in fields older builds
	// already relay (Add marks it as one that does), and a topic and a type
	// each get an op of their own; a build that does not know that type lists
	// it as an operation it does not recognise and relays it untouched.
	if category != wasCategory {
		_ = s.issueGovOp(guildID, govOp{Type: "channel_move", ChannelID: channelID,
			Name: s.channelName(guildID, channelID), Target: category, Add: true})
	}
	if topic != wasTopic {
		_ = s.issueGovOp(guildID, govOp{Type: "channel_topic", ChannelID: channelID, Name: topic})
	}
	// A conversion: without it a device that was away for one kept the old
	// type for good, and an announcement turned into a dashboard never drew
	// its grid there.
	if wasType != "" && (domain.Channel{Type: ctype}).ChannelType() != wasType {
		_ = s.issueGovOp(guildID, govOp{Type: "channel_type", ChannelID: channelID, Name: ctype})
	}
	// The order within the category, for the same reason. It names the
	// category it is an order in, so a place logged in a category that was
	// later deleted does not pull the channel about (loggedChannels). The
	// moderation log does not print these (govlog.js).
	if wasType != "" && (position != wasPosition || category != wasCategory) {
		_ = s.issueGovOp(guildID, govOp{Type: "channel_position", ChannelID: channelID, Position: position, Target: category})
	}
	s.publishMeta(groupID, guildMeta{Type: "channel_updated",
		// The links ride along: a receiver takes the frame's list as it is
		// (receiveGuildMeta), and a frame without it cleared where an
		// announcement channel publishes every time somebody moved it.
		Channel: domain.Channel{ID: channelID, GuildID: guildID, Type: ctype, Category: category, Position: position, Topic: topic, Links: links}})
	return nil
}

// RenameChannel renames a channel for everyone (ManageChannels). The name rides
// its own meta type — channel_updated deliberately carries a bare four-field
// Channel, so folding the name in there would erase it on every move.
func (s *Service) RenameChannel(guildID, channelID, name string) error {
	if err := s.mintBarred(guildID); err != nil { // see issueGovOp
		return err
	}
	if !s.hasPerm(guildID, PermManageChannels) {
		return fmt.Errorf("app: you don't have permission to manage channels")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("app: channel name is empty")
	}
	limit := channelNameLimit(s.channelByID(guildID, channelID))
	if len(name) > limit {
		return fmt.Errorf("app: name is too long (%d bytes max)", limit)
	}
	updated, groupID, ok := s.mutateChannel(guildID, channelID, func(c *domain.Channel) bool {
		if c.Name == name {
			return false
		}
		c.Name = name
		return true
	})
	if !ok {
		if updated.Name == name {
			return nil // renamed to itself: nothing to say
		}
		return fmt.Errorf("app: unknown channel %s", channelID)
	}
	_ = s.store.UpdateChannelName(channelID, name)
	s.publishMeta(groupID, guildMeta{Type: "channel_renamed", ChannelID: channelID, Name: name})
	s.logChannelOp(guildID, "channel_rename", channelID, name)
	return nil
}

// applyChannelRename is the receive half of RenameChannel, mirroring its checks.
func (s *Service) applyChannelRename(guildID, actor, channelID, name string) {
	if channelID == "" || !s.memberHasPerm(guildID, actor, PermManageChannels) {
		return
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > channelNameLimit(s.channelByID(guildID, channelID)) {
		return
	}
	if !s.channelInGuild(channelID, guildID) {
		return
	}
	s.mutateChannel(guildID, channelID, func(c *domain.Channel) bool {
		if c.Name == name {
			return false
		}
		c.Name = name
		return true
	})
	_ = s.store.UpdateChannelName(channelID, name)
	// A frame that lost a concurrent rename must not get the last word just by
	// arriving last; the log decides (channelname.go).
	s.settleChannelLayout(guildID)
}

// SetChannelLinks records which channels an ANNOUNCEMENT channel publishes to
// (ManageChannels). Links must be text channels of the same guild; the
// announcement channel itself and anything unknown are dropped. Synced to
// members over the channel_updated meta lane, like categories.
func (s *Service) SetChannelLinks(guildID, channelID string, links []string) error {
	if err := s.mintBarred(guildID); err != nil { // see publishMeta
		return err
	}
	if !s.hasPerm(guildID, PermManageChannels) {
		return fmt.Errorf("app: you don't have permission to manage channels")
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	valid := map[string]bool{}
	if ok {
		groupID = g.GroupID
		for _, c := range g.Channels {
			if c.ID != channelID && c.ChannelType() == "text" && c.Parent == "" {
				valid[c.ID] = true
			}
		}
	}
	s.mu.RUnlock()
	if !ok {
		return fmt.Errorf("app: unknown guild %s", guildID)
	}
	// A restricted announcement channel publishes nowhere: a published copy
	// lands in a channel the whole guild reads (chanaccess.go).
	if len(links) > 0 && s.channelRestricted(guildID, channelID) {
		return fmt.Errorf("app: a channel with restricted access can't publish to other channels")
	}
	// The bot rule does not refuse publishing outright (BOT-ACCESS.md §3.4):
	// channel X may publish into Y when every bot that reads Y reads X too,
	// so no copy lands where a bot reads what it may not read at the source.
	for _, l := range links {
		if b := s.botReadsOnly(guildID, l, channelID); b != "" {
			return fmt.Errorf("app: a bot reads a channel this one would publish to and not this one; let it read here first, or leave that channel out")
		}
	}
	var clean []string
	seen := map[string]bool{}
	for _, l := range links {
		if valid[l] && !seen[l] {
			seen[l] = true
			clean = append(clean, l)
		}
	}
	s.mu.Lock()
	var updated domain.Channel
	var was []string
	for i := range g.Channels {
		if g.Channels[i].ID == channelID {
			was = g.Channels[i].Links
			g.Channels[i].Links = clean
			updated = g.Channels[i]
		}
	}
	gc := g.Clone()
	s.mu.Unlock()
	if updated.ID == "" {
		return fmt.Errorf("app: unknown channel")
	}
	_ = s.store.SaveGuild(gc)
	s.emitGuildUpdate()
	// Logged as well, before the frame: the frame reaches only who is
	// online, and catch-up adopts no field of a channel a device already
	// has (channelname.go).
	if !slices.Equal(was, clean) {
		_ = s.issueGovOp(guildID, govOp{Type: "channel_links", ChannelID: channelID, Name: encodeChannelLinks(clean)})
	}
	s.publishMeta(groupID, guildMeta{Type: "channel_updated", Channel: updated})
	return nil
}

// CreateThread opens a forum POST: a thread channel nested under a forum.
// Unlike CreateChannel this needs no ManageChannels — posts are member
// content, exactly like messages. The creator's first message rides along, as do
// the tags they picked (validated against the forum's own palette, which we
// certainly hold on this path).
func (s *Service) CreateThread(guildID, forumID, title, firstMessage string, tagIDs []string) (domain.Channel, error) {
	return s.createThreadWith(guildID, forumID, title, firstMessage, tagIDs, domain.NewThreadID(forumID))
}

// createThreadWith is CreateThread under a thread id made for forumID.
func (s *Service) createThreadWith(guildID, forumID, title, firstMessage string, tagIDs []string, threadID string) (domain.Channel, error) {
	if !domain.ThreadOf(threadID, forumID) {
		return domain.Channel{}, fmt.Errorf("app: that thread id is not of that channel")
	}
	if s.mirrorOnlyRefuses(guildID, threadID, s.id.Fingerprint(), time.Now()) {
		return domain.Channel{}, ErrMirrorOnly
	}
	// Asked first: the opening message would be refused below and the post
	// announced without it, title and all, as a success (see sendAsWith).
	if err := s.mintBarred(guildID); err != nil {
		return domain.Channel{}, err
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return domain.Channel{}, fmt.Errorf("app: a post needs a title")
	}
	title = clampBytes(title, maxTitleBytes)
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	var palette []domain.ForumTag
	isForum := false
	if ok {
		groupID = g.GroupID
		for _, c := range g.Channels {
			// Text channels too: "start a thread from this message" is the same
			// child-channel machinery a forum post rides — the parent type only
			// ever gated the UI. (ChannelType, not raw Type: text stores "".)
			if t := c.ChannelType(); c.ID == forumID && (t == "forum" || t == "text") {
				isForum = true
				palette = c.ForumTags
			}
		}
	}
	s.mu.RUnlock()
	if !ok {
		return domain.Channel{}, fmt.Errorf("app: unknown guild %s", guildID)
	}
	if !isForum {
		return domain.Channel{}, fmt.Errorf("app: threads can only be started in a forum or text channel")
	}
	if len(tagIDs) > maxPostTags {
		return domain.Channel{}, fmt.Errorf("app: a post can carry at most %d tags", maxPostTags)
	}
	known := make(map[string]bool, len(palette))
	for _, t := range palette {
		known[t.ID] = true
	}
	for _, id := range tagIDs {
		if !known[id] {
			return domain.Channel{}, fmt.Errorf("app: this forum has no tag %q", id)
		}
	}

	// The id names its parent (domain.NewThreadID): a thread of a restricted
	// channel is read only by who may read that channel, and the record's
	// parent is unsigned, so no record can say otherwise.
	ch := domain.Channel{
		ID: threadID, GuildID: guildID, Name: title, Type: "thread", Parent: forumID,
		Tags: sanitizePostTags(tagIDs),
	}
	restricted := s.channelSealed(guildID, forumID)
	if restricted && !s.canSeeChannel(guildID, forumID, s.id.Fingerprint()) {
		return domain.Channel{}, errCannotSeeHere
	}
	s.addChannel(guildID, ch)
	announce := func(opener *domain.Message) error {
		meta, err := s.threadAnnouncement(guildID, ch, opener, restricted)
		if err != nil {
			return err
		}
		payload, _ := json.Marshal(meta)
		ct, err := s.mls.Encrypt(s.ctx, groupID, payload)
		if err != nil {
			return fmt.Errorf("app: encrypt guild meta: %w", err)
		}
		return s.ps.Publish(s.ctx, domain.GuildMetaTopicID(groupID), ct)
	}
	// The opening message travels INSIDE the announcement. Published on the
	// post's own topic straight after it, as it used to be, it reached nobody:
	// every other member subscribes to that topic only once the announcement
	// has arrived, so the one message sent before then went into a topic with
	// no subscribers, the replies that followed arrived instantly, and the
	// board showed the first reply as the post until a catch-up fetched the
	// opener. It is still published on the topic too, for peers on a release
	// that does not read it from the announcement.
	announced := false
	if strings.TrimSpace(firstMessage) != "" {
		_, err := s.sendAsWith(ch.ID, firstMessage, "", "", "", "", func(m domain.Message) error {
			announced = true
			return announce(&m)
		})
		if err != nil && announced {
			return domain.Channel{}, err
		}
	}
	if !announced {
		// No body, or the send was refused before it was signed (muted, slow
		// mode): the post exists and the body can be retyped.
		if err := announce(nil); err != nil {
			return domain.Channel{}, err
		}
	}
	return ch, nil
}

// ChannelLastActivity returns the newest message time (UnixNano) in one
// channel — drives forum post ordering.
func (s *Service) ChannelLastActivity(channelID string) int64 {
	t, err := s.store.LatestTimestamp(channelID)
	if err != nil {
		return 0
	}
	return t
}

// Categories returns a guild's sidebar categories.
func (s *Service) Categories(guildID string) ([]domain.Category, error) {
	return s.store.Categories(guildID)
}

// publishMeta MLS-encrypts and publishes a guild-meta update (best-effort).
//
// Nothing leaves a copy that CannotRepairHere (mintBarred) but its way out
// (member_left) and the governance ops issueGovOp has already let through
// (gov_op, which it bars itself). Everything else on this lane carries
// content (story captions, events, forum banners and tags, GIFs, channel
// links, nicknames), encrypted to the tree the copy was restored to, which can
// still seat a member removed since.
func (s *Service) publishMeta(groupID []byte, meta guildMeta) {
	if meta.Type != "member_left" && meta.Type != "gov_op" {
		if id := s.guildIDForGroup(groupID); id != "" && s.mintBarred(id) != nil {
			return
		}
	}
	if sealableMeta[meta.Type] {
		if id := s.guildIDForGroup(groupID); id != "" {
			var ok bool
			if meta, ok = s.sealMetaFor(id, meta); !ok {
				return
			}
		}
	}
	if s.mls == nil || s.ps == nil {
		return // a Service without its network (unit tests)
	}
	payload, _ := json.Marshal(meta)
	if ct, err := s.mls.Encrypt(s.ctx, groupID, payload); err == nil {
		_ = s.ps.Publish(s.ctx, domain.GuildMetaTopicID(groupID), ct)
	}
}

// guildIDForGroup is the guild whose MLS group is groupID, or "".
func (s *Service) guildIDForGroup(groupID []byte) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for id, g := range s.guilds {
		if bytes.Equal(g.GroupID, groupID) {
			return id
		}
	}
	return ""
}

// addChannel records a channel in memory, persists it, subscribes to its topics,
// and notifies the UI. Safe to call for both locally-created and remotely-
// announced channels (idempotent on channel ID).
func (s *Service) addChannel(guildID string, ch domain.Channel) {
	// Scrub the forum metadata HERE, at the one funnel every channel record from
	// every source passes through: a peer's channel_added, a history-sync snapshot
	// (which adopts a peer-supplied domain.Channel wholesale), and our own
	// creation paths. Validating only the gossip path would leave sync free to
	// hand us a ten-thousand-entry tag palette whose colour is
	// "#fff;background:url(…)" — and sync is the call site that gets forgotten.
	sanitizeForumMeta(&ch)
	sanitizeChannelView(&ch)
	s.mu.Lock()
	g, ok := s.guilds[guildID]
	if !ok {
		s.mu.Unlock()
		return
	}
	for _, existing := range g.Channels {
		if existing.ID == ch.ID {
			s.mu.Unlock()
			return // already known
		}
	}
	// A channel id already bound to another guild stays where it is, whichever
	// source announced it.
	if other, bound := s.channelToGuild[ch.ID]; bound && other != guildID {
		s.mu.Unlock()
		return
	}
	g.Channels = append(g.Channels, ch)
	s.channelToGuild[ch.ID] = guildID
	groupID := g.GroupID
	guildCopy := g.Clone()
	s.mu.Unlock()

	_ = s.store.SaveGuild(guildCopy)
	s.gateDMTopics(&guildCopy)

	channelID := ch.ID
	_ = s.ps.Subscribe(s.ctx, domain.TopicID(groupID, channelID), func(_ peer.ID, ct []byte) {
		s.receiveCiphertext(groupID, ct)
	})
	if guildCopy.Kind == "" {
		s.offgrid.Carry(domain.TopicID(groupID, channelID), groupID, transport.KindMessage)
	}
	s.subscribeTyping(guildID, groupID, channelID)
	if ch.ChannelType() == "voice" {
		s.watchVoice(groupID, channelID)
	}
	s.emitGuildUpdate()
}

// OnGuildUpdate fires when the guild list or its channels change.
func (s *Service) OnGuildUpdate(fn func()) {
	s.mu.Lock()
	s.onGuildUpdate = append(s.onGuildUpdate, fn)
	s.mu.Unlock()
}

func (s *Service) emitGuildUpdate() {
	s.mu.RLock()
	cbs := append([]func(){}, s.onGuildUpdate...)
	s.mu.RUnlock()
	for _, cb := range cbs {
		cb()
	}
}

// SendTyping broadcasts an ephemeral "is typing" hint for a channel. With the
// indicator switched off (see typing.go) nothing is published at all — the
// setting is enforced by not sending, which is the only enforcement a
// serverless design can offer and the only one worth trusting.
//
// Off screen, nothing is published either. Nobody types into a backgrounded
// app, so in practice this fires on a shell that has queued a call across the
// transition — but it has to be here, because a publish is not a no-op on a
// topic we have just left. gossipsub's flood-publish sends it to every peer
// subscribed to the topic and opens a fanout set for the next minute, which is
// the whole saving the leave just bought, spent by a stray keystroke.
//
// An invisible user sends nothing: "Bea is typing…" beside a grey dot is the
// one sentence that says she is not offline.
func (s *Service) SendTyping(channelID string) error {
	return s.sendTypingSignal(channelID, typingStart)
}

// StopTyping tells the channel the draft was emptied or abandoned, so the
// line ends now instead of on the receivers' four-second timer.
//
// An older peer treats any payload on the topic as "typing", so to it a stop
// reads as one more keystroke: its line lingers the same four seconds it
// always did after the last one, no longer.
func (s *Service) StopTyping(channelID string) error {
	return s.sendTypingSignal(channelID, typingStop)
}

// The typing topic's one-byte payloads. Receivers before the stop signal
// ignore the byte entirely.
const (
	typingStop  byte = 0
	typingStart byte = 1
)

func (s *Service) sendTypingSignal(channelID string, b byte) error {
	if !s.TypingEnabled() || s.backgrounded() || s.invisible() {
		return nil
	}
	if gid, ok := s.channelGuild(channelID); ok {
		if err := s.mintBarred(gid); err != nil {
			return err
		}
	}
	groupID, err := s.groupForChannel(channelID)
	if err != nil {
		return err
	}
	payload, ok := s.sealSide(channelID, []byte{b})
	if !ok {
		return nil // not ours to signal in
	}
	return s.ps.Publish(s.ctx, domain.TypingTopicID(groupID, channelID), payload)
}

// OnTyping fires when a peer signals typing in a channel; stop is true for an
// explicit end of typing.
func (s *Service) OnTyping(fn func(from, channelID string, stop bool)) {
	s.mu.Lock()
	s.onTyping = append(s.onTyping, fn)
	s.mu.Unlock()
}

func (s *Service) emitTyping(from, channelID string, stop bool) {
	if !s.TypingEnabled() {
		return // reciprocal: not sending means not seeing
	}
	s.mu.RLock()
	cbs := append([]func(string, string, bool){}, s.onTyping...)
	s.mu.RUnlock()
	for _, cb := range cbs {
		cb(from, channelID, stop)
	}
}

// receiveGuildMeta decrypts and applies an inbound guild metadata update.
func (s *Service) receiveGuildMeta(guildID string, groupID, ct []byte) {
	msg, err := s.mls.Decrypt(s.ctx, groupID, ct)
	if err != nil {
		return
	}
	var m guildMeta
	if json.Unmarshal(msg.Plaintext, &m) != nil {
		return
	}
	// MLS proves msg.SenderID is *some* group member; the account fingerprint is
	// the authenticated actor for every authorization decision below. Decryption
	// alone is NOT authorization — admin metadata (channels, emoji, rename,
	// profile) must re-check the sender's permission on the receive side, or a
	// patched client could rewrite the guild on every honest peer.
	actor := accountFingerprintOf(msg.SenderID)
	// A leaf that seatcheck.go flags carries no authority here: everything
	// below rests on the MLS sender alone, except a governance op, which
	// carries its author's own signature and is checked on that.
	flagged := s.frameFlagged(guildID, msg)
	if flagged && m.Type != "gov_op" {
		return
	}
	switch m.Type {
	case "agent_seal":
		s.learnAgentSeal(guildID, actor, m.Fingerprint)
		return
	case "member_left":
		// A member left a group DM and said so on the way out. MLS
		// authenticates the sender, so only the leaver can announce their own
		// leave. A member who may commit removals takes their leaves out of
		// the group, so the conversation stops being encrypted to them and
		// every member's list drops them; anyone else just refreshes. The
		// remove is MLS-only, with no governance record: leaving is not being
		// kicked, and AddMember can bring them back.
		if actor == "" || actor != m.Fingerprint {
			return
		}
		if actor == s.id.Fingerprint() {
			// Another device of this account left: MLS authenticated the leaf,
			// and it is not ours. Leaving is the account's decision; see
			// leave.go.
			if !bytes.Equal(msg.SenderID, s.myCredential) && s.fromOwnDevice(msg) {
				go s.leaveWithSibling(guildID)
			}
			return
		}
		s.mu.RLock()
		lg, ok := s.guilds[guildID]
		isDM := ok && lg.Kind == "dm"
		isGuild := ok && lg.Kind == ""
		s.mu.RUnlock()
		if isGuild {
			// A guild has many committers, and two commits at one epoch fork
			// it, so exactly one of them takes the leaf out (leave.go).
			s.handleMemberLeft(guildID, msg.SenderID, msg.SenderLeaf, msg.SenderKey)
			return
		}
		if !isDM {
			return
		}
		if s.canManageMembers(guildID) && s.guildHasMember(guildID, actor) {
			go func() {
				_ = s.removeMemberByFingerprint(guildID, actor)
				s.emitGuildUpdate()
			}()
		}
		s.emitGuildUpdate()
		return
	case "delivered", "read_receipt":
		// A restricted channel's receipts travel sealed; an unsealed one for
		// it is from an older build or a modified client, and names messages
		// in a room its sender is not meant to be telling the guild about.
		if s.channelRestricted(guildID, m.ChannelID) || !s.canSeeChannel(guildID, m.ChannelID, actor) {
			return
		}
		s.receiveReceipt(guildID, actor, m)
		return
	case "sealed":
		inner, ok := s.openSealedMeta(guildID, m.Sealed)
		if !ok || !s.canSeeChannel(guildID, inner.ChannelID, actor) {
			return
		}
		s.receiveReceipt(guildID, actor, inner)
		return
	case "receipts_pref":
		// The account's own setting, from one of its own devices, over the
		// Notes group only.
		if !s.fromOwnDevice(msg) || m.Receipts == nil {
			return
		}
		if g, ok := s.findNotesDM(); !ok || g.ID != guildID {
			return
		}
		_ = s.applyReceiptsPref(*m.Receipts, false)
		return
	case "chat_prefs":
		// Pins and archive state: ours alone, so only another device of this
		// account may set them. MLS authenticates the sender.
		if !s.fromOwnDevice(msg) {
			return
		}
		if notes, ok := s.findNotesDM(); !ok || notes.ID != guildID {
			return
		}
		s.applyRemoteChatPrefs(m.ChatPrefs)
		return
	case "read_marker":
		// Read markers only ever travel the Notes self-group, and only OUR OWN
		// account's devices may move our read cursor — a marker authored by
		// anyone else is dropped (MLS authenticates the sender, so this holds).
		if !s.fromOwnDevice(msg) {
			return
		}
		if notes, ok := s.findNotesDM(); !ok || notes.ID != guildID {
			return
		}
		if m.ChannelID != "" {
			s.applyRemoteReadMarker(m.ChannelID, m.At)
		}
		takeMarks(m.Markers, s.applyRemoteReadMarker)
		return
	case "hide_marker":
		// "Delete for me" travels only the Notes self-group, and only from a
		// leaf of our OWN account: anyone else's op is dropped (MLS
		// authenticates the sender), so no one can hide messages for us.
		if !s.fromOwnDevice(msg) {
			return
		}
		if notes, ok := s.findNotesDM(); !ok || notes.ID != guildID {
			return
		}
		s.applyRemoteHides(m.Hides)
		return
	case "call_take":
		// Own devices only, over the Notes group, and never our own echo:
		// the device taking a call must not read its own request as one to
		// leave it (calltake.go).
		if !s.fromOwnDevice(msg) {
			return
		}
		if notes, ok := s.findNotesDM(); !ok || notes.ID != guildID {
			return
		}
		if mine, err := s.mls.OwnLeaf(s.ctx, groupID); err != nil || mine == msg.SenderLeaf {
			return
		}
		s.applyCallTake(m.ChannelID, m.Device, m.At)
		return
	case "typing_pref":
		// Own devices only, over the Notes group (typingsync.go).
		if !s.fromOwnDevice(msg) || m.TypingOn == nil {
			return
		}
		if notes, ok := s.findNotesDM(); !ok || notes.ID != guildID {
			return
		}
		s.applyRemoteTypingPref(*m.TypingOn, m.UpdatedAt)
		return
	case "channel_added":
		if !sanitizeChannelRefs(&m.Channel) || !s.mayAddChannel(guildID, actor, m.Channel) {
			return
		}
		// Refuse to bind a channel ID that already belongs to another guild — a
		// stray/hostile channel_added must not hijack an existing mapping.
		if g, ok := s.channelGuild(m.Channel.ID); ok && g != guildID {
			return
		}
		// A thread under a mirror-only room is opened by its bridge or the
		// owner only, as its rows are posted (mirrorOnlyRefuses).
		if s.threadRecordRefused(guildID, actor, m.Channel) {
			return
		}
		m.Channel.GuildID = guildID
		// A brand-new post arrives with the tags its author chose, but pinning is a
		// moderator act with its own permission — a member cannot open a post
		// pre-pinned to the top of the board. (Structural validation of the tags
		// themselves happens in addChannel, which every source funnels through.)
		if !s.memberHasPerm(guildID, actor, PermManageMessages) {
			m.Channel.Pinned = false
		}
		s.addChannel(guildID, m.Channel)
		// A new post's opening message rides its announcement (CreateThread).
		// Same lane, same checks as a live message from the same authenticated
		// sender; only an ordinary message for this very channel is taken.
		if o := m.Opener; o != nil && o.ChannelID == m.Channel.ID && o.Kind == "" {
			s.deliverMessage(guildID, *o, msg.SenderID, msg.SenderKey, flagged)
		}
		if len(m.OpenerSealed) > 0 && chanseal.IsSealed(m.OpenerSealed) {
			// A channel frame must name the thread; an audience frame names
			// its channel inside, and openChannelFrame checks the row is for it.
			if sc, _, aud, ok := chanseal.PeekScope(m.OpenerSealed); ok && (aud || sc == m.Channel.ID) {
				if len(m.Grant) > 0 {
					s.acceptGrant(guildID, m.Grant, actor)
				}
				s.deliverInner(guildID, m.OpenerSealed, msg.SenderID, msg.SenderKey, flagged)
			}
		}
	case "channel_updated":
		if m.Channel.ID == "" || !sanitizeChannelRefs(&m.Channel) {
			return
		}
		if !s.memberHasPerm(guildID, actor, PermManageChannels) || !s.channelInGuild(m.Channel.ID, guildID) {
			return
		}
		if !validChannelType(m.Channel.Type) {
			return
		}
		_ = s.store.UpdateChannelMeta(m.Channel.ID, m.Channel.Type, m.Channel.Category, m.Channel.Position, m.Channel.Topic)
		s.mu.Lock()
		var gc domain.Guild
		if g, ok := s.guilds[guildID]; ok {
			for i := range g.Channels {
				if g.Channels[i].ID == m.Channel.ID {
					g.Channels[i].Type = m.Channel.Type
					g.Channels[i].Category = m.Channel.Category
					g.Channels[i].Position = m.Channel.Position
					g.Channels[i].Topic = m.Channel.Topic
					g.Channels[i].Links = m.Channel.Links
					sanitizeChannelView(&g.Channels[i]) // a view lives only on text
				}
			}
			gc = g.Clone()
		}
		s.mu.Unlock()
		if gc.ID != "" {
			_ = s.store.SaveGuild(gc) // persists links/parent too
		}
		// A channel that just became voice needs its presence topic watched, the
		// same as one created as voice (addChannel does this). Without it a
		// converted channel showed an empty roster until the next launch, when
		// trackGuild subscribes from the stored type — and channel conversion is
		// an ordinary action now, not a curiosity. watchVoice is idempotent, so
		// the other conversions cost nothing.
		if m.Channel.Type == "voice" && gc.ID != "" {
			s.watchVoice(gc.GroupID, m.Channel.ID)
		}
		// A frame that lost a concurrent edit must not win by arriving last.
		s.settleChannelLayout(guildID)
		s.emitGuildUpdate()
	case "category_added":
		if !validEntityID(m.Category.ID) {
			return
		}
		if !s.memberHasPerm(guildID, actor, PermManageChannels) {
			return
		}
		m.Category.GuildID = guildID
		_ = s.store.SaveCategory(m.Category)
		s.emitGuildUpdate()
	case "channel_removed":
		if m.Channel.ID != "" {
			if !s.memberHasPerm(guildID, actor, PermManageChannels) || !s.channelInGuild(m.Channel.ID, guildID) {
				return
			}
			s.applyChannelRemoved(guildID, m.Channel.ID)
		}
	case "category_renamed":
		// Same shape and same gate as category_added; the name is the only
		// field that moves, and GuildID is re-stamped from the lane rather
		// than adopted, so a frame naming another guild's category cannot
		// reach into it.
		if m.Category.ID == "" || strings.TrimSpace(m.Category.Name) == "" {
			return
		}
		if !s.memberHasPerm(guildID, actor, PermManageChannels) {
			return
		}
		cats, err := s.store.Categories(guildID)
		if err != nil {
			return
		}
		for _, c := range cats {
			if c.ID == m.Category.ID {
				c.Name = m.Category.Name
				_ = s.store.SaveCategory(c)
				s.emitGuildUpdate()
				return
			}
		}
	case "category_removed":
		if m.Category.ID != "" {
			if !s.memberHasPerm(guildID, actor, PermManageChannels) {
				return
			}
			s.applyCategoryRemoved(guildID, m.Category.ID)
		}
	case "emoji_added":
		if !s.memberHasPerm(guildID, actor, PermManageGuild) {
			return
		}
		// A signature that is present must verify; an absent one is accepted on
		// this lane only, where the check above already established the
		// announcer's authority. See applyGifMeta for the full reasoning — the
		// two pack lanes keep exactly the same rule.
		if len(m.CustomEmoji.Sig) > 0 &&
			!verifyPackSig(m.CustomEmoji.Author, m.CustomEmoji.Sig, emojiSigningBytes(guildID, m.CustomEmoji)) {
			refusedPacks.note(1, "announced emoji records", actor)
			return
		}
		s.applyCustomEmoji(guildID, m.CustomEmoji)
		s.emitGuildUpdate()
	case "emoji_removed":
		if m.CustomEmoji.Name != "" {
			if !s.memberHasPerm(guildID, actor, PermManageGuild) {
				return
			}
			_ = s.store.DeleteCustomEmoji(guildID, m.CustomEmoji.Name)
			s.emitGuildUpdate()
		}
	case "forum_tags":
		// Permission gating and the strict field validation (hex colour, bounded
		// name, id charset) live in forum.go, so this path and the local one share
		// one implementation — a peer's tag colour reaches a CSS context in the
		// client and is no more trustworthy than one we typed ourselves.
		s.applyForumTags(guildID, actor, m.ChannelID, m.ForumTags)
	case "channel_renamed":
		// Same shape as every other channel mutation: gate on the ACTOR holding
		// ManageChannels in our copy of the roster, validate exactly as the
		// local path does, and ignore junk rather than clearing anything.
		s.applyChannelRename(guildID, actor, m.ChannelID, m.Name)
	case "event_upserted":
		// Creation is open to any member; edits re-check author-or-moderator on
		// the receive side. All gating lives in events.go so this path and the
		// local one share one implementation.
		if m.Event != nil {
			s.applyEventUpsert(guildID, actor, *m.Event)
		}
	case "event_removed":
		s.applyEventRemove(guildID, actor, m.EventID)
	case "event_rsvp":
		// The answer binds to the MLS-authenticated actor — the payload cannot
		// name a target, so nobody RSVPs on someone else's behalf.
		_ = s.applyEventRSVP(guildID, actor, m.EventID, m.RSVP)
	case "forum_banner":
		// Same gating and the same two-shape validation as the local path — a
		// peer's banner string reaches the same CSS context ours does.
		s.applyForumBanner(guildID, actor, m.ChannelID, m.ForumBanner)
	case "post_meta":
		s.applyPostMeta(guildID, actor, m)
	case "channel_view":
		// Manage Channels, a text channel, a value this build draws: the same
		// checks as the local path (dashboard.go).
		s.applyChannelView(guildID, actor, m.ChannelID, m.ChannelView)
	case "gif_added", "gif_removed":
		// Permission gating and strict field validation live in gifs.go, so the
		// receive path and the local add path share one implementation.
		s.applyGifMeta(guildID, actor, m.Type, m.Gif)
	case "guild_renamed":
		if strings.TrimSpace(m.Name) == "" {
			return
		}
		// In a group DM any member may rename it (RenameDM); there are no
		// roles there to hold ManageGuild, so only the creator's got through.
		if !s.memberHasPerm(guildID, actor, PermManageGuild) && !s.dmMemberActor(guildID, actor) {
			return
		}
		s.mu.Lock()
		if g, ok := s.guilds[guildID]; ok {
			g.Name = m.Name
			gc := g.Clone()
			s.mu.Unlock()
			_ = s.store.SaveGuild(gc)
		} else {
			s.mu.Unlock()
		}
		s.emitGuildUpdate()
	case "meeting_life":
		// Whoever minted the meeting's guest link chose how long the room lives;
		// this is how the other participants learn it, so their startup sweep
		// doesn't delete a room whose link is still valid for days. Bounded by
		// maxMeetingLifetime — a peer must not be able to make a room immortal on
		// our disk — and only from someone with authority over the guild (in a
		// meeting, its creator).
		if m.At <= 0 || !s.memberHasPerm(guildID, actor, PermManageGuild) {
			return
		}
		at := time.UnixMilli(m.At)
		s.mu.Lock()
		g, ok := s.guilds[guildID]
		if !ok || g.Kind != "meeting" || at.After(g.Created.Add(maxMeetingLifetime)) {
			s.mu.Unlock()
			return
		}
		s.meetingLife[guildID] = at
		s.mu.Unlock()
		s.saveMeetingLife()
		s.emitGuildUpdate()
	case "guild_icon":
		// A group DM's photo (SetDMIcon). Any member may set it; the gating
		// and the image check live in dm.go beside the local path.
		s.applyDMIcon(guildID, actor, m.GuildIcon)
	case "guild_profile":
		if !s.memberHasPerm(guildID, actor, PermManageGuild) {
			return
		}
		// Name/icon/banner/description update, validated exactly as a local set
		// is — a remote peer's string is no more trustworthy than our own, and
		// the banner reaches a CSS context in the client. A preset id is allowed
		// here for the same reason it is allowed locally, and bounded to the same
		// charset, so a peer cannot smuggle a quote or a url() through it.
		bannerOK := m.GuildBanner == "" ||
			validImageDataURI(m.GuildBanner, maxGuildImageBytes) ||
			(strings.HasPrefix(m.GuildBanner, presetPrefix) &&
				validPresetID(strings.TrimPrefix(m.GuildBanner, presetPrefix)))
		if (m.GuildIcon != "" && !validImageDataURI(m.GuildIcon, maxGuildImageBytes)) || !bannerOK {
			return
		}
		s.mu.Lock()
		if g, ok := s.guilds[guildID]; ok {
			if strings.TrimSpace(m.Name) != "" {
				g.Name = m.Name
			}
			g.Icon, g.Banner, g.Description = m.GuildIcon, m.GuildBanner, m.GuildDescription
			gc := g.Clone()
			s.mu.Unlock()
			_ = s.store.SaveGuild(gc)
		} else {
			s.mu.Unlock()
		}
		s.emitGuildUpdate()
	case "profile":
		s.applyProfileMeta(guildID, actor, m)
	case "activity":
		// The now-playing overlay on its own (richpresence.go). Its own type
		// rather than a thinner "profile", because the profile applier reads an
		// absent field as a cleared one for everything except a name and a
		// mailbox key — a slim profile would have blanked the sender's avatar on
		// every peer. A build that predates this type falls through the switch
		// and ignores the frame, which costs it live track updates and nothing
		// else: the full announce it does understand still carries the activity.
		s.applyActivityMeta(actor, m)
	case "story":
		// Actor binding, signature verification and expiry all live in
		// applyStoryMeta (story.go) so this path and history sync share one
		// gate — the story equivalent of the profile rule two cases up.
		s.applyStoryMeta(guildID, actor, m)
	case "story_del":
		s.applyStoryDelMeta(guildID, actor, m)
	case "bridge_policy":
		// Owner-signed; any member may relay it. The owner check is in
		// ingestBridgePolicy, shared with the sync path.
		s.applyBridgePolicyMeta(guildID, m)
	case "bridge_status":
		// Bridge-signed; taken only from the bridge the policy names.
		s.applyBridgeStatusMeta(guildID, m)
	case "persona":
		// Bridge-signed; any member may relay it. Taken only from the key the
		// policy in force names (ingestPersona).
		s.applyPersonaMeta(guildID, m)
	case "persona_map":
		// The bridge's proposal; the group authenticates actor, and only the
		// owner's device keeps it from the bridge in force.
		s.applyPersonaMapMeta(guildID, actor, m)
	case "link_check":
		s.applyLinkCheckMeta(guildID, actor, m)
	case "chronicle":
		// A history archive's manifest. The authenticated actor is deliberately
		// not passed on: unlike a story, which speaks for its author, an archive
		// speaks for the guild's OWNER and carries their signature to prove it,
		// so any member may relay one. That is the property that keeps an
		// archive reachable once the machine that imported it is gone. The owner
		// check itself lives in ingestChronicle, shared with the sync path.
		s.applyChronicleMeta(guildID, m)
	case "link_table", "link_claim", "link_unlink", "link_look", "link_fork", "link_offer_decline":
		// Archive links. Like a chronicle, each record carries the signature
		// that authorizes it, so the relaying sender is not consulted; every
		// check lives in the ingest funnels of chronlink.go, shared with sync.
		s.applyLinkMeta(guildID, m)
	case "nickname":
		// A per-guild nickname. Two legitimate authors: the member themselves,
		// or a moderator with MANAGE_MEMBERS renaming someone.
		// EVERY peer checks this independently against the replayed op log —
		// the payload names its target, so without this check any member could
		// rename anyone on everyone else's screen. MLS authenticates SenderID,
		// which is what makes the check meaningful.
		if m.Fingerprint == "" {
			return
		}
		if !s.nickAllowed(guildID, actor, m.Fingerprint) {
			return
		}
		if m.Fingerprint == s.id.Fingerprint() {
			// Someone renamed US. Keep it — but it must have passed the same gate.
			nick := m.Name
			nick = clampBytes(nick, maxNameBytes)
			s.rememberNick(guildID, m.Fingerprint, nick)
			s.emitGuildUpdate()
			return
		}
		nick := m.Name
		nick = clampBytes(nick, maxNameBytes)
		s.rememberNick(guildID, m.Fingerprint, nick)
		s.emitGuildUpdate()
	case "gov_op":
		// A governance op (role grant/revoke, ban/unban). ingestGovOp verifies the
		// signature and replay re-checks the signer's authority, so a forged or
		// unauthorized op changes nothing.
		if len(m.GovOp) > 0 {
			var o govOp
			if json.Unmarshal(m.GovOp, &o) == nil {
				s.ingestGovOp(guildID, o, true)
			}
		}
	case "bot_asks":
		// A declared bot is waiting for the owner's decision (botinvite.go).
		s.receiveBotAsks(guildID, actor, m.Fingerprint, m.Name)
		return
	case "chan_key_bad":
		// An allowed recipient cannot open its wrap in a grant (chankeys.go).
		s.receiveKeyComplaint(guildID, actor, m.ChannelID, m.KeyID)
		return
	case "chan_key":
		// A channel-key grant. Its minter must be the MLS sender, and allowed
		// in the channel by our own fold; whether it is ever used to send is
		// decided by channelSeal, never by the grant.
		if len(m.Grant) > 0 {
			if _, learned := s.acceptGrant(guildID, m.Grant, actor); learned {
				s.onChannelKeyLearned(guildID)
			}
		}
	}
}

// flagUndecryptable marks the guild owning groupID as out of sync, so the heal
// path runs and the UI stops pretending everything is fine. Rate-limited to one
// flag per group per healRetryInterval: a busy channel can deliver many
// undecryptableRecoverWindow rate-limits how often an unreadable message may
// kick the recovery machinery for one group. A channel full of unreadable
// traffic must raise the alarm once per beat, not once per packet — but the
// beat has to be short, because between beats an arriving message is simply
// lost until anti-entropy: this window IS the floor on how long a member can
// stay silently deaf.
const undecryptableRecoverWindow = 5 * time.Second

// flagUndecryptable reacts to a message we could not read: stash aside for a
// retry (the commit it needs is usually milliseconds behind it), and kick the
// guild's recovery — history-sync first, re-add heal only if syncing every
// reachable member could not bridge us. See recoverOutOfSync for the order and
// why.
func (s *Service) flagUndecryptable(groupID []byte) {
	key := string(groupID)
	s.mu.Lock()
	if s.lastUndecryptable == nil {
		s.lastUndecryptable = map[string]time.Time{}
	}
	if t, ok := s.lastUndecryptable[key]; ok && time.Since(t) < undecryptableRecoverWindow {
		s.mu.Unlock()
		return
	}
	s.lastUndecryptable[key] = time.Now()
	var guildID string
	for id, g := range s.guilds {
		if bytes.Equal(g.GroupID, groupID) {
			guildID = id
			break
		}
	}
	s.mu.Unlock()
	if guildID != "" {
		go s.recoverOutOfSync(guildID)
	}
}

// pendingCipher is a channel ciphertext we could not decrypt yet — almost
// always a message that outran its own membership commit across two different
// gossip topics. Kept briefly and retried when the epoch advances.
type pendingCipher struct {
	ct    []byte
	added time.Time
	lane  *mbxLane // set when it came in a mailbox envelope (mailboxpq.go)
}

// pendingCipherTTL bounds how long an unreadable ciphertext is kept for retry.
// Long enough for several recovery rounds; short enough that garbage from a
// broken or hostile peer cannot accumulate.
const pendingCipherTTL = 2 * time.Minute

// pendingCipherCap bounds the stash per group (newest win — the older a
// ciphertext, the more likely history sync already delivered its content).
const pendingCipherCap = 64

// stashCiphertext keeps an undecryptable channel message for a later retry.
func (s *Service) stashCiphertext(groupID, ct []byte) {
	s.stashCiphertextVia(groupID, ct, nil)
}

func (s *Service) stashCiphertextVia(groupID, ct []byte, lane *mbxLane) {
	key := string(groupID)
	s.pendingCTMu.Lock()
	defer s.pendingCTMu.Unlock()
	if s.pendingCT == nil {
		s.pendingCT = map[string][]pendingCipher{}
	}
	q := s.pendingCT[key]
	if len(q) >= pendingCipherCap {
		q = q[1:]
	}
	s.pendingCT[key] = append(q, pendingCipher{ct: ct, added: time.Now(), lane: lane})
}

// retryPendingCiphertexts re-attempts every stashed ciphertext for a group.
// Called whenever the group's epoch moves (a commit applied live, commits
// bridged by history sync, a heal's re-join) — the moments a message that
// arrived early could suddenly become readable. A gossip mesh delivers a
// message exactly once, so this retry is the only way an in-flight message
// survives racing its own membership commit.
func (s *Service) retryPendingCiphertexts(groupID []byte) {
	key := string(groupID)
	s.pendingCTMu.Lock()
	q := s.pendingCT[key]
	delete(s.pendingCT, key)
	s.pendingCTMu.Unlock()
	if len(q) == 0 {
		return
	}
	var keep []pendingCipher
	for _, p := range q {
		// deliverCiphertext, not receiveCiphertext: a still-unreadable entry
		// must be re-queued by age here, not re-stashed as brand new (which
		// would also re-kick recovery and make the stash immortal).
		if done, _ := s.deliverCiphertextVia(groupID, p.ct, p.lane); !done && time.Since(p.added) < pendingCipherTTL {
			keep = append(keep, p)
		}
	}
	if len(keep) > 0 {
		s.pendingCTMu.Lock()
		if s.pendingCT == nil {
			s.pendingCT = map[string][]pendingCipher{}
		}
		s.pendingCT[key] = append(keep, s.pendingCT[key]...)
		s.pendingCTMu.Unlock()
	}
}

// pendingCiphertexts reports how many unreadable messages a group is sitting
// on — recoverOutOfSync's measure of whether recovery actually recovered.
func (s *Service) pendingCiphertexts(groupID []byte) int {
	s.pendingCTMu.Lock()
	defer s.pendingCTMu.Unlock()
	return len(s.pendingCT[string(groupID)])
}

// receiveCiphertext handles an inbound channel message: decrypt, persist,
// notify the UI. A message we cannot read yet is kept and retried — see
// deliverCiphertext for the delivery half and the stash for the retry half.
func (s *Service) receiveCiphertext(groupID, ct []byte) {
	s.receiveCiphertextVia(groupID, ct, nil)
}

// receiveCiphertextVia is receiveCiphertext for a ciphertext that may have
// come in a mailbox envelope (lane non-nil), whose downgrade check must run
// after decryption, now or on a retry from the stash. It reports whether the
// message was read now.
func (s *Service) receiveCiphertextVia(groupID, ct []byte, lane *mbxLane) bool {
	// A copy already taken, here or off a link, is dropped before MLS: its
	// generation is spent, and failing it would stash it and start a
	// recovery for a message that is already in. Only while a link is on.
	if s.offgrid.Seen(ct) {
		return false
	}
	if done, read := s.deliverCiphertextVia(groupID, ct, lane); done {
		return read
	}
	// A message arrived, was addressed to a group we are in, and we could not
	// read it. Dropping that silently is how a conversation becomes a black
	// hole: the transport is demonstrably fine — typing indicators travel the
	// same topics UNENCRYPTED and keep arriving — so both people watch each
	// other type and neither ever receives a word, with nothing anywhere
	// saying why.
	//
	// The cause is almost always a ratchet epoch we have not caught up to —
	// often by mere milliseconds, when a message and the membership commit
	// before it travel different gossip topics and arrive out of order. So:
	// keep the ciphertext for a retry (in the racing-commit case that recovers
	// the message with no network round trip at all), and kick recovery, which
	// pulls the missing commits from a peer's log and only escalates to a
	// re-add heal if no reachable member can bridge us. The "Catching up…"
	// banner appears only when recovery finds a real gap — not for a
	// two-millisecond race.
	s.stashCiphertextVia(groupID, ct, lane)
	s.flagUndecryptable(groupID)
	return false
}

// deliverCiphertext decrypts and delivers one channel message, reporting
// whether decryption succeeded. All post-decryption filtering (untracked
// channel, mutes, duplicates) still counts as delivered — those messages are
// finished, not pending.
func (s *Service) deliverCiphertext(groupID, ct []byte) bool {
	done, _ := s.deliverCiphertextVia(groupID, ct, nil)
	return done
}

// deliverCiphertextVia also reports whether MLS read the message: a frame that
// can never be read is done with too.
func (s *Service) deliverCiphertextVia(groupID, ct []byte, lane *mbxLane) (done, read bool) {
	msg, err := s.mls.Decrypt(s.ctx, groupID, ct)
	if err != nil {
		// A frame naming a generation far past its sender's (secrettree) can
		// never be read: it is consumed here, so neither the stash nor its
		// retries pay for it again.
		return errors.Is(err, secrettree.ErrGenerationTooFar), false
	}
	s.offgrid.Accepted(ct)
	s.deliverDecrypted(groupID, msg, lane)
	return true, true
}

// deliverDecrypted is the rest of deliverCiphertextVia once MLS has decrypted
// the frame.
func (s *Service) deliverDecrypted(groupID []byte, msg *mls.Message, lane *mbxLane) {
	var carrier string
	s.mu.RLock()
	for id, g := range s.guilds {
		if bytes.Equal(g.GroupID, groupID) {
			carrier = id
			break
		}
	}
	s.mu.RUnlock()
	flagged := s.frameFlagged(carrier, msg)
	if lane != nil && !s.admitMailbox(carrier, groupID, msg, flagged, lane) {
		return // held by require_pq (mailboxpq.go): finished
	}
	// A sealed frame (a restricted channel, chanlane.go) is opened or held for
	// its key here; either way the MLS frame is finished.
	s.deliverInner(carrier, msg.Plaintext, msg.SenderID, msg.SenderKey, flagged)
}

// deliverMessage is the live lane after decryption: m arrived in a frame MLS
// authenticated as senderID's, under the group of carrierGuild. Everything here
// filters, attributes and stores; nothing in it depends on which kind of frame
// carried the message, which is what lets a post's opener ride its
// channel_added announcement (CreateThread). senderKey is the sending leaf's
// signing key, and flagged says seatcheck.go flags that leaf.
func (s *Service) deliverMessage(carrierGuild string, m domain.Message, senderID, senderKey []byte, flagged bool) {
	s.deliverMessageAs(carrierGuild, m, senderID, senderKey, flagged, false)
}

// deliverMessageAs is deliverMessage with sealed saying whether m came out of a
// channel-key frame (chanlane.go). A restricted channel takes only sealed
// messages, and only from an author who may see it now.
func (s *Service) deliverMessageAs(carrierGuild string, m domain.Message, senderID, senderKey []byte, flagged, sealed bool) {
	if drop := s.dropLive.Load(); drop != nil && (*drop)(m) {
		return
	}
	// Every send gives a message an id (domain.NewMessage). One without names
	// no row, and would match whatever else is keyed on an empty id.
	if m.ID == "" {
		return
	}
	// Only the kinds a peer sends: the stored kinds history sync carries, and
	// the actions on a message. Everything else is a kind this device writes
	// for itself ("keychange", the old "device" lines) or no build sends, and
	// a peer that could deliver one would write Concord's own notice, in its
	// own words, into the conversation.
	if !wireMessageKind(m.Kind) {
		return
	}
	// Ignore messages for channels we no longer track (e.g. a guild we left but
	// whose gossipsub subscription is still live this session), and messages
	// naming a channel of a guild other than the one whose group carried them:
	// every check below is judged in the channel's guild, so the two must be
	// the same guild.
	s.mu.RLock()
	owner, tracked := s.channelToGuild[m.ChannelID]
	s.mu.RUnlock()
	if !tracked || carrierGuild == "" || owner != carrierGuild {
		return
	}
	// A panel frame is counted against its sending leaf before anything in it
	// is read, and one over the limit or the size cap is dropped unread
	// (panels.go). The fold tolerates the loss; sync makes it good.
	if m.Kind == panelCellKind {
		if len(m.Content) > panel.MaxFrameBytes || !s.panelRecv.allow(carrierGuild, senderID, m.ChannelID, time.Now()) {
			s.panelStats.add(1, 0, 0, 0)
			return
		}
	}
	// Learn the sender's device→account mapping (if it's a device cert) so their
	// linked-device PeerID resolves to the account in presence/roster views.
	s.learnLeafDeviceCert(senderID, senderKey)
	// Trust MLS's authenticated sender over the self-reported field, and
	// normalize it to the account key: a message from any of an account's linked
	// devices (whose leaf credential is a device cert) is attributed to the one
	// account, and every stored/compared Sender is a uniform 32-byte account key.
	m.Sender = accountKeyOf(senderID)
	// FAIL CLOSED on a signature that does not verify. A message whose author
	// signature is present and wrong has been altered or fabricated somewhere
	// between the pen and here, and there is no version of "be lenient" that
	// makes storing it the careful choice. An ABSENT signature is a different
	// thing entirely — an older peer, or a build that predates the field — and
	// on this lane it costs nothing, because MLS authenticated the sender of
	// this frame end to end. Only the relayed lane has to qualify that (sync.go).
	if len(m.Sig) > 0 && !verifyMessageSig(m) {
		refusedMessages.note(1, "live messages", accountFingerprintOf(m.Sender))
		return
	}
	// Unsigned. Every build since 0.58 signs every live message, so an
	// unsigned one comes from an older peer, and the MLS sender alone
	// vouches for it. Nothing unsigned from a leaf seatcheck.go flags is
	// taken, and nothing unsigned from an account that has signed before.
	// Unsigned edits, reactions and pins change nothing. An unsigned delete
	// is what v0.57 and older send; from an account never seen signing it
	// goes on to applyDelete, which lets it remove only its sender's own
	// message. A plain message that passes is shown, marked unverified. The
	// mark is ours to make, never the sender's to assert.
	m.Unverified = false
	if len(m.Sig) == 0 {
		fpr := accountFingerprintOf(m.Sender)
		switch {
		case flagged, m.Kind == "reaction", m.Kind == "edit", m.Kind == "pin", m.Kind == "tally", m.Kind == panelCellKind:
			refusedUnsigned.noteBecause(1, "live messages", fpr, "that carried no author signature")
			return
		case s.seenSigning(fpr):
			refusedUnsigned.noteBecause(1, "live messages", fpr, "that carried no author signature, from an account seen signing")
			return
		case m.Kind == "delete":
			// Author-only, judged by applyDelete.
		}
		m.Unverified = true
	} else {
		fpr := accountFingerprintOf(m.Sender)
		s.noteSigner(fpr)
		// When this account is first known to have signed: the catch-up lane
		// takes nothing unsigned under its name from then on (unsignedrule.go).
		s.noteSignedAt(fpr, m.Sent)
	}
	s.mu.RLock()
	guildID := s.channelToGuild[m.ChannelID]
	s.mu.RUnlock()
	senderFpr := accountFingerprintOf(m.Sender)
	// MEMBERSHIP, and it is not advisory. MLS keeps secrets from up to five past
	// epochs so an out-of-order message still opens, which means a message
	// written before someone was thrown out still decrypts here afterwards — and
	// rendering it is how a removal that took effect on the wire fails to take
	// effect on the screen. The roster is governance and MLS state, never an
	// observation of who is talking, so a frame whose author is not in the group
	// NOW is dropped, exactly as a banned sender's would be.
	//
	// Only this LIVE lane. History that arrives over sync was legal when it was
	// written and stays; erasing a former member's past is a different decision
	// with a different name, and this is not it.
	//
	// Actions (delete, pin, reaction, edit) pass the same gate first: what a
	// sender may do to a message is judged against the roster as it is when
	// the action is applied.
	//
	// One state is held rather than dropped: a member in the MLS group whom
	// governance here still records as removed. That is either a readmit whose
	// op has not arrived yet, or a removal whose commit has not; an action from
	// them waits for the readmit and is dropped if none comes (heldactions.go).
	if guildID != "" {
		inGroup := s.guildHasMember(guildID, senderFpr)
		banned := s.isBanned(guildID, senderFpr)
		removed := s.isRemoved(guildID, senderFpr)
		if !inGroup || banned || removed {
			if isMessageAction(m.Kind) && inGroup && !banned && removed {
				s.holdForReadmit(carrierGuild, guildID, senderFpr, m, senderID, senderKey, sealed)
			}
			return
		}
	}
	// CHANNEL ACCESS (chanaccess.go). A restricted channel takes only sealed
	// messages: an unsealed one is an older build, or a modified client, writing
	// into a room whose members agreed to read only under the channel key. The
	// author must be allowed to see the channel NOW, for actions too (the ACL
	// governs who may write as well as who may read); and a posted row needs
	// the send right, which is advisory like a mute.
	// BOT ACCESS (BOT-ACCESS.md §3.6). In a channel the bot rule alone seals,
	// an unsealed message from an account that may read the channel is taken
	// and marked: it comes from an older build, or a device that has not
	// folded the owner's first mark, and the bots already have it, so
	// dropping it here would protect nobody and lose it for everyone. The
	// mark is ours to make, never the sender's to assert.
	m.Unprotected = false
	if guildID != "" {
		if !sealed && s.channelRestricted(guildID, m.ChannelID) {
			return
		}
		if !sealed && !isMessageAction(m.Kind) && s.channelGateOnly(guildID, m.ChannelID) {
			m.Unprotected = true
		}
		if !s.canSeeChannel(guildID, m.ChannelID, senderFpr) {
			return
		}
		if !isMessageAction(m.Kind) && !s.canSendChannel(guildID, m.ChannelID, senderFpr) {
			return
		}
	}
	// A dashboard channel takes panels only, receive side (dashlock.go): a
	// plain row, or an edit that would leave one, from any sender, the
	// owner's own devices included.
	if guildID != "" && s.dashboardLocked(m.ChannelID, m.Kind, m.Content, m.ReplyTo) {
		return
	}
	if isMessageAction(m.Kind) {
		target, held, err := s.store.MessageByID(m.ReplyTo)
		if err != nil || m.ReplyTo == "" {
			return
		}
		if !held {
			// Not here yet: wait for the row to arrive. A panel frame waits as
			// its cells, one per register (panels.go).
			if m.Kind == panelCellKind {
				s.holdPanelFrame(guildID, senderFpr, m)
				return
			}
			s.holdForTarget(carrierGuild, guildID, senderFpr, m, senderID, senderKey, sealed)
			return
		}
		if target.ChannelID != m.ChannelID {
			return
		}
	}
	if isMessageAction(m.Kind) {
		_ = s.applyAction(m)
		return
	}
	// Announcement channels enforce, rather than wearing a megaphone. The gate
	// is here and not only in the composer because in a network with no server
	// the composer is the one place enforcement cannot live: it runs on the
	// machine of the person being restrained.
	//
	// Every kind past this point is a posted row (actions returned above), and
	// a "system", "guest", "invite" or "call-missed" row is as visible as a
	// message, so the gate and slow mode below hold for all of them.
	if guildID != "" && s.channelIsAnnouncement(m.ChannelID) &&
		!s.memberHasPerm(guildID, senderFpr, PermManageMessages) &&
		!s.memberHasPerm(guildID, senderFpr, PermManageChannels) {
		return
	}
	// A room mirrored from Discord takes rows from its bridge and the owner
	// only (mirrorOnlyRefuses).
	if guildID != "" && s.mirrorOnlyRefuses(guildID, m.ChannelID, senderFpr, m.Sent) {
		return
	}
	// Advisory mute: drop a normal message from a member who is currently muted.
	if guildID != "" && s.isMuted(guildID, senderFpr) {
		return
	}
	// Slow mode, receive side (advisory, same footing as the mute drop):
	// honest clients agree on which message came too soon by comparing the
	// AUTHOR's own Sent stamps, so wall-clock skew between receivers can't
	// fork what everyone keeps. An out-of-order older stamp is left for the
	// store's dedup — only a genuinely newer, too-soon message is dropped.
	if guildID != "" {
		if iv := s.SlowModeSeconds(guildID, m.ChannelID); iv > 0 {
			fpr := senderFpr
			if !s.memberHasPerm(guildID, fpr, PermManageMessages) &&
				!s.memberHasPerm(guildID, fpr, PermManageChannels) {
				// Paced per kind: a member's own join notice must not use up the
				// slot for the first thing they type. Each kind still waits out
				// the interval, so the most a member gets is one row of each.
				key := m.ChannelID + "|" + slowKind(fpr, m.Kind) // the sender's own key (govern.go)
				sent := m.Sent.Unix()
				s.mu.Lock()
				last := s.slowSeen[key]
				if last != 0 && sent > last && sent-last < iv {
					s.mu.Unlock()
					return
				}
				if sent > last {
					s.slowSeen[key] = sent
				}
				s.mu.Unlock()
			}
		}
	}
	// Same for a closed forum post. Refusing only on the SEND side would make
	// closing a thread a polite request to the one person who was never going to
	// ignore it; dropping on receive is what makes every honest client agree the
	// conversation is over.
	if s.postIsLocked(m.ChannelID) {
		return
	}
	// Backfill a display name from the message if we don't know this member's
	// name yet, so the roster and chat stay consistent.
	// Only from a plain message: a system row may carry the guild's name (an
	// event reminder) and a guest row the guest's.
	if m.Kind == "" {
		s.learnNameHint(senderFpr, m.Name)
	}
	// A Discord origin is the sender's claim to speak for somebody else, and
	// is kept only from the bridge the owner named (mirror.go).
	s.screenOrigin(guildID, &m, true)
	inserted, err := s.store.SaveMessage(m)
	if err != nil {
		return
	}
	if !inserted {
		// The row may have reached us first by a relay that dropped its
		// origin; this frame is the sender's own, so the origin goes on it.
		if len(m.Origin) > 0 {
			if _, err := checkOrigin(m, m.Origin, time.Now()); err == nil {
				if added, _ := s.store.AddMessageOrigin(m); added {
					if full, ok, err := s.store.MessageByID(m.ID); err == nil && ok {
						full.Backfill = true
						s.emitMessage(full)
					}
				}
			}
		}
		// Duplicate: gossip re-delivery, or a catch-up that got here first. In
		// the second case the row may be held marked — relayed and unsigned —
		// and this frame is the proof it lacked: MLS just authenticated its
		// sender. Keeping the mark would let whichever lane won the race decide
		// whether an honest message is flagged, which is what made a sender on a
		// build that predates signatures look forged whenever a reconnect's
		// catch-up beat the mailbox drain.
		if proved, err := s.store.ProveRelayedMessage(m); err == nil && proved {
			if full, ok, err := s.store.MessageByID(m.ID); err == nil && ok {
				s.emitMessage(full)
			}
		}
		return // otherwise stay silent
	}
	// A mirrored message written on Discord more than two minutes ago is
	// catch-up: shown, never chimed or counted as news (3.1).
	if len(m.Origin) > 0 && mirrorBackfill(s.MirrorOf(m), time.Now()) {
		m.Backfill = true
	}
	// A row arriving here for the first time, and only then, may bring an
	// archived chat back, before the UIs hear of it (chatprefs.go). A
	// re-emit (a reaction, a pin, an origin) is not a new message.
	s.resurfaceChat(m)
	s.emitMessage(m)
	s.noteDelivered(m)
	s.releaseForTarget(m.ID)
	// A message landing in a closed DM reopens the conversation (closing
	// behavior: closing hides it, new activity surfaces it again) — unless the
	// person on the other end is blocked, in which case reopening would hand
	// them the one control blocking took away.
	if guildID != "" && !s.dmReopenBlocked(guildID) {
		s.unhideDM(guildID)
	}
	return
}

// adoptBootstrap merges invite-carried rendezvous addrs into the saved network
// config and connects to them, waiting briefly so a subsequent relayed dial to
// the (NAT'd) guild owner can succeed.
func (s *Service) adoptBootstrap(addrs []string) {
	existing := LoadNetConfig(s.dataDir).Bootstrap
	seen := map[string]bool{}
	for _, a := range existing {
		seen[a] = true
	}
	merged := existing
	for _, a := range addrs {
		if a = strings.TrimSpace(a); a != "" && !seen[a] {
			merged = append(merged, a)
			seen[a] = true
		}
	}
	_ = SaveBootstrap(s.dataDir, merged)

	infos, err := parseBootstrapPeers(addrs)
	if err != nil {
		return
	}
	var wg sync.WaitGroup
	for _, pi := range infos {
		pi := pi
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(s.ctx, 8*time.Second)
			defer cancel()
			_ = s.host.Connect(ctx, pi)
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}

func ownerAddrInfo(ic inviteCode) (peer.AddrInfo, error) {
	pid, err := peer.Decode(ic.OwnerID)
	if err != nil {
		return peer.AddrInfo{}, fmt.Errorf("app: bad owner peer id: %w", err)
	}
	addrs := make([]multiaddr.Multiaddr, 0, len(ic.OwnerAddr))
	for _, a := range ic.OwnerAddr {
		ma, err := multiaddr.NewMultiaddr(a)
		if err != nil {
			continue
		}
		addrs = append(addrs, ma)
	}
	return peer.AddrInfo{ID: pid, Addrs: addrs}, nil
}

// validEntityID admits a guild, channel, category or thread id of the one
// shape every client has ever minted (domain.NewID: 16 random bytes as 32
// lowercase hex). Applied where such an id first arrives from a peer.
func validEntityID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// sanitizeChannelRefs holds a channel record from a peer to the id shape:
// its own id must be well formed (false refuses the record), a thread's
// parent too; a malformed category or link is dropped as advisory layout.
func sanitizeChannelRefs(ch *domain.Channel) bool {
	if !validEntityID(ch.ID) {
		return false
	}
	if ch.Parent != "" && !validEntityID(ch.Parent) {
		return false
	}
	if ch.Category != "" && !validEntityID(ch.Category) {
		ch.Category = ""
	}
	if len(ch.Links) > 0 {
		keep := ch.Links[:0:0]
		for _, l := range ch.Links {
			if validEntityID(l) {
				keep = append(keep, l)
			}
		}
		ch.Links = keep
	}
	return true
}

// admitsInviteGuild: an invite may name a well-formed guild id, or any id of
// a guild this device already holds.
func (s *Service) admitsInviteGuild(id string) bool {
	if validEntityID(id) {
		return true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, known := s.guilds[id]
	return known
}

// sanitizeGuildRecord drops the channels of a guild record from a peer whose
// ids are malformed, and malformed references in the rest.
func sanitizeGuildRecord(g *domain.Guild) {
	keep := g.Channels[:0:0]
	for _, ch := range g.Channels {
		if sanitizeChannelRefs(&ch) {
			keep = append(keep, ch)
		}
	}
	g.Channels = keep
}

// presetPrefix marks a banner that names an entry in the client's preset
// library rather than carrying an image. See SetGuildProfile.
const presetPrefix = "preset:"

// validPresetID bounds a preset id to a charset that cannot escape the CSS
// context the client renders it in. Validated on the way in AND wherever a
// peer's guild metadata is learned, because a remote peer's string is no more
// trustworthy than a local one.
func validPresetID(id string) bool {
	if id == "" || len(id) > 32 || reservedID(id) {
		return false
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// threadAnnouncement is the channel_added a new thread is announced with to
// the whole guild. A thread of a restricted channel carries its opener sealed
// under the thread's key, with that key's grant (see OpenerSealed); any other
// carries it in the clear, as before.
func (s *Service) threadAnnouncement(guildID string, ch domain.Channel, opener *domain.Message, restricted bool) (guildMeta, error) {
	meta := guildMeta{Type: "channel_added", Channel: ch, Opener: opener}
	if !restricted || opener == nil {
		return meta, nil
	}
	raw, _ := json.Marshal(*opener)
	frame, err := s.sealForSend(guildID, ch.ID, raw, false)
	if err != nil {
		return guildMeta{}, err
	}
	if !chanseal.IsSealed(frame) {
		return guildMeta{}, errCannotSeeHere // never the opener in the clear
	}
	meta.Opener, meta.OpenerSealed = nil, frame
	if sc, id, _, ok := chanseal.PeekScope(frame); ok {
		s.chanKeys.mu.Lock()
		if gr := s.chanKeysLocked().grants[sc][id]; gr != nil {
			meta.Grant = gr.raw
		}
		s.chanKeys.mu.Unlock()
	}
	return meta, nil
}
