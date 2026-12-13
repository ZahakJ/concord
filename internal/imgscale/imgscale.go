// Package imgscale makes a picture smaller before it is sent: a photo larger
// than the long-edge limit is scaled down and re-encoded, and a small preview
// is drawn for receivers to fetch first.
//
// It runs on bytes that package imgmeta has already cleaned, and what it
// writes carries only what the cleaned input carried: the colour profile and
// the orientation tag, copied across from the input's header. Everything else
// a decoder could have read is gone by construction, because the output is
// encoded from pixels.
//
// Only JPEG and PNG are decoded. GIF and WebP pass through unchanged: an
// animation must stay an animation, the standard library has no WebP encoder,
// and a decoder that is not run is not attack surface. APNG passes through
// for the same reason as an animated GIF.
//
// Decoding pictures that came from anywhere is the risky part, and it is
// bounded three ways before and while it happens:
//
//   - the header is read first (image.DecodeConfig), and a picture wider or
//     taller than MaxSide, larger than MaxPixels, or whose decoded buffers
//     would pass MaxDecodeBytes (decodeBytes, from the header's colour model)
//     is never decoded: a few kilobytes of PNG can claim a picture that takes
//     gigabytes of memory;
//   - one decode runs at a time in the process (a semaphore), so the memory a
//     burst of sends can take is one picture's worth, not N;
//   - each call has a deadline; a decode that has not finished by then is
//     abandoned (its goroutine finishes on its own and releases the
//     semaphore) and the caller sends the cleaned original instead.
//
// A panic in a decoder is recovered and reported as an error.
package imgscale

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	_ "image/gif" // Decode reads a GIF's first frame
	"image/jpeg"
	"image/png"
	"time"
)

// Limits and targets. The defaults are what Concord sends with.
type Options struct {
	MaxEdge        int  // long edge the full picture is scaled down to fit
	Quality        int  // JPEG quality of a re-encoded full picture
	RecodeBytes    int  // a JPEG within MaxEdge but larger than this is re-encoded (kept only if smaller)
	PreviewEdge    int  // long edge of the preview
	PreviewQuality int  // JPEG quality of the preview
	PreviewMin     int  // no preview for a full picture smaller than this many bytes
	Original       bool // send the picture's own pixels: no scaling, no re-encode; the preview is still made
	Timeout        time.Duration
}

// Default is what a send uses.
var Default = Options{
	MaxEdge:        2048,
	Quality:        85,
	RecodeBytes:    1 << 20,
	PreviewEdge:    480,
	PreviewQuality: 72,
	PreviewMin:     96 << 10,
	Timeout:        20 * time.Second,
}

// Decode caps. A picture over either is never decoded.
const (
	MaxSide   = 16384
	MaxPixels = 50_000_000
	// MaxDecodeBytes bounds what a decode may allocate, judged before it
	// starts: a 16-bit RGBA PNG at MaxPixels would be 400 MB.
	MaxDecodeBytes = 256 << 20
)

// decodeBytes is an upper estimate of the memory the standard decoders
// allocate for a picture with this header: the pixel buffer of the image type
// they return for its colour model and, for a progressive JPEG, the
// coefficient buffers they hold until the last scan (image/jpeg keeps each
// coefficient as an int32: four bytes per sample per component, over the
// whole picture, at full resolution as a 4:4:4 file has it).
func decodeBytes(cfg image.Config, in []byte, format string) int64 {
	var bpp int64
	switch cfg.ColorModel {
	case color.GrayModel, color.AlphaModel:
		bpp = 1
	case color.Gray16Model, color.Alpha16Model:
		bpp = 2
	case color.YCbCrModel:
		bpp = 3 // 4:4:4 at worst
	case color.RGBAModel, color.NRGBAModel, color.CMYKModel:
		bpp = 4
	case color.RGBA64Model, color.NRGBA64Model:
		bpp = 8
	default:
		if _, ok := cfg.ColorModel.(color.Palette); ok {
			bpp = 1
		} else {
			bpp = 8
		}
	}
	if format == "jpeg" && progressiveJPEG(in) {
		comps := int64(3)
		if cfg.ColorModel == color.GrayModel {
			comps = 1
		} else if cfg.ColorModel == color.CMYKModel {
			comps = 4
		}
		bpp += 4 * comps
	}
	// Decoders work in whole blocks (a JPEG's MCU is up to 16 pixels a side)
	// and keep tables and row buffers besides: round up, and allow 1 MiB.
	w := (int64(cfg.Width) + 15) &^ 15
	h := (int64(cfg.Height) + 15) &^ 15
	return w*h*bpp + 1<<20
}

