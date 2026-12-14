//go:build !e2ehooks

package app

// e2eBlockedIPs is the e2e suite's simulated firewall (blockedips_e2e.go);
// a real build has none.
func e2eBlockedIPs() []string { return nil }
