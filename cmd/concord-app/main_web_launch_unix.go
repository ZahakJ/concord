//go:build !wails && unix

package main

import "os"

// restrictMode sets the owner-only modes the launch socket relies on.
func restrictMode(path string, mode os.FileMode) error { return os.Chmod(path, mode) }
