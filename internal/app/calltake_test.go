package app

import (
	"context"
	"encoding/json"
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
	// Gossip does not promise to deliver one publish made while the two
	// nodes are still forming the topic's mesh. In the runs that failed, A
	// heard every one of B's presence heartbeats, which repeat, and never
	// the single take and state published once B listed A on the topic. So
	// this repeats too, a take and then a state, until a state arrives;
	// every take sent before it had the same chance to get through.
	stateSeen := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return state
	}
	for deadline := time.Now().Add(20 * time.Second); !stateSeen(); {
		if time.Now().After(deadline) {
			t.Fatal("no state announcement ever arrived")
		}
		for _, act := range []string{"take", "state"} {
			payload, _ := json.Marshal(voiceAnnounce{ChannelID: channel, Action: act, Target: "00"})
			if err := b.ps.Publish(ctx, topic, payload); err != nil {
				t.Fatal(err)
			}
		}
		for wait := time.Now().Add(500 * time.Millisecond); time.Now().Before(wait) && !stateSeen(); {
			time.Sleep(20 * time.Millisecond)
		}
	}
	time.Sleep(time.Second) // gossip does not promise order
	mu.Lock()
	defer mu.Unlock()
	if take {
		t.Fatal("a take published on the voice topic reached the page")
	}
}
