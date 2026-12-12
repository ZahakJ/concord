package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/domain"
)

// Peeks: a member who is not in a voice room watches, without joining, the
// screen or camera somebody in it is sharing. Video only, served by a member
// of the room to the watcher, and never silent: the room sees an eye for as
// long as it lasts.
//
// The core's part is presence and the gate:
//
//   - A watcher announces "peek" for the room on the guild's peek topic
//     (domain.VoicePeekTopicID), a topic of its own: a client that predates
//     peeks would read an unknown action on the voice topic as a join and show
//     a phantom member. Every member hears it and the page draws the eye.
//   - A member's page says, on its join heartbeat, what it shares for peeks
//     ("live") and whom it is serving right now ("eyes"). A watcher that
//     withholds its own announcement is not served (the page's door), and a
//     page that serves it anyway names it in its own heartbeat.
//   - The signals of a peek are their own kind of blob ({"peek": channel, "t":
//     type}) and pass peekGate (voiceroom.go), never the mesh's door: a
//     watcher's mesh blob waits for a join that does not come.
//
// Only an ordinary guild has peeks. A DM, a group DM and a meeting are refused
// in PeekVoice, on the topic and at the gate.

const (
	// The watcher's announcement: at once, again shortly after (gossip is
	// missable and the watcher has usually just connected), then on a beat.
	voicePeekBeat = 2 * time.Second
	// A heard peek lasts three beats without another.
	voicePeekTTL = 3 * voicePeekBeat
	// Watchers recorded per room, and rooms with watchers.
	voicePeekersPerRoom = 16
	voicePeekRooms      = 256
	// A person watches one stream at a time: a sender heard announcing more
	// distinct rooms than this within a window is ignored.
	voicePeekRoomsPerSender = 3
	voicePeekRoomsWindow    = 3 * voicePeekBeat
	// PeekMaxPerStream: the most watchers a page serves one shared source to,
	// and so the most fingerprints its heartbeat may name.
	PeekMaxPerStream = 4
)

// voicePeekRenew: the page must call PeekVoice again within this, or the core
// stops announcing and says unpeek. A crashed page cannot leave a watcher
// served and unannounced; an eye may outlive a dead page by a few seconds,
// never the reverse. A variable so a test can shorten it.
var voicePeekRenew = 5 * time.Second

// voicePeekAnnounce is what the peek topic carries. Nothing else is read.
type voicePeekAnnounce struct {
	ChannelID string `json:"channelId"`
	Action    string `json:"action"` // "peek" | "unpeek"
}

// voicePeek is this node's own peek, while it lasts.
type voicePeek struct {
	renewed time.Time
	cancel  context.CancelFunc
}

// voicePeekState is what a node in a room shares for peeks and whom it serves.
type voicePeekState struct {
	live string
	eyes []string
}

// ErrNotPeekable: the room is not an ordinary guild's voice channel, or this
// node is in it.
var ErrNotPeekable = errors.New("app: this room cannot be peeked at")

var errNoGuestPeek = errors.New("app: no peeks in a meeting")

var fingerprintShape = regexp.MustCompile(`^[A-Z2-7]{4}( [A-Z2-7]{4}){7}$`)

// sanitizeLive keeps a "live" value only from the fixed set.
func sanitizeLive(live string) string {
	switch live {
	case "s", "c", "sc":
		return live
	}
	return ""
}

// sanitizeEyes keeps well-formed fingerprints, no repeats, at most
// PeekMaxPerStream for each source the node shares (two at most).
func sanitizeEyes(eyes []string) []string {
	var out []string
	for _, e := range eyes {
		if len(out) >= 2*PeekMaxPerStream {
			break
		}
		if !fingerprintShape.MatchString(e) {
			continue
		}
		dup := false
		for _, o := range out {
			if o == e {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, e)
		}
	}
	return out
}

