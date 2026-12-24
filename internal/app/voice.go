package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/routing"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"

	"github.com/ZahakJ/concord/internal/domain"
	cnet "github.com/ZahakJ/concord/internal/net"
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
	// "join": how many media connections this node's page reports for the
	// room (SetVoiceLinks). Absent until a page has reported, and from every
	// node that predates it. Presence says a node is in the room; this says
	// whether anybody is behind it. A device of the same account reads it to
	// decide whether the call is already answered there or should ring here.
	Links *int `json:"links,omitempty"`
	// "join": what this node's page is sharing and lets people outside the
	// call peek at ("s" screen, "c" camera, "sc" both; absent for nothing),
	// and the fingerprints it is serving a peek to right now
	// (SetVoicePeekState, voicepeek.go). Optional and new: an older node
	// ignores both, and an older page never sets them, so it is never peeked.
	Live string   `json:"live,omitempty"`
	Eyes []string `json:"eyes,omitempty"`
	// "join" and "leave": when the sender said it, in its own nanoseconds,
	// rising with every presence it publishes (nextVoiceSeq). Gossip does
	// not keep a sender's order — received messages are checked by a pool
	// of workers — so a page hanging up had its last link-count "join"
	// overtake its "leave", and the node stood in everybody's roster again,
	// ringing them, until the TTL ran out. A receiver drops a presence older
	// than the last one it took from the same node in the same room. Absent
	// from an older node, whose presence is taken as it always was.
	// A call control carries one too (callControlKey): it is published more
	// than once, and the number is how a receiver keeps only the first copy,
	// and never an older control over a newer one about the same thing.
	Seq int64 `json:"seq,omitempty"`
}

// maxVoiceLinks bounds the count a peer may claim; a room is a small mesh.
const maxVoiceLinks = 999

// linksDest is how a join's link count rides the presence callback's dest
// slot, which a join does not otherwise use (a leave's reason does the same).
const linksDest = "links:"

// LeaveReasonUnload marks a goodbye sent by a page going away.
const LeaveReasonUnload = "unload"

