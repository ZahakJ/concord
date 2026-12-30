package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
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

// ErrMirrorOnly is the send side's answer in a room mirrored from Discord
// (mirrorOnlyRefuses).
var ErrMirrorOnly = errors.New("app: this channel is mirrored from Discord; only the bridge and the owner post here")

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

// EndBridge ends the mirror for good (DISCORD-BRIDGE 14.1): the "off"
// edition of the policy in force. Every origin dated at or before it stays
// honoured, so nothing already copied changes; the bridge that reads it
// erases its token and stops (internal/mirror/bridgecmd). Owner only. It is
// not undone here: connecting again is the wizard from the start.
func (s *Service) EndBridge(guildID, net string) (BridgePolicy, error) {
	if !s.IsGuildOwner(guildID, s.id.Fingerprint()) {
		return BridgePolicy{}, fmt.Errorf("app: only the guild's owner ends the mirror")
	}
	cur := s.bridgePolicy(guildID, net)
	if cur == nil {
		return BridgePolicy{}, fmt.Errorf("app: this guild has no bridge")
	}
	if cur.State == "off" {
		return *cur, nil
	}
	// A room whose channel was deleted here ends now with the rest, rather
	// than refuse the end: a mirrored room must name a channel there is.
	now := time.Now().Unix()
	rooms := slices.Clone(cur.Rooms)
	for i, r := range rooms {
		if (r.Mode == "mirror" || r.Mode == "twoway") && !s.guildHasChannel(guildID, r.Channel) {
			rooms[i].Mode, rooms[i].Until = "ended", max(now, r.Since, 1)
		}
	}
	return s.SetBridgePolicy(guildID, BridgePolicyInput{
		Bridge: identity.FingerprintOf(cur.Bridge), Net: cur.Net, Space: cur.Space, SpaceName: cur.SpaceName,
		State: "off", Rooms: rooms, Skip: cur.Skip, Auto: cur.Auto,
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

// maxRecheckDays bounds how far back "Re-check this channel" reaches.
const maxRecheckDays = 365

// RecheckBridgeRoom asks the bridge to read a mirrored channel again over
// its last days (4.5, "Re-check this channel"): what was deleted, edited,
// pinned or reacted to on Discord while nobody was listening is set right.
// Owner only; a new edition of the policy.
func (s *Service) RecheckBridgeRoom(guildID, net, channelID string, days int) (BridgePolicy, error) {
	if !s.IsGuildOwner(guildID, s.id.Fingerprint()) {
		return BridgePolicy{}, fmt.Errorf("app: only the guild's owner re-checks a channel")
	}
	if days < 1 || days > maxRecheckDays {
		return BridgePolicy{}, fmt.Errorf("app: a re-check reaches back 1 to %d days", maxRecheckDays)
	}
	cur := s.bridgePolicy(guildID, net)
	if cur == nil || cur.State == "off" {
		return BridgePolicy{}, fmt.Errorf("app: this guild has no mirror running")
	}
	rooms := slices.Clone(cur.Rooms)
	i := slices.IndexFunc(rooms, func(r BridgeRoom) bool { return r.Channel == channelID })
	if i < 0 || rooms[i].Mode == "ended" {
		return BridgePolicy{}, fmt.Errorf("app: that channel is not mirrored")
	}
	now := time.Now().Unix()
	if cur.Rooms[i].RecheckAt >= now {
		now = cur.Rooms[i].RecheckAt + 1
	}
	rooms[i].Recheck, rooms[i].RecheckAt = max(now-int64(days)*86400, 1), now
	return s.SetBridgePolicy(guildID, BridgePolicyInput{
		Bridge: identity.FingerprintOf(cur.Bridge), Net: cur.Net, Space: cur.Space, SpaceName: cur.SpaceName,
		State: cur.State, Rooms: rooms, Skip: cur.Skip, Auto: cur.Auto,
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
// owner's device adds after the mirror started. The same on every one of
// the owner's devices, so two of them adding it at once make one channel;
// and keyed by a secret only his account key can make, so nobody else can
// work it out and take the id first (review 25, G2). An Ed25519 signature
// is deterministic, and the account key is the same on all his devices.
func (s *Service) bridgeChannelID(guildID, net, remote string) string {
	key := sha256.Sum256(s.id.Sign([]byte("concord-bridge-room-key/v1\x00" + guildID)))
	m := hmac.New(sha256.New, key[:])
	m.Write([]byte(net + "\x00" + remote))
	return hex.EncodeToString(m.Sum(nil)[:16])
}

// bridgeAdoptMu keeps one device's additions in order: each is a new
// edition of the policy built on the one before.
var bridgeAdoptMu sync.Mutex

// maxAutoAdoptPerDay bounds what the bridge's word alone adds to the guild
// on one device in a day (review 25, G4). Past it, new channels wait on the
// Discord page for the owner, who may add any number by hand.
const maxAutoAdoptPerDay = 5

// AdoptBridgeRoom answers for a channel the bridge reported as new on
// Discord (BridgeStatus.New). With mirror, it makes the channel here and
// adds the room, starting from the channel's own id, which is older than
// any message in it, so everything said there arrives. Without, the channel
// is declined and not offered again. Owner only.
func (s *Service) AdoptBridgeRoom(guildID, net, remote string, mirror bool) (BridgePolicy, error) {
	bridgeAdoptMu.Lock()
	defer bridgeAdoptMu.Unlock()
	return s.adoptBridgeRooms(guildID, net, []string{remote}, mirror)
}

// adoptBridgeRooms is AdoptBridgeRoom for several channels of one status,
// signed as one edition of the policy. The caller holds bridgeAdoptMu.
func (s *Service) adoptBridgeRooms(guildID, net string, remotes []string, mirror bool) (BridgePolicy, error) {
	if !s.IsGuildOwner(guildID, s.id.Fingerprint()) {
		return BridgePolicy{}, fmt.Errorf("app: only the guild's owner adds a channel to the mirror")
	}
	cur := s.bridgePolicy(guildID, net)
	if cur == nil || cur.State == "off" {
		return BridgePolicy{}, fmt.Errorf("app: this guild has no mirror running")
	}
	st, _ := s.BridgeStatusFor(guildID)
	in := BridgePolicyInput{
		Bridge: identity.FingerprintOf(cur.Bridge), Net: cur.Net, Space: cur.Space, SpaceName: cur.SpaceName,
		State: cur.State, Rooms: slices.Clone(cur.Rooms), Skip: slices.Clone(cur.Skip), Auto: cur.Auto,
	}
	changed := false
	for _, remote := range remotes {
		if slices.Contains(in.Skip, remote) || slices.ContainsFunc(in.Rooms, func(r BridgeRoom) bool { return r.Remote == remote }) {
			continue
		}
		i := slices.IndexFunc(st.New, func(n BridgeNewRoom) bool { return n.Remote == remote })
		if i < 0 {
			return BridgePolicy{}, fmt.Errorf("app: the bridge has not reported that channel")
		}
		if !mirror {
			in.Skip = append(in.Skip, remote)
			changed = true
			continue
		}
		// The channel the import made for it, if any, in any category and
		// of any kind: continued, never made twice (15.7).
		if ch, from, ok := s.importedChannelFor(guildID, st.New[i]); ok &&
			!slices.ContainsFunc(in.Rooms, func(r BridgeRoom) bool { return r.Channel == ch }) {
			in.Rooms = append(in.Rooms, BridgeRoom{Channel: ch, Remote: remote, Mode: "mirror", Since: time.Now().Unix(), From: from})
			changed = true
			continue
		}
		id := s.bridgeChannelID(guildID, net, remote)
		if err := s.bridgeRoomChannel(guildID, id, st.New[i].Name, st.New[i].Kind, st.New[i].Tags); err != nil {
			return BridgePolicy{}, err
		}
		in.Rooms = append(in.Rooms, BridgeRoom{Channel: id, Remote: remote, Mode: "mirror", Since: time.Now().Unix(), From: remote})
		changed = true
	}
	if !changed {
		return *cur, nil
	}
	return s.SetBridgePolicy(guildID, in)
}

// bridgeRoomChannel makes the channel a new Discord channel is mirrored
// into, or accepts the one already under its id when it is what this
// would have made: a top-level text channel whose creation the owner
// signed (another of his devices got there first). A Discord announcement
// channel becomes a text channel here: only the bridge and the owner post
// in a mirror-only room anyway (mirrorOnlyRefuses).
func (s *Service) bridgeRoomChannel(guildID, id, name, kind string, tags []string) error {
	ctype := "text"
	if kind == "forum" {
		ctype = "forum"
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var have *domain.Channel
	if ok {
		for i := range g.Channels {
			if g.Channels[i].ID == id {
				c := g.Channels[i]
				have = &c
			}
		}
	}
	owner := s.effectiveOwnerLocked(guildID)
	made := slices.ContainsFunc(s.govOps[guildID], func(o govOp) bool {
		return o.Type == "channel_create" && o.ChannelID == id && identity.FingerprintOf(o.Signer) == owner
	})
	s.mu.RUnlock()
	if have == nil {
		if _, err := s.createChannelWithID(guildID, id, name, ctype, "", false); err != nil {
			return err
		}
		if ctype == "forum" {
			// The remote forum's tags, so its posts carry theirs.
			if pal := bridgeForumTags(id, tags); len(pal) > 0 {
				if _, err := s.SetForumTags(guildID, id, pal); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if have.Parent != "" || have.ChannelType() != ctype || !made {
		return fmt.Errorf("app: the channel under that id is not one the owner made for the mirror")
	}
	return nil
}

// autoAdoptBridgeRooms runs on the owner's devices when a status arrives:
// with the policy's Auto "public", channels made on Discord that are not
// private there are added by themselves, up to maxAutoAdoptPerDay a day,
// all of one status in one edition. Private ones, the rest of the day's,
// and every one under "ask" wait on the Discord page for the owner.
func (s *Service) autoAdoptBridgeRooms(guildID string) {
	bridgeAdoptMu.Lock()
	defer bridgeAdoptMu.Unlock()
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
	today := time.Now().UTC().Format("2006-01-02")
	room := maxAutoAdoptPerDay - s.autoAdoptUsed(guildID, today)
	var pick []string
	for _, nr := range st.New {
		if len(pick) >= room {
			break
		}
		known := slices.Contains(cur.Skip, nr.Remote) || slices.ContainsFunc(cur.Rooms, func(r BridgeRoom) bool { return r.Remote == nr.Remote })
		if !nr.Private && !known {
			pick = append(pick, nr.Remote)
		}
	}
	if len(pick) == 0 {
		return
	}
	if _, err := s.adoptBridgeRooms(guildID, "discord", pick, true); err != nil {
		refusedBridge.noteBecause(1, "new Discord channels", guildID, err.Error())
		return
	}
	s.noteAutoAdopted(guildID, today, len(pick))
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

// mirrorOnlyRefuses is the rule of a mirror-only room, kept like the
// announcement channel's, on the send side and at every receiver (review
// 25): in a channel the policy in force names as a room of mode "mirror",
// not opened to posting here (Local), a posted row is taken only from the
// bridge in force, from a former bridge for what it dates before it was
// replaced, and from the guild's owner. Whatever their date: the date is
// the sender's to choose, so a member's row dated before the room was named
// would slip into the channel's past. Like an announcement channel and a
// closed post, the rule holds for every row that arrives after the policy
// does; rows a device held before keep their place in its store, and a
// device that syncs the channel later does not take a member's rows from
// before the mirror.
func (s *Service) mirrorOnlyRefuses(guildID, channelID, senderFpr string, sent time.Time) bool {
	p := s.bridgePolicy(guildID, "discord")
	if p == nil || p.State == "off" {
		return false
	}
	// The room's threads too: a thread is the room's conversation, found
	// by the room its id was made under or the one its record names
	// (review 34, H1).
	room := roomOf(p, channelID)
	if room == nil {
		if parent := s.channelParent(guildID, channelID); parent != "" {
			room = roomOf(p, parent)
		}
	}
	if room == nil || room.Mode != "mirror" || room.Local {
		return false
	}
	if senderFpr == identity.FingerprintOf(p.Bridge) || senderFpr == s.effectiveOwner(guildID) {
		return false
	}
	for _, f := range p.Former {
		if senderFpr == identity.FingerprintOf(f.Key) && sent.Unix() <= f.Until {
			return false
		}
	}
	return true
}

func (s *Service) guildHasChannel(guildID, channelID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, ok := s.guilds[guildID]
	return ok && slices.ContainsFunc(g.Channels, func(c domain.Channel) bool { return c.ID == channelID })
}

// autoAdoptUsed is how many channels were added automatically in a guild
// on day, from this device's store, so a restart does not reset the bound.
func (s *Service) autoAdoptUsed(guildID, day string) int {
	v, err := s.store.GetSetting(autoAdoptKey + guildID)
	if err != nil {
		return maxAutoAdoptPerDay // unreadable: add nothing by itself
	}
	d, n, ok := strings.Cut(v, " ")
	if !ok || d != day {
		return 0
	}
	c, err := strconv.Atoi(n)
	if err != nil || c < 0 {
		return maxAutoAdoptPerDay
	}
	return c
}

// noteAutoAdopted counts n more for day.
func (s *Service) noteAutoAdopted(guildID, day string, n int) {
	_ = s.store.SetSetting(autoAdoptKey+guildID, day+" "+strconv.Itoa(s.autoAdoptUsed(guildID, day)+n))
}

// autoAdoptKey prefixes the setting that holds a guild's count.
const autoAdoptKey = "bridge-auto-adopted/"

// ---- continuing what the import made (DISCORD-BRIDGE 15.7) ----

// ArchivedThread is the thread the import made for remote thread under
// parent, if the archive holds its history there, and when the archive's
// last message in it was written. Read from the signed manifest alone.
func (s *Service) ArchivedThread(guildID, parent, remote string) (string, time.Time, bool) {
	m, _, ok := s.guildChronicle(guildID)
	if !ok || !snowflakeRe.MatchString(remote) {
		return "", time.Time{}, false
	}
	for _, c := range m.Channels {
		if c.ID != remote || c.Mapped == "" || !domain.ThreadOf(c.Mapped, parent) {
			continue
		}
		var last int64
		for _, ref := range m.Chunks {
			if ref.Channel == remote && ref.LastNano > last {
				last = ref.LastNano
			}
		}
		if last == 0 {
			return "", time.Time{}, false
		}
		return c.Mapped, time.Unix(0, last), true
	}
	return "", time.Time{}, false
}

// importedChannelFor is the channel an import already made for a remote
// channel, and where the mirror continues it from: the archive's own
// channel for it (any type, any category), or for a forum, the forum its
// imported posts sit under. ok false: the import made none.
func (s *Service) importedChannelFor(guildID string, n BridgeNewRoom) (channel, from string, ok bool) {
	m, _, has := s.guildChronicle(guildID)
	if !has {
		return "", "", false
	}
	exists := func(id string) (domain.Channel, bool) {
		s.mu.RLock()
		defer s.mu.RUnlock()
		if g, ok := s.guilds[guildID]; ok {
			for _, c := range g.Channels {
				if c.ID == id {
					return c, true
				}
			}
		}
		return domain.Channel{}, false
	}
	last := func(remote string) int64 {
		var l int64
		for _, ref := range m.Chunks {
			if ref.Channel == remote && ref.LastNano > l {
				l = ref.LastNano
			}
		}
		return l
	}
	for _, c := range m.Channels {
		if c.ID != n.Remote || c.Mapped == "" {
			continue
		}
		if ch, ok := exists(c.Mapped); ok && ch.ChannelType() != "thread" {
			if l := last(c.ID); l > 0 {
				return c.Mapped, snowflakeAt(l), true
			}
			return c.Mapped, n.Remote, true
		}
	}
	if n.Kind != "forum" {
		return "", "", false
	}
	want := map[string]bool{}
	for _, t := range n.Threads {
		want[t] = true
	}
	for _, c := range m.Channels {
		if !want[c.ID] || c.Mapped == "" {
			continue
		}
		th, ok := exists(c.Mapped)
		if !ok || th.ChannelType() != "thread" || th.Parent == "" {
			continue
		}
		if f, ok := exists(th.Parent); ok && f.ChannelType() == "forum" {
			// Threads begin from their own archive (ArchivedThread); one the
			// archive never held is mirrored from its start.
			return f.ID, n.Remote, true
		}
	}
	return "", "", false
}

// snowflakeAt is a Discord id after every message written by the end of the
// millisecond nano falls in: the mirror continues with the next one.
func snowflakeAt(nano int64) string {
	const discordEpoch = 1420070400000
	ms := nano/int64(time.Millisecond) - discordEpoch
	if ms < 0 {
		ms = 0
	}
	return strconv.FormatUint(uint64(ms)<<22|0x3fffff, 10)
}

// RehomeRoom is one room the mirror made a channel for although the import
// had made one (15.7): Dup is the mirror's, Imported the import's.
type RehomeRoom struct {
	Remote   string `json:"remote"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Dup      string `json:"dup"`
	Imported string `json:"imported"`
	From     string `json:"from"`
	// Posts: threads under the duplicate, whose replies since the archive
	// the bridge mirrors again into the imported threads.
	Posts int `json:"posts"`
	// ByName: the archive holds nothing for this channel (it was empty at
	// export), so the import's channel was found by its name and kind
	// alone, the only one of them. The owner's review is what stands
	// behind it.
	ByName bool `json:"byName,omitempty"`
}

// MirrorRehome finds the rooms the mirror made a second channel for, and with
// apply, signs the policy edition that points each at the channel the import
// made. Nothing is deleted: the duplicates stay, their rows no longer
// attributed, until the owner retires them. The bridge, seeing a room move,
// starts it again from the archive's end in the new channel.
func (s *Service) MirrorRehome(guildID string, apply bool) ([]RehomeRoom, error) {
	if !s.IsGuildOwner(guildID, s.id.Fingerprint()) {
		return nil, fmt.Errorf("app: only the guild's owner moves a mirrored room")
	}
	cur := s.bridgePolicy(guildID, "discord")
	if cur == nil {
		return nil, fmt.Errorf("app: this guild has no mirror")
	}
	s.mu.RLock()
	byID := map[string]domain.Channel{}
	threadsOf := map[string][]string{}
	if g, ok := s.guilds[guildID]; ok {
		for _, c := range g.Channels {
			byID[c.ID] = c
			if c.Parent != "" {
				threadsOf[c.Parent] = append(threadsOf[c.Parent], c.ID)
			}
		}
	}
	s.mu.RUnlock()
	var out []RehomeRoom
	rooms := slices.Clone(cur.Rooms)
	for i, r := range rooms {
		if r.Mode == "ended" || r.Channel != s.bridgeChannelID(guildID, cur.Net, r.Remote) {
			continue // a room the owner named, or the import's own
		}
		dup, ok := byID[r.Channel]
		if !ok {
			continue
		}
		nr := BridgeNewRoom{Remote: r.Remote, Name: dup.Name, Kind: dup.ChannelType()}
		if nr.Kind == "forum" {
			nr.Threads = s.remoteThreadsOf(threadsOf[r.Channel], MaxBridgeNewThreads)
		}
		imp, from, ok := s.importedChannelFor(guildID, nr)
		byName := false
		if !ok {
			imp, from, ok, byName = s.onlyNamed(byID, dup, rooms, r.Remote)
		}
		if !ok || imp == r.Channel || slices.ContainsFunc(rooms, func(o BridgeRoom) bool { return o.Channel == imp }) {
			continue
		}
		out = append(out, RehomeRoom{Remote: r.Remote, Kind: nr.Kind, Name: dup.Name, Dup: r.Channel, Imported: imp, From: from,
			Posts: len(threadsOf[r.Channel]), ByName: byName})
		rooms[i].Channel, rooms[i].From = imp, from
	}
	if !apply || len(out) == 0 {
		return out, nil
	}
	in := BridgePolicyInput{
		Bridge: identity.FingerprintOf(cur.Bridge), Net: cur.Net, Space: cur.Space, SpaceName: cur.SpaceName,
		State: cur.State, Rooms: rooms, Skip: slices.Clone(cur.Skip), Auto: cur.Auto,
	}
	if _, err := s.SetBridgePolicy(guildID, in); err != nil {
		return nil, err
	}
	return out, nil
}

// remoteThreadsOf is the remote ids of up to n mirrored threads: a forum
// post's opening message has the post's own id on Discord.
func (s *Service) remoteThreadsOf(threads []string, n int) []string {
	var out []string
	for _, th := range threads {
		if len(out) == n {
			break
		}
		st, err := s.store.PostStatsFor([]string{th})
		if err != nil || st[th].OpeningID == "" {
			continue
		}
		raws, err := s.store.MessageOrigins([]string{st[th].OpeningID})
		if err != nil {
			continue
		}
		var o Origin
		if json.Unmarshal(raws[st[th].OpeningID], &o) == nil && snowflakeRe.MatchString(o.Mid) {
			out = append(out, o.Mid)
		}
	}
	return out
}

// onlyNamed is the one other channel with dup's name and kind that no room
// mirrors: for an imported channel the archive holds nothing of.
func (s *Service) onlyNamed(byID map[string]domain.Channel, dup domain.Channel, rooms []BridgeRoom, remote string) (string, string, bool, bool) {
	found := ""
	for id, c := range byID {
		if id == dup.ID || c.Parent != "" || c.Name != dup.Name || c.ChannelType() != dup.ChannelType() {
			continue
		}
		if slices.ContainsFunc(rooms, func(r BridgeRoom) bool { return r.Channel == id }) {
			continue
		}
		if found != "" {
			return "", "", false, false // two candidates: not for a name to decide
		}
		found = id
	}
	if found == "" {
		return "", "", false, false
	}
	return found, remote, true, true
}
