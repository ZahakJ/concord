package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	goimage "image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/chronimport"
)

// A picture over the guild cap is shrunk, not refused, and keeps its alpha.
func TestFitImageURIShrinksAndKeepsAlpha(t *testing.T) {
	img := goimage.NewNRGBA(goimage.Rect(0, 0, 2000, 1000))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+3] = uint8(i), uint8(i>>3)
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	a, err := chronimport.CheckImage(buf.Bytes(), chronimport.MaxArtSide)
	if err != nil {
		t.Fatal(err)
	}
	uri, err := fitImageURI(a, 800, maxGuildImageBytes)
	if err != nil {
		t.Fatal(err)
	}
	if !validImageDataURI(uri, maxGuildImageBytes) || !strings.HasPrefix(uri, "data:image/png;") {
		t.Fatalf("not a valid png data URI under the cap: %.40s (%d)", uri, len(uri))
	}
	raw, _ := base64.StdEncoding.DecodeString(uri[strings.Index(uri, ",")+1:])
	cfg, _ := png.DecodeConfig(bytes.NewReader(raw))
	if cfg.Width > 800 || cfg.Height > 800 || cfg.Width*1 != cfg.Height*2 {
		t.Fatalf("shrunk to %dx%d", cfg.Width, cfg.Height)
	}
}

// Archived roles resolve to names and the first colour, and unknown ids vanish.
func TestArchiveRolesResolveForDisplay(t *testing.T) {
	roles := map[string]Role{
		"r1": {ID: "r1", Name: "Admin", Color: "#e91e63"},
		"r2": {ID: "r2", Name: "Member"},
	}
	got, col := archiveRoles([]string{"gone", "r2", "r1"}, roles)
	if len(got) != 2 || got[0].Name != "Member" || col != "#e91e63" {
		t.Fatalf("%+v %q", got, col)
	}
}

