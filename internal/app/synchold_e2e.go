//go:build e2ehooks

package app

import (
	"os"
	"strconv"
)

// e2eHoldSync lets the e2e suite keep a core's history from arriving, so the
// loading state a new member sees while its first catch-up is on the way can
// be driven: CONCORD_E2E_HOLD_SYNC=1 fails every catch-up this core asks for.
// Compiled only with -tags e2ehooks.
func e2eHoldSync() bool { return os.Getenv("CONCORD_E2E_HOLD_SYNC") == "1" }

// e2eMinReader: CONCORD_E2E_MIN_READER=N makes this core's sync answers claim
// readers need format N, standing in for a newer build (histsync.go).
func e2eMinReader() int {
	n, _ := strconv.Atoi(os.Getenv("CONCORD_E2E_MIN_READER"))
	return n
}