// peekableRoom reports whether a channel is one peeks exist for: a voice
// channel of an ordinary guild ("" Kind) this node knows, and not restricted.
// A restricted room's presence travels sealed on its own topic; the peek
// topic is the guild's and plaintext, so a peek of one would say who is
// watching it to everyone (channel access, review P4).
func (s *Service) peekableRoom(channelID string) bool {
	s.mu.RLock()
	gid := s.channelToGuild[channelID]
	g := s.guilds[gid]
	voice := false
	if g != nil && g.Kind == "" {
		for _, c := range g.Channels {
			if c.ID == channelID {
				voice = c.ChannelType() == "voice"
				break
			}
		}
	}
	s.mu.RUnlock()
	return voice && !s.channelRestricted(gid, channelID)
}

// watchPeeks subscribes to the peek topic of the guild a voice channel belongs
// to, once per guild. Called from watchVoice.
func (s *Service) watchPeeks(groupID []byte, channelID string) {
	if !s.peekableRoom(channelID) {
		return
	}
	key := string(groupID)
	s.voiceMu.Lock()
	if s.peekWatched == nil {
		s.peekWatched = map[string]bool{}
	}
	if s.peekWatched[key] {
		s.voiceMu.Unlock()
		return
	}
	s.peekWatched[key] = true
	s.voiceMu.Unlock()
	_ = s.ps.Subscribe(s.ctx, domain.VoicePeekTopicID(groupID), func(from peer.ID, data []byte) {
		s.receivePeek(groupID, from, data)
	})
}

// receivePeek handles one announcement on a guild's peek topic. The same
// checks as the voice topic (watchVoice), and more: the channel belongs to this
// guild, is a voice channel, and the guild is an ordinary one.
func (s *Service) receivePeek(groupID []byte, from peer.ID, data []byte) {
	if s.host != nil && from == s.host.PeerID() {
		return
	}
	var a voicePeekAnnounce
	if json.Unmarshal(data, &a) != nil || a.ChannelID == "" || (a.Action != "peek" && a.Action != "unpeek") {
		return
	}
	fpr := s.presence(from).Fingerprint
	if s.IsBlocked(fpr) || !s.callMember(a.ChannelID, fpr) {
		return
	}
	if gid, err := s.groupForChannel(a.ChannelID); err != nil || !bytes.Equal(gid, groupID) {
		return // a channel of another guild, named on this one's topic
	}
	if !s.peekableRoom(a.ChannelID) {
		return
	}
	if a.Action == "peek" && !s.peekRoomsAllow(from, a.ChannelID, time.Now()) {
		return
	}
	ready := s.noteVoiceRoom(from, a.ChannelID, a.Action)
	if a.Action == "peek" && !s.isPeeker(from, a.ChannelID) {
		return // over a bound: not recorded, so not shown either
	}
	s.emitVoicePresence(from.String(), fpr, a.ChannelID, a.Action, "", "")
	for _, d := range ready {
		s.emitPeekSignal(from.String(), a.ChannelID, d)
	}
}

// peekRoomsAllow notes that from announced a peek at channelID and reports
// whether it is within voicePeekRoomsPerSender distinct rooms lately.
func (s *Service) peekRoomsAllow(from peer.ID, channelID string, now time.Time) bool {
	s.voiceMu.Lock()
	defer s.voiceMu.Unlock()
	if s.peekRoomsHeard == nil {
		s.peekRoomsHeard = map[peer.ID]map[string]time.Time{}
	}
	rooms := s.peekRoomsHeard[from]
	if rooms == nil {
		if len(s.peekRoomsHeard) >= 1024 {
			clear(s.peekRoomsHeard)
		}
		rooms = map[string]time.Time{}
		s.peekRoomsHeard[from] = rooms
	}
	for ch, at := range rooms {
		if now.Sub(at) > voicePeekRoomsWindow {
			delete(rooms, ch)
		}
	}
	if _, known := rooms[channelID]; !known && len(rooms) >= voicePeekRoomsPerSender {
		return false
	}
	rooms[channelID] = now
	return true
}

