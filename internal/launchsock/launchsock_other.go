//go:build !unix

package launchsock

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// RunDir is where the launch socket's directory goes.
func RunDir() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		if RefusedUnderTest(d) {
			return ""
		}
		return d
	}
	if runtime.GOOS != "windows" {
		return ""
	}
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return ""
	}
	d := filepath.Join(base, "Concord")
	if RefusedUnderTest(d) {
		return ""
	}
	if err := os.MkdirAll(d, 0o700); err != nil {
		return ""
	}
	return d
}

func CheckRuntimeDir(dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("XDG_RUNTIME_DIR %s is not a directory", dir)
	}
	if runtime.GOOS == "windows" {
		home, _ := os.UserHomeDir()
		return CheckProfileDir(dir, home)
	}
	return nil
}

func OwnedBy(os.FileInfo, int) bool { return true }
