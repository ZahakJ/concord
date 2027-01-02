package net

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/host/autorelay"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	pbv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/pb"
	"github.com/multiformats/go-multiaddr"
)

// linkwatch.go: what the app's link journal (internal/app/linkjournal.go)
// hears from the transport. Two things: that the set of connections to some
// peer changed, and what happened to this device's relay reservation. Both
// are told without an address: a connection is described by its kind alone
// (LinkKind), and a refused reservation by a closed list of reasons.

// OnConnChange registers f to be told, on every connection that opens or
// closes, which peer it was to. Unlike OnPeerConnected it fires for every
// connection, not only the first and last, so a relayed link gaining a
// direct one beside it is heard. f runs on libp2p's notification path: it
// must return at once (hand the peer to a goroutine). One function; a second
// call replaces the first.
func (n *Host) OnConnChange(f func(peer.ID)) {
	n.connChange.Store(&f)
}

func (n *Host) fireConnChange(p peer.ID) {
	if f := n.connChange.Load(); f != nil {
		(*f)(p)
	}
}

// Reservation events, as OnRelayReservation reports them.
const (
	ReservationGained  = "relay reservation gained"
	ReservationLost    = "relay reservation lost"
	ReservationRefused = "relay reservation refused"
	// ReservationRenewRefused: a reservation held could not be renewed.
	// AutoRelay drops it first, so a ReservationLost comes just before.
	ReservationRenewRefused = "relay reservation renewal refused"
)

// OnRelayReservation registers f to hear this device's relay reservations
// come and go (event is one of the Reservation* constants; reason, for a
// refusal, one of ReservationReason's). One function; a second call replaces
// the first. A no-op on a host without AutoRelay.
func (n *Host) OnRelayReservation(f func(event, reason string)) {
	if n.relayTrace != nil {
		n.relayTrace.cb.Store(&f)
	}
}

// relayTracer is AutoRelay's metrics tracer with the reservation events
// passed on to the app. Everything else goes to the library's own tracer,
// which is the one AutoRelay would have had without this option.
type relayTracer struct {
	autorelay.MetricsTracer
	cb atomic.Pointer[func(event, reason string)]
}

func newRelayTracer() *relayTracer {
	return &relayTracer{MetricsTracer: autorelay.NewMetricsTracer()}
}

func (t *relayTracer) tell(event, reason string) {
	if f := t.cb.Load(); f != nil {
		(*f)(event, reason)
	}
}

func (t *relayTracer) ReservationRequestFinished(isRefresh bool, err error) {
	t.MetricsTracer.ReservationRequestFinished(isRefresh, err)
	switch {
	case err == nil && !isRefresh:
		t.tell(ReservationGained, "")
	case err != nil && isRefresh:
		t.tell(ReservationRenewRefused, ReservationReason(err))
	case err != nil:
		t.tell(ReservationRefused, ReservationReason(err))
	}
}

func (t *relayTracer) ReservationEnded(cnt int) {
	t.MetricsTracer.ReservationEnded(cnt)
	for i := 0; i < cnt; i++ {
		t.tell(ReservationLost, "")
	}
}

// ReservationReason maps a reservation error to a closed list. The error
// itself names the relay and the addresses tried, which the journal must not
// carry.
func ReservationReason(err error) string {
	var re client.ReservationError
	if errors.As(err, &re) {
		switch re.Status {
		case pbv2.Status_RESERVATION_REFUSED:
			return "refused by the relay"
		case pbv2.Status_RESOURCE_LIMIT_EXCEEDED:
			return "relay full"
		case pbv2.Status_PERMISSION_DENIED:
			return "not permitted by the relay"
		case pbv2.Status_CONNECTION_FAILED:
			// What the client library files every failure of its own under.
		default:
			return "relay answered with an error"
		}
	}
	msg := err.Error()
	switch {
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(msg, "deadline") || strings.Contains(msg, "timeout"):
		return "timed out"
	case strings.Contains(msg, "failed to connect"):
		return "could not connect to the relay"
	case strings.Contains(msg, "protocols not supported") || strings.Contains(msg, "protocol not supported"):
		return "the peer does not relay"
	case strings.Contains(msg, "reset") || strings.Contains(msg, "closed") || strings.Contains(msg, "EOF"):
		return "cut off"
	default:
		return "another error"
	}
}

// LinkKind describes one connection without its address: how it travels
// ("direct-v4", "direct-v6", "direct-dns", or "relay" for a circuit), which
// door it came through (tcp, quic, ws, wss, webtransport, webrtc; for a
// circuit, the door to the relay), and "limited" for a metered circuit.
// Only the protocol codes of the multiaddr are read, never a value in it.
func LinkKind(c network.Conn) string {
	path, door := "", ""
	relayed, tls := false, false
	multiaddr.ForEach(c.RemoteMultiaddr(), func(comp multiaddr.Component) bool {
		switch comp.Protocol().Code {
		case multiaddr.P_CIRCUIT:
			relayed = true
		case multiaddr.P_IP4:
			if path == "" {
				path = "direct-v4"
			}
		case multiaddr.P_IP6:
			if path == "" {
				path = "direct-v6"
			}
		case multiaddr.P_DNS, multiaddr.P_DNS4, multiaddr.P_DNS6, multiaddr.P_DNSADDR:
			if path == "" {
				path = "direct-dns"
			}
		case multiaddr.P_TCP:
			if door == "" {
				door = "tcp"
			}
		case multiaddr.P_QUIC_V1, multiaddr.P_QUIC:
			door = "quic"
		case multiaddr.P_WS:
			door = "ws"
		case multiaddr.P_WSS:
			door = "wss"
		case multiaddr.P_TLS:
			tls = true
		case multiaddr.P_WEBTRANSPORT:
			door = "webtransport"
		case multiaddr.P_WEBRTC_DIRECT, multiaddr.P_WEBRTC:
			door = "webrtc"
		}
		return true
	})
	if tls && door == "ws" {
		door = "wss"
	}
	if relayed {
		path = "relay"
	}
	if path == "" {
		path = "other"
	}
	kind := path
	if door != "" {
		kind += " " + door
	}
	if c.Stat().Limited {
		kind += " limited"
	}
	return kind
}

// LinkKinds describes every connection open to p right now: each distinct
// LinkKind once, sorted, with "×n" after one that n connections share
// ("direct-v4 quic ×2 + relay tcp"); "" when there is none.
func (n *Host) LinkKinds(p peer.ID) string {
	conns := n.h.Network().ConnsToPeer(p)
	if len(conns) == 0 {
		return ""
	}
	count := map[string]int{}
	for _, c := range conns {
		count[LinkKind(c)]++
	}
	kinds := make([]string, 0, len(count))
	for k, c := range count {
		if c > 1 {
			k += " ×" + strconv.Itoa(c)
		}
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	return strings.Join(kinds, " + ")
}

// LinkShape is kinds (a LinkKinds answer) without the counts: which kinds of
// connection there are, not how many of each.
func LinkShape(kinds string) string {
	if kinds == "" {
		return ""
	}
	parts := strings.Split(kinds, " + ")
	for i, k := range parts {
		if j := strings.Index(k, " ×"); j >= 0 {
			parts[i] = k[:j]
		}
	}
	return strings.Join(parts, " + ")
}
