//go:build !windows

package app

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

const profileLockOpenFlags = unix.O_NOFOLLOW

func tryLockProfile(f *os.File, exclusive bool) (bool, error) {
	how := unix.LOCK_SH
	if exclusive {
		how = unix.LOCK_EX
	}
	err := unix.Flock(int(f.Fd()), how|unix.LOCK_NB)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, unix.EWOULDBLOCK), errors.Is(err, unix.EINTR):
		return false, nil
	}
	return false, err
}

func unlockProfile(f *os.File) { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN) }
