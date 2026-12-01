// Package imgx re-encodes a received picture for a reader outside Concord
// (the DM slice, DM-SLICE §2): the sender's bytes are decoded here, by Go's
// memory-safe decoders, and only a fresh baseline JPEG with no metadata
// leaves.
//
// Accepted: JPEG, PNG, GIF (its first frame) and still WebP, told apart by
// their first bytes, never by a name or a declared type. Each is decoded by
// its own package, not through image.Decode, so a format some other import
// registers cannot widen what this package reads. The header is read first,
// and a picture over 16 MP or wider or taller than 16384 px is refused before
// any pixel is decoded. One decode runs at a time; a second caller is
// refused at once (ErrBusy) rather than queued.
//
// Output: image/jpeg's encoder, which writes baseline JFIF and nothing else
// (no EXIF, no ICC, no comment). A JPEG's EXIF orientation is applied to the
// pixels, since the tag itself does not travel. Transparency is laid on
// white.
package imgx

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/webp"

	"github.com/ZahakJ/concord/internal/imgmeta"
)

var (
	// ErrChip: not a picture this package serves (another format, over the
	// caps, damaged, or too detailed to fit the byte cap). The reader shows
	// a chip instead.
	ErrChip = errors.New("chip")
	// ErrBusy: another decode is running.
	ErrBusy = errors.New("limit")
)

// The caps.
const (
	// MaxPixels bounds a picture's pixels; MaxHeavyPixels those whose
	// decode holds more per pixel: a progressive JPEG (its coefficients for
	// the whole frame, besides the image), a CMYK or YCCK JPEG (four
	// channels, converted) and a 16-bit PNG (eight bytes a pixel).
	MaxPixels      = 12_000_000
	MaxHeavyPixels = 8_000_000
	MaxSide        = 16384

	ThumbSide  = 320
	ThumbBytes = 32 << 10
	FullSide   = 2048
	FullBytes  = 2 << 20

	// minSide is where shrinking to meet the byte cap gives up.
	minSide = 16
)

// Picture is a re-encoded JPEG and its pixel size.
type Picture struct {
	JPEG []byte
	W, H int
}

var (
	thumbQualities = []int{80, 70, 60, 50, 40, 30}
	fullQualities  = []int{85, 78, 70, 60, 50}
)

// sem admits one decode at a time.
var sem = make(chan struct{}, 1)

// Thumb is src fitted in ThumbSide px and at most ThumbBytes.
func Thumb(src []byte) (Picture, error) {
	return transcode(src, ThumbSide, ThumbBytes, thumbQualities)
}

// Full is src fitted in FullSide px and at most FullBytes.
func Full(src []byte) (Picture, error) {
	return transcode(src, FullSide, FullBytes, fullQualities)
}

func transcode(src []byte, side, maxBytes int, qualities []int) (p Picture, err error) {
	select {
	case sem <- struct{}{}:
	default:
		return Picture{}, ErrBusy
	}
	defer func() { <-sem }()
	// The decoders are memory-safe, and a panic in one is still a picture
	// we do not serve, not a crash of the process that holds the keys.
	defer func() {
		if recover() != nil {
			p, err = Picture{}, ErrChip
		}
	}()
	img, orient, err := decode(src)
	if err != nil {
		return Picture{}, ErrChip
	}
	return encodeFit(img, orient, side, maxBytes, qualities)
}

// decode reads src after checking its header against the caps.
func decode(src []byte) (image.Image, int, error) {
	var (
		cfgOf func([]byte) (image.Config, error)
		dec   func([]byte) (image.Image, error)
	)
	orient := 0
	switch imgmeta.Format(src) {
	case "jpeg":
		cfgOf = func(b []byte) (image.Config, error) { return jpeg.DecodeConfig(bytes.NewReader(b)) }
		dec = func(b []byte) (image.Image, error) { return jpeg.Decode(bytes.NewReader(b)) }
		orient = jpegOrientation(src)
	case "png":
		cfgOf = func(b []byte) (image.Config, error) { return png.DecodeConfig(bytes.NewReader(b)) }
		dec = func(b []byte) (image.Image, error) { return png.Decode(bytes.NewReader(b)) }
	case "gif":
		cfgOf = func(b []byte) (image.Config, error) { return gif.DecodeConfig(bytes.NewReader(b)) }
		dec = func(b []byte) (image.Image, error) { return gif.Decode(bytes.NewReader(b)) } // the first frame
	case "webp":
		cfgOf = func(b []byte) (image.Config, error) { return webp.DecodeConfig(bytes.NewReader(b)) }
		dec = func(b []byte) (image.Image, error) { return webp.Decode(bytes.NewReader(b)) }
	default:
		return nil, 0, ErrChip
	}
	cfg, err := cfgOf(src)
	if err != nil {
		return nil, 0, err
	}
	if !withinCaps(cfg.Width, cfg.Height) || int64(cfg.Width)*int64(cfg.Height) > pixelCap(src) {
		return nil, 0, ErrChip
	}
	img, err := dec(src)
	if err != nil {
		return nil, 0, err
	}
	// What was decoded must be what the header said (a GIF frame lies
	// inside its screen; nothing may be larger).
	b := img.Bounds()
	if b.Empty() || !withinCaps(b.Dx(), b.Dy()) {
		return nil, 0, ErrChip
	}
	return img, orient, nil
}

func withinCaps(w, h int) bool {
	return w > 0 && h > 0 && w <= MaxSide && h <= MaxSide && int64(w)*int64(h) <= MaxPixels
}

