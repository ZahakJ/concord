//go:build !wails

// Listener and secret-file plumbing for the browser build, kept out of
// main_web.go so it can be tested without starting the app.
//
// Three opt-in knobs let the web shell run as a locked-down system service
// (its own uid, reachable only by one other local process) instead of a
// desktop app on loopback TCP:
//
//   - CONCORD_WEB_ADDR=unix:/path/concord.sock listens on a unix socket.
//     Loopback TCP is reachable by every process on the machine and can be
//     sniffed or squatted; a socket's directory permissions decide who may
//     connect at all. The socket is made 0660, so access is whatever the
//     directory and the socket's group allow.
//   - CONCORD_API_TOKEN_FILE=/path writes the per-process bearer token to that
//     file (0600) instead of printing it, so it never lands in a log.
//   - CONCORD_PASSPHRASE_FILE=/path unlocks the identity at start from that
//     file. That replaces an external "wait for the port, scrape the token from
//     the journal, POST Login" hook, and it survives an in-app self-update,
//     which re-execs with the same environment.
//
// Unset, the shell binds 127.0.0.1:8787. It never prints its token: it opens
// the browser with a single-use launch code, and a launcher gets a fresh code
// from the launch socket (serveLaunchSocket, internal/httpapi/launch.go).
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// unixPrefix marks a CONCORD_WEB_ADDR that is a unix socket path.
const unixPrefix = "unix:"

// socketPath returns the socket path when addr names a unix socket.
func socketPath(addr string) (string, bool) {
	if !strings.HasPrefix(addr, unixPrefix) {
		return "", false
	}
	return strings.TrimPrefix(addr, unixPrefix), true
}

// listen binds addr ("host:port" or "unix:/path"), retrying briefly: after a
// self-update restart the previous process may hold the address for a beat.
func listen(addr string) (net.Listener, error) {
	var ln net.Listener
	var err error
	for i := 0; i < 25; i++ {
		ln, err = listenOnce(addr)
		if err == nil {
			return ln, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nil, err
}

func listenOnce(addr string) (net.Listener, error) {
	path, ok := socketPath(addr)
	if !ok {
		return net.Listen("tcp", addr)
	}
	if path == "" {
		return nil, errors.New("empty unix socket path")
	}
	if err := clearStaleSocket(path); err != nil {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	// Explicit, so a service UMask of 0077 doesn't lock out the one peer the
	// directory and group were set up for.
	if err := os.Chmod(path, 0o660); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// clearStaleSocket removes a socket file a crashed process left behind, so the
// bind can succeed. It never removes anything that isn't a socket, and never a
// socket something is still answering on (that's a live instance: the caller
// retries, then fails).
func clearStaleSocket(path string) error {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("%s exists and is not a socket; refusing to replace it", path)
	}
	if c, err := net.DialTimeout("unix", path, 200*time.Millisecond); err == nil {
		c.Close()
		return fmt.Errorf("%s: another instance is already listening", path)
	}
	return os.Remove(path)
}

// writeTokenFile writes the API token to path, readable by its owner only.
// It goes through a temp file and a rename so a reader never sees a
// half-written token, and a pre-existing file (or a symlink an attacker
// planted at that name) is replaced rather than written through.
func writeTokenFile(path, token string) error {
	tmp := path + ".tmp"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil { // OpenFile's mode is filtered by umask
		f.Close()
		os.Remove(tmp)
		return err
	}
	if _, err := f.WriteString(token + "\n"); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// readPassphraseFile reads a passphrase file, trimming one trailing newline
// (what `echo` and most editors add). Other whitespace is part of the
// passphrase. The file must not be readable by group or others: a world- or
// group-readable passphrase is a misconfiguration worth refusing loudly.
func readPassphraseFile(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s is readable by group or others (mode %o); make it 0600", path, fi.Mode().Perm())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	s := strings.TrimSuffix(string(b), "\n")
	s = strings.TrimSuffix(s, "\r")
	if s == "" {
		return "", fmt.Errorf("%s is empty", path)
	}
	return s, nil
}

// runtimeOwnerUID, launchOwnerUID and launchPeerUID are who must own
// XDG_RUNTIME_DIR, whose launch directory may hold the socket, and who may
// talk to it: this process's user, all three. Variables only so the tests
// can stand in for another account at each step.
var (
	runtimeOwnerUID = os.Getuid
	launchOwnerUID  = os.Getuid
	launchPeerUID   = os.Getuid
)

// serveLaunchSocket answers GET /code on a unix socket with a fresh launch
// code (internal/httpapi/launch.go), so a launcher can open the app without
// the token ever being written anywhere. The socket lives in <runDir>/concord,
// a directory only this user can enter, and is itself owner-only; on Linux it
// also refuses any peer whose credentials are not this user's
// (launchPeerListener). stop closes it and removes the file before returning:
// a socket left behind would point the launcher at a process that is gone.
//
// runDir is XDG_RUNTIME_DIR, which is meant to be this user's alone. One that
// another user owns, or that group or others may write to (a misconfigured
// /tmp, say), is refused, as is a
// <runDir>/concord that is anything but a directory this user owns: a
// symlink planted there would otherwise have us chmod, and serve from, a
// directory of someone else's choosing.
func serveLaunchSocket(runDir, addr string, mint func() string) (path string, stop func(), err error) {
	if err := checkRuntimeDir(runDir); err != nil {
		return "", nil, err
	}
	dir := filepath.Join(runDir, "concord")
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", nil, err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", nil, err
	}
	if !fi.IsDir() {
		return "", nil, fmt.Errorf("%s is not a directory; refusing to serve the launch socket from it", dir)
	}
	if !ownedBy(fi, launchOwnerUID()) {
		return "", nil, fmt.Errorf("%s belongs to another user; refusing to serve the launch socket from it", dir)
	}
	if err := restrictMode(dir, 0o700); err != nil {
		return "", nil, err
	}
	name := strings.NewReplacer(":", "_", "/", "_", "[", "", "]", "").Replace(addr)
	path = filepath.Join(dir, "launch-"+name+".sock")
	if err := clearStaleSocket(path); err != nil {
		return "", nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return "", nil, err
	}
	if err := restrictMode(path, 0o600); err != nil {
		ln.Close()
		return "", nil, err
	}
	ln = launchPeerListener(ln, launchPeerUID())
	mux := http.NewServeMux()
	mux.HandleFunc("/code", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, mint()+"\n")
	})
	// A second process the OS started for a concord://join link hands the
	// link over here and exits (PERSONAL-INVITES 4.3). Only this user's
	// processes reach the socket; the core keeps a personal invite and
	// drops anything else.
	mux.HandleFunc("/join", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		link, err := io.ReadAll(io.LimitReader(r.Body, 4096))
		if err != nil || holdJoinLink == nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		holdJoinLink(strings.TrimSpace(string(link)))
		w.WriteHeader(http.StatusNoContent)
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			_ = srv.Close()
			_ = os.Remove(path)
		})
	}
	return path, stop, nil
}

