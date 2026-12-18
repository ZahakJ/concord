// Package launchsock finds the launch socket of a Concord running for this
// user, and makes the checks that keep its directory and socket this
// user's alone. The server side lives with the browser build's main; the
// client side is here so that the concord command can reach a running app
// too (PERSONAL-INVITES 9.3, S8).
package launchsock

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// RuntimeOwnerUID and OwnerUID are who must own XDG_RUNTIME_DIR and the
// launch directory with its socket: this process's user. Variables only so
// that tests can stand in for another account.
var (
	RuntimeOwnerUID = os.Getuid
	OwnerUID        = os.Getuid
)

// The runtime directories this process started with: under go test, the
// developer's live session, where a Concord of theirs may be listening.
var (
	startRunDir       = os.Getenv("XDG_RUNTIME_DIR")
	startLocalAppData = os.Getenv("LOCALAPPDATA")
)

// RefusedUnderTest reports whether dir is a runtime directory that code under
// go test never uses: the one the test binary inherited, or this user's
// /run/user/<uid>. A test that forgot to give a runtime directory of its own
// would otherwise reach the developer's running Concord through its launch
// socket. Outside go test it is always false.
func RefusedUnderTest(dir string) bool {
	if !testing.Testing() || dir == "" {
		return false
	}
	c := filepath.Clean(dir)
	if startRunDir != "" && c == filepath.Clean(startRunDir) {
		return true
	}
	if runtime.GOOS == "windows" {
		return startLocalAppData != "" && strings.EqualFold(c, filepath.Join(startLocalAppData, "Concord"))
	}
	return c == filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
}

// UnixPrefix marks a CONCORD_WEB_ADDR that is a unix socket path; such a
// listener has no launch socket.
const UnixPrefix = "unix:"

// Client is an HTTP client for the launch socket of a Concord running
// on addr, after the same checks openRunning makes; false when there is none.
func Client(runDir, addr string) (*http.Client, bool) {
	if runDir == "" || strings.HasPrefix(addr, UnixPrefix) || RefusedUnderTest(runDir) {
		return nil, false
	}
	if CheckRuntimeDir(runDir) != nil {
		return nil, false
	}
	dir := filepath.Join(runDir, "concord")
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || !OwnedBy(fi, OwnerUID()) || !DirPrivateOn(runtime.GOOS, fi.Mode()) {
		return nil, false
	}
	sock := filepath.Join(dir, "launch-"+AddrName(addr)+".sock")
	si, err := os.Lstat(sock)
	if err != nil || si.Mode()&os.ModeSocket == 0 || !OwnedBy(si, OwnerUID()) {
		return nil, false
	}
	return &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", sock)
			},
		},
	}, true
}

// DirPrivateOn reports whether a launch directory's mode keeps others
// out. It is a unix check: Go reports every Windows directory as 0777, and
// there the directory's access list, inherited from the profile, does the
// work (CheckProfileDir).
func DirPrivateOn(goos string, m os.FileMode) bool {
	if goos == "windows" {
		return true
	}
	return m.Perm()&0o077 == 0
}

// CheckProfileDir refuses a launch directory that is not inside profile, or
// that is a link to somewhere else: on Windows nothing repeats the ownership
// and mode checks the unix side makes, and the profile's access list is what
// keeps other users out.
func CheckProfileDir(dir, profile string) error {
	if profile == "" {
		return errors.New("no user profile to serve the launch socket inside")
	}
	clean := filepath.Clean(dir)
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return err
	}
	same := func(a, b string) bool {
		if runtime.GOOS == "windows" {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	if !same(resolved, clean) {
		return fmt.Errorf("%s leads elsewhere (%s); not serving the launch socket there", dir, resolved)
	}
	base := filepath.Clean(profile)
	if rb, err := filepath.EvalSymlinks(base); err == nil {
		base = rb
	}
	rel, err := filepath.Rel(base, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("%s is outside the user profile; not serving the launch socket there", dir)
	}
	if runtime.GOOS == "windows" && !same(filepath.Join(base, rel), resolved) {
		return fmt.Errorf("%s is outside the user profile; not serving the launch socket there", dir)
	}
	return nil
}

// AddrName is a listen address as it appears in the launch socket's
// file name: 127.0.0.1:8787 → 127.0.0.1_8787.
func AddrName(addr string) string {
	return strings.NewReplacer(":", "_", "/", "_", "[", "", "]", "").Replace(addr)
}
