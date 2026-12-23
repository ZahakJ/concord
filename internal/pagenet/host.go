// Package pagenet is how a device reaches a Social store (docs/SOCIAL.md
// §3.5, §10 slice 3): never as itself and never from its own address.
//
// Every session is a dial-only libp2p host with a new key, made for one
// purpose and closed after it: it does not listen, joins no DHT, runs no
// identify (so it announces no address and no build string), serves no
// protocol, and dials nothing but one relay and, through a circuit at that
// relay, one store. A direct dial to the store is refused by the device's
// own connection gate. There are three kinds of session, token, write and
// read (session.go), and none is ever used for another; the token is
// fetched, bought and spent as token.go says.
//
// It is a package of its own, not a part of internal/net, so that nothing
// in it can reach the account's host, key, DHT or identify: it imports
// none of them, and the only key a session has is the one it made.
package pagenet

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"sync"

	"github.com/libp2p/go-libp2p/core/control"
	p2pcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/core/sec"
	blankhost "github.com/libp2p/go-libp2p/p2p/host/blank"
	"github.com/libp2p/go-libp2p/p2p/host/eventbus"
	"github.com/libp2p/go-libp2p/p2p/host/peerstore/pstoremem"
	rcmgr "github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	"github.com/libp2p/go-libp2p/p2p/muxer/yamux"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
	"github.com/libp2p/go-libp2p/p2p/net/upgrader"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	ma "github.com/multiformats/go-multiaddr"
)

// ErrNotRelayed is a store address that is not one circuit through one
// relay, /…/p2p/<relay>/p2p-circuit/p2p/<store>. A device does not dial a
// store any other way.
var ErrNotRelayed = errors.New("pagenet: a store is reached only through a relay: /<relay address>/p2p/<relay>/p2p-circuit/p2p/<store>")

// Path is how a device reaches one store: the relay, with the addresses
// the device dials it at, and the store behind it.
type Path struct {
	Relay peer.AddrInfo
	Store peer.ID
}

// ErrRelayAddr is a relay address a device does not dial: anything but
// /ip4|ip6/<address>/tcp/<port> at a public unicast address. A DNS name
// would be resolved by the system resolver at every session; a loopback or
// private address would make the device open TCP to a host on its own
// machine or LAN for whoever wrote the path (review 3a, M4).
var ErrRelayAddr = errors.New("pagenet: a relay is dialled only at a public IP address and TCP port")

// ErrUnknownRelay is a path through a relay that is not one of the
// device's own rendezvous relays (review 3a, M4): whoever writes a path
// must not choose who learns the device's address.
var ErrUnknownRelay = errors.New("pagenet: the path's relay is not one of the device's rendezvous relays")

// ErrRelayNotListed is a path that names its relay at an address the
// device's own rendezvous list does not give for that relay (fix check 3a,
// N1): the relay's id is public, so a path that named the device's own
// relay at a host of the path author's would have the device open TCP to
// that host at every session. A device dials its relay only at the
// addresses its own list gives.
var ErrRelayNotListed = errors.New("pagenet: the path names the relay at an address the device's rendezvous list does not give")

// testLoopback lets a relay address be loopback. Only the package's tests
// set it (TestMain), before anything runs; nothing else does.
var testLoopback bool

// ParsePath reads /<relay address>/p2p/<relay>/p2p-circuit/p2p/<store>,
// or /p2p/<relay>/p2p-circuit/p2p/<store>, which names the relay by id
// alone: the addresses the device dials it at come from its own
// rendezvous list, never from the path (New). Anything else, a direct
// address of the store above all, is refused with ErrNotRelayed; a relay
// address that is not a public IP and TCP port with ErrRelayAddr.
func ParsePath(s string) (Path, error) { return parsePath(s, testLoopback) }