// pixelCap is the most pixels src may declare, from its header alone.
func pixelCap(src []byte) int64 {
	if heavy(src) {
		return MaxHeavyPixels
	}
	return MaxPixels
}

// heavy reports, from the header alone, a picture whose decode costs more
// memory a pixel than the plain cap allows for (see MaxHeavyPixels).
func heavy(src []byte) bool {
	switch imgmeta.Format(src) {
	case "jpeg":
		progressive, comps := jpegFrame(src)
		// A frame header this scan cannot find (junk between segments,
		// which Go's decoder skips) counts as heavy: the lower cap.
		return progressive || comps == 4 || comps == 0
	case "png":
		// The signature (8), IHDR's length and type (8), width and height
		// (8), then the bit depth.
		return len(src) > 24 && src[24] == 16
	}
	return false
}

// jpegFrame reads a JPEG's frame header: whether it is progressive, and its
// number of components (0 when no frame header was found).
func jpegFrame(b []byte) (progressive bool, comps int) {
	i := 2
	for i+4 <= len(b) {
		if b[i] != 0xFF {
			return false, 0
		}
		m := b[i+1]
		if m == 0xFF {
			i++
			continue
		}
		if m == 0xDA || m == 0xD9 {
			return false, 0
		}
		if m == 0x01 || (m >= 0xD0 && m <= 0xD7) {
			i += 2
			continue
		}
		n := int(binary.BigEndian.Uint16(b[i+2:]))
		if n < 2 || n > len(b)-i-2 {
			return false, 0
		}
		// SOF0..SOF15, less DHT (C4), JPG (C8) and DAC (CC).
		if m >= 0xC0 && m <= 0xCF && m != 0xC4 && m != 0xC8 && m != 0xCC {
			if n < 8 {
				return false, 0
			}
			prog := m == 0xC2 || m == 0xC6 || m == 0xCA || m == 0xCE
			return prog, int(b[i+9])
		}
		i += 2 + n
	}
	return false, 0
}

// fit is the size w×h takes inside side×side, never larger than it is.
func fit(w, h, side int) (int, int) {
	if w <= side && h <= side {
		return w, h
	}
	if w >= h {
		return side, max(1, int(int64(h)*int64(side)/int64(w)))
	}
	return max(1, int(int64(w)*int64(side)/int64(h))), side
}

// encodeFit scales img into side px (after orientation) and steps quality,
// then size, down until the JPEG is at most maxBytes.
func encodeFit(img image.Image, orient, side, maxBytes int, qualities []int) (Picture, error) {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if orient >= 5 && orient <= 8 { // a quarter turn: the shown width is the stored height
		sw, sh = sh, sw
	}
	for side >= minSide {
		w, h := fit(sw, sh, side)
		// Scaled in stored orientation, then turned: turning the small one
		// is the cheap way round.
		dw, dh := w, h
		if orient >= 5 && orient <= 8 {
			dw, dh = h, w
		}
		dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
		xdraw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, xdraw.Src)
		xdraw.BiLinear.Scale(dst, dst.Bounds(), img, b, xdraw.Over, nil)
		out := orientImage(dst, orient)
		for _, q := range qualities {
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: q}); err != nil {
				return Picture{}, ErrChip
			}
			if buf.Len() <= maxBytes {
				ob := out.Bounds()
				return Picture{JPEG: buf.Bytes(), W: ob.Dx(), H: ob.Dy()}, nil
			}
		}
		side = side * 3 / 4
	}
	return Picture{}, ErrChip
}

// orientImage applies EXIF orientation o (1 to 8) to img.
func orientImage(img *image.RGBA, o int) *image.RGBA {
	if o < 2 || o > 8 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	ow, oh := w, h
	if o >= 5 {
		ow, oh = h, w
	}
	out := image.NewRGBA(image.Rect(0, 0, ow, oh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var nx, ny int
			switch o {
			case 2: // mirrored
				nx, ny = w-1-x, y
			case 3: // upside down
				nx, ny = w-1-x, h-1-y
			case 4: // mirrored, upside down
				nx, ny = x, h-1-y
			case 5: // transposed
				nx, ny = y, x
			case 6: // turned 90° clockwise to show
				nx, ny = h-1-y, x
			case 7: // transversed
				nx, ny = h-1-y, w-1-x
			case 8: // turned 90° counter-clockwise to show
				nx, ny = y, w-1-x
			}
			i := img.PixOffset(x, y)
			j := out.PixOffset(nx, ny)
			copy(out.Pix[j:j+4], img.Pix[i:i+4])
		}
	}
	return out
}

// jpegOrientation reads the EXIF orientation of a JPEG (0 when it has none).
// It walks the marker segments before the first scan and never reads past
// the input.
func jpegOrientation(b []byte) int {
	i := 2
	for i+4 <= len(b) {
		if b[i] != 0xFF {
			return 0
		}
		m := b[i+1]
		if m == 0xFF { // fill byte
			i++
			continue
		}
		if m == 0xDA || m == 0xD9 { // start of scan, end of image
			return 0
		}
		if m == 0x01 || (m >= 0xD0 && m <= 0xD7) { // no length
			i += 2
			continue
		}
		n := int(binary.BigEndian.Uint16(b[i+2:]))
		if n < 2 || n > len(b)-i-2 {
			return 0
		}
		seg := b[i+4 : i+2+n]
		if m == 0xE1 && len(seg) > 6 && string(seg[:6]) == "Exif\x00\x00" {
			return imgmeta.TIFFOrientation(seg[6:])
		}
		i += 2 + n
	}
	return 0
}
