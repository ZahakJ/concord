//go:build unix

package launchsock

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

// shortRun is a runtime directory short enough for a unix socket's path.
func shortRun(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "ls")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

// withSocket makes <run>/concord and a listening socket for addr in it.
func withSocket(t *testing.T, run, addr string) string {
	t.Helper()
	dir := filepath.Join(run, "concord")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "launch-"+AddrName(addr)+".sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return sock
}

// The client makes the checks the launcher always made: it reaches a socket
// only in a runtime directory and a launch directory this user owns and
// nobody else may enter, and only a socket this user owns.
func TestClientFindsOnlyThisUsersSocket(t *testing.T) {
	const addr = "127.0.0.1:8787"
	run := shortRun(t)
	withSocket(t, run, addr)
	if _, ok := Client(run, addr); !ok {
		t.Fatal("this user's own socket was not found")
	}
	if _, ok := Client(run, "unix:/x.sock"); ok {
		t.Fatal("a unix-socket listener has no launch socket")
	}
	if _, ok := Client(run, "127.0.0.1:9999"); ok {
		t.Fatal("found a socket for an address nothing serves")
	}

	t.Run("group-writable runtime dir", func(t *testing.T) {
		run := shortRun(t)
		withSocket(t, run, addr)
		if err := os.Chmod(run, 0o770); err != nil {
			t.Fatal(err)
		}
		if _, ok := Client(run, addr); ok {
			t.Fatal("reached through a runtime directory others may write")
		}
	})
	t.Run("launch dir others may enter", func(t *testing.T) {
		run := shortRun(t)
		withSocket(t, run, addr)
		if err := os.Chmod(filepath.Join(run, "concord"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, ok := Client(run, addr); ok {
			t.Fatal("reached through a launch directory others may enter")
		}
	})
	t.Run("another user's runtime dir", func(t *testing.T) {
		run := shortRun(t)
		withSocket(t, run, addr)
		me := RuntimeOwnerUID
		RuntimeOwnerUID = func() int { return os.Getuid() + 1 }
		defer func() { RuntimeOwnerUID = me }()
		if _, ok := Client(run, addr); ok {
			t.Fatal("reached through another user's runtime directory")
		}
	})
	t.Run("another user's socket", func(t *testing.T) {
		run := shortRun(t)
		withSocket(t, run, addr)
		me := OwnerUID
		OwnerUID = func() int { return os.Getuid() + 1 }
		defer func() { OwnerUID = me }()
		if _, ok := Client(run, addr); ok {
			t.Fatal("reached another user's launch directory and socket")
		}
	})
	t.Run("a link for the launch dir", func(t *testing.T) {
		run, target := shortRun(t), shortRun(t)
		withSocket(t, target, addr)
		if err := os.Symlink(filepath.Join(target, "concord"), filepath.Join(run, "concord")); err != nil {
			t.Fatal(err)
		}
		if _, ok := Client(run, addr); ok {
			t.Fatal("followed a link planted as the launch directory")
		}
	})
	t.Run("not a socket", func(t *testing.T) {
		run := shortRun(t)
		if err := os.Mkdir(filepath.Join(run, "concord"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(run, "concord", "launch-"+AddrName(addr)+".sock"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok := Client(run, addr); ok {
			t.Fatal("took a regular file for the socket")
		}
	})
}