// LeaveReasonMoved marks a goodbye from a device whose call moved to another
// device of the same account ("Switch here"): the person is still in the call.
const LeaveReasonMoved = "moved"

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
	// The guild's peek topic rides along with its voice rooms (voicepeek.go).
	s.watchPeeks(groupID, channelID)
	_ = s.ps.Subscribe(s.ctx, topic, func(from peer.ID, data []byte) {
		// A restricted channel's presence is sealed under its key (chanlane.go).
		data, ok := s.openSide(channelID, data)
		if !ok {
			return
		}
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
			// The topic is not a secret and anybody can publish to it: its name
			// is a hash of ids every past member knows, and the announcement is
			// plaintext signed by whatever key sent it. Who may be in this
			// room is who is in the guild NOW, by this device's own roster.
			// Without this somebody kicked or banned could still announce
			// themselves into a call, be shown in it and be offered media, and
			// anybody at all could make this node look them up and dial them.
			if !s.callMember(channelID, fpr) {
				return
			}
			// "held" and "unheld" are this node talking to its own pages
			// (bridge/voicelife.go); they are never sent, so one that arrives
			// is somebody else's.
			// "take" is the same: raised by this node for a request from one
			// of the account's own devices (calltake.go), never off this topic,
			// where anybody in the guild could use it to hang somebody up.
			if a.Action == "held" || a.Action == "unheld" || a.Action == "take" {
				return
			}
			// A leave has no destination; its slot carries the leave's reason
			// to the client instead (bridge.VoicePresence.Reason). Only the one
			// known value passes, so nothing a peer writes reaches the UI raw.
			// An older word from this node, overtaken in gossip by a newer
			// one, is dropped: above all a "join" landing after its "leave".
			if (a.Action == "join" || a.Action == "leave") && s.staleVoicePresence(from, channelID, a.Seq) {
				return
			}
			// A call control's repeats, and one overtaken by a newer control
			// about the same thing (callControlRepeats), go no further.
			if k := callControlKey(a.Action, a.Target); k != "" && s.staleVoicePresence(from, controlSeenKey(channelID, k), a.Seq) {
				return
			}
			dest := a.Dest
			switch a.Action {
			case "leave":
				dest = ""
				if a.Reason == LeaveReasonUnload || a.Reason == LeaveReasonMoved {
					dest = a.Reason
				}
			case "join":
				// A join has no destination either; its slot carries the
				// link count, as a number this node formats itself.
				dest = ""
				if a.Links != nil {
					dest = linksDest + strconv.Itoa(min(max(*a.Links, 0), maxVoiceLinks))
				}
				// What it is sharing for peeks, and whom it is serving,
				// sanitised and kept for the bridge to read (VoicePeekInfo).
				s.noteVoiceLive(from, channelID, a.Live, a.Eyes)
			}
			// Somebody is in a room this node is in: the two are about to
			// exchange offers, node to node. Hearing them does not mean being
			// connected to them (gossip comes through any subscriber), so
			// make sure of the connection now rather than on the first offer.
			if a.Action == "join" && from != s.host.PeerID() && s.InVoiceRoom(channelID) {
				s.reachCallPeer(channelID, from)
			}
			ready := s.noteVoiceRoom(from, channelID, a.Action)
			s.emitVoicePresence(from.String(), fpr, channelID, a.Action, a.Target, dest)
			// What they signalled ahead of this join goes up after it, so the
			// page has them on its roster by then (voiceroom.go).
			for _, d := range ready {
				s.emitVoiceSignal(from.String(), channelID, d)
			}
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
	// A restricted room refuses locally: no presence, no media (chanaccess.go).
	// This is also what makes a "move" into such a room a no-op for someone
	// who may not see it.
	if gid, ok := s.channelGuild(channelID); ok && !s.canSeeChannel(gid, channelID, s.id.Fingerprint()) {
		return errCannotSeeHere
	}
	// Make sure we're listening (normally already are via trackGuild/addChannel).
	s.watchVoice(groupID, channelID)

	// Joining a room this node was only peeking at ends the peek first: the
	// two are never held at once (voicepeek.go).
	s.endPeek(channelID)

	// Recorded under meetingGate: an expired meeting's sweep either sees
	// this call and keeps the room, or has already marked the room closing.
	s.meetingGate.Lock()
	if s.meetingClosingLocked(channelID) {
		s.meetingGate.Unlock()
		return errMeetingClosed
	}
	s.voiceMu.Lock()
	if _, in := s.voiceRooms[channelID]; in {
		s.voiceMu.Unlock()
		s.meetingGate.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.voiceRooms[channelID] = cancel
	s.voiceMu.Unlock()
	s.meetingGate.Unlock()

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
		delete(s.voiceLinks, channelID)
		delete(s.voicePeekState, channelID)
	}
	s.voiceMu.Unlock()
	if !in {
		return nil
	}
	cancel()
	// The call's relay, as either end of it, goes with the call.
	s.endCallRelay(channelID)

	if groupID, err := s.groupForChannel(channelID); err == nil {
		// After any join already on its way out, and before none (voiceSayMu).
		s.voiceSayMu.Lock()
		payload, _ := json.Marshal(voiceAnnounce{ChannelID: channelID, Action: "leave", Reason: reason, Seq: s.nextVoiceSeqLocked()})
		_ = s.ps.Publish(s.ctx, domain.VoiceTopicID(groupID, channelID), payload)
		s.voiceSayMu.Unlock()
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
	err = s.host.SendSignal(s.ctx, pid, data)
	if err != nil {
		s.noteSignalLost(pid, err)
	}
	return err
}

// callMember reports whether an account may take part in a channel's calls:
// a current member of the channel's guild (or DM) by this device's own MLS
// roster, not banned and not removed. A guild whose roster cannot be read on
// this device answers no; so does a channel this node does not know.
func (s *Service) callMember(channelID, fingerprint string) bool {
	if fingerprint == "" {
		return false
	}
	s.mu.RLock()
	guildID, ok := s.channelToGuild[channelID]
	s.mu.RUnlock()
	if !ok || s.isBanned(guildID, fingerprint) || s.isRemoved(guildID, fingerprint) {
		return false
	}
	// A restricted channel's calls are for those allowed in it: no allowed
	// participant opens media to an excluded account (chanaccess.go).
	if !s.canSeeChannel(guildID, channelID, fingerprint) {
		return false
	}
	return s.guildHasMember(guildID, fingerprint)
}

// Kinds of signalling blob (signalShape).
const (
	sigMesh    = "mesh"
	sigDecline = "decline"
	sigPeek    = "peek"
)

// peekTypes are the "t" values a peek blob may carry (voicepeek.go).
var peekTypes = map[string]bool{
	"want": true, "offer": true, "answer": true, "ice": true, "tier": true, "deny": true, "bye": true,
}

// signalChannel reads which channel a mesh blob or a decline is about, or ""
// for anything else (signalShape).
func signalChannel(data []byte) string {
	ch, kind, _ := signalShape(data)
	if kind == sigPeek {
		return ""
	}
	return ch
}

// signalShape reads which channel a signalling blob is about and what kind of
// blob it is: a mesh blob names it as channelId, a decline as decline
// (frontend lib/callflow.js), a peek as peek (lib/peek.js). For a peek it also
// reads the blob's type, t. It answers "" for anything it would not stake a
// membership check on.
//
// It reads the blob the way the page does, not the way encoding/json does.
// Unmarshal into a struct matches keys without regard to case and lets the
// last one win, while the page's JSON.parse is exact. So a blob carrying
// "channelId" for one room and "CHANNELID" for another was checked here
// against the second and acted on there under the first, which let somebody
// removed from a guild signal its call through any other room they shared
// with the victim. Here: an object, no key twice, no other spelling of any of
// the three keys, exactly one of them, and its value a non-empty string. A
// peek blob's t is read the same way and must be one of peekTypes.
func signalShape(data []byte) (channel, kind, typ string) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return "", "", ""
	}
	seen := map[string]bool{}
	var found []string // kinds named, in order
	var t string
	var hasT, upperT bool
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok || seen[key] {
			return "", "", ""
		}
		seen[key] = true
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return "", "", ""
		}
		var k string
		switch key {
		case "channelId":
			k = sigMesh
		case "decline":
			k = sigDecline
		case "peek":
			k = sigPeek
		case "t":
			// Read for every blob, so a repeated or odd t is refused whatever
			// kind it turns out to be; only a peek's is used.
			if json.Unmarshal(raw, &t) != nil {
				t = "\x00" // not a string: refused below if this is a peek
			}
			hasT = true
			continue
		default:
			if strings.EqualFold(key, "channelId") || strings.EqualFold(key, "decline") ||
				strings.EqualFold(key, "peek") {
				return "", "", ""
			}
			if key == "T" {
				upperT = true // refused for a peek, below
			}
			continue
		}
		var v string
		if json.Unmarshal(raw, &v) != nil || v == "" {
			return "", "", ""
		}
		found = append(found, k)
		channel = v
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return "", "", ""
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", "", "" // something after the object
	}
	if len(found) != 1 {
		return "", "", ""
	}
	kind = found[0]
	if kind == sigPeek {
		if !hasT || upperT || !peekTypes[t] {
			return "", "", ""
		}
		return channel, kind, t
	}
	return channel, kind, ""
}

