package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/domain"
)

// A member of a guild that both people of a direct conversation are in is
// connected to both of them, and is told the names of the topics they hold.
// It subscribes to the conversation's message, typing and control topics.
// It must be sent nothing on them: before the gate (dmgate.go) it received
// every message as it was sent, sealed, with its moment, size and publisher,
// and the typing notices in the clear.
func TestAGuildMemberIsSentNothingOfSomeoneElsesDM(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	a := startService(t, ctx)
	b := startService(t, ctx)
	eve := startService(t, ctx)

	g, err := a.CreateGuild("g")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := a.InviteCode(g.ID)
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	if _, err := eve.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	waitMembers(t, 30*time.Second, 3, a, b, eve)

	rb := &recorder{}
	b.OnMessage(rb.add)
	dm, err := a.StartDM(b.Fingerprint())
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 25*time.Second, func() bool {
		n, _ := b.MemberCount(dm.ID)
		return n == 2
	}, "the DM never reached B")
	ch := dm.Channels[0].ID

	// Eve holds a connection to both ends, and subscribes to what she saw.
	for _, s := range []*Service{a, b} {
		if err := eve.host.Connect(ctx, s.host.AddrInfo()); err != nil {
			t.Fatalf("eve cannot connect: %v", err)
		}
	}
	var heard atomic.Int64
	for _, topic := range []string{
		domain.TopicID(dm.GroupID, ch),
		domain.TypingTopicID(dm.GroupID, ch),
		domain.ControlTopicID(dm.GroupID),
		domain.GuildMetaTopicID(dm.GroupID),
	} {
		if err := eve.ps.Subscribe(ctx, topic, func(peer.ID, []byte) { heard.Add(1) }); err != nil {
			t.Fatal(err)
		}
	}
	// Give her subscriptions time to be announced and meshed.
	time.Sleep(2500 * time.Millisecond)

	sendUntilReceived(t, a, ch, "for b alone", rb)
	for i := 0; i < 12; i++ {
		_ = a.SendTyping(ch)
		_ = b.SendTyping(ch)
		if _, err := b.SendMessage(ch, "and back", "", ""); err != nil {
			t.Fatal(err)
		}
		time.Sleep(250 * time.Millisecond)
	}
	if n := heard.Load(); n != 0 {
		t.Fatalf("a guild member outside the conversation was sent %d of its frames", n)
	}

	// The gate itself: the two devices pass, the guild member does not, and a
	// topic that is no direct conversation's is nobody's business here.
	if !a.dmGateAllows(b.host.PeerID(), domain.TopicID(dm.GroupID, ch)) {
		t.Fatal("the other participant is refused")
	}
	if a.dmGateAllows(eve.host.PeerID(), domain.TopicID(dm.GroupID, ch)) {
		t.Fatal("the guild member passes the conversation's gate")
	}
	if !a.dmGateAllows(eve.host.PeerID(), domain.TopicID(g.GroupID, g.Channels[0].ID)) {
		t.Fatal("the guild's own topic is gated")
	}
}
