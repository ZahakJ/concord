package discordnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/discord"
	"github.com/ZahakJ/concord/internal/mirror"
)

const (
	space   = "1100000000000000001"
	room    = "1100000000000000002"
	selfID  = "1100000000000000099"
	userID  = "1100000000000000050"
	elsewhr = "1100000000000000777"
)

type fakeClient struct {
	msgs     []discord.Message
	events   []discord.Event
	roles    []discord.Role
	rolesErr error
	chans    []discord.Channel
	one      map[string]error // Message: the error for an id; absent, the message
	pinned   []discord.Message
	active   []discord.Channel
	reacts   []discord.Reaction // on what Message answers
	thread   map[string]discord.Channel
	// The bot: its display name, avatar hash and About me.
	botName, botAvatar, about string
	heard                     time.Time
}

func (f *fakeClient) Message(_ context.Context, ch, id string) (*discord.Message, error) {
	if err, ok := f.one[id]; ok {
		return nil, err
	}
	m := dmsg(id, 0, userID, "here")
	m.ChannelID = ch
	m.Reactions = f.reacts
	return &m, nil
}
func (f *fakeClient) GuildRoles(context.Context, string) ([]discord.Role, error) {
	return f.roles, f.rolesErr
}

func (f *fakeClient) GatewayHeard() time.Time { return f.heard }

func (f *fakeClient) Me(context.Context) (*discord.User, error) {
	return &discord.User{ID: selfID, Username: "bridge", GlobalName: f.botName, Avatar: f.botAvatar, Bot: true}, nil
}

func (f *fakeClient) MyApplication(context.Context) (*discord.Application, error) {
	return &discord.Application{ID: "1100000000000000009", Name: "Concord Bridge", Description: f.about}, nil
}
func (f *fakeClient) Guild(context.Context, string) (*discord.Guild, error) {
	return &discord.Guild{ID: space, Name: "Benzene"}, nil
}
func (f *fakeClient) GuildChannels(context.Context, string) ([]discord.Channel, error) {
	if f.chans != nil {
		return f.chans, nil
	}
	return []discord.Channel{{ID: room, GuildID: space, Name: "general"}}, nil
}
func (f *fakeClient) Channel(_ context.Context, id string) (*discord.Channel, error) {
	if c, ok := f.thread[id]; ok {
		return &c, nil
	}
	return &discord.Channel{ID: id, GuildID: space, LastMessage: "1300000000000000009"}, nil
}
func (f *fakeClient) Pins(context.Context, string) ([]discord.Message, error) { return f.pinned, nil }
func (f *fakeClient) ActiveThreads(context.Context, string) ([]discord.Channel, error) {
	return f.active, nil
}
func (f *fakeClient) ArchivedThreads(context.Context, string, string) ([]discord.Channel, bool, error) {
	return nil, false, nil
}
func (f *fakeClient) Messages(context.Context, string, string, int) ([]discord.Message, error) {
	return f.msgs, nil
}
func (f *fakeClient) Stream(ctx context.Context, _ discord.Intents, sink func(discord.Event), gap func()) error {
	for _, e := range f.events {
		sink(e)
	}
	return nil
}

func dmsg(id string, typ int, author string, content string) discord.Message {
	return discord.Message{ID: id, ChannelID: room, GuildID: space, Type: typ, Content: content,
		Author: discord.User{ID: author, Username: "malik", GlobalName: "Malik"}, Timestamp: "2026-12-13T10:00:00.000000+00:00"}
}

