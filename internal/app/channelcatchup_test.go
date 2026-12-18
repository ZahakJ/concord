package app

import (
	"context"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// A member who was offline while a channel was renamed, given a topic and
// moved into a category must come back to all three. They used to keep the
// old name and no topic for good: catch-up adopted only channels they did not
// have, and the meta frames that carry those edits reach only who is online.
func TestChannelEditsReachAMemberWhoWasAway(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	a := startService(t, ctx)
	cDir := t.TempDir()
	c := startServiceInDir(t, ctx, cDir)
	g, err := a.CreateGuild("g")
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	general := g.Channels[0].ID
	side, err := a.CreateChannel(g.ID, "side", "", "")
	if err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}
	code, err := a.InviteCode(g.ID)
	if err != nil {
		t.Fatalf("InviteCode: %v", err)
	}
	if _, err := c.JoinViaInvite(code); err != nil {
		t.Fatalf("JoinViaInvite: %v", err)
	}
	waitMembers(t, 30*time.Second, 2, a, c)
	waitUntil(t, 30*time.Second, func() bool { return c.channelInGuild(side.ID, g.ID) },
		"the member never saw the second channel")

	_ = c.Close()
	cat, err := a.CreateCategory(g.ID, "Stuff")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	if err := a.RenameChannel(g.ID, general, "lobby"); err != nil {
		t.Fatalf("RenameChannel: %v", err)
	}
	if err := a.SetChannelMeta(g.ID, general, "text", "", 0, "set while away"); err != nil {
		t.Fatalf("SetChannelMeta: %v", err)
	}
	if err := a.SetChannelMeta(g.ID, side.ID, "text", cat.ID, 0, "moved while away"); err != nil {
		t.Fatalf("SetChannelMeta: %v", err)
	}

	c2 := startServiceInDir(t, ctx, cDir)
	if err := c2.host.Connect(ctx, a.host.AddrInfo()); err != nil {
		t.Fatalf("reconnect: %v", err)
	}
	c2.syncFromPeer(a.host.PeerID())
	waitUntil(t, 30*time.Second, func() bool {
		gen, sd := c2.channelByID(g.ID, general), c2.channelByID(g.ID, side.ID)
		return gen.Name == "lobby" && gen.Topic == "set while away" &&
			sd.Topic == "moved while away" && sd.Category == cat.ID
	}, "the member who was away kept the old channel name, topic or category")

	// And it is what they still have after a restart, not just in memory.
	_ = c2.Close()
	c3 := startServiceInDir(t, ctx, cDir)
	gen, sd := c3.channelByID(g.ID, general), c3.channelByID(g.ID, side.ID)
	if gen.Name != "lobby" || gen.Topic != "set while away" || sd.Category != cat.ID || sd.Topic != "moved while away" {
		t.Fatalf("after a restart: #%s %q, #%s %q in %q", gen.Name, gen.Topic, sd.Name, sd.Topic, sd.Category)
	}
}

// A member who was away while an announcement channel was turned into a text
// channel and set to show as a dashboard comes back to a text channel drawn as
// a dashboard. The type used to travel only on the meta frame, so the device
// that missed it kept the megaphone and never drew the grid.
func TestChannelConversionReachesAMemberWhoWasAway(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	a := startService(t, ctx)
	bDir := t.TempDir()
	b := startServiceInDir(t, ctx, bDir)
	g, err := a.CreateGuild("g")
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	dash, err := a.CreateChannel(g.ID, "dashboard", "announcement", "")
	if err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}
	code, err := a.InviteCode(g.ID)
	if err != nil {
		t.Fatalf("InviteCode: %v", err)
	}
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatalf("JoinViaInvite: %v", err)
	}
	waitMembers(t, 30*time.Second, 2, a, b)
	waitUntil(t, 30*time.Second, func() bool { return b.channelByID(g.ID, dash.ID).Type == "announcement" },
		"the member never saw the announcement channel")

	_ = b.Close()
	if err := a.SetChannelMeta(g.ID, dash.ID, "text", "", 0, ""); err != nil {
		t.Fatalf("SetChannelMeta: %v", err)
	}
	if err := a.SetChannelView(g.ID, dash.ID, domain.ViewDashboard); err != nil {
		t.Fatalf("SetChannelView: %v", err)
	}

	b2 := startServiceInDir(t, ctx, bDir)
	if c := b2.channelByID(g.ID, dash.ID); c.ChannelType() != "announcement" {
		t.Fatalf("the member heard of the conversion while away: the test proves nothing (%q)", c.Type)
	}
	if err := b2.host.Connect(ctx, a.host.AddrInfo()); err != nil {
		t.Fatalf("reconnect: %v", err)
	}
	b2.syncFromPeer(a.host.PeerID())
	waitUntil(t, 30*time.Second, func() bool {
		c := b2.channelByID(g.ID, dash.ID)
		return c.ChannelType() == "text" && c.View == domain.ViewDashboard
	}, "the member who was away kept the announcement channel or lost the dashboard view")

	// What the store holds, not just memory.
	_ = b2.Close()
	b3 := startServiceInDir(t, ctx, bDir)
	if c := b3.channelByID(g.ID, dash.ID); c.ChannelType() != "text" || c.View != domain.ViewDashboard {
		t.Fatalf("after a restart: type %q view %q", c.Type, c.View)
	}
}

