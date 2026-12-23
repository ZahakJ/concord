package net

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/protocol"

	"github.com/ZahakJ/concord/internal/identity"
)

// TestPagePairStream (slice 5): the connecting stream carries framed
// messages both ways between two hosts on loopback, the issuer sees the
// scanner's authenticated peer id, and a frame above the bound is refused.
func TestPagePairStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	host := func() *Host {
		id, err := identity.Generate()
		if err != nil {
			t.Fatal(err)
		}
		h, err := New(ctx, Config{Identity: id, ListenAddrs: []string{"/ip4/127.0.0.1/tcp/0"}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h
	}
	issuer, scanner := host(), host()
	got := make(chan string, 2)
	issuer.HandlePagePair(func(ctx context.Context, st *PagePairStream) {
		got <- st.Remote().String()
		b, err := st.Recv()
		if err != nil {
			got <- "recv: " + err.Error()
			return
		}
		if err := st.Send(append([]byte("echo "), b...)); err != nil {
			got <- "send: " + err.Error()
		}
		_, err = st.Recv() // the scanner's too-big frame is never written
		got <- "end"
		_ = err
	})
	st, err := scanner.OpenPagePair(ctx, issuer.AddrInfo())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Send([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	b, err := st.Recv()
	if err != nil || !bytes.Equal(b, []byte("echo hello")) {
		t.Fatalf("%q %v", b, err)
	}
	if who := <-got; who != scanner.PeerID().String() {
		t.Fatalf("the issuer saw %s", who)
	}
	if err := st.Send(make([]byte, maxPagePairFrame+1)); err == nil {
		t.Fatal("a frame above the bound was sent")
	}
}

// TestPagePairUnhandled (fix round 5, the page-pair leak): with no handler
// registered the host names no page-pair protocol, in its mux or to a
// connected peer by identify, and a stream for it gets the stock
// "protocol not supported"; registered, it is named and answers;
// unregistered again, it is gone from both and refused the same way.
func TestPagePairUnhandled(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	host := func() *Host {
		id, err := identity.Generate()
		if err != nil {
			t.Fatal(err)
		}
		h, err := New(ctx, Config{Identity: id, ListenAddrs: []string{"/ip4/127.0.0.1/tcp/0"}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h
	}
	issuer, scanner := host(), host()
	if err := scanner.h.Connect(ctx, issuer.AddrInfo()); err != nil {
		t.Fatal(err)
	}
	named := func() bool {
		ps, err := scanner.h.Peerstore().GetProtocols(issuer.PeerID())
		return err == nil && slices.Contains(ps, pagePairProtocol)
	}
	identified := func() bool {
		ps, err := scanner.h.Peerstore().GetProtocols(issuer.PeerID())
		return err == nil && len(ps) > 0
	}
	eventually := func(what string, f func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !f(); {
			if time.Now().After(end) {
				t.Fatal(what)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	inMux := func() bool { return slices.Contains(issuer.h.Mux().Protocols(), protocol.ID(pagePairProtocol)) }
	refused := func() {
		t.Helper()
		s, err := scanner.h.NewStream(ctx, issuer.PeerID(), pagePairProtocol)
		if err == nil {
			_ = s.Reset()
			t.Fatal("a page-pair stream opened with no handler")
		}
		if !strings.Contains(err.Error(), "protocols not supported") {
			t.Fatalf("not the stock refusal: %v", err)
		}
		if st, err := scanner.OpenPagePair(ctx, issuer.AddrInfo()); !errors.Is(err, ErrLinkPeerTooOld) {
			if st != nil {
				_ = st.Close()
			}
			t.Fatalf("OpenPagePair with no handler: %v", err)
		}
	}
	eventually("identify never ran", identified)
	if inMux() || named() {
		t.Fatal("page-pair named with no handler")
	}
	refused()
	issuer.HandlePagePair(func(ctx context.Context, st *PagePairStream) {
		b, err := st.Recv()
		if err == nil {
			_ = st.Send(b)
		}
	})
	if !inMux() {
		t.Fatal("not in the mux once handled")
	}
	eventually("identify never named page-pair", named)
	st, err := scanner.OpenPagePair(ctx, issuer.AddrInfo())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Send([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	if b, err := st.Recv(); err != nil || string(b) != "hi" {
		t.Fatalf("%q %v", b, err)
	}
	_ = st.Close()
	issuer.UnhandlePagePair()
	if inMux() {
		t.Fatal("still in the mux once unhandled")
	}
	eventually("identify still names page-pair", func() bool { return !named() })
	refused()
}
