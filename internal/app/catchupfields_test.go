package app

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// awayPair is an owner and a member of one guild, the member's directory
// kept so the test can take it offline and bring it back.
func awayPair(t *testing.T, ctx context.Context) (a, b *Service, bDir, gid string) {
	t.Helper()
	a = startService(t, ctx)
	bDir = t.TempDir()
	b = startServiceInDir(t, ctx, bDir)
	g, err := a.CreateGuild("g")
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	code, err := a.InviteCode(g.ID)
	if err != nil {
		t.Fatalf("InviteCode: %v", err)
	}
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatalf("JoinViaInvite: %v", err)
	}
	waitMembers(t, 30*time.Second, 2, a, b)
	return a, b, bDir, g.ID
}

// comeBack restarts the member from its directory and catches it up from a.
func comeBack(t *testing.T, ctx context.Context, a *Service, dir string) *Service {
	t.Helper()
	b := startServiceInDir(t, ctx, dir)
	if err := b.host.Connect(ctx, a.host.AddrInfo()); err != nil {
		t.Fatalf("reconnect: %v", err)
	}
	b.syncFromPeer(a.host.PeerID())
	return b
}

func TestChannelOrderReachesAMemberWhoWasAway(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, bDir, gid := awayPair(t, ctx)
	ch, err := a.CreateChannel(gid, "side", "", "")
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return b.channelInGuild(ch.ID, gid) }, "the member never saw the channel")
	was := b.channelByID(gid, ch.ID).Position

	_ = b.Close()
	if err := a.SetChannelMeta(gid, ch.ID, "text", "", was+7, ""); err != nil {
		t.Fatal(err)
	}
	b2 := comeBack(t, ctx, a, bDir)
	waitUntil(t, 30*time.Second, func() bool { return b2.channelByID(gid, ch.ID).Position == was+7 },
		"the member who was away kept the channel's old place")
	_ = b2.Close()
	if c := startServiceInDir(t, ctx, bDir).channelByID(gid, ch.ID); c.Position != was+7 {
		t.Fatalf("after a restart: position %d", c.Position)
	}
}

func TestChannelLinksReachAMemberWhoWasAway(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, bDir, gid := awayPair(t, ctx)
	ann, err := a.CreateChannel(gid, "news", "announcement", "")
	if err != nil {
		t.Fatal(err)
	}
	dst, err := a.CreateChannel(gid, "feed", "", "")
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return b.channelInGuild(ann.ID, gid) && b.channelInGuild(dst.ID, gid) },
		"the member never saw the channels")

	_ = b.Close()
	if err := a.SetChannelLinks(gid, ann.ID, []string{dst.ID}); err != nil {
		t.Fatal(err)
	}
	want := []string{dst.ID}
	b2 := comeBack(t, ctx, a, bDir)
	waitUntil(t, 30*time.Second, func() bool { return slices.Equal(b2.channelByID(gid, ann.ID).Links, want) },
		"the member who was away never learned where the announcement channel publishes")
	// Moving it does not take its links away from a peer that was online.
	if err := a.SetChannelMeta(gid, ann.ID, "announcement", "", 5, ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return b2.channelByID(gid, ann.ID).Position == 5 }, "the move never arrived")
	if got := b2.channelByID(gid, ann.ID).Links; !slices.Equal(got, want) {
		t.Fatalf("a move cleared the links: %v", got)
	}
	_ = b2.Close()
	if got := startServiceInDir(t, ctx, bDir).channelByID(gid, ann.ID).Links; !slices.Equal(got, want) {
		t.Fatalf("after a restart: links %v", got)
	}
}

func TestForumTagsReachAMemberWhoWasAway(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, bDir, gid := awayPair(t, ctx)
	f, err := a.CreateChannel(gid, "help", "forum", "")
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return b.channelInGuild(f.ID, gid) }, "the member never saw the forum")

	_ = b.Close()
	palette, err := a.SetForumTags(gid, f.ID, []domain.ForumTag{{Name: "Bug", Color: "#cc3333"}, {Name: "Idea", Color: "#33cc33"}})
	if err != nil {
		t.Fatal(err)
	}
	b2 := comeBack(t, ctx, a, bDir)
	waitUntil(t, 30*time.Second, func() bool { return slices.Equal(b2.channelByID(gid, f.ID).ForumTags, palette) },
		"the member who was away never learned the forum's tags")
	_ = b2.Close()
	if got := startServiceInDir(t, ctx, bDir).channelByID(gid, f.ID).ForumTags; !slices.Equal(got, palette) {
		t.Fatalf("after a restart: %v", got)
	}
}

