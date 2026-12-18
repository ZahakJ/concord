package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	goimage "image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// pastPNG is a distinct small PNG per n.
func pastPNG(t *testing.T, n int) string {
	t.Helper()
	img := goimage.NewRGBA(goimage.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{uint8(n), uint8(n >> 8), 7, 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestPastPicturesCappedAndOrdered(t *testing.T) {
	c := newLinkCast(t)
	s := c.a
	var uris []string
	for i := 0; i < maxPictureHistory+5; i++ {
		u := pastPNG(t, i+1)
		uris = append(uris, u)
		if err := s.setOwnNameAvatar(nil, &u); err != nil {
			t.Fatal(err)
		}
	}
	past := s.PastPictures()
	if len(past) != maxPictureHistory {
		t.Fatalf("%d past pictures, want the cap %d", len(past), maxPictureHistory)
	}
	// Newest first: the one before the current picture leads.
	if past[0].Image != uris[len(uris)-2] {
		t.Fatal("not newest first")
	}
	for _, p := range past {
		if p.Image == uris[len(uris)-1] {
			t.Fatal("the current picture is in the history")
		}
		if len(p.Image) > maxAvatarBytes {
			t.Fatal("an entry over the profile picture's size")
		}
	}
	// Going back moves the current one in and the chosen one out.
	if err := s.UsePastPicture(past[3].ID); err != nil {
		t.Fatal(err)
	}
	now := s.PastPictures()
	if now[0].Image != uris[len(uris)-1] {
		t.Fatal("the replaced picture is not first")
	}
	for _, p := range now {
		if p.ID == past[3].ID {
			t.Fatal("the picture in use is still listed")
		}
	}
	if err := s.ForgetPastPicture(now[0].ID); err != nil {
		t.Fatal(err)
	}
	if len(s.PastPictures()) != len(now)-1 {
		t.Fatal("forget")
	}
	if err := s.UsePastPicture("nope"); err == nil {
		t.Fatal("an unknown id was used")
	}
	// SetProfile keeps the replaced picture too; a non-image never enters.
	before := len(s.PastPictures())
	cur := s.selfProfileFields()
	cur.Avatar = pastPNG(t, 999)
	if err := s.SetProfile(cur); err != nil {
		t.Fatal(err)
	}
	if len(s.PastPictures()) != min(before+1, maxPictureHistory) {
		t.Fatal("SetProfile did not keep the replaced picture")
	}
	s.notePastPicture("data:text/html;base64,PHNjcmlwdD4=", "")
	for _, p := range s.PastPictures() {
		if strings.HasPrefix(p.Image, "data:text") {
			t.Fatal("a non-image entered the history")
		}
	}
}

// The history never reaches anyone else: not the profile record peers learn,
// not a guild's state or sync answer, not the device hello's profile.
func TestPastPicturesNeverLeaveTheDevice(t *testing.T) {
	c := newLinkCast(t)
	s := c.a
	secret := pastPNG(t, 4242)
	if err := s.setOwnNameAvatar(nil, &secret); err != nil {
		t.Fatal(err)
	}
	cur := pastPNG(t, 4243)
	if err := s.setOwnNameAvatar(nil, &cur); err != nil {
		t.Fatal(err)
	}
	if p := s.PastPictures(); len(p) != 1 || p[0].Image != secret {
		t.Fatal("setup: the old picture is not in the history")
	}
	needle := secret[len("data:image/png;base64,"):]
	check := func(what string, v any) {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(what, err)
		}
		if bytes.Contains(raw, []byte(needle)) || bytes.Contains(raw, []byte(pictureHistoryKey)) {
			t.Fatalf("%s carries a past picture", what)
		}
	}
	check("the self profile", s.SelfProfile())
	check("the stored profile fields", s.selfProfileFields())
	check("the profile its own devices are sent", s.selfStoredProfile())
	g := domain.Guild{ID: "g1"}
	if held := s.guilds["g1"]; held != nil {
		g = *held
	}
	src := s.syncSourceFor("g1", g, time.Now().Unix())
	check("the guild's sync answer", src)
	check("the sync digest", sourceDigest(src))
	check("the guild's state", g)
	// What another member learns of Alice.
	check("Alice as Bob knows her", c.b.ProfileOf(c.alice.Fingerprint()))
}
