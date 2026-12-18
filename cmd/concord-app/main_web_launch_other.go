//go:build !wails && !unix

package main

import "os"

// Off unix (Windows) a directory has no owner uid or mode bits to check, and
// XDG_RUNTIME_DIR is rarely set. Windows 10 and later serve unix sockets, so
// the launch socket lives under the user's own %LOCALAPPDATA%\Concord, whose
// access list, inherited from the profile, lets in only this user, SYSTEM and
// the administrators. That is what lets a second process started for a
// concord://join link hand it to the running one (PERSONAL-INVITES 4.3).
// Where it goes, and the checks, are internal/launchsock's.

// restrictMode does nothing here: Windows mode bits are only a read-only
// flag, and access is the inherited access list's.
func restrictMode(string, os.FileMode) error { return nil }
