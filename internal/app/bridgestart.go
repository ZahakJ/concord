package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
)

// Making a guild's mirror live (docs/DISCORD-BRIDGE.md 4.4 and 13, S5): the
// cursors read from the guild's archive, pausing and resuming, and what a
// member's client is shown of the bridge's status.

// ArchiveCursor is where the guild's archive ends in one Discord channel.
type ArchiveCursor struct {
	Remote  string `json:"remote"`            // the Discord channel id
	Name    string `json:"name"`              // its name in the archive
	Channel string `json:"channel,omitempty"` // the channel here the import put it above
	// Last is the highest Discord message id on the channel's newest page:
	// the mirror starts with the message after it. Empty when that page
	// holds no message ids (an import that recorded none), and then NoIDs
	// is set: the cursor has to come from the export (MIGRATION-DISCORD
	// 2.11), since no date would do without a gap or an overlap.
	Last  string `json:"last,omitempty"`
	NoIDs bool   `json:"noIds,omitempty"`
}

// ErrNoArchive is ArchiveCursors' answer for a guild with no archive.
var ErrNoArchive = errors.New("app: this guild has no archive")

// ArchiveCursors reads the newest page of each archived channel and returns
// the last message id in each (4.4). The owner's device does this, not the
// bridge: it is the one holding the archive and the export to check it by.
// Channels whose source ids are not Discord's are left out; nothing could
// continue them.
func (s *Service) ArchiveCursors(guildID string) ([]ArchiveCursor, error) {
	if !s.IsGuildOwner(guildID, s.id.Fingerprint()) {
		return nil, fmt.Errorf("app: only the guild's owner sets where the mirror starts")
	}
	m, _, ok := s.guildChronicle(guildID)
	if !ok {
		return nil, ErrNoArchive
	}
	newest := map[string]chronicleChunkRef{}
	for _, c := range m.Chunks {
		if cur, ok := newest[c.Channel]; !ok || c.LastNano > cur.LastNano {
			newest[c.Channel] = c
		}
	}
	out := make([]ArchiveCursor, 0, len(m.Channels))
	for _, ch := range m.Channels {
		if !snowflakeRe.MatchString(ch.ID) {
			continue
		}
		ac := ArchiveCursor{Remote: ch.ID, Name: ch.Name, Channel: ch.Mapped}
		ref, ok := newest[ch.ID]
		if !ok {
			// Imports leave out channels without messages, so this is an
			// archive from somewhere else; nothing to continue from.
			ac.NoIDs = true
			out = append(out, ac)
			continue
		}
		// The owner's own pages are pinned on his device; a page fetched
		// from a peer is fine too, metered or not, since it is one.
		ct, err := s.chronicleChunk(guildID, ref.ID, true)
		if err != nil {
			return nil, fmt.Errorf("app: reading the archive's last page of #%s: %w", ch.Name, err)
		}
		msgs, err := openChronicleChunk(ct, ref.Keys)
		if err != nil {
			return nil, fmt.Errorf("app: opening the archive's last page of #%s: %w", ch.Name, err)
		}
		for _, msg := range msgs {
			if snowflakeRe.MatchString(msg.ID) && snowflakeLess(ac.Last, msg.ID) {
				ac.Last = msg.ID
			}
		}
		ac.NoIDs = ac.Last == ""
		out = append(out, ac)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// snowflakeLess orders two decimal ids without leading zeros; "" is first.
func snowflakeLess(a, b string) bool {
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}

// SetBridgeState pauses or resumes the mirror: a new edition of the policy
// in force with only its state changed. Pausing asks nothing and is undone
// at once (9.6); on resume the bridge catches up from its cursors, so
// nothing said on Discord meanwhile is lost.
func (s *Service) SetBridgeState(guildID, net, state string) (BridgePolicy, error) {
	if state != "on" && state != "paused" {
		return BridgePolicy{}, fmt.Errorf("app: a mirror is paused or on")
	}
	cur := s.bridgePolicy(guildID, net)
	if cur == nil {
		return BridgePolicy{}, fmt.Errorf("app: this guild has no bridge")
	}
	if cur.State == "off" {
		return BridgePolicy{}, fmt.Errorf("app: the mirror was stopped; connect it again instead")
	}
	return s.SetBridgePolicy(guildID, BridgePolicyInput{
		Bridge: identity.FingerprintOf(cur.Bridge), Net: cur.Net, Space: cur.Space, SpaceName: cur.SpaceName,
		State: state, Rooms: cur.Rooms, Skip: cur.Skip, Auto: cur.Auto,
	})
}

// SetBridgeAuto sets what happens to a channel made on Discord: "public"
// adds every one that is not private there by itself, "ask" waits for the
// owner, "never" offers none. Owner only.
func (s *Service) SetBridgeAuto(guildID, net, auto string) (BridgePolicy, error) {
	cur := s.bridgePolicy(guildID, net)
	if cur == nil {
		return BridgePolicy{}, fmt.Errorf("app: this guild has no bridge")
	}
	return s.SetBridgePolicy(guildID, BridgePolicyInput{
		Bridge: identity.FingerprintOf(cur.Bridge), Net: cur.Net, Space: cur.Space, SpaceName: cur.SpaceName,
		State: cur.State, Rooms: cur.Rooms, Skip: cur.Skip, Auto: auto,
	})
}

// BridgeStatusView is what a member's client is shown of the bridge's
// newest status: enough for the chip (9.4) and the status page (9.3).
type BridgeStatusView struct {
	At    int64                       `json:"at"`
	State string                      `json:"state"`
	Queue int                         `json:"queue,omitempty"`
	Last  int64                       `json:"last,omitempty"`
	Rooms map[string]BridgeRoomStatus `json:"rooms,omitempty"`
	Need  []string                    `json:"need,omitempty"`
	New   []BridgeNewRoom             `json:"new,omitempty"`
}

// BridgeStatusViewFor returns the newest status the bridge in force stands
// behind, or nil.
func (s *Service) BridgeStatusViewFor(guildID string) *BridgeStatusView {
	st, ok := s.BridgeStatusFor(guildID)
	if !ok {
		return nil
	}
	return &BridgeStatusView{At: st.At, State: st.State, Queue: st.Queue, Last: st.Last, Rooms: st.Rooms, Need: st.Need, New: st.New}
}

// bridgeChannelID is the channel here that stands for a remote channel the
// owner's device added after the mirror started: derived, so two of his
// devices adding it at once make the same channel.
func bridgeChannelID(guildID, net, remote string) string {
	h := sha256.Sum256([]byte("concord-bridge-room/v1\x00" + guildID + "\x00" + net + "\x00" + remote))
	return hex.EncodeToString(h[:16])
}

// bridgeAdoptMu keeps one device's additions in order: each is a new
// edition of the policy built on the one before.
var bridgeAdoptMu sync.Mutex

// AdoptBridgeRoom answers for a channel the bridge reported as new on
// Discord (BridgeStatus.New). With mirror, it makes the channel here and
// adds the room, starting from the channel's own id, which is older than
// any message in it, so everything said there arrives. Without, the channel
// is declined and not offered again. Owner only.
func (s *Service) AdoptBridgeRoom(guildID, net, remote string, mirror bool) (BridgePolicy, error) {
	bridgeAdoptMu.Lock()
	defer bridgeAdoptMu.Unlock()
	if !s.IsGuildOwner(guildID, s.id.Fingerprint()) {
		return BridgePolicy{}, fmt.Errorf("app: only the guild's owner adds a channel to the mirror")
	}
	cur := s.bridgePolicy(guildID, net)
	if cur == nil || cur.State == "off" {
		return BridgePolicy{}, fmt.Errorf("app: this guild has no mirror running")
	}
	if slices.Contains(cur.Skip, remote) || slices.ContainsFunc(cur.Rooms, func(r BridgeRoom) bool { return r.Remote == remote }) {
		return *cur, nil
	}
	st, ok := s.BridgeStatusFor(guildID)
	var nr *BridgeNewRoom
	if ok {
		for i := range st.New {
			if st.New[i].Remote == remote {
				nr = &st.New[i]
			}
		}
	}
	if nr == nil {
		return BridgePolicy{}, fmt.Errorf("app: the bridge has not reported that channel")
	}
	in := BridgePolicyInput{
		Bridge: identity.FingerprintOf(cur.Bridge), Net: cur.Net, Space: cur.Space, SpaceName: cur.SpaceName,
		State: cur.State, Rooms: slices.Clone(cur.Rooms), Skip: slices.Clone(cur.Skip), Auto: cur.Auto,
	}
	if !mirror {
		in.Skip = append(in.Skip, remote)
		return s.SetBridgePolicy(guildID, in)
	}
	id := bridgeChannelID(guildID, net, remote)
	if !s.guildHasChannel(guildID, id) {
		if _, err := s.createChannelWithID(guildID, id, nr.Name, nr.Kind, ""); err != nil {
			return BridgePolicy{}, err
		}
	}
	in.Rooms = append(in.Rooms, BridgeRoom{Channel: id, Remote: remote, Mode: "mirror", Since: time.Now().Unix(), From: remote})
	return s.SetBridgePolicy(guildID, in)
}

func (s *Service) guildHasChannel(guildID, channelID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, ok := s.guilds[guildID]
	return ok && slices.ContainsFunc(g.Channels, func(c domain.Channel) bool { return c.ID == channelID })
}

// autoAdoptBridgeRooms runs on the owner's devices when a status arrives:
// with the policy's Auto "public", every channel made on Discord that is
// not private there is added by itself. Private ones, and every one under
// "ask", wait on the Discord page for the owner's word.
func (s *Service) autoAdoptBridgeRooms(guildID string) {
	if !s.IsGuildOwner(guildID, s.id.Fingerprint()) {
		return
	}
	cur := s.bridgePolicy(guildID, "discord")
	if cur == nil || cur.Auto != "public" || cur.State == "off" {
		return
	}
	st, ok := s.BridgeStatusFor(guildID)
	if !ok {
		return
	}
	for _, nr := range st.New {
		if nr.Private {
			continue
		}
		if _, err := s.AdoptBridgeRoom(guildID, "discord", nr.Remote, true); err != nil {
			refusedBridge.noteBecause(1, "new Discord channels", guildID, err.Error())
			return
		}
	}
}

// discordEpochMS is the first millisecond of 2015, where Discord's ids count.
const discordEpochMS = 1420070400000

// discordIDAt is the last Discord id before unix second t: what
// discordnet.CursorAt gives the bridge for the same moment.
func discordIDAt(t int64) string {
	ms := t*1000 - discordEpochMS
	if ms <= 0 {
		return "0"
	}
	return strconv.FormatUint(uint64(ms)<<22-1, 10)
}

// mirrorCuts is where the guild's Discord mirror took over in each channel
// it carries, by Discord channel id: the archive's last id the owner signed
// into the room (From), or, for a room named without an archive, the last
// id before the moment it was named, which is where the bridge started
// (mirror.Runner.syncPolicy). An import takes only messages at or before
// the cut; the mirror has every one after. The two meet without a gap and
// without a message twice, whichever ran first and however often the
// owner imports again. A room that ended stays cut: its later messages
// are mirrored rows in the channel already.
func (s *Service) mirrorCuts(guildID string) map[string]string {
	p := s.bridgePolicy(guildID, "discord")
	if p == nil {
		return nil
	}
	cuts := map[string]string{}
	for _, r := range p.Rooms {
		switch {
		case r.From != "":
			cuts[r.Remote] = r.From
		case r.Since > 0:
			cuts[r.Remote] = discordIDAt(r.Since)
		}
	}
	return cuts
}

// mirrorOwns: a message is the mirror's when its id is after the cut, or,
// with no id, when it was written after the cut's moment.
func mirrorOwns(cut, id string, nano int64) bool {
	if snowflakeRe.MatchString(id) {
		return snowflakeLess(cut, id)
	}
	c, err := strconv.ParseUint(cut, 10, 64)
	if err != nil {
		return false
	}
	return nano/1e6 > int64(c>>22)+discordEpochMS
}