func parsePath(s string, loopback bool) (Path, error) {
	a, err := ma.NewMultiaddr(s)
	if err != nil {
		return Path{}, fmt.Errorf("pagenet: %q: %w", s, err)
	}
	relayPart, rest := ma.SplitFunc(a, func(c ma.Component) bool { return c.Protocol().Code == ma.P_CIRCUIT })
	if len(rest) == 0 || len(relayPart) == 0 {
		return Path{}, ErrNotRelayed
	}
	// rest is /p2p-circuit/p2p/<store>, nothing more.
	if len(rest) != 2 || rest[1].Protocol().Code != ma.P_P2P {
		return Path{}, ErrNotRelayed
	}
	store, err := peer.Decode(rest[1].Value())
	if err != nil {
		return Path{}, ErrNotRelayed
	}
	// relayPart is a relay address (relayAddrOK: an IP and a TCP port,
	// so no circuit and no other /p2p in it) and /p2p/<relay>.
	last := relayPart[len(relayPart)-1]
	if last.Protocol().Code != ma.P_P2P {
		return Path{}, ErrNotRelayed
	}
	relay, err := peer.Decode(last.Value())
	if err != nil || relay == store {
		return Path{}, ErrNotRelayed
	}
	if len(relayPart) == 1 {
		return Path{Relay: peer.AddrInfo{ID: relay}, Store: store}, nil
	}
	addr := relayPart[:len(relayPart)-1]
	if err := relayAddrOK(addr, loopback); err != nil {
		return Path{}, err
	}
	return Path{Relay: peer.AddrInfo{ID: relay, Addrs: []ma.Multiaddr{addr}}, Store: store}, nil
}

// relayAddrOK is ErrRelayAddr unless a is exactly /ip4|ip6/<ip>/tcp/<port>
// at a public unicast address and a port that is not 0 (loopback too when
// loopback is set, for tests). No DNS, no zone, no other transport. A
// v4-mapped IPv6 address is taken as the IPv4 address it maps. Public
// IPv4 is global unicast less the private, shared, "this network",
// protocol-assignment, benchmarking and reserved ranges; public IPv6 is
// 2000::/3 less 6to4 and Teredo, which carry an IPv4 address of any kind
// inside (fix check 3a, N6). NAT64, v4-compatible and site-local addresses
// are outside 2000::/3.
func relayAddrOK(a ma.Multiaddr, loopback bool) error {
	if len(a) != 2 || a[1].Protocol().Code != ma.P_TCP {
		return ErrRelayAddr
	}
	if port, err := strconv.ParseUint(a[1].Value(), 10, 16); err != nil || port == 0 {
		return ErrRelayAddr
	}
	if c := a[0].Protocol().Code; c != ma.P_IP4 && c != ma.P_IP6 {
		return ErrRelayAddr
	}
	ip, ok := netip.AddrFromSlice(a[0].RawValue())
	if !ok {
		return ErrRelayAddr
	}
	ip = ip.Unmap()
	if ip.IsLoopback() {
		if loopback {
			return nil
		}
		return ErrRelayAddr
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return ErrRelayAddr
	}
	if ip.Is4() {
		if inAny(ip, notPublic4) {
			return ErrRelayAddr
		}
		return nil
	}
	if !public6.Contains(ip) || inAny(ip, notPublic6) {
		return ErrRelayAddr
	}
	return nil
}

// notPublic4 is IPv4 that netip calls global unicast and is not the public
// internet: RFC 6598 shared space (carrier-grade NAT), "this network",
// IETF protocol assignments, benchmarking (handed out as fake IPs by local
// proxies and VPN apps), and the reserved 240/4 (broadcast with it).
var notPublic4 = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

// public6 is IPv6 global unicast; notPublic6 the parts of it that carry an
// IPv4 address of any kind: 6to4 and Teredo.
var (
	public6    = netip.MustParsePrefix("2000::/3")
	notPublic6 = []netip.Prefix{
		netip.MustParsePrefix("2002::/16"),
		netip.MustParsePrefix("2001::/32"),
	}
)

