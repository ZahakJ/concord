//go:build e2ehooks

package app

import "time"

// The e2e suite's rendezvous listens on 127.0.0.1, which a contact link may
// not name in a real build (contactNodeInfo). Compiled only with
// -tags e2ehooks.
// Its drains run every two seconds, so a spec does not wait ten minutes.
func init() {
	contactNodesAnyAddr.Store(true)
	contactSweepEvery, contactSweepQuiet, contactSweepTick = 2*time.Second, 2*time.Second, 2*time.Second
}
