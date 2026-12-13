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

// e2eDispatch answers methods that exist only in a build made for the e2e
// suite (mirror_e2e.go, build tag e2ehooks). nil in every other build.
var e2eDispatch func(b *Bridge, method string, args []json.RawMessage) (any, bool, error)
