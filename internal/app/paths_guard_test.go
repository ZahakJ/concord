package app

import (
	"errors"
	"path/filepath"
	"testing"
)

// No test reaches the developer's real profile: neither the default
// directory (TestDataDir... covers a missing CONCORD_HOME) nor a CONCORD_HOME
// pointed at it or inside it.
func TestTheRealProfileIsUnreachableUnderTest(t *testing.T) {
	if startConfigDir == "" {
		t.Skip("no user config directory here")
	}
	real := filepath.Join(startConfigDir, appDir)
	for _, d := range []string{real, filepath.Join(real, "sub"), real + "/../" + appDir} {
		t.Setenv("CONCORD_HOME", d)
		if _, err := DataDir(); !errors.Is(err, ErrNoHomeUnderTest) {
			t.Errorf("CONCORD_HOME=%s under test: %v", d, err)
		}
	}
	t.Setenv("CONCORD_HOME", filepath.Join(t.TempDir(), "concord"))
	if _, err := DataDir(); err != nil {
		t.Fatalf("a test's own home: %v", err)
	}
	// A sibling that merely shares the prefix is not the profile.
	t.Setenv("CONCORD_HOME", real+"-not")
	if insideRealProfile(real + "-not") {
		t.Fatal("a sibling directory counted as the real profile")
	}
}