// progressiveJPEG reports whether the first frame header before the scan
// data is a progressive one (SOF2, SOF6, SOF10, SOF14). Anything it cannot
// walk counts as progressive: the larger estimate.
func progressiveJPEG(in []byte) bool {
	i := 2
	for i+4 <= len(in) {
		if in[i] != 0xFF {
			return true
		}
		m := in[i+1]
		if m == 0xFF {
			i++
			continue
		}
		if m == 0xD8 || (m >= 0xD0 && m <= 0xD7) || m == 0x01 {
			i += 2
			continue
		}
		switch m {
		case 0xC2, 0xC6, 0xCA, 0xCE:
			return true
		case 0xC0, 0xC1, 0xC3, 0xC5, 0xC7, 0xC9, 0xCB, 0xCD, 0xCF:
			return false
		case 0xDA, 0xD9:
			return true
		}
		n := int(in[i+2])<<8 | int(in[i+3])
		if n < 2 {
			return true
		}
		i += 2 + n
	}
	return true
}

// Result is what to seal. Data is the input itself when nothing was changed.
type Result struct {
	Data    []byte
	Format  string // "jpeg", "png", "gif", "webp" or "" (as imgmeta.Format)
	W, H    int    // pixel size of Data (0 when it was not read)
	Scaled  bool   // Data was scaled down
	Recoded bool   // Data was encoded here (scaled or re-encoded)

	Preview       []byte // nil when no preview was made
	PreviewFormat string
	PW, PH        int
}

var (
	// ErrTooLarge is a picture whose header claims more than the decode caps.
	ErrTooLarge = errors.New("imgscale: picture too large to decode")
	// ErrTimeout is a decode that did not finish in time.
	ErrTimeout = errors.New("imgscale: picture took too long to decode")
)

// sem allows one decode at a time across the process.
var sem = make(chan struct{}, 1)

// Process scales and re-encodes a cleaned picture as opt says. On any error
// the caller should send the cleaned input as it is: Process never makes a
// send impossible that was possible before.
func Process(ctx context.Context, in []byte, opt Options) (Result, error) {
	res := Result{Data: in, Format: format(in)}
	if res.Format != "jpeg" && res.Format != "png" {
		return res, nil
	}
	if res.Format == "png" && isAPNG(in) {
		return res, nil
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(in))
	if err != nil {
		return res, fmt.Errorf("imgscale: header: %w", err)
	}
	res.W, res.H = cfg.Width, cfg.Height
	if err := checkCaps(cfg.Width, cfg.Height); err != nil {
		return res, err
	}
	if decodeBytes(cfg, in, res.Format) > MaxDecodeBytes {
		return res, ErrTooLarge
	}
	long := max(cfg.Width, cfg.Height)
	scale := !opt.Original && long > opt.MaxEdge
	recode := !opt.Original && !scale && res.Format == "jpeg" && opt.RecodeBytes > 0 && len(in) > opt.RecodeBytes
	// A preview is worth a second fetch only when the full picture is much
	// larger than it, in pixels and in bytes.
	finalLong := long
	if scale {
		finalLong = opt.MaxEdge
	}
	preview := opt.PreviewEdge > 0 && finalLong > opt.PreviewEdge*3/2 && (scale || recode || len(in) > opt.PreviewMin)
	if !scale && !recode && !preview {
		return res, nil
	}

	if opt.Timeout <= 0 {
		opt.Timeout = Default.Timeout
	}
	ctx, cancel := context.WithTimeout(ctx, opt.Timeout)
	defer cancel()
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return res, ErrTimeout
	}
	type out struct {
		r   Result
		err error
	}
	done := make(chan out, 1)
	go func() {
		defer func() { <-sem }()
		defer func() {
			if p := recover(); p != nil {
				done <- out{err: fmt.Errorf("imgscale: decoder panic: %v", p)}
			}
		}()
		r, err := work(in, res, opt, scale, recode, preview)
		done <- out{r, err}
	}()
	select {
	case o := <-done:
		if o.err != nil {
			return res, o.err
		}
		return o.r, nil
	case <-ctx.Done():
		return res, ErrTimeout
	}
}

func checkCaps(w, h int) error {
	if w <= 0 || h <= 0 || w > MaxSide || h > MaxSide || int64(w)*int64(h) > MaxPixels {
		return ErrTooLarge
	}
	return nil
}

