//go:build !windows

package bridge

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// A self-update restart re-executes in place, and the new image used to mint a
// fresh access token: every open page was left with a dead one, its event
// stream refused, sitting on "Installing update". The token now crosses the
// exec on a pipe whose number rides the environment; a stale number from an
// earlier restart is replaced, not stacked.
func TestARestartCarriesTheTokenOnAPipe(t *testing.T) {
	const tok = "0123456789abcdef0123456789abcdef"
	b := &Bridge{CarryToken: func() string { return tok }}
	env, fd := b.carryToken([]string{"HOME=/x", TokenFDEnv + "=99"})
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
	if n != fd {
		t.Fatalf("the environment names %d, the restart would open up %d", n, fd)
	}
	// Close-on-exec until the exec itself: a child the core starts meanwhile
	// (a browser opened, an updater) must not walk off with the token.
	if flags, err := unix.FcntlInt(uintptr(n), unix.F_GETFD, 0); err != nil || flags&unix.FD_CLOEXEC == 0 {
		t.Fatalf("the token's pipe would cross into any child: flags %#x, %v", flags, err)
	}
	if err := inheritFD(n); err != nil {
		t.Fatal(err)
	}
	if flags, _ := unix.FcntlInt(uintptr(n), unix.F_GETFD, 0); flags&unix.FD_CLOEXEC != 0 {
		t.Fatal("opened up for the exec, the pipe is still close-on-exec")
	}
	f := os.NewFile(uintptr(n), "carried")
	defer f.Close()
	buf := make([]byte, 128)
	k, _ := f.Read(buf)
	if string(buf[:k]) != tok {
		t.Fatalf("the pipe carried %q", buf[:k])
	}
	// Nothing to carry: nothing on the environment.
	b.CarryToken = nil
	env, fd = b.carryToken([]string{TokenFDEnv + "=7"})
	if fd != -1 {
		t.Fatalf("a restart with no token opened descriptor %d", fd)
	}
	for _, kv := range env {
		if strings.HasPrefix(kv, TokenFDEnv) {
			t.Fatalf("a restart with no token still names a descriptor: %s", kv)
		}
	}
}

// The token crosses the exec as it stands at the exec, not as it stood before
// the store was closed: a launch code redeemed twice while the store closes
// rotates the token, and the new image must not bring back the revoked one.
func TestARestartCarriesATokenRotatedWhileTheStoreCloses(t *testing.T) {
	const before = "00000000000000000000000000000000000000000000000000000000000000aa"
	const after = "00000000000000000000000000000000000000000000000000000000000000bb"
	tok := before
	b := &Bridge{CarryToken: func() string { return tok }}
	oldClose, oldExec := closeForRestart, execImage
	defer func() { closeForRestart, execImage = oldClose, oldExec }()
	closeForRestart = func(*Bridge) { tok = after }
	got := make(chan string, 1)
	execImage = func(_ string, _ []string, env []string) error {
		// Stands in for the exec: read what the new image would, give the
		// fork lock back for the rest of the tests, and end this goroutine
		// before the restart's os.Exit.
		defer runtime.Goexit()
		defer syscall.ForkLock.Unlock()
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, TokenFDEnv+"="); ok {
				n, _ := strconv.Atoi(v)
				f := os.NewFile(uintptr(n), "carried")
				buf := make([]byte, 128)
				k, _ := f.Read(buf)
				f.Close()
				got <- string(buf[:k])
				return nil
			}
		}
		got <- ""
		return nil
	}
	go b.restartInPlace("/nonexistent")
	if carried := <-got; carried != after {
		t.Fatalf("the new image would take %q, not the token in force at the exec (%q)", carried, after)
	}
}