// notePeekerLocked records a heard peek within the bounds. Caller holds
// voiceMu.
func (s *Service) notePeekerLocked(from peer.ID, channelID string) bool {
	now := time.Now()
	if s.voicePeekers == nil {
		s.voicePeekers = map[string]map[peer.ID]time.Time{}
	}
	room := s.voicePeekers[channelID]
	if room == nil {
		if len(s.voicePeekers) >= voicePeekRooms {
			for ch, r := range s.voicePeekers {
				for p, at := range r {
					if now.Sub(at) > voicePeekTTL {
						delete(r, p)
					}
				}
				if len(r) == 0 {
					delete(s.voicePeekers, ch)
				}
			}
			if len(s.voicePeekers) >= voicePeekRooms {
				return false
			}
		}
		room = map[peer.ID]time.Time{}
		s.voicePeekers[channelID] = room
	}
	if _, known := room[from]; !known && len(room) >= voicePeekersPerRoom {
		for p, at := range room {
			if now.Sub(at) > voicePeekTTL {
				delete(room, p)
			}
		}
		if len(room) >= voicePeekersPerRoom {
			return false
		}
	}
	room[from] = now
	return true
}

// forgetPeekerLocked drops a watcher from a room. Caller holds voiceMu.
func (s *Service) forgetPeekerLocked(from peer.ID, channelID string) {
	if room := s.voicePeekers[channelID]; room != nil {
		delete(room, from)
		if len(room) == 0 {
			delete(s.voicePeekers, channelID)
		}
	}
}

// isPeeker reports whether from is recorded, and fresh, as peeking at a room.
func (s *Service) isPeeker(from peer.ID, channelID string) bool {
	s.voiceMu.Lock()
	defer s.voiceMu.Unlock()
	at, ok := s.voicePeekers[channelID][from]
	return ok && time.Since(at) <= voicePeekTTL
}

// noteVoiceLive keeps what a node in a room said it shares for peeks and whom
// it serves, sanitised, for the bridge to hand the page with the join.
func (s *Service) noteVoiceLive(from peer.ID, channelID, live string, eyes []string) {
	st := voicePeekState{live: sanitizeLive(live), eyes: sanitizeEyes(eyes)}
	s.voiceMu.Lock()
	defer s.voiceMu.Unlock()
	if st.live == "" && len(st.eyes) == 0 {
		delete(s.voiceLive[channelID], from)
		if len(s.voiceLive[channelID]) == 0 {
			delete(s.voiceLive, channelID)
		}
		return
	}
	if s.voiceLive == nil {
		s.voiceLive = map[string]map[peer.ID]voicePeekState{}
	}
	room := s.voiceLive[channelID]
	if room == nil {
		if len(s.voiceLive) >= voicePeekRooms {
			return
		}
		room = map[peer.ID]voicePeekState{}
		s.voiceLive[channelID] = room
	}
	if _, known := room[from]; !known && len(room) >= callRoomPlausible {
		return
	}
	room[from] = st
}

// VoicePeekInfo is what the last join heard from a node in a room said it
// shares for peeks ("s", "c", "sc" or "") and whom it serves.
func (s *Service) VoicePeekInfo(from, channelID string) (live string, eyes []string) {
	s.voiceMu.Lock()
	defer s.voiceMu.Unlock()
	for p, st := range s.voiceLive[channelID] {
		if p.String() == from {
			return st.live, append([]string(nil), st.eyes...)
		}
	}
	return "", nil
}

