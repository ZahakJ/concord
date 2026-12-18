package discordnet

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/discord"
	"github.com/ZahakJ/concord/internal/mirror"
)

const (
	forumID  = "1100000000000000003"
	threadID = "1100000000000000010"
)

// The bridge's own reaction is not counted (3.4): it reacts on Discord only
// to relay what members here do, and counting it would send it back.
func TestTallyExcludesBridgeReaction(t *testing.T) {
	f := &fakeClient{reacts: []discord.Reaction{
		{Count: 3, Emoji: discord.Emoji{Name: "👍"}, Me: true},
		{Count: 1, Emoji: discord.Emoji{Name: "❤️"}, Me: true}, // the bridge's alone
		{Count: 2, Emoji: discord.Emoji{ID: "1100000000000000123", Name: "Party-Parrot!"}},
	}}
	a := newAdapter(f, space, nil)
	st, err := a.State(context.Background(), room, "1300000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"👍": 2, ":party_parrot:": 2}
	if !maps.Equal(st.Counts, want) {
		t.Fatalf("counts %v, want %v", st.Counts, want)
	}
	// The same in a listing.
	m := dmsg("1300000000000000001", typeDefault, userID, "hi")
	m.Reactions, m.Pinned = f.reacts, true
	f.msgs = []discord.Message{m}
	evs, _, _, err := a.History(context.Background(), room, "1300000000000000000", 100)
	if err != nil || len(evs) != 1 || !evs[0].HasState || !evs[0].Pinned || !maps.Equal(evs[0].Counts, want) {
		t.Fatalf("listing: %+v %v", evs, err)
	}
}

func TestThreadEventsCarryTheirRoom(t *testing.T) {
	forum := discord.Channel{ID: forumID, GuildID: space, Name: "help", Type: typeForum,
		AvailableTags: []discord.ForumTag{{ID: "1100000000000000201", Name: "Bug"}, {ID: "1100000000000000202", Name: "Idea"}}}
	thread := discord.Channel{ID: threadID, GuildID: space, Name: "Crash on start", Type: typePublicThread, ParentID: forumID,
		AppliedTags: []string{"1100000000000000201"}}
	inThread := dmsg("1300000000000000020", typeDefault, userID, "it crashes")
	inThread.ChannelID = threadID
	f := &fakeClient{
		chans:  []discord.Channel{{ID: room, GuildID: space, Name: "general"}, forum},
		thread: map[string]discord.Channel{threadID: thread},
		events: []discord.Event{
			{Type: "THREAD_CREATE", Data: raw(t, thread)},
			{Type: "MESSAGE_CREATE", Data: raw(t, inThread)},
			{Type: "MESSAGE_REACTION_ADD", Data: raw(t, map[string]any{"message_id": "1300000000000000020", "channel_id": threadID, "guild_id": space, "user_id": userID, "emoji": map[string]any{"name": "👍"}})},
			{Type: "MESSAGE_REACTION_ADD", Data: raw(t, map[string]any{"message_id": "1300000000000000021", "channel_id": room, "guild_id": elsewhr})},
			{Type: "CHANNEL_PINS_UPDATE", Data: raw(t, map[string]any{"channel_id": room, "guild_id": space, "last_pin_timestamp": "2026-12-13T10:00:00+00:00"})},
		},
	}
	a := newAdapter(f, space, nil)
	var got []mirror.Event
	if err := a.Stream(context.Background(), func(e mirror.Event) { got = append(got, e) }, func() {}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("%d events: %+v", len(got), got)
	}
	if got[0].Kind != mirror.KindThread || got[0].Room != threadID || got[0].Parent != forumID {
		t.Fatalf("thread: %+v", got[0])
	}
	if got[1].Kind != mirror.KindMessage || got[1].Room != threadID || got[1].Parent != forumID {
		t.Fatalf("message in the thread: %+v", got[1])
	}
	if got[2].Kind != mirror.KindReact || got[2].ID != "1300000000000000020" || got[2].Parent != forumID {
		t.Fatalf("reaction: %+v", got[2])
	}
	if got[3].Kind != mirror.KindPins || got[3].Room != room || got[3].Parent != "" {
		t.Fatalf("pins: %+v", got[3])
	}
	th, err := a.Thread(context.Background(), threadID)
	if err != nil || th.Name != "Crash on start" || th.Parent != forumID || len(th.Tags) != 1 || th.Tags[0] != "Bug" {
		t.Fatalf("thread read: %+v %v", th, err)
	}
	// A forum has no messages of its own: its posts are threads.
	evs, _, done, err := a.History(context.Background(), forumID, "", 100)
	if err != nil || len(evs) != 0 || !done {
		t.Fatalf("a forum's history: %v %v %v", evs, done, err)
	}
	sp, err := a.Describe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r := sp.Rooms[1]; r.Kind != "forum" || len(r.Tags) != 2 {
		t.Fatalf("forum described as %+v", r)
	}
}

// A message in a thread the adapter has not seen is looked up, and its
// thread reported, so its room catches it up.
func TestUnknownThreadLookedUp(t *testing.T) {
	thread := discord.Channel{ID: threadID, GuildID: space, Name: "old thread", Type: typePublicThread, ParentID: room}
	inThread := dmsg("1300000000000000030", typeDefault, userID, "late")
	inThread.ChannelID = threadID
	f := &fakeClient{
		thread: map[string]discord.Channel{threadID: thread},
		events: []discord.Event{{Type: "MESSAGE_CREATE", Data: raw(t, inThread)}},
	}
	a := newAdapter(f, space, nil)
	got := make(chan mirror.Event, 4)
	if err := a.Stream(context.Background(), func(e mirror.Event) { got <- e }, func() {}); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-got:
		if e.Kind != mirror.KindThread || e.Room != threadID || e.Parent != room {
			t.Fatalf("got %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the thread was not looked up")
	}
}
