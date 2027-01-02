package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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

// A member who did not make the import holds none of the archive's pages, and
// every imported post's card was blank on his device: the opening message is
// read from the post's first page, and nothing asked for it. The board now
// asks the members for first pages it lacks and says so while it waits; the
// card gets the opening message's first line once the page lands.
func TestImportedForumCardsFetchTheirFirstPage(t *testing.T) {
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

	// This device holds no page until a member serves it.
	var mu sync.Mutex
	served := map[string]bool{}
	asked := 0
	a.forumIx.mu.Lock()
	a.forumIx.archive = "" // forget what the import's device read
	a.forumIx.local = func(id string) ([]byte, bool, error) {
		mu.Lock()
		defer mu.Unlock()
		if !served[id] {
			return nil, false, nil
		}
		return a.store.ChronicleChunkStale(id)
	}
	a.forumIx.fetch = func(_, id string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		asked++
		served[id] = true
		return nil, nil
	}
	a.forumIx.mu.Unlock()

	board, err := a.ForumBoard(g.ID, help)
	if err != nil || len(board.Posts) != 1 {
		t.Fatalf("%v, %d posts", err, len(board.Posts))
	}
	if p := board.Posts[0]; p.Excerpt != "" || !p.ArchiveFetching || p.Replies < 0 {
		t.Fatalf("before the page lands the card should say it is fetching: %+v", p)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		board, _ = a.ForumBoard(g.ID, help)
		if p := board.Posts[0]; p.Excerpt != "" {
			if !strings.Contains(p.Excerpt, "crashes") || p.ArchiveFetching || strings.Contains(p.Excerpt, "\n") {
				t.Fatalf("the card after the page landed: %+v", p)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the card never got its first page")
		}
		time.Sleep(50 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if asked != 1 {
		t.Fatalf("the first page was asked for %d times", asked)
	}
}

func TestOpeningLineIsTheFirstLineWithWords(t *testing.T) {
	for in, want := range map[string]string{
		"hello\nsecond":                                 "hello",
		"\n\n  words here  \nmore":                      "words here",
		"> **Title**\n> body":                           "**Title**",
		"[attachment not exported: a.png, 3 KB]\nlater": "later",
		"[attachment not exported: a.png]":              "",
	} {
		if got := openingLine(in); got != want {
			t.Errorf("openingLine(%q) = %q, want %q", in, got, want)
		}
	}
}
