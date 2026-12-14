package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDesktopInstanceIDPerProfile(t *testing.T) {
	a, b := desktopInstanceID("/home/x/.config/concord"), desktopInstanceID("/tmp/other")
	if a == b || a != desktopInstanceID("/home/x/.config/concord/") {
		t.Fatalf("ids %q %q", a, b)
	}
}

func TestSecondLaunchLink(t *testing.T) {
	if l := secondLaunchLink([]string{"concord://join?c=CP1x"}); l != "concord://join?c=CP1x" {
		t.Fatalf("a link alone: %q", l)
	}
	for _, args := range [][]string{nil, {"--uninstall"}, {"concord://join?c=CP1x", "--uninstall"}} {
		if l := secondLaunchLink(args); l != "" {
			t.Errorf("%q gave %q", args, l)
		}
	}
}

// An install home reached through a symlink (a data directory moved to
// another disk, say) is still the install home: comparing the running
// binary's resolved path with the unresolved target made every launch copy
// itself over itself and start another, without end.
func TestRunningFromInstallHomeThroughASymlink(t *testing.T) {
	// The installer resolves the running binary's path, so the test starts
	// from a resolved directory too (TMPDIR may itself be a link).
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "share")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	exe := filepath.Join(real, "concord", "concord")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !runningFromInstallHome(exe, filepath.Join(link, "concord", "concord")) {
		t.Fatal("the install home through a symlink was taken for somewhere else")
	}
	if runningFromInstallHome(exe, filepath.Join(t.TempDir(), "concord")) {
		t.Fatal("another directory was taken for the install home")
	}
}
