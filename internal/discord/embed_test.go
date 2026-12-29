package discord

import (
	"strings"
	"testing"
)

// An embed or sticker of an odd shape costs only itself, never the message.
func TestLenientListKeepsTheMessage(t *testing.T) {
	head := `{"id":"1","channel_id":"2","timestamp":"2026-12-13T10:00:00Z","author":{"id":"3"},"content":"hi",`
	for _, c := range []struct {
		body             string
		embeds, stickers int
	}{
		{`"embeds":[{"title":5},7,null,{"title":"Fine","author":null,"fields":[{"name":"a","value":"b"}]}],"sticker_items":[{"id":"9","name":"x","format_type":1},"y"]}`, 1, 1},
		{`"embeds":"what","sticker_items":{}}`, 0, 0},
		{`"embeds":null}`, 0, 0},
	} {
		m, err := DecodeMessage([]byte(head + c.body))
		if err != nil {
			t.Fatalf("%s: %v", c.body, err)
		}
		if m.Content != "hi" || len(m.Embeds) != c.embeds || len(m.Stickers) != c.stickers {
			t.Fatalf("%s: %+v", c.body, m)
		}
	}
}

func TestStickerPictureURL(t *testing.T) {
	for _, c := range []struct {
		s         Sticker
		url, name string
	}{
		{Sticker{ID: "9", Name: "a", Format: StickerAPNG}, "https://cdn.discordapp.com/stickers/9.png", "a.png"},
		{Sticker{ID: "9", Name: "a", Format: StickerGIF}, "https://media.discordapp.net/stickers/9.gif", "a.gif"},
		{Sticker{ID: "9", Name: "a", Format: StickerLottie}, "", "a.png"},
		{Sticker{ID: "9/../x", Name: "a", Format: StickerPNG}, "", "a.png"},
	} {
		if c.s.PictureURL() != c.url || c.s.PictureName() != c.name {
			t.Errorf("%+v: %q %q", c.s, c.s.PictureURL(), c.s.PictureName())
		}
	}
}

// An update is held to the same number of embeds as a message.
func TestMessageUpdateEmbeds(t *testing.T) {
	head := `{"id":"1","channel_id":"2","content":"hi","embeds":[{"title":"A"}`
	u, err := DecodeMessageUpdate([]byte(head + `,7],"sticker_items":[{"id":"9","name":"x","format_type":1}]}`))
	if err != nil || len(u.Embeds) != 1 || len(u.Stickers) != 1 {
		t.Fatalf("%+v %v", u, err)
	}
	if _, err := DecodeMessageUpdate([]byte(head + strings.Repeat(`,{"title":"A"}`, maxEmbeds) + `]}`)); err == nil {
		t.Fatal("too many embeds were let through")
	}
}
