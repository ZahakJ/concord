package main

import (
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	rcmgr "github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	pbv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/pb"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"

	"github.com/ZahakJ/concord/internal/mailbox"
)

// census.go: one line of counts in the node's log every ten minutes, and once
// at start, so a report of late messages can be set against what the node was
// carrying at the time. Counts only: no peer id, no address, no mailbox tag.
// It rides the mailbox's own GC tick (mailbox.Service.OnCensus), so the store
// is walked no more often than it already was, and it adds no endpoint and no
// listener: the line goes to the log the operator already reads.

// dcutrProtocol is what a peer that can hole-punch advertises.
const dcutrProtocol = "/libp2p/dcutr"

// relayCensus is the relay's metrics tracer with the reservation counts kept
// for the census line. Everything goes on to the library's own tracer, the
// one the relay would have had without this option.
type relayCensus struct {
	relay.MetricsTracer
	mu      sync.Mutex
	held    int
	refused int // since the last line
}

func newRelayCensus(inner relay.MetricsTracer) *relayCensus {
	return &relayCensus{MetricsTracer: inner}
}

func (r *relayCensus) ReservationAllowed(isRenewal bool) {
	r.MetricsTracer.ReservationAllowed(isRenewal)
	if !isRenewal {
		r.mu.Lock()
		r.held++
		r.mu.Unlock()
	}
}

func (r *relayCensus) ReservationClosed(cnt int) {
	r.MetricsTracer.ReservationClosed(cnt)
	r.mu.Lock()
	r.held -= cnt
	if r.held < 0 {
		r.held = 0
	}
	r.mu.Unlock()
}

func (r *relayCensus) ReservationRequestHandled(status pbv2.Status) {
	r.MetricsTracer.ReservationRequestHandled(status)
	if status != pbv2.Status_OK {
		r.mu.Lock()
		r.refused++
		r.mu.Unlock()
	}
}

// take reports the reservations held and those refused since the last take.
func (r *relayCensus) take() (held, refused int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	held, refused = r.held, r.refused
	r.refused = 0
	return held, refused
}

// inboundConnLimit is the system-wide inbound connection limit of the
// resource manager libp2p builds when given none, which is this node's: the
// same defaults, scaled the same way to this machine.
func inboundConnLimit() int {
	limits := rcmgr.DefaultLimits
	libp2p.SetDefaultServiceLimits(&limits)
	return int(limits.AutoScale().ToPartialLimitConfig().System.ConnsInbound)
}

// connCounts reports the node's inbound connections as the resource manager
// counts them, and all its connections.
func connCounts(h host.Host) (inbound, total int) {
	_ = h.Network().ResourceManager().ViewSystem(func(s network.ResourceScope) error {
		inbound = s.Stat().NumConnsInbound
		return nil
	})
	return inbound, len(h.Network().Conns())
}

// dcutrPeers counts connected peers that advertise hole punching.
func dcutrPeers(h host.Host) int {
	n := 0
	for _, p := range h.Network().Peers() {
		if ps, err := h.Peerstore().SupportsProtocols(p, dcutrProtocol); err == nil && len(ps) > 0 {
			n++
		}
	}
	return n
}

// censusLine is the log line, from counts alone.
func censusLine(at time.Time, inbound, limit, total, held, refused, dcutr int, c mailbox.Census) string {
	return fmt.Sprintf("census %s: connections inbound %d of %d (all %d); relay reservations held %d, refused since last line %d; peers advertising %s %d; mailboxes registered in 48h %d; mailbox boxes %d holding %d envelopes, %d KiB; boxes over %d envelopes %d, over %d KiB %d",
		at.UTC().Format(time.RFC3339), inbound, limit, total, held, refused, dcutrProtocol, dcutr,
		c.Registered48h, c.Mailboxes, c.Envelopes, c.Bytes>>10,
		mailbox.CrowdedEnvelopes, c.Crowded, mailbox.HeavyBytes>>10, c.Heavy)
}

// censusPrinter returns the mailbox's OnCensus hook: it adds the host's and
// the relay's counts to the mailbox's and writes the line to w.
func censusPrinter(w io.Writer, h host.Host, rc *relayCensus) func(mailbox.Census) {
	limit := inboundConnLimit()
	return func(c mailbox.Census) {
		inbound, total := connCounts(h)
		held, refused := rc.take()
		fmt.Fprintln(w, censusLine(time.Now(), inbound, limit, total, held, refused, dcutrPeers(h), c))
	}
}
