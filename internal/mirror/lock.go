package mirror

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// lockName is the bridge's lock file in its data directory.
const lockName = "bridge.lock"

// LockDir claims a bridge data directory for this process (review 21, E2).
// The lock file holds this host's name and this process's id. A start that
// finds the file naming a live process on this host refuses, which covers a
// second start in the same directory and a copy of the directory made while
// the bridge runs. A lock naming another host is not this machine's to
// judge: a copy carried to another machine is caught only by the status
// guard (1.3), twelve minutes at worst. release removes the file if it is
// still this process's.
func LockDir(dir string) (release func(), err error) {
	path := filepath.Join(dir, lockName)
	host := hostName()
	mine := []byte(fmt.Sprintf("%s\n%d\n", host, os.Getpid()))
	for range 2 {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_, werr := f.Write(mine)
			if cerr := f.Close(); werr == nil {
				werr = cerr
			}
			if werr != nil {
				_ = os.Remove(path)
				return nil, werr
			}
			return func() {
				if b, err := os.ReadFile(path); err == nil && bytes.Equal(b, mine) {
					_ = os.Remove(path)
				}
			}, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		b, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		h, pid := parseLock(b)
		if h == host && pid > 0 && alive(pid) {
			return nil, fmt.Errorf("%w on this machine (process %d; lock %s)", ErrSecondInstance, pid, path)
		}
		// Stale, another machine's, or unreadable: taken over.
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("%w: the lock %s is being taken by another start", ErrSecondInstance, path)
}

func parseLock(b []byte) (host string, pid int) {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 {
		return "", 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(lines[1]))
	if err != nil {
		return "", 0
	}
	return strings.TrimSpace(lines[0]), n
}

func hostName() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "unknown"
	}
	return h
}

// alive reports whether a process with this id exists.
func alive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		_ = p.Release()
		return true // FindProcess opened it: it exists
	}
	err = p.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}
