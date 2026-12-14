package main

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"

	"github.com/ZahakJ/concord/internal/cli"
)

// The desktop app is the handler the installers register for concord://
// (install_linux.go, install_windows.go). Opening a link while it runs starts
// a second copy with the link as its only argument; the single-instance lock
// (main_wails.go) passes that copy's arguments to the running one, which
// holds the invite for its page, and the second copy exits. These helpers
// carry no Wails dependency so that they can be tested in the default build.

// desktopInstanceID names the single instance of the app for one profile, so
// two profiles (CONCORD_HOME) run side by side and a link goes to the copy
// using the same profile as a launch from the menu would.
func desktopInstanceID(dataDir string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(dataDir)))
	return "concord_" + hex.EncodeToString(sum[:8])
}

// secondLaunchLink is the concord: link a second launch was started with, or
// "" when it had none or had other arguments beside it.
func secondLaunchLink(args []string) string {
	_, link, err := cli.SplitJoinLink(args)
	if err != nil {
		return ""
	}
	return link
}

// runningFromInstallHome reports whether exe, already resolved, is the
// installed copy at target. The target is resolved too: an install home
// reached through a symlink is still the install home, and comparing the
// two spellings made every launch copy itself over itself and start
// another, without end.
func runningFromInstallHome(exe, target string) bool {
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		target = resolved
	}
	return filepath.Clean(exe) == filepath.Clean(target)
}
