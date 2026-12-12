package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// startServiceInDir boots a Service in a caller-owned dir so a test can stop it
// and later restart "the same peer" (same identity, MLS state, and history).
func startServiceInDir(t *testing.T, ctx context.Context, dir string) *Service {
	t.Helper()
	svc, err := Start(ctx, Config{
		DataDir:     dir,
		Passphrase:  "test-pass",
		DisableMDNS: true,
	})
	if err != nil {
		t.Fatalf("Start service in %s: %v", dir, err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

// TestJoinerProfileKnownToHost pins the fix for "the host shows the joiner's
// fingerprint instead of their name": the display name must arrive over the
// reliable invite stream (not gossip, which races mesh warm-up) and must
// survive a host restart (persisted, not in-memory only).
func TestJoinerProfileKnownToHost(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	aDir := t.TempDir()
	a := startServiceInDir(t, ctx, aDir)
	b := startService(t, ctx)

	if err := b.SetProfile(Profile{Name: "euclid", Emoji: "🌀"}); err != nil {
		t.Fatalf("B SetProfile: %v", err)
	}

	g, err := a.CreateGuild("g")
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	code, err := a.InviteCode(g.ID)
	if err != nil {
		t.Fatalf("InviteCode: %v", err)
	}
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatalf("JoinViaInvite: %v", err)
	}

	// The handshake completed, so both sides know each other's name NOW —
	// no gossip warm-up sleep allowed here.
	if got := a.ProfileName(b.Fingerprint()); got != "euclid" {
		t.Fatalf("host sees joiner as %q immediately after join, want \"euclid\"", got)
	}
	if got := b.ProfileName(a.Fingerprint()); got != a.DisplayName() {
		t.Fatalf("joiner sees host as %q, want %q", got, a.DisplayName())
	}

	// Restart the host from the same dir: the learned profile must be restored
	// from the store, not lost with the process.
	_ = a.Close()
	a2 := startServiceInDir(t, ctx, aDir)
	if got := a2.ProfileName(b.Fingerprint()); got != "euclid" {
		t.Fatalf("host restart forgot joiner profile: got %q, want \"euclid\"", got)
	}
}

// TestIdleSyncOverTheWireIsSmall measures the real thing: two peers that hold
// identical state, one asking the other over the actual sync stream.
//
// It asks TWICE, and the comparison is the point. The first request is shaped
// the way every build before digests shaped it — an epoch and a per-channel
// cursor, no inventory — and the responder must answer it exactly as it always
// did, which is both the backward-compatibility guarantee and a live
// measurement of what this cost before. The second carries the inventory. The
// same guild, the same peer, the same second: one answer is hundreds of
// kilobytes, the other is a rounding error.
func TestIdleSyncOverTheWireIsSmall(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	a := startService(t, ctx)
	b := startService(t, ctx)

	big := func(n int) string {
		return "data:image/png;base64," + strings.Repeat("A", n-22)
	}
	if err := a.SetProfile(Profile{Name: "host", Avatar: big(60 << 10), Banner: big(200 << 10)}); err != nil {
		t.Fatalf("A SetProfile: %v", err)
	}
	g, err := a.CreateGuild("heavy")
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	if err := a.SetGuildProfile(g.ID, "heavy", big(300<<10), big(400<<10), "a guild with art"); err != nil {
		t.Fatalf("SetGuildProfile: %v", err)
	}
	if err := a.AddCustomEmoji(g.ID, "blob", big(200<<10)); err != nil {
		t.Fatalf("AddCustomEmoji: %v", err)
	}
	code, err := a.InviteCode(g.ID)
	if err != nil {
		t.Fatalf("InviteCode: %v", err)
	}
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatalf("B JoinViaInvite: %v", err)
	}
	waitMembers(t, 30*time.Second, 2, a, b)
	// Converge B fully, so what follows is a genuinely idle re-sync.
	b.syncGuildFromPeer(g.ID, a.host.PeerID())
	b.syncGuildFromPeer(g.ID, a.host.PeerID())

	ask := func(withDigests bool) int {
		t.Helper()
		b.mu.RLock()
		guild := b.guilds[g.ID].Clone()
		b.mu.RUnlock()
		epoch, err := b.mls.Epoch(ctx, guild.GroupID)
		if err != nil {
			t.Fatalf("epoch: %v", err)
		}
		req := syncRequest{GuildID: g.ID, Epoch: epoch, Since: map[string]int64{}}
		for _, ch := range guild.Channels {
			if latest, err := b.store.LatestTimestamp(ch.ID); err == nil {
				if cursor := latest - syncOverlap.Nanoseconds(); cursor > 0 {
					req.Since[ch.ID] = cursor
				}
			}
		}
		if withDigests {
			req.Have = b.syncDigestFor(g.ID, guild, time.Now().Unix())
		}
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		rctx, rcancel := context.WithTimeout(ctx, 20*time.Second)
		defer rcancel()
		respBytes, err := b.host.RequestSync(rctx, a.host.PeerID(), raw)
		if err != nil {
			t.Fatalf("RequestSync: %v", err)
		}
		var resp syncResponse
		if err := json.Unmarshal(respBytes, &resp); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		t.Logf("idle sync, digests=%v: request %d bytes, response payload %d bytes",
			withDigests, len(raw), len(resp.Payload))
		return len(resp.Payload)
	}

	legacy := ask(false)
	current := ask(true)
	// The legacy answer is now ALSO capped by the byte budget (before this
	// change it would simply have been the whole ~1.2 MiB), so the floor here
	// is well under what the fixture puts in.
	if legacy < 400<<10 {
		t.Fatalf("the legacy-shaped answer was only %d bytes — the fixture no longer carries the weight it is meant to", legacy)
	}
	if current > 16<<10 {
		t.Fatalf("an idle sync of an unchanged guild still costs %d bytes (legacy shape: %d)", current, legacy)
	}
}

// TestOfflineCatchUp is the Phase A acceptance test: a member that was offline
// while the guild moved on — new messages, a new MEMBER (an MLS epoch bump,
// previously fatal), edits/deletes/pins/reactions, a new channel, and a guild
// rename — recovers everything after restarting and syncing from one peer.
func TestOfflineCatchUp(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	a := startService(t, ctx)
	b := startService(t, ctx)
	cDir := t.TempDir()
	c := startServiceInDir(t, ctx, cDir)

	ra, rb := &recorder{}, &recorder{}
	a.OnMessage(ra.add)
	b.OnMessage(rb.add)

	g, err := a.CreateGuild("g")
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	channel := g.Channels[0].ID
	code, err := a.InviteCode(g.ID)
	if err != nil {
		t.Fatalf("InviteCode: %v", err)
	}
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatalf("B JoinViaInvite: %v", err)
	}
	waitMembers(t, 20*time.Second, 2, a, b)
	if _, err := c.JoinViaInvite(code); err != nil {
		t.Fatalf("C JoinViaInvite: %v", err)
	}
	waitMembers(t, 30*time.Second, 3, a, b, c)

	// Warm traffic C also sees; B's message is the later edit target.
	rc := &recorder{}
	c.OnMessage(rc.add)
	sendUntilReceived(t, a, channel, "before-offline", rb, rc)
	bMsg, err := b.SendMessage(channel, "b-original", "", "")
	if err != nil {
		t.Fatalf("B SendMessage: %v", err)
	}
	waitUntil(t, 15*time.Second, func() bool { return ra.has("b-original") }, "A did not receive b-original")

	// C goes offline.
	_ = c.Close()

	// While C is away: messages, an epoch bump (D joins), and state changes.
	sendUntilReceived(t, a, channel, "while-away", rb)

	d := startService(t, ctx)
	if _, err := d.JoinViaInvite(code); err != nil {
		t.Fatalf("D JoinViaInvite: %v", err)
	}
	waitMembers(t, 30*time.Second, 4, a, b, d)
	sendUntilReceived(t, a, channel, "after-epoch-bump", rb)

	if err := b.EditMessage(channel, bMsg.ID, "b-edited", ""); err != nil {
		t.Fatalf("B EditMessage: %v", err)
	}
	if err := b.ToggleReaction(channel, bMsg.ID, "👍"); err != nil {
		t.Fatalf("B ToggleReaction: %v", err)
	}
	waitUntil(t, 15*time.Second, func() bool {
		m, ok, _ := a.store.MessageByID(bMsg.ID)
		return ok && m.Content == "b-edited" && len(m.Reactions["👍"]) == 1
	}, "A did not apply B's edit+reaction")
	if _, err := a.CreateChannel(g.ID, "offtopic", "", ""); err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}
	if err := a.RenameGuild(g.ID, "renamed"); err != nil {
		t.Fatalf("RenameGuild: %v", err)
	}

	// C comes back, reconnects to A, and must recover everything.
	c2 := startServiceInDir(t, ctx, cDir)
	if err := c2.host.Connect(ctx, a.host.AddrInfo()); err != nil {
		t.Fatalf("C2 reconnect to A: %v", err)
	}
	// The peer-connect trigger also fires; calling directly keeps the test fast
	// and deterministic (both paths are idempotent).
	c2.syncFromPeer(a.host.PeerID())

	waitUntil(t, 30*time.Second, func() bool {
		n, _ := c2.MemberCount(g.ID)
		return n == 4
	}, "C2 did not catch up on the missed epoch (member count)")
	waitUntil(t, 30*time.Second, func() bool {
		msgs, err := c2.Messages(channel, 0)
		if err != nil {
			return false
		}
		var sawAway, sawBump, sawEdit bool
		for _, m := range msgs {
			sawAway = sawAway || m.Content == "while-away"
			sawBump = sawBump || m.Content == "after-epoch-bump"
			if m.ID == bMsg.ID {
				sawEdit = m.Content == "b-edited" && len(m.Reactions["👍"]) == 1
			}
		}
		return sawAway && sawBump && sawEdit
	}, "C2 did not recover missed messages and state")
	waitUntil(t, 20*time.Second, func() bool {
		for _, gg := range c2.Guilds() {
			if gg.ID == g.ID {
				return gg.Name == "renamed" && len(gg.Channels) == 2
			}
		}
		return false
	}, "C2 did not adopt the new channel and guild name")
	if c2.OutOfSync(g.ID) {
		t.Fatal("guild wrongly flagged out-of-sync after successful catch-up")
	}

	// And C2 can decrypt LIVE traffic at the new epoch — the previously-fatal
	// case (a missed membership commit used to strand the member forever).
	rc2 := &recorder{}
	c2.OnMessage(rc2.add)
	sendUntilReceived(t, a, channel, "live-after-return", rc2)
}

