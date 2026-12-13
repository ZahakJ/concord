//go:build !unix

package main

import "os"

// oNoFollow: no such flag here. The temporary name is random and created
// with O_EXCL, which is what keeps a planted file from being written through.
const oNoFollow = 0

// ownedByUs: file ownership is not a uid here; the directory's ACL is the
// operator's to keep.
func ownedByUs(os.FileInfo) bool { return true }
