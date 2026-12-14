package version

import (
	"strconv"
	"strings"
)

// Semver is a parsed version: vMAJOR.MINOR.PATCH for a release, or
// vMAJOR.MINOR.PATCH-dev.N (N >= 1) for a dev build. Dev is 0 for a release.
// A dev build sorts below its own release and above the release before it:
// v1.2.0-dev.3 < v1.2.0 < v1.2.1-dev.1.
//
// It is the one ordering the updater (internal/bridge) and both desktop
// installers (install_linux.go, install_windows.go) use, so their downgrade
// guards agree. No other pre-release or build-metadata form is a version:
// it parses to "not a version", which never compares as less than anything,
// so a malformed tag or an unstamped "dev" build never prompts an update.
type Semver struct{ Major, Minor, Patch, Dev int }

// IsDev reports whether v is a dev build.
func (v Semver) IsDev() bool { return v.Dev > 0 }

// Parse reads vX.Y.Z or vX.Y.Z-dev.N (the "v" optional).
func Parse(s string) (Semver, bool) {
	var out Semver
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if core, dev, found := strings.Cut(s, "-"); found {
		n, ok := strings.CutPrefix(dev, "dev.")
		if !ok {
			return Semver{}, false
		}
		d, ok := parseNum(n)
		if !ok || d < 1 {
			return Semver{}, false
		}
		out.Dev = d
		s = core
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return Semver{}, false
	}
	nums := [3]*int{&out.Major, &out.Minor, &out.Patch}
	for i, p := range parts {
		n, ok := parseNum(p)
		if !ok {
			return Semver{}, false
		}
		*nums[i] = n
	}
	return out, true
}

// parseNum takes a plain run of decimal digits, nothing else: no sign, no
// spaces, no "+1" (strconv.Atoi alone would take "+1").
func parseNum(s string) (int, bool) {
	if s == "" || len(s) > 9 {
		return 0, false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

// Less reports whether a sorts below b.
func (a Semver) Less(b Semver) bool {
	for _, d := range [][2]int{{a.Major, b.Major}, {a.Minor, b.Minor}, {a.Patch, b.Patch}} {
		if d[0] != d[1] {
			return d[0] < d[1]
		}
	}
	if a.Dev == b.Dev {
		return false
	}
	if a.Dev == 0 || b.Dev == 0 {
		return b.Dev == 0 // the release is above every dev build of it
	}
	return a.Dev < b.Dev
}

// Less reports whether version a sorts below version b. Anything that does
// not parse is never less, and nothing is less than it.
func Less(a, b string) bool {
	pa, ok1 := Parse(a)
	pb, ok2 := Parse(b)
	return ok1 && ok2 && pa.Less(pb)
}
