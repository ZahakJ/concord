package discordnet

import (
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

// Without its components such a post would read "(no text)". New and edited alike.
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
