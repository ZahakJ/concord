package discordnet

import (
	"testing"

	"github.com/ZahakJ/concord/internal/discord"
)

// An author's picture is where Discord's CDN keeps it, as the server shows
// it, and nothing that is not an id or a hash of the right shape gets into
// the URL.
func TestAuthorPicture(t *testing.T) {
	a := newAdapter(&fakeClient{}, space, nil)
	const h = "0123456789abcdef0123456789abcdef"
	cases := []struct {
		name string
		m    discord.Message
		want string
	}{
		{"account picture", discord.Message{Author: discord.User{ID: userID, Avatar: h}},
			"https://cdn.discordapp.com/avatars/" + userID + "/" + h + ".png?size=64"},
		{"animated: its still PNG", discord.Message{Author: discord.User{ID: userID, Avatar: "a_" + h}},
			"https://cdn.discordapp.com/avatars/" + userID + "/a_" + h + ".png?size=64"},
		{"the server profile's over the account's",
			discord.Message{Author: discord.User{ID: userID, Avatar: h}, Member: &discord.Member{Avatar: "fedcba9876543210fedcba9876543210"}},
			"https://cdn.discordapp.com/guilds/" + space + "/users/" + userID + "/avatars/fedcba9876543210fedcba9876543210.png?size=64"},
		{"no picture, migrated name: Discord's default by id",
			discord.Message{Author: discord.User{ID: userID, Discriminator: "0"}},
			"https://cdn.discordapp.com/embed/avatars/" + defaultIx(userID) + ".png"},
		{"no picture, legacy name: by discriminator",
			discord.Message{Author: discord.User{ID: userID, Discriminator: "1337"}},
			"https://cdn.discordapp.com/embed/avatars/2.png"},
		{"a hash of the wrong shape is not put in a URL",
			discord.Message{Author: discord.User{ID: userID, Avatar: "../../x?y=" + h[:20], Discriminator: "0001"}},
			"https://cdn.discordapp.com/embed/avatars/1.png"},
		{"no id, no picture", discord.Message{Author: discord.User{ID: "x/y", Avatar: h}}, ""},
	}
	for _, c := range cases {
		if got := a.picture(&c.m); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// The event carries it.
	m := discord.Message{ID: "1100000000000000300", ChannelID: room, Author: discord.User{ID: userID, Username: "malik", Avatar: h}, Timestamp: "2026-12-15T01:02:10.59Z"}
	if e := a.event(&m, selfID); e.Author.Picture != cases[0].want {
		t.Fatalf("event picture %q", e.Author.Picture)
	}
}

func defaultIx(id string) string {
	var v uint64
	for _, c := range id {
		v = v*10 + uint64(c-'0')
	}
	return string(rune('0' + (v>>22)%6))
}
