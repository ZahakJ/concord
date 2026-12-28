//go:build e2ehooks

package bridge

import (
	"os"
	"strconv"
	"time"
)

// e2eSlowFeed: CONCORD_E2E_SLOW_FEED=<ms> holds every Messages answer that
// long after its rows were read, so the e2e suite can land history while a
// channel's first page is on its way (sync-open-channel-arrival).
// Compiled only with -tags e2ehooks.
func e2eSlowFeed() {
	if ms, _ := strconv.Atoi(os.Getenv("CONCORD_E2E_SLOW_FEED")); ms > 0 {
		time.Sleep(time.Duration(ms) * time.Millisecond)
	}
}
