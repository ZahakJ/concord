package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/domain"
)

// Voice/video is a browser-to-browser WebRTC mesh. Go's only jobs are:
//   1. Presence — announce who is in a channel's voice room (over gossipsub), so
//      each peer knows whom to open a media connection with.
//   2. Signaling relay — carry the WebRTC SDP/ICE blobs between two peers (over
//      the libp2p signal protocol), so their browsers can establish the direct,
//      end-to-end-encrypted (DTLS-SRTP) media connection.
//
// The audio/video itself never passes through Go; it flows peer-to-peer between
// the browsers. This keeps the backend simple (no native audio stack) and works
// identically in the browser-served and Wails desktop front ends.

const voiceHeartbeat = 3 * time.Second

// voiceAnnounce is the gossipsub presence message for a voice room. It also
// carries the "soft lock" control actions (lock/unlock/knock/admit) on the same
// topic — everyone watching the channel already receives it, so no new plumbing
// and, crucially, no changes to the WebRTC media path.
type voiceAnnounce struct {
	ChannelID string `json:"channelId"`
	// "join"|"leave"|"lock"|"unlock"|"knock"|"admit"|"door"|"move"|"disconnect"
	//
	// Two more actions exist but are deliberately NEVER published: "unknock"
	// (a knock withdrawn) and "refuse" (a knock declined) are emitted locally
	// for browser guests only, whose sessions live on this node alone. Putting
	// them on the topic would reach clients that treat an unknown action as a
	// join and grow a phantom participant.
	Action string `json:"action"`
	// The fingerprint being acted on: admitted, moved, or disconnected.
	Target string `json:"target,omitempty"`
	// "move": the voice channel to send them to.
	Dest string `json:"dest,omitempty"`
	// "leave": why, when it was not somebody pressing End call. "unload" is a
	// page that was reloaded or closed — a 1:1 on the other side holds the call
	// for a moment so a reload can come straight back. Optional and new: an
	// older peer ignores it (and so ends the call at once, as it always did),
	// and an older sender never sets it.
	Reason string `json:"reason,omitempty"`
}

// LeaveReasonUnload marks a goodbye sent by a page going away.
const LeaveReasonUnload = "unload"

// watchVoice passively subscribes to a voice channel's presence topic so this
// peer learns who is in the call WITHOUT joining it (guild-wide presence, like
// the sidebar). Called for every voice channel in every guild we're in;
// idempotent per channel.
func (s *Service) watchVoice(groupID []byte, channelID string) {
	s.voiceMu.Lock()
	if s.voiceWatched[channelID] {
		s.voiceMu.Unlock()
		return
	}
	s.voiceWatched[channelID] = true
	s.voiceMu.Unlock()

	topic := domain.VoiceTopicID(groupID, channelID)
	_ = s.ps.Subscribe(s.ctx, topic, func(from peer.ID, data []byte) {
		var a voiceAnnounce
		if json.Unmarshal(data, &a) == nil && a.ChannelID == channelID {
			// s.presence, NOT presenceFor: the fingerprint here is what the UI
			// names the participant by, checks permissions against, and compares
			// with its own to decide "this is me on another device". presenceFor
			// reads the key out of the PeerID, which for a LINKED device is that
			// device's own key — an account nobody has ever heard of. So your own
			// phone joined the call as a nameless stranger, on a client that had a
			// perfectly good "(other device)" label ready for it, and a moderator's
			// permissions were checked against an identity with no roles.
			fpr := s.presence(from).Fingerprint
			// Everything a voice room can do to you rides this one topic:
			// appearing in the sidebar roster, playing a soundboard clip in
			// your ears, knocking at a call you are in, and ringing you with
			// an "invite" that opens a dialog. A blocked account gets none of
			// it — dropped here rather than in each client, because there are
			// three clients and one topic.
			if s.IsBlocked(fpr) {
				return
			}
			// A leave has no destination; its slot carries the leave's reason
			// to the client instead (bridge.VoicePresence.Reason). Only the one
			// known value passes, so nothing a peer writes reaches the UI raw.
			dest := a.Dest
			if a.Action == "leave" {
				dest = ""
				if a.Reason == LeaveReasonUnload {
					dest = LeaveReasonUnload
				}
			}
			s.emitVoicePresence(from.String(), fpr, channelID, a.Action, a.Target, dest)
		}
	})
}

