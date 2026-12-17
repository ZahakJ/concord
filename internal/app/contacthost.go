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
	"github.com/libp2p/go-libp2p/core/control"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	quic "github.com/libp2p/go-libp2p/p2p/transport/quic"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	ma "github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"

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

// contactPublicIP reports whether ip is an address a contact link's rendezvous
// may be dialled at: not loopback, private, link-local, CGNAT, unspecified,
// multicast or broadcast, nor any of those wrapped in an IPv6 form (mapped,
// IPv4-compatible, NAT64, 6to4).
func contactPublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.Is6() {
		b := ip.As16()
		switch {
		case netip.MustParsePrefix("64:ff9b::/96").Contains(ip),
			netip.MustParsePrefix("::/96").Contains(ip):
			v4 := netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})
			if !contactPublicIP(v4) {
				return false
			}
		case netip.MustParsePrefix("2002::/16").Contains(ip):
			v4 := netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]})
			if !contactPublicIP(v4) {
				return false
			}
		}
	}
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() ||
		ip.IsMulticast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	for _, p := range contactBlockedPrefixes {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

var contactBlockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("255.255.255.255/32"),
}

// contactNodeInfo parses a rendezvous address from a contact link. A
// /dnsaddr address is refused (it names other addresses nobody checked); the
// rest are checked again at dial time by contactGater, which is what holds
// against a name that resolves one way here and another way there.
func contactNodeInfo(ctx context.Context, addr string) (*peer.AddrInfo, error) {
	if len(addr) > contactMaxNodeAddr {
		return nil, fmt.Errorf("app: bad rendezvous address in the link")
	}
	ai, err := peer.AddrInfoFromString(addr)
	if err != nil || len(ai.Addrs) == 0 {
		return nil, fmt.Errorf("app: bad rendezvous address in the link")
	}
	if contactNodesAnyAddr.Load() {
		return ai, nil
	}
	for _, a := range ai.Addrs {
		var host string
		var bad bool
		ma.ForEach(a, func(c ma.Component) bool {
			switch c.Protocol().Code {
			case ma.P_DNSADDR:
				bad = true
				return false
			case ma.P_IP4, ma.P_IP6, ma.P_DNS, ma.P_DNS4, ma.P_DNS6:
				host = c.Value()
				return false
			}
			return true
		})
		if bad || host == "" {
			return nil, errContactNodeAddr
		}
		if ip, err := netip.ParseAddr(host); err == nil {
			if !contactPublicIP(ip) {
				return nil, errContactNodeAddr
			}
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		found, err := net.DefaultResolver.LookupNetIP(rctx, "ip", host)
		cancel()
		if err != nil || len(found) == 0 {
			return nil, fmt.Errorf("app: could not find the rendezvous %s", host)
		}
		for _, ip := range found {
			if !contactPublicIP(ip) {
				return nil, errContactNodeAddr
			}
		}
	}
	return ai, nil
}

// contactMaxNodeAddr bounds one rendezvous address in a link or a request.
const contactMaxNodeAddr = 256

// contactGater refuses, at dial time, every address that is not public: the
// resolution libp2p does itself is the one that counts.
type contactGater struct{}

func (contactGater) InterceptPeerDial(peer.ID) bool { return true }
func (contactGater) InterceptAddrDial(_ peer.ID, a ma.Multiaddr) bool {
	if contactNodesAnyAddr.Load() {
		return true
	}
	ip, err := manet.ToIP(a)
	if err != nil {
		return false
	}
	addr, ok := netip.AddrFromSlice(ip)
	return ok && contactPublicIP(addr)
}
func (contactGater) InterceptAccept(network.ConnMultiaddrs) bool { return false }
func (contactGater) InterceptSecured(network.Direction, peer.ID, network.ConnMultiaddrs) bool {
	return true
}
func (contactGater) InterceptUpgraded(network.Conn) (bool, control.DisconnectReason) { return true, 0 }

// contactNodeTimeout bounds one whole exchange with a rendezvous, so a node
// that takes a stream and never answers costs at most this.
const contactNodeTimeout = 20 * time.Second

// contactAtNode runs mailbox requests at one rendezvous, in order, from a
// throwaway host whose identity is ident (a fresh key when nil). It returns
// one response per request; it stops at the first transport error. Calls are
// serialised, one throwaway host at a time, and each is bounded by
// contactNodeTimeout: the host is closed when it runs out, which ends any
// read a silent node left hanging.
func (s *Service) contactAtNode(addr string, ident ed25519.PrivateKey, reqs ...mailbox.Request) ([]mailbox.Response, error) {
	s.contactHostMu.Lock()
	defer s.contactHostMu.Unlock()
	ctx, cancel := context.WithTimeout(s.ctx, contactNodeTimeout)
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
		// TCP and QUIC only: the WebSocket dialer follows an HTTP proxy from
		// the environment, which would resolve the name past the gate.
		libp2p.Transport(tcp.NewTCPTransport),
		libp2p.Transport(quic.NewTransport),
		libp2p.Security(noise.ID, noise.New),
		libp2p.DisableRelay(),
		libp2p.Ping(false),
		libp2p.ConnectionGater(contactGater{}),
	)
	if err != nil {
		return nil, err
	}
	defer h.Close()
	stop := context.AfterFunc(ctx, func() { _ = h.Close() })
	defer stop()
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