// openRunning asks a Concord already running on addr for a launch code, over
// its launch socket in <runDir>/concord, and returns the address to open with
// it. False when nothing answers there: no runtime directory, a unix-socket
// listener, no socket, a stale one, or a directory or socket that is not this
// user's. The address opened is built from addr, never from the answer, and
// the answer must look like a code this program mints (32 hex digits), so a
// socket that is not ours can at worst fail to open anything.
func openRunning(runDir, addr string) (string, bool) {
	client, ok := launchClient(runDir, addr)
	if !ok {
		return "", false
	}
	resp, err := client.Get("http://launch/code")
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 128))
	if err != nil {
		return "", false
	}
	code := strings.TrimSpace(string(b))
	if len(code) != 32 {
		return "", false
	}
	for _, c := range code {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return "", false
		}
	}
	return "http://" + addr + "/?c=" + code, true
}

// holdJoinLink is where the launch socket's /join puts a link; main sets it
// once the core is up.
var holdJoinLink func(link string)

// launchClient is an HTTP client for the launch socket of a Concord running
// on addr, after the same checks openRunning makes; false when there is none.
func launchClient(runDir, addr string) (*http.Client, bool) {
	if runDir == "" || strings.HasPrefix(addr, unixPrefix) {
		return nil, false
	}
	if checkRuntimeDir(runDir) != nil {
		return nil, false
	}
	dir := filepath.Join(runDir, "concord")
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || !ownedBy(fi, launchOwnerUID()) || !launchDirPrivateOn(runtime.GOOS, fi.Mode()) {
		return nil, false
	}
	sock := filepath.Join(dir, "launch-"+launchAddrName(addr)+".sock")
	si, err := os.Lstat(sock)
	if err != nil || si.Mode()&os.ModeSocket == 0 || !ownedBy(si, launchOwnerUID()) {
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

// launchDirPrivateOn reports whether a launch directory's mode keeps others
// out. It is a unix check: Go reports every Windows directory as 0777, and
// there the directory's access list, inherited from the profile, does the
// work (checkProfileDir).
func launchDirPrivateOn(goos string, m os.FileMode) bool {
	if goos == "windows" {
		return true
	}
	return m.Perm()&0o077 == 0
}

// checkProfileDir refuses a launch directory that is not inside profile, or
// that is a link to somewhere else: on Windows nothing repeats the ownership
// and mode checks the unix side makes, and the profile's access list is what
// keeps other users out.
func checkProfileDir(dir, profile string) error {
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

// sendJoinRunning hands a join link to the Concord running on addr.
func sendJoinRunning(runDir, addr, link string) bool {
	client, ok := launchClient(runDir, addr)
	if !ok {
		return false
	}
	resp, err := client.Post("http://launch/join", "text/plain", strings.NewReader(link))
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusNoContent
}

// launchAddrName is a listen address as it appears in the launch socket's
// file name: 127.0.0.1:8787 → 127.0.0.1_8787.
func launchAddrName(addr string) string {
	return strings.NewReplacer(":", "_", "/", "_", "[", "", "]", "").Replace(addr)
}
