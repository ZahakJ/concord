package pagestore

import (
	"slices"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// TestExpiryOnMark (fix check 3a, N2 and the expiry): a signed request's
// default expiry is the next five-minute mark after now plus five minutes,
// whatever the second, so it does not carry the device's clock to the
// second; a store whose clock is up to just under TokenSkew either side of
// the device's takes it. Ahead, set, is to the second.
func TestExpiryOnMark(t *testing.T) {
	base := newClock().Now().Unix()
	for s := int64(0); s < 2*ExpiryMark; s++ {
		now := time.Unix(base+s, 0)
		c := &Client{Now: func() time.Time { return now }}
		e := c.expiry()
		if e%ExpiryMark != 0 || e-now.Unix() <= 5*60 || e-now.Unix() > 10*60 {
			t.Fatalf("now %d: expiry %d (%d ahead)", now.Unix(), e, e-now.Unix())
		}
	}
	at := time.Unix(base+7, 0)
	if e := (&Client{Now: func() time.Time { return at }, Ahead: time.Minute}).expiry(); e != at.Unix()+60 {
		t.Fatalf("Ahead set: %d", e-at.Unix())
	}

	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	setup(t, n, c, o)
	v := uint64(3)
	for _, off := range []time.Duration{-299 * time.Second, 0, 299 * time.Second} {
		for i := 0; i < 6; i++ {
			clk.Add(53 * time.Second)
			dev := &clock{t: clk.Now().Add(off)}
			d := &Client{H: c.H, Node: c.Node, Now: dev.Now}
			if err := d.Renew(ctx(t), o.A, v); err != nil {
				t.Fatalf("a device %s off, at %d: %v", off, clk.Now().Unix()%ExpiryMark, err)
			}
			v++
		}
	}
}

// TestStoreForgetsSessions (review 3a, L5, held in this package's own
// tests; fix check 3a, mutant V-L5ps): the store's peerstore forgets a
// session's key once its connection ends, and Held stops listing it.
func TestStoreForgetsSessions(t *testing.T) {
	clk := newClock()
	n := startNode(t, testConfig(t.TempDir(), clk))
	held := func(p peer.ID) bool {
		return slices.Contains(n.st.Held(), "peer:"+p.String()) || slices.Contains(n.h.Peerstore().PeersWithKeys(), p)
	}
	var gone []peer.ID
	for i := 0; i < 5; i++ {
		c := n.client(clk)
		if err := c.H.Connect(ctx(t), peer.AddrInfo{ID: n.h.ID(), Addrs: n.h.Addrs()}); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(5 * time.Second); !held(c.H.ID()); {
			if time.Now().After(deadline) {
				t.Fatalf("an open session is not held: %v", n.st.Held())
			}
			time.Sleep(20 * time.Millisecond)
		}
		if err := c.H.Network().ClosePeer(n.h.ID()); err != nil {
			t.Fatal(err)
		}
		gone = append(gone, c.H.ID())
	}
	for deadline := time.Now().Add(5 * time.Second); slices.ContainsFunc(gone, held); {
		if time.Now().After(deadline) {
			t.Fatalf("closed sessions still held: %v", n.st.Held())
		}
		time.Sleep(50 * time.Millisecond)
	}
}
