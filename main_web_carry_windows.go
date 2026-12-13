//go:build !wails && windows

package main

// carriedToken: a Windows restart is a new process, not an exec, and carries
// nothing (internal/bridge/restart_windows.go).
func carriedToken() (token, label string) { return "", "" }