// VoiceRoomIDs lists the channels whose voice room this node is in.
func (s *Service) VoiceRoomIDs() []string {
	s.voiceMu.Lock()
	defer s.voiceMu.Unlock()
	ids := make([]string, 0, len(s.voiceRooms))
	for ch := range s.voiceRooms {
		ids = append(ids, ch)
	}
	return ids
}

// InVoice reports whether this node is in any voice room.
func (s *Service) InVoice() bool {
	s.voiceMu.Lock()
	defer s.voiceMu.Unlock()
	return len(s.voiceRooms) > 0
}

// JoinVoice enters the voice room for a channel: it periodically announces its
// presence so peers (including late joiners) discover it and open a media
// connection. Presence listening is already handled by watchVoice. Idempotent.
func (s *Service) JoinVoice(channelID string) error {
	groupID, err := s.groupForChannel(channelID)
	if err != nil {
		return err
	}
	// Make sure we're listening (normally already are via trackGuild/addChannel).
	s.watchVoice(groupID, channelID)

	s.voiceMu.Lock()
	if _, in := s.voiceRooms[channelID]; in {
		s.voiceMu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.voiceRooms[channelID] = cancel
	s.voiceMu.Unlock()

	topic := domain.VoiceTopicID(groupID, channelID)
	// Announce immediately, then heartbeat until we leave.
	s.announceVoice(topic, channelID, "join")
	go func() {
		t := time.NewTicker(voiceHeartbeat)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.announceVoice(topic, channelID, "join")
			}
		}
	}()
	return nil
}

// reannounceVoice re-publishes our presence in every room we are in.
//
// Called when a peer connects. Gossip is fire-and-forget and the heartbeat is
// every three seconds, so a peer that arrives just after a beat waits out the
// rest of it before it can know we are in a call — on top of however long it
// took to arrive. One publish per room on connect costs nothing and removes that
// whole window, which is the difference between "I joined the call and my
// desktop knew" and "I joined the call and then waited".
func (s *Service) reannounceVoice() {
	s.voiceMu.Lock()
	rooms := make([]string, 0, len(s.voiceRooms))
	for ch := range s.voiceRooms {
		rooms = append(rooms, ch)
	}
	s.voiceMu.Unlock()
	for _, ch := range rooms {
		if groupID, err := s.groupForChannel(ch); err == nil {
			s.announceVoice(domain.VoiceTopicID(groupID, ch), ch, "join")
		}
	}
}

// LeaveVoice leaves a channel's voice room, announcing departure.
func (s *Service) LeaveVoice(channelID string) error {
	return s.LeaveVoiceBecause(channelID, "")
}

// LeaveVoiceBecause leaves like LeaveVoice and says why on the goodbye:
// LeaveReasonUnload for a page that went away, "" for an ordinary hang-up.
func (s *Service) LeaveVoiceBecause(channelID, reason string) error {
	s.voiceMu.Lock()
	cancel, in := s.voiceRooms[channelID]
	if in {
		delete(s.voiceRooms, channelID)
	}
	s.voiceMu.Unlock()
	if !in {
		return nil
	}
	cancel()

	if groupID, err := s.groupForChannel(channelID); err == nil {
		payload, _ := json.Marshal(voiceAnnounce{ChannelID: channelID, Action: "leave", Reason: reason})
		_ = s.ps.Publish(s.ctx, domain.VoiceTopicID(groupID, channelID), payload)
	}
	return nil
}

// RelaySignal forwards an opaque WebRTC signaling blob to a specific peer.
//
// A browser guest in a meeting is a peer too — "guest:<session>" — but it has
// no libp2p identity, so its signaling goes back down the guest stream it
// arrived on (see guest.go). The mesh upstairs never has to know the
// difference: media is still direct, P2P, DTLS-SRTP.
func (s *Service) RelaySignal(toPeerID string, data []byte) error {
	if strings.HasPrefix(toPeerID, "guest:") {
		return s.relayToGuest(toPeerID, data)
	}
	pid, err := peer.Decode(toPeerID)
	if err != nil {
		return fmt.Errorf("app: bad peer id: %w", err)
	}
	return s.host.SendSignal(s.ctx, pid, data)
}

func (s *Service) announceVoice(topic, channelID, action string) {
	payload, _ := json.Marshal(voiceAnnounce{ChannelID: channelID, Action: action})
	_ = s.ps.Publish(s.ctx, topic, payload)
}

