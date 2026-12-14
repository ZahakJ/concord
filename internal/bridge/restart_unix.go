//go:build !windows

package bridge

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// RestartApp relaunches the (freshly updated) executable in place. The RPC
// response is given a beat to flush, then exec replaces the process image —
// Go sockets are close-on-exec, so the listener frees and the new binary
// rebinds the same port. The UI polls until the backend answers again.
func (b *Bridge) RestartApp() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// After a self-update the running image was RENAMED to <exe>.bak (.old
	// before that), and
	// /proc/self/exe faithfully reports that. The fresh binary lives at the
	// original path — exec that, not our own parked corpse.
	exe = strings.TrimSuffix(strings.TrimSuffix(exe, ".old"), ".bak")
	time.AfterFunc(400*time.Millisecond, func() { b.restartInPlace(exe) })
	return nil
}

// The store's close and the exec, as vars so a test can stand in for both.
var (
	closeForRestart = (*Bridge).Close
	execImage       = syscall.Exec
)

// restartInPlace flushes the store and execs exe with the token carried over.
// The token is read after the flush, right before the exec: closing the store
// can take a while, and a rotation that lands meanwhile (a launch code
// redeemed twice) must be what the new image takes, not the token it revoked.
func (b *Bridge) restartInPlace(exe string) {
	closeForRestart(b) // flush/close the store cleanly before the image swap
	env, fd := b.carryToken(os.Environ())
	// No fork from here on, so the pipe crosses into the new image and
	// into nothing else (see carryToken).
	syscall.ForkLock.Lock()
	if fd >= 0 {
		_ = inheritFD(fd)
	}
	_ = execImage(exe, os.Args, env)
	os.Exit(0) // exec failed; exit so a supervisor/user can restart
}

// carryToken hands the browser build's access token to the new image.
//
// Without it the new process minted a fresh random token, and every page that
// was open — including the one that pressed Restart — was left holding a dead
// one: its event stream was refused (an EventSource does not retry a 401) and
// its polls failed, so it sat on "Installing update" until somebody found a
// new launch code. The token goes down a pipe, not into the environment: the
// environment of a process can be read for its whole life, and the new process
// reads the pipe and closes it before it serves anything.
//
// Both ends are close-on-exec from birth (made under syscall.ForkLock, as the
// standard library makes its own descriptors), so no child the core starts
// meanwhile inherits either one; the write end is closed at once, and the read
// end is opened up for the exec only at the exec itself (inheritFD, under the
// lock). fd is that read end, or -1.
//
// The descriptor is inherited across exactly one exec, and it is the new
// image that closes it (carriedToken in main_web_carry.go, which first makes
// it close-on-exec again). An image that does not read it, such as an older
// build restarted into, keeps it open with the token in the pipe for as long
// as that process lives, and passes it to nothing only if it never execs.
func (b *Bridge) carryToken(env []string) (_ []string, fd int) {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, TokenFDEnv+"=") {
			out = append(out, kv)
		}
	}
	if b.CarryToken == nil {
		return out, -1
	}
	tok := b.CarryToken()
	if tok == "" {
		return out, -1
	}
	var p [2]int
	syscall.ForkLock.RLock()
	err := syscall.Pipe(p[:])
	if err == nil {
		syscall.CloseOnExec(p[0])
		syscall.CloseOnExec(p[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return out, -1
	}
	_, err = syscall.Write(p[1], []byte(tok))
	syscall.Close(p[1])
	if err != nil {
		syscall.Close(p[0])
		return out, -1
	}
	return append(out, TokenFDEnv+"="+strconv.Itoa(p[0])), p[0]
}

// inheritFD clears close-on-exec on fd, so it crosses the exec that follows.
func inheritFD(fd int) error {
	_, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, 0)
	return err
}
