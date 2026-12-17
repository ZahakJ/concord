package app

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Ending the mirror (DISCORD-BRIDGE 14.1): only the owner ends it, it is
// the "off" edition, a second end changes nothing, pausing cannot reach
// it, and connecting again keeps every room of the ended mirror that is not
// chosen again as ended at the end's time, so its copied rows keep their
// authors.
func TestEndBridgeAndReconnect(t *testing.T) {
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
	c := startService(t, ctx) // a member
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
	const first, second = "1101234567890777771", "1101234567890777772"
	p, err := a.StartBridge(g.ID, BridgeStartInput{Bridge: b.Fingerprint(), Space: mgSpace, SpaceName: "Benzene",
		Rooms: []BridgeStartRoom{{Remote: first, Name: "general-old", Kind: "text"}}})
	if err != nil {
		t.Fatal(err)
	}
	room := p.Rooms[0].Channel
	waitFor(t, 30*time.Second, func() bool { return c.bridgePolicy(g.ID, "discord") != nil }, "the member to hold the policy")

	if _, err := c.EndBridge(g.ID, "discord"); err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("a member ended the mirror: %v", err)
	}
	if _, err := a.SetBridgeState(g.ID, "discord", "off"); err == nil {
		t.Fatal("pausing reached the end")
	}
	before := time.Now().Add(-time.Second).UnixMilli()
	ended, err := a.EndBridge(g.ID, "discord")
	if err != nil {
		t.Fatal(err)
	}
	if ended.State != "off" || ended.OffAt <= 0 || len(ended.Rooms) != 1 || ended.Rooms[0].Mode != "mirror" {
		t.Fatalf("the end: %+v", ended)
	}
	again, err := a.EndBridge(g.ID, "discord")
	if err != nil || again.Seq != ended.Seq {
		t.Fatalf("a second end signed another edition: %v %d %d", err, again.Seq, ended.Seq)
	}
	waitFor(t, 30*time.Second, func() bool {
		v := c.bridgePolicy(g.ID, "discord")
		return v != nil && v.State == "off"
	}, "the member to hold the end")
	if _, err := a.SetBridgeState(g.ID, "discord", "on"); err == nil {
		t.Fatal("an ended mirror resumed")
	}

	// The old Discord channel chosen again into another channel here is
	// refused: the old one's rows would lose their authors.
	other := theGuild(t, a).Channels[0].ID
	if other == room {
		t.Fatal("the fixture's first channel is the mirrored one")
	}
	if _, err := a.StartBridge(g.ID, BridgeStartInput{Bridge: b.Fingerprint(), Space: mgSpace, SpaceName: "Benzene",
		Rooms: []BridgeStartRoom{{Remote: first, Channel: other}}}); err == nil || !strings.Contains(err.Error(), "another channel") {
		t.Fatalf("a channel moved on reconnect: %v", err)
	}
	// Connecting again with another channel: the old room stays, ended.
	p2, err := a.StartBridge(g.ID, BridgeStartInput{Bridge: b.Fingerprint(), Space: mgSpace, SpaceName: "Benzene",
		Rooms: []BridgeStartRoom{{Remote: second, Name: "general-new", Kind: "text"}}})
	if err != nil {
		t.Fatal(err)
	}
	if p2.State != "on" || len(p2.Rooms) != 2 {
		t.Fatalf("the reconnect: %+v", p2)
	}
	old := roomOf(&p2, room)
	if old == nil || old.Mode != "ended" || old.Until != ended.OffAt || old.Remote != first {
		t.Fatalf("the ended mirror's room: %+v", old)
	}
	o := Origin{Net: "discord", Mid: "1201234567890123456", Pid: strings.Repeat("ab", 16), Name: "Sara", T: before}
	if !originInForce(&p2, b.PublicKey(), old, o) {
		t.Fatal("a row copied before the end lost its author on reconnect")
	}
	o.T = (ended.OffAt + 5) * 1000
	if originInForce(&p2, b.PublicKey(), old, o) {
		t.Fatal("a row dated after the end was honoured on reconnect")
	}
}

// A tally the bridge sent before the end is still applied by a member who
// first syncs after it; one dated after the end is not, and the bridge may
// send none once it is off.
func TestTallyHonouredAcrossTheEnd(t *testing.T) {
	w := newMirrorWorld(t)
	p := w.policy(1)
	p.State, p.OffAt = "off", 1797130000
	if ok, err := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, p)); !ok || err != nil {
		t.Fatalf("the off edition was refused: %v", err)
	}
	if w.s.tallyBridge(mgGuild, mgRoom, w.bridge.PublicKey()) {
		t.Fatal("the bridge may still send tallies after the end")
	}
	at := func(sec int64) time.Time { return time.Unix(sec, 0) }
	if !w.s.tallyHonoured(mgGuild, mgRoom, w.bridge.PublicKey(), at(p.OffAt-60)) {
		t.Fatal("a tally from before the end was dropped")
	}
	if w.s.tallyHonoured(mgGuild, mgRoom, w.bridge.PublicKey(), at(p.OffAt+60)) {
		t.Fatal("a tally dated after the end was applied")
	}
	if w.s.tallyHonoured(mgGuild, mgRoom, w.member.PublicKey(), at(p.OffAt-60)) {
		t.Fatal("a member's tally was applied")
	}
	if w.s.tallyHonoured(mgGuild, mgOther, w.bridge.PublicKey(), at(p.OffAt-60)) {
		t.Fatal("a tally in an unmirrored channel was applied")
	}
}