// PublishCallControl broadcasts a call control action (lock/unlock/knock/admit/
// door, or a moderator's move/disconnect) on a channel's voice topic.
//
// Most of it is advisory: a move or a disconnect is a request each client obeys
// only after checking the sender really holds the authority. The LOCK is not,
// any more. "door" is what somebody already inside a locked call publishes when
// a fingerprint that is not on the admitted set announces itself — the insider
// refuses that peer's mesh connection and turns the walk-in into a knock, which
// is enforcement rather than advice, because the thing the walk-in came for is
// on the other side of the refusal. This verb only carries the news.
//
// A client that predates "door" falls through to its roster update, where the
// sender is an insider already in the room: the entry is re-stamped and nothing
// phantom appears. That is why it is safe to put a new verb on this topic.
//
// `target` is the fingerprint being acted on (admitted, moved, disconnected);
// `dest` is the channel a "move" sends them to. Authority is deliberately NOT
// checked here: the sender's own claim would prove nothing. Every receiver
// checks the sender's permissions against its own copy of the guild's
// governance state before obeying (see the voice-presence handler).
func (s *Service) PublishCallControl(channelID, action, target, dest string) error {
	// Browser guests ride the same verbs, but none of it goes on the wire: a
	// guest is a socket held by THIS node (guest.go), so this node is the only
	// one that can act on them and the only one that needs to hear about it.
	switch action {
	case "lock", "unlock":
		// The lock the user just set is also the guest door. Recorded from the
		// LOCAL action only — see noteGuestDoor for why a remote member's lock
		// does not decide who this node lets into its own relayed session.
		s.noteGuestDoor(channelID, action == "lock")
	case "admit", "refuse", "disconnect", "move":
		if strings.HasPrefix(target, "guest:") {
			// "move" is meaningless for a guest: their whole visit is scoped to one
			// meeting channel, so decideGuest ignores it rather than pretending.
			s.decideGuest(channelID, action, target)
			return nil
		}
		if action == "refuse" {
			// Refusal exists for guests, who are otherwise left hanging on an open
			// socket. A member's ignored knock just times out on their side, and
			// broadcasting an unknown verb would land in older clients' voice
			// rosters as a phantom participant.
			return nil
		}
	}
	groupID, err := s.groupForChannel(channelID)
	if err != nil {
		return err
	}
	s.watchVoice(groupID, channelID) // ensure we're subscribed so we can publish
	payload, _ := json.Marshal(voiceAnnounce{ChannelID: channelID, Action: action, Target: target, Dest: dest})
	return s.ps.Publish(s.ctx, domain.VoiceTopicID(groupID, channelID), payload)
}

func (s *Service) groupForChannel(channelID string) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	guildID, ok := s.channelToGuild[channelID]
	if !ok {
		return nil, fmt.Errorf("app: unknown channel %s", channelID)
	}
	return s.guilds[guildID].GroupID, nil
}

// ---- voice event callbacks (wired by the front-end transport) ----

// OnVoicePresence fires when a peer announces joining/leaving a voice room.
// from is the peer ID (used for signaling); fingerprint identifies the account.
func (s *Service) OnVoicePresence(fn func(from, fingerprint, channelID, action, target, dest string)) {
	s.mu.Lock()
	s.onVoicePresence = append(s.onVoicePresence, fn)
	s.mu.Unlock()
}

// OnVoiceSignal fires when a WebRTC signaling blob arrives from a peer.
func (s *Service) OnVoiceSignal(fn func(from string, data []byte)) {
	s.mu.Lock()
	s.onVoiceSignal = append(s.onVoiceSignal, fn)
	s.mu.Unlock()
}

func (s *Service) emitVoicePresence(from, fingerprint, channelID, action, target, dest string) {
	s.mu.RLock()
	cbs := append([]func(string, string, string, string, string, string){}, s.onVoicePresence...)
	s.mu.RUnlock()
	for _, cb := range cbs {
		cb(from, fingerprint, channelID, action, target, dest)
	}
}

func (s *Service) emitVoiceSignal(from string, data []byte) {
	s.mu.RLock()
	cbs := append([]func(string, []byte){}, s.onVoiceSignal...)
	s.mu.RUnlock()
	for _, cb := range cbs {
		cb(from, data)
	}
}
