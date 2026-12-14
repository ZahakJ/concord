//go:build !wails && !unix

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// Off unix (Windows) a directory has no owner uid or mode bits to check, and
// XDG_RUNTIME_DIR is rarely set. Windows 10 and later serve unix sockets, so
// the launch socket lives under the user's own %LOCALAPPDATA%\Concord, whose
// access list, inherited from the profile, lets in only this user, SYSTEM and
// the administrators. That is what lets a second process started for a
// concord://join link hand it to the running one (PERSONAL-INVITES 4.3).

// launchRunDir is where the launch socket's directory goes.
func launchRunDir() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return d
	}
	if runtime.GOOS != "windows" {
		return ""
	}
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return ""
	}
	d := filepath.Join(base, "Concord")
	if err := os.MkdirAll(d, 0o700); err != nil {
		return ""
	}
	return d
}

// restrictMode does nothing here: Windows mode bits are only a read-only
// flag, and access is the inherited access list's.
func restrictMode(string, os.FileMode) error { return nil }

func checkRuntimeDir(dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("XDG_RUNTIME_DIR %s is not a directory", dir)
	}
	if runtime.GOOS == "windows" {
		home, _ := os.UserHomeDir()
		return checkProfileDir(dir, home)
	}
	return nil
}

func ownedBy(os.FileInfo, int) bool { return true }
