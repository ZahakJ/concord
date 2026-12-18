package app

import (
	"bytes"
	"errors"
	goimage "image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"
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

// The bridge offers every author again after each start. A record that says
// what the held one says is not published again, and a picture that could not
// be fetched this time (KeepAvatar) does not take away the one the guild holds.
func TestPublishPersonaKeepsPictureAndSkipsUnchanged(t *testing.T) {
	w := newMirrorWorld(t)
	w.install(t, 1)
	w.s.id = w.bridge
	const face = "data:image/jpeg;base64,/9j/4AAQ"
	p := persona(1, "Malik")
	p.Avatar = face
	if ok, err := w.s.ingestPersona(mgGuild, signPersona(t, w.bridge, p), time.Now().Add(-time.Hour)); !ok {
		t.Fatal(err)
	}
	held := func() Persona {
		t.Helper()
		got := w.s.personaFor(mgGuild, "discord", p.Pid, w.bridge.PublicKey())
		if got == nil {
			t.Fatal("no persona held")
		}
		return *got
	}
	// The same again, picture fetched or not: no new record.
	for _, in := range []PersonaInput{
		{Net: "discord", Pid: p.Pid, Name: "Malik", Avatar: face},
		{Net: "discord", Pid: p.Pid, Name: "Malik", KeepAvatar: true},
	} {
		if err := w.s.PublishPersona(mgGuild, in); err != nil {
			t.Fatal(err)
		}
		if got := held(); got.Seq != 1 {
			t.Fatalf("an unchanged persona was published again: seq %d", got.Seq)
		}
	}
	// A rename while the picture cannot be had keeps the picture.
	delete(w.s.guilds, mgGuild) // no group to broadcast to in this world
	if err := w.s.PublishPersona(mgGuild, PersonaInput{Net: "discord", Pid: p.Pid, Name: "Malik II", KeepAvatar: true}); err != nil {
		t.Fatal(err)
	}
	if got := held(); got.Seq != 2 || got.Name != "Malik II" || got.Avatar != face {
		t.Fatalf("after a rename without a fetch: %+v", got)
	}
	// No picture and no KeepAvatar is a picture taken away.
	if err := w.s.PublishPersona(mgGuild, PersonaInput{Net: "discord", Pid: p.Pid, Name: "Malik II"}); !errors.Is(err, errPersonaPace) {
		t.Fatalf("a record without the picture should have been made, and paced: %v", err)
	}
}

// The bridge's profile from its bot: the picture redrawn within the profile
// caps, the About me plain and cut, nothing else of the profile touched.
func TestSetMirrorProfile(t *testing.T) {
	id := mustID(t)
	s := chronicleTestService(t, id, id)
	img := goimage.NewNRGBA(goimage.Rect(0, 0, 512, 512))
	for i := range img.Pix {
		img.Pix[i] = byte(i * 3)
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	about := "I mirror Benzene.‮ evil\nline two " + strings.Repeat("x", 400)
	if err := s.SetMirrorProfile(MirrorProfileInput{Name: "Binary", Avatar: b.Bytes(), About: about}); err != nil {
		t.Fatal(err)
	}
	p := s.selfStoredProfile()
	if p.Name != "Binary" || !strings.HasPrefix(p.Avatar, "data:image/jpeg;base64,") || !validImageDataURI(p.Avatar, maxAvatarBytes) {
		t.Fatalf("profile name %q avatar %.30q", p.Name, p.Avatar)
	}
	if strings.ContainsRune(p.Bio, '‮') || len(p.Bio) > maxBioBytes || !strings.HasPrefix(p.Bio, "I mirror Benzene.") {
		t.Fatalf("bio %q", p.Bio)
	}
	if err := s.SetMirrorProfile(MirrorProfileInput{Name: "Binary", Avatar: []byte("not a picture")}); err == nil {
		t.Fatal("a file that is no picture became a profile picture")
	}
}