// signalAllowed reports which channel a signalling blob from a peer may be
// delivered for, or "" when it may not be delivered: the blob names exactly
// one channel, and the sender's account is a member of that channel's guild
// now. The mesh opens a connection for any blob from a peer it does not hold,
// so this is the door to a media path. The channel checked here is handed to
// the page with the blob, and the page goes by that, never by reading the
// blob again.
func (s *Service) signalAllowed(from peer.ID, data []byte) (ch, kind, typ string) {
	fpr := s.presence(from).Fingerprint
	if s.IsBlocked(fpr) {
		return "", "", ""
	}
	ch, kind, typ = signalShape(data)
	if ch == "" || !s.callMember(ch, fpr) {
		return "", "", ""
	}
	return ch, kind, typ
}

// What a presence heard on a topic may cost this node in lookups and dials.
const (
	// callReachBackoff: a call peer that could not be reached is not tried
	// again on the strength of its presence for this long. Its heartbeat
	// arrives every few seconds for as long as it likes.
	callReachBackoff = 60 * time.Second
	// callReachAtOnce bounds presence-driven reaches in flight.
	callReachAtOnce = 4
	// callRoomPlausible: more distinct nodes than this announcing in one room
	// within a heartbeat window is not a call this node dials into. A mesh
	// call is a handful of people.
	callRoomPlausible = 32
	callRoomWindow    = 10 * time.Second
)

