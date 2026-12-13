//go:build !unix

package app

// diskFree cannot be told on this platform; the import does not refuse.
func diskFree(string) int64 { return -1 }
