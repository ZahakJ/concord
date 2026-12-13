//go:build !windows

package pathpick

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// mountRoots are where data disks are mounted on this machine. Asked on
// every call; nothing here touches a disk beyond the stat that follows.
func mountRoots() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"/Volumes"}
	case "android", "ios":
		return nil
	}
	out := []string{"/mnt", "/media"}
	if u := os.Getenv("USER"); u != "" && !strings.ContainsAny(u, `/\`) {
		out = append(out, filepath.Join("/run/media", u))
	}
	return out
}
