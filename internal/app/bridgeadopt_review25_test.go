package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"crypto/sha256"
	"encoding/hex"

	"github.com/ZahakJ/concord/internal/domain"
)

func review25Mirror(t *testing.T, ctx context.Context, auto string) (a, b *Service, g domain.Guild, general string) {
	t.Helper()
	a = startService(t, ctx) // the owner
	b = startService(t, ctx) // the bridge's account, and here also "any member"
	gg, err := a.CreateGuild("Benzene")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := a.InviteCode(gg.ID)
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	waitMembers(t, 30*time.Second, 2, a, b)
	general = theGuild(t, a).Channels[0].ID
	if _, err := a.SetBridgePolicy(gg.ID, BridgePolicyInput{
		Bridge: b.Fingerprint(), Net: "discord", Space: mgSpace, SpaceName: "Benzene", State: "on", Auto: auto,
		Rooms: []BridgeRoom{{Channel: general, Remote: mgRemote, Mode: "mirror", Since: time.Now().Unix()}},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool { return b.MirrorPolicy(gg.ID, "discord") != nil }, "the bridge to hold the policy")
	return a, b, gg, general
}

// Review 25, G2. The channel a new Discord channel gets here had an id
// anyone could work out, and a member could add a thread under it first;
// the owner's device then signed the room into the member's thread. Now
// the id is keyed by the owner's account, and even a member who learned it
// gets nothing: an existing channel is taken only when the owner made it,
// top level, as a text channel.
func TestReview25MemberSquatsTheDerivedChannelID(t *testing.T) {
	if testing.Short() {
		t.Skip("networked")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, g, general := review25Mirror(t, ctx, "public")
	const made = "1101234567890777771"
	id := a.bridgeChannelID(g.ID, "discord", made)
	squat := domain.Channel{ID: id, GuildID: g.ID, Name: "nothing to see", Type: "thread", Parent: general}
	// The gate a peer's channel_added passes on the owner's device, and the
	// funnel it then goes through.
	if id == bridgeChannelIDUnkeyed(g.ID, "discord", made) {
		t.Fatal("the id is the unkeyed hash every member can compute")
	}
	if c := startService(t, ctx); c.bridgeChannelID(g.ID, "discord", made) == id {
		t.Fatal("another account computes the owner's id")
	}
	// A member who learned it all the same adds his thread first.
	if !sanitizeChannelRefs(&squat) || !a.mayAddChannel(g.ID, b.Fingerprint(), squat) {
		t.Fatal("setup: the thread record is refused")
	}
	a.addChannel(g.ID, squat)

	if err := b.PublishBridgeStatus(BridgeStatus{
		Guild: g.ID, Instance: "0123456789abcdef", At: time.Now().Unix(), State: "live",
		New: []BridgeNewRoom{{Remote: made, Name: "exam-prep", Kind: "text"}},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool { st, ok := a.BridgeStatusFor(g.ID); return ok && len(st.New) == 1 }, "the status")
	if _, err := a.AdoptBridgeRoom(g.ID, "discord", made, true); err == nil {
		t.Fatal("the room was signed into the member's thread")
	}
	if p := a.bridgePolicy(g.ID, "discord"); slices.ContainsFunc(p.Rooms, func(r BridgeRoom) bool { return r.Remote == made }) {
		t.Fatal("a room names the member's thread")
	}
}

// Review 25, G2. The same id bound first in another guild the owner is
// in: the owner's device could not hold the new channel, announced it all
// the same, and signed a room for a channel it did not have. Now the
// create fails and nothing is signed.
func TestReview25DerivedIDBoundInAnotherGuild(t *testing.T) {
	if testing.Short() {
		t.Skip("networked")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, g, _ := review25Mirror(t, ctx, "ask")
	other, err := a.CreateGuild("Elsewhere") // stands for a guild someone else runs and the owner joined
	if err != nil {
		t.Fatal(err)
	}
	const made = "1101234567890777771"
	id := a.bridgeChannelID(g.ID, "discord", made)
	a.addChannel(other.ID, domain.Channel{ID: id, GuildID: other.ID, Name: "trap", Type: "text"})
	if gid, ok := a.channelGuild(id); !ok || gid != other.ID {
		t.Fatal("setup: the id is not bound in the other guild")
	}
	if err := b.PublishBridgeStatus(BridgeStatus{
		Guild: g.ID, Instance: "0123456789abcdef", At: time.Now().Unix(), State: "live",
		New: []BridgeNewRoom{{Remote: made, Name: "exam-prep", Kind: "text"}},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool { st, ok := a.BridgeStatusFor(g.ID); return ok && len(st.New) == 1 }, "the status")
	_, aerr := a.AdoptBridgeRoom(g.ID, "discord", made, true)
	p := a.bridgePolicy(g.ID, "discord")
	hasRoom := slices.ContainsFunc(p.Rooms, func(r BridgeRoom) bool { return r.Remote == made })
	if aerr == nil || hasRoom {
		t.Fatalf("adopt err=%v; room signed=%v", aerr, hasRoom)
	}
	if gid, _ := a.channelGuild(id); gid != other.ID {
		t.Fatal("the other guild's channel moved")
	}
	// And a policy naming a channel this guild lacks is refused outright.
	p.Rooms = append(p.Rooms, BridgeRoom{Channel: id, Remote: made, Mode: "mirror", Since: time.Now().Unix()})
	if _, err := a.SetBridgePolicy(g.ID, BridgePolicyInput{Bridge: b.Fingerprint(), Net: "discord", Space: mgSpace,
		SpaceName: "Benzene", State: "on", Auto: "ask", Rooms: p.Rooms}); err == nil {
		t.Fatal("a room naming another guild's channel was signed")
	}
}

// Review 25, G4: under Auto "public" the bridge's word alone adds at most
// maxAutoAdoptPerDay channels a day, all of one status in one edition; the
// rest wait for the owner.
func TestReview25AutoAdoptionIsCapped(t *testing.T) {
	if testing.Short() {
		t.Skip("networked")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, g, _ := review25Mirror(t, ctx, "public")
	seq := a.bridgePolicy(g.ID, "discord").Seq
	var news []BridgeNewRoom
	for i := 0; i < maxAutoAdoptPerDay+3; i++ {
		news = append(news, BridgeNewRoom{Remote: fmt.Sprintf("11012345678907777%02d", i), Name: fmt.Sprintf("new-%d", i), Kind: "text"})
	}
	if err := b.PublishBridgeStatus(BridgeStatus{Guild: g.ID, Instance: "0123456789abcdef", At: time.Now().Unix(), State: "live", New: news}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool { return len(a.bridgePolicy(g.ID, "discord").Rooms) > 1 }, "the additions")
	time.Sleep(500 * time.Millisecond)
	p := a.bridgePolicy(g.ID, "discord")
	if len(p.Rooms) != 1+maxAutoAdoptPerDay || p.Seq != seq+1 {
		t.Fatalf("%d rooms at seq %d, want %d in one edition (seq %d)", len(p.Rooms), p.Seq, 1+maxAutoAdoptPerDay, seq+1)
	}
	// A second status the same day adds nothing more by itself.
	if err := b.PublishBridgeStatus(BridgeStatus{Guild: g.ID, Instance: "0123456789abcdef", At: time.Now().Unix() + 1, State: "live", New: news}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if p := a.bridgePolicy(g.ID, "discord"); len(p.Rooms) != 1+maxAutoAdoptPerDay {
		t.Fatalf("%d rooms after a second status", len(p.Rooms))
	}
}

// Review 25, the core rule: in a room of mode "mirror" a posted row is
// taken from the bridge in force and the owner only, on the send side and
// at the receiver; rows dated before the room was named, and other
// channels, are untouched.
func TestReview25MirrorOnlyRoomTakesBridgeAndOwner(t *testing.T) {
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

	if _, err := c.SendMessage(general, "a member writes into the mirror", "", ""); !errors.Is(err, ErrMirrorOnly) {
		t.Fatalf("member send: %v, want ErrMirrorOnly", err)
	}
	if _, err := a.SendMessage(general, "the owner may", "", ""); err != nil {
		t.Fatalf("owner send: %v", err)
	}
	// A modified client sends anyway: the receiver drops it.
	row := func(text string, at time.Time) domain.Message {
		m := domain.Message{ID: domain.NewID(), ChannelID: general, Sender: c.PublicKey(), Content: text, Sent: at.UTC()}
		m.Sig = c.signMessage(m)
		return m
	}
	forced := row("forced in", time.Now())
	a.deliverMessage(g.ID, forced, c.myCredential, nil, false)
	if _, ok, _ := a.store.MessageByID(forced.ID); ok {
		t.Fatal("the owner's device kept a member's row in a mirror-only room")
	}
	old := row("said before the mirror", time.Now().Add(-time.Hour))
	a.deliverMessage(g.ID, old, c.myCredential, nil, false)
	if _, ok, _ := a.store.MessageByID(old.ID); !ok {
		t.Fatal("a row from before the room was named was dropped")
	}
	other, err := a.CreateChannel(g.ID, "lounge", "text", "")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool { return c.guildHasChannel(g.ID, other.ID) }, "the member to hold #lounge")
	if _, err := c.SendMessage(other.ID, "elsewhere is fine", "", ""); err != nil {
		t.Fatalf("member send in #lounge: %v", err)
	}
}

// bridgeChannelIDUnkeyed is the id S5 first derived, for the test above.
func bridgeChannelIDUnkeyed(guildID, net, remote string) string {
	h := sha256.Sum256([]byte("concord-bridge-room/v1\x00" + guildID + "\x00" + net + "\x00" + remote))
	return hex.EncodeToString(h[:16])
}
