package main

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/peer"
	pbv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/pb"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/mailbox"
)

// The relay's reservations are counted as the relay reports them: held goes
// up on a new reservation (not a renewal) and down when any closes; refusals
// are counted since the last line.
func TestRelayCensusCountsReservations(t *testing.T) {
	rc := newRelayCensus(relay.NewMetricsTracer())
	rc.ReservationAllowed(false)
	rc.ReservationAllowed(false)
	rc.ReservationAllowed(true)
	rc.ReservationRequestHandled(pbv2.Status_OK)
	rc.ReservationRequestHandled(pbv2.Status_RESERVATION_REFUSED)
	rc.ReservationRequestHandled(pbv2.Status_PERMISSION_DENIED)
	rc.ReservationClosed(1)
	if held, refused := rc.take(); held != 1 || refused != 2 {
		t.Fatalf("held %d refused %d, want 1 and 2", held, refused)
	}
	if held, refused := rc.take(); held != 1 || refused != 0 {
		t.Fatalf("second line: held %d refused %d, want 1 and 0", held, refused)
	}
	rc.ReservationClosed(5)
	if held, _ := rc.take(); held != 0 {
		t.Fatalf("held %d after more closed than opened", held)
	}
}

// The census line is counts: it names no peer and no address, and carries
// every count asked for.
func TestCensusLineIsCountsOnly(t *testing.T) {
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	other, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := other.Connect(t.Context(), peerInfo(h)); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); len(h.Network().Conns()) < 1 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}

	var out bytes.Buffer
	rc := newRelayCensus(relay.NewMetricsTracer())
	rc.ReservationAllowed(false)
	censusPrinter(&out, h, rc)(mailbox.Census{Mailboxes: 4, Envelopes: 300, Bytes: 900 << 10, Crowded: 1, Heavy: 1, Registered48h: 9})
	line := strings.TrimSpace(out.String())
	t.Log(line)
	for _, leak := range []string{h.ID().String(), other.ID().String(), "127.0.0.1", "/ip4/", "/tcp/"} {
		if strings.Contains(line, leak) {
			t.Fatalf("the census line carries %q: %s", leak, line)
		}
	}
	want := regexp.MustCompile(`^census \S+: connections inbound 1 of \d+ \(all 1\); relay reservations held 1, refused since last line 0; peers advertising /libp2p/dcutr 0; mailboxes registered in 48h 9; mailbox boxes 4 holding 300 envelopes, 900 KiB; boxes over 170 envelopes 1, over 750 KiB 1$`)
	if !want.MatchString(line) {
		t.Fatalf("census line:\n%s\ndoes not match\n%s", line, want)
	}
	if inboundConnLimit() <= 0 {
		t.Fatal("no inbound connection limit")
	}
}

func peerInfo(h interface {
	ID() peer.ID
	Addrs() []multiaddr.Multiaddr
}) peer.AddrInfo {
	return peer.AddrInfo{ID: h.ID(), Addrs: h.Addrs()}
}
