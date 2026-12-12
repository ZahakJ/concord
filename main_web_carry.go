//go:build !wails && !windows

package main

import (
	"encoding/hex"
	"log"
	"os"
	"strconv"
	"strings"
	"syscall"

	"github.com/ZahakJ/concord/internal/bridge"
)

// carriedToken reads the access token a restart handed over on the descriptor
// bridge.TokenFDEnv names, closes it, and drops the variable so nothing this
// process starts inherits it. Anything but a plain hex token is ignored.
func carriedToken() string {
	v := os.Getenv(bridge.TokenFDEnv)
	if v == "" {
		return ""
	}
	_ = os.Unsetenv(bridge.TokenFDEnv)
	n, err := strconv.Atoi(v)
	if err != nil || n < 3 {
		return ""
	}
	// Before anything else, the descriptor is close-on-exec again: it crossed
	// one exec to get here and must not cross another, whatever happens below.
	syscall.CloseOnExec(n)
	// Only a pipe is ever read or closed. The number came from the
	// environment, and it could name anything this process has open.
	var st syscall.Stat_t
	if syscall.Fstat(n, &st) != nil || st.Mode&syscall.S_IFMT != syscall.S_IFIFO {
		return ""
	}
	// One read, never a wait: the token was written whole before the exec, so
	// it is there to read, and reading to the end would hang for as long as
	// anything else held the pipe's other end open.
	defer syscall.Close(n)
	if syscall.SetNonblock(n, true) != nil {
		return ""
	}
	buf := make([]byte, 256)
	k, err := syscall.Read(n, buf)
	if err != nil || k <= 0 {
		return ""
	}
	tok := strings.TrimSpace(string(buf[:k]))
	if len(tok) < 32 {
		return ""
	}
	if _, err := hex.DecodeString(tok); err != nil {
		return ""
	}
	log.Print("concord: access token adopted from the restart")
	return tok
}
