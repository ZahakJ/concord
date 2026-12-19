//go:build e2ehooks

package bridge

import (
	"encoding/json"
	"slices"

	appsvc "github.com/ZahakJ/concord/internal/app"
)

// Test hooks for the e2e suite, compiled only with -tags e2ehooks (the runner
// builds its binaries that way; a release never is). They let a spec drive a
// peer as the guild's bridge, and let another peer forge what a bridge sends,
// without a bridge process: scripts/e2e/specs/bridge-mirrored-row.spec.mjs.
//
// e2eHookNames are the methods, kept as plain strings in a variable so they
// are bytes in every binary built with the tag (a switch on short constants
// compiles to integer compares): the release targets grep for them and refuse
// such a binary.
var e2eHookNames = []string{"E2ESendMirrored", "E2EForgeMirrored", "E2EPublishPersona", "E2EPublishBridgeStatus", "E2ESendMirrorTally", "E2EPublishPersonaMap", "E2ELeaveQuietly", "E2ELeaveForGood"}

func init() {
	e2eDispatch = func(b *Bridge, method string, args []json.RawMessage) (any, bool, error) {
		if !slices.Contains(e2eHookNames, method) {
			return nil, false, nil
		}
		switch method {
		case "E2ESendMirrored", "E2EForgeMirrored":
			svc, err := b.service()
			if err != nil {
				return nil, true, err
			}
			var in appsvc.MirrorInput
			if err := json.Unmarshal([]byte(argStr(args, 2)), &in); err != nil {
				return nil, true, err
			}
			send := svc.SendMirrored
			if method == "E2EForgeMirrored" {
				send = svc.E2ESendWithOrigin
			}
			m, err := send(argStr(args, 0), argStr(args, 1), argStr(args, 3), in)
			if err != nil {
				return nil, true, err
			}
			return messageView(m), true, nil
		case "E2ELeaveQuietly":
			// What a real bridge does when it reads the end (bridgecmd
			// endIfEnded, TestEndedBridgeLeavesTheGuild): it leaves the
			// guild without a "left" line.
			svc, err := b.service()
			if err != nil {
				return nil, true, err
			}
			return nil, true, svc.LeaveGuildQuietly(argStr(args, 0))
		case "E2ELeaveForGood":
			// What an agent does when it declines a chat or its pairing is
			// cancelled (cmd/concord agent.go): it leaves a 1:1 for real,
			// which no button in the app does.
			svc, err := b.service()
			if err != nil {
				return nil, true, err
			}
			return nil, true, svc.LeaveForGood(argStr(args, 0))
		case "E2EPublishPersona":
			svc, err := b.service()
			if err != nil {
				return nil, true, err
			}
			var in appsvc.PersonaInput
			if err := json.Unmarshal([]byte(argStr(args, 1)), &in); err != nil {
				return nil, true, err
			}
			return nil, true, svc.PublishPersona(argStr(args, 0), in)
		case "E2ESendMirrorTally":
			svc, err := b.service()
			if err != nil {
				return nil, true, err
			}
			var t appsvc.MirrorTally
			if err := json.Unmarshal([]byte(argStr(args, 2)), &t); err != nil {
				return nil, true, err
			}
			return nil, true, svc.SendMirrorTally(argStr(args, 0), argStr(args, 1), t, argStr(args, 3))
		case "E2EPublishPersonaMap":
			svc, err := b.service()
			if err != nil {
				return nil, true, err
			}
			var pm appsvc.PersonaMap
			if err := json.Unmarshal([]byte(argStr(args, 1)), &pm); err != nil {
				return nil, true, err
			}
			return nil, true, svc.PublishPersonaMap(argStr(args, 0), pm)
		case "E2EPublishBridgeStatus":
			svc, err := b.service()
			if err != nil {
				return nil, true, err
			}
			var st appsvc.BridgeStatus
			if err := json.Unmarshal([]byte(argStr(args, 0)), &st); err != nil {
				return nil, true, err
			}
			return nil, true, svc.PublishBridgeStatus(st)
		}
		return nil, false, nil
	}
}