// callReach is the bookkeeping behind reachCallPeer (guarded by its own mu).
type callReach struct {
	mu      sync.Mutex
	flying  map[peer.ID]bool
	failed  map[peer.ID]time.Time
	heard   map[string]map[peer.ID]time.Time // channel -> node -> last join heard
	attempt func(peer.ID) error              // tests only; the real one is host.ReachPeer
}

// allow notes that p was heard in channelID and reports whether a reach for
// it may start now. A true answer claims a slot; done releases it.
func (c *callReach) allow(channelID string, p peer.ID, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.flying == nil {
		c.flying = map[peer.ID]bool{}
		c.failed = map[peer.ID]time.Time{}
		c.heard = map[string]map[peer.ID]time.Time{}
	}
	room := c.heard[channelID]
	if room == nil {
		if len(c.heard) >= 256 {
			clear(c.heard)
		}
		room = map[peer.ID]time.Time{}
		c.heard[channelID] = room
	}
	for id, at := range room {
		if now.Sub(at) > callRoomWindow {
			delete(room, id)
		}
	}
	if _, known := room[p]; known || len(room) <= callRoomPlausible {
		room[p] = now
	}
	if len(room) > callRoomPlausible {
		return false
	}
	if c.flying[p] || len(c.flying) >= callReachAtOnce {
		return false
	}
	if at, ok := c.failed[p]; ok && now.Sub(at) < callReachBackoff {
		return false
	}
	c.flying[p] = true
	return true
}

func (c *callReach) done(p peer.ID, err error, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.flying, p)
	if err == nil {
		delete(c.failed, p)
		return
	}
	if len(c.failed) >= 1024 {
		clear(c.failed)
	}
	c.failed[p] = now
}

// reachCallPeer connects, in the background, to a member's node heard in a
// room this node is in. The caller has already established that the node
// belongs to a current member (watchVoice); this bounds what it costs.
func (s *Service) reachCallPeer(channelID string, p peer.ID) {
	if s.host.Linked(p) {
		return
	}
	if !s.callReach.allow(channelID, p, time.Now()) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
		defer cancel()
		var err error
		if s.callReach.attempt != nil {
			err = s.callReach.attempt(p)
		} else {
			err = s.host.ReachPeer(ctx, p)
		}
		s.callReach.done(p, err, time.Now())
	}()
}

// signalFailure names why a signal was not sent, in one of a fixed set of
// words. The error itself is never logged: a dial error spells out the peer's
// id and every address tried, which is where somebody lives.
func signalFailure(err error) string {
	var dial *swarm.DialError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, cnet.ErrReachBackoff):
		return "no route (unreachable a moment ago)"
	case errors.Is(err, cnet.ErrReachBusy):
		return "busy"
	case errors.Is(err, network.ErrReset):
		return "stream reset"
	case errors.Is(err, swarm.ErrNoAddresses), errors.Is(err, swarm.ErrNoGoodAddresses),
		errors.Is(err, network.ErrNoConn), errors.Is(err, routing.ErrNotFound):
		return "no route"
	case errors.As(err, &dial), errors.Is(err, swarm.ErrDialBackoff), errors.Is(err, swarm.ErrAllDialsFailed):
		return "dial failed"
	}
	return "failed"
}

// noteSignalLost logs a call signal that could not be sent, at most once per
// peer every ten seconds. The page is told too, but it only writes to a
// browser console nobody has open: a call that sat on "Connecting…" used to
// leave nothing behind to say why.
func (s *Service) noteSignalLost(p peer.ID, err error) {
	now := time.Now()
	s.voiceMu.Lock()
	if s.signalLost == nil {
		s.signalLost = map[peer.ID]time.Time{}
	}
	last := s.signalLost[p]
	if now.Sub(last) >= 10*time.Second {
		if len(s.signalLost) > 256 {
			clear(s.signalLost)
		}
		s.signalLost[p] = now
	}
	s.voiceMu.Unlock()
	if now.Sub(last) < 10*time.Second {
		return
	}
	logf := s.signalLog
	if logf == nil {
		logf = log.Printf
	}
	logf("concord/app: call signal not sent: %s", signalFailure(err))
	reason, _, _ := strings.Cut(signalFailure(err), " (")
	s.LogCall("signal.fail", map[string]any{"peer": p.String(), "reason": strings.ReplaceAll(reason, " ", "-"), "err": err.Error()})
}

