package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
)

// The Benzene report, 28 Dec: a member who joined a guild with an imported
// archive and a Discord mirror never got the archive index, the mirror policy
// or any history from before the join. The owner's catch-up answer counted
// each row as its text plus 256 bytes; a mirrored row weighs about 800, so
// the answer to a member missing the mirror's rows was ~2 MB, over the 1 MiB
// frame, and was dropped unsent on every beat.

// mirroredRows is rows shaped like the bridge's: signed, row-signed, with a
// signed origin, and short text, as chat is.
func mirroredRows(channels, perChannel int) []syncChannelRows {
	o, _ := json.Marshal(Origin{Net: "discord", Mid: "1234567890123456789", Pid: strings.Repeat("a", 32),
		Name: "SomeDiscordName", T: time.Now().UnixMilli(), Sig: make([]byte, 64)})
	var out []syncChannelRows
	for c := 0; c < channels; c++ {
		ch := syncChannelRows{id: domain.NewID()}
		for i := 0; i < perChannel; i++ {
			ch.rows = append(ch.rows, domain.Message{ID: domain.NewID(), ChannelID: ch.id, Sender: make([]byte, 32),
				Name: "Binary", Content: "a typical short chat line", Sent: time.Now(), Updated: time.Now(),
				Sig: make([]byte, 64), RowSig: make([]byte, 64), Origin: o})
		}
		out = append(out, ch)
	}
	return out
}

func TestSyncPayloadKeepsItsBudgetWithMirroredRows(t *testing.T) {
	src := syncSource{guild: domain.Guild{ID: domain.NewID(), Name: "g"}, channels: mirroredRows(186, 200)}
	p, more := buildSyncPayload(src, nil)
	raw, _ := json.Marshal(p)
	if len(raw) > maxSyncPayload+64<<10 {
		t.Fatalf("the payload is %d bytes against a budget of %d", len(raw), maxSyncPayload)
	}
	if !more {
		t.Fatal("rows were left out and the payload did not say there is more")
	}
	n := 0
	for _, rows := range p.Messages {
		n += len(rows)
	}
	if n < 500 {
		t.Fatalf("only %d rows fit in %d bytes", n, len(raw))
	}
}

// mirroredGuild is an owner, its bridge and a guild of several mirrored
// channels holding perChannel mirrored rows each, with an archive and the
// policy. Returns the guild and its channel ids.
func mirroredGuild(t *testing.T, ctx context.Context, a, b *Service, channels, perChannel int, announce bool) (domain.Guild, []string) {
	t.Helper()
	g := guildWith(t, a, b)
	ids := []string{theGuild(t, a).Channels[0].ID}
	for i := 1; i < channels; i++ {
		ch, err := a.CreateChannel(g.ID, fmt.Sprintf("room-%d", i), "text", "")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, ch.ID)
	}
	waitFor(t, 30*time.Second, func() bool { return len(theGuild(t, b).Channels) >= channels }, "the bridge to hold every channel")
	var rooms []BridgeRoom
	for i, id := range ids {
		rooms = append(rooms, BridgeRoom{Channel: id, Remote: fmt.Sprintf("11012345678909%05d", i), Mode: "mirror", Since: time.Now().Add(-time.Hour).Unix()})
	}
	in := BridgePolicyInput{Bridge: b.Fingerprint(), Net: "discord", Space: mgSpace, SpaceName: "Benzene", State: "on", Auto: "ask", Rooms: rooms}
	if announce {
		if _, err := a.SetBridgePolicy(g.ID, in); err != nil {
			t.Fatal(err)
		}
	} else {
		// Signed and held, never announced: the member can only learn it by
		// catching up (an edition published while it was away).
		key := a.memberAccountKey(g.ID, in.Bridge)
		_, raw, err := a.signBridgePolicy(g.ID, key, in)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.ingestBridgePolicy(g.ID, raw); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, 30*time.Second, func() bool { return b.bridgePolicy(g.ID, "discord") != nil }, "the bridge to hold the policy")
	raw, chunks := sampleChronicle(t, a, g.ID)
	if announce {
		if err := a.AttachChronicle(g.ID, raw, chunks); err != nil {
			t.Fatal(err)
		}
	} else if !a.ingestChronicle(g.ID, raw) {
		t.Fatal("the owner did not take its own archive")
	}
	// The bridge's rows, written where the bridge keeps them: the bridge
	// serves catch-up too, and every member it answers asks it.
	for ci, id := range ids {
		for i := 0; i < perChannel; i++ {
			in := goodOrigin()
			in.Mid = fmt.Sprintf("12%02d%015d", ci, i)
			if _, err := b.SendMirrored(id, fmt.Sprintf("line %d of room %d", i, ci), "h-"+in.Mid, in); err != nil {
				t.Fatal(err)
			}
		}
	}
	return g, ids
}

