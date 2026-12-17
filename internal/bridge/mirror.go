package bridge

import (
	"encoding/json"
	"fmt"
	"time"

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

// EndView is what ending the mirror did on this computer.
type EndView struct {
	Policy *appsvc.BridgePolicyView `json:"policy"`
	// Here: this computer runs the guild's bridge. Erased: it has erased
	// its bot token and stopped. A bridge elsewhere, or one that has not
	// answered yet, erases its token when it reads the ended policy.
	Here   bool `json:"here"`
	Erased bool `json:"erased"`
}

// endWait bounds how long ending waits for this computer's bridge to say
// it erased its token: it reads the policy by sync, and looks every few
// seconds.
var endWait = 30 * time.Second

// EndBridgeMirror ends the guild's mirror (DISCORD-BRIDGE 14.1): the policy's
// "off" edition, after which every member's client draws the guild as an
// ordinary one and the bridge erases its token and stops. Owner only, and a
// person's act: not open to bots.
func (b *Bridge) EndBridgeMirror(guildID string) (EndView, error) {
	svc, err := b.service()
	if err != nil {
		return EndView{}, err
	}
	p, err := svc.EndBridge(guildID, "discord")
	if err != nil {
		return EndView{}, err
	}
	v := EndView{Policy: svc.BridgePolicyFor(guildID, p.Net)}
	k := b.host().kid(guildID)
	if k == nil {
		return v, nil
	}
	v.Here = true
	deadline := time.Now().Add(endWait)
wait:
	for !k.endedHere() && time.Now().Before(deadline) {
		select {
		case <-b.ctx.Done():
			break wait
		case <-k.done:
			// Stopped: told "ended" (and stopped for it), or gone.
			break wait
		case <-time.After(250 * time.Millisecond):
		}
	}
	v.Erased = k.endedHere()
	return v, nil
}

// MoveRecord is the mirror's record for the guild's admins (DISCORD-BRIDGE
// 14.2): its dates, the messages it brought over per channel, who is who,
// and name changes. The owner and members with Manage guild.
func (b *Bridge) MoveRecord(guildID string) (appsvc.MoveRecordView, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.MoveRecordView{}, err
	}
	return svc.MoveRecord(guildID)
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
