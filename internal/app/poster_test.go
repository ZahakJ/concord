package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	stdimage "image"
	"image/jpeg"
	"os"
	"regexp"
	"testing"

	"github.com/ZahakJ/concord/internal/imgmeta/imgfixture"
	"github.com/ZahakJ/concord/internal/store"
)

var posterRiderRe = regexp.MustCompile(`\[file\]\(concord://file/v1/([0-9a-f]{64})/[^)]*\)\[lp\]\(concord://lp/v1/([A-Za-z0-9_-]+)\)`)

// A video sent with a poster carries it in a rider after the file token: the
// poster is cleaned, sealed, fetchable, and indexed as a blob the message
// names, and the measured size and length ride along.
func TestSendVideoCarriesPoster(t *testing.T) {
	svc, _, ch := cleanFixture(t)
	vid, err := os.ReadFile("../bmffmeta/testdata/android-fast.mp4")
	if err != nil {
		t.Fatal(err)
	}
	poster := imgfixture.JPEG() // planted GPS and all
	m, err := svc.SendVideo(ch, "data:video/mp4;base64,"+base64.StdEncoding.EncodeToString(vid), "clip.mp4", "", "look", "",
		"clean", "data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(poster), 1920, 1080, 12500)
	if err != nil {
		t.Fatal(err)
	}
	r := posterRiderRe.FindStringSubmatch(m.Content)
	if r == nil {
		t.Fatalf("no poster rider in %q", m.Content)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(r[2])
	var refs []posterRef
	if err := json.Unmarshal(raw, &refs); err != nil || len(refs) != 1 {
		t.Fatalf("rider %s: %v", raw, err)
	}
	ref := refs[0]
	if ref.Of != r[1] || ref.W != 1920 || ref.H != 1080 || ref.DurMS != 12500 || ref.Image.Type != "jpeg" {
		t.Fatalf("rider %s", raw)
	}
	got, err := svc.fetchBlobPlaintext(ch, ref.Image.Blob, ref.Image.Keys)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(got, []byte(imgfixture.SecretGPS)) || bytes.Contains(got, []byte(imgfixture.SecretMake)) {
		t.Fatal("poster carries camera details")
	}
	if ids := store.BlobIDsIn(m.Content); len(ids) != 2 || ids[1] != ref.Image.Blob {
		t.Fatalf("store sees %v", ids)
	}
	if !bytes.HasSuffix([]byte(m.Content), []byte("\nlook")) {
		t.Fatalf("content %q", m.Content)
	}
}

// What is not a small picture is no poster, and the video goes regardless.
func TestSendVideoRefusesOddPosters(t *testing.T) {
	svc, _, ch := cleanFixture(t)
	vid, err := os.ReadFile("../bmffmeta/testdata/android-fast.mp4")
	if err != nil {
		t.Fatal(err)
	}
	vurl := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(vid)
	var bigBuf bytes.Buffer
	if err := jpeg.Encode(&bigBuf, stdimage.NewGray(stdimage.Rect(0, 0, 2400, 1200)), nil); err != nil {
		t.Fatal(err)
	}
	big := bigBuf.Bytes()
	for name, p := range map[string]string{
		"not an image":    "data:text/html;base64,PGI+aGk8L2I+",
		"wider than 1920": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(big),
		"declared png":    "data:image/png;base64," + base64.StdEncoding.EncodeToString(imgfixture.JPEG()),
		"garbage":         "data:image/jpeg;base64,AAAA",
	} {
		m, err := svc.SendVideo(ch, vurl, "clip.mp4", "", "", "", "clean", p, 0, 0, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if posterRiderRe.MatchString(m.Content) {
			t.Fatalf("%s: became a poster", name)
		}
	}
	if _, err := svc.SendVideo(ch, vurl, "clip.mp4", "", "", "", "sideways", "", 0, 0, 0); err == nil {
		t.Fatal("an unknown mode was accepted")
	}
}
