package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/chronimport"
)

// A clone import into a guild already in use: channels the guild has, matched
// by name, keep their topic, place and settings, and imported roles rank
// below the guild's own (review of 2b7d1f56, C1 and C2).
func TestCloneLeavesTheGuildsOwnChannelsAndRolesAlone(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	g, err := a.CreateGuild("Live")
	if err != nil {
		t.Fatal(err)
	}
	modID, err := a.UpsertRole(g.ID, "", "Moderators", "#112233", PermManageRoles, 5)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := a.CreateChannel(g.ID, "rules", "text", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetChannelMeta(g.ID, ch.ID, "text", "", 0, "OUR house rules"); err != nil {
		t.Fatal(err)
	}
	ch2, _ := a.CreateChannel(g.ID, "memes", "text", "")
	_ = a.SetChannelMeta(g.ID, ch2.ID, "text", "", 1, "keep it kind")

	// Somebody has written in #general: it is the guild's now, and the
	// export's #general must not move it or set its topic.
	var generalID string
	for _, x := range a.Guilds() {
		if x.ID == g.ID {
			for _, c := range x.Channels {
				if c.Name == "general" {
					generalID = c.ID
				}
			}
		}
	}
	if _, err := a.SendMessage(generalID, "hello, this guild is in use", "", ""); err != nil {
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
	deadline := time.Now().Add(90 * time.Second)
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
	modPos := 0
	for _, r := range a.Roles(g.ID) {
		if r.ID == modID {
			modPos = r.Position
		}
	}
	for _, r := range a.Roles(g.ID) {
		t.Logf("role %-12s pos %d perms %d", r.Name, r.Position, r.Perms)
		if r.ID != modID && r.Position > modPos {
			t.Errorf("imported role %q sits ABOVE the guild's own Moderators (pos %d > %d)", r.Name, r.Position, modPos)
		}
		if r.ID != modID && r.Perms != 0 {
			t.Errorf("imported role %q has permissions %d", r.Name, r.Perms)
		}
	}
	for _, x := range a.Guilds() {
		if x.ID != g.ID {
			continue
		}
		for _, c := range x.Channels {
			if c.ID == generalID && (c.Topic != "" || c.Category != "") {
				t.Errorf("the guild's used #general was given the export's place: topic %q category %q", c.Topic, c.Category)
			}
			if c.ID == ch.ID && c.Topic != "OUR house rules" {
				t.Errorf("existing #rules topic rewritten by the export: %q", c.Topic)
			}
			if c.ID == ch2.ID && c.Topic != "keep it kind" {
				t.Errorf("existing #memes topic rewritten by the export: %q (category %q, position %d)", c.Topic, c.Category, c.Position)
			}
		}
	}
}