// A member the rename has not reached yet must not undo it by answering a
// catch-up. The snapshot's name used to be adopted as served, so an owner who
// renamed the guild and then synced from a lagging member got the old name
// back — which is how TestOfflineCatchUp's owner sometimes ended the test
// still called "g". The signed guild_rename in the log is what decides.
func TestStaleSyncDoesNotRevertARename(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	a := startService(t, ctx)
	b := startService(t, ctx)
	g, err := a.CreateGuild("g")
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	code, _ := a.InviteCode(g.ID)
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatalf("B JoinViaInvite: %v", err)
	}
	waitMembers(t, 20*time.Second, 2, a, b)

	if err := a.RenameGuild(g.ID, "renamed"); err != nil {
		t.Fatalf("RenameGuild: %v", err)
	}
	// B has not heard: whatever the gossip did, B's copy says "g".
	b.mu.Lock()
	b.guilds[g.ID].Name = "g"
	b.mu.Unlock()

	if err := a.syncGuildFromPeer(g.ID, b.host.PeerID()); err != nil {
		t.Fatalf("A sync from B: %v", err)
	}
	for _, gg := range a.Guilds() {
		if gg.ID == g.ID && gg.Name != "renamed" {
			t.Fatalf("a catch-up from a lagging member renamed the guild back to %q", gg.Name)
		}
	}

	// And the lagging member is put right by the same rule, from the log A
	// serves, not from A's say-so.
	if err := b.syncGuildFromPeer(g.ID, a.host.PeerID()); err != nil {
		t.Fatalf("B sync from A: %v", err)
	}
	for _, gg := range b.Guilds() {
		if gg.ID == g.ID && gg.Name != "renamed" {
			t.Fatalf("B is still called %q after catching up with the owner", gg.Name)
		}
	}
}
