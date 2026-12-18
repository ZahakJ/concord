package pubsub

// Concord's patch (PATCHES.md): a peer the peer filter turns away for a topic
// is sent none of that topic's messages, by any path. These tests put the
// router in the states that used to leak and publish into them; each fails
// on the unpatched router.

import (
	"context"
	"crypto/rand"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

const concordTopic = "concord/c/the-pair's-topic"

func concordOutsider(t *testing.T) peer.ID {
	t.Helper()
	_, pub, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// inLoop runs fn on the router's event loop and waits for it.
func inLoop(t *testing.T, ps *PubSub, fn func()) {
	t.Helper()
	done := make(chan struct{})
	select {
	case ps.eval <- func() { fn(); close(done) }:
	case <-time.After(10 * time.Second):
		t.Fatal("the event loop did not take the call")
	}
	<-done
}

// gatedRouter is one gossipsub node subscribed to concordTopic, whose peer
// filter turns away `outsider` on that topic, with a send queue for the
// outsider that the test reads. prepare puts the outsider into router state.
func gatedRouter(t *testing.T, outsider peer.ID, prepare func(ps *PubSub, gs *GossipSubRouter)) (*PubSub, *Topic, *rpcQueue) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h := getDefaultHosts(t, 1)[0]
	ps := getGossipsub(ctx, h, WithPeerFilter(func(p peer.ID, topic string) bool {
		return topic != concordTopic || p != outsider
	}))
	tp, err := ps.Join(concordTopic)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tp.Subscribe(); err != nil {
		t.Fatal(err)
	}
	// Wait for the join to have made the topic's mesh.
	for joined := false; !joined; {
		inLoop(t, ps, func() { _, joined = ps.rt.(*GossipSubRouter).mesh[concordTopic] })
	}
	q := newRpcQueue(64)
	inLoop(t, ps, func() {
		gs := ps.rt.(*GossipSubRouter)
		ps.peers[outsider] = q
		if ps.topics[concordTopic] == nil {
			ps.topics[concordTopic] = map[peer.ID]peerTopicState{}
		}
		// The outsider's SUBSCRIBE has arrived.
		ps.topics[concordTopic][outsider] = peerTopicState{}
		prepare(ps, gs)
	})
	return ps, tp, q
}

func publishAndExpectNothing(t *testing.T, ps *PubSub, tp *Topic, q *rpcQueue) {
	t.Helper()
	for i := 0; i < 5; i++ {
		if err := tp.Publish(context.Background(), []byte{byte(i)}); err != nil {
			t.Fatal(err)
		}
	}
	// Let the event loop route all five before looking.
	inLoop(t, ps, func() {})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	for {
		rpc, err := q.Pop(ctx)
		if err != nil {
			return // nothing queued for the outsider
		}
		if len(rpc.GetPublish()) > 0 {
			t.Fatalf("the outsider was sent %d message(s) on a topic its filter refuses", len(rpc.GetPublish()))
		}
	}
}

// The window between a peer's SUBSCRIBE arriving and our own stream to it
// being up: the peer is in the topic, has a send queue, and has no protocol
// in gs.peers yet. The unpatched router took it for a floodsub peer and sent
// it every publish without asking the filter.
func TestConcordGateHoldsBeforeTheStreamIsUp(t *testing.T) {
	outsider := concordOutsider(t)
	ps, tp, q := gatedRouter(t, outsider, func(ps *PubSub, gs *GossipSubRouter) {
		delete(gs.peers, outsider)
	})
	publishAndExpectNothing(t, ps, tp, q)
}

// A peer that speaks floodsub is sent everything on a topic it names, and
// the unpatched router never asked the filter for it.
func TestConcordGateHoldsForAFloodsubPeer(t *testing.T) {
	outsider := concordOutsider(t)
	ps, tp, q := gatedRouter(t, outsider, func(ps *PubSub, gs *GossipSubRouter) {
		gs.peers[outsider] = FloodSubID
	})
	publishAndExpectNothing(t, ps, tp, q)
}

// A peer already in the mesh when the filter turns it away (a device that
// was removed) is sent nothing more, though it stays in the mesh until the
// next heartbeat prunes or it leaves.
func TestConcordGateHoldsForAMeshPeerTurnedAway(t *testing.T) {
	outsider := concordOutsider(t)
	ps, tp, q := gatedRouter(t, outsider, func(ps *PubSub, gs *GossipSubRouter) {
		gs.peers[outsider] = GossipSubID_v11
		if gs.mesh[concordTopic] == nil {
			gs.mesh[concordTopic] = map[peer.ID]struct{}{}
		}
		gs.mesh[concordTopic][outsider] = struct{}{}
	})
	publishAndExpectNothing(t, ps, tp, q)
}

// A peer that is let in is still sent everything: the test above is not
// passing because nothing is sent at all.
func TestConcordGateStillSendsToAnAdmittedPeer(t *testing.T) {
	outsider := concordOutsider(t)
	admitted := concordOutsider(t)
	ps, tp, _ := gatedRouter(t, outsider, func(ps *PubSub, gs *GossipSubRouter) {})
	q := newRpcQueue(64)
	inLoop(t, ps, func() {
		gs := ps.rt.(*GossipSubRouter)
		ps.peers[admitted] = q
		ps.topics[concordTopic][admitted] = peerTopicState{}
		gs.peers[admitted] = GossipSubID_v11
		gs.mesh[concordTopic][admitted] = struct{}{}
	})
	if err := tp.Publish(context.Background(), []byte("hello")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		rpc, err := q.Pop(ctx)
		if err != nil {
			t.Fatal("an admitted mesh peer was sent nothing")
		}
		if len(rpc.GetPublish()) > 0 {
			return
		}
	}
}
