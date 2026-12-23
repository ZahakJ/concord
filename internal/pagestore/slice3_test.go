package pagestore

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	p2pcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peerstore"
)

// TestIssueChecksClock (fix check 2b r2, I3; review 3a, M1): a device that
// took the key from a contact never calls TokenKey, so `issue` checks the
// clock itself: the store states its clock first and the device sends the
// code only if it is within TokenSkew. A device six minutes off either way
// gets ErrStoreClock and the code is not spent: the same code then buys
// its token four minutes off.
func TestIssueChecksClock(t *testing.T) {
	clk := newClock()
	n := startNode(t, tokenConfig(t, clk))
	code, _ := n.st.NewCode()
	for _, off := range []time.Duration{6 * time.Minute, -6 * time.Minute, 301 * time.Second} {
		devClk := &clock{t: clk.Now().Add(off)}
		_, blinded, _ := NewTokenRequest(testTokens(t, 0).Public(), []byte(n.h.ID()), Period(devClk.Now()))
		if _, err := n.client(devClk).Issue(ctx(t), code, blinded); !errors.Is(err, ErrStoreClock) {
			t.Fatalf("a device %s off: %v", off, err)
		}
	}
	devClk := &clock{t: clk.Now().Add(4 * time.Minute)}
	_, blinded, _ := NewTokenRequest(testTokens(t, 0).Public(), []byte(n.h.ID()), Period(devClk.Now()))
	if _, err := n.client(devClk).Issue(ctx(t), code, blinded); err != nil {
		t.Fatalf("four minutes off, the same code: %v", err)
	}
}

// TestIssueShowsNoClock (review 3a, M1; the reviewer's TestProbeClockShown):
// nothing in an `issue` request carries the device's clock, and the code is
// sent only after the store has stated a clock the device agrees with. A
// recording store sees the header's fields; given a clock six minutes off,
// or none, it receives not one byte of the body.
func TestIssueShowsNoClock(t *testing.T) {
	clk := newClock()
	rk, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
	rec, err := NewHost(rk, []string{testListen})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	type got struct {
		fields map[string]json.RawMessage
		body   int
	}
	var storeTime atomic.Int64
	ch := make(chan got, 4)
	rec.SetStreamHandler(Protocol, func(s network.Stream) {
		defer s.Close()
		_ = s.SetDeadline(time.Now().Add(10 * time.Second))
		var hdr [4]byte
		if _, err := io.ReadFull(s, hdr[:]); err != nil {
			return
		}
		raw := make([]byte, binary.BigEndian.Uint32(hdr[:]))
		if _, err := io.ReadFull(s, raw); err != nil {
			return
		}
		var g got
		_ = json.Unmarshal(raw, &g.fields)
		_ = writeHeader(s, Response{Time: storeTime.Load()})
		b, _ := io.ReadAll(s)
		g.body = len(b)
		ch <- g
		_ = writeHeader(s, Response{})
	})
	st := inProcessTokenStore(t, clk, "node")
	code, _ := st.NewCode()
	_, blinded, _ := NewTokenRequest(testTokens(t, 0).Public(), []byte(rec.ID()), Period(clk.Now()))
	k, _, _ := p2pcrypto.GenerateEd25519Key(rand.Reader)
	h, err := NewHost(k, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	h.Peerstore().AddAddrs(rec.ID(), rec.Addrs(), peerstore.PermanentAddrTTL)
	for _, c := range []struct {
		store  int64
		dev    time.Duration
		body   bool
		expect error
	}{
		{clk.Now().Unix(), 37 * time.Second, true, ErrRefused},
		{clk.Now().Unix(), -212 * time.Second, true, ErrRefused},
		{clk.Now().Add(6 * time.Minute).Unix(), 0, false, ErrStoreClock},
		{0, 0, false, ErrRefused},
	} {
		storeTime.Store(c.store)
		dev := &clock{t: clk.Now().Add(c.dev)}
		_, err := (&Client{H: h, Node: rec.ID(), Now: dev.Now}).Issue(ctx(t), code, blinded)
		if !errors.Is(err, c.expect) {
			t.Fatalf("store %d, device %s off: %v", c.store, c.dev, err)
		}
		select {
		case g := <-ch:
			for f := range g.fields {
				if f != "v" && f != "len" {
					t.Errorf("an issue request carries %q: %s", f, g.fields[f])
				}
			}
			if want := 0; !c.body && g.body != want {
				t.Errorf("store clock %d: the device sent %d bytes of body", c.store, g.body)
			}
			if c.body && g.body != tokenCodeLen+len(blinded) {
				t.Errorf("the body: %d bytes", g.body)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no request seen")
		}
	}
}

// TestHeadsSpanRefusedByClient: the client refuses any `since` but the six
// before it dials (§10 slice 3).
func TestHeadsSpanRefusedByClient(t *testing.T) {
	c := &Client{} // no host: a dial would panic
	for _, bad := range []string{"", "2h", "ALL", "86400", "1h "} {
		if _, err := c.Heads(ctx(t), bad, 1<<20); err != ErrSpan {
			t.Fatalf("since %q: %v", bad, err)
		}
	}
}
