//go:build e2ehooks

package bridge

import (
	"encoding/json"

	appsvc "github.com/ZahakJ/concord/internal/app"
)

// Test hooks for the e2e suite, compiled only with -tags e2ehooks (the runner
// builds its binaries that way; a release never is). They let a spec drive a
// peer as the guild's bridge, and let another peer forge what a bridge sends,
// without a bridge process: scripts/e2e/specs/bridge-mirrored-row.spec.mjs.
func init() {
	e2eDispatch = func(b *Bridge, method string, args []json.RawMessage) (any, bool, error) {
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
		}
		return nil, false, nil
	}
}
