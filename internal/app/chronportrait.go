package app

import (
	"bytes"
	"encoding/base64"
	"fmt"
	goimage "image"
	"image/gif"
	"image/jpeg"
	"image/png"
)

// Author portraits for an imported archive.
//
// A portrait rides the archive's index to every member, inline, so it has to be
// small: the index is capped (maxChronicleManifestBytes) and shares that cap
// with the page table. An export made with its media brings every face as the
// file the source served, typically a 128 to 512 pixel PNG of tens of
// kilobytes, and the importer used to drop every one of those for being over
// the 8 KiB ceiling: a fully exported server arrived with no faces at all.
// So a portrait that is too big is redrawn small, from its pixels alone,
// which also leaves behind anything the file carried besides the picture.

const (
	// portraitMaxSide bounds the source picture before it is decoded: a
	// portrait has no business being larger, and a decoded frame costs four
	// bytes a pixel.
	portraitMaxSide = 2048
	// portraitBudget is what one redrawn portrait may cost before base64. A
	// community of a few hundred authors still fits its faces in the index
	// beside a page table of a few thousand entries.
	portraitBudget = 2048
	// portraitReadCap bounds the file read at all.
	portraitReadCap = 4 << 20
)

// portraitSides are the sizes tried, largest first. Archive rows draw a face
// at 34 to 40 CSS pixels.
var portraitSides = []int{64, 48, 40}

// shrinkPortrait redraws a PNG, JPEG or GIF portrait as a small square JPEG
// within portraitBudget, centre-cropped to a square. Reports ok=false for
// anything it cannot decode or cannot fit; the caller then imports the name
// without a face.
func shrinkPortrait(raw []byte) ([]byte, bool) {
	cfg, format, err := goimage.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > portraitMaxSide || cfg.Height > portraitMaxSide {
		return nil, false
	}
	var img goimage.Image
	switch format {
	case "jpeg":
		img, err = jpeg.Decode(bytes.NewReader(raw))
	case "png":
		img, err = png.Decode(bytes.NewReader(raw))
	case "gif":
		img, err = gif.Decode(bytes.NewReader(raw)) // the first frame
	default:
		err = fmt.Errorf("unsupported %q", format)
	}
	if err != nil {
		return nil, false
	}
	src := img.Bounds()
	if d := src.Dx() - src.Dy(); d > 0 {
		src = goimage.Rect(src.Min.X+d/2, src.Min.Y, src.Min.X+d/2+src.Dy(), src.Max.Y)
	} else if d < 0 {
		src = goimage.Rect(src.Min.X, src.Min.Y-d/2, src.Max.X, src.Min.Y-d/2+src.Dx())
	}
	for _, side := range portraitSides {
		w := min(side, src.Dx())
		dst := downscale(img, src, w, w)
		for _, q := range []int{82, 72, 60} {
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: q}); err != nil {
				return nil, false
			}
			if buf.Len() <= portraitBudget {
				return buf.Bytes(), true
			}
		}
	}
	return nil, false
}

// PersonaPortrait is a mirrored author's picture as their persona record
// carries it (docs/DISCORD-BRIDGE.md 3.2): the network's file redrawn from its
// pixels as a small JPEG data URI, within the cap every client holds a persona
// portrait to. It is always redrawn, never passed through, so nothing the file
// carried besides the picture reaches the guild. ok=false for a file that
// cannot be read as a picture or will not fit.
func PersonaPortrait(raw []byte) (string, bool) {
	if len(raw) == 0 || len(raw) > portraitReadCap {
		return "", false
	}
	small, ok := shrinkPortrait(raw)
	if !ok {
		return "", false
	}
	uri := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(small)
	if !validImageDataURI(uri, maxPersonaAvatar) {
		return "", false
	}
	return uri, true
}
