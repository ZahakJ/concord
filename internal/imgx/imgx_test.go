package imgx

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/color/palette"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math/rand"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/ZahakJ/concord/internal/imgmeta/imgfixture"
)

func noise(w, h int, seed int64) *image.RGBA {
	r := rand.New(rand.NewSource(seed))
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	r.Read(img.Pix)
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	return img
}

func encPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func encJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// checkOut asserts the output is a baseline JPEG that decodes, within the
// caps, holding nothing but the frame.
func checkOut(t *testing.T, p Picture, side, maxBytes int) {
	t.Helper()
	if len(p.JPEG) == 0 || len(p.JPEG) > maxBytes {
		t.Fatalf("size %d, cap %d", len(p.JPEG), maxBytes)
	}
	if p.W < 1 || p.H < 1 || p.W > side || p.H > side {
		t.Fatalf("dims %dx%d, side %d", p.W, p.H, side)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(p.JPEG))
	if err != nil {
		t.Fatalf("output does not decode: %v", err)
	}
	if cfg.Width != p.W || cfg.Height != p.H {
		t.Fatalf("reported %dx%d, JPEG says %dx%d", p.W, p.H, cfg.Width, cfg.Height)
	}
	// Baseline (SOF0) and no APPn but JFIF, no comment.
	b := p.JPEG
	i := 2
	sawSOF0 := false
	for i+4 <= len(b) && b[i] == 0xFF {
		m := b[i+1]
		if m == 0xDA {
			break
		}
		n := int(binary.BigEndian.Uint16(b[i+2:]))
		switch {
		case m == 0xC0:
			sawSOF0 = true
		case m >= 0xC1 && m <= 0xCF && m != 0xC4 && m != 0xC8 && m != 0xCC:
			t.Fatalf("not baseline: SOF %#x", m)
		case m == 0xE0:
			if !bytes.HasPrefix(b[i+4:], []byte("JFIF\x00")) {
				t.Fatalf("APP0 that is not JFIF")
			}
		case m >= 0xE1 && m <= 0xEF, m == 0xFE:
			t.Fatalf("metadata segment %#x in output", m)
		}
		i += 2 + n
	}
	if !sawSOF0 {
		t.Fatal("no baseline frame header")
	}
}

func TestThumbAndFullOfEachFormat(t *testing.T) {
	webpLossy, _ := os.ReadFile("testdata/blue-purple-pink.lossy.webp")
	webpAlpha, _ := os.ReadFile("testdata/gopher-doc.with-alpha.lossless.webp")
	cmyk, _ := os.ReadFile("testdata/video-001.cmyk.jpeg")
	cases := map[string][]byte{
		"png":        encPNG(t, noise(900, 600, 1)),
		"jpeg":       encJPEG(t, noise(700, 1200, 2)),
		"webp lossy": webpLossy,
		"webp alpha": webpAlpha,
		"cmyk jpeg":  cmyk,
	}
	for _, f := range imgfixture.All() {
		cases["fixture "+f.Name] = f.Bytes
	}
	for name, src := range cases {
		if len(src) == 0 {
			t.Fatalf("%s: missing fixture", name)
		}
		th, err := Thumb(src)
		if err != nil {
			t.Fatalf("%s thumb: %v", name, err)
		}
		checkOut(t, th, ThumbSide, ThumbBytes)
		full, err := Full(src)
		if err != nil {
			t.Fatalf("%s full: %v", name, err)
		}
		checkOut(t, full, FullSide, FullBytes)
	}
}

// Noise that no quality fits under the cap: quality steps down, then size,
// and the result still lands under the cap.
func TestNoiseIsShrunkToTheByteCap(t *testing.T) {
	img := noise(600, 600, 3)
	const cap = 6 << 10
	p, err := encodeFit(img, 0, ThumbSide, cap, thumbQualities)
	if err != nil {
		t.Fatal(err)
	}
	checkOut(t, p, ThumbSide, cap)
	if p.W >= ThumbSide {
		t.Fatalf("fitted %d bytes at %d px; the size step was not exercised", cap, p.W)
	}
	// A cap nothing can meet is a chip, not a loop.
	if _, err := encodeFit(img, 0, ThumbSide, 100, thumbQualities); err != ErrChip {
		t.Fatalf("impossible cap: %v", err)
	}
	// And the real thumb of the same noise is within its caps.
	th, err := Thumb(encPNG(t, noise(2000, 2000, 3)))
	if err != nil {
		t.Fatal(err)
	}
	checkOut(t, th, ThumbSide, ThumbBytes)
}

func TestSmallPictureIsNotEnlarged(t *testing.T) {
	th, err := Thumb(encPNG(t, noise(20, 10, 4)))
	if err != nil {
		t.Fatal(err)
	}
	if th.W != 20 || th.H != 10 {
		t.Fatalf("got %dx%d, want 20x10", th.W, th.H)
	}
}

