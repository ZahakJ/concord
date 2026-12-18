package bridge

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// apkRelease is a fake GitHub serving one release: its SHA256SUMS, the
// signature over it, and the APK. Each field can be bent to stage an attack.
type apkRelease struct {
	tag   string
	asset string
	body  []byte // what the APK URL serves
	sums  []byte // the manifest as published
	sig   []byte // nil: no SHA256SUMS.sig asset at all
	// cut, when > 0, announces the full length but closes the connection
	// after this many bytes.
	cut int
	// hold, when non-nil, stalls the APK response until it is closed.
	hold chan struct{}
}

func serveAPKRelease(t *testing.T, r *apkRelease) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/releases/tags/" + r.tag:
			type asset struct {
				Name string `json:"name"`
				URL  string `json:"browser_download_url"`
			}
			as := []asset{{"SHA256SUMS", srv.URL + "/dl/sums"}, {r.asset, srv.URL + "/dl/apk"}}
			if r.sig != nil {
				as = append(as, asset{"SHA256SUMS.sig", srv.URL + "/dl/sig"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": r.tag, "assets": as})
		case "/dl/sums":
			w.Write(r.sums)
		case "/dl/sig":
			w.Write(r.sig)
		case "/dl/apk":
			if r.hold != nil {
				<-r.hold
			}
			if r.cut > 0 {
				// Announce everything, send part, hang up.
				hj, _ := w.(http.Hijacker)
				conn, bw, err := hj.Hijack()
				if err != nil {
					return
				}
				defer conn.Close()
				fmt.Fprintf(bw, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n", len(r.body))
				bw.Write(r.body[:r.cut])
				bw.Flush()
				return
			}
			w.Header().Set("Content-Length", fmt.Sprint(len(r.body)))
			w.Write(r.body)
		default:
			http.NotFound(w, req)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// androidUpdater points the updater at srv, on the Android path, with a real
// release key and a private updates directory.
func androidUpdater(t *testing.T, srv *httptest.Server) (dir string, sk ed25519.PrivateKey) {
	t.Helper()
	idleUpdater(t)
	_, sk = armSigning(t)
	savedAPI, savedOS, savedDir := releaseAPI, updateGOOS, updatesDir
	t.Cleanup(func() { releaseAPI, updateGOOS, updatesDir = savedAPI, savedOS, savedDir; setStaged(nil) })
	releaseAPI = srv.URL + "/releases"
	updateGOOS = "android"
	dir = t.TempDir()
	updatesDir = func() (string, error) { return dir, nil }
	setStaged(nil)
	return dir, sk
}

// genuine fills in a correctly published release of body.
func (r *apkRelease) genuine(sk ed25519.PrivateKey) {
	r.sums = []byte(sha256hex(r.body) + "  " + r.asset + "\n")
	r.sig = ed25519.Sign(sk, r.sums)
}

func stage(t *testing.T, srv *httptest.Server, r *apkRelease, cur string, downgrade bool) (UpdateProgress, *StagedAPK) {
	t.Helper()
	b := &Bridge{ctx: context.Background()}
	run, ok := b.beginUpdate(true)
	if !ok {
		t.Fatal("could not start an update")
	}
	cv := UpdateView{Available: true, Current: cur, Latest: r.tag, Asset: r.asset, Download: srv.URL + "/dl/apk", Downgrade: downgrade}
	b.stageAPK(run, cv, cur)
	st, ok := StagedUpdate()
	if !ok {
		return b.UpdateState(), nil
	}
	return b.UpdateState(), &st
}

func apkBody() []byte { return []byte(strings.Repeat("PK\x03\x04 an android build\n", 4000)) }

func TestAPKUpdateStagesOnlyTheVerifiedBytes(t *testing.T) {
	r := &apkRelease{tag: "v1.3.0", asset: "concord-1.3.0-android.apk", body: apkBody()}
	srv := serveAPKRelease(t, r)
	dir, sk := androidUpdater(t, srv)
	r.genuine(sk)

	p, st := stage(t, srv, r, "v1.2.0", false)
	if p.Phase != "ready" || p.Install != "android" || st == nil {
		t.Fatalf("genuine release: phase %+v, staged %v", p, st)
	}
	if p.Done != int64(len(r.body)) || p.Total != int64(len(r.body)) {
		t.Fatalf("progress names %d of %d bytes, want %d", p.Done, p.Total, len(r.body))
	}
	if filepath.Dir(st.Path) != dir {
		t.Fatalf("staged at %s, outside the private updates dir %s", st.Path, dir)
	}
	got, err := hashFile(st.Path)
	if err != nil || got != sha256hex(r.body) || st.SHA256 != got {
		t.Fatalf("staged file hashes %s (%v), staged hash %s, manifest %s", got, err, st.SHA256, sha256hex(r.body))
	}
	if st.Version != "v1.3.0" || st.Size != int64(len(r.body)) {
		t.Fatalf("staged %+v", st)
	}
}

// Each way a download can be wrong, and the check that refuses it. Every case
// must end with nothing staged and nothing left on disk.
func TestAPKUpdateRefusals(t *testing.T) {
	cases := []struct {
		name      string
		bend      func(r *apkRelease, sk ed25519.PrivateKey)
		cur       string
		downgrade bool
		want      string
	}{
		{
			name: "tampered APK: bytes are not the ones the manifest covers",
			bend: func(r *apkRelease, sk ed25519.PrivateKey) {
				r.genuine(sk)
				r.body = append([]byte(nil), r.body...)
				r.body[100] ^= 0xff
			},
			want: errChecksumMismatch.Error(),
		},
		{
			name: "wrong signer: manifest signed by a key that is not ours",
			bend: func(r *apkRelease, _ ed25519.PrivateKey) {
				_, other, _ := ed25519.GenerateKey(rand.Reader)
				r.genuine(other)
			},
			want: errBadReleaseSignature.Error(),
		},
		{
			name: "manifest rewritten after signing",
			bend: func(r *apkRelease, sk ed25519.PrivateKey) {
				r.genuine(sk)
				r.body = []byte("an attacker's build")
				r.sums = []byte(sha256hex(r.body) + "  " + r.asset + "\n")
			},
			want: errBadReleaseSignature.Error(),
		},
		{
			name: "unsigned: the signature asset stripped",
			bend: func(r *apkRelease, sk ed25519.PrivateKey) {
				r.genuine(sk)
				r.sig = nil
			},
			want: errUnsignedRelease.Error(),
		},
		{
			name: "truncated download: the connection drops part way",
			bend: func(r *apkRelease, sk ed25519.PrivateKey) {
				r.genuine(sk)
				r.cut = len(r.body) / 2
			},
			want: "download:",
		},
		{
			name: "truncated download: a short body framed as complete",
			bend: func(r *apkRelease, sk ed25519.PrivateKey) {
				r.genuine(sk)
				r.body = r.body[:len(r.body)/2]
			},
			want: errChecksumMismatch.Error(),
		},
		{
			name: "downgrade: the release is older than the running build",
			bend: func(r *apkRelease, sk ed25519.PrivateKey) { r.genuine(sk) },
			cur:  "v1.4.0",
			want: errAPKNotNewer.Error(),
		},
		{
			name:      "downgrade: Back to stable below a dev build",
			bend:      func(r *apkRelease, sk ed25519.PrivateKey) { r.genuine(sk) },
			cur:       "v1.3.1-dev.2",
			downgrade: true,
			want:      errAPKNotNewer.Error(),
		},
		{
			name: "replay: an old genuine APK under a new tag",
			bend: func(r *apkRelease, sk ed25519.PrivateKey) {
				r.asset = "concord-1.1.0-android.apk"
				r.genuine(sk)
			},
			want: errAssetVersionSkew.Error(),
		},
		{
			name: "channel jump: a dev APK under a release tag",
			bend: func(r *apkRelease, sk ed25519.PrivateKey) {
				r.asset = "concord-1.3.0-dev.1-android.apk"
				r.genuine(sk)
			},
			want: errAssetVersionSkew.Error(),
		},
		{
			name: "manifest does not cover the APK",
			bend: func(r *apkRelease, sk ed25519.PrivateKey) {
				r.sums = []byte(sha256hex(r.body) + "  concord-linux-amd64-v1.3.0\n")
				r.sig = ed25519.Sign(sk, r.sums)
			},
			want: "not in SHA256SUMS",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := &apkRelease{tag: "v1.3.0", asset: "concord-1.3.0-android.apk", body: apkBody()}
			srv := serveAPKRelease(t, r)
			dir, sk := androidUpdater(t, srv)
			c.bend(r, sk)
			cur := c.cur
			if cur == "" {
				cur = "v1.2.0"
			}
			p, st := stage(t, srv, r, cur, c.downgrade)
			if st != nil {
				t.Fatalf("staged %+v", st)
			}
			if p.Phase != "error" || !strings.Contains(p.Error, c.want) {
				t.Fatalf("phase %q error %q, want an error containing %q", p.Phase, p.Error, c.want)
			}
			if ents, _ := os.ReadDir(dir); len(ents) != 0 {
				t.Fatalf("left on disk: %v", ents)
			}
		})
	}
}

// Cancel mid-download: the updater is idle at once, and the run that was
// cancelled neither stages its file nor writes over the idle state.
func TestAPKUpdateCancel(t *testing.T) {
	r := &apkRelease{tag: "v1.3.0", asset: "concord-1.3.0-android.apk", body: apkBody(), hold: make(chan struct{})}
	srv := serveAPKRelease(t, r)
	dir, sk := androidUpdater(t, srv)
	r.genuine(sk)

	b := &Bridge{ctx: context.Background()}
	run, _ := b.beginUpdate(true)
	cv := UpdateView{Available: true, Latest: r.tag, Asset: r.asset, Download: srv.URL + "/dl/apk"}
	done := make(chan struct{})
	go func() { b.stageAPK(run, cv, "v1.2.0"); close(done) }()
	time.Sleep(50 * time.Millisecond)
	if err := b.CancelUpdate(); err != nil {
		t.Fatal(err)
	}
	if p := b.UpdateState(); p.Phase != "idle" {
		t.Fatalf("after cancel: %+v", p)
	}
	close(r.hold)
	<-done
	if p := b.UpdateState(); p.Phase != "idle" {
		t.Fatalf("the cancelled run wrote over idle: %+v", p)
	}
	if _, ok := StagedUpdate(); ok {
		t.Fatal("a cancelled download was staged")
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Fatalf("left on disk: %v", ents)
	}
}

// The APK is taken by its exact name, never a lookalike sitting beside it.
func TestMatchAPK(t *testing.T) {
	assets := []assetRef{
		{"concord-1.3.0-android.apk.idsig", "u/idsig"},
		{"evil-concord-1.3.0-android.apk", "u/evil"},
		{"concord-linux-amd64-v1.3.0", "u/lin"},
		{"concord-1.3.0-android.apk", "u/apk"},
	}
	if url, name := matchAsset("android", assets); url != "u/apk" || name != "concord-1.3.0-android.apk" {
		t.Fatalf("matchAsset(android) = %q %q", url, name)
	}
	if url, _ := matchAsset("android", assets[:3]); url != "" {
		t.Fatalf("a lookalike was taken: %q", url)
	}
	for _, c := range []struct {
		tag, asset string
		ok         bool
	}{
		{"v1.3.0", "concord-1.3.0-android.apk", true},
		{"1.3.0", "concord-1.3.0-android.apk", true},
		{"v1.3.0-dev.2", "concord-1.3.0-dev.2-android.apk", true},
		{"v1.3.0-dev.2", "concord-1.3.0-dev.3-android.apk", false},
		{"v1.3.0-dev.2", "concord-1.3.0-android.apk", false},
		{"v1.3.1", "concord-1.3.0-android.apk", false},
		{"v1.3.0", "concord-v1.3.0-android.apk", false},
	} {
		if err := vetAPKAsset(c.tag, c.asset); (err == nil) != c.ok {
			t.Errorf("vetAPKAsset(%q, %q) = %v", c.tag, c.asset, err)
		}
	}
}

// Desktop: a cut transfer is named as one, and the download refuses to write
// through anything planted at its path.
func TestDownloadRefusesACutTransfer(t *testing.T) {
	idleUpdater(t)
	body := apkBody()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = http.ReadRequest(bufio.NewReader(c))
				fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n", len(body))
				c.Write(body[:len(body)/3])
			}(c)
		}
	}()
	b := &Bridge{ctx: context.Background()}
	run, _ := b.beginUpdate(true)
	path := filepath.Join(t.TempDir(), "concord.new-1")
	err = downloadWithProgress(run, "http://"+ln.Addr().String()+"/x", path, "v1.3.0")
	if err == nil {
		t.Fatal("a download cut at a third was accepted as complete")
	}
	if !errors.Is(err, errTruncatedDownload) && !strings.Contains(err.Error(), "EOF") {
		t.Fatalf("cut download: %v", err)
	}
}

