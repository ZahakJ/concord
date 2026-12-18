//go:build !wails

package main

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSocketPath(t *testing.T) {
	if p, ok := socketPath("unix:/run/x/concord.sock"); !ok || p != "/run/x/concord.sock" {
		t.Fatalf("got %q %v", p, ok)
	}
	if _, ok := socketPath("127.0.0.1:8787"); ok {
		t.Fatal("tcp address taken for a socket")
	}
}

func TestStaleSocketIsReplacedLiveOneIsNot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "c.sock")

	// Stale: a socket file nobody listens on (a crashed process's leftover).
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	l.Close()
	if _, err := os.Lstat(path); err != nil {
		t.Fatal("setup: stale socket missing")
	}
	ln, err := listenOnce("unix:" + path)
	if err != nil {
		t.Fatalf("stale socket not cleared: %v", err)
	}

	// Live: a second instance must not steal the first one's socket.
	if _, err := listenOnce("unix:" + path); err == nil || !strings.Contains(err.Error(), "already listening") {
		t.Fatalf("second bind over a live socket: %v", err)
	}
	ln.Close()

	// Not a socket: never removed.
	reg := filepath.Join(dir, "file")
	os.WriteFile(reg, []byte("keep"), 0o600)
	if _, err := listenOnce("unix:" + reg); err == nil {
		t.Fatal("bound over a regular file")
	}
	if b, _ := os.ReadFile(reg); string(b) != "keep" {
		t.Fatal("regular file was touched")
	}
}

func TestPassphraseFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "pass")
	os.WriteFile(p, []byte(" spaced pass \n"), 0o600)
	if s, err := readPassphraseFile(p); err != nil || s != " spaced pass " {
		t.Fatalf("got %q %v", s, err)
	}
	os.WriteFile(p, []byte("x"), 0o600)
	os.Chmod(p, 0o640)
	if _, err := readPassphraseFile(p); err == nil {
		t.Fatal("group-readable passphrase accepted")
	}
	os.Chmod(p, 0o400) // systemd credentials arrive 0400
	if s, err := readPassphraseFile(p); err != nil || s != "x" {
		t.Fatalf("0400 file: %q %v", s, err)
	}
	e := filepath.Join(dir, "empty")
	os.WriteFile(e, []byte("\n"), 0o600)
	if _, err := readPassphraseFile(e); err == nil {
		t.Fatal("empty passphrase accepted")
	}
}

// A pinned key under 32 bytes is refused at start: guessable, and /hello
// will not answer for it, so a tab that lost the core could never come back.
func TestShortPinIsRefused(t *testing.T) {
	for tok, refused := range map[string]bool{"": false, "dev": true, strings.Repeat("k", 31): true, strings.Repeat("k", 32): false} {
		if got := shortPin(tok) != ""; got != refused {
			t.Errorf("a pin of %d bytes: refused %v, want %v", len(tok), got, refused)
		}
	}
}