func work(in []byte, res Result, opt Options, scale, recode, preview bool) (Result, error) {
	var img image.Image
	var err error
	if res.Format == "jpeg" {
		img, err = jpeg.Decode(bytes.NewReader(in))
	} else {
		img, err = png.Decode(bytes.NewReader(in))
	}
	if err != nil {
		return res, fmt.Errorf("imgscale: decode: %w", err)
	}
	b := img.Bounds()
	// The decoders read the header again; a picture must not grow between
	// the two reads.
	if err := checkCaps(b.Dx(), b.Dy()); err != nil {
		return res, err
	}
	carry := carried(in, res.Format, img)
	gray := isGray(img)
	opaque := res.Format == "jpeg" || isOpaque(img)

	full := img
	if scale {
		w, h := fit(b.Dx(), b.Dy(), opt.MaxEdge)
		full = Resize(img, w, h)
		data, err := encode(full, res.Format, opt.Quality, gray, carry)
		if err != nil {
			return res, err
		}
		res.Data, res.W, res.H, res.Scaled, res.Recoded = data, w, h, true, true
	} else if recode {
		data, err := encode(img, "jpeg", opt.Quality, gray, carry)
		if err != nil {
			return res, err
		}
		if len(data) < len(in) {
			res.Data, res.Recoded = data, true
		}
	}
	if preview {
		fb := full.Bounds()
		w, h := fit(fb.Dx(), fb.Dy(), opt.PreviewEdge)
		small := Resize(full, w, h)
		pf := "jpeg"
		if !opaque {
			pf = "png"
		}
		pc := carry
		if pf != res.Format {
			pc = nil
		}
		data, err := encode(small, pf, opt.PreviewQuality, gray, pc)
		// A preview that saves little is not worth a second fetch.
		if err == nil && len(data) < len(res.Data)/3 {
			res.Preview, res.PreviewFormat, res.PW, res.PH = data, pf, w, h
		}
	}
	return res, nil
}

// fit scales w×h down so its long edge is edge, keeping the ratio.
func fit(w, h, edge int) (int, int) {
	if w >= h {
		nh := int((int64(h)*int64(edge) + int64(w)/2) / int64(w))
		return edge, max(nh, 1)
	}
	nw := int((int64(w)*int64(edge) + int64(h)/2) / int64(h))
	return max(nw, 1), edge
}

func encode(img image.Image, f string, q int, gray bool, carry [][]byte) ([]byte, error) {
	var buf bytes.Buffer
	switch f {
	case "jpeg":
		if gray {
			img = toGray(img)
		}
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: q}); err != nil {
			return nil, fmt.Errorf("imgscale: encode: %w", err)
		}
		return spliceJPEG(buf.Bytes(), carry), nil
	case "png":
		e := png.Encoder{CompressionLevel: png.DefaultCompression}
		if err := e.Encode(&buf, img); err != nil {
			return nil, fmt.Errorf("imgscale: encode: %w", err)
		}
		return splicePNG(buf.Bytes(), carry), nil
	}
	return nil, fmt.Errorf("imgscale: cannot encode %q", f)
}

func format(b []byte) string {
	switch {
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return "jpeg"
	case len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n":
		return "png"
	case len(b) >= 6 && (string(b[:6]) == "GIF87a" || string(b[:6]) == "GIF89a"):
		return "gif"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "webp"
	}
	return ""
}

func isGray(img image.Image) bool {
	switch img.(type) {
	case *image.Gray, *image.Gray16:
		return true
	}
	return false
}

func isOpaque(img image.Image) bool {
	if o, ok := img.(interface{ Opaque() bool }); ok {
		return o.Opaque()
	}
	return false
}

// ---- carrying the colour profile and orientation across ----

// carried returns the header pieces of a cleaned picture that the re-encoded
// one keeps: for JPEG the APP1 Exif segment (imgmeta leaves only the
// orientation in it) and the APP2 ICC profile segments, each with its marker;
// for PNG the colour chunks and the orientation-only eXIf, each whole. A
// profile is not carried for a CMYK JPEG: the output is RGB, and a CMYK
// profile on it would be wrong.
func carried(in []byte, f string, img image.Image) [][]byte {
	if f == "jpeg" {
		if _, cmyk := img.(*image.CMYK); cmyk {
			return jpegSegments(in, false)
		}
		return jpegSegments(in, true)
	}
	return pngChunks(in)
}

