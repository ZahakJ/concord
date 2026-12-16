package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// The mirror continues what the import made (DISCORD-BRIDGE 15.7): a channel
// the archive maps a remote channel to, in any category, and for a forum the
// forum its imported posts sit under, never a second channel.
func TestImportedChannelContinued(t *testing.T) {
	owner := mustID(t)
	const (
		textRemote   = "1101234567890000001"
		forumRemote  = "1101234567890000002"
		threadRemote = "1101234567890000003"
		textChan     = "dddddddddddddddddddddddddddddddd"
		forumChan    = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
		category     = "ffffffffffffffffffffffffffffffff"
	)
	post := domain.ThreadIDWith(forumChan, "0123456789abcdef")
	s := mpService(t, owner, owner)
	channels := []chronicleChannel{
		{ID: textRemote, Name: "study", Type: "text", Mapped: textChan},
		{ID: threadRemote, Name: "an old post", Type: "public_thread", Mapped: post},
	}
	var text, thread []chronicleMessage
	for i := 0; i < 4; i++ {
		text = append(text, chronicleMessage{ID: fmt.Sprintf("13000000000000%05d", i), Nano: int64(1_700_000_000_000_000_000 + i*1e9), Content: "x"})
		thread = append(thread, chronicleMessage{ID: fmt.Sprintf("13000000000001%05d", i), Nano: int64(1_700_000_100_000_000_000 + i*1e9), Content: "y"})
	}
	raw, _, err := s.buildChronicle(mpGuild, "Benzene", "", channels, []chronicleAuthor{{Name: "Alice"}},
		map[string][]chronicleMessage{textRemote: text, threadRemote: thread}, 10, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if !s.ingestChronicle(mpGuild, raw) {
		t.Fatal("archive refused")
	}
	s.mu.Lock()
	s.guilds[mpGuild].Channels = []domain.Channel{
		{ID: textChan, Name: "study", Type: "text", Category: category},
		{ID: forumChan, Name: "بيت-التفسير", Type: "forum", Category: category},
		{ID: post, Name: "an old post", Type: "thread", Parent: forumChan},
	}
	s.mu.Unlock()

	ch, from, ok := s.importedChannelFor(mpGuild, BridgeNewRoom{Remote: textRemote, Name: "study", Kind: "text"})
	if !ok || ch != textChan || from != snowflakeAt(1_700_000_003_000_000_000) {
		t.Fatalf("a text channel in a category: %s from %s ok %v", ch, from, ok)
	}
	ch, from, ok = s.importedChannelFor(mpGuild, BridgeNewRoom{Remote: forumRemote, Name: "بيت-التفسير", Kind: "forum",
		Threads: []string{"1101234567890000099", threadRemote}})
	if !ok || ch != forumChan || from != forumRemote {
		t.Fatalf("a forum by its imported posts: %s from %s ok %v", ch, from, ok)
	}
	if _, _, ok := s.importedChannelFor(mpGuild, BridgeNewRoom{Remote: forumRemote, Kind: "forum", Threads: []string{"1101234567890000099"}}); ok {
		t.Fatal("a forum matched with none of its posts imported")
	}
	th, last, ok := s.ArchivedThread(mpGuild, forumChan, threadRemote)
	if !ok || th != post || last.UnixNano() != 1_700_000_103_000_000_000 {
		t.Fatalf("archived thread %s %v %v", th, last, ok)
	}
	if _, _, ok := s.ArchivedThread(mpGuild, textChan, threadRemote); ok {
		t.Fatal("a thread matched under another parent")
	}
}

// snowflakeAt is after every Discord id of its millisecond and before every
// id of the next.
func TestSnowflakeAt(t *testing.T) {
	const ms = 1797120400000
	id := snowflakeAt(ms * 1_000_000)
	in := fmt.Sprint(uint64(ms-1420070400000)<<22 | 12345)
	next := fmt.Sprint(uint64(ms+1-1420070400000) << 22)
	if !snowflakeLess(in, id) || !snowflakeLess(id, next) {
		t.Fatalf("%s is not between %s and %s", id, in, next)
	}
}

// The owner's rehome finds a forum the mirror made a second time, by the
// Discord ids of the posts it mirrored, and points the room at the forum the
// import made; nothing is deleted.
func TestMirrorRehomeDuplicateForum(t *testing.T) {
	c := newMirrorCast(t)
	const (
		forumRemote  = "1101234567890000002"
		threadRemote = "1101234567890000003"
		impForum     = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	)
	impPost := domain.ThreadIDWith(impForum, "0123456789abcdef")
	// An archive that holds the post, mapped to the import's thread.
	builder := mpService(t, c.owner, c.owner)
	raw, _, err := builder.buildChronicle(mpGuild, "Benzene", "", []chronicleChannel{{ID: threadRemote, Name: "an old post", Type: "public_thread", Mapped: impPost}},
		[]chronicleAuthor{{Name: "Alice"}}, map[string][]chronicleMessage{threadRemote: {{ID: threadRemote, Nano: 1_700_000_000_000_000_000, Content: "opening"}}}, 10, 4096)
	if err != nil {
		t.Fatal(err)
	}
	s := c.o
	// The guild shows its newest archive, by the second it was stored; the
	// cast's own was stored a moment ago, and a tie is broken by id.
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second)))
	if !s.ingestChronicle(mpGuild, raw) {
		t.Fatal("archive refused")
	}
	dup := s.bridgeChannelID(mpGuild, "discord", forumRemote)
	dupPost := domain.ThreadIDWith(dup, "fedcba9876543210")
	s.mu.Lock()
	s.guilds[mpGuild].Channels = []domain.Channel{
		{ID: mpRoom, Name: "general", Type: "text"},
		{ID: impForum, Name: "بيت-التفسير", Type: "forum", Category: "ffffffffffffffffffffffffffffffff"},
		{ID: impPost, Name: "an old post", Type: "thread", Parent: impForum},
		{ID: dup, Name: "بيت-التفسير", Type: "forum"},
		{ID: dupPost, Name: "an old post", Type: "thread", Parent: dup},
	}
	s.mu.Unlock()
	// The mirror's copy of the post's opening message, with its origin.
	in := MirrorInput{Net: "discord", Mid: threadRemote, Pid: c.pidAlice, Name: "Alice", T: 1_700_000_000_000}
	m := mirrored(t, c.bridge, c.bridge, dupPost, in)
	if _, err := s.store.SaveMessage(m); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.AddMessageOrigin(m); err != nil {
		t.Fatal(err)
	}
	pol := *s.bridgePolicy(mpGuild, "discord")
	pol.Seq = 2
	pol.Rooms = append(pol.Rooms, BridgeRoom{Channel: dup, Remote: forumRemote, Mode: "mirror", Since: 1797120400, From: forumRemote})
	if ok, err := s.ingestBridgePolicy(mpGuild, signPolicy(t, c.owner, pol)); !ok || err != nil {
		t.Fatalf("policy: %v", err)
	}

	if _, err := c.a.MirrorRehome(mpGuild, false); err == nil {
		t.Fatal("a member planned a rehome")
	}
	plan, err := s.MirrorRehome(mpGuild, false)
	if err != nil || len(plan) != 1 || plan[0].Dup != dup || plan[0].Imported != impForum || plan[0].ByName || plan[0].Posts != 1 {
		t.Fatalf("plan %+v %v", plan, err)
	}
	if p := s.bridgePolicy(mpGuild, "discord"); p.Seq != 2 {
		t.Fatal("a dry run changed the policy")
	}
	// Apply signs through SetBridgePolicy, which needs the guild's roster
	// this harness does not have; the edition it signs is the plan's.
	next := *s.bridgePolicy(mpGuild, "discord")
	next.Seq = 3
	next.Rooms = nil
	for _, r := range pol.Rooms {
		if r.Channel == plan[0].Dup {
			r.Channel, r.From = plan[0].Imported, plan[0].From
		}
		next.Rooms = append(next.Rooms, r)
	}
	if ok, err := s.ingestBridgePolicy(mpGuild, signPolicy(t, c.owner, next)); !ok || err != nil {
		t.Fatalf("the rehomed policy does not validate: %v", err)
	}
	p := s.bridgePolicy(mpGuild, "discord")
	r := roomOf(p, impForum)
	if r == nil || r.Remote != forumRemote || roomOf(p, dup) != nil {
		t.Fatalf("after the rehome the rooms are %+v", p.Rooms)
	}
	if again, _ := s.MirrorRehome(mpGuild, false); len(again) != 0 {
		t.Fatalf("a second plan: %+v", again)
	}
	// Both channels are still there.
	if !s.guildHasChannel(mpGuild, dup) || !s.guildHasChannel(mpGuild, impForum) {
		t.Fatal("a channel was removed")
	}
}

