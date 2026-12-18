package app

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	goimage "image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mirrorPNG(t *testing.T) []byte {
	t.Helper()
	img := goimage.NewNRGBA(goimage.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.NRGBA{255, 0, 0, 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// mirrorHugePNG is mirrorPNG whose header claims w by h: the pixels are not there,
// and nothing may try to decode them.
func mirrorHugePNG(t *testing.T, w, h uint32) []byte {
	b := mirrorPNG(t)
	// IHDR: 8-byte signature, 4 length, 4 type, then width and height.
	binary.BigEndian.PutUint32(b[16:], w)
	binary.BigEndian.PutUint32(b[20:], h)
	binary.BigEndian.PutUint32(b[29:], crc32.ChecksumIEEE(b[12:29]))
	return b
}

func sealFile(t *testing.T, w *mirrorWorld, dir, name string, body []byte, display string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
		t.Fatal(err)
	}
	tok, _, err := w.s.SealMirroredFile(mgGuild, dir, name, display, 0)
	if err != nil {
		t.Fatalf("seal %s: %v", name, err)
	}
	return tok
}

func fileMime(t *testing.T, tok string) string {
	t.Helper()
	parts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(tok, "[file](concord://file/v1/"), ")"), "/")
	if len(parts) != 5 {
		t.Fatalf("not a file token: %q", tok)
	}
	m, err := b64url.DecodeString(parts[3])
	if err != nil {
		t.Fatal(err)
	}
	return string(m)
}

// The type comes from the bytes, never the name (6.2).
func TestTypeFromBytes(t *testing.T) {
	w := newMirrorWorld(t)
	dir := t.TempDir()
	if tok := sealFile(t, w, dir, "a", mirrorPNG(t), "holiday.exe"); !strings.HasPrefix(tok, "![image](concord://attach/v1/") || !strings.HasSuffix(tok, "/png/2x2)") {
		t.Fatalf("a PNG named .exe: %q", tok)
	}
	tok := sealFile(t, w, dir, "b", []byte("MZ\x90\x00 this is a program, not a picture"), "cat.png")
	if !strings.HasPrefix(tok, "[file](") || fileMime(t, tok) == "image/png" {
		t.Fatalf("a program named .png: %q (%s)", tok, fileMime(t, tok))
	}
	if tok := sealFile(t, w, dir, "c", []byte("%PDF-1.7\n..."), "x.jpg"); fileMime(t, tok) != "application/pdf" {
		t.Fatalf("a PDF named .jpg: %s", fileMime(t, tok))
	}
}

// A picture whose header claims more pixels than are ever shown goes as a
// file; its size is read from the header, never by decoding (6.2).
func TestHugeDimensionsNeverDecoded(t *testing.T) {
	w := newMirrorWorld(t)
	dir := t.TempDir()
	tok := sealFile(t, w, dir, "bomb", mirrorHugePNG(t, 60000, 60000), "bomb.png")
	if !strings.HasPrefix(tok, "[file](") {
		t.Fatalf("a 3.6-gigapixel picture went inline: %q", tok)
	}
	if tok := sealFile(t, w, dir, "ok", mirrorHugePNG(t, 4000, 3000), "ok.png"); !strings.HasPrefix(tok, "![image](") {
		t.Fatalf("a 12-megapixel picture did not go inline: %q", tok)
	}
}

// The download is opened with the importer's no-links walk: a link in the
// temporary directory leads nowhere (6.2).
func TestTempFileNoLinksWalk(t *testing.T) {
	w := newMirrorWorld(t)
	dir, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret")
	if err := os.WriteFile(secret, []byte("the owner's private key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "dl-link")); err != nil {
		t.Skip("no symlinks here")
	}
	for _, name := range []string{"dl-link", "../" + filepath.Base(outside) + "/secret", secret} {
		if _, _, err := w.s.SealMirroredFile(mgGuild, dir, name, "x", 0); err == nil {
			t.Fatalf("%q was sealed", name)
		}
	}
}

// The pool is held under its limit by unpinning the oldest (6.3).
func TestPoolUnpinsOldest(t *testing.T) {
	w := newMirrorWorld(t)
	dir := t.TempDir()
	var blobs []string
	for i, n := range []int{400, 400, 400} {
		body := bytes.Repeat([]byte{byte('a' + i)}, n)
		if err := os.WriteFile(filepath.Join(dir, "f"), body, 0o600); err != nil {
			t.Fatal(err)
		}
		tok, unpinned, err := w.s.SealMirroredFile(mgGuild, dir, "f", "f.bin", 1000)
		if err != nil {
			t.Fatal(err)
		}
		if want := map[int]int{0: 0, 1: 0, 2: 1}[i]; unpinned != want {
			t.Fatalf("file %d unpinned %d, want %d", i, unpinned, want)
		}
		blobs = append(blobs, strings.Split(strings.TrimPrefix(tok, "[file](concord://file/v1/"), "/")[0])
	}
	if size, _ := w.s.store.MirrorPoolSize(mgGuild); size != 800 {
		t.Fatalf("pool %d bytes", size)
	}
	for i, b := range blobs {
		pinned, ok, err := w.s.store.AttachmentPinned(b)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		if pinned != (i > 0) {
			t.Fatalf("blob %d pinned=%v", i, pinned)
		}
	}
}
