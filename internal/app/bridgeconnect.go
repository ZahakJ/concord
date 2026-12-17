package app

import (
	"fmt"
	"slices"
	"time"
)

// Connecting a guild to Discord from the wizard (docs/DISCORD-BRIDGE.md 9.2,
// as built in S8): one call signs everything the owner's device signs, the
// channels made here for Discord channels the archive does not hold, and
// the policy naming the bridge.

// BridgeStartRoom is one Discord channel the owner chose to mirror.
type BridgeStartRoom struct {
	Remote string `json:"remote"`
	// Channel is the channel here an archive already continues; From is
	// that archive's last Discord id there (ArchiveCursors).
	Channel string `json:"channel,omitempty"`
	From    string `json:"from,omitempty"`
	// Without Channel, a channel is made here under Name, of Kind ("text"
	// or "forum", with Tags), and All carries its whole history rather than
	// what is said from now on.
	Name string   `json:"name,omitempty"`
	Kind string   `json:"kind,omitempty"`
	Tags []string `json:"tags,omitempty"`
	All  bool     `json:"all,omitempty"`
}

// BridgeStartInput is the wizard's choice.
type BridgeStartInput struct {
	Bridge    string            `json:"bridge"` // the bridge member's fingerprint
	Space     string            `json:"space"`
	SpaceName string            `json:"spaceName"`
	Auto      string            `json:"auto"`
	Rooms     []BridgeStartRoom `json:"rooms"`
}

// IsDeclaredBot reports whether an account said it is a bot (concord --bot,
// --bridge or the app's bridge child).
func (s *Service) IsDeclaredBot(fpr string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.profiles[fpr].Bot || s.declaredBots[fpr]
}

// Home is this profile's data directory.
func (s *Service) Home() string { return s.dataDir }

// StartBridge names the bridge and the rooms, making a channel here for each
// chosen Discord channel the archive does not continue. Owner only; the
// bridge must be a member that declared itself a bot, so no person's account
// can be named and have its rows drawn as someone else's.
func (s *Service) StartBridge(guildID string, in BridgeStartInput) (BridgePolicy, error) {
	self := s.id.Fingerprint()
	if owner := s.effectiveOwner(guildID); owner == "" || owner != self {
		return BridgePolicy{}, fmt.Errorf("app: only the guild's owner can connect it to Discord")
	}
	if in.Bridge == "" || in.Bridge == self || !s.guildHasMember(guildID, in.Bridge) {
		return BridgePolicy{}, fmt.Errorf("app: the bridge must be a member of the guild")
	}
	if !s.IsDeclaredBot(in.Bridge) {
		return BridgePolicy{}, fmt.Errorf("app: the bridge must be a bot")
	}
	if cur := s.bridgePolicy(guildID, "discord"); cur != nil && cur.State != "off" && cur.Space != in.Space {
		return BridgePolicy{}, fmt.Errorf("app: this guild is already connected to %s; a guild mirrors one Discord server", cur.SpaceName)
	}
	if len(in.Rooms) == 0 {
		return BridgePolicy{}, fmt.Errorf("app: choose at least one channel")
	}
	auto := in.Auto
	if auto == "" {
		auto = "ask"
	}
	bridgeAdoptMu.Lock()
	defer bridgeAdoptMu.Unlock()
	now := time.Now().Unix()
	pin := BridgePolicyInput{Bridge: in.Bridge, Net: "discord", Space: in.Space, SpaceName: in.SpaceName, State: "on", Auto: auto}
	for _, r := range in.Rooms {
		if !snowflakeRe.MatchString(r.Remote) || slices.ContainsFunc(pin.Rooms, func(x BridgeRoom) bool { return x.Remote == r.Remote }) {
			return BridgePolicy{}, fmt.Errorf("app: a chosen channel is not a Discord channel")
		}
		room := BridgeRoom{Remote: r.Remote, Mode: "mirror", Since: now}
		if r.Channel != "" {
			if r.From != "" && !snowflakeRe.MatchString(r.From) {
				return BridgePolicy{}, fmt.Errorf("app: a bad place to continue from")
			}
			room.Channel, room.From = r.Channel, r.From
		} else {
			if r.Kind != "text" && r.Kind != "announcement" && r.Kind != "forum" {
				return BridgePolicy{}, fmt.Errorf("app: #%s can't be mirrored", r.Name)
			}
			id := s.bridgeChannelID(guildID, "discord", r.Remote)
			if err := s.bridgeRoomChannel(guildID, id, r.Name, r.Kind, r.Tags); err != nil {
				return BridgePolicy{}, err
			}
			room.Channel = id
			if r.All {
				// The channel's own id is older than anything said in it.
				room.From = r.Remote
			}
		}
		pin.Rooms = append(pin.Rooms, room)
	}
	// After an end (14.1), every room of the ended mirror that is not chosen
	// again stays in the policy as ended at the end's time: a room missing
	// from the policy honours no origin, and its copied rows would be drawn
	// as the bridge's own.
	if cur := s.bridgePolicy(guildID, "discord"); cur != nil && cur.State == "off" {
		for _, r := range cur.Rooms {
			// A channel chosen again continues where its rows are; in
			// another channel here, the old one's rows would lose their
			// authors.
			if i := slices.IndexFunc(pin.Rooms, func(x BridgeRoom) bool { return x.Remote == r.Remote }); i >= 0 && pin.Rooms[i].Channel != r.Channel {
				return BridgePolicy{}, fmt.Errorf("app: a chosen Discord channel was mirrored into another channel here before; continue it there")
			}
		}
		for _, r := range cur.Rooms {
			if slices.ContainsFunc(pin.Rooms, func(x BridgeRoom) bool { return x.Remote == r.Remote || x.Channel == r.Channel }) {
				continue
			}
			if r.Mode != "ended" {
				r.Mode, r.Until = "ended", max(cur.OffAt, r.Since, 1)
			}
			pin.Rooms = append(pin.Rooms, r)
		}
		if len(pin.Rooms) > maxBridgeRooms {
			return BridgePolicy{}, fmt.Errorf("app: with the channels of the ended mirror that is more than %d channels", maxBridgeRooms)
		}
	}
	return s.SetBridgePolicy(guildID, pin)
}
