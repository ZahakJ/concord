//go:build windows

package pathpick

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// mountRoots are the local drives other than the system drive (where the
// home is the root). Read from the drive bitmask and each drive's type, so
// no letter is probed with a stat and a mapped network drive, which could
// hang the call or open an SMB connection, is never a root.
func mountRoots() []string {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	sys := strings.ToUpper(strings.TrimSuffix(os.Getenv("SystemDrive"), `\`))
	var out []string
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		d := string(rune('A'+i)) + ":"
		if d == sys {
			continue
		}
		p, err := windows.UTF16PtrFromString(d + `\`)
		if err != nil {
			continue
		}
		switch windows.GetDriveType(p) {
		case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE:
			out = append(out, d+`\`)
		}
	}
	return out
}
