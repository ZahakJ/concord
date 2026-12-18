package app

import (
	"encoding/json"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// Voice signals come only from somebody in the room.
//
// signalAllowed lets a blob through from any current member of the channel's
// guild. That is not enough: the page builds a peer connection, with the
// microphone on it, for a blob from any peer it does not already hold. So a
// member who never joined, never knocked and never showed in the roster could
// relay an offer straight to somebody's node and be sent their microphone, in a
// locked room or an open one.
//
// So a room's blob is passed up only from a node this one has heard announce a
// "join" in that very room, within a few heartbeats, on the presence topic
// (which watchVoice already restricts to current members). Who may be let in
// past a lock is the page's to say; it holds the admitted set.
//
// Presence and signals travel different ways (gossip vs a direct stream), so
// an offer can land a moment before the join that goes with it. A blob from a
// member that is not in the room yet is held, briefly and boundedly, and handed
// up right after that join; dropping it would cost every call an offer timeout.
// A decline needs no room: the callee declining never joined one, and it opens
// nothing.

const (
	// In the room while the heartbeat keeps coming; a leave takes them out
	// sooner.
	voicePeerTTL = 5 * voiceHeartbeat
	// How long a blob may wait for its sender's join.
	voiceHoldTTL = 10 * time.Second
	// Held blobs per sender (an offer and its candidates, with room to spare),
	// and senders held for at once.
	voiceHoldMax     = 64
	voiceHoldSenders = 32
)

type voiceHeld struct {
	channelID string
	data      []byte
	at        time.Time
	// peek: a peek blob (voicepeek.go), waiting for its sender's "peek"
	// rather than a "join". The two are released only by their own
	// announcement: a watcher's mesh blob lapses however many peeks it
	// announces, and a joiner's peek blob lapses when it joins.
	peek bool
}

// noteVoiceRoom records a member's join or leave in a room, from that room's
// presence topic. On a join it returns what the node sent ahead of it, for the
// caller to hand up after the presence itself.
func (s *Service) noteVoiceRoom(from peer.ID, channelID, action string) (ready [][]byte) {
	s.voiceMu.Lock()
	defer s.voiceMu.Unlock()
	switch action {
	case "join":
		if s.voicePeers == nil {
			s.voicePeers = map[string]map[peer.ID]time.Time{}
		}
		room := s.voicePeers[channelID]
		if room == nil {
			room = map[peer.ID]time.Time{}
			s.voicePeers[channelID] = room
		}
		room[from] = time.Now()
		// In the room now, so no longer somebody peeking at it: its peek
		// blobs stop passing the gate from here on.
		s.forgetPeekerLocked(from, channelID)
		var keep []voiceHeld
		for _, h := range s.voiceHolds[from] {
			switch {
			case time.Since(h.at) > voiceHoldTTL:
			case h.channelID == channelID && h.peek:
				// a peek blob from a node that has joined: dropped
			case h.channelID == channelID:
				ready = append(ready, h.data)
			default:
				keep = append(keep, h)
			}
		}
		if len(keep) == 0 {
			delete(s.voiceHolds, from)
		} else {
			s.voiceHolds[from] = keep
		}
	case "peek":
		if !s.notePeekerLocked(from, channelID) {
			return nil
		}
		var keep []voiceHeld
		for _, h := range s.voiceHolds[from] {
			switch {
			case time.Since(h.at) > voiceHoldTTL:
			case h.channelID == channelID && h.peek:
				ready = append(ready, h.data)
			default:
				keep = append(keep, h)
			}
		}
		if len(keep) == 0 {
			delete(s.voiceHolds, from)
		} else {
			s.voiceHolds[from] = keep
		}
	case "unpeek":
		s.forgetPeekerLocked(from, channelID)
	case "leave":
		delete(s.voicePeers[channelID], from)
		if len(s.voicePeers[channelID]) == 0 {
			delete(s.voicePeers, channelID)
		}
		delete(s.voiceLive[channelID], from)
		if len(s.voiceLive[channelID]) == 0 {
			delete(s.voiceLive, channelID)
		}
		s.forgetRelayPeer(channelID, from)
	}
	return ready
}

// signalInRoom reports whether a blob signalAllowed passed for channelID may be
// handed up now. If the sender has not been heard in the room, the blob is
// held for its join instead and the answer is no.
func (s *Service) signalInRoom(from peer.ID, channelID string, data []byte) bool {
	if isDeclineBlob(data) {
		return true
	}
	s.voiceMu.Lock()
	defer s.voiceMu.Unlock()
	if at, ok := s.voicePeers[channelID][from]; ok && time.Since(at) <= voicePeerTTL {
		return true
	}
	held := s.voiceHolds[from]
	for len(held) > 0 && time.Since(held[0].at) > voiceHoldTTL {
		held = held[1:]
	}
	if len(held) == 0 && len(s.voiceHolds) >= voiceHoldSenders {
		for p, hs := range s.voiceHolds { // senders who never joined: their holds have lapsed
			if time.Since(hs[len(hs)-1].at) > voiceHoldTTL {
				delete(s.voiceHolds, p)
			}
		}
	}
	if len(held) >= voiceHoldMax || (len(held) == 0 && len(s.voiceHolds) >= voiceHoldSenders) {
		return false
	}
	if s.voiceHolds == nil {
		s.voiceHolds = map[peer.ID][]voiceHeld{}
	}
	s.voiceHolds[from] = append(held, voiceHeld{channelID: channelID, data: data, at: time.Now()})
	return false
}

// signalGate reports whether a blob signalAllowed passed may be handed up now,
// by its kind (signalShape). A decline needs no room; a mesh blob needs its
// sender in the room, exactly as signalInRoom has always said; a peek blob
// goes by peekGate.
func (s *Service) signalGate(from peer.ID, channelID, kind, typ string, data []byte) bool {
	switch kind {
	case sigDecline:
		return true
	case sigMesh:
		return s.signalInRoom(from, channelID, data)
	case sigPeek:
		return s.peekGate(from, channelID, typ, data)
	}
	return false
}

// peekGate is the core's door for a peek blob. Two directions, and each type
// may travel only one of them (bar ice and bye, which travel both):
//
//   - member -> watcher (offer, deny): the sender has joined the room, and
//     this node is peeking at it. A watcher's offer never passes: it has not
//     joined. A member cannot open a peek to somebody who did not ask.
//   - watcher -> member (want, answer, tier): the sender has announced a peek
//     at the room and has not joined it, and this node is in the room. One
//     whose peek has not been heard yet is held for it, as a mesh blob is
//     held for its join.
//
// Only an ordinary guild's voice channel has peeks at all: a DM, a group DM
// and a meeting are refused here as well as in PeekVoice and on the topic.
func (s *Service) peekGate(from peer.ID, channelID, typ string, data []byte) bool {
	if !s.peekableRoom(channelID) {
		return false
	}
	s.voiceMu.Lock()
	defer s.voiceMu.Unlock()
	joinedAt, joined := s.voicePeers[channelID][from]
	joined = joined && time.Since(joinedAt) <= voicePeerTTL
	_, peeking := s.voicePeeks[channelID]
	_, inRoom := s.voiceRooms[channelID]
	heardAt, heard := s.voicePeekers[channelID][from]
	heard = heard && time.Since(heardAt) <= voicePeekTTL
	toWatcher := joined && peeking
	toMember := heard && !joined && inRoom
	switch typ {
	case "offer", "deny":
		return toWatcher
	case "want", "answer", "tier":
		if toMember {
			return true
		}
		if inRoom && !joined {
			s.holdLocked(from, channelID, data, true)
		}
		return false
	case "ice", "bye":
		return toWatcher || toMember
	}
	return false
}

// holdLocked keeps a peek blob for its sender's "peek", within the same bounds
// as the mesh's holds (signalInRoom). Caller holds voiceMu.
func (s *Service) holdLocked(from peer.ID, channelID string, data []byte, peek bool) {
	held := s.voiceHolds[from]
	for len(held) > 0 && time.Since(held[0].at) > voiceHoldTTL {
		held = held[1:]
	}
	if len(held) == 0 && len(s.voiceHolds) >= voiceHoldSenders {
		for p, hs := range s.voiceHolds {
			if time.Since(hs[len(hs)-1].at) > voiceHoldTTL {
				delete(s.voiceHolds, p)
			}
		}
	}
	if len(held) >= voiceHoldMax || (len(held) == 0 && len(s.voiceHolds) >= voiceHoldSenders) {
		return
	}
	if s.voiceHolds == nil {
		s.voiceHolds = map[peer.ID][]voiceHeld{}
	}
	s.voiceHolds[from] = append(held, voiceHeld{channelID: channelID, data: data, at: time.Now(), peek: peek})
}

// IsDeclineBlob reports whether a blob that passed the gate is a decline.
func IsDeclineBlob(data []byte) bool { return isDeclineBlob(data) }

// isDeclineBlob: a blob signalChannel read as a decline (it has already made
// sure there is exactly one of "channelId" and "decline", spelled exactly).
func isDeclineBlob(data []byte) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(data, &m) != nil {
		return false
	}
	_, ok := m["decline"]
	return ok
}
