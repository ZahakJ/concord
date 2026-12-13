package app

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// controlPair is two members of one guild, both in its first channel's call,
// with B already listing A on the voice topic: the moment a call control
// sent by B used to be lost, while the two were still forming the topic's
// mesh. heard returns every voice-topic action A has heard from B, in order.
func controlPair(t *testing.T, ctx context.Context) (a, b *Service, channel string, heard func() []string) {
	t.Helper()
	a = startService(t, ctx)
	b = startService(t, ctx)
	g, err := a.CreateGuild("call-control")
	if err != nil {
		t.Fatal(err)
	}
	channel = g.Channels[0].ID
	code, _ := a.InviteCode(g.ID)
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	waitMembers(t, 20*time.Second, 2, a, b)
	var mu sync.Mutex
	var got []string
	bID := b.PeerID()
	a.OnVoicePresence(func(from, fingerprint, ch, action, target, dest string) {
		if from != bID || ch != channel || action == "join" {
			return
		}
		mu.Lock()
		got = append(got, action)
		mu.Unlock()
	})
	if err := a.JoinVoice(channel); err != nil {
		t.Fatal(err)
	}
	if err := b.JoinVoice(channel); err != nil {
		t.Fatal(err)
	}
	groupID, err := b.groupForChannel(channel)
	if err != nil {
		t.Fatal(err)
	}
	topic := domain.VoiceTopicID(groupID, channel)
	aID := a.host.PeerID()
	waitUntil(t, 20*time.Second, func() bool { return slices.Contains(b.ps.TopicPeers(topic), aID) },
		"B never saw A on the voice topic")
	return a, b, channel, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), got...)
	}
}

// A knock, an admit, a moderator's disconnect or move, a lock: each is said
// once, by one press, and gossip does not promise to deliver a single publish
// made while the topic's mesh is still forming. The take test showed it: B's
// repeating heartbeats arrived, its one-off messages did not. A knock lost
// that way leaves somebody outside a locked call with nobody told. Each must
// arrive, and arrive once.
func TestCallControlSurvivesTheMeshForming(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping networked voice test in -short mode")
	}
	for _, c := range []struct{ action, target, dest string }{
		{"knock", "", ""},
		{"admit", "FPR-KNOCKER", ""},
		{"disconnect", "FPR-SOMEONE", ""},
		{"move", "FPR-SOMEONE", "other-channel"},
		{"lock", "", ""},
		{"invite", "FPR-INVITEE", ""},
	} {
		t.Run(c.action, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			_, b, channel, heard := controlPair(t, ctx)
			if err := b.PublishCallControl(channel, c.action, c.target, c.dest); err != nil {
				t.Fatal(err)
			}
			waitUntil(t, 10*time.Second, func() bool { return slices.Contains(heard(), c.action) },
				"a single "+c.action+" never arrived")
			// Whatever repeats it took to get through, the page hears it once.
			time.Sleep(6 * time.Second)
			n := 0
			for _, got := range heard() {
				if got == c.action {
					n++
				}
			}
			if n != 1 {
				t.Fatalf("A heard the %s %d times: %v", c.action, n, heard())
			}
		})
	}
}

// A lock and then an unlock: the unlock is the last word, whatever repeats
// the lock needed, and however gossip orders them.
func TestCallControlUnlockSupersedesTheLock(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping networked voice test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, b, channel, heard := controlPair(t, ctx)
	if err := b.PublishCallControl(channel, "lock", "", ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if err := b.PublishCallControl(channel, "unlock", "", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, func() bool { return slices.Contains(heard(), "unlock") }, "the unlock never arrived")
	time.Sleep(6 * time.Second)
	got := heard()
	if got[len(got)-1] != "unlock" {
		t.Fatalf("the last word A heard was %q, not the unlock: %v", got[len(got)-1], got)
	}
}
