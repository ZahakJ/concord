package app

import (
	"context"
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