func raw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestStreamConverts(t *testing.T) {
	reply := dmsg("1300000000000000003", typeReply, userID, "yes")
	reply.Reference = &discord.MessageReference{MessageID: "1300000000000000001", ChannelID: room, GuildID: space}
	join := dmsg("1300000000000000004", 7, userID, "")
	own := dmsg("1300000000000000005", typeDefault, selfID, "mine")
	other := dmsg("1300000000000000006", typeDefault, userID, "elsewhere")
	other.GuildID = elsewhr
	body := dmsg("1300000000000000002", typeDefault, userID, "hi <@"+selfID+"> in <#"+room+"> <:benzene:1100000000000000123> <t:1797120400:f> <@&1100000000000000444> <@1100000000000000555>")
	body.Mentions = []discord.User{{ID: selfID, Username: "bridge"}}
	att := discord.Attachment{ID: "1100000000000000888", Filename: "a.png", URL: "https://cdn.discordapp.com/a.png"}
	body.Attachments = []discord.Attachment{att, att}
	content := "edited"
	f := &fakeClient{events: []discord.Event{
		{Type: "MESSAGE_CREATE", Data: raw(t, body)},
		{Type: "MESSAGE_CREATE", Data: raw(t, reply)},
		{Type: "MESSAGE_CREATE", Data: raw(t, join)},
		{Type: "MESSAGE_CREATE", Data: raw(t, own)},
		{Type: "MESSAGE_CREATE", Data: raw(t, other)},
		{Type: "MESSAGE_CREATE", Data: json.RawMessage(`{"id":"x"}`)},
		{Type: "MESSAGE_UPDATE", Data: raw(t, discord.MessageUpdate{ID: "1300000000000000002", ChannelID: room, GuildID: space, Content: &content, EditedTimestamp: "2026-12-13T10:05:00+00:00"})},
		{Type: "MESSAGE_UPDATE", Data: raw(t, discord.MessageUpdate{ID: "1300000000000000002", ChannelID: room, GuildID: space})}, // an embed unfurled
		{Type: "MESSAGE_DELETE", Data: raw(t, discord.MessageDelete{ID: "1300000000000000003", ChannelID: room, GuildID: space})},
		{Type: "MESSAGE_DELETE_BULK", Data: raw(t, discord.MessageDelete{IDs: []string{"1300000000000000007", "1300000000000000008"}, ChannelID: room, GuildID: space})},
		{Type: "MESSAGE_DELETE", Data: raw(t, discord.MessageDelete{ID: "1300000000000000003", ChannelID: room, GuildID: elsewhr})},
		{Type: "GUILD_CREATE", Skipped: true, GuildID: space},
		{Type: "MESSAGE_CREATE", Skipped: true, GuildID: elsewhr},
	}}
	a := newAdapter(f, space, nil)
	var got []mirror.Event
	gaps := 0
	if err := a.Stream(context.Background(), func(e mirror.Event) { got = append(got, e) }, func() { gaps++ }); err != nil {
		t.Fatal(err)
	}
	if gaps != 1 {
		t.Fatalf("%d gaps; a skipped frame of this server is one, of another none", gaps)
	}
	if len(got) != 8 {
		t.Fatalf("%d events: %+v", len(got), got)
	}
	want := "hi @bridge in #general :benzene: 13 Dec 2026 00:06 UTC @role @someone"
	if got[0].Text != want || got[0].Author.Name != "Malik" || got[0].Skip || got[0].Sent.IsZero() {
		t.Fatalf("message: %+v\nwant text %q", got[0], want)
	}
	if len(got[0].Files) != 2 || got[0].Files[0].URL != "https://cdn.discordapp.com/a.png" || got[0].Files[0].Name != "a.png" {
		t.Fatalf("files: %+v", got[0].Files)
	}
	if got[1].ReplyTo != "1300000000000000001" || got[1].Skip {
		t.Fatalf("reply: %+v", got[1])
	}
	if !got[2].Skip || !got[3].Skip {
		t.Fatal("a join notice or the bridge's own message is carried")
	}
	if got[4].Kind != mirror.KindEdit || got[4].Text != "edited" || got[4].Edited.IsZero() {
		t.Fatalf("edit: %+v", got[4])
	}
	for i, id := range []string{"1300000000000000003", "1300000000000000007", "1300000000000000008"} {
		if e := got[5+i]; e.Kind != mirror.KindDelete || e.ID != id || e.Room != room {
			t.Fatalf("delete %d: %+v", i, e)
		}
	}
}

func TestHistoryRefusesWhatWasNotAsked(t *testing.T) {
	f := &fakeClient{msgs: []discord.Message{dmsg("1300000000000000002", 0, userID, "a"), dmsg("1300000000000000003", 0, userID, "b")}}
	a := newAdapter(f, space, nil)
	evs, next, done, err := a.History(context.Background(), room, "1300000000000000001", 100)
	if err != nil || len(evs) != 2 || next != "1300000000000000003" || !done {
		t.Fatalf("%v %v %v %v", evs, next, done, err)
	}
	if _, _, _, err := a.History(context.Background(), room, "1300000000000000002", 100); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("a message at the cursor was taken: %v", err)
	}
	f.msgs[0].ChannelID = "1100000000000000003"
	if _, _, _, err := a.History(context.Background(), room, "1300000000000000001", 100); err == nil {
		t.Fatal("a message of another channel was taken")
	}
}

