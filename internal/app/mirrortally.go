package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/domain"
)

// A mirrored message's state on the remote (docs/DISCORD-BRIDGE.md 3.4):
// the count of each reaction, and whether it is pinned. The bridge sends it
// as a "tally" action on its own message, a state update in the family of
// an edit: every receiver keeps the newest and draws it beside the
// reactions of members here. Who reacted on the remote is not carried.
//
// A tally is honoured only from the bridge in force, only on a message that
// bridge sent, in a room it mirrors. The pin rides the tally rather than
// the "pin" action: that action toggles and asks for Manage messages, and a
// mirrored message's pin is the remote's to set, on the one message the
// bridge already answers for.

// MirrorTally is what one tally carries.
type MirrorTally struct {
	Counts map[string]int `json:"counts,omitempty"`
	Pin    bool           `json:"pin,omitempty"`
}

// maxBridgePins bounds the messages a bridge has pinned in one room, at
// every receiver: Discord's own bound on a channel's pins.
var maxBridgePins = 250

// tallyAhead is how far past this device's clock a tally may be dated: a
// tally from the future would be the last word (review 34, H2).
const tallyAhead = 5 * time.Minute

const (
	maxTallyEmoji = 20
	maxTallyCount = 9999
	maxTallyLabel = 64
	maxTallyBytes = 2048
)

var errTallyBad = errors.New("app: tally failed validation")

// tallyLabel reports whether s may name an emoji in a tally: a custom one
// as ":name:" in the guild pack's spelling, or a standard emoji, which
// holds no letter, space or control character.
func tallyLabel(s string) bool {
	if s == "" || len(s) > maxTallyLabel || !utf8.ValidString(s) {
		return false
	}
	if strings.HasPrefix(s, ":") {
		name, ok := strings.CutSuffix(s[1:], ":")
		return ok && name != "" && chronimport.SanitizeEmojiName(name) == name
	}
	// No format character either (review 34, H3): a right-to-left
	// override reverses what is drawn beside the pill, a zero-width one
	// hides. The zero-width joiner is the one an emoji sequence is made
	// with, and is taken only between two characters. Nor digits alone,
	// which would read as a count.
	digits := true
	rs := []rune(s)
	for i, r := range rs {
		if r == ':' || r < 0x20 || unicode.IsLetter(r) || unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
		if unicode.Is(unicode.Cf, r) && (r != 0x200d || i == 0 || i == len(rs)-1) {
			return false
		}
		if r < '0' || r > '9' {
			digits = false
		}
	}
	return !digits
}

// cleanTally checks a tally and holds its counts to the caps: at most 20
// emoji, each counted 1 to 9,999.
func cleanTally(t MirrorTally) (MirrorTally, error) {
	if len(t.Counts) > maxTallyEmoji {
		return MirrorTally{}, errTallyBad
	}
	out := MirrorTally{Pin: t.Pin}
	for k, n := range t.Counts {
		if !tallyLabel(k) || n <= 0 {
			return MirrorTally{}, errTallyBad
		}
		if out.Counts == nil {
			out.Counts = make(map[string]int, len(t.Counts))
		}
		out.Counts[k] = min(n, maxTallyCount)
	}
	return out, nil
}

// TallyCounts is what a tally can carry of a remote message's counts: the
// emoji a tally may name, each counted 1 to 9,999, the 20 most counted.
// The bridge sends it; a receiver refuses anything else.
func TallyCounts(c map[string]int) map[string]int {
	type kv struct {
		k string
		n int
	}
	var all []kv
	for k, n := range c {
		if tallyLabel(k) && n > 0 {
			all = append(all, kv{k, min(n, maxTallyCount)})
		}
	}
	if len(all) == 0 {
		return nil
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].n != all[j].n {
			return all[i].n > all[j].n
		}
		return all[i].k < all[j].k
	})
	out := make(map[string]int, min(len(all), maxTallyEmoji))
	for _, e := range all[:min(len(all), maxTallyEmoji)] {
		out[e.k] = e.n
	}
	return out
}

// decodeTally reads a tally's body.
func decodeTally(content string) (MirrorTally, error) {
	if len(content) > maxTallyBytes {
		return MirrorTally{}, errTallyBad
	}
	var t MirrorTally
	if err := json.Unmarshal([]byte(content), &t); err != nil {
		return MirrorTally{}, errTallyBad
	}
	return cleanTally(t)
}

