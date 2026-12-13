package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	stdimage "image"
	"regexp"
	"testing"

	"github.com/ZahakJ/concord/internal/imgmeta"
	"github.com/ZahakJ/concord/internal/imgmeta/imgfixture"
	"github.com/ZahakJ/concord/internal/store"
)

var (
	sentDimsRe  = regexp.MustCompile(`concord://attach/v[12]/[0-9a-f]{64}/[A-Za-z0-9_-]{75}/[a-z]+/(\d+)x(\d+)`)
	sentRiderRe = regexp.MustCompile(`\)\[lp\]\(concord://lp/v1/([A-Za-z0-9_-]+)\)`)
)

func photoURL(b []byte) string {
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(b)
}

func pixelSize(t *testing.T, b []byte) (int, int) {
	t.Helper()
	c, _, err := stdimage.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return c.Width, c.Height
}

// A 4000×3000 photo is sealed at 2048×1536 without its camera details, its
// token reserves the displayed (turned) size, and a preview rides after it
// that the store counts as a blob the message names.
func TestSentPhotoIsScaledWithPreview(t *testing.T) {
	svc, _, ch := cleanFixture(t)
	photo := imgfixture.PhotoJPEG(4000, 3000, 92)
	// Orientation 6: the composer measured it upright, 3000 wide.
	m, err := svc.SendAttachment(ch, photoURL(photo), 3000, 4000, "", false, "", "", "caption", "")
	if err != nil {
		t.Fatal(err)
	}
	full := sealedBytes(t, svc, ch, m.Content, sentImageRe)
	if w, h := pixelSize(t, full); w != 2048 || h != 1536 {
		t.Fatalf("sealed %dx%d", w, h)
	}
	for _, s := range []string{imgfixture.SecretGPS, imgfixture.SecretMake, imgfixture.SecretMakerNote, imgfixture.SecretThumb} {
		if bytes.Contains(full, []byte(s)) {
			t.Fatalf("%s survived", s)
		}
	}
	if d := sentDimsRe.FindStringSubmatch(m.Content); d == nil || d[1] != "1536" || d[2] != "2048" {
		t.Fatalf("token dims %v", d)
	}
	r := sentRiderRe.FindStringSubmatch(m.Content)
	if r == nil {
		t.Fatalf("no preview rider in %q", m.Content)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(r[1])
	var refs []imagePreviewRef
	if err := json.Unmarshal(raw, &refs); err != nil || len(refs) != 1 {
		t.Fatalf("rider %s: %v", raw, err)
	}
	if refs[0].Of != sentImageRe.FindStringSubmatch(m.Content)[1] || refs[0].Image.Type != "jpeg" {
		t.Fatalf("rider %s", raw)
	}
	pv, err := svc.fetchBlobPlaintext(ch, refs[0].Image.Blob, refs[0].Image.Keys)
	if err != nil {
		t.Fatal(err)
	}
	if w, h := pixelSize(t, pv); w != 480 || h != 360 {
		t.Fatalf("preview %dx%d", w, h)
	}
	if bytes.Contains(pv, []byte(imgfixture.SecretGPS)) {
		t.Fatal("preview carries GPS")
	}
	ids := store.BlobIDsIn(m.Content)
	if len(ids) != 2 || ids[1] != refs[0].Image.Blob {
		t.Fatalf("store sees %v", ids)
	}
	// The caption is still the message's text after the rider.
	if !bytes.HasSuffix([]byte(m.Content), []byte("\ncaption")) {
		t.Fatalf("content %q", m.Content)
	}
}

// "Send original" keeps the pixels' size, still without camera details.
func TestSendOriginalKeepsSize(t *testing.T) {
	svc, _, ch := cleanFixture(t)
	photo := imgfixture.PhotoJPEG(4000, 3000, 80)
	if len(photo) > maxAttachmentPlain {
		t.Skip("fixture over the inline cap")
	}
	m, err := svc.SendOriginalAttachment(ch, photoURL(photo), 3000, 4000, "", false, "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	full := sealedBytes(t, svc, ch, m.Content, sentImageRe)
	if w, h := pixelSize(t, full); w != 4000 || h != 3000 {
		t.Fatalf("sealed %dx%d", w, h)
	}
	clean, _ := imgmeta.Strip(photo)
	if !bytes.Equal(full, clean) {
		t.Fatal("original is not the cleaned input")
	}
	if d := sentDimsRe.FindStringSubmatch(m.Content); d == nil || d[1] != "3000" || d[2] != "4000" {
		t.Fatalf("token dims %v", d)
	}
}

// Editing a sent picture replaces its preview rider with the new one, and
// leaves no second rider behind.
func TestEditAttachmentReplacesRider(t *testing.T) {
	svc, _, ch := cleanFixture(t)
	m, err := svc.SendAttachment(ch, photoURL(imgfixture.PhotoJPEG(3000, 2000, 90)), 3000, 2000, "", false, "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.EditAttachment(ch, m.ID, photoURL(imgfixture.PhotoJPEG(2500, 2000, 90)), 2500, 2000); err != nil {
		t.Fatal(err)
	}
	got, ok, _ := svc.store.MessageByID(m.ID)
	if !ok {
		t.Fatal("message gone")
	}
	if n := len(sentRiderRe.FindAllString(got.Content, -1)); n != 1 {
		t.Fatalf("%d riders in %q", n, got.Content)
	}
}

func TestScaledDims(t *testing.T) {
	for _, c := range [][6]int{
		{4000, 3000, 2048, 1536, 2048, 1536},
		{3000, 4000, 2048, 1536, 1536, 2048}, // turned by its orientation tag
		{0, 0, 2048, 1536, 2048, 1536},
		{500, 500, 2048, 2048, 2048, 2048},
	} {
		if w, h := scaledDims(c[0], c[1], c[2], c[3]); w != c[4] || h != c[5] {
			t.Errorf("%v: %dx%d", c, w, h)
		}
	}
}
