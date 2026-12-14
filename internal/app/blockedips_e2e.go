//go:build e2ehooks

package app

import (
	"os"
	"strings"
)

// e2eBlockedIPs lets the e2e suite stand a core behind a simulated NAT and
// firewall: CONCORD_E2E_BLOCKED_IPS lists IPs (comma-separated) its libp2p
// host must treat as unreachable (net.Config.BlockedIPs). Compiled only with
// -tags e2ehooks.
func e2eBlockedIPs() []string {
	var out []string
	for _, ip := range strings.Split(os.Getenv("CONCORD_E2E_BLOCKED_IPS"), ",") {
		if ip = strings.TrimSpace(ip); ip != "" {
			out = append(out, ip)
		}
	}
	return out
}
