package app

import (
	"bytes"
	"context"
	"encoding/json"
	goimage "image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/chronimport"
)

// Gaps found importing a real Discord server (685k messages, exported to
// DiscordChatExporter's JSON layout). Each test names what the archive lost.

// writeDCE writes one channel file in DiscordChatExporter's layout.
func writeDCE(t *testing.T, dir, file string, channel map[string]any, msgs []map[string]any) {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"guild":    map[string]any{"id": "g", "name": "Benzene", "iconUrl": ""},
		"channel":  channel,
		"messages": msgs,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, file), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func dceAuthor(id, name string, bot bool) map[string]any {
	return map[string]any{"id": id, "name": name, "nickname": name, "isBot": bot, "avatarUrl": ""}
}

func dceMsg(id, typ string, at time.Time, content string, author map[string]any) map[string]any {
	return map[string]any{
		"id": id, "type": typ, "timestamp": at.Format("2006-01-02T15:04:05.000+00:00"),
		"timestampEdited": nil, "isPinned": false, "content": content, "author": author,
		"attachments": []any{}, "embeds": []any{}, "stickers": []any{}, "reactions": []any{}, "mentions": []any{},
	}
}

// A bot's answer to a slash command is type 20, which DiscordChatExporter
// writes as "20"; it was skipped as a join/pin notice. An embed-only message
// (most bot output) and a sticker-only reply imported as empty and were
// dropped: 22k messages of the server. Pins, edits and the bot tag were not
// carried at all, and a unicode reaction read as its shortcode.
func TestImportKeepsWhatDiscordShowed(t *testing.T) {
	s := importTestService(t)
	dir := t.TempDir()
	at := time.Date(2023, 6, 20, 0, 8, 0, 0, time.UTC)
	ada := dceAuthor("u1", "Ada", false)
	bot := dceAuthor("b1", "GAwesomeBot", true)

	question := dceMsg("1", "Default", at, "/8ball will it rain", ada)
	question["isPinned"] = true
	question["timestampEdited"] = at.Add(time.Minute).Format("2006-01-02T15:04:05.000+00:00")
	question["reactions"] = []any{map[string]any{
		"emoji": map[string]any{"id": "", "name": "🙂", "code": "slight_smile", "isAnimated": false, "imageUrl": ""},
		"count": 3,
	}}
	answer := dceMsg("2", "20", at.Add(time.Second), "", bot)
	answer["embeds"] = []any{map[string]any{
		"title": "Magic 8-ball", "description": "Yes, definitely", "url": nil,
		"fields": []any{map[string]any{"name": "Asked by", "value": "Ada", "isInline": false}},
		"footer": map[string]any{"text": "GAwesomeBot"},
	}}
	sticker := dceMsg("3", "Reply", at.Add(2*time.Second), "", ada)
	sticker["stickers"] = []any{map[string]any{"id": "", "name": "Scream", "format": "", "sourceUrl": ""}}
	sticker["reference"] = map[string]any{"messageId": "2"}
	link := dceMsg("4", "Default", at.Add(3*time.Second), "look https://example.invalid/a", ada)
	link["embeds"] = []any{map[string]any{"title": "Example page", "url": "https://example.invalid/a", "description": "a preview"}}
	pinNotice := dceMsg("5", "ChannelPinnedMessage", at.Add(4*time.Second), "", ada)

	writeDCE(t, dir, "chan.json", map[string]any{"id": "c1", "type": "GuildTextChat", "name": "salon"},
		[]map[string]any{question, answer, sticker, link, pinNotice})

	_, acc := runImportOffline(t, s, dir, chronimport.DefaultPolicy())
	got := map[string]chronicleMessage{}
	for _, m := range acc.byChannel["c1"] {
		got[m.ID] = m
	}
	if len(got) != 4 {
		t.Fatalf("imported %d messages, want 4 (everything but the pin notice): %+v", len(got), got)
	}
	q := got["1"]
	if !q.Pinned || q.Edited == 0 {
		t.Fatalf("the pinned, edited question came out as pinned=%v edited=%d", q.Pinned, q.Edited)
	}
	if q.Reactions["🙂"] != 3 {
		t.Fatalf("the 🙂 reaction came out as %v", q.Reactions)
	}
	a := got["2"]
	if !a.Bot {
		t.Fatal("the bot's answer lost its bot tag")
	}
	for _, want := range []string{"Magic 8-ball", "Yes, definitely", "Asked by", "GAwesomeBot"} {
		if !strings.Contains(a.Content, want) {
			t.Fatalf("the bot's embed answer reads %q, missing %q", a.Content, want)
		}
	}
	if st := got["3"]; !strings.Contains(st.Content, "[sticker: Scream]") || st.ReplyTo != "2" {
		t.Fatalf("the sticker reply came out as %+v", st)
	}
	// A preview of a link the body holds adds nothing the reader needs and
	// would double every link in the archive.
	if l := got["4"]; strings.Contains(l.Content, "Example page") {
		t.Fatalf("a link preview was written out: %q", l.Content)
	}
}

