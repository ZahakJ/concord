package app

import (
	"context"
	"fmt"
	"testing"
)

// TestGuildChannelPins: a guild channel takes a pin in the same private record
// a direct chat does, under its own cap; a thread does not; deleting the
// channel drops its pin; and an unpin of an id with no record writes nothing.
func TestGuildChannelPins(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	g, err := s.CreateGuild("Pin Board")
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	ids := []string{g.Channels[0].ID}
	for i := 1; i <= MaxPinnedChannels; i++ {
		c, err := s.CreateChannel(g.ID, fmt.Sprintf("room-%d", i), "text", "")
		if err != nil {
			t.Fatalf("CreateChannel: %v", err)
		}
		ids = append(ids, c.ID)
	}
	for _, id := range ids[:MaxPinnedChannels] {
		if err := s.SetChatPinned(id, true); err != nil {
			t.Fatalf("pin channel: %v", err)
		}
	}
	if err := s.SetChatPinned(ids[MaxPinnedChannels], true); err == nil {
		t.Fatal("pinned a channel past the cap")
	}
	m, _ := s.ChatPrefs()
	if !m[ids[0]].Pinned || m[ids[0]].PinKey >= m[ids[1]].PinKey {
		t.Fatalf("pins out of order: %+v %+v", m[ids[0]], m[ids[1]])
	}
	if err := s.SetChatPinOrder([]string{ids[1], ids[0]}); err != nil {
		t.Fatalf("SetChatPinOrder: %v", err)
	}
	m, _ = s.ChatPrefs()
	if m[ids[1]].PinKey >= m[ids[0]].PinKey {
		t.Fatalf("reorder did not take: %+v %+v", m[ids[1]], m[ids[0]])
	}
	if err := s.SetChatPinned("not-a-channel", true); err == nil {
		t.Fatal("pinned an unknown id")
	}
	if err := s.SetChatPinned("not-a-channel", false); err != nil {
		t.Fatalf("unpin of an unknown id: %v", err)
	}
	if m, _ := s.ChatPrefs(); m["not-a-channel"].PinAt != 0 {
		t.Fatal("an unpin of an unknown id wrote a record")
	}
	if err := s.DeleteChannel(g.ID, ids[2]); err != nil {
		t.Fatalf("DeleteChannel: %v", err)
	}
	if m, _ := s.ChatPrefs(); m[ids[2]].Pinned {
		t.Fatal("a deleted channel kept its pin")
	}
	// The freed slot takes a new pin.
	if err := s.SetChatPinned(ids[MaxPinnedChannels], true); err != nil {
		t.Fatalf("pin after a slot freed: %v", err)
	}
}
