package bridge

import (
	"sync/atomic"
	"time"
)

// The node hears every room's presence whether or not a page is open; a page
// used to learn who was in a call only from the heartbeats that arrived after
// it loaded. So a page reloaded in the middle of a call came back blank for up
// to a heartbeat, and then rang for the call it had just been in. The node
// keeps what it heard, and a page asks once at load (VoiceRosters).

// voiceSeenTTL is how long a presence stays listed without being heard again.
// The page drops a roster entry on the same clock (lib/state.svelte.js).
var voiceSeenTTL atomic.Int64 // a duration; atomic because a test shortens it

func init() { voiceSeenTTL.Store(int64(9 * time.Second)) }

// maxSeenRooms bounds the table against a peer announcing rooms without end.
const maxSeenRooms = 512

// maxSeenPerRoom bounds one room against nodes announcing without end. The
// node hands a page everything in the table, so its size is the page's too.
const maxSeenPerRoom = 64

type seenPeer struct {
	fingerprint string
	links       *int
	live        string
	since, at   time.Time
}

// VoiceSeenView is one node heard in a voice room.
type VoiceSeenView struct {
	ChannelID   string `json:"channelId"`
	From        string `json:"from"`
	Fingerprint string `json:"fingerprint"`
	Links       *int   `json:"links,omitempty"`
	// Live: what it shares for peeks, as its last join said.
	Live string `json:"live,omitempty"`
	// AgeMs is how long ago it was last heard; SinceMs how long ago it was
	// first heard in this stay. Durations, not times: the page's clock is not
	// the node's.
	AgeMs   int64 `json:"ageMs"`
	SinceMs int64 `json:"sinceMs"`
	// Ours: one of this account's devices has been in this call since the
	// room was last empty. A call like that is one to go back to, not one to
	// ring for.
	Ours bool `json:"ours,omitempty"`
}

// noteVoiceSeen folds one presence into the table. ownFpr is this account's
// fingerprint: another device of ours in the room marks the call as ours.
func (b *Bridge) noteVoiceSeen(p VoicePresence, ownFpr string) {
	if p.ChannelID == "" || p.From == "" || (p.Action != "join" && p.Action != "leave") {
		return
	}
	v := b.voice()
	now := time.Now()
	v.mu.Lock()
	defer v.mu.Unlock()
	// Whoever in this room has gone quiet is gone, as of now and not as of
	// the next time a page asks: a room whose every entry is stale is empty,
	// and what is heard next in it starts a new call.
	v.pruneSeen(p.ChannelID, now)
	room := v.seen[p.ChannelID]
	if p.Action == "leave" {
		delete(room, p.From)
		v.settleSeen(p.ChannelID)
		return
	}
	if room == nil {
		if len(v.seen) >= maxSeenRooms {
			v.sweepSeen(now)
			if len(v.seen) >= maxSeenRooms {
				return
			}
		}
		// The first node into an empty room starts a new call, unless this
		// node is the one already waiting in it.
		if _, held := v.rooms[p.ChannelID]; !held {
			delete(v.ours, p.ChannelID)
		}
		room = map[string]*seenPeer{}
		v.seen[p.ChannelID] = room
	}
	e := room[p.From]
	if e == nil && len(room) >= maxSeenPerRoom {
		return // a call is a handful of people; this is something else
	}
	if e == nil || now.Sub(e.at) > time.Duration(voiceSeenTTL.Load()) {
		e = &seenPeer{since: now}
		room[p.From] = e
	}
	e.fingerprint, e.at, e.live = p.Fingerprint, now, p.Live
	if p.Links != nil {
		e.links = p.Links
	}
	// Another device of ours that is connected to somebody in the room (or an
	// older build, which does not say). One that only sits there is not in a
	// call: it is the node with no page behind it.
	if ownFpr != "" && p.Fingerprint == ownFpr && (e.links == nil || *e.links > 0) {
		v.ours[p.ChannelID] = true
	}
}

// noteVoiceOurs marks a room this node itself joined.
func (b *Bridge) noteVoiceOurs(channelID string) {
	v := b.voice()
	v.mu.Lock()
	v.ours[channelID] = true
	v.mu.Unlock()
}

// settleSeen forgets a room nobody is listed in. Caller holds v.mu. "Ours"
// goes with it unless this node is still in the room: the next call there is a
// new call, and rings.
func (v *voiceOwners) settleSeen(channelID string) {
	if len(v.seen[channelID]) > 0 {
		return
	}
	delete(v.seen, channelID)
	if _, held := v.rooms[channelID]; !held {
		delete(v.ours, channelID)
	}
}

// pruneSeen drops one room's presences that have gone quiet, and the room
// with them when none is left. Caller holds v.mu.
func (v *voiceOwners) pruneSeen(channelID string, now time.Time) {
	room, ok := v.seen[channelID]
	if !ok {
		return
	}
	for from, e := range room {
		if now.Sub(e.at) > time.Duration(voiceSeenTTL.Load()) {
			delete(room, from)
		}
	}
	v.settleSeen(channelID)
}

// sweepSeen drops every presence that has gone quiet. Caller holds v.mu.
func (v *voiceOwners) sweepSeen(now time.Time) {
	for ch := range v.seen {
		v.pruneSeen(ch, now)
	}
}

// VoiceRosters lists every node heard in a voice room within voiceSeenTTL: the
// calls that are live right now, for a page that has just loaded.
func (b *Bridge) VoiceRosters() []VoiceSeenView {
	v := b.voice()
	now := time.Now()
	v.mu.Lock()
	defer v.mu.Unlock()
	v.sweepSeen(now)
	out := []VoiceSeenView{}
	for ch, room := range v.seen {
		for from, e := range room {
			out = append(out, VoiceSeenView{
				ChannelID: ch, From: from, Fingerprint: e.fingerprint, Links: e.links, Live: e.live,
				AgeMs: now.Sub(e.at).Milliseconds(), SinceMs: now.Sub(e.since).Milliseconds(),
				Ours: v.ours[ch],
			})
		}
	}
	return out
}
