//go:build windows

package bridge

import (
	"os"
	"os/exec"
	"strings"
	"time"
)

// RestartApp relaunches the (freshly updated) executable. Windows has no
// exec(2), so: spawn the new binary detached, then exit — the child retries
// binding until this process has released the port.
//
// The browser build's access token is NOT carried across this restart: the
// pipe that hands it over on Unix (carryToken, restart_unix.go) relies on a
// descriptor surviving exec, and here the new process is a fresh one. It
// mints a new token, so pages open across a restart on Windows need a new
// launch code.
func (b *Bridge) RestartApp() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// After a self-update the running image was renamed to <exe>.bak (<exe>.old
	// before) and the OS reports that name; the fresh binary sits at the original path.
	exe = strings.TrimSuffix(strings.TrimSuffix(exe, ".old"), ".bak")
	time.AfterFunc(400*time.Millisecond, func() {
		b.Close()
		cmd := exec.Command(exe, os.Args[1:]...)
		cmd.Stdout = nil
		cmd.Stderr = nil
		_ = cmd.Start()
		os.Exit(0)
	})
	return nil
}

// ClaimCarriedUnlock: a Windows restart starts a new process with no pipe to
// hand an unlock across (unlockcarry.go), so it lands on the unlock page.
func (b *Bridge) ClaimCarriedUnlock() bool { return false }