func TestCompare(t *testing.T) {
	for _, c := range []struct {
		a, b mirror.Cursor
		want int
	}{{"", "1", -1}, {"9", "10", -1}, {"10", "9", 1}, {"123", "123", 0}, {"124", "123", 1}} {
		if got := Compare(c.a, c.b); (got > 0) != (c.want > 0) || (got < 0) != (c.want < 0) {
			t.Fatalf("Compare(%q, %q) = %d", c.a, c.b, got)
		}
	}
}

// Attachments are fetched by the token-free client, from Discord's file
// hosts only: an attachment URL naming the API host is refused.
func TestFetchOnlyFromFileHosts(t *testing.T) {
	a := newAdapter(&fakeClient{}, space, nil)
	for _, u := range []string{"https://discord.com/api/v10/users/@me", "http://cdn.discordapp.com/a.png", "https://cdn.discordapp.com.evil.example/a.png"} {
		if _, err := a.Fetch(context.Background(), mirror.MediaRef{URL: u}, io.Discard, 1); !errors.Is(err, mirror.ErrHostRefused) {
			t.Fatalf("%s: %v", u, err)
		}
	}
}

// TestCursorAtAgreesWithTheImport: the bridge starts a room named without
// an archive at CursorAt(since), and an import beside it stops at the same
// id (app.discordIDAt, whose test holds the same number).
func TestCursorAtAgreesWithTheImport(t *testing.T) {
	if got := CursorAt(time.Unix(1797120400, 0)); got != "1581462323199999999" {
		t.Fatalf("CursorAt = %s", got)
	}
	// A message in that very millisecond is after it; one a millisecond
	// before is not.
	at := uint64(1797120400000-discordEpoch) << 22
	if Compare(mirror.Cursor(fmt.Sprint(at)), CursorAt(time.Unix(1797120400, 0))) <= 0 ||
		Compare(mirror.Cursor(fmt.Sprint(at-1<<22)), CursorAt(time.Unix(1797120400, 0))) > 0 {
		t.Fatal("CursorAt does not split the millisecond")
	}
	if CursorAt(time.Unix(0, 0)) != "0" {
		t.Fatal("before Discord's epoch")
	}
}

func TestRoomKindsAndPrivacy(t *testing.T) {
	const space = "1101234567890123456"
	for typ, want := range map[int]string{0: "text", 2: "", 4: "", 5: "announcement", 11: "", 15: "forum"} {
		if got := roomKind(typ); got != want {
			t.Fatalf("type %d: %q, want %q", typ, got, want)
		}
	}
	const view = 1024
	open := discord.Channel{ID: "1", Overwrites: []discord.Overwrite{{ID: space, Type: 0, Allow: "1024", Deny: "0"}}}
	closed := discord.Channel{ID: "2", Overwrites: []discord.Overwrite{{ID: space, Type: 0, Allow: "0", Deny: "1024"}}}
	roleOnly := discord.Channel{ID: "3", Overwrites: []discord.Overwrite{{ID: "99", Type: 0, Allow: "0", Deny: "1024"}}}
	plain := discord.Channel{ID: "4"}
	if private(open, space, view, true) || !private(closed, space, view, true) || private(roleOnly, space, view, true) ||
		private(plain, space, view, true) {
		t.Fatal("privacy read wrong on a server where everyone sees by default")
	}
	// A server that hides everything from everyone: only a channel that
	// opens itself to everyone is public.
	if !private(plain, space, 0, true) || !private(roleOnly, space, 0, true) || private(open, space, 0, true) {
		t.Fatal("privacy read wrong on a server where everyone sees nothing by default")
	}
	if private(plain, space, 1<<3, true) {
		t.Fatal("an everyone role with Administrator sees everything")
	}
	if !private(plain, space, view, false) {
		t.Fatal("with the base unknown a channel must count as private")
	}
}
