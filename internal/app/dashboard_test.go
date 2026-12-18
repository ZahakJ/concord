package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/panel"
)

// The field round-trips on the wire, and a build that predates it decodes
// the same record as the text channel it is, without the field.
func TestChannelViewWire(t *testing.T) {
	c := domain.Channel{ID: "c1", GuildID: "g1", Name: "status", View: domain.ViewDashboard}
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"view":"dashboard"`) {
		t.Fatalf("view not on the wire: %s", raw)
	}
	var back domain.Channel
	if err := json.Unmarshal(raw, &back); err != nil || back.View != domain.ViewDashboard {
		t.Fatalf("round trip: %+v, %v", back, err)
	}
	// A timeline channel pays no byte for the field.
	plain, _ := json.Marshal(domain.Channel{ID: "c2", Name: "general"})
	if strings.Contains(string(plain), "view") {
		t.Fatalf("an unset view went on the wire: %s", plain)
	}
	// What a build without the field decodes: the struct as it was, which
	// ignores the key and keeps everything else.
	var old struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Type string `json:"type,omitempty"`
	}
	if err := json.Unmarshal(raw, &old); err != nil || old.ID != "c1" || old.Name != "status" || old.Type != "" {
		t.Fatalf("an older decoder: %+v, %v", old, err)
	}
	// The meta frame and the op carry it in fields an older build relays.
	m, _ := json.Marshal(guildMeta{Type: "channel_view", ChannelID: "c1", ChannelView: domain.ViewDashboard})
	if !strings.Contains(string(m), `"chView":"dashboard"`) {
		t.Fatalf("meta frame: %s", m)
	}
	if c.Clone().View != domain.ViewDashboard {
		t.Fatal("Clone dropped the view")
	}
}

func TestSanitizeChannelView(t *testing.T) {
	for _, tc := range []struct {
		c    domain.Channel
		want string
	}{
		{domain.Channel{View: "dashboard"}, "dashboard"},
		{domain.Channel{Type: "text", View: "dashboard"}, "dashboard"},
		{domain.Channel{Type: "text", View: "kanban"}, ""},
		{domain.Channel{Type: "text", View: "Dashboard"}, ""},
		{domain.Channel{Type: "voice", View: "dashboard"}, ""},
		{domain.Channel{Type: "forum", View: "dashboard"}, ""},
		{domain.Channel{Type: "announcement", View: "dashboard"}, ""},
		{domain.Channel{Type: "thread", Parent: "f", View: "dashboard"}, ""},
		{domain.Channel{Parent: "c", View: "dashboard"}, ""},
	} {
		c := tc.c
		sanitizeChannelView(&c)
		if c.View != tc.want {
			t.Errorf("%+v: view %q, want %q", tc.c, c.View, tc.want)
		}
	}
}

// The grid rule: only panels whose author holds Manage Channels, by ord,
// then Sent, then id.
func TestDashboardSelect(t *testing.T) {
	cur := func(id, owner string, ord, sent int64) dashCandidate {
		return dashCandidate{id: id, owner: owner, ord: ord, sent: sent, curate: true}
	}
	mem := func(id, owner string, ord, sent int64) dashCandidate {
		return dashCandidate{id: id, owner: owner, ord: ord, sent: sent}
	}
	join := func(ids []string) string { return strings.Join(ids, ",") }
	got := dashboardSelect([]dashCandidate{
		cur("incidents", "owner", 0, 300),
		mem("wish", "zed", -5, 100),
		cur("release", "mod", 0, 200),
		cur("projects", "owner", 0, 100),
		cur("first", "owner", -1, 900),
		cur("tie-b", "owner", 7, 50),
		cur("tie-a", "mod", 7, 50),
	}, 64)
	// The curated block by ord, Sent, id; a member's ord of -5 does not
	// put their panel ahead of it.
	if want := "first,projects,release,incidents,tie-a,tie-b,wish"; join(got) != want {
		t.Fatalf("grid %v, want %s", got, want)
	}

	// Members: their newest three, one of each author per round, authors by
	// fingerprint; a backdated panel orders only its own author's.
	got = dashboardSelect([]dashCandidate{
		mem("b1", "bob", 0, 10), mem("b2", "bob", 0, 20), mem("b3", "bob", 0, 30), mem("b4", "bob", 0, 40), mem("b5", "bob", 0, -1e18),
		mem("a1", "amy", 0, 1e18),
		mem("c1", "cat", 0, 5), mem("c2", "cat", 0, 6),
		cur("top", "owner", 0, 1e18),
	}, 64)
	if want := "top,a1,b2,c1,b3,c2,b4"; join(got) != want {
		t.Fatalf("members' block %v, want %s", got, want)
	}
	// The cap cuts the members' block, never the curated one.
	got = dashboardSelect([]dashCandidate{mem("m1", "amy", 0, 1), mem("m2", "bob", 0, 1), cur("c1", "owner", 0, 9), cur("c2", "owner", 0, 10)}, 3)
	if want := "c1,c2,m1"; join(got) != want {
		t.Fatalf("capped %v, want %s", got, want)
	}
	if out := dashboardSelect(nil, 64); len(out) != 0 {
		t.Fatalf("no panels: %v", out)
	}
}

// End to end over the network: the view travels and is refused without the
// right; the grid holds the managers' panels in order on every member; a
// member's panel joins it when its author is given the role; and the anchor
// says what it is to a build that cannot draw it.
func TestDashboardChannel(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, gid, ch := guildOf(t, ctx, 3)
	owner, a, b := svcs[0], svcs[1], svcs[2]

	if err := a.SetChannelView(gid, ch, domain.ViewDashboard); err == nil {
		t.Fatal("a member without Manage Channels set the view")
	}
	if err := owner.SetChannelView(gid, ch, "kanban"); err == nil {
		t.Fatal("an unknown view was accepted")
	}
	if err := owner.SetChannelView(gid, ch, domain.ViewDashboard); err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		s := s
		waitUntil(t, 30*time.Second, func() bool { return s.channelByID(gid, ch).View == domain.ViewDashboard }, "the view never arrived")
	}
	// A forged frame from a member changes nothing.
	b.applyChannelView(gid, a.id.Fingerprint(), ch, "")
	if b.channelByID(gid, ch).View != domain.ViewDashboard {
		t.Fatal("a member's frame cleared the view")
	}
	// It survives a restart of the record: what the store holds. The row is
	// written just after the channel changes in memory, so wait for it.
	stored := func() string {
		gs, _ := b.store.Guilds()
		for _, g := range gs {
			for _, c := range g.Channels {
				if c.ID == ch {
					return c.View
				}
			}
		}
		return ""
	}
	waitUntil(t, 10*time.Second, func() bool { return stored() == domain.ViewDashboard }, "the view was not stored")

	projects, err := owner.PanelCreate(ch, "Projects")
	if err != nil {
		t.Fatal(err)
	}
	if m, ok, _ := owner.store.MessageByID(projects); !ok || !strings.HasPrefix(m.Content, "Projects panel — update Concord to see it live.\n") || !panel.IsAnchorContent(m.Content) {
		t.Fatalf("the anchor's text: %q", m.Content)
	}
	time.Sleep(5 * time.Millisecond) // distinct Sent
	release, err := owner.PanelCreate(ch, "Release 0.70")
	if err != nil {
		t.Fatal(err)
	}
	wish, err := a.PanelCreate(ch, "My wishlist")
	if err != nil {
		t.Fatal(err)
	}
	ids := func(s *Service) string {
		ps, err := s.DashboardPanels(ch)
		if err != nil {
			return "err: " + err.Error()
		}
		var out []string
		for _, p := range ps {
			out = append(out, p.ID)
		}
		return strings.Join(out, ",")
	}
	all := func(s *Service) int { ps, _ := s.ChannelPanels(ch); return len(ps) }
	want := projects + "," + release
	// Every member's panel is on the grid (§11.2), after the curated block.
	for _, s := range svcs {
		s := s
		waitUntil(t, 30*time.Second, func() bool { return all(s) == 3 && ids(s) == want+","+wish }, "the grid never settled on the owner's two panels and the member's")
	}

	// Given Manage Channels, the member's panel joins the curated block,
	// after the owner's, by Sent.
	role, err := owner.UpsertRole(gid, "", "Curator", "#3366cc", PermManageChannels, 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.AssignRole(gid, a.id.Fingerprint(), role, true); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return ids(b) == want+","+wish }, "the curator's panel never joined the grid")
	// And leaves it when the role goes.
	if err := owner.AssignRole(gid, a.id.Fingerprint(), role, false); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return ids(b) == want+","+wish }, "the panel did not go back to the members' block when its author lost the role")
	// A muted member's panels leave the grid.
	if err := owner.MuteMember(gid, a.id.Fingerprint(), 10, ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return ids(b) == want }, "a muted member's panel stayed on the grid")

	// Back to the timeline, for everyone.
	if err := owner.SetChannelView(gid, ch, ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return b.channelByID(gid, ch).View == "" }, "the timeline never came back")
}

// A member who missed the frame settles the view from the signed log.
func TestChannelViewSettlesFromLog(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, gid, ch := guildOf(t, ctx, 2)
	owner, b := svcs[0], svcs[1]
	if err := owner.SetChannelView(gid, ch, domain.ViewDashboard); err != nil {
		t.Fatal(err)
	}
	logged := func() bool {
		b.mu.RLock()
		defer b.mu.RUnlock()
		for _, o := range b.govOps[gid] {
			if o.Type == "channel_view" && o.ChannelID == ch {
				return true
			}
		}
		return false
	}
	waitUntil(t, 30*time.Second, func() bool { return logged() && b.channelByID(gid, ch).View == domain.ViewDashboard }, "the op never arrived")
	// Lose the frame's effect, as a device that was offline would never have
	// had it, and let the log speak.
	b.mutateChannel(gid, ch, func(c *domain.Channel) bool { c.View = ""; return true })
	b.settleChannelLayout(gid)
	if v := b.channelByID(gid, ch).View; v != domain.ViewDashboard {
		t.Fatalf("after settling from the log: %q", v)
	}
	if got := b.loggedChannels(gid)[ch]; !got.hasView || got.view != domain.ViewDashboard {
		t.Fatalf("loggedChannels: %+v", got)
	}
}

// Three things a dashboard must hold against a member without Manage
// Channels and against its own settings sheet: a member's panels, however
// many and however new, do not push a manager's panel out of the grid; a
// view served in a sync answer is not taken; and rewriting a panel's
// settings keeps its place in the grid.
func TestDashboardHoldsAgainstMembers(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, gid, ch := guildOf(t, ctx, 2)
	owner, a := svcs[0], svcs[1]

	projects, err := owner.PanelCreate(ch, "Projects")
	if err != nil {
		t.Fatal(err)
	}
	ids := func(s *Service) string {
		ps, err := s.DashboardPanels(ch)
		if err != nil {
			return "err: " + err.Error()
		}
		var out []string
		for _, p := range ps {
			out = append(out, p.ID)
		}
		return strings.Join(out, ",")
	}
	waitUntil(t, 30*time.Second, func() bool { return ids(a) == projects }, "the owner's panel never reached the member")

	// As many newer panels as the channel list keeps, all the member's.
	for i := 0; i < panel.MaxPanelsSync; i++ {
		if _, err := a.PanelCreate(ch, "Wish"); err != nil {
			t.Fatal(err)
		}
	}
	listed, err := a.ChannelPanels(ch)
	if err != nil || len(listed) != panel.MaxPanelsSync {
		t.Fatalf("ChannelPanels: %d, %v", len(listed), err)
	}
	for _, p := range listed {
		if p.ID == projects {
			t.Fatal("the capped list still holds the owner's panel: the test proves nothing")
		}
	}
	// The owner's panel leads, and the member has their newest three.
	if got := ids(a); !strings.HasPrefix(got, projects+",") || strings.Count(got, ",") != dashboardPerMember {
		t.Fatalf("a member's panels pushed the owner's out of the grid, or past their three: %q", got)
	}

	// A sync answer from the member names a channel the owner has not seen,
	// as a dashboard. The record is taken, as any served channel is; its
	// view is not, since no signed op set it.
	served := a.guildClone(gid)
	wall := domain.Channel{ID: domain.NewID(), GuildID: gid, Name: "wall", View: domain.ViewDashboard}
	served.Channels = append(served.Channels, wall)
	raw, err := json.Marshal(syncPayload{Guild: served})
	if err != nil {
		t.Fatal(err)
	}
	ct, err := a.mls.Encrypt(ctx, served.GroupID, raw)
	if err != nil {
		t.Fatal(err)
	}
	if !owner.applySyncPayload(gid, served.GroupID, ct, a.Fingerprint()) {
		t.Fatal("the owner could not read the member's sync answer")
	}
	if got := owner.channelByID(gid, wall.ID); got.ID == "" || got.View != "" {
		t.Fatalf("a served channel's view: %+v", got)
	}

	// The owner's config carries a grid position; the settings sheet, which
	// does not edit it, must not erase it.
	owner.panelOut.write.Lock()
	_, err = owner.writeOwnCell(ch, projects, panel.SlotConfig, panel.KindConfig, []byte(`{"title":"Projects","ord":5}`))
	owner.panelOut.write.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.PanelConfigure(ch, projects, PanelSettings{Title: "Roadmap"}); err != nil {
		t.Fatal(err)
	}
	if cfg := owner.panelConfig(projects, owner.PublicKey()); cfg == nil || cfg.Title != "Roadmap" || cfg.Ord != 5 {
		t.Fatalf("after PanelConfigure: %+v", cfg)
	}
}
