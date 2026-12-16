package app

import (
	"bytes"
	goimage "image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

// A Discord picture, PNG at any size Discord serves, becomes a JPEG data URI
// a persona record may carry; anything else becomes nothing.
func TestPersonaPortrait(t *testing.T) {
	for _, side := range []int{64, 128, 512} {
		img := goimage.NewNRGBA(goimage.Rect(0, 0, side, side))
		for i := range img.Pix {
			img.Pix[i] = byte(i * 7)
		}
		img.Set(0, 0, color.NRGBA{1, 2, 3, 0})
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		uri, ok := PersonaPortrait(b.Bytes())
		if !ok || !strings.HasPrefix(uri, "data:image/jpeg;base64,") || !validImageDataURI(uri, maxPersonaAvatar) {
			t.Fatalf("%dpx: ok=%v %.40q", side, ok, uri)
		}
		p := Persona{V: personaVersion, Guild: "0123456789abcdef0123456789abcdef", Net: "discord", Pid: strings.Repeat("ab", 16), Seq: 1, Name: "Malik", Avatar: uri}
		if !validPersona(p, p.Guild) {
			t.Fatalf("%dpx: a persona with the redrawn picture does not validate", side)
		}
	}
	for _, bad := range [][]byte{nil, []byte("<svg/>"), []byte("\x89PNG\r\n\x1a\nnot really")} {
		if uri, ok := PersonaPortrait(bad); ok || uri != "" {
			t.Fatalf("%q became %q", bad, uri)
		}
	}
}
