package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/chronimport"
)

// Locate the export (MIGRATION-DISCORD 2.11): the owner points at the export
// an archive was made from, and the author table is rebuilt from it without
// importing anything. Any other folder is refused and nothing is stored.
func TestChronLinkLocateExport(t *testing.T) {
	if testing.Short() {
		t.Skip("imports a fixture export")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	g, err := a.CreateGuild("Benzene")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := chronimport.BuildCloneTestExport(dir); err != nil {
		t.Fatal(err)
	}
	job, err := a.ImportChatExport(g.ID, dir, chronimport.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 90*time.Second, func() bool {
		st, err := a.ChronicleImportStatus(job)
		if err == nil && !st.Running && st.Error != "" {
			t.Fatalf("import: %s", st.Error)
		}
		return err == nil && !st.Running && st.Result != nil
	}, "the import never finished")
	m, _, ok := a.guildChronicle(g.ID)
	if !ok {
		t.Fatal("no archive")
	}

	// Not the export: a different one is refused, and nothing is kept.
	other := t.TempDir()
	if _, err := chronimport.BuildTestExport(other); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ChronicleLocateExport(g.ID, other); err == nil {
		t.Fatal("a different export was accepted")
	}
	// The import remembers its own export; a refused folder never replaces it.
	if got, _ := a.ChronicleLocatedExport(g.ID); got.Dir != dir {
		t.Fatalf("a refused folder was remembered: %q", got.Dir)
	}

	// The same export with one portrait changed is not the export either.
	changed := t.TempDir()
	if err := chronimport.BuildCloneTestExport(changed); err != nil {
		t.Fatal(err)
	}
	avatar := filepath.Join(changed, "assets", "avatars", "u2.png")
	if b, err := os.ReadFile(filepath.Join(changed, "assets", "guild", "icon.png")); err == nil {
		if err := os.WriteFile(avatar, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.ChronicleLocateExport(g.ID, changed); err == nil {
		t.Fatal("an export whose portrait differs was accepted")
	}

	byImport, _ := a.loadAuthorMap(g.ID)
	res, err := a.ChronicleLocateExport(g.ID, dir)
	if err != nil {
		t.Fatalf("the export the archive was made from: %v", err)
	}
	// The map the import saved is the map locating its export builds: the
	// carry of links reads it (chronlink_carry.go).
	byLocate, _ := a.loadAuthorMap(g.ID)
	if byImport == nil || byLocate == nil || len(byImport.Authors) != len(byLocate.Authors) || byImport.DiscordServer != byLocate.DiscordServer {
		t.Fatalf("the import's author map %+v differs from the located one %+v", byImport, byLocate)
	}
	for i := range byLocate.Authors {
		x, y := byImport.Authors[i], byLocate.Authors[i]
		if x.Index != y.Index || x.Key != y.Key || x.Name != y.Name {
			t.Fatalf("author %d: import %+v, located %+v", i, x, y)
		}
	}
	if res.Authors != len(m.Authors) || res.DiscordServer != "" && res.DiscordServer != "g1" {
		t.Fatalf("locate: %+v (archive has %d authors)", res, len(m.Authors))
	}
	amap, err := a.loadAuthorMap(g.ID)
	if err != nil || amap == nil {
		t.Fatalf("no map kept: %v", err)
	}
	for i, e := range amap.Authors {
		if e.Index != i || m.Authors[i].Name == "" {
			t.Fatalf("map entry %d: %+v", i, e)
		}
	}
	ada := -1
	for i, au := range m.Authors {
		if au.Name == "Ada" {
			ada = i
		}
	}
	if ada < 0 || amap.Authors[ada].Key != "id:u1" || amap.Authors[ada].Messages == 0 {
		t.Fatalf("Ada's map entry: %+v", amap.Authors)
	}
}
