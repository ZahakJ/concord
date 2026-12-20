package mirror

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"
)

// pngFace is a picture as Discord's CDN serves one at size=64 and more.
func pngFace(t *testing.T, side int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, side, side))
	for y := 0; y < side; y++ {
		for x := 0; x < side; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 255 / side), uint8(y * 255 / side), 160, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

const tPicture = "https://cdn.discordapp.com/avatars/1200000000000000007/0123456789abcdef0123456789abcdef.png?size=64"

func withPicture(e Event, url string) Event {
	e.Author.Picture = url
	return e
}

// The persona a mirrored author is published with carries their picture,
// fetched from the network and redrawn as a small data URI (3.2). Before,
// the record went out with a name alone, and every mirrored row was drawn
// with initials while the same people's archive rows had their faces.
func TestPersonaCarriesPicture(t *testing.T) {
	w := newWorld(t)
	w.net.files[tPicture] = pngFace(t, 256)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	w.net.post(withPicture(msg(1, "one"), tPicture))
	w.net.post(withPicture(msg(2, "two"), tPicture))
	start(t, w.runner(t))
	eventually(t, "2", func() bool { return w.cursor(t) == mid(2) })
	ps := w.core.published()
	if len(ps) != 1 {
		t.Fatalf("%d persona records for one author with one picture, want 1", len(ps))
	}
	a := ps[0].Avatar
	if !strings.HasPrefix(a, "data:image/jpeg;base64,") || len(a) > 8<<10 {
		t.Fatalf("persona picture %.40q (%d bytes), want a JPEG data URI under 8 KiB", a, len(a))
	}
	if ps[0].Name != "Malik" || ps[0].Pid == "" {
		t.Fatalf("persona %+v", ps[0])
	}
}

// A picture that cannot be had leaves the persona with its name, and is not
// fetched again for every message: once per pictureRetry. When it can be
// had, the persona is published again with it.
func TestPersonaPictureRetried(t *testing.T) {
	w := newWorld(t)
	r := w.runner(t)
	now := time.UnixMilli(1797120400000)
	r.now = func() time.Time { return now }
	a := Author{ID: "1200000000000000007", Name: "Malik", Picture: tPicture}
	w.net.fetchErr = errors.New("cdn down")
	r.persona(nil, a)
	r.persona(nil, a)
	if ps := w.core.published(); len(ps) != 1 || ps[0].Avatar != "" {
		t.Fatalf("records %+v, want one, without a picture", ps)
	}
	if w.net.fetches != 1 {
		t.Fatalf("%d fetches inside the retry time, want 1", w.net.fetches)
	}
	w.net.mu.Lock()
	w.net.fetchErr = nil
	w.net.files[tPicture] = pngFace(t, 64)
	w.net.mu.Unlock()
	now = now.Add(pictureRetry + time.Second)
	r.persona(nil, a)
	ps := w.core.published()
	if len(ps) != 2 || !strings.HasPrefix(ps[1].Avatar, "data:image/jpeg;base64,") {
		t.Fatalf("after the retry time: %d records, last picture %.30q", len(ps), ps[len(ps)-1].Avatar)
	}
	// A new picture on Discord is a new URL: published again.
	b := a
	b.Picture = strings.Replace(tPicture, "0123", "4567", 1)
	w.net.files[b.Picture] = pngFace(t, 96)
	r.persona(nil, b)
	if ps := w.core.published(); len(ps) != 3 {
		t.Fatalf("a changed picture was not published: %d records", len(ps))
	}
	// Something that is not a picture is left out, as a failure.
	c := a
	c.Picture = strings.Replace(tPicture, "0123", "89ab", 1)
	w.net.files[c.Picture] = []byte("<html>not a picture</html>")
	r.persona(nil, c)
	if ps := w.core.published(); len(ps) != 3 {
		t.Fatalf("an unreadable picture replaced a good one: %d records", len(ps))
	}
}

// Authors who wrote before a start are refreshed by the re-check after it
// (4.5), so a persona published without its picture heals on every past row
// without waiting for its author to write again.
func TestRecheckRefreshesPersonaPicture(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	w.net.post(msg(1, "before pictures"))
	stop := start(t, w.runner(t))
	eventually(t, "1", func() bool { return w.cursor(t) == mid(1) })
	_ = stop()
	if ps := w.core.published(); len(ps) != 1 || ps[0].Avatar != "" {
		t.Fatalf("first run: %+v", ps)
	}
	// The same message, now with the picture a newer bridge reads.
	w.net.mu.Lock()
	w.net.msgs[tRemote][0].Author.Picture = tPicture
	w.net.files[tPicture] = pngFace(t, 128)
	w.net.mu.Unlock()
	// The re-check reads back reconcileWindow from now; pin now beside the
	// message so the test does not depend on the day it runs.
	r := w.runner(t)
	r.now = func() time.Time { return time.UnixMilli(1797120400000).Add(time.Hour) }
	start(t, r)
	eventually(t, "the persona again, with its picture", func() bool {
		ps := w.core.published()
		return len(ps) == 2 && strings.HasPrefix(ps[1].Avatar, "data:image/")
	})
	if got := w.core.mids(); len(got) != 1 {
		t.Fatalf("the re-check sent the message again: %v", got)
	}
}

// File hosts that do not answer cost one wait, not one for each author: after
// a fetch runs out its time no picture is fetched for pictureBackoff. And a
// picture not had is published as "keep what is held", never as "none".
func TestPersonaPictureBackoff(t *testing.T) {
	w := newWorld(t)
	r := w.runner(t)
	now := time.UnixMilli(1797120400000)
	r.now = func() time.Time { return now }
	r.mu.Lock()
	r.pictureDown = now
	r.mu.Unlock()
	w.net.files[tPicture] = pngFace(t, 64)
	a := Author{ID: "1200000000000000007", Name: "Malik", Picture: tPicture}
	r.persona(nil, a)
	if ps := w.core.published(); w.net.fetches != 0 || len(ps) != 1 || ps[0].Avatar != "" || !ps[0].KeepAvatar {
		t.Fatalf("inside the backoff: %d fetches, records %+v", w.net.fetches, ps)
	}
	now = now.Add(pictureBackoff + time.Second)
	r.persona(nil, a)
	if ps := w.core.published(); w.net.fetches != 1 || len(ps) != 2 || ps[1].Avatar == "" || ps[1].KeepAvatar {
		t.Fatalf("after the backoff: %d fetches, records %+v", w.net.fetches, ps)
	}
}
