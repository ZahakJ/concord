//go:build !windows

package bridge

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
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
	// After a self-update the running image was RENAMED to <exe>.old, and
	// /proc/self/exe faithfully reports that. The fresh binary lives at the
	// original path — exec that, not our own parked corpse.
	exe = strings.TrimSuffix(exe, ".old")
	time.AfterFunc(400*time.Millisecond, func() {
		env := b.carryToken(os.Environ())
		b.Close() // flush/close the store cleanly before the image swap
		_ = syscall.Exec(exe, os.Args, env)
		os.Exit(0) // exec failed; exit so a supervisor/user can restart
	})
	return nil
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
func (b *Bridge) carryToken(env []string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, TokenFDEnv+"=") {
			out = append(out, kv)
		}
	}
	if b.CarryToken == nil {
		return out
	}
	tok := b.CarryToken()
	if tok == "" {
		return out
	}
	var p [2]int
	// syscall.Pipe leaves both ends without close-on-exec; the write end is
	// closed here, the read end is the one that crosses the exec.
	if err := syscall.Pipe(p[:]); err != nil {
		return out
	}
	_, err := syscall.Write(p[1], []byte(tok))
	syscall.Close(p[1])
	if err != nil {
		syscall.Close(p[0])
		return out
	}
	return append(out, TokenFDEnv+"="+strconv.Itoa(p[0]))
}
