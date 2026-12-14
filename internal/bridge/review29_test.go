package bridge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	appsvc "github.com/ZahakJ/concord/internal/app"
)

func review29Server(t *testing.T, latest ghRelease, list []ghRelease) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/latest", func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(latest) })
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(list) })
	srv := httptest.NewServer(mux)
	old := releaseAPI
	releaseAPI = srv.URL
	t.Cleanup(func() { releaseAPI = old; srv.Close() })
}

func r29rel(tag string, pre bool, assets ...string) ghRelease {
	r := ghRelease{TagName: tag, Prerelease: pre}
	for _, a := range assets {
		r.Assets = append(r.Assets, struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		}{a, "https://example.invalid/" + a})
	}
	return r
}

// 29-U1. Back to stable takes whatever the releases endpoint calls "latest",
// with no floor. Whoever answers that request (write access to the dist repo
// is enough; the signing key is not needed) can hand a dev device a genuine,
// signed, very old release, and every later check passes: the asset's stamp
// matches its own tag, and its own signed SHA256SUMS is fetched by that tag.
func TestReview29BackToStableHasNoFloor(t *testing.T) {
	old := r29rel("v0.3.0", false, "concord-linux-amd64-v0.3.0", "concord-desktop-linux-amd64-v0.3.0", "concord-desktop-windows-v0.3.0.exe")
	review29Server(t, old, nil)
	v := checkBackToStable("v1.5.0-dev.2", "")
	if !v.Available {
		t.Skip("fixed: Back to stable refuses a release far below the dev build")
	}
	// The same view on the ordinary path is refused, as it should be.
	if n := checkChannel("v1.5.0-dev.2", channelStable); n.Available {
		t.Fatal("the ordinary path offered a downgrade")
	}
	if v.Asset != "" {
		if err := vetReleaseAsset(v.Latest, v.Asset); err != nil {
			t.Fatalf("the old asset is refused by its stamp: %v", err)
		}
	}
	t.Logf("reproduced: a v1.5.0-dev.2 device asked to go back to stable is offered %s (downgrade=%v, asset %q) and its stamp check passes", v.Latest, v.Downgrade, v.Asset)
}

// The re-uploaded dev asset, against this build and against a build from
// before the channel (its stamp reader was this expression).
func TestReview29ReuploadedDevAsset(t *testing.T) {
	fieldRe := regexp.MustCompile(`v[0-9]+\.[0-9]+\.[0-9]+`)
	names := []string{
		"concord-linux-amd64-1.2.0-dev.3", "concord-desktop-linux-amd64-1.2.0-dev.3", "concord-desktop-windows-1.2.0-dev.3.exe",
		"concord-windows-amd64-1.2.0-dev.3.exe", "concord-macos-arm64-1.2.0-dev.3", "concord-1.2.0-dev.3-android.apk",
	}
	for _, n := range names {
		if got := fieldRe.FindString(n); got != "" {
			t.Errorf("a field build reads %q out of %q", got, n)
		}
		if err := vetReleaseAsset("v1.2.0", n); err == nil {
			t.Errorf("this build takes %q under the tag v1.2.0", n)
		}
		if err := vetReleaseAsset("v1.2.0-dev.3", n); err != nil {
			t.Errorf("this build refuses %q under its own tag: %v", n, err)
		}
	}
	// With the "v" (never published by the script) a field build is fooled,
	// this build is not.
	withV := "concord-desktop-linux-amd64-v1.2.0-dev.3"
	if fieldRe.FindString(withV) != "v1.2.0" {
		t.Fatal("expected the field build to read v1.2.0")
	}
	if err := vetReleaseAsset("v1.2.0", withV); err == nil {
		t.Error("this build takes the v-stamped dev asset under v1.2.0")
	}
	// A Stable device and the list or "latest" naming a dev build, flagged either way.
	for _, r := range []ghRelease{r29rel("v1.2.0-dev.3", true, names[1]), r29rel("v1.2.0-dev.3", false, names[1]), r29rel("v1.2.0", true, "concord-desktop-linux-amd64-v1.2.0")} {
		review29Server(t, r, []ghRelease{r})
		if v := checkChannel("v1.1.0", channelStable); v.Available {
			t.Errorf("Stable was offered %+v", r)
		}
	}
	// A peer offering a dev asset under a release's version.
	o := appsvc.ReleaseOffer{Version: "v1.2.0", Asset: "concord-desktop-linux-amd64-1.2.0-dev.3", Size: 1 << 20, PeerID: "p"}
	if err := vetPeerOffer("linux", "amd64", "v1.1.0", o); err == nil && releaseSigned() {
		t.Error("a peer's dev asset was accepted under a release version")
	}
}
