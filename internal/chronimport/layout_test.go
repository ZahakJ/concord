package chronimport

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeChannelFile(t *testing.T, dir, file string, channel map[string]any) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{
		"guild":   map[string]any{"id": "g", "name": "Benzene"},
		"channel": channel,
		"messages": []any{map[string]any{
			"id": file, "type": "Default", "timestamp": "2023-01-01T00:00:00.000+00:00",
			"content": "x", "author": map[string]any{"id": "u", "name": "a"},
		}},
	})
	if err := os.WriteFile(filepath.Join(dir, file), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// DiscordChatExporter names files "Guild - Category - channel [id].json", so
// file order is alphabetical, and a thread's file sorts under its parent's
// NAME as if it were a category. The archive came out in that order. A
// recorded position wins, and a thread follows its parent.
func TestScanOrdersChannelsLikeTheSidebar(t *testing.T) {
	dir := t.TempDir()
	writeChannelFile(t, dir, "a.json", map[string]any{"id": "c-zeta", "name": "zeta", "type": "GuildTextChat", "position": 0})
	writeChannelFile(t, dir, "b.json", map[string]any{"id": "t-1", "name": "a thread", "type": "GuildPublicThread", "categoryId": "c-zeta", "category": "zeta"})
	writeChannelFile(t, dir, "c.json", map[string]any{"id": "c-alpha", "name": "alpha", "type": "GuildTextChat", "position": "2"})
	writeChannelFile(t, dir, "d.json", map[string]any{"id": "c-mid", "name": "mid", "type": "GuildTextChat", "position": 1})
	writeChannelFile(t, dir, "e.json", map[string]any{"id": "c-none", "name": "unplaced", "type": "GuildTextChat"})
	writeChannelFile(t, dir, "f.json", map[string]any{"id": "t-2", "name": "zeta thread", "type": "GuildPublicThread", "categoryId": "c-zeta", "category": "zeta"})

	st, err := ScanChatExport(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range st.Channels {
		got = append(got, c.ID)
	}
	want := []string{"c-zeta", "t-1", "t-2", "c-mid", "c-alpha", "c-none"}
	if len(got) != len(want) {
		t.Fatalf("order %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order %v, want %v", got, want)
		}
	}
	thread, _ := st.ChannelByID("t-1")
	if p, ok := st.ThreadParent(*thread); !ok || p.ID != "c-zeta" {
		t.Fatalf("the thread's parent is %+v (%v)", p, ok)
	}
	if _, ok := st.ThreadParent(st.Channels[0]); ok {
		t.Fatal("a channel was taken for a thread")
	}
}

// An embed or a sticker of a shape nobody expected costs only itself: the
// message and its body still import.
func TestOddEmbedsDoNotCostTheMessage(t *testing.T) {
	var m Message
	raw := `{"id":"1","timestamp":"2023-01-01T00:00:00Z","content":"hi",` +
		`"embeds":[{"title":5},{"title":"Fine","description":"words"}],"stickers":"what"}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("an odd embed made the message unreadable: %v", err)
	}
	if got := m.EmbedText(); got != "> **Fine**\n> words" {
		t.Fatalf("embed text %q", got)
	}
	if n := m.StickerNames(); n != nil {
		t.Fatalf("a sticker field that is not a list gave %v", n)
	}
}

func TestEmojiLabelPrefersTheCharacter(t *testing.T) {
	cases := []struct {
		e    Emoji
		want string
	}{
		{Emoji{Name: "🙂", Code: "slight_smile"}, "🙂"}, // DiscordChatExporter
		{Emoji{Name: "thumbsup", Code: "👍"}, "👍"},     // the other way round
		{Emoji{Name: "KEKW", Code: "KEKW"}, ":KEKW:"}, // a name and no character
		{Emoji{ID: "9", Name: "Party"}, ":Party:"},
	}
	for _, c := range cases {
		if got := c.e.Label(); got != c.want {
			t.Errorf("%+v labelled %q, want %q", c.e, got, c.want)
		}
	}
}
