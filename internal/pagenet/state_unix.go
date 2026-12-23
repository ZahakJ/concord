//go:build !windows

package pagenet

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// openState opens the state file for reading, not following a link.
func openState(p string) (*os.File, error) {
	return os.OpenFile(p, os.O_RDONLY|unix.O_NOFOLLOW, 0)
}

// ownedFile checks the open state file: a regular file, no bit for group
// or others, and owned by this process's user (review 3a, L3: the mode
// alone did not say whose it is).
func ownedFile(f *os.File) error {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&0o077 != 0 || int(st.Uid) != os.Getuid() {
		return ErrStateNotOwned
	}
	return nil
}

// lockFile opens (making it, 0600, if need be) and locks path, not
// following a link and without waiting: a lock held by another open file,
// in this process or another, is ErrTokenBusy. The kernel drops the lock
// when the holder dies.
func lockFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EINTR) {
			return nil, ErrTokenBusy
		}
		return nil, err
	}
	return f, nil
}

func unlockFile(f *os.File) {
	_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
	_ = f.Close()
}
