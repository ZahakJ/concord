package bridge

import (
	"encoding/json"
	"fmt"

	appsvc "github.com/ZahakJ/concord/internal/app"
)

// The Discord bridge's policy, as the page reads and the owner sets it
// (docs/DISCORD-BRIDGE.md 1.3). The core signs and checks; this only carries.

// BridgePolicy returns the policy in force for a guild and network, or nil.
func (b *Bridge) BridgePolicy(guildID, net string) (*appsvc.BridgePolicyView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	if net == "" {
		net = "discord"
	}
	return svc.BridgePolicyFor(guildID, net), nil
}

// SetBridgePolicy signs a new edition of the policy. The core refuses anyone
// but the guild's owner.
func (b *Bridge) SetBridgePolicy(guildID, policyJSON string) (*appsvc.BridgePolicyView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	var in appsvc.BridgePolicyInput
	if len(policyJSON) > 256<<10 {
		return nil, fmt.Errorf("bridge policy too large")
	}
	if err := json.Unmarshal([]byte(policyJSON), &in); err != nil {
		return nil, fmt.Errorf("bad bridge policy: %w", err)
	}
	p, err := svc.SetBridgePolicy(guildID, in)
	if err != nil {
		return nil, err
	}
	return svc.BridgePolicyFor(guildID, p.Net), nil
}

// BridgeStatus returns the newest status of the guild's bridge, or nil.
func (b *Bridge) BridgeStatus(guildID string) (*appsvc.BridgeStatusView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.BridgeStatusViewFor(guildID), nil
}

// SetBridgeState pauses ("paused") or resumes ("on") the mirror. Owner only.
func (b *Bridge) SetBridgeState(guildID, state string) (*appsvc.BridgePolicyView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	p, err := svc.SetBridgeState(guildID, "discord", state)
	if err != nil {
		return nil, err
	}
	return svc.BridgePolicyFor(guildID, p.Net), nil
}

// ArchiveCursors reads where the guild's archive ends in each Discord
// channel, for the mirror to start after. Owner only.
func (b *Bridge) ArchiveCursors(guildID string) ([]appsvc.ArchiveCursor, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ArchiveCursors(guildID)
}

// AdoptBridgeRoom mirrors (mirror true) or declines a channel the bridge
// reported as new on Discord. Owner only.
func (b *Bridge) AdoptBridgeRoom(guildID, remote string, mirror bool) (*appsvc.BridgePolicyView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	p, err := svc.AdoptBridgeRoom(guildID, "discord", remote, mirror)
	if err != nil {
		return nil, err
	}
	return svc.BridgePolicyFor(guildID, p.Net), nil
}

// SetBridgeAuto sets what happens to channels made on Discord: "public",
// "ask" or "never". Owner only.
func (b *Bridge) SetBridgeAuto(guildID, auto string) (*appsvc.BridgePolicyView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	p, err := svc.SetBridgeAuto(guildID, "discord", auto)
	if err != nil {
		return nil, err
	}
	return svc.BridgePolicyFor(guildID, p.Net), nil
}

// RecheckBridgeRoom asks the bridge to read a mirrored channel's last days
// again and set right what changed on Discord meanwhile. Owner only.
func (b *Bridge) RecheckBridgeRoom(guildID, channelID string, days int) (*appsvc.BridgePolicyView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	p, err := svc.RecheckBridgeRoom(guildID, "discord", channelID, days)
	if err != nil {
		return nil, err
	}
	return svc.BridgePolicyFor(guildID, p.Net), nil
}

// e2eDispatch answers methods that exist only in a build made for the e2e
// suite (mirror_e2e.go, build tag e2ehooks). nil in every other build.
var e2eDispatch func(b *Bridge, method string, args []json.RawMessage) (any, bool, error)
