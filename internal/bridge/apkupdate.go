package bridge

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"

	appsvc "github.com/ZahakJ/concord/internal/app"
)

// Android updates. The app cannot swap its own code, but it can do everything
// up to the one tap the system insists on for a sideloaded app: download the
// APK into the app's private storage, hold it to the same signed manifest as
// every other build, and hand the verified file to the system installer
// through a PackageInstaller session (UpdateInstaller.java).
//
// The trust chain, end to end:
//
//  1. The release is the channel's (releaseFits), newer than this build
//     (checkChannel), and its APK is stamped with the release's own version
//     (vetAPKAsset): no downgrade, no channel jump, no replayed old asset.
//  2. The APK downloads into a per-run file under DataDir/updates, which only
//     this app's uid can reach.
//  3. The release's SHA256SUMS verifies against the embedded key, and the hash
//     it records for the APK equals the hash of the file on disk.
//  4. Only then is the file staged, with that hash. The installer side asks
//     the core for it directly (Node.StagedUpdateJSON), never the page, and
//     hashes the bytes as it streams them into the session: if they are not
//     the bytes hashed here, the session is abandoned before commit. So what
//     the system installs is exactly what the manifest covers.
//  5. Before streaming, the installer side checks the APK's package name, its
//     signing certificate (pinned, and equal to the installed app's) and that
//     its versionCode is higher than the running one. Android enforces the
//     last two on its own as well; checking them first turns a refusal deep in
//     the system into a clear message.

// updateGOOS is runtime.GOOS, a variable so tests can take the Android path on
// any machine.
var updateGOOS = runtime.GOOS

// apkAssetRe is the only name an update APK may have: concord-1.2.3-android.apk
// for a release, concord-1.2.3-dev.4-android.apk for a dev build (see
// scripts/publish-release.sh). Anchored at both ends, so an .idsig, a renamed
// copy or a lookalike never matches.
var apkAssetRe = regexp.MustCompile(`^concord-([0-9]+\.[0-9]+\.[0-9]+(?:-dev\.[0-9]+)?)-android\.apk$`)

// matchAPK picks the update APK out of a release's assets.
func matchAPK(assets []assetRef) (url, name string) {
	for _, a := range assets {
		if apkAssetRe.MatchString(a.Name) {
			return a.URL, a.Name
		}
	}
	return "", ""
}

// vetAPKAsset is vetReleaseAsset for the APK, whose name carries its version
// without the leading "v": the asset must be stamped with exactly the version
// the release claims.
func vetAPKAsset(latest, asset string) error {
	m := apkAssetRe.FindStringSubmatch(asset)
	if m == nil {
		return errAssetVersionSkew
	}
	tag, ok1 := parseSemver(latest)
	stamped, ok2 := parseSemver("v" + m[1])
	if !ok1 || !ok2 || tag != stamped {
		return errAssetVersionSkew
	}
	return nil
}

// StagedAPK is a verified update waiting for the system installer.
type StagedAPK struct {
	Path    string `json:"path"`
	SHA256  string `json:"sha256"`
	Version string `json:"version"`
	Size    int64  `json:"size"`
}

var (
	stagedMu sync.Mutex
	staged   *StagedAPK
)

// StagedUpdate returns the verified APK, if one is staged. Only the native
// installer calls it, straight on the core (mobile.Node), so nothing the page
// says can change which file is installed or which hash it must have.
func StagedUpdate() (StagedAPK, bool) {
	stagedMu.Lock()
	defer stagedMu.Unlock()
	if staged == nil {
		return StagedAPK{}, false
	}
	return *staged, true
}

func setStaged(s *StagedAPK) {
	stagedMu.Lock()
	defer stagedMu.Unlock()
	staged = s
}

// updatesDir is where APKs download and wait: private to the app.
var updatesDir = func() (string, error) {
	dir, err := appsvc.DataDir()
	if err != nil {
		return "", err
	}
	d := filepath.Join(dir, "updates")
	return d, os.MkdirAll(d, 0o700)
}

var errAPKNotNewer = errors.New("that build is not newer than this one — Android cannot install over a newer build")

// stageAPK downloads, verifies and stages the APK cv names. cur is the running
// version.
func (b *Bridge) stageAPK(run *updateRun, cv UpdateView, cur string) {
	dir, err := updatesDir()
	if err != nil {
		run.fail("update storage: %v", err)
		return
	}
	// Whatever was staged before is no longer what the user is being offered,
	// and earlier downloads go. Both only while this run owns the updater: a
	// run that was cancelled while it was still resolving the release arrives
	// here late, after the run that replaced it has begun or even finished,
	// and it used to unstage that run's verified APK and delete its file.
	if !run.current(func() {
		setStaged(nil)
		clearUpdatesDir(dir)
	}) {
		return
	}
	if err := vetAPKAsset(cv.Latest, cv.Asset); err != nil {
		run.fail("%v", err)
		return
	}
	// Android refuses a lower versionCode, so Back to stable cannot install a
	// release below a dev build in place; and nothing else may go down at all.
	if cv.Downgrade || !semverLess(cur, cv.Latest) {
		run.fail("%v", errAPKNotNewer)
		return
	}
	path := filepath.Join(dir, fmt.Sprintf("concord-update-%d.apk", run.gen))
	run.set(UpdateProgress{Phase: "downloading", Version: cv.Latest})
	if err := downloadWithProgress(run, cv.Download, path, cv.Latest); err != nil {
		os.Remove(path)
		run.fail("download: %v", err)
		return
	}
	_, want, err := run.signedSum(cv)
	if err != nil {
		os.Remove(path)
		run.fail("verify: %v", err)
		return
	}
	sum, err := hashFile(path)
	if err != nil {
		os.Remove(path)
		run.fail("verify: %v", err)
		return
	}
	if !strings.EqualFold(sum, want) {
		os.Remove(path)
		run.fail("%v", errChecksumMismatch)
		return
	}
	fi, err := os.Stat(path)
	if err != nil {
		run.fail("verify: %v", err)
		return
	}
	// Staged only if this run still owns the updater, decided under the same
	// lock CancelUpdate takes: a run cancelled while it was verifying must not
	// leave its file offered to the installer.
	if !run.current(func() {
		setStaged(&StagedAPK{Path: path, SHA256: strings.ToLower(sum), Version: cv.Latest, Size: fi.Size()})
		updNow = UpdateProgress{Phase: "ready", Percent: 100, Done: fi.Size(), Total: fi.Size(), Version: cv.Latest, Install: "android"}
	}) {
		os.Remove(path)
	}
}

// clearUpdatesDir removes earlier downloads. Only files this code names are
// touched.
func clearUpdatesDir(dir string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "concord-update-") && strings.HasSuffix(e.Name(), ".apk") {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// CleanupStagedUpdates drops downloaded APKs at startup. Once the new build is
// running its APK is spent, and one left by a build that never installed is
// re-downloaded and re-verified rather than trusted from disk.
func CleanupStagedUpdates() {
	if updateGOOS != "android" {
		return
	}
	if dir, err := updatesDir(); err == nil {
		clearUpdatesDir(dir)
	}
}
