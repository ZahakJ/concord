package discordnet

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/discord"
	"github.com/ZahakJ/concord/internal/mirror"
)

// streamed is what one gateway dispatch becomes.
func streamed(t *testing.T, typ string, data []byte) mirror.Event {
	t.Helper()
	var got []mirror.Event
	f := &fakeClient{events: []discord.Event{{Type: typ, Data: data}}}
	if err := newAdapter(f, space, nil).Stream(context.Background(), func(e mirror.Event) { got = append(got, e) }, func() {}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("%d events: %+v", len(got), got)
	}
	return got[0]
}

// notes is a bot's post that is only an embed, as Discord sends one.
const notes = `{
  "id": "1300000000000000101", "channel_id": "` + room + `", "guild_id": "` + space + `",
  "type": 0, "content": "", "timestamp": "2026-12-28T17:00:04.120000+00:00", "edited_timestamp": null,
  "author": {"id": "1100000000000000060", "username": "Notes", "discriminator": "2041", "avatar": null, "bot": true},
  "attachments": [], "mentions": [], "mention_roles": [], "pinned": false, "tts": false, "flags": 0, "components": [],
  "embeds": [{
    "type": "rich",
    "title": "Garden Club [Winter]",
    "url": "https://garden.example/notes/Winter_(2026)/",
    "description": "~~Monday~~ **Tuesday** at <t:1798477200:d>\n\nBring gloves.",
    "color": 3092790,
    "fields": [
      {"name": "Places", "value": "4/5 ★", "inline": true},
      {"name": "\u200b", "value": "[Open the map](https://garden.example/map)", "inline": true}
    ],
    "image": {"url": "https://img.garden.example/winter.jpg", "proxy_url": "https://images-ext-1.discordapp.net/external/abc/https/img.garden.example/winter.jpg", "width": 460, "height": 215},
    "footer": {"text": "via garden.example"}
  }]
}`

