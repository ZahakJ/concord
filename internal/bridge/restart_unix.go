//go:build !windows

package bridge

import (
	"log"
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
	// The unlock is sealed while the session is still open to seal it with
	// (unlockcarry.go); the store closes after.
	var unlock []byte
	if carryTarget(exe) {
		unlock = b.prepareUnlockCarry()
	}
	closeForRestart(b) // flush/close the store cleanly before the image swap
	env, fd := b.carryToken(os.Environ())
	env, ufd := carryBytes(env, UnlockFDEnv, unlock)
	zero(unlock)
	// No fork from here on, so the pipes cross into the new image and
	// into nothing else (see carryToken).
	syscall.ForkLock.Lock()
	for _, f := range []int{fd, ufd} {
		if f >= 0 {
			_ = inheritFD(f)
		}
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
	return carryBytes(out, TokenFDEnv, []byte(tok))
}

// carryBytes writes data into a fresh close-on-exec pipe and names its read
// end in env as name=fd (dropping any name= already there). fd is -1, and env
// unchanged but for the drop, when data is empty or the pipe fails.
func carryBytes(env []string, name string, data []byte) (_ []string, fd int) {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, name+"=") {
			out = append(out, kv)
		}
	}
	if len(data) == 0 {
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
	n, err := syscall.Write(p[1], data)
	syscall.Close(p[1])
	if err != nil || n != len(data) {
		syscall.Close(p[0])
		return out, -1
	}
	return append(out, name+"="+strconv.Itoa(p[0])), p[0]
}

// ClaimCarriedUnlock opens the session with the unlock a restart carried
// across the exec (unlockcarry.go), if one did. Called once at startup,
// before the API serves. It reports whether the node came up unlocked.
func (b *Bridge) ClaimCarriedUnlock() bool {
	p := readCarried(UnlockFDEnv, carryLen)
	if p == nil {
		return false
	}
	if err := b.claimUnlockCarry(p); err != nil {
		log.Print("concord: the restart's unlock could not be used; unlock with the passphrase")
		return false
	}
	log.Print("concord: unlocked across the restart")
	return true
}

// readCarried reads exactly want bytes from the pipe named by env name, closes
// it, and drops the variable. Like carriedToken in main_web_carry.go: only a
// pipe is read, once, never waited on, and the descriptor is close-on-exec
// before anything else happens to it.
func readCarried(name string, want int) []byte {
	v := os.Getenv(name)
	if v == "" {
		return nil
	}
	_ = os.Unsetenv(name)
	n, err := strconv.Atoi(v)
	if err != nil || n < 3 {
		return nil
	}
	syscall.CloseOnExec(n)
	var st syscall.Stat_t
	if syscall.Fstat(n, &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFIFO {
		return nil
	}
	defer syscall.Close(n)
	if syscall.SetNonblock(n, true) != nil {
		return nil
	}
	buf := make([]byte, want+1)
	k, err := syscall.Read(n, buf)
	if err != nil || k != want {
		zero(buf)
		return nil
	}
	return buf[:want]
}

// inheritFD clears close-on-exec on fd, so it crosses the exec that follows.
func inheritFD(fd int) error {
	_, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, 0)
	return err
}