func TestForumBannerReachesAMemberWhoWasAway(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, bDir, gid := awayPair(t, ctx)
	f, err := a.CreateChannel(gid, "art", "forum", "")
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return b.channelInGuild(f.ID, gid) }, "the member never saw the forum")

	_ = b.Close()
	if err := a.SetForumBanner(gid, f.ID, tinyPNG()); err != nil {
		t.Fatal(err)
	}
	img := a.channelByID(gid, f.ID).Banner
	if img == "" {
		t.Fatal("the owner holds no banner")
	}
	// The log names the image by digest, not inline.
	if got := a.loggedChannels(gid)[f.ID].banner; got != forumBannerRef(img) || got == img {
		t.Fatalf("logged banner %.40q", got)
	}
	b2 := comeBack(t, ctx, a, bDir)
	waitUntil(t, 30*time.Second, func() bool { return b2.channelByID(gid, f.ID).Banner == img },
		"the member who was away never got the forum's banner")

	// A preset and a removal settle from the log alone.
	_ = b2.Close()
	if err := a.SetForumBanner(gid, f.ID, "preset:dusk"); err != nil {
		t.Fatal(err)
	}
	b3 := comeBack(t, ctx, a, bDir)
	waitUntil(t, 30*time.Second, func() bool { return b3.channelByID(gid, f.ID).Banner == "preset:dusk" },
		"the member who was away kept the old banner")
	_ = b3.Close()
	if got := startServiceInDir(t, ctx, bDir).channelByID(gid, f.ID).Banner; got != "preset:dusk" {
		t.Fatalf("after a restart: %.40q", got)
	}
}

// A post's tags and marks reach a member who was away: the moderator's pin
// and lock, and the author's own tags and answered mark, which settle only on
// the post that author opened.
func TestPostStateReachesAMemberWhoWasAway(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, bDir, gid := awayPair(t, ctx)
	author := startService(t, ctx)
	code, err := a.InviteCode(gid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := author.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	svcs := []*Service{a, b, author}
	waitMembers(t, 30*time.Second, 3, svcs...)
	f, err := a.CreateChannel(gid, "help", "forum", "")
	if err != nil {
		t.Fatal(err)
	}
	palette, err := a.SetForumTags(gid, f.ID, []domain.ForumTag{{Name: "Bug", Color: "#cc3333"}})
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return len(author.channelByID(gid, f.ID).ForumTags) == 1 },
		"the author never saw the forum's tags")
	post, err := author.CreateThread(gid, f.ID, "crash on start", "it crashes", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs[:2] {
		waitUntil(t, 30*time.Second, func() bool {
			who, ok := s.postAuthor(post.ID)
			return ok && who == author.id.Fingerprint()
		}, "a member never saw the post's opening message")
	}

	_ = b.Close()
	if err := author.SetPostTags(gid, post.ID, []string{palette[0].ID}); err != nil {
		t.Fatal(err)
	}
	if err := author.SetPostSolved(gid, post.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := a.SetPostPinned(gid, post.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := a.SetPostLocked(gid, post.ID, true); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return a.channelByID(gid, post.ID).Solved },
		"the owner never saw the author's mark")
	b2 := comeBack(t, ctx, a, bDir)
	settled := func(s *Service) bool {
		c := s.channelByID(gid, post.ID)
		return slices.Equal(c.Tags, []string{palette[0].ID}) && c.Solved && c.Pinned && c.Locked &&
			c.LockedBy == a.id.Fingerprint()
	}
	waitUntil(t, 30*time.Second, func() bool { return settled(b2) },
		"the member who was away missed the post's tags or marks")
	_ = b2.Close()
	if c := startServiceInDir(t, ctx, bDir); !settled(c) {
		t.Fatalf("after a restart: %+v", c.channelByID(gid, post.ID))
	}
}

