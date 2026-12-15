package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/version"
)

// updateRepo is where releases are published. The app polls its "latest
// release" UNAUTHENTICATED at startup; GitHub's 60 req/hr/IP unauthenticated
// budget is ample for a launch-time check, and an unauthenticated poll means no
// token is ever embedded in a shipped binary.
const updateRepo = "ZahakJ/concord"

// NativeBuild is set by the Wails desktop main. A native build must never be
// offered the zero-dep WEB binary as its update — that silently "upgrades" a
// real windowed app into the browser-served variant (exactly what happened
// when a release shipped without desktop assets). When no desktop asset
// exists, the banner falls back to the release page instead.
var NativeBuild bool

var updateClient = &http.Client{Timeout: 6 * time.Second}

// releaseAPI is the releases endpoint of updateRepo. A variable only so tests
// can point it at a local server.
var releaseAPI = "https://api.github.com/repos/" + updateRepo + "/releases"

// Update channels. Stable is every install's default and is offered releases
// only: GitHub's /releases/latest, which never names a prerelease or a draft.
// Dev also takes prereleases tagged vX.Y.Z-dev.N, published with the same key
// and verified exactly the same way.
const (
	channelStable = "stable"
	channelDev    = "dev"
)

// channelFile is where this device keeps its channel. A variable so tests can
// keep it in a temp dir.
var channelFile = func() (string, error) {
	dir, err := appsvc.DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "update-channel"), nil
}

// The channel file holds the channel word on its first line and, on the
// second, the release the device was running when it joined Dev: the floor
// Back to stable may not go below (review 29, U1). The floor outlives leaving
// Dev, so it is still there when the button is pressed.

// readChannelFile returns the file's two lines, "" for what is missing.
func readChannelFile() (word, floor string) {
	f, err := channelFile()
	if err != nil {
		return "", ""
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return "", ""
	}
	lines := strings.Split(string(b), "\n")
	word = strings.TrimSpace(lines[0])
	if len(lines) > 1 {
		floor = strings.TrimSpace(lines[1])
	}
	return word, floor
}

// updateChannel is this device's channel. Anything but the exact word "dev"
// on the first line (no file, an unreadable one, junk) is Stable.
func updateChannel() string {
	if w, _ := readChannelFile(); w == channelDev {
		return channelDev
	}
	return channelStable
}

// channelFloor is the release recorded when the device joined Dev, or "" when
// there is none (or what is there is not a release version).
func channelFloor() string {
	_, floor := readChannelFile()
	if !isStableVersion(floor) {
		return ""
	}
	return floor
}