// tallyBridge reports whether sender is the bridge in force for a room
// that holds channelID in guildID.
func (s *Service) tallyBridge(guildID, channelID string, sender []byte) bool {
	if guildID == "" || s.bridgeExpelled(guildID, sender) {
		return false
	}
	for net := range bridgeNets {
		p := s.bridgePolicy(guildID, net)
		if p == nil || p.State == "off" || !bytes.Equal(p.Bridge, sender) {
			continue
		}
		if r := roomOf(p, channelID); r != nil && r.Mode != "ended" {
			return true
		}
	}
	return false
}

// tallyHonoured is tallyBridge for a tally received, sent at sent: one the
// bridge sent before the mirror or its room ended is still kept, so a member
// whose device first syncs the channel after the end (14.1) draws the same
// counts and pins as one who was there.
func (s *Service) tallyHonoured(guildID, channelID string, sender []byte, sent time.Time) bool {
	if s.tallyBridge(guildID, channelID, sender) {
		return true
	}
	if guildID == "" || s.bridgeExpelled(guildID, sender) {
		return false
	}
	t := sent.UnixMilli()
	for net := range bridgeNets {
		p := s.bridgePolicy(guildID, net)
		if p == nil {
			continue
		}
		// The bridge in force, or a former one for what it sent before it
		// was replaced, as origins are honoured (originInForce).
		ok, until := bridgeKey(p, sender)
		if !ok || (until > 0 && !atOrBefore(t, until)) {
			continue
		}
		r := roomOf(p, channelID)
		if r == nil || (r.Mode == "ended" && !atOrBefore(t, r.Until)) || (p.State == "off" && !atOrBefore(t, p.OffAt)) {
			continue
		}
		return true
	}
	return false
}

// SendMirrorTally sends a mirrored message's state. sendID makes it safe to
// repeat.
func (s *Service) SendMirrorTally(channelID, targetID string, t MirrorTally, sendID string) error {
	guildID, ok := s.channelGuild(channelID)
	if !ok {
		return errors.New("app: unknown channel")
	}
	if !s.tallyBridge(guildID, channelID, s.PublicKey()) {
		return errors.New("app: this account is not the bridge of that channel")
	}
	m, held, err := s.store.MessageByID(targetID)
	if err != nil {
		return err
	}
	if !held || m.ChannelID != channelID || m.Deleted {
		return ErrTargetNotHeld
	}
	if !bytes.Equal(m.Sender, s.PublicKey()) {
		return errors.New("app: a tally is only for the bridge's own message")
	}
	t, err = cleanTally(t)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(t)
	return s.sendActionOnce(channelID, string(body), "tally", targetID, "", sendID)
}

// applyTally keeps a tally when it is the bridge's, on its own message, and
// newer than the one held. Checked on every receiver.
func (s *Service) applyTally(m domain.Message) error {
	if m.ReplyTo == "" {
		return nil
	}
	guildID, _ := s.channelGuild(m.ChannelID)
	if !s.tallyHonoured(guildID, m.ChannelID, m.Sender, m.Sent) {
		return nil
	}
	target, held, err := s.store.MessageByID(m.ReplyTo)
	if err != nil || !held || target.ChannelID != m.ChannelID || target.Deleted || !bytes.Equal(target.Sender, m.Sender) {
		return err
	}
	if m.Sent.After(time.Now().Add(tallyAhead)) {
		return nil
	}
	t, err := decodeTally(m.Content)
	if err != nil {
		return nil
	}
	// A bridge pins at most maxBridgePins of its messages in a room; past
	// it the counts are kept and the pin is not.
	if t.Pin && !target.Pinned {
		if n, err := s.store.PinnedBySender(target.ChannelID, target.Sender); err != nil {
			return err
		} else if n >= maxBridgePins {
			t.Pin = false
		}
	}
	raw, _ := json.Marshal(t.Counts)
	kept, err := s.store.SetMessageTally(target.ID, m.Sent.UnixNano(), raw)
	if err != nil || !kept {
		return err
	}
	if _, err := s.store.SetPinnedLive(target.ID, t.Pin); err != nil {
		return err
	}
	if fresh, ok, err := s.store.MessageByID(target.ID); err == nil && ok {
		s.emitMessage(fresh)
	}
	return nil
}

// mirrorTallies are the held counts of the rows in views.
func (s *Service) mirrorTallies(views map[string]*MirrorView) {
	ids := make([]string, 0, len(views))
	for id, v := range views {
		if v != nil && !v.Unattributed {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	got, err := s.store.MessageTallies(ids)
	if err != nil {
		return
	}
	for id, raw := range got {
		var c map[string]int
		if json.Unmarshal(raw, &c) == nil && len(c) > 0 {
			views[id].Tally = c
		}
	}
}
