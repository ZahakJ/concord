package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/ZahakJ/concord/internal/mailbox"
)

// A contact link's mailbox is reached from a throwaway libp2p host: one with
// the link's own identity when the owner drains it, and one with a fresh key
// when a stranger deposits a request. Neither listens, joins the DHT or uses a
// relay, and each is closed after its requests. So the node sees the link's
// identity drain its box, and a key it never sees again deposit into it; the
// requester never connects to any device of the owner (docs/CONTACT-LINKS.md).

// contactNodesAnyAddr lets a test's rendezvous on 127.0.0.1 through the
// address check. Nothing in the product sets it.
var contactNodesAnyAddr atomic.Bool

var errContactNodeAddr = errors.New("app: that rendezvous is on a private or local address")

// contactNodeInfo parses a rendezvous address from a contact link and refuses
// one that is, or resolves to, a loopback, private, link-local or unspecified
// address: a link must not make the requester's app dial into its own network.
func contactNodeInfo(ctx context.Context, addr string) (*peer.AddrInfo, error) {
	ai, err := peer.AddrInfoFromString(addr)
	if err != nil || len(ai.Addrs) == 0 {
		return nil, fmt.Errorf("app: bad rendezvous address in the link")
	}
	if contactNodesAnyAddr.Load() {
		return ai, nil
	}
	for _, a := range ai.Addrs {
		var host string
		ma.ForEach(a, func(c ma.Component) bool {
			switch c.Protocol().Code {
			case ma.P_IP4, ma.P_IP6, ma.P_DNS, ma.P_DNS4, ma.P_DNS6, ma.P_DNSADDR:
				host = c.Value()
				return false
			}
			return true
		})
		if host == "" {
			return nil, errContactNodeAddr
		}
		ips := []netip.Addr{}
		if ip, err := netip.ParseAddr(host); err == nil {
			ips = append(ips, ip)
		} else {
			rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			found, err := net.DefaultResolver.LookupNetIP(rctx, "ip", host)
			cancel()
			if err != nil || len(found) == 0 {
				return nil, fmt.Errorf("app: could not find the rendezvous %s", host)
			}
			ips = append(ips, found...)
		}
		for _, ip := range ips {
			ip = ip.Unmap()
			if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() ||
				ip.IsMulticast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
				return nil, errContactNodeAddr
			}
		}
	}
	return ai, nil
}

// contactAtNode runs mailbox requests at one rendezvous, in order, from a
// throwaway host whose identity is ident (a fresh key when nil). It returns
// one response per request; it stops at the first transport error. Calls are
// serialised: one throwaway host at a time.
func (s *Service) contactAtNode(addr string, ident ed25519.PrivateKey, reqs ...mailbox.Request) ([]mailbox.Response, error) {
	s.contactHostMu.Lock()
	defer s.contactHostMu.Unlock()
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	defer cancel()
	ai, err := contactNodeInfo(ctx, addr)
	if err != nil {
		return nil, err
	}
	var key crypto.PrivKey
	if ident == nil {
		key, _, err = crypto.GenerateEd25519Key(rand.Reader)
	} else {
		key, err = crypto.UnmarshalEd25519PrivateKey(ident)
	}
	if err != nil {
		return nil, err
	}
	h, err := libp2p.New(
		libp2p.Identity(key),
		libp2p.NoListenAddrs,
		libp2p.Security(noise.ID, noise.New),
		libp2p.DisableRelay(),
		libp2p.Ping(false),
	)
	if err != nil {
		return nil, err
	}
	defer h.Close()
	if err := h.Connect(ctx, *ai); err != nil {
		return nil, fmt.Errorf("app: could not reach the rendezvous: %w", err)
	}
	out := make([]mailbox.Response, 0, len(reqs))
	for _, r := range reqs {
		resp, err := mailbox.RequestOn(ctx, h, ai.ID, r)
		if err != nil {
			return out, err
		}
		out = append(out, resp)
	}
	return out, nil
}

// contactDepositTTL is how long a node keeps a request or a reply: the
// mailbox's default.
const contactDepositTTL = 14 * 24 * time.Hour

// contactDeposit puts env in the box with tag at one node, from a fresh key.
func (s *Service) contactDeposit(addr, tag string, env []byte) error {
	rs, err := s.contactAtNode(addr, nil, mailbox.Request{
		Op: "deposit", Target: tag, Envelope: env, TTLSeconds: int64(contactDepositTTL.Seconds()),
	})
	if err != nil {
		return err
	}
	if len(rs) != 1 || !rs[0].OK {
		return fmt.Errorf("app: the rendezvous did not take it")
	}
	return nil
}

// contactDrain registers ident's box at one node and returns what waits in
// it. Nothing is acked here: see contactAck.
func (s *Service) contactDrain(addr string, ident ed25519.PrivateKey) ([]mailbox.EnvelopeMsg, error) {
	rs, err := s.contactAtNode(addr, ident,
		mailbox.Request{Op: "register"},
		mailbox.Request{Op: "drain"})
	if err != nil {
		return nil, err
	}
	if len(rs) != 2 || !rs[0].OK {
		return nil, fmt.Errorf("app: the rendezvous did not register the link")
	}
	return rs[1].Envelopes, nil
}

// contactRegister registers ident's box at one node, so it takes deposits.
func (s *Service) contactRegister(addr string, ident ed25519.PrivateKey) error {
	rs, err := s.contactAtNode(addr, ident, mailbox.Request{Op: "register"})
	if err != nil {
		return err
	}
	if len(rs) != 1 || !rs[0].OK {
		return fmt.Errorf("app: the rendezvous did not register the link")
	}
	return nil
}

// contactAck deletes envelopes from ident's box at one node.
func (s *Service) contactAck(addr string, ident ed25519.PrivateKey, ids []string) {
	if len(ids) == 0 {
		return
	}
	_, _ = s.contactAtNode(addr, ident, mailbox.Request{Op: "ack", AckIDs: ids})
}