func jpegSegments(in []byte, icc bool) [][]byte {
	var out [][]byte
	i := 2
	for i+4 <= len(in) {
		if in[i] != 0xFF {
			return out
		}
		m := in[i+1]
		if m == 0xFF {
			i++
			continue
		}
		if m == 0xDA || m == 0xD9 {
			return out
		}
		l := int(binary.BigEndian.Uint16(in[i+2:]))
		if l < 2 || l > len(in)-i-2 {
			return out
		}
		seg := in[i : i+2+l]
		body := seg[4:]
		switch {
		case m == 0xE1 && len(body) >= 6 && string(body[:6]) == "Exif\x00\x00":
			out = append(out, seg)
		case icc && m == 0xE2 && len(body) >= 12 && string(body[:12]) == "ICC_PROFILE\x00":
			out = append(out, seg)
		}
		i += 2 + l
	}
	return out
}

var pngCarry = map[string]bool{"iCCP": true, "sRGB": true, "gAMA": true, "cHRM": true, "cICP": true, "eXIf": true}

func pngChunks(in []byte) [][]byte {
	var out [][]byte
	for i := 8; i+12 <= len(in); {
		n := int(binary.BigEndian.Uint32(in[i:]))
		if n < 0 || n > len(in)-i-12 {
			return out
		}
		typ := string(in[i+4 : i+8])
		if typ == "IDAT" || typ == "IEND" {
			return out
		}
		if pngCarry[typ] {
			out = append(out, in[i:i+12+n])
		}
		i += 12 + n
	}
	return out
}

func isAPNG(in []byte) bool {
	for i := 8; i+12 <= len(in); {
		n := int(binary.BigEndian.Uint32(in[i:]))
		if n < 0 || n > len(in)-i-12 {
			return false
		}
		switch string(in[i+4 : i+8]) {
		case "acTL":
			return true
		case "IDAT":
			return false
		}
		i += 12 + n
	}
	return false
}

// spliceJPEG puts the carried segments right after SOI.
func spliceJPEG(enc []byte, carry [][]byte) []byte {
	if len(carry) == 0 {
		return enc
	}
	out := make([]byte, 0, len(enc)+1024)
	out = append(out, enc[:2]...)
	for _, s := range carry {
		out = append(out, s...)
	}
	return append(out, enc[2:]...)
}

// splicePNG puts the carried chunks right after IHDR, where the colour chunks
// must come (before PLTE and IDAT).
func splicePNG(enc []byte, carry [][]byte) []byte {
	if len(carry) == 0 {
		return enc
	}
	const ihdrEnd = 8 + 12 + 13
	out := make([]byte, 0, len(enc)+1024)
	out = append(out, enc[:ihdrEnd]...)
	for _, c := range carry {
		out = append(out, c...)
	}
	return append(out, enc[ihdrEnd:]...)
}

// pngChunk builds one chunk; used by tests.
func pngChunk(typ string, data []byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	out = append(out, typ...)
	out = append(out, data...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(out[4:]))
}

// Decode decodes a PNG, JPEG or GIF (its first frame) under the same caps and
// the same one-at-a-time gate as Process, for a caller that does its own
// scaling. The header is read first: a picture whose decode would cost more
// than MaxDecodeBytes is refused with ErrTooLarge before any pixel is made.
func Decode(ctx context.Context, in []byte) (image.Image, error) {
	cfg, f, err := image.DecodeConfig(bytes.NewReader(in))
	if err != nil {
		return nil, fmt.Errorf("imgscale: header: %w", err)
	}
	if f != "png" && f != "jpeg" && f != "gif" {
		return nil, fmt.Errorf("imgscale: %s is not decoded here", f)
	}
	if err := checkCaps(cfg.Width, cfg.Height); err != nil {
		return nil, err
	}
	if decodeBytes(cfg, in, f) > MaxDecodeBytes {
		return nil, ErrTooLarge
	}
	ctx, cancel := context.WithTimeout(ctx, Default.Timeout)
	defer cancel()
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ErrTimeout
	}
	type out struct {
		img image.Image
		err error
	}
	done := make(chan out, 1)
	go func() {
		defer func() { <-sem }()
		defer func() {
			if p := recover(); p != nil {
				done <- out{err: fmt.Errorf("imgscale: decoder panic: %v", p)}
			}
		}()
		img, _, err := image.Decode(bytes.NewReader(in))
		done <- out{img, err}
	}()
	select {
	case o := <-done:
		return o.img, o.err
	case <-ctx.Done():
		return nil, ErrTimeout
	}
}