// The previous binary is kept beside the new one as .bak.
func TestInstallKeepsThePreviousBinary(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "concord")
	os.WriteFile(exe, []byte("old build"), 0o755)
	os.WriteFile(exe+".bak", []byte("older build"), 0o755)
	tmp := filepath.Join(dir, "concord.new-1")
	os.WriteFile(tmp, []byte("new build"), 0o600)
	if err := installBinary(tmp, exe); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(exe); string(got) != "new build" {
		t.Fatalf("exe holds %q", got)
	}
	if got, _ := os.ReadFile(exe + ".bak"); string(got) != "old build" {
		t.Fatalf(".bak holds %q, want the build that was running", got)
	}
}

// A run cancelled while it was still resolving the release reaches stageAPK
// late, after the run that replaced it has staged its APK. It must leave that
// alone: it used to unstage it and delete the file, so "ready" had nothing
// behind it.
func TestALateLoserLeavesTheWinnersAPKStaged(t *testing.T) {
	r := &apkRelease{tag: "v1.3.0", asset: "concord-1.3.0-android.apk", body: apkBody()}
	srv := serveAPKRelease(t, r)
	_, sk := androidUpdater(t, srv)
	r.genuine(sk)

	b := &Bridge{ctx: context.Background()}
	cv := UpdateView{Available: true, Latest: r.tag, Asset: r.asset, Download: srv.URL + "/dl/apk"}
	loser, _ := b.beginUpdate(true)
	winner, _ := b.beginUpdate(true) // preempts the loser
	b.stageAPK(winner, cv, "v1.2.0")
	st, ok := StagedUpdate()
	if !ok {
		t.Fatalf("the winner staged nothing: %+v", b.UpdateState())
	}

	b.stageAPK(loser, cv, "v1.2.0")
	after, ok := StagedUpdate()
	if !ok || after != st {
		t.Fatalf("the late run changed what is staged: %+v, %v", after, ok)
	}
	if got, err := hashFile(st.Path); err != nil || got != st.SHA256 {
		t.Fatalf("the staged file after the late run: %q, %v", got, err)
	}
	if p := b.UpdateState(); p.Phase != "ready" {
		t.Fatalf("state after the late run: %+v", p)
	}
}
