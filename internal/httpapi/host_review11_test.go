package httpapi

import "testing"

func TestHostGuardRv(t *testing.T) {
	for _, c := range []struct {
		host, port string
		want       bool
	}{
		{"127.0.0.1:8787", "8787", true},
		{"localhost:8787", "8787", true},
		{"[::1]:8787", "8787", true},
		{"evil.example:8787", "8787", false},
		{"127.0.0.1.evil.example:8787", "8787", false},
		{"localhost.evil.example:8787", "8787", false},
		{"127.0.0.1:8787@evil.example", "8787", false},
		{"127.0.0.1", "8787", false},
		{"", "8787", false},
		{"LOCALHOST:8787", "8787", false},
		{"0x7f.1:8787", "8787", false},
		{"2130706433:8787", "8787", false},
		{"192.168.1.20:8787", "8787", true},    // any IP literal passes
		{"mybox.local:8787", "8787", false},    // a LAN name does not
		{"concord.example.com", "8787", false}, // nor a TCP reverse proxy's name
		{"127.0.0.1:8787", "0", false},         // listenAddr given as :0
	} {
		if got := hostMatches(c.host, c.port); got != c.want {
			t.Errorf("hostMatches(%q, %q) = %v, want %v", c.host, c.port, got, c.want)
		}
	}
}
