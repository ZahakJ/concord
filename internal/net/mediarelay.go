package net

import (
	"context"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/mediarelay"
)

// OnMobile reports whether this binary runs on a phone. Phones never serve a
// media relay; they only use one.
func OnMobile() bool { return onMobile }

// ServeMediaRelay registers the call media relay's stream handler. Identify
// publishes the handler list, so registering it is the whole advertisement:
// a peer asks its own peerstore (ServesMediaRelay) and nothing is gossiped.
func (n *Host) ServeMediaRelay(handle network.StreamHandler) {
	n.h.SetStreamHandler(mediarelay.Protocol, handle)
}

// StopMediaRelay unregisters it, and identify tells connected peers so.
func (n *Host) StopMediaRelay() {
	n.h.RemoveStreamHandler(mediarelay.Protocol)
}

// ServesMediaRelay reports whether p advertised the media relay protocol.
func (n *Host) ServesMediaRelay(p peer.ID) bool {
	ok, err := n.h.Peerstore().SupportsProtocols(p, mediarelay.Protocol)
	return err == nil && len(ok) > 0
}

// OpenMediaRelay opens a media relay stream to p, over a relay circuit if that
// is the only connection there is.
func (n *Host) OpenMediaRelay(ctx context.Context, p peer.ID) (network.Stream, error) {
	return n.newStream(ctx, p, mediarelay.Protocol)
}

// IsMember reports whether p is protected as a member of a guild we share:
// the same test the circuit relay's memberACL applies.
func (n *Host) IsMember(p peer.ID) bool {
	return n.h.ConnManager().IsProtected(p, relayTag)
}

// HasDirect reports whether any connection to p is not a relay circuit.
// (LimitedOnly does not answer this: Concord's relays run unlimited circuits.)
func (n *Host) HasDirect(p peer.ID) bool {
	for _, c := range n.h.Network().ConnsToPeer(p) {
		if !mediarelay.OnCircuit(c) {
			return true
		}
	}
	return false
}