func inAny(ip netip.Addr, ps []netip.Prefix) bool {
	for _, p := range ps {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// String is the path's circuit address through its first relay address.
func (p Path) String() string {
	if len(p.Relay.Addrs) == 0 {
		return fmt.Sprintf("/p2p/%s/p2p-circuit/p2p/%s", p.Relay.ID, p.Store)
	}
	return fmt.Sprintf("%s/p2p/%s/p2p-circuit/p2p/%s", p.Relay.Addrs[0], p.Relay.ID, p.Store)
}

// valid is named, and at least one address to dial the relay at.
func (p Path) valid() error {
	if err := p.named(); err != nil {
		return err
	}
	if len(p.Relay.Addrs) == 0 {
		return ErrNotRelayed
	}
	return nil
}

// named is ErrNotRelayed unless the path names a relay and a store, not
// one peer, and ErrRelayAddr if it names the relay at an address the
// device does not dial.
func (p Path) named() error {
	if p.Relay.ID == "" || p.Store == "" || p.Relay.ID == p.Store {
		return ErrNotRelayed
	}
	for _, a := range p.Relay.Addrs {
		if err := relayAddrOK(a, testLoopback); err != nil {
			return err
		}
	}
	return nil
}

// through is the path with its relay's addresses taken from relays, the
// device's own rendezvous list, and never from the path (fix check 3a,
// N1): ErrUnknownRelay unless the path's relay is on the list,
// ErrRelayNotListed if the path names it at an address the list does not
// give for it, ErrRelayAddr if the list gives no address the device dials.
func (p Path) through(relays []peer.AddrInfo) (Path, error) {
	if err := p.named(); err != nil {
		return Path{}, err
	}
	known := false
	var addrs []ma.Multiaddr
	for _, r := range relays {
		if r.ID != p.Relay.ID {
			continue
		}
		known = true
		for _, a := range r.Addrs {
			if relayAddrOK(a, testLoopback) == nil && !slices.ContainsFunc(addrs, a.Equal) {
				addrs = append(addrs, a)
			}
		}
	}
	if !known {
		return Path{}, ErrUnknownRelay
	}
	for _, a := range p.Relay.Addrs {
		if !slices.ContainsFunc(addrs, a.Equal) {
			return Path{}, ErrRelayNotListed
		}
	}
	if len(addrs) == 0 {
		return Path{}, ErrRelayAddr
	}
	return Path{Relay: peer.AddrInfo{ID: p.Relay.ID, Addrs: addrs}, Store: p.Store}, nil
}

func isCircuit(a ma.Multiaddr) bool {
	_, err := a.ValueForProtocol(ma.P_CIRCUIT)
	return err == nil
}

// gate is a session's connection gater: the relay directly, the store
// only through a circuit, nobody else, and nothing inbound.
type gate struct{ relay, store peer.ID }

func (g gate) InterceptPeerDial(p peer.ID) bool { return p == g.relay || p == g.store }

func (g gate) InterceptAddrDial(p peer.ID, a ma.Multiaddr) bool {
	switch p {
	case g.relay:
		return !isCircuit(a)
	case g.store:
		return isCircuit(a)
	}
	return false
}

func (g gate) InterceptAccept(network.ConnMultiaddrs) bool { return false }

func (g gate) InterceptSecured(dir network.Direction, p peer.ID, c network.ConnMultiaddrs) bool {
	if dir != network.DirOutbound {
		return false
	}
	switch p {
	case g.relay:
		return !isCircuit(c.RemoteMultiaddr())
	case g.store:
		return isCircuit(c.RemoteMultiaddr())
	}
	return false
}

func (g gate) InterceptUpgraded(network.Conn) (bool, control.DisconnectReason) { return true, 0 }

// sessionHost is a session's throwaway host with what the swarm does not
// close: its peerstore (whose address book runs a goroutine and a ticker
// until it is closed) and its resource manager (review 3a, M5). Close
// closes all three.
type sessionHost struct {
	host.Host
	ps   peerstore.Peerstore
	rm   network.ResourceManager
	once sync.Once
	err  error
}

// Close closes the host, its peerstore and its resource manager, once:
// a session closed by its caller and by its life's end is closed once.
func (h *sessionHost) Close() error {
	h.once.Do(func() {
		h.err = h.Host.Close()
		_ = h.ps.Close()
		_ = h.rm.Close()
	})
	return h.err
}

// Session limits (review 3a, H1). A session dials one relay and, through
// it, one store; it opens a handful of streams to the store, and takes
// none: no stream inbound and no connection inbound, at any scope. The
// muxer takes no inbound stream either, so a relay or a store that opens
// streams toward a session has each reset by yamux before the resource
// manager or the host sees it, and costs the device nothing it keeps.
const (
	sessionConns   = 4        // the relay, the circuit, and room for a redial
	sessionStreams = 32       // outbound streams at once, all peers together
	sessionMemory  = 64 << 20 // bytes the session's scopes may reserve
)

// sessionLimits is the session host's resource manager: nothing inbound,
// little outbound.
func sessionLimits() (network.ResourceManager, error) {
	scope := rcmgr.ResourceLimits{
		Streams:         rcmgr.LimitVal(sessionStreams),
		StreamsInbound:  rcmgr.BlockAllLimit,
		StreamsOutbound: rcmgr.LimitVal(sessionStreams),
		Conns:           rcmgr.LimitVal(sessionConns),
		ConnsInbound:    rcmgr.BlockAllLimit,
		ConnsOutbound:   rcmgr.LimitVal(sessionConns),
		FD:              rcmgr.LimitVal(sessionConns),
		Memory:          rcmgr.LimitVal64(sessionMemory),
	}
	l := rcmgr.PartialLimitConfig{
		System:              scope,
		Transient:           scope,
		ServiceDefault:      scope,
		ServicePeerDefault:  scope,
		ProtocolDefault:     scope,
		ProtocolPeerDefault: scope,
		PeerDefault:         scope,
		Conn:                scope,
		Stream:              scope,
	}.Build(rcmgr.InfiniteLimits)
	return rcmgr.NewResourceManager(rcmgr.NewFixedLimiter(l))
}

// sessionMuxer is yamux as the library sets it, but with no inbound
// stream: the library leaves that count to the resource manager
// (MaxUint32), and a session takes none.
func sessionMuxer() *yamux.Transport {
	t := *yamux.DefaultTransport
	t.MaxIncomingStreams = 0
	return &t
}

// newHost makes one throwaway host for path: a new Ed25519 key, TCP to
// reach the relay, the circuit transport to reach the store through it,
// Noise and yamux, under sessionLimits. It listens on nothing (the circuit
// transport is added to dial, not to listen, and the stop protocol a relay
// would open toward it is not served), and it is a blank host: no
// identify, no ping, no DHT, no protocol served at all, and any stream
// opened toward it is reset. Closing it closes its peerstore and resource
// manager too, and so does every error return.
func newHost(path Path) (_ host.Host, err error) {
	if err := path.valid(); err != nil {
		return nil, err
	}
	priv, _, err := p2pcrypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		return nil, err
	}
	pid, err := peer.IDFromPrivateKey(priv)
	if err != nil {
		return nil, err
	}
	ps, err := pstoremem.NewPeerstore()
	if err != nil {
		return nil, err
	}
	rm, err := sessionLimits()
	if err != nil {
		ps.Close()
		return nil, err
	}
	var sw *swarm.Swarm
	defer func() {
		if err != nil {
			if sw != nil {
				sw.Close()
			}
			ps.Close()
			rm.Close()
		}
	}()
	if err := ps.AddPrivKey(pid, priv); err != nil {
		return nil, err
	}
	if err := ps.AddPubKey(pid, priv.GetPublic()); err != nil {
		return nil, err
	}
	g := gate{relay: path.Relay.ID, store: path.Store}
	bus := eventbus.NewBus()
	sw, err = swarm.NewSwarm(pid, ps, bus, swarm.WithResourceManager(rm), swarm.WithConnectionGater(g))
	if err != nil {
		return nil, err
	}
	muxers := []upgrader.StreamMuxer{{ID: yamux.ID, Muxer: sessionMuxer()}}
	nz, err := noise.New(noise.ID, priv, muxers)
	if err != nil {
		return nil, err
	}
	up, err := upgrader.New([]sec.SecureTransport{nz}, muxers, nil, rm, g)
	if err != nil {
		return nil, err
	}
	tpt, err := tcp.NewTCPTransport(up, rm, nil)
	if err != nil {
		return nil, err
	}
	if err := sw.AddTransport(tpt); err != nil {
		return nil, err
	}
	h := blankhost.NewBlankHost(sw, blankhost.WithEventBus(bus))
	if h == nil {
		return nil, errors.New("pagenet: could not make the host")
	}
	// The blank host would negotiate every inbound stream, with no
	// deadline; a session serves nothing, so any that gets this far is
	// reset at once.
	sw.SetStreamHandler(func(s network.Stream) { _ = s.Reset() })
	// The circuit transport, to dial only: client.AddTransport would also
	// listen on /p2p-circuit and serve the stop protocol.
	cc, err := client.New(h, up)
	if err != nil {
		return nil, err
	}
	if err := sw.AddTransport(cc); err != nil {
		return nil, err
	}
	ps.AddAddrs(path.Relay.ID, path.Relay.Addrs, peerstore.PermanentAddrTTL)
	circuit := ma.StringCast(fmt.Sprintf("%s/p2p/%s/p2p-circuit", path.Relay.Addrs[0], path.Relay.ID))
	ps.AddAddrs(path.Store, []ma.Multiaddr{circuit}, peerstore.PermanentAddrTTL)
	return &sessionHost{Host: h, ps: ps, rm: rm}, nil
}