// The fixture is a phone JPEG of 64×40 carrying orientation 6 and secrets in
// EXIF, XMP, IPTC, ICC, a comment and a trailer: it comes out 40×64 with none
// of them.
func TestOrientationAppliedAndMetadataGone(t *testing.T) {
	src := imgfixture.JPEG()
	p, err := Full(src)
	if err != nil {
		t.Fatal(err)
	}
	if p.W != 40 || p.H != 64 {
		t.Fatalf("got %dx%d, want 40x64 (orientation 6 applied)", p.W, p.H)
	}
	for _, s := range []string{imgfixture.SecretMake, imgfixture.SecretGPS, imgfixture.SecretXMP, imgfixture.SecretIPTC, imgfixture.SecretComment, imgfixture.SecretTrailer, imgfixture.SecretThumb} {
		if bytes.Contains(p.JPEG, []byte(s)) {
			t.Fatalf("output carries %q", s)
		}
	}
}

func TestOrientImageEveryValue(t *testing.T) {
	// A 3×2 picture with a distinct pixel at stored (0,0); where it lands
	// tells the transform.
	src := image.NewRGBA(image.Rect(0, 0, 3, 2))
	src.Set(0, 0, color.RGBA{255, 0, 0, 255})
	want := map[int]image.Point{
		1: {0, 0}, 2: {2, 0}, 3: {2, 1}, 4: {0, 1},
		5: {0, 0}, 6: {1, 0}, 7: {1, 2}, 8: {0, 2},
	}
	for o, at := range want {
		out := orientImage(src, o)
		if o >= 5 && (out.Bounds().Dx() != 2 || out.Bounds().Dy() != 3) {
			t.Fatalf("o=%d: %v", o, out.Bounds())
		}
		if c := out.RGBAAt(at.X, at.Y); c.R != 255 {
			t.Fatalf("o=%d: marked pixel not at %v", o, at)
		}
	}
}

func TestSixteenBitPNG(t *testing.T) {
	img := image.NewRGBA64(image.Rect(0, 0, 300, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 300; x++ {
			img.SetRGBA64(x, y, color.RGBA64{uint16(x * 200), uint16(y * 300), 0x8000, 0xFFFF})
		}
	}
	src := encPNG(t, img)
	p, err := Thumb(src)
	if err != nil {
		t.Fatal(err)
	}
	checkOut(t, p, ThumbSide, ThumbBytes)
}

func TestAnimatedGIFGivesTheFirstFrame(t *testing.T) {
	frame := func(c color.Color) *image.Paletted {
		p := image.NewPaletted(image.Rect(0, 0, 40, 40), palette.Plan9)
		for i := range p.Pix {
			p.Pix[i] = uint8(p.Palette.Index(c))
		}
		return p
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, &gif.GIF{
		Image: []*image.Paletted{frame(color.RGBA{255, 0, 0, 255}), frame(color.RGBA{0, 0, 255, 255})},
		Delay: []int{10, 10},
	}); err != nil {
		t.Fatal(err)
	}
	p, err := Thumb(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(p.JPEG))
	if err != nil {
		t.Fatal(err)
	}
	r, _, bl, _ := img.At(20, 20).RGBA()
	if r < 0xC000 || bl > 0x4000 {
		t.Fatalf("not the first (red) frame: r=%#x b=%#x", r, bl)
	}
}

// pngWithHeader is a PNG whose IHDR claims w×h, followed by no real data.
func pngWithHeader(w, h uint32) []byte { return pngWithDepth(w, h, 8) }

func pngWithDepth(w, h uint32, depth byte) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr, w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = depth, 6 // RGBA
	chunk := func(typ string, data []byte) {
		var n [4]byte
		binary.BigEndian.PutUint32(n[:], uint32(len(data)))
		b.Write(n[:])
		b.WriteString(typ)
		b.Write(data)
		crc := crc32.NewIEEE()
		crc.Write([]byte(typ))
		crc.Write(data)
		binary.BigEndian.PutUint32(n[:], crc.Sum32())
		b.Write(n[:])
	}
	chunk("IHDR", ihdr)
	chunk("IEND", nil)
	return b.Bytes()
}

// A header that declares a huge picture is refused before a pixel is
// decoded: no 16384×16384×8 bytes are allocated for a 60-byte file.
func TestHugeDeclaredSizeRefusedBeforeDecode(t *testing.T) {
	for _, wh := range [][2]uint32{{16385, 10}, {10, 16385}, {5000, 5000}, {1 << 30, 1 << 30}} {
		if _, err := Thumb(pngWithHeader(wh[0], wh[1])); err != ErrChip {
			t.Fatalf("%v: got %v, want chip", wh, err)
		}
	}
	if !withinCaps(4000, 3000) || withinCaps(4001, 3000) {
		t.Fatal("12 MP is the cap")
	}
}

