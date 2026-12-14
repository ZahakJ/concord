//go:build !windows

package bridge

import (
	"context"
	"os"
	"strconv"
	"syscall"
	"testing"

	appsvc "github.com/ZahakJ/concord/internal/app"
)

// hand puts p in a pipe named by UnlockFDEnv, as restartInPlace does for the
// image it execs.
func hand(t *testing.T, p []byte) {
	t.Helper()
	env, fd := carryBytes(nil, UnlockFDEnv, p)
	if fd < 0 || len(env) != 1 {
		t.Fatalf("carryBytes: fd %d env %v", fd, env)
	}
	t.Setenv(UnlockFDEnv, strconv.Itoa(fd))
}

func slotOnDisk(t *testing.T) []byte {
	t.Helper()
	dir, err := appsvc.DataDir()
	if err != nil {
		t.Fatal(err)
	}
	return appsvc.DeviceSlotID(dir)
}

// The restart's whole point: the node the page comes back to is unlocked, and
// nothing that could unlock it again is left on disk.
func TestAnUnlockCrossesTheRestart(t *testing.T) {
	b := slotBridge(t)
	p := b.prepareUnlockCarry()
	if len(p) != carryLen {
		t.Fatalf("nothing to carry from an unlocked node: %d bytes", len(p))
	}
	if slotOnDisk(t) == nil {
		t.Fatal("no one-time slot was sealed")
	}
	b.Close() // the outgoing process

	b2 := New(context.Background())
	t.Cleanup(b2.Close)
	hand(t, p)
	if !b2.ClaimCarriedUnlock() {
		t.Fatal("the carried unlock was not claimed")
	}
	if !b2.SessionState().Unlocked {
		t.Fatal("the restarted node is locked")
	}
	if slotOnDisk(t) != nil {
		t.Fatal("the one-time slot outlived its use")
	}
	if os.Getenv(UnlockFDEnv) != "" {
		t.Fatal("the descriptor is still named in the environment")
	}
	// Claimed once: nothing left to claim again.
	if b2.ClaimCarriedUnlock() {
		t.Fatal("claimed twice")
	}
}

// A wrong secret opens nothing, and the slot it was meant for goes at the
// next passphrase unlock.
func TestABentCarryLandsOnTheUnlockPage(t *testing.T) {
	b := slotBridge(t)
	p := b.prepareUnlockCarry()
	b.Close()
	p[len(p)-1] ^= 1

	b2 := New(context.Background())
	t.Cleanup(b2.Close)
	hand(t, p)
	if b2.ClaimCarriedUnlock() || b2.SessionState().Unlocked {
		t.Fatal("a bent secret unlocked the node")
	}
	if slotOnDisk(t) == nil {
		t.Fatal("test premise: the unclaimed slot is still there")
	}
	if err := b2.Login("ada-pass-1"); err != nil {
		t.Fatal(err)
	}
	if slotOnDisk(t) != nil {
		t.Fatal("the stray slot survived a passphrase unlock")
	}
}

// Locked: nothing is sealed, nothing is carried.
func TestALockedNodeCarriesNothing(t *testing.T) {
	b := slotBridge(t)
	if err := b.Logout(); err != nil {
		t.Fatal(err)
	}
	if p := b.prepareUnlockCarry(); p != nil {
		t.Fatal("a locked node carried an unlock")
	}
	if slotOnDisk(t) != nil {
		t.Fatal("a locked node sealed a slot")
	}
}

// Only a pipe is read: a descriptor number pointing at anything else is left
// alone.
func TestTheCarryReadsOnlyAPipe(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "x")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.Write(make([]byte, carryLen))
	f.Seek(0, 0)
	t.Setenv(UnlockFDEnv, strconv.Itoa(int(f.Fd())))
	if p := readCarried(UnlockFDEnv, carryLen); p != nil {
		t.Fatal("read a regular file as a carried unlock")
	}
	if err := syscall.Fstat(int(f.Fd()), &syscall.Stat_t{}); err != nil {
		t.Fatal("closed a descriptor that was not its pipe")
	}
}

// A restart into an older build (Back to stable) carries nothing: that image
// may not read the pipe, and would hand it to its children.
func TestNoCarryIntoAnOlderBuild(t *testing.T) {
	b := slotBridge(t)
	installedOlder.Store(true)
	t.Cleanup(func() { installedOlder.Store(false) })
	if p := b.prepareUnlockCarry(); p != nil {
		t.Fatal("an unlock was carried into an older build")
	}
	if slotOnDisk(t) != nil {
		t.Fatal("a slot was sealed for an older build")
	}
}