// A member without Manage Channels who signs a conversion converts nothing:
// replay refuses the op, so no peer settles from it.
func TestChannelConversionNeedsManageChannels(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, gid, ch := guildOf(t, ctx, 2)
	owner, m := svcs[0], svcs[1]

	if err := m.SetChannelMeta(gid, ch, "voice", "", 0, ""); err == nil {
		t.Fatal("a member without Manage Channels converted a channel")
	}
	// Forge it: the op signed with the member's own key, past the action's check.
	if err := m.issueGovOp(gid, govOp{Type: "channel_type", ChannelID: ch, Name: "voice"}); err != nil {
		t.Fatalf("issueGovOp: %v", err)
	}
	logged := func() bool {
		owner.mu.RLock()
		defer owner.mu.RUnlock()
		for _, o := range owner.govOps[gid] {
			if o.Type == "channel_type" && o.ChannelID == ch {
				return true
			}
		}
		return false
	}
	waitUntil(t, 30*time.Second, logged, "the forged op never reached the owner")
	owner.settleChannelLayout(gid)
	for _, s := range svcs {
		if got := s.loggedChannels(gid)[ch]; got.hasType {
			t.Fatalf("the forged op settled a type: %+v", got)
		}
		if c := s.channelByID(gid, ch); c.ChannelType() != "text" {
			t.Fatalf("the forged op converted the channel to %q", c.Type)
		}
	}

	// Given Manage Channels and then kicked, the member's op is still
	// refused: a kick leaves roles in place, the log's verdict must not.
	role, err := owner.UpsertRole(gid, "", "Curator", "#3366cc", PermManageChannels, 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.AssignRole(gid, m.id.Fingerprint(), role, true); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return m.hasPerm(gid, PermManageChannels) }, "the role never reached the member")
	if err := owner.issueGovOp(gid, govOp{Type: "remove_member", Target: m.id.Fingerprint()}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool {
		m.mu.RLock()
		defer m.mu.RUnlock()
		return m.govState[gid].Removed[m.id.Fingerprint()]
	}, "the kick never reached the member")
	kicked := govOp{Type: "channel_type", ChannelID: ch, Name: "announcement"}
	kicked.Seq = m.nextGovSeq(gid)
	kicked.Signer = m.id.PublicKey()
	kicked.Time = time.Now().UnixNano()
	kicked.Sig = m.id.Sign(kicked.signingBytes())
	owner.ingestGovOp(gid, kicked, true)
	owner.settleChannelLayout(gid)
	if got := owner.loggedChannels(gid)[ch]; got.hasType {
		t.Fatalf("a kicked moderator's op settled a type: %+v", got)
	}
	if c := owner.channelByID(gid, ch); c.ChannelType() != "text" {
		t.Fatalf("a kicked moderator's op converted the channel to %q", c.Type)
	}

	// A view lives only on text: converting a dashboard away drops it on the
	// peer that was online for the frame, not only on one that settles.
	if err := owner.SetChannelView(gid, ch, domain.ViewDashboard); err != nil {
		t.Fatal(err)
	}
	if err := owner.SetChannelMeta(gid, ch, "voice", "", 0, ""); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Service{owner} {
		if c := s.channelByID(gid, ch); c.ChannelType() != "voice" || c.View != "" {
			t.Fatalf("after converting the dashboard to voice: type %q view %q", c.Type, c.View)
		}
	}
}

// A peer online for a conversion of a dashboard away from text drops the view
// with the frame.
func TestChannelConversionDropsTheView(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, gid, ch := guildOf(t, ctx, 2)
	owner, b := svcs[0], svcs[1]
	if err := owner.SetChannelView(gid, ch, domain.ViewDashboard); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return b.channelByID(gid, ch).View == domain.ViewDashboard }, "the view never arrived")
	if err := owner.SetChannelMeta(gid, ch, "announcement", "", 0, ""); err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		s := s
		waitUntil(t, 30*time.Second, func() bool {
			c := s.channelByID(gid, ch)
			return c.ChannelType() == "announcement" && c.View == ""
		}, "the view outlived the conversion away from text")
	}
}
