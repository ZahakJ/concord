package mirror

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// lockName is the bridge's lock file in its data directory.
const lockName = "bridge.lock"

// LockDir claims a bridge data directory for this process (reviews 21 and
// 22). The claim is an exclusive lock on the open lock file, which the
// kernel drops when the process dies, however it dies: no pid is ever
// judged alive or dead, so neither a reused pid nor a container's fixed one
// can make a stale lock look live, and two starts cannot both win.
//
// The file also names the host, the process and the directory it was taken
// in. A copy of the directory carries that line; when it names another
// directory on this host whose lock is held, the original is running and
// the copy refuses. A lock naming another host is not this machine's to
// judge: a copy carried to another machine is caught only by the status
// guard (1.3). release drops the lock.
func LockDir(dir string) (release func(), err error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(abs, lockName)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|lockOpenFlags, 0o600)
	if err != nil {
		return nil, err
	}
	ok, err := tryLock(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	if !ok {
		host, pid, _ := parseLock(readAll(f))
		f.Close()
		return nil, fmt.Errorf("%w on %s (process %d; lock %s)", ErrSecondInstance, host, pid, path)
	}
	host, pid, orig := parseLock(readAll(f))
	if host == hostName() && orig != "" && orig != path && heldElsewhere(orig) {
		unlock(f)
		f.Close()
		return nil, fmt.Errorf("%w: this directory is a copy of %s, where process %d runs the bridge", ErrSecondInstance, filepath.Dir(orig), pid)
	}
	line := fmt.Sprintf("%s\n%d\n%s\n", hostName(), os.Getpid(), path)
	if err := f.Truncate(0); err == nil {
		_, _ = f.WriteAt([]byte(line), 0)
	}
	return func() {
		unlock(f)
		f.Close()
	}, nil
}

// heldElsewhere reports whether the lock file at path is held now.
func heldElsewhere(path string) bool {
	g, err := os.OpenFile(path, os.O_RDWR|lockOpenFlags, 0)
	if err != nil {
		return false // gone: nothing runs there
	}
	defer g.Close()
	ok, err := tryLock(g)
	if err != nil {
		return false
	}
	if ok {
		unlock(g)
		return false
	}
	return true
}

func readAll(f *os.File) []byte {
	b, _ := io.ReadAll(io.NewSectionReader(f, 0, 4096))
	return b
}

func parseLock(b []byte) (host string, pid int, path string) {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) < 2 {
		return "", 0, ""
	}
	pid, _ = strconv.Atoi(strings.TrimSpace(lines[1]))
	if len(lines) >= 3 {
		path = strings.TrimSpace(lines[2])
	}
	return strings.TrimSpace(lines[0]), pid, path
}

func hostName() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "unknown"
	}
	return h
}
