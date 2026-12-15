package net

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	pubsub "github.com/libp2p/go-libp2p-pubsub"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/identity"
)

// A third peer that is merely connected to two others can subscribe to a
// topic they share and is then sent everything published on it. The first
// half shows that, with no gate: it is how gossipsub works. The second half
// puts the gate on the two (SetPeerGate) and publishes over several
// heartbeats: the pair still hear each other, and the third hears nothing,
// neither a publish nor a forward nor gossip. The third half is the same
// third peer speaking floodsub, the older protocol, to which a gossipsub
// node sends everything without asking the gate: it is not spoken to at all.
func TestAPeerOutsideATopicsGateIsSentNothing(t *testing.T) {
	for _, tc := range []struct {
		name            string
		gated, floodsub bool
	}{{"no gate", false, false}, {"gate", true, false}, {"gate, floodsub peer", true, true}} {
		gated := tc.gated
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var hosts [3]*Host
			var ps [3]*PubSub
			for i := range hosts {
				id, _ := identity.Generate()
				hosts[i] = newTestHost(t, id)
				if i == 2 && tc.floodsub {
					continue
				}
				p, err := hosts[i].NewPubSub(ctx)
				if err != nil {
					t.Fatal(err)
				}
				ps[i] = p
			}
			a, b, eve := hosts[0], hosts[1], hosts[2]
			const topic = "concord/c/the-pair's-topic"
			if gated {
				pair := map[peer.ID]bool{a.PeerID(): true, b.PeerID(): true}
				gate := func(pid peer.ID, tp string) bool { return tp != topic || pair[pid] }
				ps[0].SetPeerGate(gate)
				ps[1].SetPeerGate(gate)
			}
			var gotB, gotEve atomic.Int64
			if err := ps[0].Subscribe(ctx, topic, func(peer.ID, []byte) {}); err != nil {
				t.Fatal(err)
			}
			if err := ps[1].Subscribe(ctx, topic, func(peer.ID, []byte) { gotB.Add(1) }); err != nil {
				t.Fatal(err)
			}
			// Eve is connected to both and subscribes to the name she was told.
			if tc.floodsub {
				fs, err := pubsub.NewFloodSub(ctx, eve.h)
				if err != nil {
					t.Fatal(err)
				}
				tp, err := fs.Join(topic)
				if err != nil {
					t.Fatal(err)
				}
				sub, err := tp.Subscribe()
				if err != nil {
					t.Fatal(err)
				}
				go func() {
					for {
						if _, err := sub.Next(ctx); err != nil {
							return
						}
						gotEve.Add(1)
					}
				}()
			} else if err := ps[2].Subscribe(ctx, topic, func(peer.ID, []byte) { gotEve.Add(1) }); err != nil {
				t.Fatal(err)
			}
			for _, pair := range [][2]*Host{{a, b}, {eve, a}, {eve, b}} {
				if err := pair[0].Connect(ctx, pair[1].AddrInfo()); err != nil {
					t.Fatal(err)
				}
			}
			// Publish from both ends for longer than several heartbeats, so
			// floods, mesh forwards and gossip all get their turn.
			deadline := time.Now().Add(6 * time.Second)
			for i := 0; time.Now().Before(deadline); i++ {
				_ = ps[0].Publish(ctx, topic, []byte(fmt.Sprintf("a-%d", i)))
				_ = ps[1].Publish(ctx, topic, []byte(fmt.Sprintf("b-%d", i)))
				time.Sleep(150 * time.Millisecond)
			}
			if gotB.Load() == 0 {
				t.Fatal("the pair no longer hear each other")
			}
			switch n := gotEve.Load(); {
			case !gated && n == 0:
				t.Fatal("expected an ungated topic to reach any subscriber; the test proves nothing")
			case gated && n != 0:
				t.Fatalf("a peer outside the gate was sent %d messages", n)
			}
		})
	}
}
