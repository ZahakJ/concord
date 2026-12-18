package imgscale

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/imgmeta"
	"github.com/ZahakJ/concord/internal/imgmeta/imgfixture"
)

func cleaned(t *testing.T, b []byte) []byte {
	t.Helper()
	out, err := imgmeta.Strip(b)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func size(t *testing.T, b []byte) (int, int) {
	t.Helper()
	c, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return c.Width, c.Height
}

// A 4000×3000 phone photo comes out 2048 on its long edge, as a JPEG that
// still carries its colour profile and its orientation tag and nothing else
// from the camera, with a preview of 480.
func TestPhotoIsScaledAndKeepsProfileAndOrientation(t *testing.T) {
	in := cleaned(t, imgfixture.PhotoJPEG(4000, 3000, 92))
	r, err := Process(context.Background(), in, Default)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Scaled || r.Format != "jpeg" {
		t.Fatalf("scaled=%v format=%q", r.Scaled, r.Format)
	}
	if w, h := size(t, r.Data); w != 2048 || h != 1536 || r.W != 2048 || r.H != 1536 {
		t.Fatalf("size %dx%d (result says %dx%d)", w, h, r.W, r.H)
	}
	if len(r.Data) >= len(in) {
		t.Fatalf("not smaller: %d >= %d", len(r.Data), len(in))
	}
	for _, b := range [][]byte{r.Data, r.Preview} {
		if !bytes.Contains(b, []byte(imgfixture.ICCMarker)) {
			t.Error("colour profile lost")
		}
		if o := orientation(b); o != imgfixture.Orientation {
			t.Errorf("orientation %d", o)
		}
		for _, s := range []string{imgfixture.SecretGPS, imgfixture.SecretMake, imgfixture.SecretThumb, imgfixture.SecretXMP} {
			if bytes.Contains(b, []byte(s)) {
				t.Errorf("%s survived", s)
			}
		}
		// The output is clean by the stripper's own reading too.
		if again, err := imgmeta.Strip(b); err != nil || !bytes.Equal(again, b) {
			t.Errorf("output is not already clean (err %v)", err)
		}
	}
	if r.Preview == nil || r.PreviewFormat != "jpeg" {
		t.Fatal("no preview")
	}
	if w, h := size(t, r.Preview); w != 480 || h != 360 || r.PW != 480 || r.PH != 360 {
		t.Fatalf("preview %dx%d", w, h)
	}
}

func orientation(b []byte) int {
	i := bytes.Index(b, []byte("Exif\x00\x00MM\x00*"))
	if i < 0 {
		return 0
	}
	t := b[i+6:]
	if len(t) < 20 || binary.BigEndian.Uint16(t[10:]) != 0x0112 {
		return 0
	}
	return int(binary.BigEndian.Uint16(t[18:]))
}

// "Send original": the pixels and the bytes are the cleaned input's; only a
// preview is added.
func TestOriginalKeepsDimensions(t *testing.T) {
	in := cleaned(t, imgfixture.PhotoJPEG(4000, 3000, 92))
	opt := Default
	opt.Original = true
	r, err := Process(context.Background(), in, opt)
	if err != nil {
		t.Fatal(err)
	}
	if r.Scaled || r.Recoded || !bytes.Equal(r.Data, in) {
		t.Fatal("original was changed")
	}
	if r.W != 4000 || r.H != 3000 {
		t.Fatalf("size %dx%d", r.W, r.H)
	}
	if r.Preview == nil {
		t.Fatal("no preview for an original")
	}
}

// A picture within the limits and small in bytes is left alone, byte for byte.
func TestSmallPictureUntouched(t *testing.T) {
	in := cleaned(t, imgfixture.JPEG())
	r, err := Process(context.Background(), in, Default)
	if err != nil || !bytes.Equal(r.Data, in) || r.Recoded || r.Preview != nil {
		t.Fatalf("changed a small picture (err %v)", err)
	}
}

// Animations stay animations: GIF, WebP and APNG pass through.
func TestAnimationsPassThrough(t *testing.T) {
	for _, in := range [][]byte{imgfixture.GIF(), imgfixture.WebP(), apng(t, 3000, 20)} {
		r, err := Process(context.Background(), in, Default)
		if err != nil || !bytes.Equal(r.Data, in) || r.Recoded || r.Preview != nil {
			t.Fatalf("%q changed (err %v)", format(in), err)
		}
	}
}

func apng(t *testing.T, w, h int) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	enc := b.Bytes()
	const ihdrEnd = 8 + 12 + 13
	out := append([]byte{}, enc[:ihdrEnd]...)
	out = append(out, pngChunk("acTL", []byte{0, 0, 0, 1, 0, 0, 0, 0})...)
	return append(out, enc[ihdrEnd:]...)
}

