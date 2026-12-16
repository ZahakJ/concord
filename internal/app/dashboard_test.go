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
	admins := map[string]bool{"owner": true, "mod": true}
	manages := func(f string) bool { return admins[f] }
	cand := func(id, owner string, ord, sent int64) dashCandidate {
		return dashCandidate{info: PanelInfo{ID: id, Sent: sent}, owner: owner, ord: ord}
	}
	got := dashboardSelect([]dashCandidate{
		cand("incidents", "owner", 0, 300),
		cand("member-wish", "member", -5, 100),
		cand("release", "mod", 0, 200),
		cand("projects", "owner", 0, 100),
		cand("pinned-first", "owner", -1, 900),
		cand("tie-b", "owner", 7, 50),
		cand("tie-a", "mod", 7, 50),
	}, manages)
	var ids []string
	for _, p := range got {
		ids = append(ids, p.ID)
	}
	want := "pinned-first,projects,release,incidents,tie-a,tie-b"
	if strings.Join(ids, ",") != want {
		t.Fatalf("grid %v, want %s", ids, want)
	}
	// Losing the right takes a panel out; nothing else moves.
	delete(admins, "mod")
	ids = nil
	for _, p := range dashboardSelect([]dashCandidate{cand("a", "owner", 0, 1), cand("b", "mod", 0, 2), cand("c", "owner", 0, 3)}, manages) {
		ids = append(ids, p.ID)
	}
	if strings.Join(ids, ",") != "a,c" {
		t.Fatalf("after the role went: %v", ids)
	}
	if out := dashboardSelect(nil, manages); len(out) != 0 {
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
	for _, s := range svcs {
		s := s
		waitUntil(t, 30*time.Second, func() bool { return all(s) == 3 && ids(s) == want }, "the grid never settled on the owner's two panels")
	}

	// Given Manage Channels, the member's panel joins the grid, after the
	// owner's, by Sent.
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
	waitUntil(t, 30*time.Second, func() bool { return ids(b) == want }, "the panel stayed after its author lost the role")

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
	if got := ids(a); got != projects {
		t.Fatalf("a member's panels pushed the owner's out of the grid: %q", got)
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
