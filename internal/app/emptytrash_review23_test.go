package app

import (
	"context"
	"testing"
	"time"
)

// Review 23. EmptyTrash with a guild this device does not know, or a guild
// with no channels left, used to pass the store an empty channel list, which
// the store reads as every channel: the whole device's trash went.
func TestEmptyTrashNeverTakesAnUnknownGuildForTheDevice(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	g, err := s.CreateGuild("Kept")
	if err != nil {
		t.Fatal(err)
	}
	ch := g.Channels[0].ID
	m, err := s.SendMessage(ch, "still revealable", "", "")
	if err != nil {
		t.Fatal(err)
	}
	// A fresh service clears deleted bodies once, in the background, after
	// the blob index backfill; a mark made before that lands loses its text.
	// Wait for it, so the setup is what the test says.
	for deadline := time.Now().Add(10 * time.Second); ; {
		if v, _ := s.store.GetSetting(deletedBodiesClearedKey); v != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("setup: the one-time clear of deleted bodies never ran")
		}
		time.Sleep(time.Millisecond)
	}
	// As a moderator's device holds a deleted message: marked, text kept
	// for reveal until the trash is emptied.
	if _, _, err := s.store.MarkDeleted(m.ID, m.Sender, true); err != nil {
		t.Fatal(err)
	}
	held := func() bool {
		text, err := s.RevealDeleted(ch, m.ID)
		return err == nil && text != ""
	}
	if !held() {
		t.Fatal("setup: the deleted message's text is not kept for reveal")
	}

	if n, err := s.EmptyTrash("0123456789abcdef0123456789abcdef"); err == nil {
		t.Fatalf("an unknown guild was taken (%d emptied)", n)
	}
	if !held() {
		t.Fatal("EmptyTrash for an unknown guild emptied another guild's trash")
	}

	bare, err := s.CreateGuild("Bare")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range bare.Channels {
		if err := s.DeleteChannel(bare.ID, c.ID); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := s.EmptyTrash(bare.ID); err != nil || n != 0 {
		t.Fatalf("a guild with no channels: %d %v", n, err)
	}
	if !held() {
		t.Fatal("EmptyTrash for a guild with no channels emptied another guild's trash")
	}

	if _, err := s.EmptyTrash(g.ID); err != nil {
		t.Fatal(err)
	}
	if held() {
		t.Fatal("EmptyTrash for the guild itself kept the text")
	}
}