func memberHolds(c *Service, guildID string) (policy, archive bool) {
	_, _, archive = c.guildChronicle(guildID)
	return c.bridgePolicy(guildID, "discord") != nil, archive
}

// The order of 28 Dec: archive and mirror first, months of mirrored rows,
// then a member joins. Before the fix the member's catch-up never landed.
func TestMemberJoiningAMirroredGuildGetsArchivePolicyAndHistory(t *testing.T) {
	if testing.Short() {
		t.Skip("networked")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, c := startService(t, ctx), startService(t, ctx), startService(t, ctx)
	g, ids := mirroredGuild(t, ctx, a, b, 8, 200, true)

	failedBefore := histDiagState.count(histSyncFailed)
	code, err := a.InviteCode(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 90*time.Second, func() bool { p, ar := memberHolds(c, g.ID); return p && ar }, "the new member to hold the mirror policy and the archive index")
	waitFor(t, 90*time.Second, func() bool {
		rows, _ := c.store.Messages(ids[len(ids)-1], 500)
		return len(rows) > 0
	}, "the new member to hold mirrored rows from before the join")
	waitFor(t, 90*time.Second, func() bool { return !c.HistoryPending(g.ID) }, "the new member's history to stop loading")
	if n := histDiagState.count(histSyncFailed) - failedBefore; n > 3 {
		t.Errorf("%d catch-ups failed on the way", n)
	}
}

// The other order: the member is in the guild first, and the archive and the
// policy are taken on the owner's side without being announced (published
// while the member was away; nothing re-announces them). The member's next
// catch-up brings both.
func TestMemberInTheGuildBeforeTheImportCatchesUp(t *testing.T) {
	if testing.Short() {
		t.Skip("networked")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, c := startService(t, ctx), startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b, c)
	_ = g
	// The guild is made by guildWith; mirroredGuild makes its own, so do the
	// import by hand here, unannounced, against this one.
	in := BridgePolicyInput{Bridge: b.Fingerprint(), Net: "discord", Space: mgSpace, SpaceName: "Benzene", State: "on", Auto: "ask",
		Rooms: []BridgeRoom{{Channel: theGuild(t, a).Channels[0].ID, Remote: mgRemote, Mode: "mirror", Since: time.Now().Add(-time.Hour).Unix()}}}
	key := a.memberAccountKey(g.ID, in.Bridge)
	if _, _, err := a.signBridgePolicy(g.ID, key, in); err != nil {
		t.Fatal(err)
	}
	raw, _ := sampleChronicle(t, a, g.ID)
	if !a.ingestChronicle(g.ID, raw) {
		t.Fatal("the owner did not take its own archive")
	}
	// No check here that the member does not hold them yet: it is already
	// catching up in the background (the join's sync, the beat), and one of
	// those may land them at any moment, which is the behaviour under test.
	// Checking raced it and failed about one run in three. Nothing above
	// announces them (signBridgePolicy and ingestChronicle only store), so
	// whatever brings them is a catch-up, the background one or this one.
	waitFor(t, 30*time.Second, func() bool {
		c.syncGuildFromAnyPeer(g.ID)
		p, ar := memberHolds(c, g.ID)
		return p && ar
	}, "the member's catch-up to bring the policy and the archive")
}

// A bridge status that reaches a member before the policy naming its bridge is
// held, not refused for good, and is taken once the policy arrives.
func TestBridgeStatusBeforeItsPolicyIsHeldThenTaken(t *testing.T) {
	if testing.Short() {
		t.Skip("networked")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, c := startService(t, ctx), startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b, c)
	general := theGuild(t, a).Channels[0].ID
	in := BridgePolicyInput{Bridge: b.Fingerprint(), Net: "discord", Space: mgSpace, SpaceName: "Benzene", State: "on", Auto: "ask",
		Rooms: []BridgeRoom{{Channel: general, Remote: mgRemote, Mode: "mirror", Since: time.Now().Add(-time.Hour).Unix()}}}
	key := a.memberAccountKey(g.ID, in.Bridge)
	_, polRaw, err := a.signBridgePolicy(g.ID, key, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.ingestBridgePolicy(g.ID, polRaw); err != nil {
		t.Fatal(err)
	}
	// The bridge's status, as it would publish it.
	st := BridgeStatus{V: bridgeStatusVersion, Guild: g.ID, Instance: "0123456789abcdef", At: time.Now().Unix(), State: "live"}
	body, _ := json.Marshal(st)
	stRaw, _ := json.Marshal(bridgeStatusRecord{Status: body, By: b.PublicKey(), Sig: b.id.Sign(append([]byte(bridgeStatusDomain), body...))})

	c.applyBridgeStatusMeta(g.ID, guildMeta{Type: "bridge_status", BridgeStatus: stRaw})
	if _, ok := c.BridgeStatusFor(g.ID); ok {
		t.Fatal("a status was taken with no policy to check its signer against")
	}
	if !c.heldStatuses.has(g.ID) {
		t.Fatal("the status that came before its policy was dropped, not held")
	}
	c.applyBridgePolicyMeta(g.ID, guildMeta{Type: "bridge_policy", BridgePolicy: polRaw})
	if got, ok := c.BridgeStatusFor(g.ID); !ok || got.State != "live" {
		t.Fatalf("the held status was not taken once its policy came: %+v %v", got, ok)
	}

	// A status signed by anyone else is still refused, policy or not.
	mallory := c
	body2, _ := json.Marshal(BridgeStatus{V: bridgeStatusVersion, Guild: g.ID, Instance: "fedcba9876543210", At: time.Now().Unix() + 1, State: "problem"})
	forged, _ := json.Marshal(bridgeStatusRecord{Status: body2, By: mallory.PublicKey(), Sig: mallory.id.Sign(append([]byte(bridgeStatusDomain), body2...))})
	c.applyBridgeStatusMeta(g.ID, guildMeta{Type: "bridge_status", BridgeStatus: forged})
	if got, _ := c.BridgeStatusFor(g.ID); got.State != "live" {
		t.Fatal("a status from a key the policy does not name was taken")
	}
	if c.heldStatuses.has(g.ID) {
		t.Fatal("with a policy held, a status from another key was held instead of refused")
	}
}

func heldStatusRaw(t *testing.T, id *identity.Identity, guildID string, at int64, inst string) []byte {
	t.Helper()
	body, _ := json.Marshal(BridgeStatus{V: bridgeStatusVersion, Guild: guildID, Instance: inst, At: at, State: "live"})
	raw, _ := json.Marshal(bridgeStatusRecord{Status: body, By: id.PublicKey(), Sig: id.Sign(append([]byte(bridgeStatusDomain), body...))})
	return raw
}

// The hold keeps only fresh statuses, the newest per signer, a few signers a
// guild, and a bounded number of guilds: a member signing junk cannot push
// the bridge's own status out, nor fill the device.
func TestHeldStatusesAreFreshNewestPerSignerAndBounded(t *testing.T) {
	bridge, _ := identity.Generate()
	g := domain.NewID()
	now := time.Now()
	var c heldStatusCache
	if c.hold(g, heldStatusRaw(t, bridge, g, now.Add(-BridgeStatusFresh-time.Minute).Unix(), "0123456789abcdef"), now) {
		t.Fatal("a stale status was held")
	}
	if c.hold(g, heldStatusRaw(t, bridge, g, now.Add(time.Hour).Unix(), "0123456789abcdef"), now) {
		t.Fatal("a status dated an hour ahead was held")
	}
	if c.hold(g, []byte(`{"status":{},"by":"","sig":""}`), now) {
		t.Fatal("a status that does not verify was held")
	}
	real := heldStatusRaw(t, bridge, g, now.Unix(), "0123456789abcdef")
	if !c.hold(g, real, now) {
		t.Fatal("the bridge's fresh status was not held")
	}
	// An older one from the same signer does not replace it.
	c.hold(g, heldStatusRaw(t, bridge, g, now.Add(-time.Minute).Unix(), "0123456789abcdef"), now)
	// Junk from many other members does not push it out.
	for i := 0; i < 10; i++ {
		m, _ := identity.Generate()
		c.hold(g, heldStatusRaw(t, m, g, now.Add(-time.Duration(i+1)*time.Second).Unix(), "fedcba9876543210"), now)
	}
	got := c.take(g, now)
	if len(got) > maxHeldSigners {
		t.Fatalf("%d statuses held for one guild", len(got))
	}
	found := false
	for _, r := range got {
		if string(r) == string(real) {
			found = true
		}
	}
	if !found {
		t.Fatal("members' junk pushed the bridge's newest status out of the hold")
	}
	for i := 0; i < maxHeldStatusGuilds+10; i++ {
		gg := domain.NewID()
		c.hold(gg, heldStatusRaw(t, bridge, gg, now.Unix(), "0123456789abcdef"), now)
	}
	c.mu.Lock()
	n := len(c.by)
	c.mu.Unlock()
	if n > maxHeldStatusGuilds {
		t.Fatalf("the held statuses grew to %d guilds", n)
	}
}

// A member whose device joined before the "loading" mark existed, and whose
// catch-ups never finished, is shown history as loading, not as an empty
// channel; the first catch-up that finishes ends it for good.
func TestNeverCaughtUpMemberIsPendingUntilACatchUpFinishes(t *testing.T) {
	if testing.Short() {
		t.Skip("networked")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, c := startService(t, ctx), startService(t, ctx)
	held := syncAskFunc(func(ctx context.Context, p peer.ID, req []byte) ([]byte, error) {
		return nil, errors.New("held by the test")
	})
	c.requestSync.Store(&held)
	g := guildWith(t, a, c)
	if _, err := a.SendMessage(theGuild(t, a).Channels[0].ID, "before", "", ""); err != nil {
		t.Fatal(err)
	}
	// As a device from before the mark: no pending mark on disk.
	_ = c.store.DeleteSetting(histPendingKey + g.ID)
	reload := func() {
		st := c.histState()
		st.mu.Lock()
		delete(st.loaded, g.ID)
		delete(st.pending, g.ID)
		st.mu.Unlock()
	}
	reload()
	if !c.HistoryLoading(g.ID) {
		t.Fatal("a member that never finished a catch-up was shown its channels as empty")
	}
	if c.HistoryPending(g.ID) {
		t.Fatal("the inferred loading state leaked into what the device advertises")
	}
	if a.HistoryLoading(g.ID) {
		t.Fatal("the owner was shown its own guild as loading")
	}
	c.requestSync.Store(nil)
	waitFor(t, 30*time.Second, func() bool { c.syncGuildFromAnyPeer(g.ID); return !c.HistoryLoading(g.ID) }, "the finished catch-up to end loading")
	reload()
	st := c.histState()
	st.mu.Lock()
	delete(st.never, g.ID)
	delete(st.done, g.ID)
	st.mu.Unlock()
	if c.HistoryLoading(g.ID) {
		t.Fatal("loading came back after a launch, with a catch-up finished")
	}
}
