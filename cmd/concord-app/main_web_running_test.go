//go:build !wails && unix

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func shortRunDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "cr") // short whatever TMPDIR says: a socket path fits in about 100 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	_ = os.Chmod(d, 0o700)
	return d
}

// A Concord already on the address hands out a code, and the window opens
// on our own address with it.
func TestOpenRunningAsksTheLaunchSocket(t *testing.T) {
	run := shortRunDir(t)
	code := strings.Repeat("ab", 16)
	_, stop, err := serveLaunchSocket(run, "127.0.0.1:8787", func() string { return code })
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	url, ok := openRunning(run, "127.0.0.1:8787")
	if !ok || url != "http://127.0.0.1:8787/?c="+code {
		t.Fatalf("got %q, %v", url, ok)
	}
	// Another address has no instance.
	if _, ok := openRunning(run, "127.0.0.1:9999"); ok {
		t.Fatal("found an instance on an address nothing listens on")
	}
}

// Nothing to ask, or an answer that is not a code: start normally.
func TestOpenRunningRefuses(t *testing.T) {
	if _, ok := openRunning("", "127.0.0.1:8787"); ok {
		t.Fatal("no runtime directory, yet an instance")
	}
	if _, ok := openRunning(shortRunDir(t), "unix:/tmp/x.sock"); ok {
		t.Fatal("a unix-socket listener has no launch socket to ask")
	}
	run := shortRunDir(t)
	for _, bad := range []string{"", "short", strings.Repeat("Z", 32), "javascript:alert(1)//" + strings.Repeat("a", 11)} {
		answer := bad
		_, stop, err := serveLaunchSocket(run, "127.0.0.1:8787", func() string { return answer })
		if err != nil {
			t.Fatal(err)
		}
		if url, ok := openRunning(run, "127.0.0.1:8787"); ok {
			t.Fatalf("answer %q opened %q", bad, url)
		}
		stop()
	}
	// A launch directory others may enter is not trusted.
	_, stop, err := serveLaunchSocket(run, "127.0.0.1:8787", func() string { return strings.Repeat("a", 32) })
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	_ = os.Chmod(filepath.Join(run, "concord"), 0o755)
	if _, ok := openRunning(run, "127.0.0.1:8787"); ok {
		t.Fatal("trusted a launch directory others may enter")
	}
}

// A second process started for a concord://join link hands the link to the
// running one over the launch socket (PERSONAL-INVITES 4.3).
func TestJoinLinkReachesTheRunningInstance(t *testing.T) {
	run := shortRunDir(t)
	_, stop, err := serveLaunchSocket(run, "127.0.0.1:8787", func() string { return strings.Repeat("ab", 16) })
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	var got string
	prev := holdJoinLink
	holdJoinLink = func(link string) { got = link }
	t.Cleanup(func() { holdJoinLink = prev })
	if !sendJoinRunning(run, "127.0.0.1:8787", "concord://join?c=CP1abc") || got != "concord://join?c=CP1abc" {
		t.Fatalf("the running instance got %q", got)
	}
	if sendJoinRunning(run, "127.0.0.1:9999", "concord://join?c=CP1abc") {
		t.Fatal("handed a link to an address nothing listens on")
	}
}
