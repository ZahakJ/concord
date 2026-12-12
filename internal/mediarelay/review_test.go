package mediarelay

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pion/logging"
	"github.com/pion/turn/v4"
)

// allocOnce allocates with g and returns the pieces plus a closer.
func allocOnce(t *testing.T, g Grant) (*turn.Client, net.PacketConn, func(), error) {
	t.Helper()
	addr := strings.TrimSuffix(strings.TrimPrefix(g.URL, "turn:"), "?transport=tcp")
	tc, err := net.Dial("tcp", addr)
	if err != nil {
		return nil, nil, nil, err
	}
	lf := logging.NewDefaultLoggerFactory()
	lf.DefaultLogLevel = logging.LogLevelDisabled
	cl, err := turn.NewClient(&turn.ClientConfig{
		TURNServerAddr: addr, STUNServerAddr: addr,
		Username: g.Username, Password: g.Credential, Realm: realm,
		Conn: turn.NewSTUNConn(tc), LoggerFactory: lf, RTO: 200 * time.Millisecond,
	})
	if err != nil {
		_ = tc.Close()
		return nil, nil, nil, err
	}
	if err := cl.Listen(); err != nil {
		cl.Close()
		return nil, nil, nil, err
	}
	rc, err := cl.Allocate()
	if err != nil {
		cl.Close()
		_ = tc.Close()
		return nil, nil, nil, err
	}
	return cl, rc, func() { _ = rc.Close(); cl.Close(); _ = tc.Close() }, nil
}

// R1: used credentials are never retired, so the fifth peer connection of a
// call (reconnects, a group call, rejoining peers) gets no relay at all.
func TestReviewUsedGrantsExhaustQuota(t *testing.T) {
	r := newRig(t)
	_, cl := r.phone(t, true)
	for i := 0; i < maxGrantsPerPeer; i++ {
		g, err := cl.Grant(context.Background(), r.desk.ID(), testChannel)
		if err != nil {
			t.Fatalf("grant %d: %v", i+1, err)
		}
		_, _, closeIt, err := allocOnce(t, g)
		if err != nil {
			t.Fatalf("alloc %d: %v", i+1, err)
		}
		closeIt() // the connection is gone; its credential stays "used" for good
	}
	deadline := time.Now().Add(3 * time.Second)
	for r.srv.Stats().Streams != 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if n := r.srv.Stats().Streams; n != 0 {
		t.Fatalf("streams still open: %d", n)
	}
	if _, err := cl.Grant(context.Background(), r.desk.ID(), testChannel); err != nil {
		t.Fatalf("BUG: no live stream, yet a fresh credential is refused: %v", err)
	}
}

// R2: every relayed address shares one IP and pion keys permissions by IP, so
// a third call member reaches an allocation that never permitted it.
func TestReviewThirdMemberInjects(t *testing.T) {
	r := newRig(t)
	_, alice := r.phone(t, true)
	_, mallory := r.phone(t, true)
	ag, _ := alice.Grant(context.Background(), r.desk.ID(), testChannel)
	mg, _ := mallory.Grant(context.Background(), r.desk.ID(), testChannel)
	dg, _ := r.srv.LocalGrant(testChannel)
	ac, arc, _, err := allocOnce(t, ag)
	if err != nil {
		t.Fatal(err)
	}
	dc, drc, _, err := allocOnce(t, dg)
	if err != nil {
		t.Fatal(err)
	}
	mc, mrc, _, err := allocOnce(t, mg)
	if err != nil {
		t.Fatal(err)
	}
	pair(t, arc, drc, ac, dc) // alice permits the desk's address only
	if err := mc.CreatePermission(arc.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	got := make(chan net.Addr, 1)
	go func() {
		buf := make([]byte, 1500)
		_ = arc.SetReadDeadline(time.Now().Add(3 * time.Second))
		for {
			n, from, err := arc.ReadFrom(buf)
			if err != nil {
				got <- nil
				return
			}
			if string(buf[:n]) == "injected" {
				got <- from
				return
			}
		}
	}()
	for i := 0; i < 5; i++ {
		_, _ = mrc.WriteTo([]byte("injected"), arc.LocalAddr())
		time.Sleep(100 * time.Millisecond)
	}
	if from := <-got; from != nil {
		t.Fatalf("BUG: alice permitted only %s, yet received a packet from mallory's %s", drc.LocalAddr(), from)
	}
}

// R3: the synthetic client address wraps after 15,000,000 streams; a second
// stream on the same address takes over the first one's table entry and
// five-tuple.
func TestReviewSyntheticAddressCollision(t *testing.T) {
	r := newRig(t)
	ah, alice := r.phone(t, true)
	mh, mallory := r.phone(t, true)
	ag, _ := alice.Grant(context.Background(), r.desk.ID(), testChannel)
	mg, _ := mallory.Grant(context.Background(), r.desk.ID(), testChannel)
	ac, arc, _, err := allocOnce(t, ag) // seq 1 -> 198.51.100.1:1025
	if err != nil {
		t.Fatal(err)
	}
	r.srv.mu.Lock()
	c := r.srv.calls[testChannel]
	r.srv.seq += 250*60000 - 1 // what 15,000,000 opened-and-closed streams do
	r.srv.mu.Unlock()
	c.mu.Lock()
	var key string
	for k := range c.conns {
		key = k
	}
	c.mu.Unlock()

	_, _, closeM, merr := allocOnce(t, mg)
	c.mu.Lock()
	owner := c.conns[key].peer
	n := len(c.conns)
	c.mu.Unlock()
	t.Logf("mallory's allocate on the colliding address: %v; table entries %d; streams %d", merr, n, r.srv.Stats().Streams)
	if owner == mh.ID() {
		t.Errorf("BUG: alice's address %s now belongs to mallory in the table", key)
	}
	_ = ah
	if closeM != nil {
		closeM()
	}
	time.Sleep(500 * time.Millisecond)
	// Alice's live connection can no longer authenticate.
	if err := ac.CreatePermission(&net.UDPAddr{IP: relayIP, Port: 49999}); err != nil {
		t.Errorf("BUG: alice's live allocation broke after the collision: %v", err)
	}
	_ = arc
}
