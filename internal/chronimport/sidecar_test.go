package chronimport

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func cloneFixture(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "export")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := BuildCloneTestExport(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

// guild.json is not a channel: the scan must not count it as an unreadable one.
func TestSidecarIsNotAChannelFile(t *testing.T) {
	dir := cloneFixture(t)
	files, err := ExportFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if filepath.Base(f) == SidecarName {
			t.Fatal("guild.json listed as a channel export")
		}
	}
	st, err := ScanChatExport(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, fe := range st.FileErrors {
		t.Errorf("file error: %s: %s", fe.File, fe.Reason)
	}
}

// The scan lays channels out in Discord's sidebar order, adds the channels
// that have no file, puts threads after their parents, and dry-runs the clone.
func TestScanFollowsTheSidecarLayout(t *testing.T) {
	st, err := ScanChatExport(cloneFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range st.Channels {
		got = append(got, c.Name)
	}
	want := "welcome rules news memes general side chat help Crash on start Lounge" // voice after text-like, as Discord draws it
	if strings.Join(got, " ") != want {
		t.Fatalf("order\n got %q\nwant %q", strings.Join(got, " "), want)
	}
	by := map[string]ChannelStats{}
	for _, c := range st.Channels {
		by[c.ID] = c
	}
	if ChannelTypeOf(by["1100000000000000103"].Type) != "voice" || ChannelTypeOf(by["1100000000000000108"].Type) != "announcement" ||
		ChannelTypeOf(by["1100000000000000104"].Type) != "forum" || !IsThread(by["1100000000000000105"].Type) {
		t.Fatalf("types: %+v", by)
	}
	if by["1100000000000000102"].Category != "Chat" || by["1100000000000000102"].Messages != 0 {
		t.Fatalf("an empty channel was not added under its category: %+v", by["1100000000000000102"])
	}
	if by["1100000000000000106"].CategoryID != "1100000000000000101" {
		t.Fatalf("a thread's parent is %q", by["1100000000000000106"].CategoryID)
	}

	c := st.Clone
	if c == nil {
		t.Fatal("no clone summary")
	}
	if c.GuildName != "Benzene" || !c.Icon || !c.Banner || !c.Splash || !c.Description {
		t.Fatalf("guild: %+v", c)
	}
	if strings.Join(c.Categories, ",") != "Info,Chat,Empty" {
		t.Fatalf("categories %v", c.Categories)
	}
	var roles []string
	for _, r := range c.Roles {
		roles = append(roles, r.Name+r.Color)
	}
	if strings.Join(roles, ",") != "Admin#e91e63,Mod#2ecc71,Member" {
		t.Fatalf("roles %v (no @everyone, highest first, black is no colour)", roles)
	}
	if c.Emojis != 1 || c.EmojisMissing != 2 {
		// e2 is text named .png; e3 climbs out of the export.
		t.Fatalf("emojis %d missing %d", c.Emojis, c.EmojisMissing)
	}
	if c.Stickers != 1 || c.StickersUnsupported != 1 {
		t.Fatalf("stickers %d unsupported %d", c.Stickers, c.StickersUnsupported)
	}
	for _, p := range c.Channels {
		if p.ID == "1100000000000000107" && p.Slowmode != 10 {
			t.Fatalf("slowmode %+v", p)
		}
		if p.ID == "1100000000000000102" && !p.NSFW {
			t.Fatalf("nsfw %+v", p)
		}
		if p.ID == "1100000000000000105" && p.Parent != "help" {
			t.Fatalf("post parent %+v", p)
		}
	}
}

// One bad entry costs only itself; a wrong version, or a file over the cap,
// is refused.
func TestSidecarParsingIsBounded(t *testing.T) {
	sc, err := parseSidecar([]byte(`{"version":1,"roles":[{"id":"a","name":"A"},{"name":"no id"},42],
		"channels":[{"id":"c","type":"zero"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(sc.Roles) != 1 || sc.Dropped != 3 {
		t.Fatalf("roles %d dropped %d", len(sc.Roles), sc.Dropped)
	}
	if _, err := parseSidecar([]byte(`{"version":2}`)); err == nil {
		t.Fatal("version 2 read as version 1")
	}
	if _, err := parseSidecar([]byte(`not json`)); err == nil {
		t.Fatal("garbage parsed")
	}
	dir := t.TempDir()
	big := bytes.Repeat([]byte(" "), maxSidecarBytes+1)
	_ = os.WriteFile(filepath.Join(dir, SidecarName), big, 0o644)
	if _, err := LoadSidecar(dir); err == nil {
		t.Fatal("an over-cap sidecar was read")
	}
	// A sidecar that is a link is not followed.
	dir2 := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "real.json"), []byte(`{"version":1}`), 0o644)
	_ = os.Symlink(filepath.Join(dir, "real.json"), filepath.Join(dir2, SidecarName))
	if sc, _ := LoadSidecar(dir2); sc != nil {
		t.Fatal("a symlinked sidecar was followed")
	}
}

// Pictures are judged by their bytes and their declared size, never their
// name, and never fetched or read from outside the export.
func TestReadImageAssetRefusesWhatItShould(t *testing.T) {
	dir := cloneFixture(t)
	if _, err := ReadImageAsset(dir, "assets/emojis/e1.png", MaxEmojiBytes, MaxEmojiSide); err != nil {
		t.Fatalf("a good emoji: %v", err)
	}
	for _, rel := range []string{
		"assets/emojis/e2.png",      // text named .png
		"../outside.png",            // climbs out
		"/etc/passwd",               // absolute
		"https://cdn.example/x.png", // remote
		"assets/stickers/s2.json",   // lottie
		"assets/emojis/missing.png", // absent
	} {
		if _, err := ReadImageAsset(dir, rel, MaxEmojiBytes, MaxEmojiSide); err == nil {
			t.Errorf("%s was read", rel)
		}
	}
	// Over the byte cap.
	if _, err := ReadImageAsset(dir, "assets/guild/icon.png", 64, MaxArtSide); err == nil {
		t.Error("an over-cap picture was read")
	}
	// A symlink inside the export pointing at a good picture is still refused.
	_ = os.Symlink(filepath.Join(dir, "assets/emojis/e1.png"), filepath.Join(dir, "assets/emojis/link.png"))
	if _, err := ReadImageAsset(dir, "assets/emojis/link.png", MaxEmojiBytes, MaxEmojiSide); err == nil {
		t.Error("a symlinked picture was read")
	}
	// A decompression bomb: a tiny PNG header declaring 60000x60000.
	bomb := testPNG(1, 1, color.NRGBA{0, 0, 0, 255})
	binary.BigEndian.PutUint32(bomb[16:20], 60000)
	binary.BigEndian.PutUint32(bomb[20:24], 60000)
	if _, err := CheckImage(bomb, MaxArtSide); err == nil {
		t.Error("a 60000x60000 header was accepted")
	}
	// WebP sizes are read from the header.
	webp := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x00\x00\x00\x00"), 0xff, 0x7f, 0x00, 0xff, 0x7f, 0x00)
	webp = append(webp, make([]byte, 8)...)
	if _, err := CheckImage(webp, MaxArtSide); err == nil {
		t.Error("a 32768x32768 WebP was accepted")
	}
}

// An 8 MiB sidecar listing four million entries: past the cap they are stepped
// over unbuilt, so what decoding allocates is bounded by the caps.
// (Before streaming, this file allocated about 1.9 GiB.)
func TestSidecarDecodeAllocationIsBounded(t *testing.T) {
	var b bytes.Buffer
	b.WriteString(`{"version":1,"members":[`)
	for b.Len() < maxSidecarBytes-16 {
		b.WriteString("0,")
	}
	b.WriteString("0]}")
	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	sc, err := parseSidecar(b.Bytes())
	runtime.ReadMemStats(&m1)
	if err != nil {
		t.Fatal(err)
	}
	alloc := (m1.TotalAlloc - m0.TotalAlloc) >> 20
	t.Logf("dropped %d, allocated %d MiB", sc.Dropped, alloc)
	if len(sc.Members) != 0 || sc.Dropped < 4_000_000 {
		t.Fatalf("members %d dropped %d", len(sc.Members), sc.Dropped)
	}
	if alloc > 96 {
		t.Fatalf("decoding allocated %d MiB", alloc)
	}

	// Past a cap, entries are skipped unbuilt; nested lists are capped too.
	b.Reset()
	b.WriteString(`{"version":1,"roles":[`)
	for i := 0; i < maxSidecarRoles+50; i++ {
		fmt.Fprintf(&b, `{"id":"r%d","name":"R"},`, i)
	}
	b.WriteString(`{"id":"last"}],"members":[{"id":"u","roles":[`)
	for i := 0; i < 10000; i++ {
		b.WriteString(`"x",`)
	}
	b.WriteString(`"y"]}],"channels":[{"id":"c","appliedTags":["a","b","c","d","e","f","g","h","i","j","k","l","m","n","o","p","q","r","s","t","u","v"]}],"extra":{"deep":[1,2,{"x":3}]}}`)
	sc, err = parseSidecar(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if len(sc.Roles) != maxSidecarRoles || sc.Dropped != 51 {
		t.Fatalf("roles %d dropped %d", len(sc.Roles), sc.Dropped)
	}
	if len(sc.Members) != 1 || len(sc.Members[0].Roles) != maxSidecarRoles {
		t.Fatalf("a member's roles are not capped: %d", len(sc.Members[0].Roles))
	}
	if len(sc.Channels) != 1 || len(sc.Channels[0].AppliedTags) != maxSidecarTags {
		t.Fatalf("applied tags not capped: %+v", sc.Channels)
	}
	// Broken syntax fails the file.
	if _, err := parseSidecar([]byte(`{"version":1,"roles":[{"id":"a"`)); err == nil {
		t.Fatal("truncated JSON accepted")
	}
}

// A clone's estimate counts the roles stored on each message, and the text
// chat of a voice room that has one. Benzene's estimate said 12.4 MB of
// history for a real 30.2 MB, and left #salon's 1,455 messages "behind".
func TestCloneEstimateCountsRolesAndVoiceText(t *testing.T) {
	st, err := ScanChatExport(cloneFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	with := EstimateChatImport(st, DefaultPolicy())
	plain := *st
	plain.Sidecar = nil
	without := EstimateChatImport(&plain, DefaultPolicy())
	if with.ChunkBytes <= without.ChunkBytes {
		t.Fatalf("roles add nothing: %d with the sidecar, %d without", with.ChunkBytes, without.ChunkBytes)
	}
	if got := rolePlainBytesPerMessage(st.Sidecar); got != 7+35*3/2 {
		t.Fatalf("role bytes per message %d", got)
	}
	// Give the voice room messages, as an exporter that read its chat does.
	voiced := *st
	voiced.Channels = append([]ChannelStats(nil), st.Channels...)
	found := false
	for i := range voiced.Channels {
		if ChannelTypeOf(voiced.Channels[i].Type) == "voice" {
			voiced.Channels[i].Messages = 1455
			voiced.Channels[i].Months = []MonthStat{{Nano: 1646092800e9, FirstNano: 1646092800e9, LastNano: 1646092900e9, Messages: 1455, ContentBytes: 50000}}
			found = true
		}
	}
	if !found {
		t.Skip("the fixture has no voice room among its scanned channels")
	}
	e := EstimateChatImport(&voiced, DefaultPolicy())
	if e.Messages < with.Messages+1455 {
		t.Fatalf("voice text not estimated: %d, without it %d", e.Messages, with.Messages)
	}
}
