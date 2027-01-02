package net

import (
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/p2p/muxer/yamux"
)

// How often a stream-multiplexed connection (TCP, WebSocket, and every relay
// circuit, which is multiplexed end to end whatever carries it) is probed, and
// how long the probe may go unanswered, before the connection is closed.
//
// The library's 30 seconds is too slow for a chat. A path can stop carrying
// packets without a reset: a router drops the mapping, a machine sleeps, the
// front of the rendezvous loses its backhaul. Until a probe fails the peer
// still counts as connected, so everything published to it is written into a
// dead socket, and nothing is left in its mailbox either, because a connected
// peer is not an offline one. Measured on two devices whose only path is the
// relay, with one leg gone dark: neither side noticed for up to 40 seconds,
// and everything said in that time, and until the link was made again, arrived
// in one batch about a minute later.
//
// A desktop probes every 10 seconds, which finds a dead path in 20 at most.
// A probe is twelve bytes each way per connection. A phone keeps the
// library's pace: each probe wakes the radio, and the system tells a phone
// when its network changes (see SetBackground and the network kick).
const (
	desktopKeepAlive = 10 * time.Second
	mobileKeepAlive  = 30 * time.Second
	keepAliveTimeout = 10 * time.Second
)

// keepAliveFor returns the probe interval for this kind of device.
func keepAliveFor(mobile bool) time.Duration {
	if mobile {
		return mobileKeepAlive
	}
	return desktopKeepAlive
}

// muxerOption is the stream multiplexer with Concord's probe pace. Everything
// else is the library's configuration, copied, not shared: the default
// transport is a package variable other hosts in the process read.
func muxerOption(mobile bool) libp2p.Option {
	cfg := *yamux.DefaultTransport.Config()
	cfg.EnableKeepAlive = true
	cfg.KeepAliveInterval = keepAliveFor(mobile)
	cfg.ConnectionWriteTimeout = keepAliveTimeout
	return libp2p.Muxer(yamux.ID, (*yamux.Transport)(&cfg))
}
