package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// Review 34 of the bridge's S6 (docs/DISCORD-BRIDGE.md 5.6).

// H1. A thread record names its parent twice: in its id (domain.ThreadOf)
// and in its Parent field. A member's thread placed under a mirror-only
// room by its Parent alone, with an id not made under it, is refused, and
// so are his rows in such a thread however it arrived.
func TestReview34MemberThreadUnderMirrorRoomByParentRefused(t *testing.T) {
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
	member := c.Fingerprint()
	forged := domain.Channel{ID: domain.NewID(), Name: "official announcements", Type: "thread", Parent: general}
	if !a.threadRecordRefused(g.ID, member, forged) {
		t.Fatal("a member's thread under the mirror-only room, by its Parent field, was taken")
	}
	// The same thread held anyway (a snapshot from before the policy):
	// the member's rows in it are refused like rows in the room.
	forged.GuildID = g.ID
	a.addChannel(g.ID, forged)
	if !a.mirrorOnlyRefuses(g.ID, forged.ID, member, time.Now()) {
		t.Fatal("rows in a thread whose Parent is the mirror-only room are not refused")
	}
	m := domain.Message{ID: domain.NewID(), ChannelID: forged.ID, Sender: c.PublicKey(), Content: "a member, in a mirror-only room", Sent: time.Now().UTC()}
	m.Sig = c.signMessage(m)
	a.deliverMessage(g.ID, m, c.myCredential, nil, false)
	if _, kept, _ := a.store.MessageByID(m.ID); kept {
		t.Fatal("the member's row in the thread was kept")
	}
	// Elsewhere an older build's thread, whose id predates ThreadOf, is
	// still taken.
	other, err := a.CreateChannel(g.ID, "lounge", "text", "")
	if err != nil {
		t.Fatal(err)
	}
	old := domain.Channel{ID: domain.NewID(), Name: "an old build's thread", Type: "thread", Parent: other.ID}
	if a.threadRecordRefused(g.ID, member, old) {
		t.Fatal("an older build's thread outside the mirror was refused")
	}
	// The bridge's own, under an id made under the room, is taken.
	if a.threadRecordRefused(g.ID, b.Fingerprint(), domain.Channel{ID: domain.NewThreadID(general), Type: "thread", Parent: general}) {
		t.Fatal("the bridge's thread was refused")
	}
}

// H2. A tally dated far ahead of the receiver's clock is refused: newest
// wins, and one from twenty years on would be the last word.
// H4 (pins). A bridge pins at most maxBridgePins of its messages in a room.
func TestReview34FutureTallyRefusedAndPinsBounded(t *testing.T) {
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
	send := func(n int) domain.Message {
		in := goodOrigin()
		in.Mid = "12012345678901" + string(rune('0'+n/10%10)) + string(rune('0'+n%10)) + "000"
		mm, err := b.SendMirrored(general, "from discord", "r34-"+in.Mid, in)
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, 30*time.Second, func() bool { _, ok, _ := c.store.MessageByID(mm.ID); return ok }, "the member to hold the row")
		return mm
	}
	mm := send(0)
	forge := func(target string, counts map[string]int, pin bool, at time.Time) {
		body, _ := json.Marshal(MirrorTally{Counts: counts, Pin: pin})
		m := domain.Message{ID: domain.NewID(), ChannelID: general, Sender: b.PublicKey(), Kind: "tally", ReplyTo: target, Content: string(body), Sent: at.UTC()}
		m.Sig = b.signMessage(m)
		c.deliverMessage(g.ID, m, b.myCredential, nil, false)
	}
	forge(mm.ID, map[string]int{"👍": 9999}, true, time.Now().AddDate(20, 0, 0))
	forge(mm.ID, map[string]int{"👍": 2}, false, time.Now().Add(time.Minute))
	row, _, _ := c.store.MessageByID(mm.ID)
	if v := c.MirrorOf(row); v == nil || v.Tally["👍"] != 2 || row.Pinned {
		t.Fatalf("after a tally dated twenty years ahead and a true one: %+v, pinned %v", v, row.Pinned)
	}

	old := maxBridgePins
	maxBridgePins = 2
	defer func() { maxBridgePins = old }()
	var rows []domain.Message
	for i := 1; i <= 3; i++ {
		rows = append(rows, send(i))
	}
	for _, r := range rows {
		forge(r.ID, nil, true, time.Now().Add(2*time.Minute))
	}
	pinned := 0
	for _, r := range rows {
		if m, _, _ := c.store.MessageByID(r.ID); m.Pinned {
			pinned++
		}
	}
	if pinned != 2 {
		t.Fatalf("%d of the bridge's messages pinned, past the bound of 2", pinned)
	}
	// Unpinning one makes room again.
	forge(rows[0].ID, nil, false, time.Now().Add(3*time.Minute))
	forge(rows[2].ID, nil, true, time.Now().Add(4*time.Minute))
	if m, _, _ := c.store.MessageByID(rows[2].ID); !m.Pinned {
		t.Fatal("a pin under the bound, after an unpin, was refused")
	}
}

// H3. A tally's label holds no format character (a right-to-left override,
// a zero-width space or joiner) and is not digits alone.
func TestReview34TallyLabelRefusesFormatAndDigits(t *testing.T) {
	for _, s := range []string{"‮👍", "👍​", "9999⁠", "⁦✅⁩", "9999", "42"} {
		if tallyLabel(s) {
			t.Errorf("%q passed", s)
		}
	}
	for _, s := range []string{"👍", "❤️", "1️⃣", "👨‍👩‍👧", ":party_parrot:", "🇫🇷"} {
		if !tallyLabel(s) {
			t.Errorf("%q refused", s)
		}
	}
}
