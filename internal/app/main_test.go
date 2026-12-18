package app

import (
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// TestMain answers yes on every issuer's link prompt, standing in for the
// person at the issuer in the many tests that link a device to get on with
// something else. Tests about the prompt itself opt their issuer out with
// manualLinkConfirm.
//
// It also keeps every test node on loopback: a Service or link host whose
// test names no listen addresses would otherwise bind 0.0.0.0 and ::.
//
// And it keeps the tests' files in memory where it can. Nearly every test
// opens several SQLite stores, and on a disk most of a test's time went to
// waiting on it (a typical test: 15s with the temp directory on disk, 3s on
// tmpfs, under -race). On Linux the test binary re-executes itself with
// TMPDIR on /dev/shm when that is writable. It has to be a fresh process:
// the SQLite library takes its copy of the environment when the process
// starts, so setting TMPDIR here would move t.TempDir and nothing else.
// CONCORD_TEST_DISK=1 keeps everything where it was.
func TestMain(m *testing.M) {
	testLinkAutoConfirm = true
	testListenAddrs = []string{"/ip4/127.0.0.1/tcp/0", "/ip4/127.0.0.1/udp/0/quic-v1"}
	inMemory()
	code := m.Run()
	if dir := os.Getenv(inMemoryMark); dir != "" && dir == os.Getenv("TMPDIR") {
		_ = os.RemoveAll(dir)
	}
	os.Exit(code)
}

// inMemoryMark names, in the re-executed process, the directory it made.
const inMemoryMark = "CONCORD_TEST_INMEM_DIR"

// inMemory re-executes the test binary with TMPDIR on /dev/shm, once. On
// any failure it returns and the tests run where they are.
func inMemory() {
	if runtime.GOOS != "linux" || os.Getenv("CONCORD_TEST_DISK") == "1" || os.Getenv(inMemoryMark) != "" {
		return
	}
	dir, err := os.MkdirTemp("/dev/shm", "concord-app-test-")
	if err != nil {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		_ = os.RemoveAll(dir)
		return
	}
	// Without the old TMPDIR: the first of two entries is the one read.
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "TMPDIR=") && !strings.HasPrefix(kv, inMemoryMark+"=") {
			env = append(env, kv)
		}
	}
	env = append(env, "TMPDIR="+dir, inMemoryMark+"="+dir)
	err = syscall.Exec(exe, os.Args, env)
	// Only reached when the exec failed.
	_ = os.RemoveAll(dir)
	_ = err
}
