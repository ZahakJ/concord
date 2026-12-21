package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// groupFake is a service that can tell a group DM from a one-to-one one, as
// the app does from the group's membership.
type groupFake struct {
	*fakeService
	groups map[string]bool
}

func (g groupFake) IsGroupDM(guildID string) bool { return g.groups[guildID] }

// Every event about a message says where it happened in the same words: the
// guild's name, whether it is a direct conversation, and whether that
// conversation is a group. A named group DM carried "dm":true and the channel
// name "dm" on its messages, and its edits and deletions carried no guild name
// and no dm flag at all, so a reader could not tell a conversation of five
// people from a private one, nor an edit in it from an edit in a guild.
func TestBotEventsSayWhereTheyHappened(t *testing.T) {
	how := domain.Guild{ID: "grp", Kind: "dm", Name: "House of Wisdom", Channels: []domain.Channel{{ID: "grpc", Name: "dm"}}}
	pair := domain.Guild{ID: "pair", Kind: "dm", Name: "", Channels: []domain.Channel{{ID: "pairc", Name: "dm"}}}
	f := &fakeService{guilds: append(testGuilds()[:1], how, pair), members: map[string][]string{}}
	b := newBot(groupFake{fakeService: f, groups: map[string]bool{"grp": true}})

	drain := func() []map[string]any {
		var got []map[string]any
		for len(b.out) > 0 {
			raw, err := json.Marshal(<-b.out)
			if err != nil {
				t.Fatal(err)
			}
			var ev map[string]any
			if err := json.Unmarshal(raw, &ev); err != nil {
				t.Fatal(err)
			}
			got = append(got, ev)
		}
		return got
	}
	cases := []struct {
		channel, guild string
		dm, group      bool
	}{
		{"c1", "Tavern", false, false},
		{"grpc", "House of Wisdom", true, true},
		{"pairc", "", true, false},
	}
	// The guild list (ready, list, joined) says the same as the events.
	for _, v := range b.guildViews(b.guilds()) {
		for _, tc := range cases {
			if v.Channels[0].ID == tc.channel && (v.DM != tc.dm || v.Group != tc.group) {
				t.Errorf("list %s: dm=%v group=%v, want dm=%v group=%v", v.Name, v.DM, v.Group, tc.dm, tc.group)
			}
		}
	}
	for _, tc := range cases {
		now := time.Now()
		m := domain.Message{ID: "m-" + tc.channel, ChannelID: tc.channel, Sender: []byte("ALICE"), Name: "Alice", Content: "hi", Sent: now}
		b.onMessage(m)
		m.Reactions = map[string][]string{"👍": {"BOB"}}
		b.onMessage(m)
		m.Content, m.Edited = "hi there", true
		b.onMessage(m)
		m.Content, m.Deleted = "", true
		b.onMessage(m)
		evs := drain()
		seen := map[string]bool{}
		for _, ev := range evs {
			typ, _ := ev["type"].(string)
			seen[typ] = true
			dm, _ := ev["dm"].(bool)
			group, _ := ev["group"].(bool)
			if ev["guild"] != tc.guild || dm != tc.dm || group != tc.group {
				t.Errorf("%s in %s: guild=%v dm=%v group=%v, want guild=%q dm=%v group=%v",
					typ, tc.channel, ev["guild"], ev["dm"], ev["group"], tc.guild, tc.dm, tc.group)
			}
		}
		for _, typ := range []string{"message", "reaction", "edit", "delete"} {
			if !seen[typ] {
				t.Errorf("%s: no %s event in %v", tc.channel, typ, evs)
			}
		}
	}
}
