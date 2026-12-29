package app

import (
	"context"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// TestGuildArchiveSyncsToOwnDevices: archiving a guild on one device shows on
// the account's other device, an unarchive travels back, a DM cannot be
// archived as a guild, and a member of the guild on another account learns
// nothing of it.
func TestGuildArchiveSyncsToOwnDevices(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := testRendezvous(t, ctx)
	desk, phone, _, _ := linkedPair(t, ctx, t.TempDir(), t.TempDir(), boot)
	other := startServiceOn(t, ctx, t.TempDir(), boot)

	gid := theGuild(t, desk).ID
	code, err := desk.InviteCode(gid)
	if err != nil {
		t.Fatalf("InviteCode: %v", err)
	}
	if _, err := other.JoinViaInvite(code); err != nil {
		t.Fatalf("JoinViaInvite: %v", err)
	}
	waitUntil(t, 30*time.Second, func() bool {
		n, _ := desk.MemberCount(gid)
		return n == 3
	}, "the second account never joined")

	var events int
	desk.OnChatPrefs(func() { events++ })
	if err := desk.SetGuildArchived(gid, true); err != nil {
		t.Fatalf("SetGuildArchived: %v", err)
	}
	if !desk.GuildArchived(gid) {
		t.Fatal("the guild is not archived on the device that archived it")
	}
	if events != 1 {
		t.Fatalf("a UI session heard %d chat-prefs events, want 1", events)
	}
	// Archiving twice is no change and tells nobody.
	if err := desk.SetGuildArchived(gid, true); err != nil || events != 1 {
		t.Fatalf("a repeat archive: err %v, events %d", err, events)
	}
	// It is a view of the account's own: membership and the guild stay.
	if n, _ := desk.MemberCount(gid); n != 3 {
		t.Fatalf("archiving changed the member count to %d", n)
	}

	waitUntil(t, 30*time.Second, func() bool { return phone.GuildArchived(gid) },
		"the archive never reached the account's other device")
	m, _ := phone.ChatPrefs()
	if rec := m[guildPrefKey(gid)]; !rec.Archived || rec.ArchAt == 0 {
		t.Fatalf("the phone's record: %+v", rec)
	}

	// Unarchive on the phone; the desk follows.
	if err := phone.SetGuildArchived(gid, false); err != nil {
		t.Fatalf("phone SetGuildArchived: %v", err)
	}
	waitUntil(t, 30*time.Second, func() bool { return !desk.GuildArchived(gid) },
		"the unarchive never reached the first device")

	// A DM is archived per chat, never as a guild.
	dm, err := desk.StartDM(other.Fingerprint())
	if err != nil {
		t.Fatalf("StartDM: %v", err)
	}
	if err := desk.SetGuildArchived(dm.ID, true); err == nil {
		t.Fatal("archived a DM as a guild")
	}
	if err := desk.SetGuildArchived("no-such-guild", true); err == nil {
		t.Fatal("archived a guild that does not exist")
	}

	// Privacy: nothing for the other account, by any path.
	time.Sleep(3 * time.Second)
	if m, _ := other.ChatPrefs(); len(m) != 0 {
		t.Fatalf("the other account holds chat prefs: %v", m)
	}
	if other.GuildArchived(gid) {
		t.Fatal("the other account sees the guild as archived")
	}
	if m := desk.chatPrefsFor(other.host.PeerID()); m != nil {
		t.Fatalf("the hello would offer the other account our prefs: %v", m)
	}
}

// TestArchivedChatResurfaces: a new message from the other side brings an
// archived DM back on both of the account's devices, unless it is muted on
// the device that receives it; and a message older than the archive (a late
// catch-up) never undoes it.
func TestArchivedChatResurfaces(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := newUnlinkWorld(t, ctx)
	desk, phone, other := w.bob, w.phone, w.carol
	w.guildOf(t, w.alice, w.bob, w.phone, w.carol)
	dm, err := other.StartDM(desk.Fingerprint())
	if err != nil {
		t.Fatalf("StartDM: %v", err)
	}
	waitDMSeated(t, w, dm.ID, 90*time.Second)
	chat := dm.Channels[0].ID
	otherChat := chat

	rec := w.rb
	archived := func(s *Service) bool {
		m, err := s.ChatPrefs()
		return err == nil && m[chat].Archived
	}

	if err := desk.SetChatArchived(chat, true); err != nil {
		t.Fatalf("SetChatArchived: %v", err)
	}
	waitUntil(t, 30*time.Second, func() bool { return archived(phone) },
		"the archive never reached the phone")

	// A message stamped before the archive (one arriving late) leaves it be.
	old := domain.Message{ID: "late", ChannelID: chat, Sender: []byte(other.PublicKey()),
		Sent: time.Now().Add(-time.Hour)}
	desk.resurfaceChat(old)
	if !archived(desk) {
		t.Fatal("a message older than the archive brought the chat back")
	}
	// Our own message never brings it back.
	mine := old
	mine.Sender, mine.Sent = desk.PublicKey(), time.Now()
	desk.resurfaceChat(mine)
	if !archived(desk) {
		t.Fatal("our own message brought the chat back")
	}
	// A row shown again (a reaction, a pin, a synced update) is no new
	// message: only its first arrival may bring the chat back. One dated
	// ahead of now would otherwise undo every later archive on each re-emit.
	ahead := domain.Message{ID: "ahead", ChannelID: chat, Sender: []byte(other.PublicKey()),
		Sent: time.Now().Add(time.Hour)}
	desk.emitMessage(ahead)
	time.Sleep(500 * time.Millisecond)
	if !archived(desk) {
		t.Fatal("a re-emitted row brought the archived chat back")
	}
	// Sync: of the rows served, only those this device does not hold yet may
	// bring it back.
	held := domain.Message{ID: "held", ChannelID: chat, Sender: []byte(other.PublicKey()),
		Content: "already here", Sent: time.Now().Add(-time.Hour)}
	if _, err := desk.store.SaveMessage(held); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	fresh := desk.freshInArchivedChat(chat, []domain.Message{held, ahead})
	if len(fresh) != 1 || !fresh["ahead"] {
		t.Fatalf("fresh rows in the archived chat: %v, want only the new one", fresh)
	}

	sendUntilReceived(t, other, otherChat, "are you there?", rec)
	waitUntil(t, 30*time.Second, func() bool { return !archived(desk) },
		"a new message did not bring the archived chat back")
	waitUntil(t, 30*time.Second, func() bool { return !archived(phone) },
		"the chat came back on one device only")

	// Muted ("Nothing") on this device: archived it stays.
	if err := desk.WritePageValues(map[string]string{
		notifsPageKey: `{"channels":{"` + chat + `":"none"},"guilds":{}}`,
	}, nil); err != nil {
		t.Fatalf("WritePageValues: %v", err)
	}
	if !desk.chatMutedHere(chat, dm.ID) {
		t.Fatal("the page's mute is not read")
	}
	if err := desk.SetChatArchived(chat, true); err != nil {
		t.Fatalf("SetChatArchived again: %v", err)
	}
	// The desk's own decision, called directly: a real message would also
	// reach the phone, which has not muted the chat and would bring it back.
	quiet := domain.Message{ID: "quiet", ChannelID: chat, Sender: []byte(other.PublicKey()), Sent: time.Now()}
	desk.resurfaceChat(quiet)
	if !archived(desk) {
		t.Fatal("a muted archived chat came back on a new message")
	}

	// The legacy mute list counts as "Nothing" too, and a guild-wide
	// "Nothing" covers a chat with no level of its own.
	if err := desk.WritePageValues(map[string]string{
		notifsPageKey: `{"channels":{},"guilds":{"` + dm.ID + `":"none"}}`,
	}, nil); err != nil {
		t.Fatal(err)
	}
	if !desk.chatMutedHere(chat, dm.ID) {
		t.Fatal("a guild-level Nothing is not read as muted")
	}
	if err := desk.WritePageValues(map[string]string{
		notifsPageKey: `{"channels":{},"guilds":{}}`,
		mutesPageKey:  `{"` + chat + `":true}`,
	}, nil); err != nil {
		t.Fatal(err)
	}
	if !desk.chatMutedHere(chat, dm.ID) {
		t.Fatal("the legacy mute list is not read")
	}
	// A channel level beats both.
	if err := desk.WritePageValues(map[string]string{
		notifsPageKey: `{"channels":{"` + chat + `":"all"},"guilds":{"` + dm.ID + `":"none"}}`,
		mutesPageKey:  `{}`,
	}, nil); err != nil {
		t.Fatal(err)
	}
	if desk.chatMutedHere(chat, dm.ID) {
		t.Fatal("a chat set to All reads as muted")
	}
	// The default for direct messages covers a chat with no level anywhere,
	// a level on the chat or its guild beats it, and the default for guilds
	// says nothing about a direct chat.
	for _, c := range []struct {
		levels string
		muted  bool
	}{
		{`{"channels":{},"guilds":{},"defaults":{"dms":"none"}}`, true},
		{`{"channels":{"` + chat + `":"all"},"guilds":{},"defaults":{"dms":"none"}}`, false},
		{`{"channels":{},"guilds":{"` + dm.ID + `":"all"},"defaults":{"dms":"none"}}`, false},
		{`{"channels":{},"guilds":{},"defaults":{"dms":"mentions"}}`, false},
		{`{"channels":{},"guilds":{},"defaults":{"guilds":"none"}}`, false},
		// What is not a level counts as unset, as on the page.
		{`{"channels":{"` + chat + `":"loud"},"guilds":{},"defaults":{"dms":"none"}}`, true},
		{`{"channels":{},"guilds":{"` + dm.ID + `":"loud"},"defaults":{"dms":"none"}}`, true},
		{`{"channels":{"` + chat + `":3},"guilds":{"` + dm.ID + `":"none"}}`, true},
	} {
		if err := desk.WritePageValues(map[string]string{notifsPageKey: c.levels}, nil); err != nil {
			t.Fatal(err)
		}
		if got := desk.chatMutedHere(chat, dm.ID); got != c.muted {
			t.Fatalf("chatMutedHere = %v with %s, want %v", got, c.levels, c.muted)
		}
	}

	// Somebody blocked brings nothing back.
	if err := desk.WritePageValues(map[string]string{
		notifsPageKey: `{"channels":{},"guilds":{}}`,
	}, nil); err != nil {
		t.Fatal(err)
	}
	if !archived(desk) {
		t.Fatal("the chat is not archived before the block")
	}
	if err := desk.BlockUser(other.Fingerprint()); err != nil {
		t.Fatalf("BlockUser: %v", err)
	}
	blocked := quiet
	blocked.Sent = time.Now().Add(time.Second)
	desk.resurfaceChat(blocked)
	time.Sleep(500 * time.Millisecond)
	if !archived(desk) {
		t.Fatal("a blocked sender's message brought the archived chat back")
	}
}
