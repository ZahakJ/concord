package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/chronimport"
)

// An imported forum post's card has its opening message, author and time
// from the archive on the device that holds it. Before, the board read live
// rows only, so the card had no opening message and showed "Syncing this
// post…" for good.
func TestImportedForumPostCardsAreNotPending(t *testing.T) {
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
	runImport(t, a, g.ID, dir)
	var help string
	a.mu.RLock()
	for _, c := range a.guilds[g.ID].Channels {
		if c.Name == "help" {
			help = c.ID
		}
	}
	a.mu.RUnlock()
	board, err := a.ForumBoard(g.ID, help)
	if err != nil {
		t.Fatal(err)
	}
	if len(board.Posts) != 1 {
		t.Fatalf("%d posts", len(board.Posts))
	}
	p := board.Posts[0]
	if p.Created == 0 || p.AuthorName == "" || !strings.Contains(p.Excerpt, "crashes") || p.LastActivity < p.Created {
		t.Fatalf("the imported post's card is pending or empty: %+v", p)
	}
}
