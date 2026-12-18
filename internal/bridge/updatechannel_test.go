package bridge

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/version"
)

// The update channel. Stable never sees a prerelease; Dev takes the newest of
// dev builds and releases by version, a dev build below its own release; a dev
// build's manifest is held to the same signature as a release's; and the only
// way down a version is the explicit Back to stable.

// feed is a fake GitHub releases API: /latest, the list, and /tags/<tag>, with
// each release's SHA256SUMS and signature served beside it.
type feed struct {
	latest    ghRelease
	list      []ghRelease
	sums, sig map[string][]byte // by tag
	listHits  atomic.Int32
	srv       *httptest.Server
}

func rel(tag string, pre bool, assets ...string) ghRelease {
	r := ghRelease{TagName: tag, Prerelease: pre, HTMLURL: "https://example.invalid/" + tag}
	for _, a := range assets {
		r.Assets = append(r.Assets, struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		}{a, "https://example.invalid/dl/" + a})
	}
	return r
}

func newFeed(t *testing.T) *feed {
	t.Helper()
	f := &feed{sums: map[string][]byte{}, sig: map[string][]byte{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == "/releases/latest":
			_ = json.NewEncoder(w).Encode(f.latest)
		case p == "/releases":
			f.listHits.Add(1)
			_ = json.NewEncoder(w).Encode(f.list)
		case strings.HasPrefix(p, "/releases/tags/"):
			tag := strings.TrimPrefix(p, "/releases/tags/")
			out := map[string]any{"tag_name": tag}
			var assets []map[string]string
			if _, ok := f.sums[tag]; ok {
				assets = append(assets, map[string]string{"name": "SHA256SUMS", "browser_download_url": f.srv.URL + "/files/" + tag + "/SHA256SUMS"})
			}
			if _, ok := f.sig[tag]; ok {
				assets = append(assets, map[string]string{"name": "SHA256SUMS.sig", "browser_download_url": f.srv.URL + "/files/" + tag + "/SHA256SUMS.sig"})
			}
			out["assets"] = assets
			_ = json.NewEncoder(w).Encode(out)
		case strings.HasPrefix(p, "/files/"):
			parts := strings.Split(strings.TrimPrefix(p, "/files/"), "/")
			if len(parts) == 2 && parts[1] == "SHA256SUMS" {
				_, _ = w.Write(f.sums[parts[0]])
			} else if len(parts) == 2 && parts[1] == "SHA256SUMS.sig" {
				_, _ = w.Write(f.sig[parts[0]])
			} else {
				http.NotFound(w, r)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	saved := releaseAPI
	releaseAPI = f.srv.URL + "/releases"
	t.Cleanup(func() { releaseAPI = saved })
	return f
}

// onChannel keeps the device's channel in a temp dir for one test.
func onChannel(t *testing.T, ch string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "update-channel")
	saved := channelFile
	channelFile = func() (string, error) { return file, nil }
	t.Cleanup(func() { channelFile = saved })
	if err := setUpdateChannel(ch, "dev"); err != nil {
		t.Fatal(err)
	}
	return file
}

// withReleaseKey makes this build enforce signatures with a test key.
func withReleaseKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	pub, sk, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	saved := releasePubKeyFile
	releasePubKeyFile = hex.EncodeToString(pub) + "\n"
	t.Cleanup(func() { releasePubKeyFile = saved })
	return sk
}

func TestVersionOrderAcrossDevAndStable(t *testing.T) {
	order := []string{"v1.2.9", "v1.3.0-dev.1", "v1.3.0-dev.2", "v1.3.0-dev.10", "v1.3.0", "v1.3.1-dev.1", "v1.3.1"}
	for i := range order {
		for j := range order {
			if got := semverLess(order[i], order[j]); got != (i < j) {
				t.Errorf("semverLess(%s, %s) = %v, want %v", order[i], order[j], got, i < j)
			}
		}
	}
	for _, bad := range []string{"v1.3.0-dev", "v1.3.0-dev.0", "v1.3.0-dev.x", "v1.3.0-rc.1", "v1.3.0-dev.1.2", "v1.3.0-dev.+1", "v1.3.0+dev.1", "v1.3.0-DEV.1"} {
		if isSemver(bad) {
			t.Errorf("isSemver(%q) = true", bad)
		}
	}
}

func TestStableIgnoresPrereleases(t *testing.T) {
	onChannel(t, channelStable)
	f := newFeed(t)
	f.latest = rel("v1.3.0", false)
	f.list = []ghRelease{rel("v1.4.0-dev.2", true), rel("v1.3.0", false)}

	if v := checkChannel("v1.2.0", updateChannel()); !v.Available || v.Latest != "v1.3.0" {
		t.Fatalf("stable from v1.2.0: %+v, want v1.3.0", v)
	}
	if v := checkChannel("v1.3.0", updateChannel()); v.Available {
		t.Fatalf("stable offered %s past the newest release", v.Latest)
	}
	if n := f.listHits.Load(); n != 0 {
		t.Fatalf("stable read the full release list (%d times), where the prereleases are", n)
	}
	// Whatever /latest says, a prerelease there is not taken: not one with a
	// dev tag, and not a release tag someone marked prerelease.
	for _, r := range []ghRelease{rel("v1.4.0-dev.2", true), rel("v1.4.0-dev.2", false), rel("v1.4.0", true)} {
		f.latest = r
		if v := checkChannel("v1.3.0", channelStable); v.Available {
			t.Fatalf("stable took %+v from /latest", r)
		}
	}
	// A dev build on Stable waits for its own release rather than taking an
	// older one.
	f.latest = rel("v1.3.0", false)
	if v := checkChannel("v1.4.0-dev.2", channelStable); v.Available {
		t.Fatalf("stable offered a dev build the older %s", v.Latest)
	}
	f.latest = rel("v1.4.0", false)
	if v := checkChannel("v1.4.0-dev.2", channelStable); !v.Available || v.Latest != "v1.4.0" {
		t.Fatalf("a dev build on stable was not offered its release: %+v", v)
	}
}

func TestDevTakesTheNewestOfDevAndStable(t *testing.T) {
	onChannel(t, channelDev)
	f := newFeed(t)
	cases := []struct {
		name string
		list []ghRelease
		cur  string
		want string // "" = nothing offered
	}{
		{"a dev build newer than the release", []ghRelease{rel("v1.3.0", false), rel("v1.4.0-dev.1", true), rel("v1.4.0-dev.2", true)}, "v1.3.0", "v1.4.0-dev.2"},
		{"the release supersedes its dev builds", []ghRelease{rel("v1.4.0-dev.2", true), rel("v1.4.0", false)}, "v1.4.0-dev.2", "v1.4.0"},
		{"dev.10 is past dev.9", []ghRelease{rel("v1.4.0-dev.9", true), rel("v1.4.0-dev.10", true)}, "v1.4.0-dev.9", "v1.4.0-dev.10"},
		{"already on the newest", []ghRelease{rel("v1.4.0-dev.2", true), rel("v1.3.0", false)}, "v1.4.0-dev.2", ""},
		{"never down to an older release", []ghRelease{rel("v1.3.0", false)}, "v1.4.0-dev.2", ""},
		{"a dev tag published as a release is nobody's", []ghRelease{rel("v1.3.0", false), rel("v1.5.0-dev.1", false)}, "v1.2.0", "v1.3.0"},
		{"a release tag marked prerelease is nobody's", []ghRelease{rel("v1.3.0", false), rel("v1.5.0", true)}, "v1.2.0", "v1.3.0"},
		{"a tag that is no version is skipped", []ghRelease{rel("v1.3.0", false), rel("v9.0.0-rc.1", true), rel("nightly", true)}, "v1.2.0", "v1.3.0"},
	}
	for _, c := range cases {
		f.list = c.list
		v := checkChannel(c.cur, updateChannel())
		if c.want == "" {
			if v.Available {
				t.Errorf("%s: offered %s", c.name, v.Latest)
			}
			continue
		}
		if !v.Available || v.Latest != c.want {
			t.Errorf("%s: got %+v, want %s", c.name, v, c.want)
		}
	}
	// Drafts are not offered either (GitHub hides them from anonymous reads,
	// and a draft here would be somebody's mistake).
	d := rel("v1.6.0-dev.1", true)
	d.Draft = true
	f.list = []ghRelease{rel("v1.3.0", false), d}
	if v := checkChannel("v1.3.0", channelDev); v.Available {
		t.Fatalf("dev offered the draft %s", v.Latest)
	}
}

func TestDevBuildSignatureIsCheckedLikeARelease(t *testing.T) {
	sk := withReleaseKey(t)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	f := newFeed(t)
	const tag = "v1.4.0-dev.2"
	const asset = "concord-linux-amd64-1.4.0-dev.2"
	sums := []byte("aa11  " + asset + "\n")

	f.sums[tag], f.sig[tag] = sums, ed25519.Sign(other, sums)
	if _, err := fetchReleaseSumsFor("tags/" + tag); err != errBadReleaseSignature {
		t.Fatalf("a dev manifest signed by another key: %v, want %v", err, errBadReleaseSignature)
	}
	delete(f.sig, tag)
	if _, err := fetchReleaseSumsFor("tags/" + tag); err != errUnsignedRelease {
		t.Fatalf("a dev manifest with no signature: %v, want %v", err, errUnsignedRelease)
	}
	f.sig[tag] = ed25519.Sign(sk, sums)
	rs, err := fetchReleaseSumsFor("tags/" + tag)
	if err != nil {
		t.Fatalf("a correctly signed dev manifest: %v", err)
	}
	if got, err := sumForAsset(rs.sums, asset); err != nil || got != "aa11" {
		t.Fatalf("sumForAsset = %q, %v", got, err)
	}

	// The asset is bound to its full version: a genuine dev asset re-uploaded
	// under its release's tag is refused, here and by builds that predate the
	// dev channel (they read no version out of a dev asset's name at all).
	if err := vetReleaseAsset(tag, asset); err != nil {
		t.Fatalf("the dev asset under its own tag: %v", err)
	}
	for _, a := range []string{asset, "concord-linux-amd64-v1.4.0-dev.2"} {
		if err := vetReleaseAsset("v1.4.0", a); err != errAssetVersionSkew {
			t.Fatalf("dev asset %s installable as v1.4.0: %v", a, err)
		}
	}
	if old := assetVersionRe.FindString(asset); old != "" {
		t.Fatalf("a pre-channel build would read %q out of %s", old, asset)
	}
	if err := vetReleaseAsset("v1.4.0-dev.3", asset); err != errAssetVersionSkew {
		t.Fatalf("dev.2 asset installable as dev.3: %v", err)
	}
	// And a stable asset is not a dev build.
	if err := vetReleaseAsset(tag, "concord-linux-amd64-v1.4.0"); err != errAssetVersionSkew {
		t.Fatalf("a release asset installable as %s: %v", tag, err)
	}
}

func TestPeersNeverCarryDevBuilds(t *testing.T) {
	withReleaseKey(t)
	nativeTrack(t, false)
	o := appsvc.ReleaseOffer{PeerID: "p", Version: "v1.4.0-dev.2", Asset: "concord-linux-amd64-1.4.0-dev.2", Size: 1 << 20}
	for _, cur := range []string{"v1.3.0", "v1.4.0-dev.1"} {
		if err := vetPeerOffer("linux", "amd64", cur, o); err == nil {
			t.Fatalf("a peer could hand %s the dev build %s", cur, o.Version)
		}
	}
	ok := appsvc.ReleaseOffer{PeerID: "p", Version: "v1.4.0", Asset: "concord-linux-amd64-v1.4.0", Size: 1 << 20}
	if err := vetPeerOffer("linux", "amd64", "v1.4.0-dev.2", ok); err != nil {
		t.Fatalf("a dev build refused its release from a peer: %v", err)
	}
}

func TestBackToStable(t *testing.T) {
	file := onChannel(t, channelDev)
	f := newFeed(t)
	f.latest = rel("v1.3.0", false, "concord-linux-amd64-v1.3.0")
	f.list = []ghRelease{rel("v1.4.0-dev.2", true), f.latest}

	// The ordinary check never goes down, on either channel.
	for _, ch := range []string{channelDev, channelStable} {
		if v := checkChannel("v1.4.0-dev.2", ch); v.Available {
			t.Fatalf("%s offered the downgrade to %s without being asked", ch, v.Latest)
		}
	}
	// Back to stable does, to the newest release, and says so.
	v := checkBackToStable("v1.4.0-dev.2", "")
	if !v.Available || v.Latest != "v1.3.0" || !v.Downgrade || v.Channel != channelStable {
		t.Fatalf("back to stable: %+v", v)
	}
	// It is for dev builds only: a release has nothing to go back to.
	if v := checkBackToStable("v1.2.0", ""); v.Available {
		t.Fatalf("back to stable offered %s to a release", v.Latest)
	}
	// ...and it takes releases only, whatever /latest says.
	f.latest = rel("v1.4.0-dev.3", true)
	if v := checkBackToStable("v1.4.0-dev.2", ""); v.Available {
		t.Fatalf("back to stable took the prerelease %s", v.Latest)
	}
	// The newest release past the dev build is an ordinary step up.
	f.latest = rel("v1.4.0", false)
	if v := checkBackToStable("v1.4.0-dev.2", ""); !v.Available || v.Downgrade {
		t.Fatalf("back to stable onto v1.4.0: %+v", v)
	}

	// The button itself: the channel is Stable afterwards, on any build.
	b := &Bridge{}
	if err := b.BackToStable(); err != nil {
		t.Fatal(err)
	}
	if got := updateChannel(); got != channelStable {
		t.Fatalf("channel after Back to stable = %q", got)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("a device with no floor kept a channel file: %v", err)
	}
}

// Review 29, U1. Back to stable goes down one step: to the release the
// device left when it joined Dev, never below it. A device installed as a
// dev build, with no such record, goes no further than one minor line below
// its own.
func TestBackToStableHasAFloor(t *testing.T) {
	f := newFeed(t)
	f.latest = rel("v0.3.0", false, "concord-linux-amd64-v0.3.0")

	step := func(name, cur, floor, latest string, want bool) {
		t.Helper()
		f.latest = rel(latest, false, "concord-linux-amd64-"+latest)
		if v := checkBackToStable(cur, floor); v.Available != want {
			t.Errorf("%s: %s back to %s (floor %q): available=%v, want %v", name, cur, latest, floor, v.Available, want)
		}
	}
	step("the review's repro: no record, far below", "v1.5.0-dev.2", "", "v0.3.0", false)
	step("no record, one minor line below", "v1.5.0-dev.2", "", "v1.4.7", true)
	step("no record, two minor lines below", "v1.5.0-dev.2", "", "v1.3.9", false)
	step("no record, its own release", "v1.5.0-dev.2", "", "v1.5.0", true)
	step("no record, x.0 dev: the previous major's line only", "v2.0.0-dev.1", "", "v1.9.3", true)
	step("no record, x.0 dev: two majors down", "v2.0.0-dev.1", "", "v0.9.3", false)
	step("recorded: the release it left", "v1.5.0-dev.2", "v1.4.2", "v1.4.2", true)
	step("recorded: below the release it left", "v1.5.0-dev.2", "v1.4.2", "v1.4.1", false)
	step("recorded: a later release", "v1.5.0-dev.2", "v1.4.2", "v1.4.3", true)
	step("a junk record is no record", "v1.5.0-dev.2", "v1.4.2-dev.1", "v1.3.0", false)
	// The floor is the higher of the two (review 29b): a device that joined
	// at v1.4.0 and now runs v1.10.0-dev.3 goes no lower than v1.9.
	step("an old record does not lower the line below", "v1.10.0-dev.3", "v1.4.0", "v1.8.5", false)
	step("an old record, the line below", "v1.10.0-dev.3", "v1.4.0", "v1.9.0", true)

	// Joining Dev records the release running; the record survives leaving
	// Dev, and joining from a dev build keeps the one already there.
	file := onChannel(t, channelStable)
	if err := setUpdateChannel(channelDev, "v1.4.2"); err != nil {
		t.Fatal(err)
	}
	if got := channelFloor(); got != "v1.4.2" {
		t.Fatalf("floor after joining Dev from v1.4.2 = %q", got)
	}
	if err := setUpdateChannel(channelStable, "v1.5.0-dev.2"); err != nil {
		t.Fatal(err)
	}
	if got, ch := channelFloor(), updateChannel(); got != "v1.4.2" || ch != channelStable {
		t.Fatalf("after leaving Dev: floor %q channel %q", got, ch)
	}
	if err := setUpdateChannel(channelDev, "v1.5.0-dev.2"); err != nil {
		t.Fatal(err)
	}
	if got := channelFloor(); got != "v1.4.2" {
		t.Fatalf("rejoining from a dev build moved the floor to %q", got)
	}
	// The floor is read by the RPC the button uses.
	f.latest = rel("v1.4.1", false, "concord-linux-amd64-v1.4.1")
	if v := checkBackToStable("v1.5.0-dev.2", channelFloor()); v.Available {
		t.Fatalf("Back to stable went below the recorded floor: %+v", v)
	}
	_ = file
}

func TestChannelFileOnlyDevMeansDev(t *testing.T) {
	file := onChannel(t, channelStable)
	for body, want := range map[string]string{"dev\n": channelDev, "dev": channelDev, "Dev": channelStable, "stable": channelStable, "dev2": channelStable, "": channelStable} {
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := updateChannel(); got != want {
			t.Errorf("file %q reads as %q, want %q", body, got, want)
		}
	}
	if err := setUpdateChannel("nightly", "v1.0.0"); err == nil {
		t.Fatal("an unknown channel was accepted")
	}
}

// Review 37, S1. From 0.69.15 the stored MLS group state is in a form that
// v0.69.14 and earlier cannot load. A device that has run such a build never
// installs one below it, by Back to stable or by any other resolve, and is
// told why; below the line, and above it, nothing changes.
func TestNothingInstallsBelowTheMLSStateFloor(t *testing.T) {
	f := newFeed(t)
	onChannel(t, channelDev)

	step := func(name, cur, latest string, want bool) {
		t.Helper()
		f.latest = rel(latest, false, "concord-linux-amd64-"+latest)
		v := checkBackToStable(cur, "")
		if v.Available != want {
			t.Errorf("%s: %s back to %s: available=%v, want %v", name, cur, latest, v.Available, want)
		}
		if !want && crossesStateFloor(cur, latest) && !strings.Contains(v.Refused, "0.69.14") {
			t.Errorf("%s: refused without saying why: %+v", name, v)
		}
	}
	step("a 0.69.15 dev build onto 0.69.14", "v0.69.15-dev.2", "v0.69.14", false)
	step("a 0.70 dev build onto 0.69.14", "v0.70.0-dev.1", "v0.69.14", false)
	step("a 0.69.15 dev build onto 0.69.15", "v0.69.15-dev.2", "v0.69.15", true)
	step("a 0.70 dev build onto 0.69.15", "v0.70.0-dev.1", "v0.69.15", true)
	step("a 0.69.14 dev build onto 0.69.13: below the line, as before", "v0.69.14-dev.1", "v0.69.13", true)

	// The RPC the page calls answers with the reason as an error.
	f.latest = rel("v0.69.14", false, "concord-linux-amd64-v0.69.14")
	old := version.Version
	t.Cleanup(func() { version.Version = old })
	version.Version = "v0.69.15-dev.2"
	b := &Bridge{ctx: context.Background()}
	if _, err := b.CheckBackToStable(); err == nil || !strings.Contains(err.Error(), "0.69.15") {
		t.Fatalf("CheckBackToStable onto v0.69.14: err %v", err)
	}

	// The install path refuses whatever resolved the build, and says why.
	run, ok := b.beginUpdate(true)
	if !ok {
		t.Fatal("could not begin an update run")
	}
	b.runUpdate(run, func() (UpdateView, error) {
		return UpdateView{Available: true, Current: version.Version, Latest: "v0.69.14",
			Download: "https://example.invalid/dl/x", Asset: "concord-linux-amd64-v0.69.14"}, nil
	})
	if st := b.UpdateState(); st.Phase != "error" || !strings.Contains(st.Error, "0.69.14") {
		t.Fatalf("an install below the state floor was not refused: %+v", st)
	}
}
