package memepack

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pngBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.RGBA{255, 0, 0, 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func up(name string, data []byte) Upload {
	return Upload{Name: name, Data: base64.StdEncoding.EncodeToString(data)}
}

type zentry struct {
	name   string
	data   []byte
	store  bool
	mode   os.FileMode
	header func(*zip.FileHeader)
}

func zipOf(t *testing.T, entries ...zentry) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.store {
			h.Method = zip.Store
		}
		if e.mode != 0 {
			h.SetMode(e.mode)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestValidName(t *testing.T) {
	good := []string{"a.webp", "30b1gx.webp", "Drake_2-x.PNG.png", "x.jpg", "x.jpeg", "x.gif", "._x.png"}
	bad := []string{"", "a", "a.svg", "a.html", "../a.png", "a/b.png", `a\b.png`, "/a.png", "a .png",
		"a.png/", "a.PNG", "a.png\x00", "é.png", strings.Repeat("a", 200) + ".png"}
	for _, n := range good {
		if !ValidName(n) {
			t.Errorf("ValidName(%q) = false, want true", n)
		}
	}
	for _, n := range bad {
		if ValidName(n) {
			t.Errorf("ValidName(%q) = true, want false", n)
		}
	}
}

func TestSniff(t *testing.T) {
	if m, err := Sniff(pngBytes(t)); err != nil || m != "image/png" {
		t.Fatalf("png sniffed as %q, %v", m, err)
	}
	for _, b := range [][]byte{[]byte("<svg onload=alert(1)>"), []byte("<html>"), []byte("GIF"), {}} {
		if _, err := Sniff(b); !errors.Is(err, ErrNotImage) {
			t.Errorf("Sniff(%q) = %v, want ErrNotImage", b, err)
		}
	}
}

func TestImportImagesAndManifest(t *testing.T) {
	home := t.TempDir()
	p := pngBytes(t)
	manifest := `[{"file":"drake.png","label":"Drake","tags":["yes","no"],"captions":[{"x":0.7,"y":0.25,"w":0.48,"size":0.05,"style":"caption"}]},
	{"file":"missing.png","label":"Not brought"},
	{"file":"../evil.png","label":"Escape"}]`
	res, err := Import(home, []Upload{up("drake.png", p), up("cat_vibing.png", p), up("IMG_1.JPG", p), up("notes.txt", []byte("hi")),
		up("fake.png", []byte("<script>")), up("manifest.json", []byte(manifest))})
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 3 || res.Skipped != 2 || res.Total != 3 {
		t.Fatalf("result %+v, want 3 added, 2 skipped, 3 total", res)
	}
	list, err := List(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 || list[0].File != "drake.png" || list[0].Label != "Drake" || len(list[0].Tags) != 2 ||
		list[1].File != "IMG_1.jpg" || list[2].File != "cat_vibing.png" || list[2].Label != "cat vibing" {
		t.Fatalf("list %+v", list)
	}
	if _, err := os.Stat(filepath.Join(home, DirName, "fake.png")); !os.IsNotExist(err) {
		t.Fatal("a file that does not sniff as an image was written")
	}
	url, err := Image(home, "drake.png")
	if err != nil || !strings.HasPrefix(url, "data:image/png;base64,") {
		t.Fatalf("Image = %.40q, %v", url, err)
	}

	// A second import merges: a new one is added, an existing one replaced.
	res, err = Import(home, []Upload{up("drake.png", p), up("new.png", p)})
	if err != nil || res.Added != 1 || res.Replaced != 1 || res.Total != 4 {
		t.Fatalf("second import %+v, %v", res, err)
	}
	if err := RemoveAll(home); err != nil {
		t.Fatal(err)
	}
	if list, err := List(home); err != nil || len(list) != 0 {
		t.Fatalf("after RemoveAll: %v, %v", list, err)
	}
}

func TestImportNothing(t *testing.T) {
	home := t.TempDir()
	if _, err := Import(home, []Upload{up("a.txt", []byte("x"))}); !errors.Is(err, ErrNothingToImport) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(Dir(home)); !os.IsNotExist(err) {
		t.Fatal("folder created for an import with nothing in it")
	}
}

func TestManifestValidation(t *testing.T) {
	home := t.TempDir()
	dir := Dir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := pngBytes(t)
	for _, n := range []string{"ok.png", "nested.png"} {
		if err := os.WriteFile(filepath.Join(dir, n), p, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := `[{"file":"ok.png","label":"OK"},
	{"file":"../../etc/passwd","label":"x"},
	{"file":"/etc/hostname.png","label":"x"},
	{"file":"sub/ok.png","label":"x"},
	{"file":"ok.png","label":"duplicate"},
	{"file":"nested.png","captions":[{"x":{"deep":1}}]},
	{"file":"gone.png"}]`
	if err := os.WriteFile(filepath.Join(dir, ManifestName), []byte(m), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := List(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].File != "ok.png" || list[0].Label != "OK" {
		t.Fatalf("list %+v, want only ok.png", list)
	}
	for _, n := range []string{"../../etc/passwd", "../memes/ok.png", "sub/ok.png", "/etc/hostname.png", "ok.svg"} {
		if _, err := Image(home, n); !errors.Is(err, ErrBadName) {
			t.Errorf("Image(%q) = %v, want ErrBadName", n, err)
		}
	}

	// A manifest over its cap is refused.
	big := "[" + strings.Repeat(`{"file":"ok.png"},`, MaxManifestBytes/16) + `{"file":"ok.png"}]`
	if err := os.WriteFile(filepath.Join(dir, ManifestName), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := List(home); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized manifest: %v", err)
	}
}

func TestSymlinksNotFollowed(t *testing.T) {
	home := t.TempDir()
	outside := t.TempDir()
	dir := Dir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "secret.png")
	if err := os.WriteFile(secret, pngBytes(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "link.png")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestName), []byte(`[{"file":"link.png"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Image(home, "link.png"); !errors.Is(err, ErrNotRegular) {
		t.Fatalf("Image through a symlink: %v", err)
	}
	if list, _ := List(home); len(list) != 0 {
		t.Fatalf("a symlinked image was listed: %+v", list)
	}
	// A manifest that is a symlink is not read either.
	os.Remove(filepath.Join(dir, ManifestName))
	m := filepath.Join(outside, "m.json")
	os.WriteFile(m, []byte(`[{"file":"x.png"}]`), 0o600)
	os.Symlink(m, filepath.Join(dir, ManifestName))
	if _, err := List(home); !errors.Is(err, ErrNotRegular) {
		t.Fatalf("symlinked manifest: %v", err)
	}
	// An import replaces the symlink rather than writing through it.
	if _, err := Import(home, []Upload{up("link.png", []byte("GIF89a"+strings.Repeat("\x00", 20)))}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(secret); !bytes.Equal(got, pngBytes(t)) {
		t.Fatal("an import wrote through a symlink")
	}
	// The folder itself a symlink: refused, and removal takes the link only.
	home2 := t.TempDir()
	if err := os.Symlink(outside, Dir(home2)); err != nil {
		t.Fatal(err)
	}
	if _, err := Image(home2, "secret.png"); err == nil {
		t.Fatal("served an image through a symlinked folder")
	}
	if err := RemoveAll(home2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(secret); err != nil {
		t.Fatal("RemoveAll followed a symlinked folder:", err)
	}
}

func TestImageCap(t *testing.T) {
	home := t.TempDir()
	dir := Dir(home)
	os.MkdirAll(dir, 0o700)
	big := append(pngBytes(t), make([]byte, MaxImageBytes)...)
	os.WriteFile(filepath.Join(dir, "big.png"), big, 0o600)
	if _, err := Image(home, "big.png"); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized image: %v", err)
	}
	res, err := Import(home, []Upload{up("big2.png", big), up("small.png", pngBytes(t))})
	if err != nil || res.Added != 1 || res.Skipped != 1 {
		t.Fatalf("import with an oversized image: %+v, %v", res, err)
	}
}

func TestZipImport(t *testing.T) {
	home := t.TempDir()
	p := pngBytes(t)
	z := zipOf(t,
		zentry{name: "pack/", mode: os.ModeDir | 0o755},
		zentry{name: "pack/drake.png", data: p, store: true},
		zentry{name: "pack/manifest.json", data: []byte(`[{"file":"drake.png","label":"Drake"}]`)},
		zentry{name: "pack/readme.txt", data: []byte("hello")},
		zentry{name: "__MACOSX/pack/._drake.png", data: []byte("junk")},
		zentry{name: "pack/link.png", data: []byte("/etc/passwd"), mode: os.ModeSymlink | 0o777},
		zentry{name: "pack/other.gif", data: []byte("GIF89a" + strings.Repeat("\x00", 20))},
	)
	res, err := Import(home, []Upload{up("pack.zip", z)})
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 2 || res.Skipped != 3 {
		t.Fatalf("result %+v, want 2 added, 3 skipped", res)
	}
	list, _ := List(home)
	if len(list) != 2 || list[0].Label != "Drake" || list[1].File != "other.gif" {
		t.Fatalf("list %+v", list)
	}
	if _, err := os.Lstat(filepath.Join(Dir(home), "link.png")); !os.IsNotExist(err) {
		t.Fatal("a symlink entry was written")
	}
}

func TestZipTraversalRejected(t *testing.T) {
	p := pngBytes(t)
	for _, name := range []string{"../evil.png", "a/../../evil.png", "/abs/evil.png", `..\evil.png`, "C:/evil.png"} {
		home := t.TempDir()
		z := zipOf(t, zentry{name: "good.png", data: p}, zentry{name: name, data: p})
		if _, err := Import(home, []Upload{up("x.zip", z)}); !errors.Is(err, ErrUnsafeZip) {
			t.Errorf("%q: err = %v, want ErrUnsafeZip", name, err)
		}
		if _, err := os.Stat(Dir(home)); !os.IsNotExist(err) {
			t.Errorf("%q: something was written from an unsafe zip", name)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(home), "evil.png")); err == nil {
			t.Errorf("%q: escaped the folder", name)
		}
	}
}

func TestZipBombs(t *testing.T) {
	p := pngBytes(t)

	t.Run("ratio", func(t *testing.T) {
		// 3 MB of zeros behind a valid PNG header deflates to a few KB:
		// under the size cap, far over the ratio.
		bomb := append(append([]byte{}, p...), make([]byte, 3<<20)...)
		z := zipOf(t, zentry{name: "bomb.png", data: bomb})
		if _, err := Import(t.TempDir(), []Upload{up("b.zip", z)}); !errors.Is(err, ErrUnsafeZip) {
			t.Fatalf("err = %v, want ErrUnsafeZip", err)
		}
	})

	t.Run("entries", func(t *testing.T) {
		var es []zentry
		for i := 0; i <= MaxZipEntries; i++ {
			es = append(es, zentry{name: "d" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + ".txt"})
		}
		z := zipOf(t, es...)
		if _, err := Import(t.TempDir(), []Upload{up("e.zip", z)}); !errors.Is(err, ErrUnsafeZip) {
			t.Fatalf("err = %v, want ErrUnsafeZip", err)
		}
	})

	t.Run("lying header", func(t *testing.T) {
		// An entry whose header declares 100 bytes but whose stream inflates
		// to far more: the read stops at the declared size and the zip is
		// refused, nothing written.
		big := append(append([]byte{}, p...), bytes.Repeat([]byte{1, 2, 3, 4, 5, 6, 7}, 300000)...)
		real := zipOf(t, zentry{name: "x.png", data: big})
		zr, err := zip.NewReader(bytes.NewReader(real), int64(len(real)))
		if err != nil {
			t.Fatal(err)
		}
		f := zr.File[0]
		raw, err := f.OpenRaw()
		if err != nil {
			t.Fatal(err)
		}
		stream := new(bytes.Buffer)
		stream.ReadFrom(raw)
		var b bytes.Buffer
		zw := zip.NewWriter(&b)
		w, err := zw.CreateRaw(&zip.FileHeader{Name: "liar.png", Method: zip.Deflate,
			CompressedSize64: f.CompressedSize64, UncompressedSize64: 100, CRC32: f.CRC32})
		if err != nil {
			t.Fatal(err)
		}
		w.Write(stream.Bytes())
		zw.Close()
		home := t.TempDir()
		if _, err := Import(home, []Upload{up("l.zip", b.Bytes())}); !errors.Is(err, ErrUnsafeZip) {
			t.Fatalf("err = %v, want ErrUnsafeZip", err)
		}
		if _, err := os.Stat(Dir(home)); !os.IsNotExist(err) {
			t.Fatal("something was written from a lying zip")
		}
	})

	t.Run("total", func(t *testing.T) {
		// Honest images that add up past the import cap (lowered here so the
		// test zip stays small).
		defer func(old int64) { MaxImportBytes = old }(MaxImportBytes)
		MaxImportBytes = int64(len(p)) * 10
		var es []zentry
		for i := 0; i < 12; i++ {
			es = append(es, zentry{name: "img" + string(rune('a'+i)) + ".png", data: p, store: true})
		}
		home := t.TempDir()
		if _, err := Import(home, []Upload{up("t.zip", zipOf(t, es...))}); !errors.Is(err, ErrUnsafeZip) {
			t.Fatalf("err = %v, want ErrUnsafeZip", err)
		}
		if _, err := os.Stat(Dir(home)); !os.IsNotExist(err) {
			t.Fatal("something was written from an over-cap zip")
		}
	})

	t.Run("upload cap", func(t *testing.T) {
		huge := make([]byte, MaxZipBytes+1)
		if _, err := Import(t.TempDir(), []Upload{up("h.zip", huge)}); err == nil {
			t.Fatal("a zip over the upload cap was accepted")
		}
	})
}
