package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/domain"
)

// A cloned channel keeps a topic of Discord's full length, and lands in its
// category when that category's name has a run of spaces (Benzene's
// "€Ⓝт𝐞𝓇𝓉𝔞𝓲𝕟Μ𝐞nţ  ☢☜"). Topics were cut to 100 characters.
func TestCloneKeepsLongTopicsAndSpacedCategories(t *testing.T) {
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
	topic := strings.TrimSpace(strings.Repeat("Differential diagnoses include chronic insomnia. ", 21)[:1008])
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s := strings.ReplaceAll(string(b), `"Info"`, `"Info  Desk"`)
		s = strings.ReplaceAll(s, `"read me"`, `"`+topic+`"`)
		if err := os.WriteFile(f, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runImport(t, a, g.ID, dir)
	cats, _ := a.Categories(g.ID)
	catOf := map[string]string{}
	for _, c := range cats {
		catOf[c.ID] = c.Name
	}
	a.mu.RLock()
	gg := a.guilds[g.ID].Clone()
	a.mu.RUnlock()
	found := 0
	for _, c := range gg.Channels {
		switch c.Name {
		case "rules":
			found++
			if c.Topic != topic {
				t.Fatalf("rules topic is %d characters, want %d", len([]rune(c.Topic)), len([]rune(topic)))
			}
			fallthrough
		case "news":
			found++
			if catOf[c.Category] != "Info Desk" {
				t.Fatalf("%s is in category %q, want the spaced category", c.Name, catOf[c.Category])
			}
		}
	}
	if found != 3 {
		t.Fatalf("rules and news not both found (%d)", found)
	}
	n := 0
	for _, name := range catOf {
		if strings.HasPrefix(name, "Info") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d categories named Info…; the spaced name made a second one", n)
	}
}

func runImport(t *testing.T, a *Service, guildID, dir string) {
	t.Helper()
	pol := chronimport.DefaultPolicy()
	pol.ReplaceArchive = true
	job, err := a.ImportChatExport(guildID, dir, pol)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(90 * time.Second)
	for {
		st, _ := a.ChronicleImportStatus(job)
		if !st.Running && st.Phase != "" {
			if st.Error != "" {
				t.Fatal(st.Error)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("import did not finish")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Importing the same server again into the guild an earlier import made
// duplicates nothing (channels, threads and forum posts, categories, roles,
// emoji, stickers), and gives back a topic the earlier import cut to 100
// characters, while a topic the owner wrote stays as it is.
func TestReimportDuplicatesNothingAndRepairsCutTopics(t *testing.T) {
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
	long := strings.TrimSpace(strings.Repeat("A topic of some length, as Discord allows. ", 25)[:900])
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	for _, f := range files {
		b, _ := os.ReadFile(f)
		s := strings.ReplaceAll(string(b), `"read me"`, `"`+long+`"`)
		s = strings.ReplaceAll(s, `"talk here"`, `"`+long+`"`)
		_ = os.WriteFile(f, []byte(s), 0o644)
	}
	runImport(t, a, g.ID, dir)

	type counts struct{ channels, cats, roles, emoji, gifs int }
	count := func() counts {
		a.mu.RLock()
		gg := a.guilds[g.ID].Clone()
		a.mu.RUnlock()
		cats, _ := a.Categories(g.ID)
		gifs, _ := a.GuildGifs(g.ID)
		emoji, _ := a.store.CustomEmoji(g.ID)
		return counts{len(gg.Channels), len(cats), len(a.guildRolesSnapshot(g.ID)), len(emoji), len(gifs)}
	}
	chanByName := func(name string) domain.Channel {
		a.mu.RLock()
		defer a.mu.RUnlock()
		for _, c := range a.guilds[g.ID].Channels {
			if c.Name == name {
				return c
			}
		}
		t.Fatalf("no channel %q", name)
		return domain.Channel{}
	}
	before := count()
	// What an import before the fix left: rules with its topic cut to 100,
	// and general with a topic its owner has since written.
	rules, general := chanByName("rules"), chanByName("general")
	cut := chronimport.SanitizeName(long)
	if err := a.SetChannelMeta(g.ID, rules.ID, rules.ChannelType(), rules.Category, rules.Position, cut); err != nil {
		t.Fatal(err)
	}
	if err := a.SetChannelMeta(g.ID, general.ID, general.ChannelType(), general.Category, general.Position, "our own words"); err != nil {
		t.Fatal(err)
	}

	runImport(t, a, g.ID, dir)
	if after := count(); after != before {
		t.Fatalf("a second import changed the guild: before %+v, after %+v", before, after)
	}
	if got := chanByName("rules"); got.Topic != long || got.Category != rules.Category || got.Position != rules.Position {
		t.Fatalf("rules after re-import: topic %d characters, category %q (was %q), position %d (was %d)",
			len([]rune(got.Topic)), got.Category, rules.Category, got.Position, rules.Position)
	}
	if got := chanByName("general"); got.Topic != "our own words" {
		t.Fatalf("the owner's topic was replaced: %q", got.Topic)
	}
}

// Importing the same export again keeps every file the first import stored:
// nothing is sealed or stored a second time, and the replaced archive's pages
// return to the cache. Before, every file was stored again under a new key
// and the first copy stayed pinned.
func TestReimportReusesStoredFiles(t *testing.T) {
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
	blobs := func() int {
		n, _ := a.store.AttachmentCount()
		return n
	}
	first := importResult(t, a, g.ID, dir)
	_, oldID, _ := a.guildChronicle(g.ID)
	oldM, _, _ := a.guildChronicle(g.ID)
	// A link's full-size picture and a mirrored Discord file not yet in a
	// stored message are import pins of the guild that no archive names
	// (ownerLinkPicture and mirrorfiles.go seal them so). A re-import must
	// leave them alone.
	var others []string
	for _, b := range []string{"a link's picture", "a mirrored Discord file"} {
		id, _, err := a.sealImportedBlob(g.ID, []byte(b))
		if err != nil {
			t.Fatal(err)
		}
		others = append(others, id)
	}
	before := blobs()
	// A manifest's time is in seconds, and the guild's archive is the newest;
	// a real re-import is minutes after the first.
	time.Sleep(time.Until(time.Unix(time.Now().Unix()+1, 0)))
	second := importResult(t, a, g.ID, dir)
	if second.AttachmentsMissing != 0 || second.AttachmentsStored != first.AttachmentsStored {
		t.Fatalf("second import stored %d (missing %d), first %d", second.AttachmentsStored, second.AttachmentsMissing, first.AttachmentsStored)
	}
	// The picture is reused; the sticker picture is sealed once per import
	// and the first one's copy is let go, so the count holds.
	if second.AttachmentsReused < 1 {
		t.Fatalf("nothing reused: %+v", second)
	}
	if after := blobs(); after != before {
		t.Fatalf("the device held %d blobs before the second import and %d after", before, after)
	}
	if n, err := a.store.BlobsStored(others); err != nil || n != len(others) {
		t.Fatalf("the re-import deleted files no archive named: %d of %d left (%v)", n, len(others), err)
	}
	_, newID, _ := a.guildChronicle(g.ID)
	if newID == oldID {
		t.Fatal("the archive was not replaced")
	}
	var ids []string
	for _, r := range oldM.Chunks {
		ids = append(ids, r.ID)
	}
	_, _, pinned, err := a.store.ChronicleChunkPresence(ids)
	if err != nil {
		t.Fatal(err)
	}
	newM, _, _ := a.guildChronicle(g.ID)
	still := 0
	for _, r := range newM.Chunks {
		for _, o := range ids {
			if o == r.ID {
				still++
			}
		}
	}
	if pinned > still {
		t.Fatalf("%d of the replaced archive's pages are still pinned (%d are shared with the new one)", pinned, still)
	}
}

func importResult(t *testing.T, a *Service, guildID, dir string) ChatImportResult {
	t.Helper()
	pol := chronimport.DefaultPolicy()
	pol.ReplaceArchive = true
	job, err := a.ImportChatExport(guildID, dir, pol)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(90 * time.Second)
	for {
		st, _ := a.ChronicleImportStatus(job)
		if !st.Running && st.Phase != "" {
			if st.Error != "" || st.Result == nil {
				t.Fatalf("import: %q", st.Error)
			}
			return *st.Result
		}
		if time.Now().After(deadline) {
			t.Fatal("import did not finish")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
