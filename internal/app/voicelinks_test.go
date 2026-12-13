package app

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// A node's presence in a voice room says the node is there, not that anybody
// is behind it: a node whose page had gone kept announcing itself, and both a
// caller and the account's other devices believed it. The heartbeat carries
// how many media connections the page reports, once a page has reported, so
// the other side can tell the two apart.
func TestVoicePresenceCarriesTheLinkCount(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping networked voice test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	b := startService(t, ctx)
	g, err := a.CreateGuild("voice-links")
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	channel := g.Channels[0].ID
	code, _ := a.InviteCode(g.ID)
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatalf("B join: %v", err)
	}
	waitMembers(t, 20*time.Second, 2, a, b)

	var mu sync.Mutex
	var dests []string // the dest slot of each of B's joins, as A heard them
	bPeerID := b.PeerID()
	a.OnVoicePresence(func(from, fingerprint, ch, action, target, dest string) {
		if from == bPeerID && ch == channel && action == "join" {
			mu.Lock()
			dests = append(dests, dest)
			mu.Unlock()
		}
	})
	heard := func(want string) func() bool {
		return func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(dests) > 0 && dests[len(dests)-1] == want
		}
	}

	// A room the node is not in takes no count.
	b.SetVoiceLinks(channel, 3)
	if err := a.JoinVoice(channel); err != nil {
		t.Fatalf("A JoinVoice: %v", err)
	}
	if err := b.JoinVoice(channel); err != nil {
		t.Fatalf("B JoinVoice: %v", err)
	}
	if !b.InVoiceRoom(channel) || b.InVoiceRoom("elsewhere") {
		t.Fatal("InVoiceRoom")
	}
	// Until a page reports, a join says nothing about links, as an older node's does.
	waitUntil(t, 15*time.Second, heard(""), "A did not hear B's plain join")
	b.SetVoiceLinks(channel, 0)
	waitUntil(t, 10*time.Second, heard("links:0"), "A did not hear that B has no connections")
	b.SetVoiceLinks(channel, 2)
	waitUntil(t, 10*time.Second, heard("links:2"), "A did not hear B's two connections")

	// The count is a peer's claim: whatever it sends, the page is handed a
	// number this node formatted, within bounds.
	groupID, err := b.groupForChannel(channel)
	if err != nil {
		t.Fatal(err)
	}
	for claim, want := range map[int]string{1 << 30: "links:999", -5: "links:0"} {
		payload, _ := json.Marshal(voiceAnnounce{ChannelID: channel, Action: "join", Links: &claim, Dest: "links:7"})
		if err := b.ps.Publish(ctx, domain.VoiceTopicID(groupID, channel), payload); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, 10*time.Second, func() bool {
			mu.Lock()
			defer mu.Unlock()
			for _, d := range dests {
				if d == want {
					return true
				}
			}
			return false
		}, "a claimed count was not bounded to "+want)
	}
	mu.Lock()
	for _, d := range dests {
		if d == "links:7" {
			t.Error("a join's own dest reached the page")
		}
	}
	mu.Unlock()

	// Leaving forgets the count: the next call starts unreported again.
	if err := b.LeaveVoice(channel); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	dests = nil
	mu.Unlock()
	if err := b.JoinVoice(channel); err != nil {
		t.Fatal(err)
	}
	// A join that says nothing about links. Announcements published before
	// the leave can still be arriving, so it is the plain join that is waited
	// for, and the last reported count that must not come with it.
	waitUntil(t, 15*time.Second, heard(""), "A did not hear B rejoin without a count")
	mu.Lock()
	for _, d := range dests {
		if d == "links:2" {
			t.Errorf("a fresh join carried the last call's count: %q", d)
		}
	}
	mu.Unlock()
}

// A page hanging up reports its link count dropping as the node leaves, and
// the "join" that count rides on went out after the "leave" often enough to
// put the node back in the other side's roster, ringing them for a call
// nobody was in. Whatever order the two land in here, the last word the
// other node hears is the leave.
func TestVoiceLeaveIsTheLastWord(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping networked voice test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	b := startService(t, ctx)
	g, err := a.CreateGuild("voice-last-word")
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	channel := g.Channels[0].ID
	code, _ := a.InviteCode(g.ID)
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatalf("B join: %v", err)
	}
	waitMembers(t, 20*time.Second, 2, a, b)

	var mu sync.Mutex
	var heard []string // B's actions, as A heard them
	bPeerID := b.PeerID()
	a.OnVoicePresence(func(from, fingerprint, ch, action, target, dest string) {
		if from == bPeerID && ch == channel {
			mu.Lock()
			heard = append(heard, action)
			mu.Unlock()
		}
	})
	last := func() string {
		mu.Lock()
		defer mu.Unlock()
		if len(heard) == 0 {
			return ""
		}
		return heard[len(heard)-1]
	}

	// A is in the room, listening on its topic, all along.
	if err := a.JoinVoice(channel); err != nil {
		t.Fatalf("A JoinVoice: %v", err)
	}
	heardNow := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), heard...)
	}
	for i := range 25 {
		if err := b.JoinVoice(channel); err != nil {
			t.Fatalf("B JoinVoice: %v", err)
		}
		waitUntil(t, 15*time.Second, func() bool { return last() == "join" }, "A did not hear B join")
		b.SetVoiceLinks(channel, 1)
		var wg sync.WaitGroup
		wg.Add(1)
		go func() { defer wg.Done(); b.SetVoiceLinks(channel, 0) }()
		_ = b.LeaveVoice(channel)
		wg.Wait()
		for deadline := time.Now().Add(10 * time.Second); last() != "leave"; time.Sleep(100 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("round %d: A did not hear B leave (heard %v)", i, heardNow())
			}
		}
		time.Sleep(300 * time.Millisecond)
		if got := last(); got != "leave" {
			t.Fatalf("round %d: A heard %q from B after its leave", i, got)
		}
	}
}