func (s *Service) announceVoice(topic, channelID, action string) {
	a := voiceAnnounce{ChannelID: channelID, Action: action}
	if action == "join" {
		// A join for a room already left must not go out after the leave did:
		// check and publish as one step against LeaveVoiceBecause.
		s.voiceSayMu.Lock()
		defer s.voiceSayMu.Unlock()
		s.voiceMu.Lock()
		if _, in := s.voiceRooms[channelID]; !in {
			s.voiceMu.Unlock()
			return
		}
		if n, ok := s.voiceLinks[channelID]; ok {
			a.Links = &n
		}
		if ps, ok := s.voicePeekState[channelID]; ok {
			a.Live, a.Eyes = ps.live, ps.eyes
		}
		s.voiceMu.Unlock()
		a.Seq = s.nextVoiceSeqLocked()
	}
	payload, _ := json.Marshal(a)
	payload, ok := s.sealSide(channelID, payload)
	if !ok {
		return
	}
	_ = s.ps.Publish(s.ctx, topic, payload)
}

// nextVoiceSeqLocked numbers this node's next presence (voiceAnnounce.Seq):
// the wall clock, so a restarted node still counts above what it said before,
// and never less than one past the last, so a clock stepped back does not
// make a later word look older. voiceSayMu is held.
func (s *Service) nextVoiceSeqLocked() int64 {
	s.voiceSeq = max(time.Now().UnixNano(), s.voiceSeq+1)
	return s.voiceSeq
}

// staleVoicePresence reports whether a join or leave is older than the last
// presence taken from the same node in the same room, and otherwise records
// it as the last. A presence without a number (an older node) is never stale.
// A call control is checked the same way under its own key (callControlKey),
// which also drops the repeats of one already taken.
func (s *Service) staleVoicePresence(from peer.ID, key string, seq int64) bool {
	if seq <= 0 {
		return false
	}
	s.voiceMu.Lock()
	defer s.voiceMu.Unlock()
	room := s.voiceSeen[key]
	if room[from] >= seq {
		return true
	}
	// One number per node per room (and per control); more senders than any
	// real call, or more keys than any real guild, start over rather than
	// grow without bound.
	if room == nil || len(room) >= voiceSeenMax {
		room = map[peer.ID]int64{}
		if s.voiceSeen == nil || len(s.voiceSeen) >= voiceSeenKeys {
			s.voiceSeen = map[string]map[peer.ID]int64{}
		}
		s.voiceSeen[key] = room
	}
	room[from] = seq
	return false
}

// voiceSeenMax bounds the senders remembered per room, voiceSeenKeys the rooms
// and controls (staleVoicePresence).
const (
	voiceSeenMax  = 256
	voiceSeenKeys = 4096
)

// Call controls are said once, by one press, on a topic whose gossip does not
// promise to deliver a single publish: one made while two nodes are still
// forming the topic's mesh was lost (TestCallControlSurvivesTheMeshForming),
// and a knock lost that way left somebody outside a locked call with nobody
// inside told. So a control is published again at each of these delays, the
// same bytes under the same number, unless a newer control with the same key
// has been said since. A receiver takes the first copy that reaches it and
// drops the rest, and anything older than what it already took.
var callControlRepeats = []time.Duration{1500 * time.Millisecond, 4 * time.Second}

// callControlKey names what a control is about, so a newer one supersedes it:
// an unlock the lock, an admit the door shut on the same person. "" for a
// verb that is not repeated: a sound effect played late is worse than one
// missed, and lock is also re-announced every few seconds by the page.
func callControlKey(action, target string) string {
	switch action {
	case "lock", "unlock":
		return "lock"
	case "knock":
		return "knock"
	case "state":
		return "state"
	case "admit", "door":
		return "door:" + target
	case "disconnect", "move":
		return "mod:" + target
	case "invite":
		return "invite:" + target
	}
	return ""
}

