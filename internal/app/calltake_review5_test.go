package app

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"
)

func takeCounter(s *Service) *atomic.Int32 {
	var n atomic.Int32
	s.OnVoicePresence(func(from, fingerprint, channelID, action, target, dest string) {
		if action == "take" {
			n.Add(1)
		}
	})
	return &n
}

// A guild member who is not one of our devices sends call_take in a guild we
// share, naming itself or us: nothing is raised.
func TestReview5GuildMemberCannotTake(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("network")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	b := startService(t, ctx)
	g, err := a.CreateGuild("take-forged")
	if err != nil {
		t.Fatal(err)
	}
	ch := g.Channels[0].ID
	code, _ := a.InviteCode(g.ID)
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	waitMembers(t, 20*time.Second, 2, a, b)
	if err := a.JoinVoice(ch); err != nil {
		t.Fatal(err)
	}
	n := takeCounter(a)
	group := rhGroup(a, g.ID)
	for _, dev := range []string{b.PeerID(), a.PeerID(), ""} {
		raw, _ := json.Marshal(guildMeta{Type: "call_take", ChannelID: ch, Device: dev, At: time.Now().UnixMilli()})
		ct, err := b.mls.Encrypt(ctx, group, raw)
		if err != nil {
			t.Fatal(err)
		}
		a.receiveGuildMeta(g.ID, group, ct)
	}
	time.Sleep(500 * time.Millisecond)
	if n.Load() != 0 {
		t.Fatalf("BUG: a guild member's call_take was raised %d times", n.Load())
	}
}

// Our own device sends call_take outside Notes (a shared guild): refused. And
// the same Notes frame delivered twice is raised once.
func TestReview5OwnDeviceOnlyOverNotesAndNoReplay(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("network")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := testRendezvous(t, ctx)
	desk, phone, ch, _ := linkedPair(t, ctx, t.TempDir(), t.TempDir(), boot)
	shared, _ := desk.channelGuild(ch)
	var notesID string
	var notesGroup []byte
	waitUntil(t, 60*time.Second, func() bool {
		d, ok1 := desk.findNotesDM()
		p, ok2 := phone.findNotesDM()
		if !ok1 || !ok2 || d.ID != p.ID || memberCount(desk, d.ID) != 2 {
			return false
		}
		notesID, notesGroup = d.ID, d.GroupID
		return true
	}, "no shared Notes")
	// A voice channel is needed; use whatever JoinVoice accepts.
	if err := desk.JoinVoice(ch); err != nil {
		t.Skipf("JoinVoice: %v", err)
	}
	n := takeCounter(desk)
	enc := func(group []byte) []byte {
		raw, _ := json.Marshal(guildMeta{Type: "call_take", ChannelID: ch, Device: phone.PeerID(), At: time.Now().UnixMilli()})
		ct, err := phone.mls.Encrypt(ctx, group, raw)
		if err != nil {
			t.Fatal(err)
		}
		return ct
	}
	sg := rhGroup(desk, shared)
	desk.receiveGuildMeta(shared, sg, enc(sg))
	if n.Load() != 0 {
		t.Errorf("BUG: call_take outside Notes was raised")
	}
	// The taking device is in the call: it joins before it asks.
	desk.noteVoiceRoom(phone.host.PeerID(), ch, "join")
	ct := enc(notesGroup)
	desk.receiveGuildMeta(notesID, notesGroup, ct)
	if n.Load() != 1 {
		t.Fatalf("setup: Notes take raised %d", n.Load())
	}
	desk.receiveGuildMeta(notesID, notesGroup, ct)
	if n.Load() != 1 {
		t.Errorf("replay: the same Notes frame was raised again (%d)", n.Load())
	}
}
