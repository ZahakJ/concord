package app

import (
	"context"
	"testing"

	"github.com/ZahakJ/concord/internal/domain"
)

// A channel a person makes says so in itself; one made to hold an import or
// a mirror does not, since its history is older than "created this channel
// · Today" would say.
func TestChannelMadeForHistoryPostsNoCreatedLine(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a service")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	g, err := s.CreateGuild("g")
	if err != nil {
		t.Fatal(err)
	}
	made, err := s.CreateChannel(g.ID, "made", "", "")
	if err != nil {
		t.Fatal(err)
	}
	held, err := s.createChannelWithID(g.ID, domain.NewID(), "archive", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	count := func(ch string) int {
		ms, err := s.store.Messages(ch, 0)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, m := range ms {
			if m.Kind == "system" && m.Content == "created this channel" {
				n++
			}
		}
		return n
	}
	if count(made.ID) != 1 {
		t.Fatal("a channel a person made does not say so")
	}
	if count(held.ID) != 0 {
		t.Fatal("a channel made for history posted the created line")
	}
}
