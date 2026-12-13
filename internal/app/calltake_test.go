package app

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// A take request moves a call off this device only when it is fresh, this
// device is in that call, and the device asking is one of ours that is in the
// call too. An old one arriving again on catch-up does nothing, and neither
// does one naming a device that is not in the room or not ours.
func TestCallTakeOnlyFreshAndInTheCall(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping networked voice test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := testRendezvous(t, ctx)
	desk, phone, ch, _ := linkedPair(t, ctx, t.TempDir(), t.TempDir(), boot)
	stranger := startService(t, ctx)

	var mu sync.Mutex
	var takes []string
	desk.OnVoicePresence(func(from, fingerprint, channelID, action, target, dest string) {
		if action == "take" {
			mu.Lock()
			takes = append(takes, from+"|"+channelID+"|"+fingerprint)
			mu.Unlock()
		}
	})
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(takes)
	}
	dev := phone.PeerID()
	ms := func(d time.Duration) int64 { return int64(d / time.Millisecond) }

	desk.noteVoiceRoom(phone.host.PeerID(), ch, "join")
	desk.applyCallTake(ch, dev, time.Now().UnixMilli())
	if n := count(); n != 0 {
		t.Fatalf("a take for a call this device is not in was raised (%d)", n)
	}
	if err := desk.JoinVoice(ch); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	desk.applyCallTake(ch, dev, now-ms(2*callTakeWindow))
	desk.applyCallTake(ch, dev, now+ms(2*callTakeWindow))
	desk.applyCallTake(ch, dev, 0)
	if n := count(); n != 0 {
		t.Fatalf("a stale or future take was raised (%d)", n)
	}
	// Naming nobody, a stranger, or ourselves: nothing.
	for _, d := range []string{"", "not-a-peer", stranger.PeerID(), desk.PeerID()} {
		desk.applyCallTake(ch, d, time.Now().UnixMilli())
	}
	if n := count(); n != 0 {
		t.Fatalf("a take naming no device of ours was raised (%d)", n)
	}
	// One of ours, but not in the room.
	desk.noteVoiceRoom(phone.host.PeerID(), ch, "leave")
	desk.applyCallTake(ch, dev, time.Now().UnixMilli())
	if n := count(); n != 0 {
		t.Fatalf("a take from a device not in the call was raised (%d)", n)
	}
	desk.noteVoiceRoom(phone.host.PeerID(), ch, "join")
	desk.applyCallTake(ch, dev, time.Now().UnixMilli())
	if n := count(); n != 1 {
		t.Fatalf("a fresh take from our device in the call raised %d", n)
	}
	mu.Lock()
	got := takes[0]
	mu.Unlock()
	if got != dev+"|"+ch+"|"+desk.Fingerprint() {
		t.Fatalf("take raised as %q", got)
	}
}

// "take" is never accepted off the voice topic: anybody in the guild can
// publish there, and it would hang a member up.
func TestTakeOffTheVoiceTopicIsDropped(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping networked voice test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	b := startService(t, ctx)
	g, err := a.CreateGuild("take-topic")
	if err != nil {
		t.Fatal(err)
	}
	channel := g.Channels[0].ID
	code, _ := a.InviteCode(g.ID)
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	waitMembers(t, 20*time.Second, 2, a, b)
	if err := a.JoinVoice(channel); err != nil {
		t.Fatal(err)
	}
	if err := b.JoinVoice(channel); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var take, state bool
	a.OnVoicePresence(func(from, fingerprint, ch, action, target, dest string) {
		mu.Lock()
		defer mu.Unlock()
		switch action {
		case "take":
			take = true
		case "state":
			state = true
		}
	})
	groupID, err := b.groupForChannel(channel)
	if err != nil {
		t.Fatal(err)
	}
	topic := domain.VoiceTopicID(groupID, channel)
	// A publish reaches only the peers B already knows are on the topic, and
	// right after the two joins A's subscription may not have reached B yet:
	// both announcements were then lost and "state" never came.
	aID := a.host.PeerID()
	waitUntil(t, 20*time.Second, func() bool { return slices.Contains(b.ps.TopicPeers(topic), aID) },
		"B never saw A on the voice topic")
	for _, act := range []string{"take", "state"} {
		payload, _ := json.Marshal(voiceAnnounce{ChannelID: channel, Action: act, Target: "00"})
		if err := b.ps.Publish(ctx, topic, payload); err != nil {
			t.Fatal(err)
		}
	}
	waitUntil(t, 20*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return state
	}, "the state announcement after it never arrived")
	time.Sleep(time.Second) // gossip does not promise order
	mu.Lock()
	defer mu.Unlock()
	if take {
		t.Fatal("a take published on the voice topic reached the page")
	}
}