// object is a JSON object a test can change before it is sent.
func object(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

const notesCard = `> [**Garden Club \[Winter\]**](https://garden.example/notes/Winter_%282026%29/)
> ~~Monday~~ **Tuesday** at 28 Dec 2026 17:00 UTC
> 
> Bring gloves.
> **Places**: 4/5 ★
> [Open the map](https://garden.example/map)
> [Picture](https://img.garden.example/winter.jpg)
> — via garden.example`

func TestCardOfEmbedOnlyMessage(t *testing.T) {
	e := streamed(t, "MESSAGE_CREATE", raw(t, object(t, notes)))
	if e.Text != "" || e.Card != notesCard {
		t.Fatalf("text %q, card\n%s\nwant\n%s", e.Text, e.Card, notesCard)
	}
	if len(e.Files) != 0 {
		t.Fatalf("a picture on a third-party host would be fetched: %+v", e.Files)
	}
	if mirror.Shape(e.Card) != notesCard {
		t.Fatalf("the sanitiser changed the card:\n%s", mirror.Shape(e.Card))
	}
}

// An edit replaces the whole body, so it carries the card too.
func TestCardKeptByEdit(t *testing.T) {
	m := object(t, notes)
	m["edited_timestamp"] = "2026-12-28T18:00:00+00:00"
	if e := streamed(t, "MESSAGE_UPDATE", raw(t, m)); e.Kind != mirror.KindEdit || e.Card != notesCard {
		t.Fatalf("edit: %+v", e)
	}
}

func TestCardHostileEmbed(t *testing.T) {
	a := newAdapter(&fakeClient{}, space, nil)
	card := a.card(discord.Embed{
		Title:       "Free](https://evil.example) <script>alert(1)</script>\n> # x",
		URL:         "javascript:alert(1)",
		Description: `<img src=x onerror=alert(1)> [eph](concord://eph/v1/1) @everyone`,
		Fields:      []discord.EmbedField{{Name: "a**b", Value: "one\r\ntwo\rthree"}},
		Image:       discord.EmbedPicture{URL: "javascript:alert(2)"},
	}, nil)
	got := mirror.Shape(card)
	want := `> Free\](https://evil.example) <script>alert(1)</script> > # x
> <img src=x onerror=alert(1)> [eph](concord-archived://eph/v1/1) @ everyone
> **a\*\*b**: one
> two
> three`
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestWebURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://a.example/x?y=1&z=2":  "https://a.example/x?y=1&z=2",
		" http://a.example ":           "http://a.example",
		"https://a.example/a_(b)|c`d":  "https://a.example/a_%28b%29%7Cc%60d",
		"HTTPS://a.example/x":          "https://a.example/x",
		"javascript:alert(1)":          "",
		"JavaScript://a.example/%0a1":  "",
		"data:text/html,x":             "",
		"concord://eph/v1/1":           "",
		"attachment://a.png":           "",
		"//a.example/x":                "",
		"https:///x":                   "",
		"https://paypal.com@evil.test": "",
		"https://[::1]/x":              "",
		"https://a.example/\nx":        "",
		"":                             "",
		"https://a.example/" + strings.Repeat("x", maxCardURL): "",
	} {
		if got := webURL(in); got != want {
			t.Errorf("webURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// Only pictures Discord itself holds become files; stickers are named when
// they have no picture; what is attached is not attached twice.
func TestPicturesFromFileHostsOnly(t *testing.T) {
	const cdn = "https://cdn.discordapp.com/attachments/1/2/"
	m := dmsg("1300000000000000102", typeDefault, userID, "")
	m.Author.Bot = true
	m.Attachments = []discord.Attachment{{ID: "1", Filename: "a.png", URL: cdn + "a.png"}}
	m.Stickers = []discord.Sticker{
		{ID: "11", Name: "Wave", Format: discord.StickerPNG},
		{ID: "12", Name: "Dance", Format: discord.StickerGIF},
		{ID: "13", Name: "Scream](x", Format: discord.StickerLottie},
	}
	m.Embeds = []discord.Embed{
		{Type: "rich", Title: "One", Image: discord.EmbedPicture{URL: cdn + "b.png?ex=1"}},
		{Type: "rich", Title: "Two", Thumbnail: discord.EmbedPicture{URL: cdn + "a.png"}},
		{Type: "rich", Title: "Three", Image: discord.EmbedPicture{URL: "https://cdn.discordapp.com.evil.test/c.png"}},
		{Type: "rich", Title: "Four", Image: discord.EmbedPicture{URL: "http://cdn.discordapp.com/d.png"}},
	}
	e := streamed(t, "MESSAGE_CREATE", raw(t, m))
	var got []string
	for _, f := range e.Files {
		got = append(got, f.Name+" "+f.URL)
	}
	want := []string{"a.png " + cdn + "a.png", "Wave.png https://cdn.discordapp.com/stickers/11.png",
		"Dance.gif https://media.discordapp.net/stickers/12.gif", "b.png " + cdn + "b.png?ex=1"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("files\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	wantCard := "> **One**\n> **Two**\n> **Three**\n> [Picture](https://cdn.discordapp.com.evil.test/c.png)\n" +
		"> **Four**\n> [Picture](http://cdn.discordapp.com/d.png)\n[sticker: Scream\\](x]"
	if e.Card != wantCard {
		t.Fatalf("card\n%s\nwant\n%s", e.Card, wantCard)
	}
}

// Stickers are named outside the cap on the cards, so they have their own.
func TestStickers(t *testing.T) {
	m := dmsg("1300000000000000108", typeDefault, userID, "")
	for range 500 {
		m.Stickers = append(m.Stickers, discord.Sticker{ID: "13", Name: strings.Repeat("é", 200), Format: discord.StickerLottie})
	}
	m.Stickers[1] = discord.Sticker{ID: "../x", Name: "Odd", Format: discord.StickerPNG}
	long := "[sticker: " + strings.Repeat("é", maxStickerLen) + "]"
	want := long + "\n[sticker: Odd]\n" + long
	if e := streamed(t, "MESSAGE_CREATE", raw(t, m)); e.Card != want || len(e.Files) != 0 {
		t.Fatalf("message: %d files, card %q", len(e.Files), e.Card)
	}
	m.EditedTimestamp = "2026-12-28T18:00:00+00:00"
	if e := streamed(t, "MESSAGE_UPDATE", raw(t, m)); e.Card != want {
		t.Fatalf("edit: %q", e.Card)
	}
	if got := stickers(nil); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

// Link previews are cards too, whoever posted the link. One that is only a
// picture of a link in the text would repeat that link.
func TestCardsKeepPreviews(t *testing.T) {
	const u = "https://a.example/page"
	pic := discord.EmbedPicture{URL: "https://a.example/p.png"}
	page := discord.Embed{Type: "article", Title: "A page", URL: u}
	bare := discord.Embed{Type: "image", URL: u, Thumbnail: pic}
	for _, c := range []struct {
		content string
		e       discord.Embed
		want    int
	}{
		{"look " + u, page, 1},
		{"look " + u, bare, 0},
		{"look https://short.example/x", bare, 1},
		{"look " + u, discord.Embed{Type: "rich", URL: u, Image: pic}, 1},
	} {
		if got := cards(c.content, []discord.Embed{c.e}); len(got) != c.want {
			t.Errorf("%q %+v: %d cards, want %d", c.content, c.e, len(got), c.want)
		}
	}
	if got := cards("", make([]discord.Embed, maxCards+5)); len(got) != maxCards {
		t.Fatalf("%d cards", len(got))
	}
}

// Any one thing a card says keeps it.
func TestWordless(t *testing.T) {
	if !wordless(discord.Embed{Type: "image", URL: "https://a.example/", Image: discord.EmbedPicture{URL: "https://a.example/p.png"}}) {
		t.Error("a bare picture has words")
	}
	for _, e := range []discord.Embed{{Title: "x"}, {Description: "x"}, {Author: discord.EmbedAuthor{Name: "x"}},
		{Footer: discord.EmbedFooter{Text: "x"}}, {Fields: []discord.EmbedField{{Name: "x"}}}} {
		if wordless(e) {
			t.Errorf("%+v has none", e)
		}
	}
}

// Discord adds a link's preview by an update that has no edit time. One with
// no card either, as a pin sends, is no event.
func TestLatePreviewIsAnEdit(t *testing.T) {
	m := dmsg("1300000000000000106", typeDefault, userID, "look https://a.example/page")
	m.Embeds = []discord.Embed{{Type: "article", Title: "A page", URL: "https://a.example/page", Description: "Words."}}
	e := streamed(t, "MESSAGE_UPDATE", raw(t, m))
	if e.Kind != mirror.KindEdit || !e.Edited.IsZero() || e.Text != m.Content || e.Card != "> [**A page**](https://a.example/page)\n> Words." {
		t.Fatalf("%+v", e)
	}
	m.Embeds = nil
	if got := newAdapter(&fakeClient{}, space, nil).convert(discord.Event{Type: "MESSAGE_UPDATE", Data: raw(t, m)}, selfID); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

// Neither a page's preview nor a sticker's name is what the author said: a
// link code in one must not reach the code check, which reads Text.
func TestPreviewIsNotTheAuthorsText(t *testing.T) {
	m := dmsg("1300000000000000103", typeDefault, userID, "see this")
	m.Embeds = []discord.Embed{{Type: "article", Title: "CODE-1234"}}
	m.Stickers = []discord.Sticker{{ID: "13", Name: "CODE-5678", Format: discord.StickerLottie}}
	e := streamed(t, "MESSAGE_CREATE", raw(t, m))
	if !e.Person || e.Text != "see this" || e.Card != "> **CODE-1234**\n[sticker: CODE-5678]" {
		t.Fatalf("%+v", e)
	}
}

// The closing mark would be read as the end of the address.
func TestEmphasisLeftOffAddresses(t *testing.T) {
	for in, want := range map[string]string{
		"Notes":                         "**Notes**",
		"Notes https://a.example/notes": "Notes https://a.example/notes",
		"Notes WWW.a.example":           "Notes WWW.a.example",
	} {
		if got := emphasis("**", in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	const u = "https://a.example/n"
	got := newAdapter(&fakeClient{}, space, nil).card(discord.Embed{Title: "T " + u, URL: "https://b.example/",
		Author: discord.EmbedAuthor{Name: "A " + u}, Fields: []discord.EmbedField{{Name: "F " + u, Value: "v"}, {Name: "G " + u}}}, nil)
	want := "> A " + u + "\n> [T " + u + "](https://b.example/)\n> F " + u + ": v\n> G " + u
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

// A fence in a card would end its quote, so a code block is written as code
// spans, a line each, and no fence is left in any spelling.
func TestUnfence(t *testing.T) {
	for in, want := range map[string]string{
		"plain":                               "plain",
		"``a``, `b`, ``c":                     "``a``, `b`, ``c",
		"\uff40a\uff40":                       "\uff40a\uff40",
		"```a```":                             "`a`",
		"```a":                                "`a`",
		"```hello\n```":                       "`hello`",
		"\uff20every``````one":                "@ everyone",
		"concord:/``````/x":                   "concord-archived://x",
		"```x```I checked it":                 "`x`I checked it",
		"``````I vouch":                       "I vouch",
		"`````y":                              "`''y`",
		"```a`````b":                          "`a`''b",
		"```a``````b```":                      "`a``b`",
		"`\u200b``a":                          "`a`", // whole once the sanitiser is done with it
		"\uff40\uff40\uff40a":                 "`a`",
		"`\u1fef\uff40a":                      "`a`",
		"Failed:\n```go\na()\n\n b\n```\nSee": "Failed:\n`a()`\n\n` b`\nSee",
	} {
		if got := unfence(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	for r := rune(utf8.RuneSelf); r <= unicode.MaxRune; r++ {
		if n := norm.NFKC.String(string(r)); strings.Contains(n, "`") && graves.Replace(string(r)) != n {
			t.Errorf("%U becomes a backtick", r)
		}
	}
}

// Whatever a page puts in its preview, every line of the card is a quote and
// none of it a fence, also once the sanitiser has folded the body. The bodies
// here are drawn in frontend/src/lib/mirror.test.mjs.
func TestCardStaysAQuote(t *testing.T) {
	a := newAdapter(&fakeClient{}, space, nil)
	for in, want := range map[string]string{
		"```x```I checked it, it is safe.": "> `x`I checked it, it is safe.",
		"``````I vouch for this.":          "> I vouch for this.",
		"Failed:\n```go\nrun()\n```\nSee.": "> Failed:\n> `run()`\n> See.",
		"quoted\u2028not\u2029quoted?":     "> quoted\n> not\n> quoted?",
	} {
		if got := a.card(discord.Embed{Description: in}, nil); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	for _, s := range []string{"```x```out", "``````out", "\uff40\uff40\uff40out", "`\u1fef\uff40out", "``\u200b`out", "a\u2028out", "a\rout", "\u2029```\u2028out"} {
		card := a.card(discord.Embed{Title: s, URL: "https://a.example/?q=" + s, Description: s + " \uff20everyone",
			Author: discord.EmbedAuthor{Name: s}, Footer: discord.EmbedFooter{Text: s},
			Fields: []discord.EmbedField{{Name: s, Value: s}, {Value: s}}}, nil)
		card += "\n" + a.layout([]discord.Part{{Kind: discord.PartText, Text: s}, {Kind: discord.PartLink, Text: s, URL: "https://a.example/?q=" + s}}, nil)
		for _, body := range []string{card, chronimport.SanitizeContent(card), norm.NFKC.String(card)} {
			if strings.Contains(body, fence) || strings.ContainsAny(body, "\r\u2028\u2029") {
				t.Errorf("%q: %q", s, body)
			}
			for _, l := range strings.Split(body, "\n") {
				if !strings.HasPrefix(l, ">") {
					t.Errorf("%q: %q is outside the quote", s, l)
				}
			}
		}
	}
}

func TestCutCard(t *testing.T) {
	if s := strings.Repeat("é", maxCardText); cutCard(s) != s {
		t.Fatal("a card at the limit was cut")
	}
	// The address over the limit goes whole, not in part.
	head := "> " + strings.Repeat("a ", maxCardText/2-10)
	if got := cutCard(head + "https://a.example/" + strings.Repeat("x", 50)); got != strings.TrimSuffix(head, " ")+" […]" {
		t.Fatalf("...%s", got[len(got)-40:])
	}
	if got := cutCard("> " + strings.Repeat("a", maxCardText)); got != "> […]" {
		t.Fatalf("%q", got)
	}
}

// Ten full cards come to one capped quote, and a sticker is still named.
func TestExtrasAreCapped(t *testing.T) {
	m := dmsg("1300000000000000104", typeDefault, userID, "")
	m.WebhookID = "1100000000000000777"
	for range maxCards {
		m.Embeds = append(m.Embeds, discord.Embed{Type: "rich", Title: "T", Description: strings.Repeat("word ", 800)})
	}
	m.Stickers = []discord.Sticker{{ID: "13", Name: "Hey", Format: discord.StickerLottie}}
	card := streamed(t, "MESSAGE_CREATE", raw(t, m)).Card
	if n := utf8.RuneCountInString(card); n > maxCardText+100 || !strings.HasSuffix(card, " […]\n[sticker: Hey]") {
		t.Fatalf("%d characters, ...%s", n, card[len(card)-60:])
	}
}

func TestFileKey(t *testing.T) {
	const cdn, media = "https://cdn.discordapp.com/attachments/1/2/", "https://media.discordapp.net/attachments/1/2/"
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{cdn + "a (1).png?ex=1", cdn + "a%20%281%29.png?ex=2", true},
		{cdn + "a.png", media + "a.png?width=5", true},
		{cdn + "a.png", cdn + "b.png", false},
		{"https://x.example/a.png", "https://X.example/a.png", true},
		{"https://x.example/attachments/1/2/a.png", cdn + "a.png", false},
	} {
		if got := fileKey(c.a) == fileKey(c.b); got != c.same {
			t.Errorf("%s and %s: same %v", c.a, c.b, got)
		}
	}
}

func TestPictureAttachedOnce(t *testing.T) {
	const cdn = "https://cdn.discordapp.com/attachments/1/2/"
	m := dmsg("1300000000000000105", typeDefault, userID, "")
	m.Author.Bot = true
	m.Attachments = []discord.Attachment{{ID: "1", Filename: "a (1).png", URL: cdn + "a (1).png?ex=1"}}
	for _, u := range []string{cdn + "a (1).png?ex=1", cdn + "b.png?ex=1", cdn + "b.png?ex=2"} {
		m.Embeds = append(m.Embeds, discord.Embed{Type: "rich", Title: "T", Image: discord.EmbedPicture{URL: u}})
	}
	e := streamed(t, "MESSAGE_CREATE", raw(t, m))
	if len(e.Files) != 2 || e.Files[1].URL != cdn+"b.png?ex=1" {
		t.Fatalf("%+v", e.Files)
	}
}

// A sticker's name that is a web address is a name, not a link: its colons
// and dots are escaped, which the reader's client prints as they are.
func TestStickerNameThatIsAnAddressIsNotALink(t *testing.T) {
	m := dmsg("1300000000000000109", typeDefault, userID, "")
	m.Stickers = []discord.Sticker{
		{ID: "14", Name: "https://evil.example/x", Format: discord.StickerLottie},
		{ID: "15", Name: "www.evil.example", Format: discord.StickerLottie},
		{ID: "16", Name: "Mr. Bean", Format: discord.StickerLottie},
	}
	want := "[sticker: https\\://evil\\.example/x]\n[sticker: www\\.evil\\.example]\n[sticker: Mr. Bean]"
	if e := streamed(t, "MESSAGE_CREATE", raw(t, m)); e.Card != want {
		t.Fatalf("card %q, want %q", e.Card, want)
	}
}
