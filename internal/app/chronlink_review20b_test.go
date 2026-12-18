package app

import (
	"context"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/chronimport"
)

// Review 16: Locate for an archive made from one channel file.
func TestReview16LocateASingleFileExport(t *testing.T) {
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
	files, err := chronimport.ExportFiles(dir)
	if err != nil || len(files) == 0 {
		t.Fatal(err)
	}
	one := files[0]
	job, err := a.ImportChatExport(g.ID, one, chronimport.DefaultPolicy())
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
	res, err := a.ChronicleLocateExport(g.ID, one)
	if err != nil {
		t.Fatalf("locate the single file: %v", err)
	}
	if res.Authors != len(m.Authors) || res.Authors == 0 {
		t.Fatalf("locate: %+v, archive has %d authors", res, len(m.Authors))
	}
	// The folder the file sits in is a different export (more channels, and
	// portraits the single file could not reach).
	_, err = a.ChronicleLocateExport(g.ID, dir)
	t.Logf("single file located: %d authors, %d with ids; the folder around it: %v", res.Authors, res.WithIDs, err)
}
