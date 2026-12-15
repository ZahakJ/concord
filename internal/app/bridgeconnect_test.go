package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// The wizard's one signing call is the owner's alone, and names only a bot
// that is a member (9.2, as built in S8). Membership itself is checked
// against the MLS group, which TestConnectDiscordEndToEnd covers.
func TestStartBridgeOwnerOnly(t *testing.T) {
	w := newMirrorWorld(t)
	in := BridgeStartInput{Bridge: w.bridge.Fingerprint(), Space: mgSpace, SpaceName: "Benzene",
		Rooms: []BridgeStartRoom{{Remote: mgRemote, Channel: mgRoom}}}
	if _, err := w.s.StartBridge(mgGuild, in); err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("a member connected the guild: %v", err)
	}
	w.s.id = w.owner
	in.Bridge = w.owner.Fingerprint()
	if _, err := w.s.StartBridge(mgGuild, in); err == nil {
		t.Fatal("the owner named himself the bridge")
	}
	if w.s.IsDeclaredBot(w.member.Fingerprint()) {
		t.Fatal("a person reads as a bot")
	}
}

// TestConnectDiscordEndToEnd: the wizard's call on a real guild. A person
// cannot be named the bridge; a bot member can, and the Discord channel
// the archive does not hold is made here and named in the policy.
func TestConnectDiscordEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx) // the owner
	b, err := Start(ctx, Config{DataDir: t.TempDir(), Passphrase: "test-pass", DisableMDNS: true, Bot: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	c := startService(t, ctx) // a person
	g, err := a.CreateGuild("Benzene")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := a.InviteCode(g.ID)
	for _, s := range []*Service{b, c} {
		if _, err := s.JoinViaInvite(code); err != nil {
			t.Fatal(err)
		}
	}
	waitMembers(t, 30*time.Second, 3, a, b, c)
	waitFor(t, 30*time.Second, func() bool { return a.IsDeclaredBot(b.Fingerprint()) }, "the owner to learn the bridge is a bot")
	const made = "1101234567890777771"
	in := BridgeStartInput{Bridge: c.Fingerprint(), Space: mgSpace, SpaceName: "Benzene",
		Rooms: []BridgeStartRoom{{Remote: made, Name: "exam-prep", Kind: "text"}}}
	if _, err := a.StartBridge(g.ID, in); err == nil {
		t.Fatal("a person was named the bridge")
	}
	in.Bridge = b.Fingerprint()
	if _, err := c.StartBridge(g.ID, in); err == nil {
		t.Fatal("a member connected the guild")
	}
	p, err := a.StartBridge(g.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	id := a.bridgeChannelID(g.ID, "discord", made)
	if len(p.Rooms) != 1 || p.Rooms[0].Channel != id || p.Rooms[0].From != "" || p.Auto != "ask" {
		t.Fatalf("the policy: %+v", p)
	}
	if !slices.ContainsFunc(theGuild(t, a).Channels, func(ch domain.Channel) bool { return ch.ID == id && ch.Name == "exam-prep" }) {
		t.Fatal("no #exam-prep here")
	}
	waitFor(t, 30*time.Second, func() bool { return b.MirrorPolicy(g.ID, "discord") != nil }, "the bridge to hold the policy")
	// A second server for the same guild is refused while the first runs.
	in.Space = "1301234567890777779"
	if _, err := a.StartBridge(g.ID, in); err == nil || !strings.Contains(err.Error(), "already connected") {
		t.Fatalf("a second server: %v", err)
	}
}

// Erasing the account from the device takes the bridges it hosted with it:
// nothing under bridges/ (a guild's id, the bridge's peers, its sealed
// token) is left for whoever has the machine next.
func TestEraseRemovesHostedBridges(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "bridges", "g1")
	if err := os.MkdirAll(filepath.Join(home, "bridge-tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"keystore.json", "concord.db", "hosted", filepath.Join("bridge-tmp", "x")} {
		if err := os.WriteFile(filepath.Join(home, f), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := resetDataIn(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "bridges")); !os.IsNotExist(err) {
		t.Fatalf("bridges/ outlived the erase: %v", err)
	}
}
