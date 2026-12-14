package app

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// TestNewDiscordChannelJoinsTheMirror: the bridge reports a channel made on
// Discord; the owner's device, under Auto "public", makes the channel here
// and adds the room by itself, starting from the channel's own id. A
// private one waits for the owner's word, and declining it keeps it from
// being offered again.
func TestNewDiscordChannelJoinsTheMirror(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx) // the owner
	b := startService(t, ctx) // the bridge's account
	g, err := a.CreateGuild("Benzene")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := a.InviteCode(g.ID)
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	waitMembers(t, 30*time.Second, 2, a, b)
	general := theGuild(t, a).Channels[0].ID
	if _, err := a.SetBridgePolicy(g.ID, BridgePolicyInput{
		Bridge: b.Fingerprint(), Net: "discord", Space: mgSpace, SpaceName: "Benzene", State: "on", Auto: "public",
		Rooms: []BridgeRoom{{Channel: general, Remote: mgRemote, Mode: "mirror", Since: time.Now().Unix()}},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool { return b.MirrorPolicy(g.ID, "discord") != nil }, "the bridge to hold the policy")

	const made, staff = "1101234567890777771", "1101234567890777772"
	if err := b.PublishBridgeStatus(BridgeStatus{
		Guild: g.ID, Instance: "0123456789abcdef", At: time.Now().Unix(), State: "live",
		New: []BridgeNewRoom{{Remote: made, Name: "exam-prep", Kind: "text"}, {Remote: staff, Name: "staff", Kind: "text", Private: true}},
	}); err != nil {
		t.Fatal(err)
	}
	id := a.bridgeChannelID(g.ID, "discord", made)
	waitFor(t, 30*time.Second, func() bool {
		p := a.bridgePolicy(g.ID, "discord")
		return p != nil && slices.ContainsFunc(p.Rooms, func(r BridgeRoom) bool { return r.Remote == made })
	}, "the owner's device to add #exam-prep")
	p := a.bridgePolicy(g.ID, "discord")
	i := slices.IndexFunc(p.Rooms, func(r BridgeRoom) bool { return r.Remote == made })
	if r := p.Rooms[i]; r.Channel != id || r.From != made || r.Mode != "mirror" {
		t.Fatalf("the new room: %+v", r)
	}
	if !slices.ContainsFunc(theGuild(t, a).Channels, func(c domain.Channel) bool { return c.ID == id && c.Name == "exam-prep" }) {
		t.Fatal("no #exam-prep here")
	}
	if slices.ContainsFunc(p.Rooms, func(r BridgeRoom) bool { return r.Remote == staff }) {
		t.Fatal("a channel private on Discord was mirrored without the owner's word")
	}
	// Again, as a second device of the owner would: the same channel, not
	// a second one, and no second room.
	if _, err := a.AdoptBridgeRoom(g.ID, "discord", made, true); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range theGuild(t, a).Channels {
		if c.Name == "exam-prep" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d channels named exam-prep", n)
	}
	// Declined: skipped from now on.
	if _, err := a.AdoptBridgeRoom(g.ID, "discord", staff, false); err != nil {
		t.Fatal(err)
	}
	if p := a.bridgePolicy(g.ID, "discord"); !slices.Contains(p.Skip, staff) {
		t.Fatalf("skip: %v", p.Skip)
	}
	// Only the owner answers.
	if _, err := b.AdoptBridgeRoom(g.ID, "discord", made, true); err == nil {
		t.Fatal("the bridge added a room itself")
	}
}