// Pictures whose decode holds more a pixel are capped at 8 MP, read from
// the header: progressive and CMYK JPEGs, 16-bit PNGs.
func TestHeavyPicturesHaveTheLowerCap(t *testing.T) {
	base := encJPEG(t, noise(64, 48, 9))
	prog := append([]byte(nil), base...)
	i := bytes.Index(prog, []byte{0xFF, 0xC0})
	if i < 0 {
		t.Fatal("no SOF0")
	}
	prog[i+1] = 0xC2
	cmyk, err := os.ReadFile("testdata/video-001.cmyk.jpeg")
	if err != nil {
		t.Fatal(err)
	}
	img16 := image.NewRGBA64(image.Rect(0, 0, 8, 8))
	cases := map[string]struct {
		src []byte
		cap int64
	}{
		"baseline jpeg":    {base, MaxPixels},
		"progressive jpeg": {prog, MaxHeavyPixels},
		"cmyk jpeg":        {cmyk, MaxHeavyPixels},
		"8-bit png":        {encPNG(t, noise(8, 8, 1)), MaxPixels},
		"16-bit png":       {encPNG(t, img16), MaxHeavyPixels},
	}
	for name, c := range cases {
		if got := pixelCap(c.src); got != c.cap {
			t.Fatalf("%s: cap %d, want %d", name, got, c.cap)
		}
	}
	// A 16-bit PNG declaring 9 MP is refused before decoding; at 8-bit the
	// same size passes the caps (and fails later, on its missing data).
	h16 := pngWithDepth(3000, 3000, 16)
	if _, _, err := decode(h16); err != ErrChip {
		t.Fatalf("16-bit 9 MP: %v", err)
	}
	if _, _, err := decode(pngWithHeader(3000, 3000)); err == ErrChip {
		t.Fatal("8-bit 9 MP refused by the caps")
	}
}

func TestDamagedAndForeignInputIsAChip(t *testing.T) {
	good := encJPEG(t, noise(200, 100, 5))
	goodPNG := encPNG(t, noise(200, 100, 6))
	cases := map[string][]byte{
		"empty":           nil,
		"wrong magic":     append([]byte("XXXX"), good[4:]...),
		"text":            []byte(strings.Repeat("hello ", 100)),
		"bmp":             append([]byte("BM"), make([]byte, 100)...),
		"svg":             []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`),
		"heic":            append([]byte("\x00\x00\x00\x18ftypheic"), make([]byte, 64)...),
		"jpeg cut":        good[:len(good)/3],
		"jpeg header":     good[:20],
		"png cut":         goodPNG[:len(goodPNG)/2],
		"riff not webp":   []byte("RIFF\x10\x00\x00\x00WAVEfmt "),
		"webp truncated":  []byte("RIFF\x10\x00\x00\x00WEBPVP8 "),
		"gif header only": []byte("GIF89a\x10\x00\x10\x00"),
	}
	for name, src := range cases {
		if _, err := Thumb(src); err != ErrChip {
			t.Errorf("%s: got %v, want chip", name, err)
		}
	}
	// Random corruption of a good file never panics and either works or is
	// a chip.
	r := rand.New(rand.NewSource(7))
	for i := 0; i < 300; i++ {
		src := append([]byte(nil), goodPNG...)
		if i%2 == 0 {
			src = append([]byte(nil), good...)
		}
		for k := 0; k < 1+r.Intn(8); k++ {
			src[2+r.Intn(len(src)-2)] = byte(r.Intn(256))
		}
		p, err := Thumb(src)
		if err != nil && err != ErrChip {
			t.Fatalf("corrupt %d: %v", i, err)
		}
		if err == nil {
			checkOut(t, p, ThumbSide, ThumbBytes)
		}
	}
}

func TestOneDecodeAtATime(t *testing.T) {
	sem <- struct{}{} // a decode is running
	if _, err := Thumb(encPNG(t, noise(10, 10, 8))); err != ErrBusy {
		<-sem
		t.Fatalf("got %v, want busy", err)
	}
	<-sem
	// Concurrent callers: every one either succeeds or is busy, never both
	// inside at once.
	src := encPNG(t, noise(600, 600, 9))
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, busy := 0, 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := Full(src)
			mu.Lock()
			defer mu.Unlock()
			switch err {
			case nil:
				ok++
			case ErrBusy:
				busy++
			default:
				t.Errorf("unexpected %v", err)
			}
		}()
	}
	wg.Wait()
	if ok == 0 || ok+busy != 8 {
		t.Fatalf("ok %d busy %d", ok, busy)
	}
}

func TestJPEGOrientationReader(t *testing.T) {
	if o := jpegOrientation(imgfixture.JPEG()); o != imgfixture.Orientation {
		t.Fatalf("got %d, want %d", o, imgfixture.Orientation)
	}
	if o := jpegOrientation(encJPEG(t, noise(8, 8, 10))); o != 0 {
		t.Fatalf("plain JPEG: %d", o)
	}
	// A segment length running past the end stops the walk.
	if o := jpegOrientation([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0xFF, 0xFF, 'E', 'x'}); o != 0 {
		t.Fatalf("overrun: %d", o)
	}
}

// N1: a frame header the scan cannot find (a junk byte between segments,
// which Go's decoder skips) gets the lower cap.
func TestUnfoundFrameIsHeavy(t *testing.T) {
	src := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x04, 0x00, 0x00, 0x00, 0xFF, 0xC2, 0x00, 0x11, 0x08, 0x10, 0x00, 0x10, 0x00, 0x03, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	if !heavy(src) {
		t.Fatal("a JPEG with no frame header found should be heavy")
	}
}
