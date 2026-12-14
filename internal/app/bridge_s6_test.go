package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// A member's row dated before the room was named was let through a
// mirror-only room: the date is the sender's to choose, so a modified
// client could slip a row into the channel's past. The room now takes
// posted rows from the bridge and the owner only, whatever their date, as
// an announcement channel and a closed post do; what a device held before
// the room was named stays in its store.
func TestBackdatedRowRefusedInMirrorRoom(t *testing.T) {
	if testing.Short() {
		t.Skip("networked")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, c := startService(t, ctx), startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b, c)
	general := theGuild(t, a).Channels[0].ID

	// Said before the mirror, and held by the owner's device.
	before, err := c.SendMessage(general, "said before the mirror", "", "")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool { _, ok, _ := a.store.MessageByID(before.ID); return ok }, "the owner to hold the early row")

	if _, err := a.SetBridgePolicy(g.ID, BridgePolicyInput{
		Bridge: b.Fingerprint(), Net: "discord", Space: mgSpace, SpaceName: "Benzene", State: "on", Auto: "ask",
		Rooms: []BridgeRoom{{Channel: general, Remote: mgRemote, Mode: "mirror", Since: time.Now().Unix()}},
	}); err != nil {
		t.Fatal(err)
	}
	m := domain.Message{ID: domain.NewID(), ChannelID: general, Sender: c.PublicKey(), Content: "backdated", Sent: time.Now().Add(-24 * time.Hour).UTC()}
	m.Sig = c.signMessage(m)
	a.deliverMessage(g.ID, m, c.myCredential, nil, false)
	if _, ok, _ := a.store.MessageByID(m.ID); ok {
		t.Fatal("a member's row dated before the room was named got into the mirror-only room")
	}
	if _, ok, _ := a.store.MessageByID(before.ID); !ok {
		t.Fatal("the row held before the room was named is gone")
	}
}

// The daily bound on automatic additions is kept in the store: a restart
// does not hand the bridge a fresh five.
func TestAutoAdoptCapSurvivesRestart(t *testing.T) {
	s := importTestService(t)
	day := "2026-12-14"
	if n := s.autoAdoptUsed(mgGuild, day); n != 0 {
		t.Fatalf("fresh: %d", n)
	}
	s.noteAutoAdopted(mgGuild, day, 3)
	s.noteAutoAdopted(mgGuild, day, 2)
	// The app starts again on the same data: nothing of the process is left.
	again := &Service{store: s.store, id: s.id}
	if n := again.autoAdoptUsed(mgGuild, day); n != 5 {
		t.Fatalf("after a restart: %d used, want 5", n)
	}
	if n := again.autoAdoptUsed(mgGuild, "2026-12-15"); n != 0 {
		t.Fatalf("the next day: %d used, want 0", n)
	}
	if n := again.autoAdoptUsed("fedcba9876543210fedcba9876543210", day); n != 0 {
		t.Fatalf("another guild: %d", n)
	}
}

// A tally is honoured only from the bridge in force, only on a message it
// sent, newer than the one held, and inside the caps (3.4).
func TestTallyOnlyFromBridgeOnOwnMessage(t *testing.T) {
	if testing.Short() {
		t.Skip("networked")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, c := startService(t, ctx), startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b, c)
	general := theGuild(t, a).Channels[0].ID
	if _, err := a.SetBridgePolicy(g.ID, BridgePolicyInput{
		Bridge: b.Fingerprint(), Net: "discord", Space: mgSpace, SpaceName: "Benzene", State: "on", Auto: "ask",
		Rooms: []BridgeRoom{{Channel: general, Remote: mgRemote, Mode: "mirror", Since: time.Now().Add(-time.Hour).Unix()}},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool { return b.bridgePolicy(g.ID, "discord") != nil && c.bridgePolicy(g.ID, "discord") != nil }, "the policy")
	in := goodOrigin()
	mm, err := b.SendMirrored(general, "from discord", "s6-tally-1", in)
	if err != nil {
		t.Fatal(err)
	}
	owners, err := a.SendMessage(general, "the owner's own", "", "")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool {
		_, x, _ := c.store.MessageByID(mm.ID)
		_, y, _ := c.store.MessageByID(owners.ID)
		return x && y
	}, "the member to hold both rows")
	drawn := func(s *Service, id string) (map[string]int, bool) {
		m, ok, _ := s.store.MessageByID(id)
		if !ok {
			return nil, false
		}
		v := s.MirrorOf(m)
		if v == nil {
			return nil, m.Pinned
		}
		return v.Tally, m.Pinned
	}

	if err := b.SendMirrorTally(general, mm.ID, MirrorTally{Counts: map[string]int{"👍": 4, ":benzene:": 20000}, Pin: true}, "t1"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool { got, pin := drawn(c, mm.ID); return got["👍"] == 4 && pin }, "the member to draw the tally and the pin")
	if got, _ := drawn(c, mm.ID); got[":benzene:"] != maxTallyCount {
		t.Fatalf("a count past the cap: %v", got)
	}
	// The bridge may not tally another's message, here or by a forged frame.
	if err := b.SendMirrorTally(general, owners.ID, MirrorTally{Counts: map[string]int{"👍": 9}}, "t2"); err == nil {
		t.Fatal("the bridge tallied the owner's message")
	}
	forge := func(from *Service, target string, counts map[string]int, at time.Time) {
		body, _ := json.Marshal(MirrorTally{Counts: counts})
		m := domain.Message{ID: domain.NewID(), ChannelID: general, Sender: from.PublicKey(), Kind: "tally", ReplyTo: target, Content: string(body), Sent: at.UTC()}
		m.Sig = from.signMessage(m)
		c.deliverMessage(g.ID, m, from.myCredential, nil, false)
	}
	forge(b, owners.ID, map[string]int{"👍": 9}, time.Now().Add(time.Minute))
	if got, _ := drawn(c, owners.ID); got != nil {
		t.Fatalf("a tally on the owner's message was drawn: %v", got)
	}
	// A member forges one on the bridge's message.
	forge(c, mm.ID, map[string]int{"👍": 999}, time.Now().Add(time.Minute))
	forge(a, mm.ID, map[string]int{"👍": 999}, time.Now().Add(time.Minute))
	// An older tally from the bridge changes nothing.
	forge(b, mm.ID, map[string]int{"👍": 1}, time.Now().Add(-time.Hour))
	// More emoji than a tally carries: refused whole.
	many := map[string]int{}
	for i := range maxTallyEmoji + 1 {
		many[fmt.Sprintf(":e%d:", i)] = 1
	}
	forge(b, mm.ID, many, time.Now().Add(time.Minute))
	if got, _ := drawn(c, mm.ID); got["👍"] != 4 || len(got) != 2 {
		t.Fatalf("drawn %v after forged, stale and oversized tallies; want the bridge's first", got)
	}
	// An unpin from the bridge is honoured.
	if err := b.SendMirrorTally(general, mm.ID, MirrorTally{Counts: map[string]int{"👍": 5}}, "t3"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool { got, pin := drawn(c, mm.ID); return got["👍"] == 5 && !pin }, "the unpin")
	// The lane the forgeries took carries the bridge's own: they were
	// refused for what they said, not for how they came.
	forge(b, mm.ID, map[string]int{"👍": 6}, time.Now().Add(2*time.Minute))
	if got, _ := drawn(c, mm.ID); got["👍"] != 6 {
		t.Fatalf("the bridge's tally by the same lane was not kept: %v", got)
	}
}