// setUpdateChannel switches the channel. running is the version running now:
// joining Dev from a release records it as the floor; joining from a dev
// build keeps the floor already recorded, if any.
func setUpdateChannel(ch, running string) error {
	if ch != channelStable && ch != channelDev {
		return errors.New("unknown update channel")
	}
	f, err := channelFile()
	if err != nil {
		return err
	}
	floor := channelFloor()
	if ch == channelDev && isStableVersion(running) {
		floor = running
	}
	if ch == channelStable && floor == "" {
		if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	body := ch + "\n"
	if floor != "" {
		body += floor + "\n"
	}
	return os.WriteFile(f, []byte(body), 0o600)
}

// UpdateChannel is this device's update channel: "stable" or "dev".
func (b *Bridge) UpdateChannel() string { return updateChannel() }

// SetUpdateChannel switches the channel. Leaving Dev installs nothing by
// itself: a dev build stays until a newer release arrives, or until the user
// asks for BackToStable.
func (b *Bridge) SetUpdateChannel(ch string) error { return setUpdateChannel(ch, version.Version) }

// UpdateView is the notifier payload the UI renders as a dismissible banner.
type UpdateView struct {
	Available bool   `json:"available"`
	Current   string `json:"current"`
	Latest    string `json:"latest"`
	URL       string `json:"url"`   // release html_url (opened in the browser)
	Notes     string `json:"notes"` // release body (markdown)
	// Download is a DIRECT link to the release asset for THIS machine's OS (so
	// the banner can offer a one-click download of the right binary). Empty if
	// no matching asset was found — the UI falls back to the release page (URL).
	Download string `json:"download"`
	// Asset is the matched asset's filename, shown so the user knows what they're
	// getting (it carries the version, e.g. concord-desktop-windows-v0.6.0.exe).
	Asset string `json:"asset"`
	// Channel is the channel the check was made on.
	Channel string `json:"channel"`
	// Downgrade marks a BackToStable target older than the running build.
	Downgrade bool `json:"downgrade,omitempty"`
	// Refused says why a build that was found may not be installed here (it
	// predates a change to what this device keeps on disk). Empty otherwise.
	Refused string `json:"refused,omitempty"`
}

// mlsStateFloor is the first build whose stored MLS group state an older
// build cannot read: 0.69.15 stopped keeping each epoch's encryption secret
// (review 37, S1), and a state converted to the new form does not load in
// v0.69.14 or earlier. A device running this build or a later one, dev
// builds of 0.69.15 included, has converted its groups, so no path of the
// updater may install anything below it there: every group the device had
// touched would be unreadable until it was re-added.
const mlsStateFloor = "v0.69.15-dev.1"

// errBelowStateFloor is what the user is told when that is asked for.
var errBelowStateFloor = errors.New("Concord 0.69.14 and earlier cannot read the encrypted conversations this version has stored (their format changed in 0.69.15). Going back would leave them unreadable there, so this device stays on this build until a newer release")

// crossesStateFloor reports whether installing target over cur would go from
// a build that stores the new MLS state to one that cannot read it.
func crossesStateFloor(cur, target string) bool {
	return !semverLess(cur, mlsStateFloor) && isSemver(cur) && semverLess(target, mlsStateFloor)
}

// ghRelease is the part of a GitHub release the updater reads.
type ghRelease struct {
	TagName    string `json:"tag_name"`
	HTMLURL    string `json:"html_url"`
	Body       string `json:"body"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// releaseFits reports whether a release may be offered on a channel. The
// prerelease flag and the tag must agree: a dev tag published as a release,
// or a release tag marked prerelease, is a publishing mistake (or somebody
// else's doing) and is offered to nobody.
func releaseFits(ch string, r ghRelease) bool {
	v, ok := parseSemver(r.TagName)
	if !ok || r.TagName != strings.TrimSpace(r.TagName) || r.Draft || r.Prerelease != v.IsDev() {
		return false
	}
	return ch == channelDev || !v.IsDev()
}

// pickRelease is the release a channel would take from a list: the newest by
// version among those that fit it. ok is false when none does.
func pickRelease(ch string, rels []ghRelease) (ghRelease, bool) {
	var best ghRelease
	found := false
	for _, r := range rels {
		if !releaseFits(ch, r) {
			continue
		}
		if !found || semverLess(best.TagName, r.TagName) {
			best, found = r, true
		}
	}
	return best, found
}

// getJSON fetches one releases endpoint. Any failure is an error; the callers
// turn it into "no update".
func getJSON(url string, into any) error {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "concord-updater")
	resp, err := updateClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("release lookup: HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(into)
}

// latestStable is the newest release: GitHub's /releases/latest, held to
// releaseFits as well, so a prerelease there is still not taken.
func latestStable() (ghRelease, bool) {
	var r ghRelease
	if err := getJSON(releaseAPI+"/latest", &r); err != nil {
		return ghRelease{}, false
	}
	if !releaseFits(channelStable, r) {
		return ghRelease{}, false
	}
	return r, true
}

// latestOn is the release a channel offers now.
func latestOn(ch string) (ghRelease, bool) {
	if ch != channelDev {
		return latestStable()
	}
	var rels []ghRelease
	if err := getJSON(releaseAPI+"?per_page=30", &rels); err != nil {
		return ghRelease{}, false
	}
	return pickRelease(channelDev, rels)
}

func viewOf(cur, ch string, r ghRelease) UpdateView {
	dl, asset := matchAsset(updateGOOS, func() []assetRef {
		out := make([]assetRef, len(r.Assets))
		for i, a := range r.Assets {
			out[i] = assetRef{Name: a.Name, URL: a.URL}
		}
		return out
	}())
	return UpdateView{
		Current:  cur,
		Latest:   r.TagName,
		URL:      r.HTMLURL,
		Notes:    r.Body,
		Download: dl,
		Asset:    asset,
		Channel:  ch,
	}
}

// CheckForUpdate asks the device's channel for its newest build and compares
// it against the build-stamped version. It needs no session (works on the
// login screen), and any network/parse/non-200 error is a soft no-op
// (Available=false) so it is invisible offline or when rate-limited.
func (b *Bridge) CheckForUpdate() (UpdateView, error) {
	return checkChannel(version.Version, updateChannel()), nil
}

func checkChannel(cur, ch string) UpdateView {
	if !isSemver(cur) {
		// Unstamped dev/local builds never nag.
		return UpdateView{Available: false, Current: cur, Channel: ch}
	}
	r, ok := latestOn(ch)
	if !ok {
		return UpdateView{Available: false, Current: cur, Channel: ch}
	}
	v := viewOf(cur, ch, r)
	v.Available = semverLess(cur, r.TagName)
	return v
}

// CheckBackToStable is what BackToStable would install: the newest release,
// offered only to a dev build, older than it or not, but never below its
// floor. The one path that may go down a version, and only on the user's
// explicit word; everything after the choice (the asset binding, the
// signature, the checksum) is the same as for any update.
func (b *Bridge) CheckBackToStable() (UpdateView, error) {
	v := checkBackToStable(version.Version, channelFloor())
	if v.Refused != "" {
		return v, errors.New(v.Refused)
	}
	return v, nil
}

// backToStableFloor is the lowest release Back to stable may install on a dev
// build cur: the higher of the recorded floor (the release the device left
// for Dev) and the start of the minor line below cur's (for a vX.0.0 dev
// build, vX-1.0.0). The line below alone bounds a device installed as a dev
// build; the record keeps one that joined recently from going lower than the
// release it left; and the higher of the two keeps a record from long ago
// (joined at v1.4.0, now on v1.10.0-dev.3) from opening the way back to it.
// Without a floor, whoever answers for the releases endpoint could hand a Dev
// user who presses the button any release ever signed.
func backToStableFloor(cur, floor string) (semver, bool) {
	c, ok := parseSemver(cur)
	if !ok {
		return semver{}, false
	}
	var line semver
	switch {
	case c.Minor > 0:
		line = semver{Major: c.Major, Minor: c.Minor - 1}
	case c.Major > 0:
		line = semver{Major: c.Major - 1}
	}
	if f, ok := parseSemver(floor); ok && !f.IsDev() && line.Less(f) {
		return f, true
	}
	return line, true
}

func checkBackToStable(cur, floor string) UpdateView {
	none := UpdateView{Available: false, Current: cur, Channel: channelStable}
	if !isDevVersion(cur) {
		return none
	}
	r, ok := latestStable()
	if !ok {
		return none
	}
	min, ok1 := backToStableFloor(cur, floor)
	tag, ok2 := parseSemver(r.TagName)
	if !ok1 || !ok2 || tag.Less(min) {
		return none
	}
	if crossesStateFloor(cur, r.TagName) {
		none.Latest = r.TagName
		none.Refused = errBelowStateFloor.Error()
		return none
	}
	v := viewOf(cur, channelStable, r)
	v.Available = true
	v.Downgrade = semverLess(r.TagName, cur)
	return v
}

type assetRef struct{ Name, URL string }

// matchAsset picks the release asset for the running OS **and build track**:
// a native (Wails) build only ever matches desktop assets, and a web build
// only ever matches web assets — self-update swaps the binary in place, so
// crossing tracks would silently turn a windowed app into a browser-server
// (or hand a webkit-dependent binary to a machine without webkit). Web assets
// are further narrowed by architecture. Matches on keywords, not exact names,
// so version-stamped filenames still resolve. Returns ("","") if nothing fits.
func matchAsset(goos string, assets []assetRef) (url, name string) {
	if goos == "android" {
		return matchAPK(assets) // the one APK name, exactly (apkupdate.go)
	}
	osKey, archKey := platformKeys(goos, runtime.GOARCH)
	if osKey == "" {
		return "", ""
	}
	var deskURL, deskName, archURL, archName, anyURL, anyName string
	for _, a := range assets {
		n := strings.ToLower(a.Name)
		if !strings.Contains(n, osKey) {
			continue
		}
		if strings.Contains(n, "desktop") {
			if deskURL == "" {
				deskURL, deskName = a.URL, a.Name
			}
			continue // never counts as a web-track candidate
		}
		if anyURL == "" {
			anyURL, anyName = a.URL, a.Name
		}
		if strings.Contains(n, archKey) && archURL == "" {
			archURL, archName = a.URL, a.Name
		}
	}
	if NativeBuild {
		return deskURL, deskName // "" when absent: never hand a native app the web exe
	}
	if archURL != "" {
		return archURL, archName
	}
	return anyURL, anyName
}

// platformKeys maps a GOOS/GOARCH pair to the tokens our release filenames
// carry (see the Makefile `release` target and scripts/publish-release.sh).
// Android resolves to the sideload APK (concord-X.Y.Z-android.apk), which the
// app downloads, verifies and hands to the system installer (apkupdate.go);
// matchAsset takes it by its exact name. An empty osKey means "no build for
// this OS".
func platformKeys(goos, goarch string) (osKey, archKey string) {
	osKey = map[string]string{
		"windows": "windows",
		"linux":   "linux",
		"darwin":  "macos",
		"android": "android",
	}[goos]
	// Web assets carry an arch token (linux-amd64, macos-intel/arm64); Windows
	// ships amd64 only, so anything matching the OS is fine there.
	archKey = goarch // "amd64" | "arm64"
	if goos == "darwin" && goarch == "amd64" {
		archKey = "intel"
	}
	return osKey, archKey
}

// assetForThisMachine reports whether one release filename is the right build
// for THIS binary: same OS, same architecture, same track (native desktop vs
// zero-dep web), and a bare swappable executable.
//
// matchAsset picks a best-of from a whole release and deliberately falls back
// to an OS-only match when nothing carries an arch token. Here there is no
// "best of" to fall back to — a peer offers one asset, take it or leave it —
// so the test is strict on purpose: handing an arm64 machine an amd64 build
// because it was the only thing on offer would brick the install.
func assetForThisMachine(goos, goarch, name string) bool {
	osKey, archKey := platformKeys(goos, goarch)
	if osKey == "" {
		return false
	}
	n := strings.ToLower(name)
	if !strings.Contains(n, osKey) {
		return false
	}
	// Only a bare, swappable executable qualifies: the macOS .app zip, the
	// Android APK and the docs all ship in the same release and must never be
	// mistaken for the binary. Tested as explicit suffixes rather than "the
	// file extension" because the version tag puts dots in every name
	// (concord-linux-amd64-v0.9.0 "ends in .0").
	if goos == "windows" {
		if !strings.HasSuffix(n, ".exe") {
			return false
		}
	} else if strings.HasSuffix(n, ".zip") || strings.HasSuffix(n, ".apk") || strings.HasSuffix(n, ".md") {
		return false
	}
	if strings.Contains(n, "desktop") != NativeBuild {
		return false
	}
	// Web assets always carry an arch token. Desktop builds and the Windows
	// build carry none, so the filename cannot be asked what it is for — and
	// both are produced for amd64 only (the desktop apps are built on the
	// publisher's own machine, Windows ships one arch: see the Makefile
	// `release` target and scripts/publish-release.sh). A name that declines to
	// say therefore says amd64, and an arm64 machine must refuse it rather than
	// swap in an executable it cannot run. Publishing an arm64 build of either
	// means putting the token in the filename, which lands in the first branch.
	if a := namedArch(n); a != "" {
		return a == archKey
	}
	return (NativeBuild || goos == "windows") && goarch == "amd64"
}

// namedArch returns the architecture an asset filename declares, or "" if it
// declares none. The vocabulary is closed on purpose — these are the tokens
// platformKeys produces, and a name carrying something else is not one of ours.
func namedArch(name string) string {
	for _, a := range []string{"amd64", "arm64", "intel"} {
		if strings.Contains(name, a) {
			return a
		}
	}
	return ""
}

// assetVersionRe pulls the release tag out of an asset filename. Every
// swappable asset is version-stamped (concord-linux-amd64-v0.9.0), which is
// what lets a downloaded file be bound to the version it claims to be.
var assetVersionRe = regexp.MustCompile(`v[0-9]+\.[0-9]+\.[0-9]+`)

// devAssetVersionRe is the stamp of a dev build's asset. Dev assets are
// published WITHOUT the leading "v" (concord-linux-amd64-1.2.0-dev.3; see
// scripts/publish-release.sh --dev) so that a build which predates the dev
// channel, whose assetVersionRe would read "v1.2.0" out of
// "...-v1.2.0-dev.3", finds no stamp at all and refuses the asset. Otherwise a
// genuine, signed dev asset re-uploaded under the stable tag v1.2.0 would pass
// that build's vetReleaseAsset. This build reads the dev stamp with or
// without the "v", so it binds a dev asset to its full version either way.
var devAssetVersionRe = regexp.MustCompile(`(?:^|[^0-9.])([0-9]+\.[0-9]+\.[0-9]+-dev\.[0-9]+)(?:[^0-9]|$)`)

// assetVersion returns the version embedded in an asset filename, vX.Y.Z or
// vX.Y.Z-dev.N, or "".
func assetVersion(name string) string {
	if m := devAssetVersionRe.FindStringSubmatch(name); m != nil {
		return "v" + m[1]
	}
	return assetVersionRe.FindString(name)
}

// --- versions: internal/version holds the parser and the ordering ---------
// (vX.Y.Z for releases, vX.Y.Z-dev.N for dev builds), shared with both
// desktop installers so every downgrade guard orders versions the same way.

type semver = version.Semver

func parseSemver(v string) (semver, bool) { return version.Parse(v) }

func isSemver(v string) bool { _, ok := version.Parse(v); return ok }

// isDevVersion reports whether v is a well-formed dev version.
func isDevVersion(v string) bool { p, ok := version.Parse(v); return ok && p.IsDev() }

// isStableVersion reports whether v is a well-formed release version.
func isStableVersion(v string) bool { p, ok := version.Parse(v); return ok && !p.IsDev() }

// semverLess reports whether a < b (see version.Less).
func semverLess(a, b string) bool { return version.Less(a, b) }