// controlSeenKey is the staleVoicePresence key of one control in one room.
func controlSeenKey(channelID, key string) string { return channelID + "\x00" + key }

// repeatCallControl publishes a control again on callControlRepeats, until a
// newer control with the same key replaces it.
func (s *Service) repeatCallControl(topic, seenKey string, seq int64, payload []byte) {
	for _, d := range callControlRepeats {
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(d):
		}
		s.voiceSayMu.Lock()
		current := s.voiceCtl[seenKey] == seq
		s.voiceSayMu.Unlock()
		if !current {
			return
		}
		_ = s.ps.Publish(s.ctx, topic, payload)
	}
}

// SetVoiceLinks records how many media connections the page holding a room's
// call has, for the presence heartbeat to carry. A change is announced at
// once rather than on the next beat: it is what stops this account's other
// devices ringing for a call that has just been answered here. A room this
// node is not in is ignored.
func (s *Service) SetVoiceLinks(channelID string, n int) {
	n = min(max(n, 0), maxVoiceLinks)
	s.voiceMu.Lock()
	_, in := s.voiceRooms[channelID]
	old, known := s.voiceLinks[channelID]
	if in {
		if s.voiceLinks == nil {
			s.voiceLinks = map[string]int{}
		}
		s.voiceLinks[channelID] = n
	}
	s.voiceMu.Unlock()
	if !in || (known && old == n) {
		return
	}
	// The room may have been left since the lock was dropped; a "join" sent
	// after the leave would put this node back in everybody's roster.
	if groupID, err := s.groupForChannel(channelID); err == nil && s.InVoiceRoom(channelID) {
		s.announceVoice(domain.VoiceTopicID(groupID, channelID), channelID, "join")
	}
}

// InVoiceRoom reports whether this node is in one channel's voice room.
func (s *Service) InVoiceRoom(channelID string) bool {
	s.voiceMu.Lock()
	defer s.voiceMu.Unlock()
	_, in := s.voiceRooms[channelID]
	return in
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
	a := voiceAnnounce{ChannelID: channelID, Action: action, Target: target, Dest: dest}
	key := callControlKey(action, target)
	seenKey := controlSeenKey(channelID, key)
	if key != "" {
		s.voiceSayMu.Lock()
		a.Seq = s.nextVoiceSeqLocked()
		if s.voiceCtl == nil {
			s.voiceCtl = map[string]int64{}
		}
		s.voiceCtl[seenKey] = a.Seq
		s.voiceSayMu.Unlock()
	}
	payload, _ := json.Marshal(a)
	payload, ok := s.sealSide(channelID, payload)
	if !ok {
		return errCannotSeeHere
	}
	topic := domain.VoiceTopicID(groupID, channelID)
	if err := s.ps.Publish(s.ctx, topic, payload); err != nil {
		return err
	}
	if key != "" {
		go s.repeatCallControl(topic, seenKey, a.Seq, payload)
	}
	return nil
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
// channelID is the channel the node checked the sender against; the page
// applies the blob to that call and no other.
func (s *Service) OnVoiceSignal(fn func(from, channelID string, data []byte)) {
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

func (s *Service) emitVoiceSignal(from, channelID string, data []byte) {
	s.mu.RLock()
	cbs := append([]func(string, string, []byte){}, s.onVoiceSignal...)
	s.mu.RUnlock()
	for _, cb := range cbs {
		cb(from, channelID, data)
	}
}

// OnPeekSignal fires when a peek blob (voicepeek.go) passes the gate. It is a
// callback of its own so that nothing registered for the mesh's signals can
// be handed one: the bridge marks what arrives here as kind "peek", and the
// page routes on that before its mesh door.
func (s *Service) OnPeekSignal(fn func(from, channelID string, data []byte)) {
	s.mu.Lock()
	s.onPeekSignal = append(s.onPeekSignal, fn)
	s.mu.Unlock()
}

func (s *Service) emitPeekSignal(from, channelID string, data []byte) {
	s.mu.RLock()
	cbs := append([]func(string, string, []byte){}, s.onPeekSignal...)
	s.mu.RUnlock()
	for _, cb := range cbs {
		cb(from, channelID, data)
	}
}