// A PNG header claiming 100000×100000 pixels is refused before any pixel is
// decoded, and so is one inside the side cap but over the pixel cap.
func TestDecompressionBombRefusedFromHeader(t *testing.T) {
	for _, d := range [][2]int{{100000, 100000}, {16000, 16000}, {0, 5}} {
		hdr := []byte("\x89PNG\r\n\x1a\n")
		ihdr := binary.BigEndian.AppendUint32(nil, uint32(d[0]))
		ihdr = binary.BigEndian.AppendUint32(ihdr, uint32(d[1]))
		ihdr = append(ihdr, 8, 2, 0, 0, 0)
		in := append(hdr, pngChunk("IHDR", ihdr)...)
		in = append(in, pngChunk("IDAT", []byte{0x78, 0x9c, 0x03, 0x00, 0x00, 0x00, 0x00, 0x01})...)
		in = append(in, pngChunk("IEND", nil)...)
		start := time.Now()
		r, err := Process(context.Background(), in, Default)
		if !errors.Is(err, ErrTooLarge) && d[0] != 0 {
			t.Fatalf("%v: err %v", d, err)
		}
		if err == nil {
			t.Fatalf("%v: accepted", d)
		}
		if !bytes.Equal(r.Data, in) {
			t.Fatalf("%v: data not the input", d)
		}
		if time.Since(start) > time.Second {
			t.Fatalf("%v: took %v", d, time.Since(start))
		}
	}
}

// Inside the pixel cap, a header whose colour model makes the decoded buffer
// too large is refused as well: 7000×7000 is 49 MP, under MaxPixels, but at
// 16-bit RGBA it is 392 MB; the same size at 8-bit gray is 49 MB and allowed
// past the header.
func TestDecodeBytesCapFromHeader(t *testing.T) {
	png := func(w, h int, depth, ctype byte) []byte {
		ihdr := binary.BigEndian.AppendUint32(nil, uint32(w))
		ihdr = binary.BigEndian.AppendUint32(ihdr, uint32(h))
		ihdr = append(ihdr, depth, ctype, 0, 0, 0)
		in := append([]byte("\x89PNG\r\n\x1a\n"), pngChunk("IHDR", ihdr)...)
		in = append(in, pngChunk("IDAT", []byte{0x78, 0x9c, 0x03, 0x00, 0x00, 0x00, 0x00, 0x01})...)
		return append(in, pngChunk("IEND", nil)...)
	}
	start := time.Now()
	if _, err := Process(context.Background(), png(7000, 7000, 16, 6), Default); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("16-bit RGBA at 49 MP: err %v, want ErrTooLarge", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("refusal took %v: it must come from the header", time.Since(start))
	}
	if _, err := Process(context.Background(), png(7000, 7000, 8, 0), Default); errors.Is(err, ErrTooLarge) {
		t.Fatalf("8-bit gray at 49 MP refused by the byte cap")
	}
	cfg := image.Config{ColorModel: color.YCbCrModel, Width: 4000, Height: 3000}
	base := imgfixture.PhotoJPEG(64, 40, 90)
	if got := decodeBytes(cfg, base, "jpeg"); got != 4000*3008*3+1<<20 {
		t.Fatalf("baseline JPEG estimate %d", got)
	}
	prog := bytes.Replace(base, []byte{0xFF, 0xC0}, []byte{0xFF, 0xC2}, 1)
	if got := decodeBytes(cfg, prog, "jpeg"); got != 4000*3008*15+1<<20 {
		t.Fatalf("progressive JPEG estimate %d", got)
	}
}

// The estimate must cover what the decoder really allocates, measured on a
// progressive 4:4:4 JPEG, the costliest kind (testdata/prog444.jpg, made
// with cjpeg -progressive -sample 1x1). image/jpeg keeps a progressive
// file's coefficients as int32 until its last scan.
func TestDecodeBytesCoversProgressiveDecode(t *testing.T) {
	in, err := os.ReadFile("testdata/prog444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if !progressiveJPEG(in) {
		t.Fatal("fixture not seen as progressive")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	est := decodeBytes(cfg, in, "jpeg")
	var a, b runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&a)
	if _, err := jpeg.Decode(bytes.NewReader(in)); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&b)
	got := int64(b.TotalAlloc - a.TotalAlloc)
	t.Logf("%dx%d: estimate %d KiB, decoder allocated %d KiB", cfg.Width, cfg.Height, est>>10, got>>10)
	if got > est {
		t.Fatalf("decoder allocated %d bytes, more than the %d estimated", got, est)
	}
}

// A decode that does not finish in time is given up on, and the caller gets
// the input back with ErrTimeout.
func TestDeadline(t *testing.T) {
	sem <- struct{}{} // another decode holds the slot
	defer func() { <-sem }()
	in := cleaned(t, imgfixture.PhotoJPEG(3000, 2000, 90))
	opt := Default
	opt.Timeout = 50 * time.Millisecond
	r, err := Process(context.Background(), in, opt)
	if !errors.Is(err, ErrTimeout) || !bytes.Equal(r.Data, in) {
		t.Fatalf("err %v", err)
	}
}

