//go:build !wails

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Review 31 L2. Go reports every Windows directory as 0777, so a mode check
// there refuses every socket directory; it is a unix check. On unix a
// directory others may enter is still refused.
func TestLaunchDirModeIsAUnixCheck(t *testing.T) {
	if !launchDirPrivateOn("windows", os.ModeDir|0o777) {
		t.Fatal("a Windows directory refused for mode bits it always reports")
	}
	if launchDirPrivateOn("linux", os.ModeDir|0o755) {
		t.Fatal("a unix directory others may enter was accepted")
	}
	if !launchDirPrivateOn("linux", os.ModeDir|0o700) {
		t.Fatal("an owner-only unix directory was refused")
	}
}

// Review 31 L2. On Windows the launch directory must lie inside the user's
// profile and be what it says, not a link to somewhere else, since nothing
// there repeats the unix ownership checks.
func TestLaunchDirInsideTheProfile(t *testing.T) {
	profile, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(profile, "AppData", "Local", "Concord")
	if err := os.MkdirAll(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := checkProfileDir(inside, profile); err != nil {
		t.Fatalf("a directory inside the profile: %v", err)
	}
	elsewhere, _ := filepath.EvalSymlinks(t.TempDir())
	if err := checkProfileDir(elsewhere, profile); err == nil {
		t.Fatal("a directory outside the profile was accepted")
	}
	link := filepath.Join(profile, "AppData", "Local", "Linked")
	if err := os.Symlink(elsewhere, link); err != nil {
		t.Skip(err)
	}
	if err := checkProfileDir(link, profile); err == nil {
		t.Fatal("a link inside the profile pointing elsewhere was accepted")
	}
	if err := checkProfileDir(profile+"-other", profile); err == nil {
		t.Fatal("a sibling whose name starts like the profile was accepted")
	}
}
