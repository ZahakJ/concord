package chronimport

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
)

// BuildCloneTestExport writes a small server export with a guild sidecar: the
// golden fixture for the clone half of an import. It has every kind of thing
// the sidecar carries (art, ordered categories, every channel type, a forum
// with tags and a tagged post, a thread, roles with colours, members, an emoji
// and a sticker pack) and the hostile entries an importer must refuse (an
// emoji path that climbs out of the export, a text file named .png, a Lottie
// sticker). Shared by the Go tests and scripts/make-export-fixture.go, so the
// end-to-end test drives the wizard against the same thing.
func BuildCloneTestExport(dir string) error {
	for _, d := range []string{"assets/attachments/1100000000000000101", "assets/guild", "assets/emojis", "assets/stickers", "assets/roles", "assets/avatars"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			return err
		}
	}
	pics := map[string][]byte{
		"assets/guild/icon.png":                                testPNG(600, 600, color.NRGBA{200, 40, 60, 255}),
		"assets/guild/banner.png":                              testPNG(960, 320, color.NRGBA{30, 90, 200, 255}),
		"assets/guild/splash.png":                              testPNG(64, 64, color.NRGBA{0, 0, 0, 255}),
		"assets/emojis/e1.png":                                 testPNG(64, 64, color.NRGBA{250, 200, 0, 255}),
		"assets/emojis/e2.png":                                 []byte("this is not a picture"),
		"assets/stickers/s1.png":                               testPNG(160, 160, color.NRGBA{80, 200, 120, 255}),
		"assets/stickers/s2.json":                              []byte(`{"v":"5.5.7"}`),
		"assets/roles/r_admin.png":                             testPNG(32, 32, color.NRGBA{255, 0, 0, 255}),
		"assets/avatars/u1.png":                                testPNG(128, 128, color.NRGBA{100, 100, 255, 255}),
		"assets/avatars/u2.png":                                testPNG(128, 128, color.NRGBA{255, 100, 100, 255}),
		"assets/attachments/1100000000000000101/a1_beaker.png": testPNG(320, 200, color.NRGBA{240, 120, 20, 255}),
	}
	for rel, b := range pics {
		if err := os.WriteFile(filepath.Join(dir, rel), b, 0o644); err != nil {
			return err
		}
	}
	// A picture beside the export, which an emoji entry tries to reach.
	_ = os.WriteFile(filepath.Join(filepath.Dir(filepath.Clean(dir)), "outside.png"), testPNG(8, 8, color.NRGBA{1, 2, 3, 255}), 0o644)

	type m = map[string]any
	sidecar := m{
		"version": 1,
		"guild": m{"id": "g1", "name": "Benzene", "description": "A place for chemists.",
			"icon": "assets/guild/icon.png", "banner": "assets/guild/banner.png", "splash": "assets/guild/splash.png"},
		"categories": []m{
			{"id": "k2", "name": "Chat", "position": 1},
			{"id": "k1", "name": "Info", "position": 0},
			{"id": "k3", "name": "Empty", "position": 2},
		},
		"channels": []m{
			{"id": "1100000000000000101", "name": "general", "type": 0, "parentId": "k2", "position": 1, "topic": "talk here"},
			{"id": "1100000000000000102", "name": "memes", "type": 0, "parentId": "k2", "position": 0, "nsfw": true},
			{"id": "1100000000000000103", "name": "Lounge", "type": 2, "parentId": "k2", "position": 0},
			{"id": "1100000000000000104", "name": "help", "type": 15, "parentId": "k2", "position": 3,
				"availableTags": []m{{"id": "t_bug", "name": "Bug", "emojiName": "🐛"}, {"id": "t_idea", "name": "Idea"}}},
			{"id": "1100000000000000105", "name": "Crash on start", "type": 11, "parentId": "1100000000000000104", "position": 0, "appliedTags": []string{"t_bug"}},
			{"id": "1100000000000000106", "name": "side chat", "type": 11, "parentId": "1100000000000000101", "position": 0},
			{"id": "1100000000000000107", "name": "rules", "type": 0, "parentId": "k1", "position": 0, "topic": "read me", "rateLimitPerUser": 10},
			{"id": "1100000000000000108", "name": "news", "type": 5, "parentId": "k1", "position": 1},
			{"id": "1100000000000000109", "name": "welcome", "type": 0, "position": 0},
		},
		"roles": []m{
			{"id": "g1", "name": "@everyone", "color": nil, "position": 0},
			{"id": "r_member", "name": "Member", "color": "#000000", "position": 1},
			{"id": "r_admin", "name": "Admin", "color": "#e91e63", "position": 3, "hoist": true, "icon": "assets/roles/r_admin.png"},
			{"id": "r_mod", "name": "Mod", "color": "#2ecc71", "position": 2},
		},
		"members": []m{
			{"id": "u1", "username": "ada", "globalName": "Ada", "roles": []string{"r_member", "r_admin"}},
			{"id": "u2", "username": "grace", "globalName": "Grace", "roles": []string{"r_mod"}},
		},
		"emojis": []m{
			{"id": "e1", "name": "Pog", "animated": false, "file": "assets/emojis/e1.png"},
			{"id": "e2", "name": "fake", "file": "assets/emojis/e2.png"},
			{"id": "e3", "name": "escape", "file": "../outside.png"},
		},
		"stickers": []m{
			{"id": "s1", "name": "Wave", "tags": "wave,hello", "format": "png", "file": "assets/stickers/s1.png"},
			{"id": "s2", "name": "Dance", "format": "lottie", "file": "assets/stickers/s2.json"},
		},
	}
	if err := writeJSON(filepath.Join(dir, SidecarName), sidecar); err != nil {
		return err
	}

	ada := m{"id": "u1", "name": "ada", "nickname": "Ada", "isBot": false, "avatarUrl": "assets/avatars/u1.png"}
	grace := m{"id": "u2", "name": "grace", "nickname": "Grace", "isBot": false, "avatarUrl": "assets/avatars/u2.png"}
	msg := func(id, at, content string, author m) m {
		return m{"id": id, "type": "Default", "timestamp": at, "timestampEdited": nil, "isPinned": false,
			"content": content, "author": author, "attachments": []any{}, "embeds": []any{},
			"stickers": []any{}, "reactions": []any{}, "mentions": []any{}}
	}
	channel := func(id, typ, catID, cat, name, topic string) m {
		return m{"id": id, "type": typ, "categoryId": catID, "category": cat, "name": name, "topic": topic}
	}
	pinned := msg("1001", "2022-03-01T10:00:00.000+00:00", "Welcome to the general channel", ada)
	pinned["isPinned"] = true
	pinned["reactions"] = []m{{"emoji": m{"id": "e1", "name": "Pog", "code": "Pog", "isAnimated": false,
		"imageUrl": "assets/emojis/e1.png"}, "count": 3}}
	sticker := msg("1002", "2022-03-01T10:05:00.000+00:00", "", grace)
	sticker["stickers"] = []m{{"id": "s1", "name": "Wave", "format": "png", "sourceUrl": "assets/stickers/s1.png"}}
	lottie := msg("1003", "2022-03-01T10:06:00.000+00:00", "", grace)
	lottie["stickers"] = []m{{"id": "s2", "name": "Dance", "format": "lottie", "sourceUrl": "assets/stickers/s2.json"}}
	lottie["attachments"] = []m{{"id": "a1", "url": "assets/attachments/1100000000000000101/a1_beaker.png", "fileName": "beaker.png", "fileSizeBytes": 1}}

	files := []struct {
		name string
		ch   m
		msgs []m
	}{
		{"Benzene - Chat - general [1100000000000000101].json", channel("1100000000000000101", "GuildTextChat", "k2", "Chat", "general", "talk here"),
			[]m{pinned, sticker, lottie}},
		{"Benzene - Info - rules [1100000000000000107].json", channel("1100000000000000107", "GuildTextChat", "k1", "Info", "rules", "read me"),
			[]m{msg("2001", "2022-01-01T09:00:00.000+00:00", "Be kind.", ada)}},
		{"Benzene - welcome [1100000000000000109].json", channel("1100000000000000109", "GuildTextChat", "", "", "welcome", ""),
			[]m{msg("3001", "2022-01-02T09:00:00.000+00:00", "hi all", grace)}},
		{"Benzene - Chat - help [1100000000000000104].json", channel("1100000000000000104", "GuildForum", "k2", "Chat", "help", ""), []m{}},
		{"Benzene - help - Crash on start [1100000000000000105].json", channel("1100000000000000105", "GuildPublicThread", "1100000000000000104", "help", "Crash on start", ""),
			[]m{msg("4001", "2022-04-01T12:00:00.000+00:00", "It crashes when I open it", grace)}},
		{"Benzene - general - side chat [1100000000000000106].json", channel("1100000000000000106", "GuildPublicThread", "1100000000000000101", "general", "side chat", ""),
			[]m{msg("5001", "2022-03-02T08:00:00.000+00:00", "a thread reply", ada)}},
	}
	for _, f := range files {
		doc := m{"guild": m{"id": "g1", "name": "Benzene", "iconUrl": ""}, "channel": f.ch, "messages": f.msgs}
		if err := writeJSON(filepath.Join(dir, f.name), doc); err != nil {
			return err
		}
	}
	return nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func testPNG(w, h int, c color.NRGBA) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	// a stripe, so a picture is not a flat colour a codec could fold to nothing
	for x := 0; x < w; x++ {
		img.SetNRGBA(x, h/2, color.NRGBA{255, 255, 255, 255})
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}
