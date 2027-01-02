package mailbox

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
)

// A node that takes the request and never answers holds the caller only until
// its context ends. The caller reads its mailbox behind a lock.
func TestSilentNodeHoldsTheCallerNoLongerThanItsContext(t *testing.T) {
	node, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	held := make(chan network.Stream, 1)
	node.SetStreamHandler(Protocol, func(s network.Stream) { held <- s })
	caller, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer caller.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := caller.Connect(ctx, peer.AddrInfo{ID: node.ID(), Addrs: node.Addrs()}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := RequestOn(ctx, caller, node.ID(), Request{Op: "drain"})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("no answer was taken for one")
		}
	case <-time.After(6 * time.Second):
		t.Fatal("still waiting for a node that says nothing")
	}
	select {
	case s := <-held:
		_ = s.Reset()
	default:
		t.Fatal("setup: the node never saw the request")
	}
}

// An answer that is under way is not cut off at the end of the context: a full
// mailbox on a weak link takes longer, and would be asked for again for ever.
// One that stops half way is.
func TestASlowAnswerIsReadToItsEnd(t *testing.T) {
	was := answerGrace
	answerGrace = 2 * time.Second
	t.Cleanup(func() { answerGrace = was })
	node, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	caller, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer caller.Close()
	if err := caller.Connect(context.Background(), peer.AddrInfo{ID: node.ID(), Addrs: node.Addrs()}); err != nil {
		t.Fatal(err)
	}
	var full bytes.Buffer
	answer, _ := json.Marshal(Response{OK: true, Envelopes: []EnvelopeMsg{{ID: "1", Data: make([]byte, 12<<10)}}})
	_ = writeFrame(&full, answer)
	stop := make(chan struct{})
	defer close(stop)
	ask := func(whole bool) (Response, error) {
		node.SetStreamHandler(Protocol, func(s network.Stream) {
			defer s.Close()
			b := full.Bytes()
			_, _ = s.Write(b[:1000])
			if !whole {
				<-stop
				return
			}
			time.Sleep(1500 * time.Millisecond)
			_, _ = s.Write(b[1000:])
		})
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		return RequestOn(ctx, caller, node.ID(), Request{Op: "drain"})
	}
	if resp, err := ask(true); err != nil || len(resp.Envelopes) != 1 {
		t.Fatalf("a slow answer was not read: %v", err)
	}
	done := make(chan error, 1)
	go func() { _, err := ask(false); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("half an answer was taken for one")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("still waiting for the rest of an answer")
	}
}