// The clone fixture imported end to end into a real (networked) guild: the
// server is made as it was, roles show on archived authors and grant nothing,
// emoji resolve in reactions, stickers are pictures, pins reach the Pins tab.
func TestCloneImportMakesTheServer(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	g, err := a.CreateGuild("Benzene")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "export")
	_ = os.MkdirAll(dir, 0o755)
	if err := chronimport.BuildCloneTestExport(dir); err != nil {
		t.Fatal(err)
	}
	job, err := a.ImportChatExport(g.ID, dir, chronimport.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	var res *ChatImportResult
	deadline := time.Now().Add(90 * time.Second)
	for {
		st, _ := a.ChronicleImportStatus(job)
		if !st.Running && st.Phase != "" {
			if st.Error != "" {
				t.Fatalf("import failed: %s", st.Error)
			}
			res = st.Result
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("import did not finish")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if res == nil || res.Clone == nil {
		t.Fatalf("no clone report: %+v", res)
	}
	if res.AttachmentsMissing != 0 || res.AttachmentsStored != 2 {
		t.Fatalf("stored %d files, missing %d, sealed %d, placeholders %d; want the sticker and the picture", res.AttachmentsStored, res.AttachmentsMissing, res.AttachmentsSealed, res.Placeholders)
	}

	// Categories in the source's order, the empty one too.
	cats, _ := a.Categories(g.ID)
	var catNames []string
	catOf := map[string]string{}
	for _, c := range cats {
		catNames = append(catNames, c.Name)
		catOf[c.ID] = c.Name
	}
	if !strings.HasSuffix(strings.Join(catNames, ","), "Info,Chat,Empty") {
		t.Fatalf("categories %v", catNames)
	}

	a.mu.RLock()
	gg := a.guilds[g.ID].Clone()
	a.mu.RUnlock()
	byName := map[string]int{}
	for i, ch := range gg.Channels {
		byName[ch.Name] = i
	}
	ch := func(name string) (c struct {
		Type, Cat, Parent, Topic string
		Tags                     []string
	}) {
		i, ok := byName[name]
		if !ok {
			t.Fatalf("no channel %q", name)
		}
		x := gg.Channels[i]
		c.Type, c.Cat, c.Parent, c.Topic, c.Tags = x.ChannelType(), catOf[x.Category], x.Parent, x.Topic, x.Tags
		return c
	}
	if c := ch("news"); c.Type != "announcement" || c.Cat != "Info" {
		t.Fatalf("news %+v", c)
	}
	if c := ch("Lounge"); c.Type != "voice" || c.Cat != "Chat" {
		t.Fatalf("Lounge %+v", c)
	}
	if c := ch("memes"); c.Cat != "Chat" {
		t.Fatalf("an empty channel was not made: %+v", c)
	}
	if c := ch("rules"); c.Topic != "read me" {
		t.Fatalf("rules %+v", c)
	}
	help := gg.Channels[byName["help"]]
	if help.ChannelType() != "forum" || len(help.ForumTags) != 2 || help.ForumTags[0].Name != "Bug" {
		t.Fatalf("forum %+v", help)
	}
	if c := ch("Crash on start"); c.Type != "thread" || c.Parent != help.ID || len(c.Tags) != 1 || c.Tags[0] != help.ForumTags[0].ID {
		t.Fatalf("the forum post is not a tagged post of the forum: %+v", c)
	}
	general := gg.Channels[byName["general"]]
	if c := ch("side chat"); c.Type != "thread" || c.Parent != general.ID {
		t.Fatalf("the thread is not under its channel: %+v", c)
	}
	at := func(n string) int { return gg.Channels[byName[n]].Position }
	// A fresh guild's untouched #general takes the source's #general place.
	if at("rules") > at("news") || at("news") > at("memes") || at("memes") > at("general") || at("general") > at("help") || at("help") > at("Lounge") {
		var all []string
		for _, c := range gg.Channels {
			all = append(all, fmt.Sprintf("%s@%d", c.Name, c.Position))
		}
		t.Fatalf("channels are not in the source's order: %v", all)
	}
	if a.SlowModeSeconds(g.ID, gg.Channels[byName["rules"]].ID) != 10 {
		t.Fatal("slow mode not kept")
	}
	if c := ch("general"); c.Cat != "Chat" || c.Topic != "talk here" {
		t.Fatalf("a fresh guild's #general did not take the source's place: %+v", c)
	}

	// Guild art.
	if !strings.HasPrefix(gg.Icon, "data:image/") || !strings.HasPrefix(gg.Banner, "data:image/") || gg.Description != "A place for chemists." {
		t.Fatalf("guild art not set: icon %.20q banner %.20q desc %q", gg.Icon, gg.Banner, gg.Description)
	}

	// Roles: made, ordered, coloured, and powerless.
	roles := a.guildRolesSnapshot(g.ID)
	pos := map[string]int{}
	for _, r := range roles {
		pos[r.Name] = r.Position
		if r.Perms != 0 && (r.Name == "Admin" || r.Name == "Mod" || r.Name == "Member") {
			t.Fatalf("an imported role carries permissions: %+v", r)
		}
		if r.Name == "Admin" && r.Color != "#e91e63" {
			t.Fatalf("Admin colour %q", r.Color)
		}
	}
	if !(pos["Admin"] > pos["Mod"] && pos["Mod"] > pos["Member"]) {
		t.Fatalf("role order %v", pos)
	}

	// Emoji pack: the good one only.
	emojis, _ := a.store.CustomEmoji(g.ID)
	names := map[string]bool{}
	for _, e := range emojis {
		names[e.Name] = true
	}
	if !names["pog"] || names["fake"] || names["escape"] {
		t.Fatalf("emoji pack %v", names)
	}
	gifs, _ := a.GuildGifs(g.ID)
	if len(gifs) != 1 || gifs[0].Name != "Wave" {
		t.Fatalf("sticker pack %+v", gifs)
	}

	// The archive: author roles, the reaction emoji, the sticker picture, pins.
	var genArc string
	info, _ := a.ChronicleInfo(g.ID)
	for _, c := range info.Channels {
		if c.Mapped == general.ID {
			genArc = c.ID
		}
	}
	msgs, err := a.ChronicleMessages(g.ID, genArc, 0, 100, true)
	if err != nil || len(msgs) != 3 {
		t.Fatalf("general archive: %v %d", err, len(msgs))
	}
	first := msgs[0]
	if first.RoleColor != "#e91e63" || len(first.Roles) != 2 || first.Roles[0].Name != "Admin" {
		t.Fatalf("Ada's roles %+v %q", first.Roles, first.RoleColor)
	}
	if first.Reactions[":pog:"] != 3 {
		t.Fatalf("reaction %v does not name the pack emoji", first.Reactions)
	}
	if len(msgs[1].Attach) != 1 || !strings.Contains(msgs[1].Attach[0], "/png/160x160") || strings.Contains(msgs[1].Content, "[sticker") {
		t.Fatalf("sticker not a picture: %+v", msgs[1])
	}
	if !strings.Contains(msgs[2].Content, "[sticker: Dance]") {
		t.Fatalf("a Lottie sticker is not named: %q", msgs[2].Content)
	}
	pins, _ := a.ChroniclePins(g.ID, general.ID)
	if len(pins) != 1 || pins[0].ID != "1001" || pins[0].Avatar == "" || pins[0].RoleColor != "#e91e63" {
		t.Fatalf("pins %+v", pins)
	}
	// The second opening reads the pin index, not the pages: a mark left in
	// the index comes back.
	if len(a.pinIx.scanned) == 0 {
		t.Fatal("no pages were indexed for pins")
	}
	for id, p := range a.pinIx.pins {
		p[0].Content = "from the index"
		a.pinIx.pins[id] = p
	}
	if again, _ := a.ChroniclePins(g.ID, general.ID); len(again) != 1 || again[0].Content != "from the index" {
		t.Fatalf("the second opening reread the pages: %+v", again)
	}
	// Nobody became a member, and no member got a role.
	if got := a.MemberRoleIDs(g.ID, "u1"); len(got) != 0 {
		t.Fatalf("a source user was given roles here: %v", got)
	}
}
