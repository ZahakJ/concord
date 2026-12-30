package discordnet

import (
	"slices"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/discord"
	"github.com/ZahakJ/concord/internal/mirror"
)

// notesComponents is a bot's post laid out in components, which has neither
// content nor embeds.
const notesComponents = `{
  "id": "1300000000000000107", "channel_id": "` + room + `", "guild_id": "` + space + `",
  "type": 0, "content": "", "timestamp": "2026-12-28T17:00:04.120000+00:00", "edited_timestamp": null,
  "author": {"id": "1100000000000000060", "username": "Notes", "discriminator": "2041", "avatar": null, "bot": true},
  "attachments": [], "embeds": [], "mentions": [], "mention_roles": [], "pinned": false, "tts": false, "flags": 32768,
  "components": [{"type": 17, "components": [
    {"type": 9, "components": [{"type": 10, "content": "### [Garden Club](https://garden.example/notes/)\n**Tuesday** at <t:1798477200:d>"}],
      "accessory": {"type": 11, "media": {"url": "https://img.garden.example/small.jpg"}}},
    {"type": 12, "items": [{"media": {"url": "https://img.garden.example/winter.jpg"}},
      {"media": {"url": "https://cdn.discordapp.com/attachments/1/2/badge.png?ex=1"}}]},
    {"type": 14},
    {"type": 1, "components": [{"type": 2, "style": 5, "label": "Open the [map]", "url": "https://garden.example/map"},
      {"type": 2, "style": 1, "label": "Remind me", "custom_id": "x"}]},
    {"type": 10, "content": "-# via garden.example"}
  ]}]
}`

const notesLayout = `> ### [Garden Club](https://garden.example/notes/)
> **Tuesday** at 28 Dec 2026 17:00 UTC
> [Picture](https://img.garden.example/small.jpg)
> [Picture](https://img.garden.example/winter.jpg)
> [Open the \[map\]](https://garden.example/map)
> -# via garden.example`

// Without its components such a post would read "(sticker or card)". New and edited alike.
func TestLayoutOfComponentsOnlyMessage(t *testing.T) {
	m := object(t, notesComponents)
	e := streamed(t, "MESSAGE_CREATE", raw(t, m))
	if e.Text != "" || e.Card != notesLayout || mirror.Shape(e.Card) != notesLayout {
		t.Fatalf("text %q, card\n%s\nwant\n%s", e.Text, e.Card, notesLayout)
	}
	// The picture Discord holds is attached; the others are links.
	if len(e.Files) != 1 || e.Files[0].Name != "badge.png" {
		t.Fatalf("files %+v", e.Files)
	}
	m["edited_timestamp"] = "2026-12-28T18:00:00+00:00"
	if e := streamed(t, "MESSAGE_UPDATE", raw(t, m)); e.Kind != mirror.KindEdit || e.Card != notesLayout {
		t.Fatalf("edit: %+v", e)
	}
}

// A bot's post can gain parts without an edit time. An update whose components
// show nothing, a pin of a post with only buttons for the bot, is no event.
func TestLateLayoutIsAnEdit(t *testing.T) {
	m := object(t, notesComponents)
	if e := streamed(t, "MESSAGE_UPDATE", raw(t, m)); e.Kind != mirror.KindEdit || !e.Edited.IsZero() || e.Card != notesLayout {
		t.Fatalf("%+v", e)
	}
	for _, c := range []any{nil, []any{}, []any{map[string]any{"type": 1, "components": []any{map[string]any{"type": 2, "style": 1, "label": "Vote"}}}}} {
		m["components"] = c
		if got := newAdapter(&fakeClient{}, space, nil).convert(discord.Event{Type: "MESSAGE_UPDATE", Data: raw(t, m)}, selfID); len(got) != 0 {
			t.Fatalf("%v: %+v", c, got)
		}
	}
}

