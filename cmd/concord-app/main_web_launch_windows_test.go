//go:build !wails && windows

package main

import (
	"path/filepath"
	"testing"
)

// On Windows the launch socket lives under %LOCALAPPDATA%\Concord, and a
// second process started for a concord://join link hands the link to the
// running one through it, as on Linux.
func TestWindowsJoinLinkReachesTheRunningInstance(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("LOCALAPPDATA", base)
	run := launchRunDir()
	if run != filepath.Join(base, "Concord") {
		t.Fatalf("launch directory %q", run)
	}
	_, stop, err := serveLaunchSocket(run, "127.0.0.1:8787", func() string { return "ab" })
	if err != nil {
		t.Fatalf("serve: %v", err)
	}
	defer stop()
	var got string
	prev := holdJoinLink
	holdJoinLink = func(link string) { got = link }
	t.Cleanup(func() { holdJoinLink = prev })
	if !sendJoinRunning(run, "127.0.0.1:8787", "concord://join?c=CP1abc") || got != "concord://join?c=CP1abc" {
		t.Fatalf("the running instance got %q", got)
	}
}
