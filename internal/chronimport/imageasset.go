package chronimport

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	goimage "image"
	_ "image/gif" // DecodeConfig
	_ "image/jpeg"
	_ "image/png"
	"io"
)

// Pictures out of an export: guild art, role icons, emoji, stickers.
//
// The path is untrusted and is walked by OpenLocalAsset (no links, no escape).
// The bytes are untrusted too: the type is decided by the file's own magic
// bytes, never its name, and the declared dimensions are read from the header
// and capped before anything decodes the picture, so a 50,000 x 50,000 PNG of a
// few kilobytes is refused, not inflated into gigabytes of pixels. Whoever
// stores the result still cleans it (imgmeta) as for any picture set on this
// device.

// Image caps by kind.
const (
	MaxArtBytes     = 2 << 20 // guild icon, banner, splash; stickers
	MaxArtSide      = 4096
	MaxEmojiBytes   = 256 << 10 // emoji and role icons
	MaxEmojiSide    = 1024
	maxImagePixels  = 4096 * 4096
	maxWebPHeadRead = 64
)

// ErrNotAnImage is a file that is not a PNG, JPEG, GIF or WebP by its bytes.
var ErrNotAnImage = errors.New("chronimport: not a PNG, JPEG, GIF or WebP picture")

// ImageAsset is one picture read out of an export.
type ImageAsset struct {
	Raw     []byte
	Subtype string // png | jpeg | gif | webp
	W, H    int
}

// ReadImageAsset opens rel beneath root and returns it if it is a picture
// within the caps.
func ReadImageAsset(root, rel string, maxBytes int64, maxSide int) (ImageAsset, error) {
	f, ok := OpenLocalAsset(root, rel)
	if !ok {
		return ImageAsset{}, fmt.Errorf("chronimport: %q is not a file inside the export", rel)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return ImageAsset{}, err
	}
	if fi.Size() <= 0 || fi.Size() > maxBytes {
		return ImageAsset{}, fmt.Errorf("chronimport: %q is %d bytes, over the %d-byte cap", rel, fi.Size(), maxBytes)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return ImageAsset{}, err
	}
	if int64(len(raw)) > maxBytes {
		return ImageAsset{}, fmt.Errorf("chronimport: %q grew past its cap while being read", rel)
	}
	return CheckImage(raw, maxSide)
}

// CheckImage sniffs and bounds a picture held in memory.
func CheckImage(raw []byte, maxSide int) (ImageAsset, error) {
	sub := SniffImage(raw)
	var w, h int
	switch sub {
	case "png", "jpeg", "gif":
		cfg, _, err := goimage.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			return ImageAsset{}, ErrNotAnImage
		}
		w, h = cfg.Width, cfg.Height
	case "webp":
		var ok bool
		if w, h, ok = webpSize(raw); !ok {
			return ImageAsset{}, ErrNotAnImage
		}
	default:
		return ImageAsset{}, ErrNotAnImage
	}
	if w <= 0 || h <= 0 || w > maxSide || h > maxSide || w*h > maxImagePixels {
		return ImageAsset{}, fmt.Errorf("chronimport: a %dx%d picture is over the %dx%d cap", w, h, maxSide, maxSide)
	}
	return ImageAsset{Raw: raw, Subtype: sub, W: w, H: h}, nil
}

// SniffImage names a picture by its leading bytes, or "".
func SniffImage(b []byte) string {
	switch {
	case len(b) >= 8 && bytes.Equal(b[:8], []byte("\x89PNG\r\n\x1a\n")):
		return "png"
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return "jpeg"
	case len(b) >= 6 && (bytes.Equal(b[:6], []byte("GIF87a")) || bytes.Equal(b[:6], []byte("GIF89a"))):
		return "gif"
	case len(b) >= 12 && bytes.Equal(b[:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")):
		return "webp"
	}
	return ""
}

// webpSize reads a WebP's canvas size from its first chunk (VP8, VP8L or VP8X)
// without decoding it; the standard library has no WebP decoder.
func webpSize(b []byte) (int, int, bool) {
	if len(b) < 30 {
		return 0, 0, false
	}
	chunk, body := string(b[12:16]), b[20:]
	switch chunk {
	case "VP8X":
		if len(body) < 10 {
			return 0, 0, false
		}
		w := 1 + (int(body[4]) | int(body[5])<<8 | int(body[6])<<16)
		h := 1 + (int(body[7]) | int(body[8])<<8 | int(body[9])<<16)
		return w, h, true
	case "VP8 ":
		if len(body) < 10 || body[3] != 0x9d || body[4] != 0x01 || body[5] != 0x2a {
			return 0, 0, false
		}
		w := int(binary.LittleEndian.Uint16(body[6:8]) & 0x3fff)
		h := int(binary.LittleEndian.Uint16(body[8:10]) & 0x3fff)
		return w, h, true
	case "VP8L":
		if len(body) < 5 || body[0] != 0x2f {
			return 0, 0, false
		}
		v := binary.LittleEndian.Uint32(body[1:5])
		return int(v&0x3fff) + 1, int((v>>14)&0x3fff) + 1, true
	}
	return 0, 0, false
}