// A reply carried its target's id and the row showed nothing of it: the archive
// read as a stream of answers to nobody.
func TestArchivedReplyQuotesWhatItAnswers(t *testing.T) {
	owner := mustID(t)
	s := chronicleTestService(t, owner, owner)
	base := int64(1_600_000_000_000_000_000)
	msgs := []chronicleMessage{
		{ID: "q", Author: 0, Nano: base, Content: "does anyone have the orgo notes from tuesday"},
		{ID: "a", Author: 1, Nano: base + 1e9, Content: "yes, pinned them", ReplyTo: "q"},
		{ID: "z", Author: 1, Nano: base + 2e9, Content: "and this answers something long gone", ReplyTo: "gone"},
		{ID: "p", Author: 0, Nano: base + 3e9, Content: "[attachment not exported: image0.jpg, 54 KB]"},
		{ID: "r", Author: 1, Nano: base + 4e9, Content: "cute", ReplyTo: "p"},
	}
	raw, chunks, err := s.buildChronicle("g1", "test", "", []chronicleChannel{{ID: "c", Name: "orgo"}},
		[]chronicleAuthor{{Name: "Ada"}, {Name: "Grace"}}, map[string][]chronicleMessage{"c": msgs}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.SaveChronicleManifest(chronicleIDOf(raw), "g1", raw); err != nil {
		t.Fatal(err)
	}
	for id, ct := range chunks {
		if err := s.store.SaveChronicleChunk(id, ct, true); err != nil {
			t.Fatal(err)
		}
	}
	views, err := s.ChronicleMessages("g1", "c", 0, 100, true)
	if err != nil || len(views) != 5 {
		t.Fatalf("ChronicleMessages: %d rows, %v", len(views), err)
	}
	if v := views[1]; v.ReplyAuthor != "Ada" || !strings.HasPrefix(v.ReplyText, "does anyone have") {
		t.Fatalf("the reply quotes %q: %q", v.ReplyAuthor, v.ReplyText)
	}
	if v := views[2]; v.ReplyTo != "gone" || v.ReplyAuthor != "" || v.ReplyText != "" {
		t.Fatalf("a reply to a message the archive lacks invented a quote: %+v", v)
	}
	// A reply to a picture the archive does not hold names the file rather
	// than quoting the bracketed placeholder line.
	if v := views[4]; v.ReplyText != "📎 image0.jpg" {
		t.Fatalf("a reply to a missing picture quotes %q", v.ReplyText)
	}
}

// An export made with its media brings every face as the picture Discord
// served, a few hundred pixels and tens of kilobytes. Every one was over the
// 8 KiB inline cap and dropped, so a full export arrived faceless.
func TestImportedPortraitIsShrunkNotDropped(t *testing.T) {
	s := importTestService(t)
	dir := t.TempDir()
	img := goimage.NewRGBA(goimage.Rect(0, 0, 256, 256))
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			img.Set(x, y, color.RGBA{uint8(x * y), uint8(x ^ y), uint8(x + 3*y), 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if buf.Len() <= maxChronicleAvatarBytes {
		t.Fatalf("the test portrait is only %d bytes; it has to be over the cap", buf.Len())
	}
	if err := os.MkdirAll(filepath.Join(dir, "media"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "media", "ada.png"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	ada := dceAuthor("u1", "Ada", false)
	ada["avatarUrl"] = "media/ada.png"
	writeDCE(t, dir, "chan.json", map[string]any{"id": "c1", "name": "salon"},
		[]map[string]any{dceMsg("1", "Default", time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC), "hi", ada)})

	_, acc := runImportOffline(t, s, dir, chronimport.DefaultPolicy())
	if len(acc.authors) != 1 || acc.authors[0].Avatar == "" {
		t.Fatalf("the portrait was dropped: %+v", acc.authors)
	}
	if av := acc.authors[0].Avatar; !validImageDataURI(av, maxChronicleAvatarBytes) || len(av) > 4<<10 {
		t.Fatalf("the shrunk portrait is %d bytes or fails the manifest gate", len(av))
	}
}

// Search stopped after the newest 200k messages, so two thirds of a 685k
// message server answered nothing at all.
func TestChronicleSearchReachesTheOldestOfALargeArchive(t *testing.T) {
	owner := mustID(t)
	s := chronicleTestService(t, owner, owner)
	const n = 260_000
	base := int64(1_400_000_000_000_000_000)
	msgs := make([]chronicleMessage, n)
	for i := range msgs {
		msgs[i] = chronicleMessage{Author: i % 2, Nano: base + int64(i)*1e9, Content: "lol"}
	}
	msgs[0].Content = "the very first shawarma of the server"
	raw, chunks, err := s.buildChronicle("g1", "test", "", []chronicleChannel{{ID: "c", Name: "tell_us"}},
		[]chronicleAuthor{{Name: "Ada"}, {Name: "Grace"}}, map[string][]chronicleMessage{"c": msgs}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.SaveChronicleManifest(chronicleIDOf(raw), "g1", raw); err != nil {
		t.Fatal(err)
	}
	for id, ct := range chunks {
		if err := s.store.SaveChronicleChunk(id, ct, true); err != nil {
			t.Fatal(err)
		}
	}
	res, err := s.SearchChronicle("g1", "first shawarma", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hits) != 1 || res.Truncated || res.Searched != n {
		t.Fatalf("searching %d messages for the oldest one: %d hits, searched %d, truncated %v",
			n, len(res.Hits), res.Searched, res.Truncated)
	}
	// A search whose hits fill up early still reports the whole archive as
	// searched: the rest is on this device and is counted from the index.
	many, err := s.SearchChronicle("g1", "lol", 50)
	if err != nil || len(many.Hits) != 50 || many.Searched != n || many.Truncated {
		t.Fatalf("a common word: %d hits, searched %d of %d, truncated %v (err %v)",
			len(many.Hits), many.Searched, n, many.Truncated, err)
	}
}

// Threads and topics need a live guild: channels are created and announced.
// DiscordChatExporter writes a thread's PARENT CHANNEL into its category
// fields, and the importer made a category called "tell_us" per parent. And a
// channel's topic reached the archive's index but never the channel.
func TestChatImportPlacesThreadsAndTopics(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	g, err := a.CreateGuild("benzene")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	at := time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)
	ada := dceAuthor("u1", "Ada", false)
	writeDCE(t, dir, "Benzene - Study - tell_us [c1].json",
		map[string]any{"id": "c1", "type": "GuildTextChat", "categoryId": "k1", "category": "Study", "name": "tell_us", "topic": "what happened today"},
		[]map[string]any{dceMsg("1", "Default", at, "hello", ada)})
	writeDCE(t, dir, "Benzene - tell_us - Laptops [t1].json",
		map[string]any{"id": "t1", "type": "GuildPublicThread", "categoryId": "c1", "category": "tell_us", "name": "Laptops"},
		[]map[string]any{dceMsg("2", "Default", at.Add(time.Hour), "which one", ada)})

	job, err := a.ImportChatExport(g.ID, dir, chronimport.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		st, _ := a.ChronicleImportStatus(job)
		if !st.Running && st.Phase != "" {
			if st.Error != "" {
				t.Fatalf("import failed: %s", st.Error)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("import did not finish")
		}
		time.Sleep(100 * time.Millisecond)
	}

	cats, _ := a.Categories(g.ID)
	catName := map[string]string{}
	for _, c := range cats {
		catName[c.ID] = c.Name
		if strings.EqualFold(c.Name, "tell_us") {
			t.Fatal("the thread's parent channel was made into a category")
		}
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	byName := map[string]string{}
	topic := map[string]string{}
	for _, ch := range a.guilds[g.ID].Channels {
		byName[ch.Name] = catName[ch.Category]
		topic[ch.Name] = ch.Topic
	}
	if byName["tell_us"] != "Study" || byName["Laptops"] != "Study" {
		t.Fatalf("tell_us is in %q and its thread in %q; both belong in Study", byName["tell_us"], byName["Laptops"])
	}
	if topic["tell_us"] != "what happened today" {
		t.Fatalf("the channel's topic is %q", topic["tell_us"])
	}
	if !strings.Contains(topic["Laptops"], "tell_us") {
		t.Fatalf("the thread's channel does not say where it came from: %q", topic["Laptops"])
	}
}

// A bot's card came into the archive with Discord's raw references in it
// ("<@702980023145201724>", "<#826480266070982666>") and with marks the live
// mirror's cards do not leave: a fence that ended the quote, a title's own
// asterisks, a bare picture address. It now reads as the mirror's card does,
// and what a page or a bot wrote still links nowhere but the web.
func TestImportedCardsReadLikeMirroredOnes(t *testing.T) {
	s := importTestService(t)
	dir := t.TempDir()
	at := time.Date(2024, 2, 1, 12, 0, 0, 0, time.UTC)
	ada := dceAuthor("702980023145201724", "Ada", false)
	bot := dceAuthor("b1", "Dank", true)

	hello := dceMsg("1", "Default", at, "hello", ada)
	card := dceMsg("2", "Default", at.Add(time.Second), "", bot)
	card["mentions"] = []any{dceAuthor("555", "Grace", false), "odd"}
	card["embeds"] = []any{map[string]any{
		"title": "Rich *list*", "url": "javascript:alert(1)",
		"description": "<@702980023145201724> paid <@555> in <#826480266070982666>\n```\ncode\n```\nafter <@999> <@&42> <#1>",
		"fields": []any{
			map[string]any{"name": "Balance", "value": "<:coin:123456789> 5"},
			map[string]any{"name": "Seen", "value": "<t:1700000000:R>"},
		},
		"thumbnail": map[string]any{"url": "https://cdn.example/t.png"},
		"footer":    map[string]any{"text": "page 1"},
	}, map[string]any{"description": strings.Repeat("long words ", 2000)}}

	writeDCE(t, dir, "chan.json", map[string]any{"id": "826480266070982666", "type": "GuildTextChat", "name": "tell_us"},
		[]map[string]any{hello, card})

	_, acc := runImportOffline(t, s, dir, chronimport.DefaultPolicy())
	var got string
	for _, m := range acc.byChannel["826480266070982666"] {
		if m.ID == "2" {
			got = m.Content
		}
	}
	for _, want := range []string{"> **Rich \\*list\\***", "@Ada paid @Grace in #tell_us", "> `code`", "after @someone @role #channel",
		"**Balance**: :coin: 5", "**Seen**: 2023-11-14", "> [Picture](https://cdn.example/t.png)", "> — page 1"} {
		if !strings.Contains(got, want) {
			t.Errorf("the card reads\n%s\nmissing %q", got, want)
		}
	}
	for _, bad := range []string{"<@", "<#", "702980023145201724", "826480266070982666", "javascript:", "```"} {
		if strings.Contains(got, bad) {
			t.Errorf("the card still holds %q:\n%s", bad, got)
		}
	}
	for _, l := range strings.Split(got, "\n") {
		if !strings.HasPrefix(l, "> ") {
			t.Errorf("line %q stands outside the card's quote", l)
		}
	}
	if n := len([]rune(got)); n > chronimport.MaxCardText+20 {
		t.Errorf("the cards of one message came to %d characters", n)
	}
}

// A poll or a forward comes out of an export as a message with no words. It
// was dropped as empty, so the archive lost that anyone posted it. Where the
// export marks what it was, the row says so; where it marks nothing (the
// export this was found in marks neither), the row says the export kept
// nothing of it, and does not guess.
func TestImportSaysWhatTheExportLeftOut(t *testing.T) {
	s := importTestService(t)
	dir := t.TempDir()
	at := time.Date(2025, 12, 5, 1, 0, 0, 0, time.UTC)
	ada := dceAuthor("u1", "Ada", false)

	poll := dceMsg("1", "Default", at, "", ada)
	poll["poll"] = map[string]any{"question": map[string]any{"text": "lunch?"}}
	pollEnd := dceMsg("2", "46", at.Add(time.Second), "", ada)
	fwd := dceMsg("3", "Default", at.Add(2*time.Second), "", ada)
	fwd["reference"] = map[string]any{"messageId": "99", "channelId": "c9", "type": "Forward"}
	fwdNum := dceMsg("4", "Default", at.Add(3*time.Second), "", ada)
	fwdNum["reference"] = map[string]any{"messageId": "98", "type": 1}
	bare := dceMsg("5", "Default", at.Add(4*time.Second), "", ada)
	reply := dceMsg("6", "Reply", at.Add(5*time.Second), "words", ada)
	reply["reference"] = map[string]any{"messageId": "1"}

	writeDCE(t, dir, "chan.json", map[string]any{"id": "c1", "type": "GuildTextChat", "name": "salon"},
		[]map[string]any{poll, pollEnd, fwd, fwdNum, bare, reply})

	_, acc := runImportOffline(t, s, dir, chronimport.DefaultPolicy())
	got := map[string]string{}
	for _, m := range acc.byChannel["c1"] {
		got[m.ID] = m.Content
	}
	want := map[string]string{
		"1": "poll (not in the export)",
		"2": "poll (not in the export)",
		"3": "forwarded message (not in the export)",
		"4": "forwarded message (not in the export)",
		"5": "message not in the export",
		"6": "words",
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("message %s reads %q, want %q", id, got[id], w)
		}
	}
}
