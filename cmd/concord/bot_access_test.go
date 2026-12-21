package main

import (
	"testing"

	"github.com/ZahakJ/concord/internal/domain"
)

// hidingService is the fake with channel access: the channels named in hidden
// are restricted ones this bot may not see.
type hidingService struct {
	*fakeService
	hidden map[string]bool
}

func (h hidingService) ChannelAccessFlags(_, channelID string) (bool, bool, bool) {
	return h.hidden[channelID], !h.hidden[channelID], true
}

// A restricted channel the bot is excluded from is absent from everything the
// bot can name: list, lookups, and the service's own guilds are untouched.
func TestBotDoesNotSeeExcludedChannels(t *testing.T) {
	f := &fakeService{guilds: []domain.Guild{{
		ID: "g1", Name: "Workshop",
		Channels: []domain.Channel{{ID: "c1", Name: "general"}, {ID: "c2", Name: "staff"}},
	}}}
	b := newBot(hidingService{fakeService: f, hidden: map[string]bool{"c2": true}})
	gs := b.guilds()
	if len(gs) != 1 || len(gs[0].Channels) != 1 || gs[0].Channels[0].ID != "c1" {
		t.Fatalf("bot sees %+v", gs)
	}
	if len(f.guilds[0].Channels) != 2 {
		t.Fatal("filtering changed the service's own guild")
	}
	if _, _, err := resolveChannel(b.guilds(), "#staff"); err == nil {
		t.Fatal("the bot resolved a channel it may not see")
	}
	if _, _, err := resolveChannel(b.guilds(), "c2"); err == nil {
		t.Fatal("the bot resolved a hidden channel by id")
	}
	for _, v := range b.guildViews(b.guilds()) {
		for _, c := range v.Channels {
			if c.ID == "c2" {
				t.Fatal("list names a channel the bot may not see")
			}
		}
	}
}
