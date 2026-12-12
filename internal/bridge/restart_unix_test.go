//go:build !windows

package bridge

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

// A self-update restart re-executes in place, and the new image used to mint a
// fresh access token: every open page was left with a dead one, its event
// stream refused, sitting on "Installing update". The token now crosses the
// exec on a pipe whose number rides the environment; a stale number from an
// earlier restart is replaced, not stacked.
func TestARestartCarriesTheTokenOnAPipe(t *testing.T) {
	const tok = "0123456789abcdef0123456789abcdef"
	b := &Bridge{CarryToken: func() string { return tok }}
	env := b.carryToken([]string{"HOME=/x", TokenFDEnv + "=99"})
	var fds []string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, TokenFDEnv+"="); ok {
			fds = append(fds, v)
		}
	}
	if len(fds) != 1 || fds[0] == "99" {
		t.Fatalf("environment carries %v", fds)
	}
	n, _ := strconv.Atoi(fds[0])
	f := os.NewFile(uintptr(n), "carried")
	defer f.Close()
	buf := make([]byte, 128)
	k, _ := f.Read(buf)
	if string(buf[:k]) != tok {
		t.Fatalf("the pipe carried %q", buf[:k])
	}
	// Nothing to carry: nothing on the environment.
	b.CarryToken = nil
	for _, kv := range b.carryToken([]string{TokenFDEnv + "=7"}) {
		if strings.HasPrefix(kv, TokenFDEnv) {
			t.Fatalf("a restart with no token still names a descriptor: %s", kv)
		}
	}
}