func TestLayoutHostile(t *testing.T) {
	a := newAdapter(&fakeClient{}, space, nil)
	got := a.layout([]discord.Part{
		{Kind: discord.PartLink, Text: "x", URL: "javascript:alert(1)"},
		{Kind: discord.PartLink, Text: "a](https://b.example", URL: "https://c.example/"},
		{Kind: discord.PartLink, URL: "https://d.example/"},
		{Kind: discord.PartPicture, URL: "data:image/png;base64,AAAA"},
		{Kind: discord.PartText, Text: " \u200b"},
		{Kind: discord.PartText, Text: "```open"},
	}, nil)
	want := "> [a\\](https://b.example](https://c.example/)\n> https://d.example/\n> ```open\n> ```"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

// A forward of a bot's post has its words, its card and its picture in the
// forwarded message. Read as the message's own, they are still nobody's words
// here: no link code is taken from them.
func TestForwardShowsTheCardInside(t *testing.T) {
	m := object(t, `{"id":"1300000000000000120","channel_id":"`+room+`","guild_id":"`+space+`","type":0,"content":"",
	  "author":{"id":"`+userID+`","username":"mira"},"timestamp":"2026-12-28T17:00:00+00:00",
	  "message_reference":{"type":1,"message_id":"1300000000000000121","channel_id":"1300000000000000122"},
	  "message_snapshots":[{"message":{"content":"Notes are up",
	    "attachments":[{"id":"1300000000000000123","filename":"a.png","size":10,"url":"https://cdn.discordapp.com/attachments/1/2/a.png"}],
	    "embeds":[{"type":"rich","title":"Garden notes","description":"By <@`+userID+`>",
	      "image":{"url":"https://cdn.discordapp.com/attachments/1/3/b.png"}}],
	    "mentions":[{"id":"`+userID+`","username":"mira"}],
	    "sticker_items":[{"id":"13","name":"Wave","format_type":3}]}}]}`)
	e := streamed(t, "MESSAGE_CREATE", raw(t, m))
	const text, card = "*Forwarded message*\nNotes are up", "> **Garden notes**\n> By @mira\n[sticker: Wave]"
	if e.Text != text || e.Card != card || e.Person {
		t.Fatalf("%+v", e)
	}
	if len(e.Files) != 2 || e.Files[0].Name != "a.png" || e.Files[1].Name != "b.png" {
		t.Fatalf("files %+v", e.Files)
	}
	// An update without an edit time replaces the body: the forwarded words
	// must be in it.
	if e := streamed(t, "MESSAGE_UPDATE", raw(t, m)); e.Kind != mirror.KindEdit || e.Text != text || e.Card != card {
		t.Fatalf("update %+v", e)
	}
	// Four forwards of ten cards are still one message's worth.
	in := m["message_snapshots"].([]any)[0]
	in.(map[string]any)["message"].(map[string]any)["embeds"] = slices.Repeat([]any{map[string]any{"title": "A"}}, 10)
	m["message_snapshots"] = []any{in, in, in, in}
	if e := streamed(t, "MESSAGE_CREATE", raw(t, m)); strings.Count(e.Card, "> **A**") != maxCards || strings.Count(e.Card, "[sticker") != maxStickers {
		t.Fatalf("card\n%s", e.Card)
	}
}

// A preview that comes after a poll was posted keeps the poll.
func TestLatePreviewKeepsThePoll(t *testing.T) {
	m := object(t, `{"id":"1300000000000000130","channel_id":"`+room+`","guild_id":"`+space+`","type":0,"content":"see https://a.example/tea",
	  "author":{"id":"`+userID+`","username":"mira"},"timestamp":"2026-12-28T17:00:00+00:00",
	  "poll":{"question":{"text":"Tea?"},"answers":[{"poll_media":{"text":"Yes"}}]}}`)
	sent := streamed(t, "MESSAGE_CREATE", raw(t, m))
	m["embeds"] = []any{map[string]any{"type": "article", "title": "Tea", "url": "https://a.example/tea"}}
	e := streamed(t, "MESSAGE_UPDATE", raw(t, m))
	if e.Text != sent.Text || !strings.HasSuffix(e.Text, "*Poll:* Tea?\n- Yes") || e.Card != "> [**Tea**](https://a.example/tea)" {
		t.Fatalf("%+v", e)
	}
}
