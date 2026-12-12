package app

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// The call media relay's door, on real services: a member in the call gets a
// relay for the connection to the other member, both ends pick the same one,
// and a stranger, a member of the guild asking for a call the relay is not in,
// and anyone at all once the switch is off are refused.
func TestMediaRelayAdmissionAndSelection(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping networked voice test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	b := startService(t, ctx)
	c := startService(t, ctx) // never invited
	g, err := a.CreateGuild("relay")
	if err != nil {
		t.Fatal(err)
	}
	channel := g.Channels[0].ID
	code, _ := a.InviteCode(g.ID)
	if _, err := b.JoinViaInvite(code); err != nil {
		t.Fatalf("B join: %v", err)
	}
	waitMembers(t, 20*time.Second, 2, a, b)
	if err := c.host.Connect(ctx, a.host.AddrInfo()); err != nil {
		t.Fatal(err)
	}
	if err := c.host.Connect(ctx, b.host.AddrInfo()); err != nil {
		t.Fatal(err)
	}

	// Not in the call yet: nobody relays for it.
	if err := a.mediaRelayAdmit(b.host.PeerID(), channel); err == nil {
		t.Fatal("admitted for a call the relay is not in")
	}
	for _, s := range []*Service{a, b} {
		if err := s.JoinVoice(channel); err != nil {
			t.Fatal(err)
		}
	}
	waitUntil(t, 20*time.Second, func() bool {
		return a.inVoiceRoster(channel, b.host.PeerID()) && b.inVoiceRoster(channel, a.host.PeerID())
	}, "the two never heard each other join")
	// In the room, but this node's page has not connected to them: a lock
	// may be keeping them out, and only the page knows.
	if err := a.mediaRelayAdmit(b.host.PeerID(), channel); err == nil {
		t.Fatal("admitted a peer this node's page never let in")
	}
	if err := a.mediaRelayAdmit(c.host.PeerID(), channel); err == nil {
		t.Fatal("a stranger admitted")
	}
	if a.mediaRelayGate(c.host.PeerID()) {
		t.Fatal("a stranger's stream got past the gate")
	}

	// Both ends name the same relay: the lower peer ID, as both serve.
	waitUntil(t, 15*time.Second, func() bool {
		return a.host.ServesMediaRelay(b.host.PeerID()) && b.host.ServesMediaRelay(a.host.PeerID())
	}, "identify never published the relay protocol")
	// Both pages ask at once, as they do in a call: the serving end lets the
	// other in as it answers its own page, and the other's grant waits on that.
	// Asked one after the other, the client asking first would wait out the
	// server's admit window for a page that had not asked yet.
	var (
		ra, rb     *CallRelay
		errA, errB error
		wg         sync.WaitGroup
	)
	wg.Add(2)
	go func() { defer wg.Done(); ra, errA = a.CallRelayFor(channel, b.PeerID()) }()
	go func() { defer wg.Done(); rb, errB = b.CallRelayFor(channel, a.PeerID()) }()
	wg.Wait()
	if errA != nil || ra == nil {
		t.Fatalf("A: no relay: %v", errA)
	}
	if errB != nil || rb == nil {
		t.Fatalf("B: no relay: %v", errB)
	}
	low := a.PeerID()
	if b.PeerID() < low {
		low = b.PeerID()
	}
	if ra.Relay != low || rb.Relay != low {
		t.Fatalf("relays disagree or not the lower id: A=%s B=%s low=%s", ra.Relay, rb.Relay, low)
	}
	for _, r := range []*CallRelay{ra, rb} {
		u := r.IceServer.URLs[0]
		if !strings.HasPrefix(u, "turn:127.0.0.1:") || !strings.HasSuffix(u, "?transport=tcp") || r.IceServer.Username == "" || r.IceServer.Credential == "" {
			t.Fatalf("relay entry %+v", r.IceServer)
		}
	}
	// Now the relay's own page has asked for the other: it is admitted.
	relayNode, otherNode := a, b
	if b.PeerID() == low {
		relayNode, otherNode = b, a
	}
	if err := relayNode.mediaRelayAdmit(otherNode.host.PeerID(), channel); err != nil {
		t.Fatalf("a member in the call, let in by the page, refused: %v", err)
	}
	if ra.IceServer.URLs[0] == rb.IceServer.URLs[0] {
		t.Fatal("both webviews were sent to one loopback port: one of them must be a pipe")
	}

	// The stranger asks the relay directly, the way its core would.
	relay := a
	if b.PeerID() == low {
		relay = b
	}
	gctx, gcancel := context.WithTimeout(ctx, 10*time.Second)
	defer gcancel()
	if _, err := c.relay.client.Grant(gctx, relay.host.PeerID(), channel); err == nil {
		t.Fatal("a stranger was granted a relay credential")
	}
	if r, _ := c.CallRelayFor(channel, relay.PeerID()); r != nil {
		t.Fatal("a node outside the call got a relay entry")
	}

	// Off is off: refused, and no longer advertised.
	relay.SetMediaRelay(false)
	other := a
	if relay == a {
		other = b
	}
	if err := relay.mediaRelayAdmit(other.host.PeerID(), channel); err == nil {
		t.Fatal("admitted with the switch off")
	}
	waitUntil(t, 15*time.Second, func() bool { return !other.host.ServesMediaRelay(relay.host.PeerID()) },
		"a relay switched off is still advertised")
	if st := relay.MediaRelay(); st.On || !st.Available {
		t.Fatalf("state %+v", st)
	}
}