// kickedCurator is an owner and a member who was given perm and then kicked;
// forge signs an op as the kicked member and hands it to the owner.
func kickedCurator(t *testing.T, ctx context.Context, perm Permission) (owner *Service, gid, ch string, forge func(govOp)) {
	t.Helper()
	svcs, gid, ch := guildOf(t, ctx, 2)
	owner, m := svcs[0], svcs[1]
	role, err := owner.UpsertRole(gid, "", "Curator", "#3366cc", perm, 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.AssignRole(gid, m.id.Fingerprint(), role, true); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return m.hasPerm(gid, perm) }, "the role never reached the member")
	if err := owner.issueGovOp(gid, govOp{Type: "remove_member", Target: m.id.Fingerprint()}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool {
		m.mu.RLock()
		defer m.mu.RUnlock()
		return m.govState[gid].Removed[m.id.Fingerprint()]
	}, "the kick never reached the member")
	return owner, gid, ch, func(o govOp) {
		o.Seq = m.nextGovSeq(gid)
		o.Signer = m.id.PublicKey()
		o.Time = time.Now().UnixNano()
		o.Sig = m.id.Sign(o.signingBytes())
		owner.ingestGovOp(gid, o, true)
	}
}

// A kicked moderator's category_delete does not take channels out of the
// category: a kick leaves roles in place, the log's verdict must not.
func TestKickedCuratorDeletesNoCategory(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, gid, ch, forge := kickedCurator(t, ctx, PermManageChannels)
	cat, err := owner.CreateCategory(gid, "Stuff")
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.SetChannelMeta(gid, ch, "text", cat.ID, 0, ""); err != nil {
		t.Fatal(err)
	}
	forge(govOp{Type: "category_delete", ChannelID: cat.ID, Name: "Stuff"})
	owner.settleChannelLayout(gid)
	if got := owner.loggedChannels(gid)[ch]; !got.hasCategory || got.category != cat.ID {
		t.Fatalf("a kicked moderator's category_delete settled: %+v", got)
	}
	if c := owner.channelByID(gid, ch); c.Category != cat.ID {
		t.Fatalf("the channel left its category: %q", c.Category)
	}
}

// A kicked moderator's guild_rename does not name the guild.
func TestKickedCuratorRenamesNoGuild(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, gid, _, forge := kickedCurator(t, ctx, PermManageGuild)
	if err := owner.RenameGuild(gid, "Riverside"); err != nil {
		t.Fatal(err)
	}
	forge(govOp{Type: "guild_rename", Name: "hijacked"})
	if got, _ := owner.loggedGuildName(gid); got != "Riverside" {
		t.Fatalf("a kicked moderator's rename settled the guild's name: %q", got)
	}
	owner.adoptSyncedGuildName(gid, "hijacked")
	owner.mu.RLock()
	name := owner.guilds[gid].Name
	owner.mu.RUnlock()
	if name == "hijacked" {
		t.Fatal("the guild took the kicked moderator's name")
	}
}

// A log whose only rename was refused keeps the guild's own name: before, it
// read as a log with no rename and the served name was taken.
func TestRefusedRenameKeepsGenesisName(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, gid, _, forge := kickedCurator(t, ctx, PermManageGuild)
	owner.mu.RLock()
	genesis := owner.guilds[gid].Name
	owner.mu.RUnlock()
	if genesis == "" || genesis == "hijacked" {
		t.Fatalf("unexpected starting name %q", genesis)
	}
	forge(govOp{Type: "guild_rename", Name: "hijacked"})
	if got, _ := owner.loggedGuildName(gid); got != genesis {
		t.Fatalf("loggedGuildName = %q, want the genesis name %q", got, genesis)
	}
	owner.adoptSyncedGuildName(gid, "hijacked")
	owner.mu.RLock()
	name := owner.guilds[gid].Name
	owner.mu.RUnlock()
	if name != genesis {
		t.Fatalf("the guild took the served name: %q", name)
	}
}
