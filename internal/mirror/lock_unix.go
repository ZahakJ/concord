//go:build !windows

package mirror

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

const lockOpenFlags = unix.O_NOFOLLOW

// tryLock takes an exclusive flock on f without blocking: false when another
// open file holds it. The kernel drops it when the holder dies.
func tryLock(f *os.File) (bool, error) {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, unix.EWOULDBLOCK), errors.Is(err, unix.EINTR):
		return false, nil
	}
	return false, err
}

func unlock(f *os.File) { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN) }
