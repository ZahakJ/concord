package store

import (
	"testing"

	"github.com/ZahakJ/concord/internal/domain"
)

// A channel's view (docs/CHANNEL-PANELS.md §12.3) survives a restart, is
// written by the narrow per-channel update, and a channel without one reads
// back as a timeline.
func TestChannelViewRoundTrip(t *testing.T) {
	s, _ := openTestStore(t)
	g := domain.NewGuild("Wall", []byte("group-id"), []byte("owner-key"))
	g.Channels = append(g.Channels, domain.Channel{ID: "dash", GuildID: g.ID, Name: "status", View: domain.ViewDashboard})
	if err := s.SaveGuild(g); err != nil {
		t.Fatalf("SaveGuild: %v", err)
	}
	views := func() map[string]string {
		t.Helper()
		gs, err := s.Guilds()
		if err != nil || len(gs) != 1 {
			t.Fatalf("Guilds: %v, %d", err, len(gs))
		}
		out := map[string]string{}
		for _, c := range gs[0].Channels {
			out[c.ID] = c.View
		}
		return out
	}
	got := views()
	if got["dash"] != domain.ViewDashboard || got[g.Channels[0].ID] != "" {
		t.Fatalf("after SaveGuild: %v", got)
	}
	c := g.Channels[1]
	c.View = ""
	if err := s.UpdateChannelForumMeta(c); err != nil {
		t.Fatal(err)
	}
	if got := views(); got["dash"] != "" {
		t.Fatalf("UpdateChannelForumMeta kept the view: %v", got)
	}
	c.View = domain.ViewDashboard
	if err := s.UpdateChannelForumMeta(c); err != nil {
		t.Fatal(err)
	}
	if got := views(); got["dash"] != domain.ViewDashboard {
		t.Fatalf("UpdateChannelForumMeta did not set the view: %v", got)
	}
	// A move rewrites type, category, position and topic and nothing else.
	if err := s.UpdateChannelMeta("dash", "text", "", 3, "topic"); err != nil {
		t.Fatal(err)
	}
	if got := views(); got["dash"] != domain.ViewDashboard {
		t.Fatalf("a move cleared the view: %v", got)
	}
}
