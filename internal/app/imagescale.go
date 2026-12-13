package app

import (
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/ZahakJ/concord/internal/imgscale"
)

// Pictures are made smaller before they are sealed: a photo is scaled down to
// 2048 pixels on its long edge and re-encoded (package imgscale), right after
// its metadata is removed (imageclean.go), so every route that sends a chat
// picture (the composer, paste, drop, the share sheet, a bot's attach) sends
// the smaller one. GIF, WebP and APNG are left as they are.
//
// A picture large enough to be worth it also gets a preview, about 480 pixels
// on its long edge, sealed as a blob of its own. Receivers fetch the preview
// first and the full picture when it is opened or shown at a size the
// preview cannot fill.
//
// The preview travels as a rider right after the image token:
//
//	![image](concord://attach/v1/...)[lp](concord://lp/v1/<base64url JSON>)
//
// with the JSON
//
//	[{"pv":"<full blob id>","i":{"b":"<preview blob id>","k":"<keys>","t":"jpeg"}}]
//
// The image token itself is unchanged, so every build shows the full picture.
// The [lp] rider is the one token every release since v0.61 removes wherever
// a body is shown and draws nothing from (frontend lib/linkembed.js, the
// snippet code, internal/app/snippet.go), and whose "i"."b" those releases'
// stores already index as a blob the message names (store.BlobIDsIn): an
// older member keeps and passes on the preview blob like any other, while
// showing only the full picture. Builds before v0.61 print the rider as text
// under the picture.

// sizeImage runs the scaler on a cleaned picture. Whatever goes wrong (a
// picture over the decode caps, a damaged one, a decode that runs out of
// time), the cleaned picture goes as it is, which is what was sent before
// pictures were scaled at all.
func (s *Service) sizeImage(plain []byte, original bool) imgscale.Result {
	opt := imgscale.Default
	opt.Original = original
	r, err := imgscale.Process(s.ctx, plain, opt)
	if err != nil {
		return imgscale.Result{Data: plain}
	}
	// The scaler encodes from pixels, so nothing it writes holds metadata it
	// did not copy from the cleaned header; the stripper runs again anyway,
	// so that guarantee does not rest on the scaler alone.
	if r.Recoded {
		if c, err := cleanImage(r.Data); err == nil {
			r.Data = c
		} else {
			return imgscale.Result{Data: plain}
		}
	}
	if r.Preview != nil {
		if c, err := cleanImage(r.Preview); err == nil {
			r.Preview = c
		} else {
			r.Preview = nil
		}
	}
	return r
}

// scaledDims is the size a token should reserve for a picture scaled to
// pw×ph pixels. The composer's w×h is the size as displayed, which is the
// stored size turned by the orientation tag; the scaled pixels are not turned,
// so the composer's orientation of the two numbers is kept.
func scaledDims(w, h, pw, ph int) (int, int) {
	if w <= 0 || h <= 0 {
		return pw, ph
	}
	if (w > h) != (pw > ph) && pw != ph {
		return ph, pw
	}
	return pw, ph
}

type imagePreviewBlob struct {
	Blob string `json:"b"`
	Keys string `json:"k"`
	Type string `json:"t"`
}

type imagePreviewRef struct {
	Of    string           `json:"pv"`
	Image imagePreviewBlob `json:"i"`
}

// previewRider is the [lp] rider naming fullID's preview.
func previewRider(fullID, previewID, keys, format string) string {
	j, _ := json.Marshal([]imagePreviewRef{{Of: fullID, Image: imagePreviewBlob{Blob: previewID, Keys: keys, Type: format}}})
	return fmt.Sprintf("[lp](concord://lp/v1/%s)", base64.RawURLEncoding.EncodeToString(j))
}
