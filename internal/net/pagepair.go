package net

import (
	"context"
	"fmt"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
)

// pagePairProtocol is Social's connecting (SOCIAL §3.7, slice 5): the
// scanner of a page code dials the device that minted it, and the two
// exchange four framed messages on one stream (the scanner's keys, the
// issuer's answer and grant, the scanner's proof and grant, the issuer's
// acknowledgement). The app does all the cryptography; this is the pipe.
// It is registered only while Social is on and this device holds a live
// code (fix round 5): with none, identify names no Social protocol and a
// stream for it gets the stock "protocol not supported".
const pagePairProtocol protocol.ID = "/concord/page-pair/1.0.0"

// maxPagePairFrame bounds one frame: a sealed grant (8 KiB and its seal)
// in JSON, with an ML-KEM key or ciphertext beside it.
const maxPagePairFrame = 24 << 10

// pagePairLife is the whole exchange's deadline on either side.
const pagePairLife = time.Minute

// PagePairStream is one connecting exchange: framed messages each way.
type PagePairStream struct{ s network.Stream }

// Send writes one frame.
func (p *PagePairStream) Send(b []byte) error { return writeFrame(p.s, b, maxPagePairFrame) }

// Recv reads one frame.
func (p *PagePairStream) Recv() ([]byte, error) { return readFrame(p.s, maxPagePairFrame) }

// Close ends the stream.
func (p *PagePairStream) Close() error { return p.s.Close() }

// Remote is the other device's peer id, as the secure channel
// authenticated it.
func (p *PagePairStream) Remote() peer.ID { return p.s.Conn().RemotePeer() }

// HandlePagePair registers the issuer's side of connecting. The handler
// owns the stream for one exchange, under pagePairLife.
func (n *Host) HandlePagePair(handler func(ctx context.Context, st *PagePairStream)) {
	n.h.SetStreamHandler(pagePairProtocol, func(s network.Stream) {
		defer s.Close()
		_ = s.SetDeadline(time.Now().Add(pagePairLife))
		ctx, cancel := context.WithTimeout(n.ctx, pagePairLife)
		defer cancel()
		handler(ctx, &PagePairStream{s})
	})
}

// UnhandlePagePair unregisters it, and identify tells connected peers so.
func (n *Host) UnhandlePagePair() {
	n.h.RemoveStreamHandler(pagePairProtocol)
}

// OpenPagePair dials the issuer of a page code at the addresses the code
// gives and opens the connecting stream.
func (n *Host) OpenPagePair(ctx context.Context, issuer peer.AddrInfo) (*PagePairStream, error) {
	s, err := n.dialLinkStream(ctx, issuer, pagePairProtocol)
	if err != nil {
		return nil, fmt.Errorf("net: open page-pair stream: %w", err)
	}
	_ = s.SetDeadline(streamDeadline(ctx, pagePairLife))
	return &PagePairStream{s}, nil
}
