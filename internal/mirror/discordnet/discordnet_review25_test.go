package discordnet

import (
	"context"
	"errors"
	"testing"

	"github.com/ZahakJ/concord/internal/discord"
	"github.com/ZahakJ/concord/internal/mirror"
)

// Review 25, G3: a server whose everyone role has no View Channel (members
// see channels only through a role): a staff channel there carries an allow
// for the staff role and no deny for everyone. Describe must call it
// private. Failed before the fix: private() read the channel's overwrites
// alone.
func TestReview25PrivateByTheServersBasePermissions(t *testing.T) {
	staff := discord.Channel{ID: "1100000000000000301", GuildID: space, Name: "staff", Overwrites: []discord.Overwrite{{ID: "99", Type: 0, Allow: "1024", Deny: "0"}}}
	lobby := discord.Channel{ID: "1100000000000000302", GuildID: space, Name: "lobby", Overwrites: []discord.Overwrite{{ID: space, Type: 0, Allow: "1024", Deny: "0"}}}
	f := &fakeClient{chans: []discord.Channel{staff, lobby}, roles: []discord.Role{{ID: space, Name: "@everyone", Permissions: "0"}}}
	a := newAdapter(f, space, t.Logf)
	sp, err := a.Describe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, r := range sp.Rooms {
		got[r.Name] = r.Private
	}
	if !got["staff"] || got["lobby"] {
		t.Fatalf("private: %v, want staff private and lobby not", got)
	}
	// Roles unreadable: every channel is private.
	f.rolesErr = errors.New("403")
	sp, _ = a.Describe(context.Background())
	for _, r := range sp.Rooms {
		if !r.Private {
			t.Fatalf("%s reported public with the roles unknown", r.Name)
		}
	}
}

// Review 25, G1: only Discord's "unknown message" is a delete; a bot that
// lost Read Message History gets 403 for the message, which is not.
func TestReview25GoneOnlyOnUnknownMessage(t *testing.T) {
	f := &fakeClient{one: map[string]error{
		"1300000000000000001": &discord.APIError{Status: 404, Code: 10008},
		"1300000000000000002": &discord.APIError{Status: 403, Code: 50001},
		"1300000000000000003": &discord.APIError{Status: 404, Code: 10003},
	}}
	a := newAdapter(f, space, t.Logf)
	for id, want := range map[string]bool{
		"1300000000000000001": true, "1300000000000000002": false, "1300000000000000003": false, "1300000000000000004": false,
	} {
		gone, _ := a.Gone(context.Background(), mirror.RoomID(room), id)
		if gone != want {
			t.Fatalf("%s: gone %v, want %v", id, gone, want)
		}
	}
}

// Review 46, F3: a 403 while matching archive authors is an unknown answer
// (an error), so the persona map stays incomplete and no matched author is
// appended as a lasting mirror author. A 404 is a real "no such message".
func TestReview46MessageAuthorForbiddenIsUnknown(t *testing.T) {
	f := &fakeClient{one: map[string]error{
		"1300000000000000002": &discord.APIError{Status: 403, Code: 50001},
		"1300000000000000003": &discord.APIError{Status: 404, Code: 10008},
	}}
	a := newAdapter(f, space, t.Logf)
	if _, ok, err := a.MessageAuthor(context.Background(), mirror.RoomID(room), "1300000000000000002"); ok || err == nil {
		t.Fatalf("403: ok %v err %v, want an error", ok, err)
	}
	if _, ok, err := a.MessageAuthor(context.Background(), mirror.RoomID(room), "1300000000000000003"); ok || err != nil {
		t.Fatalf("404: ok %v err %v, want not found and no error", ok, err)
	}
}
