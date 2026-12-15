package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// A member with a modified client cannot put a row into a mirror-only room
// through the history-sync lane either: the receiver that refuses the row
// live refuses it when the member serves it as catch-up.
func TestAMirrorOnlyRoomRefusesAMembersRowServedBySync(t *testing.T) {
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
		Rooms: []BridgeRoom{{Channel: general, Remote: mgRemote, Mode: "mirror", Since: time.Now().Unix()}},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool { return c.bridgePolicy(g.ID, "discord") != nil }, "the member to hold the policy")

	serve := func(m domain.Message) {
		t.Helper()
		raw, err := json.Marshal(syncPayload{Guild: theGuild(t, c).Clone(), Messages: map[string][]domain.Message{general: {m}}})
		if err != nil {
			t.Fatal(err)
		}
		ct, err := c.mls.Encrypt(ctx, g.GroupID, raw)
		if err != nil {
			t.Fatal(err)
		}
		if ok, _, _ := a.applySyncPayloadFrom(g.ID, g.GroupID, ct, c.Fingerprint()); !ok {
			t.Fatal("the owner could not read the member's sync payload")
		}
	}
	row := func(text string, at time.Time) domain.Message {
		m := domain.Message{ID: domain.NewID(), ChannelID: general, Sender: c.PublicKey(), Content: text, Sent: at.UTC()}
		m.Sig = c.signMessage(m)
		return m
	}
	forced := row("forced in by catch-up", time.Now())
	serve(forced)
	if _, ok, _ := a.store.MessageByID(forced.ID); ok {
		t.Error("a member's row served by sync was kept in a mirror-only room")
	}
	// The bridge's and the owner's rows still arrive this way.
	fromOwner := domain.Message{ID: domain.NewID(), ChannelID: general, Sender: a.PublicKey(), Content: "the owner's", Sent: time.Now().UTC()}
	fromOwner.Sig = a.signMessage(fromOwner)
	fromBridge := domain.Message{ID: domain.NewID(), ChannelID: general, Sender: b.PublicKey(), Content: "the bridge's", Sent: time.Now().UTC()}
	fromBridge.Sig = b.signMessage(fromBridge)
	serve(fromOwner)
	serve(fromBridge)
	for _, m := range []domain.Message{fromOwner, fromBridge} {
		if _, ok, _ := a.store.MessageByID(m.ID); !ok {
			t.Errorf("%q served by sync was refused in a mirror-only room", m.Content)
		}
	}
	// Dated before the room was named: the date is the sender's to choose.
	old := row("backdated", time.Now().Add(-48*time.Hour))
	serve(old)
	if _, ok, _ := a.store.MessageByID(old.ID); ok {
		t.Error("a member's backdated row served by sync was kept in a mirror-only room")
	}
}
