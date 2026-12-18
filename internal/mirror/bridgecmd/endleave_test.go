package bridgecmd

import (
	"context"
	"io"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/app"
)

func startPeer(t *testing.T, ctx context.Context, bot bool) *app.Service {
	t.Helper()
	s, err := app.Start(ctx, app.Config{DataDir: t.TempDir(), Passphrase: "test-pass", DisableMDNS: true, Bot: bot})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func waitUntil(t *testing.T, d time.Duration, ok func() bool, what string) {
	t.Helper()
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// A real bridge peer, told by the owner's end (DISCORD-BRIDGE 14.1), erases
// its token and leaves the guild: the owner and a member stop counting it,
// no "left the guild" line is posted, the mirror's history stays, and a
// token kept for a reconnect survives the old end it reads on rejoining.
func TestEndedBridgeLeavesTheGuild(t *testing.T) {
	if testing.Short() {
		t.Skip("networked")
	}
	// Other tests here leave the log's writer nil; the peers log.
	log.SetOutput(io.Discard)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	defer func(d time.Duration) { leaveFlush = d }(leaveFlush)
	leaveFlush = 500 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner := startPeer(t, ctx, false)
	bridge := startPeer(t, ctx, true)
	member := startPeer(t, ctx, false)
	g, err := owner.CreateGuild("Benzene")
	if err != nil {
		t.Fatal(err)
	}
	code, err := owner.InviteCode(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*app.Service{bridge, member} {
		if _, err := s.JoinViaInvite(code); err != nil {
			t.Fatal(err)
		}
	}
	count := func(s *app.Service) int { n, _ := s.MemberCount(g.ID); return n }
	waitUntil(t, 45*time.Second, func() bool { return count(owner) == 3 && count(member) == 3 && count(bridge) == 3 }, "three members")
	waitUntil(t, 30*time.Second, func() bool { return owner.IsDeclaredBot(bridge.Fingerprint()) }, "the bridge to be known as a bot")
	_, err = owner.StartBridge(g.ID, app.BridgeStartInput{Bridge: bridge.Fingerprint(), Space: "1101234567890123456", SpaceName: "Benzene",
		Rooms: []app.BridgeStartRoom{{Remote: "1101234567890777771", Name: "general-old", Kind: "text"}}})
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return bridge.MirrorPolicy(g.ID, "discord") != nil }, "the bridge to hold the policy")
	if err := sealToken(bridge, []byte("token")); err != nil {
		t.Fatal(err)
	}
	if erased, err := endIfEnded(bridge, nil, nil); erased || err != nil {
		t.Fatalf("a live mirror ended: %v %v", erased, err)
	}

	if _, err := owner.EndBridge(g.ID, "discord"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool {
		p := bridge.MirrorPolicy(g.ID, "discord")
		return p != nil && p.State == "off"
	}, "the bridge to read the end")
	// The mirror is stopped before the bridge leaves, and told after.
	var order []string
	erased, err := endIfEnded(bridge, func() {
		order = append(order, "stop")
		if len(bridge.Guilds()) == 0 {
			t.Error("stopped after the guild was gone")
		}
	}, func() {
		order = append(order, "ended")
		for _, x := range bridge.Guilds() {
			if x.ID == g.ID {
				t.Error("told ended before leaving")
			}
		}
	})
	if !erased || err != nil || strings.Join(order, ",") != "stop,ended" {
		t.Fatalf("the end: erased %v, order %v, %v", erased, order, err)
	}
	if tokenHeld(bridge.BridgeState()) {
		t.Fatal("the token outlived the end")
	}
	for _, x := range bridge.Guilds() {
		if x.ID == g.ID {
			t.Fatal("the bridge still holds the guild")
		}
	}
	waitUntil(t, 45*time.Second, func() bool {
		return !owner.GuildHasMember(g.ID, bridge.Fingerprint()) && !member.GuildHasMember(g.ID, bridge.Fingerprint()) &&
			count(owner) == 2 && count(member) == 2
	}, "the owner and the member to stop counting the bridge")
	// Quietly: the guild, now ordinary, gets no line about the bridge.
	for _, ch := range g.Channels {
		msgs, _ := owner.Messages(ch.ID, 200)
		for _, m := range msgs {
			if m.Kind == "system" && string(m.Sender) == string(bridge.PublicKey()) && m.Content == "left the guild" {
				t.Fatal("the bridge posted a leave line")
			}
		}
	}
	// The mirror's record is still the owner's to read.
	if r, err := owner.MoveRecord(g.ID); err != nil || !r.Mirror || r.Ended == 0 {
		t.Fatalf("the record after the bridge left: %v %+v", err, r)
	}

	// A reconnect: the token is kept before the bridge rejoins, which then
	// reads the old end again before the new policy; the token survives it.
	if err := sealToken(bridge, []byte("token2")); err != nil {
		t.Fatal(err)
	}
	code2, err := owner.InviteCode(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := (svcCore{bridge}).Join(code2, ""); err != nil {
		t.Fatal(err)
	}
	// A second connect's invite, minted while the owner's roster lists it,
	// is no second join.
	if err := (svcCore{bridge}).Join("not-a-code", ""); err != nil {
		t.Fatalf("a bridge in its guild joined again: %v", err)
	}
	waitUntil(t, 45*time.Second, func() bool {
		p := bridge.MirrorPolicy(g.ID, "discord")
		return p != nil && p.State == "off"
	}, "the rejoined bridge to read the old end")
	if erased, err := endIfEnded(bridge, nil, nil); erased || err != nil || !tokenHeld(bridge.BridgeState()) {
		t.Fatalf("the old end erased the reconnect's token: %v %v", erased, err)
	}
}
