//go:build unix

package app

import (
	"path/filepath"

	"golang.org/x/sys/unix"
)

// diskFree is the bytes free to this user on the filesystem holding path, or
// -1 when it cannot be told.
func diskFree(path string) int64 {
	var st unix.Statfs_t
	if path == "" || unix.Statfs(filepath.Dir(path), &st) != nil {
		return -1
	}
	return int64(st.Bavail) * int64(st.Bsize)
}
