package main

// The relay rule for Social stores (docs/SOCIAL.md §3.5; internal/storerelay).
//
// Off unless CONCORD_STORE_RELAY_NODES lists store node ids. With no list
// the node runs go-libp2p's relay service exactly as before
// (libp2p.EnableRelayService) and nothing here is used. With a list, the
// node's relay is storerelay's: the same ordinary relay, with the same
// resources, and beside it a pool of store circuits of its own, to the
// listed stores only, under budgets per client address and per day.
//
// The client address is the connection's remote address. Behind fly.io the
// libp2p port's socket peer is the edge, not the client (the TCP service has
// no PROXY header, and adding one would change every ordinary connection),
// so there a per-address budget would be one budget for everybody: the pool
// refuses every store circuit behind fly and says so at start. Off fly the
// same holds for any address that is not a public one: a loopback address
// is the HTTPS door's splice (p2pws.go: a second key for a caller who also
// dials direct), and a private or link-local one is a proxy or a LAN, one
// key for everybody behind it (clientKey).

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	manet "github.com/multiformats/go-multiaddr/net"

	"github.com/ZahakJ/concord/internal/storerelay"
)

// storePoolFromEnv is the store pool the environment asks for, or nil when
// CONCORD_STORE_RELAY_NODES lists none.
//
//	CONCORD_STORE_RELAY_NODES         comma-separated store node ids
//	CONCORD_STORE_RELAY_DAILY_GB      store circuits' gigabytes a UTC day, every
//	                                  address together (default 10)
//	CONCORD_STORE_RELAY_ADDR_DAILY_MB the same for one client address
//	                                  (default 256)
//
// A value that does not parse is an error, so the node does not start with
// a budget its operator did not mean.
func storePoolFromEnv(getenv func(string) string) (*storerelay.Config, error) {
	var ids []peer.ID
	seen := map[peer.ID]bool{}
	for _, f := range strings.Split(getenv("CONCORD_STORE_RELAY_NODES"), ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		id, err := peer.Decode(f)
		if err != nil {
			return nil, fmt.Errorf("CONCORD_STORE_RELAY_NODES: %q is not a node id: %w", f, err)
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	cfg := storerelay.Defaults(ids)
	if v := getenv("CONCORD_STORE_RELAY_DAILY_GB"); v != "" {
		gb, err := strconv.ParseFloat(v, 64)
		if err != nil || !(gb > 0 && gb <= 10000) {
			return nil, fmt.Errorf("CONCORD_STORE_RELAY_DAILY_GB=%q is not a number of gigabytes above 0 and at most 10000", v)
		}
		cfg.DailyBytes = int64(gb * 1e9)
	}
	if v := getenv("CONCORD_STORE_RELAY_ADDR_DAILY_MB"); v != "" {
		mb, err := strconv.ParseFloat(v, 64)
		if err != nil || !(mb > 0 && mb <= 1e6) {
			return nil, fmt.Errorf("CONCORD_STORE_RELAY_ADDR_DAILY_MB=%q is not a number of megabytes above 0 and at most 1000000", v)
		}
		cfg.AddrDailyBytes = int64(mb * (1 << 20))
	}
	cfg.ClientKey = clientKey
	if behindFly {
		cfg.ClientKey = func(network.Conn) (string, bool) { return "", false }
	}
	return &cfg, nil
}

// clientKey is the client address a store circuit is counted under: the
// connection's remote address when it is a public one (storerelay.AddrKey),
// and none, so the circuit is refused, when it is loopback (the HTTPS
// door's splice, or a local proxy), private, link-local or unspecified.
func clientKey(c network.Conn) (string, bool) {
	a := c.RemoteMultiaddr()
	ip, err := manet.ToIP(a)
	if err != nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() ||
		ip.IsMulticast() || ip.IsLinkLocalMulticast() || shared.Contains(ip) {
		return "", false
	}
	return storerelay.AddrKey(a)
}

// shared is the carrier-grade NAT range (RFC 6598): an address in it is a
// carrier's, one for all its subscribers.
var shared = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// relayOption is the host option for the node's relay: go-libp2p's relay
// service, as the node always ran it, when there is no store pool; none
// when there is (startStorePool runs the relay on the host).
func relayOption(pool *storerelay.Config, res relay.Resources) []libp2p.Option {
	if pool == nil {
		return []libp2p.Option{libp2p.EnableRelayService(relay.WithResources(res))}
	}
	return nil
}

// storePoolNote is what the node prints of its pool at start: the pool as
// it runs (storerelay.Service.Config, its counts held to the box), and the
// client address it counts.
func storePoolNote(pool *storerelay.Config) string {
	s := "Store relay: " + pool.String() + ".\nStore relay: a client is its connection's public address (an IPv6 /64, with its /56 and /48); a loopback, private or link-local address (the HTTPS door, a proxy) gets no store circuit."
	if behindFly {
		s += "\nStore relay: REFUSING every store circuit: behind fly.io the libp2p port does not carry the client's address, so the per-address budget cannot be kept (docs/SOCIAL.md, slice 3b as built)."
	}
	return s
}