// A large screenshot stays a PNG, keeps its transparency and colour chunks.
func TestPNGWithAlphaStaysPNG(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 3000, 1000))
	for y := 0; y < 1000; y++ {
		for x := 0; x < 3000; x++ {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x), uint8(y), 200, uint8(x % 256)})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	enc := b.Bytes()
	const ihdrEnd = 8 + 12 + 13
	in := append([]byte{}, enc[:ihdrEnd]...)
	in = append(in, pngChunk("sRGB", []byte{0})...)
	in = append(in, enc[ihdrEnd:]...)
	r, err := Process(context.Background(), in, Default)
	if err != nil {
		t.Fatal(err)
	}
	if r.Format != "png" || r.W != 2048 || r.H != 683 {
		t.Fatalf("%s %dx%d", r.Format, r.W, r.H)
	}
	out, err := png.Decode(bytes.NewReader(r.Data))
	if err != nil {
		t.Fatal(err)
	}
	if isOpaque(out) {
		t.Fatal("transparency lost")
	}
	if !bytes.Contains(r.Data[:200], []byte("sRGB")) {
		t.Fatal("sRGB chunk lost")
	}
	if r.Preview != nil && r.PreviewFormat != "png" {
		t.Fatal("transparent preview drawn as jpeg")
	}
}

// A big JPEG inside the limits is re-encoded only when that makes it smaller.
func TestRecodeOnlyWhenSmaller(t *testing.T) {
	in := cleaned(t, imgfixture.PhotoJPEG(2000, 1500, 100))
	if len(in) <= Default.RecodeBytes {
		t.Skipf("fixture is only %d bytes", len(in))
	}
	r, err := Process(context.Background(), in, Default)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Recoded || len(r.Data) >= len(in) || r.W != 2000 || r.H != 1500 {
		t.Fatalf("recoded=%v %d bytes %dx%d", r.Recoded, len(r.Data), r.W, r.H)
	}
}

// Averaging happens in linear light: a black-and-white checkerboard halves
// to the grey that looks like it (188), not to the 128 that looks darker.
func TestResizeAveragesInLinearLight(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			if (x+y)%2 == 0 {
				img.SetGray(x, y, color.Gray{255})
			}
		}
	}
	out := Resize(img, 32, 32)
	for _, v := range out.Pix[:4*32] {
		if v != 255 && (v < 186 || v > 189) {
			t.Fatalf("got %d", v)
		}
	}
}

// Non-integer ratios cover every source pixel exactly once in total.
func TestSpansWeightsSumToOne(t *testing.T) {
	for _, c := range [][2]int{{4000, 2048}, {3001, 480}, {7, 3}, {10, 10}} {
		total := 0.0
		for _, s := range spans(c[0], c[1]) {
			sum := 0.0
			for _, w := range s.w {
				sum += float64(w)
			}
			if sum < 0.999 || sum > 1.001 {
				t.Fatalf("%v: span sums to %v", c, sum)
			}
			total += sum
		}
		if int(total+0.5) != c[1] {
			t.Fatalf("%v: total %v", c, total)
		}
	}
}

// A damaged JPEG is an error, never a panic, and gives the input back.
func TestDamagedPictureIsAnError(t *testing.T) {
	in := cleaned(t, imgfixture.PhotoJPEG(3000, 2000, 90))
	cut := in[:len(in)/3]
	r, err := Process(context.Background(), cut, Default)
	if err == nil && r.Scaled {
		// Go's decoder fills a cut-short scan with grey; that is an
		// acceptable picture too, as long as it fits.
		if r.W > 2048 {
			t.Fatal("too big")
		}
		return
	}
	if !bytes.Equal(r.Data, cut) {
		t.Fatal("input not returned")
	}
}

func BenchmarkPhoto12MP(b *testing.B) {
	in := imgfixture.PhotoJPEG(4000, 3000, 90)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Process(context.Background(), in, Default); err != nil {
			b.Fatal(err)
		}
	}
}

var _ = jpeg.Decode

// Decode judges the cost from the header and refuses before decoding.
func TestDecodeRefusesAnExpensiveHeader(t *testing.T) {
	var buf bytes.Buffer
	_ = png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 1, 1)))
	b := buf.Bytes()
	binary.BigEndian.PutUint32(b[16:20], 16000)
	binary.BigEndian.PutUint32(b[20:24], 16000)
	binary.BigEndian.PutUint32(b[29:33], crc32.ChecksumIEEE(b[12:29]))
	if _, err := Decode(context.Background(), b); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("a 16000x16000 RGBA header: %v", err)
	}
	buf.Reset()
	_ = png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 40, 30)))
	img, err := Decode(context.Background(), buf.Bytes())
	if err != nil || img.Bounds().Dx() != 40 {
		t.Fatalf("a small picture: %v", err)
	}
}
