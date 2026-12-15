package bridge

import (
	"bytes"
	"crypto/rand"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/identity"
)

// Staying unlocked across a restart (an update's "Restart now", or Restart
// Concord) on the desktop and browser builds.
//
// The core never keeps the passphrase, so a restarted process came up locked:
// whoever was using the app had to type it again, and a node restarted from
// afar stayed locked, unreachable, until somebody did. Writing the passphrase
// or a key to disk to get round that is out of the question.
//
// Instead the outgoing process seals a one-time keystore slot under a fresh
// random secret U (the same slot mechanism as fingerprint unlock, which these
// builds do not otherwise use), and hands the slot id and U to the incoming
// image over a pipe that crosses exactly the one exec into the binary at the
// executable's path, and only when that is this build or the one it just
// verified and installed (carryTarget; restart_unix.go). U
// exists only in the two processes' memory and the pipe between them. The new
// process opens the keystore with it and removes the slot at once. If anything
// goes wrong on the way, U is gone with the pipe, the sealed slot on disk opens
// for nobody, and the next passphrase unlock removes it; the user sees the
// unlock page, with a line saying why (the page's side).
//
// Windows restarts by starting a new process rather than exec, with no pipe to
// hand over; there the restart lands on the unlock page.

// UnlockFDEnv names the descriptor a restarted build reads the carried unlock
// from.
const UnlockFDEnv = "CONCORD_UNLOCK_FD"

const (
	carrySlotLen   = identity.DeviceSlotIDSize
	carrySecretLen = identity.DeviceSecretSize
	carryLen       = carrySlotLen + carrySecretLen
)

var errNoCarry = errors.New("bridge: no unlock carried across the restart")

// installedOlder is set when this process installed a build older than
// itself (Back to stable). The image a restart then execs may predate the
// handoff: it would never read the pipe, and would leave the secret in a
// descriptor its own children inherit. So nothing is carried to it.
var installedOlder atomic.Bool

// The image a restart may hand the unlock to.
//
// The restart execs whatever file is at the executable's path, and the secret
// in the pipe opens the keystore. So it goes only to an image this process
// can answer for: the one it is running, or the build it verified and put
// there itself (installBinary). Anything else at that path, such as an older
// build copied back by hand from .bak, a package manager's replacement, or a
// file somebody else put there, gets no unlock and lands on the unlock page.
// An older build would not read the pipe at all: the secret would sit in a
// descriptor every child of that process inherits, and the slot it opens
// would stay in the keystore, since that build does not know to remove it.
//
// This narrows the window to the instant between the check and the exec. A
// program already running as the same user can still win that race, and can
// read the pipe through /proc as well; nothing here is a defence against it,
// as nothing in a passphrase prompt is.

// installedImage is the file this process installed at the executable's
// path, as it was the moment after the swap.
var installedImage struct {
	sync.Mutex
	fi os.FileInfo
}

// noteInstalledImage records the build just swapped in at exe.
func noteInstalledImage(exe string) {
	fi, err := os.Stat(exe)
	installedImage.Lock()
	defer installedImage.Unlock()
	if err != nil {
		installedImage.fi = nil
		return
	}
	installedImage.fi = fi
}

// bootImage is the file at the executable's path when the process started:
// the running image, where the system cannot be asked for it directly.
var bootImage, bootImageErr = func() (os.FileInfo, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return os.Stat(exe)
}()

// runningImage is the file this process is executing. A variable for tests.
var runningImage = func() (os.FileInfo, error) {
	// Linux answers for the image itself, wherever it has been renamed to.
	if fi, err := os.Stat("/proc/self/exe"); err == nil {
		return fi, nil
	}
	return bootImage, bootImageErr
}

// sameImage reports whether a and b are one file with one content, as far as
// its metadata tells.
func sameImage(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// carryTarget reports whether the file at exe is an image the unlock may be
// handed to.
func carryTarget(exe string) bool {
	fi, err := os.Stat(exe)
	if err != nil {
		return false
	}
	if run, err := runningImage(); err == nil && sameImage(fi, run) {
		return true
	}
	installedImage.Lock()
	defer installedImage.Unlock()
	return sameImage(fi, installedImage.fi)
}

// carriesUnlock reports whether this build may carry its unlock across a
// restart: not on the phones, where the device slot is fingerprint unlock's
// and must never be borrowed.
func carriesUnlock() bool { return updateGOOS != "android" && updateGOOS != "ios" }

// prepareUnlockCarry seals the one-time slot and returns slot id || U, or nil
// when there is nothing to carry (locked, behind the gate, a slot already
// there, or a phone). Called by the outgoing process, before it closes.
func (b *Bridge) prepareUnlockCarry() []byte {
	if !carriesUnlock() || installedOlder.Load() {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.svc == nil || b.gated.Load() {
		return nil
	}
	dir, err := appsvc.DataDir()
	if err != nil || appsvc.DeviceSlotID(dir) != nil {
		return nil
	}
	p := make([]byte, carryLen)
	if _, err := rand.Read(p); err != nil {
		return nil
	}
	// The slot's id (never its secret) is noted beside the keystore first, so
	// a slot that is never claimed is known for what it is and removed at the
	// next passphrase unlock, and no other slot ever is.
	if os.WriteFile(filepath.Join(dir, restartSlotFile), p[:carrySlotLen], 0o600) != nil {
		zero(p)
		return nil
	}
	if err := b.svc.AddDeviceSlot(p[:carrySlotLen], append([]byte(nil), p[carrySlotLen:]...)); err != nil {
		os.Remove(filepath.Join(dir, restartSlotFile))
		zero(p)
		return nil
	}
	return p
}

// claimUnlockCarry opens the session with what the outgoing process carried
// and removes the one-time slot. p is zeroed.
func (b *Bridge) claimUnlockCarry(p []byte) error {
	defer zero(p)
	if !carriesUnlock() || len(p) != carryLen {
		return errNoCarry
	}
	slot := append([]byte(nil), p[:carrySlotLen]...)
	u := append([]byte(nil), p[carrySlotLen:]...)
	defer zero(u)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.svc != nil {
		return nil
	}
	dir, err := appsvc.DataDir()
	if err != nil {
		return err
	}
	if !bytes.Equal(appsvc.DeviceSlotID(dir), slot) {
		return errNoCarry
	}
	if err := b.startLocked(appsvc.Config{DataDir: dir, DeviceSlotID: slot, DeviceSecret: u}); err != nil {
		return err
	}
	if err := b.svc.RemoveDeviceSlot(slot); err != nil {
		log.Printf("concord: could not remove the restart's one-time unlock slot: %v", err)
		return nil
	}
	os.Remove(filepath.Join(dir, restartSlotFile))
	return nil
}

// restartSlotFile notes the id of a restart's one-time slot while it exists.
const restartSlotFile = "restart-slot"

// dropStraySlotLocked removes the one-time slot of a restart that did not
// complete: only the slot whose id restartSlotFile names, never another.
// Called after a passphrase unlock, holding b.mu.
func (b *Bridge) dropStraySlotLocked() {
	if b.svc == nil {
		return
	}
	dir, err := appsvc.DataDir()
	if err != nil {
		return
	}
	noted, err := os.ReadFile(filepath.Join(dir, restartSlotFile))
	if err != nil {
		return
	}
	if slot := appsvc.DeviceSlotID(dir); slot != nil && bytes.Equal(slot, noted) {
		if err := b.svc.RemoveDeviceSlot(slot); err != nil {
			log.Printf("concord: could not remove a leftover restart unlock slot: %v", err)
			return
		}
	}
	os.Remove(filepath.Join(dir, restartSlotFile))
}
