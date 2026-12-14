package launchsock

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

// No test reaches the developer's live session through a launch socket: the
// runtime directory the test binary inherited, and /run/user/<uid>, are
// refused under go test however a test arrives at them.
func TestTheLiveRuntimeDirIsUnreachableUnderTest(t *testing.T) {
	live := []string{filepath.Join("/run/user", strconv.Itoa(os.Getuid()))}
	if startRunDir != "" {
		live = append(live, startRunDir)
	}
	if runtime.GOOS == "windows" {
		live = live[1:]
	}
	for _, d := range live {
		if !RefusedUnderTest(d) {
			t.Errorf("%s is reachable under test", d)
		}
		t.Setenv("XDG_RUNTIME_DIR", d)
		if got := RunDir(); got != "" {
			t.Errorf("RunDir gave the live %s under test", got)
		}
		if _, ok := Client(d, "127.0.0.1:8787"); ok {
			t.Errorf("a client for the live %s under test", d)
		}
	}
	own := t.TempDir()
	if RefusedUnderTest(own) {
		t.Fatal("a test's own runtime directory was refused")
	}
}