// A remote thread opens under its room with the forum tags of its post,
// once; members may not open threads in a mirror-only room.
func TestMirroredThreadOpenedWithTags(t *testing.T) {
	if testing.Short() {
		t.Skip("networked")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, c := startService(t, ctx), startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b, c)
	forum, err := a.CreateChannel(g.ID, "help", "forum", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetForumTags(g.ID, forum.ID, bridgeForumTags(forum.ID, []string{"Bug", "Idea"})); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetBridgePolicy(g.ID, BridgePolicyInput{
		Bridge: b.Fingerprint(), Net: "discord", Space: mgSpace, SpaceName: "Benzene", State: "on", Auto: "ask",
		Rooms: []BridgeRoom{{Channel: forum.ID, Remote: mgRemote, Mode: "mirror", Since: time.Now().Unix()}},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool {
		ch := channelOf(b, g.ID, forum.ID)
		return b.bridgePolicy(g.ID, "discord") != nil && c.bridgePolicy(g.ID, "discord") != nil && ch != nil && len(ch.ForumTags) == 2
	}, "the policy and the palette")
	th := domain.ThreadIDWith(forum.ID, "0123456789abcdef")
	if err := b.OpenMirroredThread(forum.ID, th, "Crash on start", []string{"Bug", "Windows"}); err != nil {
		t.Fatal(err)
	}
	if err := b.OpenMirroredThread(forum.ID, th, "Crash on start", []string{"Bug"}); err != nil {
		t.Fatalf("opening it again: %v", err)
	}
	waitFor(t, 30*time.Second, func() bool { return channelOf(c, g.ID, th) != nil }, "the member to hold the post")
	got := channelOf(c, g.ID, th)
	bug := bridgeForumTags(forum.ID, []string{"Bug"})[0].ID
	if got.Name != "Crash on start" || got.Parent != forum.ID || len(got.Tags) != 1 || got.Tags[0] != bug {
		t.Fatalf("the post: %+v", got)
	}
	if err := c.OpenMirroredThread(forum.ID, domain.ThreadIDWith(forum.ID, "fedcba9876543210"), "mine", nil); err == nil {
		t.Fatal("a member opened a mirrored thread")
	}
	if _, err := c.CreateThread(g.ID, forum.ID, "a member's post", "hello", nil); !errors.Is(err, ErrMirrorOnly) {
		t.Fatalf("a member's post in a mirror-only forum: %v", err)
	}
	// A member's row in the bridge's thread is refused like one in the room.
	if _, err := c.SendMessage(th, "replying here", "", ""); !errors.Is(err, ErrMirrorOnly) {
		t.Fatalf("a member's row in a mirrored thread: %v", err)
	}
	// Re-check this channel: the owner's, a bounded range, a new edition.
	if _, err := c.RecheckBridgeRoom(g.ID, "discord", forum.ID, 7); err == nil {
		t.Fatal("a member asked for a re-check")
	}
	if _, err := a.RecheckBridgeRoom(g.ID, "discord", forum.ID, maxRecheckDays+1); err == nil {
		t.Fatal("a re-check past the bound")
	}
	p, err := a.RecheckBridgeRoom(g.ID, "discord", forum.ID, 30)
	if err != nil {
		t.Fatal(err)
	}
	if r := p.Rooms[0]; r.RecheckAt == 0 || r.RecheckAt-r.Recheck != 30*86400 {
		t.Fatalf("room after a re-check: %+v", r)
	}
}

func channelOf(s *Service, guildID, id string) *domain.Channel {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ch := range s.guilds[guildID].Channels {
		if ch.ID == id {
			return &ch
		}
	}
	return nil
}