// PeekVoice starts, or renews, this node's peek at a room: it announces "peek"
// on the guild's peek topic until the page stops renewing it (voicePeekRenew)
// or UnpeekVoice. A node peeks at one room at a time; peeking at another ends
// the first. Refused for a room that is not an ordinary guild's voice channel,
// and for a room this node is in.
func (s *Service) PeekVoice(channelID string) error {
	if !s.peekableRoom(channelID) || s.InVoiceRoom(channelID) {
		return ErrNotPeekable
	}
	groupID, err := s.groupForChannel(channelID)
	if err != nil {
		return err
	}
	s.voiceMu.Lock()
	if p := s.voicePeeks[channelID]; p != nil {
		p.renewed = time.Now()
		s.voiceMu.Unlock()
		return nil
	}
	var others []string
	for ch := range s.voicePeeks {
		others = append(others, ch)
	}
	s.voiceMu.Unlock()
	for _, ch := range others {
		s.endPeek(ch)
	}

	ctx, cancel := context.WithCancel(s.ctx)
	s.voiceMu.Lock()
	if s.voicePeeks == nil {
		s.voicePeeks = map[string]*voicePeek{}
	}
	if s.voicePeeks[channelID] != nil { // a racing call got there first
		s.voiceMu.Unlock()
		cancel()
		return nil
	}
	s.voicePeeks[channelID] = &voicePeek{renewed: time.Now(), cancel: cancel}
	s.voiceMu.Unlock()

	topic := domain.VoicePeekTopicID(groupID)
	go func() {
		// At once, again at 300 ms and 1 s, then every beat.
		waits := []time.Duration{0, 300 * time.Millisecond, 700 * time.Millisecond}
		for i := 0; ; i++ {
			wait := voicePeekBeat
			if i < len(waits) {
				wait = waits[i]
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			s.voiceMu.Lock()
			p := s.voicePeeks[channelID]
			lapsed := p != nil && time.Since(p.renewed) > voicePeekRenew
			s.voiceMu.Unlock()
			if p == nil {
				return
			}
			if lapsed {
				s.endPeek(channelID)
				return
			}
			s.publishPeek(topic, channelID, "peek")
		}
	}()
	return nil
}

// UnpeekVoice ends this node's peek at a room, saying so on the topic.
func (s *Service) UnpeekVoice(channelID string) error {
	s.endPeek(channelID)
	return nil
}

// endPeek stops this node's peek at a room, if there is one, and publishes
// "unpeek".
func (s *Service) endPeek(channelID string) {
	s.voiceMu.Lock()
	p := s.voicePeeks[channelID]
	delete(s.voicePeeks, channelID)
	s.voiceMu.Unlock()
	if p == nil {
		return
	}
	p.cancel()
	if groupID, err := s.groupForChannel(channelID); err == nil {
		s.publishPeek(domain.VoicePeekTopicID(groupID), channelID, "unpeek")
	}
}

// PeekingAt reports whether this node is peeking at a room.
func (s *Service) PeekingAt(channelID string) bool {
	s.voiceMu.Lock()
	defer s.voiceMu.Unlock()
	_, ok := s.voicePeeks[channelID]
	return ok
}

func (s *Service) publishPeek(topic, channelID, action string) {
	payload, _ := json.Marshal(voicePeekAnnounce{ChannelID: channelID, Action: action})
	_ = s.ps.Publish(s.ctx, topic, payload)
}

// SetVoicePeekState records what this node's page shares for peeks in a room
// it is in, and whom it is serving, for the join heartbeat to carry. A change
// is announced at once, as SetVoiceLinks does: the eye has to reach the room
// no later than the first frame. A room this node is not in is ignored.
func (s *Service) SetVoicePeekState(channelID, live string, eyes []string) {
	if !s.peekableRoom(channelID) {
		live, eyes = "", nil
	}
	st := voicePeekState{live: sanitizeLive(live), eyes: sanitizeEyes(eyes)}
	s.voiceMu.Lock()
	_, in := s.voiceRooms[channelID]
	old, known := s.voicePeekState[channelID]
	if in {
		if s.voicePeekState == nil {
			s.voicePeekState = map[string]voicePeekState{}
		}
		s.voicePeekState[channelID] = st
	}
	s.voiceMu.Unlock()
	if !in || (known && old.live == st.live && sameStrings(old.eyes, st.eyes)) || (!known && st.live == "" && len(st.eyes) == 0) {
		return
	}
	if groupID, err := s.groupForChannel(channelID); err == nil && s.InVoiceRoom(channelID) {
		s.announceVoice(domain.VoiceTopicID(groupID, channelID), channelID, "join")
	}
}

// mentionsPeek reports whether a blob has a top-level key that is any
// spelling of "peek", or is not an object this can read at all.
func mentionsPeek(data []byte) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(data, &m) != nil {
		return true
	}
	for k := range m {
		if strings.EqualFold(k, "peek") {
			return true
		}
	}
	return false
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