// A post the bridge mirrored is on the board by its Discord author, matched
// to the archive's, never by the bridge's account.
func TestForumBoardMirroredPostAuthor(t *testing.T) {
	c := newMirrorCast(t)
	c.personaEverywhere(t, c.pidAlice, "alice on discord")
	post := domain.ThreadIDWith(mpRoom, "0123456789abcdef")
	s := c.a
	s.mu.Lock()
	s.guilds[mpGuild].Channels = []domain.Channel{{ID: mpRoom, Name: "help", Type: "forum"}, {ID: post, Name: "A post", Type: "thread", Parent: mpRoom}}
	s.channelToGuild[post] = mpGuild
	s.mu.Unlock()
	in := MirrorInput{Net: "discord", Mid: "1201234567890000001", Pid: c.pidAlice, Name: "alice on discord", T: time.Now().Add(-time.Minute).UnixMilli()}
	m := mirrored(t, c.bridge, c.bridge, post, in)
	s.screenOrigin(mpGuild, &m, true)
	if _, err := s.store.SaveMessage(m); err != nil {
		t.Fatal(err)
	}
	board, err := s.ForumBoard(mpGuild, mpRoom)
	if err != nil || len(board.Posts) != 1 {
		t.Fatalf("board %+v %v", board, err)
	}
	p := board.Posts[0]
	if !p.Mirrored || p.AuthorName != "alice on discord" || p.AuthorFingerprint != "" || !strings.HasPrefix(p.AuthorAvatar, "data:image/") {
		t.Fatalf("post %+v", p)
	}
	// Matched to the archive: by the archive's name.
	c.propose(t, c.bridge.Fingerprint(), c.proposal(1, true))
	if _, err := c.o.MirrorAuthorsApply(mpGuild); err != nil {
		t.Fatal(err)
	}
	c.carry(t)
	board, _ = s.ForumBoard(mpGuild, mpRoom)
	if p := board.Posts[0]; p.AuthorName != "Alice" || p.AuthorArchive == nil || *p.AuthorArchive != 0 {
		t.Fatalf("matched post %+v", p)
	}
}
