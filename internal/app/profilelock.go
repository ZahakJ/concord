package app

import (
	"errors"
	"os"
	"path/filepath"
)

// The profile lock: every Service holds a shared lock on profile.lock in
// its data directory for as long as it runs, and a command that must not
// run beside the app (concord invites, which writes the guild's link table
// and its group from a second copy of the profile's state; review 28) takes
// it exclusively first and refuses when it cannot. A Service the exclusive
// holder starts itself finds the lock taken and runs on: the exclusive
// holder is the one process on the profile then. The file is never removed,
// so two processes never lock two different files.

// ErrProfileInUse: the app, or another command, has the profile open.
var ErrProfileInUse = errors.New("Concord is running; use the Migration page, or quit it first")

const profileLockName = "profile.lock"

func openProfileLock(dataDir string) (*os.File, error) {
	return os.OpenFile(filepath.Join(dataDir, profileLockName), os.O_RDWR|os.O_CREATE|profileLockOpenFlags, 0o600)
}

// LockProfile takes the profile exclusively for a command that must be the
// only process on it. It fails with ErrProfileInUse while anything else
// holds it.
func LockProfile(dataDir string) (release func(), err error) {
	f, err := openProfileLock(dataDir)
	if err != nil {
		return nil, err
	}
	ok, err := tryLockProfile(f, true)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !ok {
		_ = f.Close()
		return nil, ErrProfileInUse
	}
	return func() { unlockProfile(f); _ = f.Close() }, nil
}

// holdProfile is a Service's shared hold on its profile, released by Close.
// It never stops a Service from starting: a filesystem that cannot lock, or
// an exclusive holder (which started this Service itself), leaves nothing
// held.
func holdProfile(dataDir string) func() {
	f, err := openProfileLock(dataDir)
	if err != nil {
		return func() {}
	}
	if ok, err := tryLockProfile(f, false); err != nil || !ok {
		_ = f.Close()
		return func() {}
	}
	return func() { unlockProfile(f); _ = f.Close() }
}
