// Command rendezvous is Concord's minimal, untrusted infrastructure node. It
// runs a libp2p host that:
//
//   - serves the Kademlia DHT (server mode), so peers can advertise and find
//     each other under the Concord rendezvous key beyond their local network;
//   - offers a Circuit Relay v2 service, so peers stuck behind hard NATs can be
//     reached until a direct hole-punched connection is established.
//
// It never sees message plaintext or media — everything it carries is already
// end-to-end encrypted. It is designed to run on a tiny always-on host (e.g.
// fly.io). Peers use its printed multiaddrs as bootstrap peers.
//
// Identity: a bootstrap node needs a STABLE PeerID (peers embed it in the
// bootstrap multiaddr). Provide a 32-byte hex seed via CONCORD_RELAY_SEED to fix
// it; otherwise a random identity is generated per run (fine for local testing).
package main

import (
	"context"
	"encoding/hex"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/libp2p/go-libp2p"
	dht "github.com/libp2p/go-libp2p-kad-dht"
	p2pcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	"github.com/libp2p/go-libp2p/p2p/security/noise"

	"github.com/ZahakJ/concord/internal/cli"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/mailbox"
	cnet "github.com/ZahakJ/concord/internal/net"
)

const usage = `Usage: rendezvous [--version | --help]

Runs a Concord rendezvous node: DHT server, circuit relay, encrypted mailbox
and guest gateway, with an optional STUN responder, TURN relay and GIF search
proxy. It never sees message plaintext. Configured entirely by environment.

Flags:
  --version  print the version and exit
  --help     print this help and exit

Environment:
  PORT                       libp2p TCP and QUIC port (default 4001)
  CONCORD_RELAY_SEED         32-byte hex seed for a stable PeerID (default: a
                             random identity per run)
  CONCORD_PUBLIC_HOST        public hostname; prints the address to share and
                             names the TURN realm and guest gateway origin
  CONCORD_GUEST_PORT         guest gateway HTTP port (default 8080)
  CONCORD_TCP_PROXY_PROTO    set to 1 when the front of the libp2p TCP port opens
                             every connection with a PROXY v2 header (fly's
                             proxy_proto handler): per-address limits then count
                             the caller it names, not the front. Never without
                             such a front: a caller could name any address
  CONCORD_P2P_TCP_PORT       loopback port of the node's own TCP listener then
                             (default 4003)
  CONCORD_P2P_WS_PORT        loopback port of the libp2p WebSocket listener
                             the guest gateway hands "/" upgrades to, for
                             HTTPS-only networks (default 4002)
  CONCORD_P2P_WS_PUBLIC_PORT port of the TLS front devices dial for it
                             (default 443)
  CONCORD_P2P_WS_ADDR        the whole address to announce for it instead
  CONCORD_STUN_PORT          UDP port of the STUN responder (off when unset)
  CONCORD_STUN_LISTEN        address the STUN responder binds
  CONCORD_TURN_SECRET        turns the TURN relay on (off when unset)
  CONCORD_TURN_PORT          TURN TCP port (default 3478)
  CONCORD_TURN_ADVERTISE     set to 1 to list the relay at /turn; unset, it
                             answers only /turn?staged=1 (the release probe)
  CONCORD_TURN_DAILY_GB      relayed gigabytes a UTC day (default 10); past it
                             no new allocation and the relay leaves /turn
  CONCORD_RELAY_CIRCUIT_BYTES, CONCORD_RELAY_CIRCUIT_DURATION,
  CONCORD_RELAY_MAX_CIRCUITS, CONCORD_RELAY_MAX_RESERVATIONS,
  CONCORD_RELAY_MAX_RESERVATIONS_PER_PEER, CONCORD_RELAY_MAX_RESERVATIONS_PER_IP
                             tighten the relay's limits (default: Concord's own)
  CONCORD_GIF_PROVIDER       giphy or tenor (default giphy)
  CONCORD_GIF_KEY            GIF provider API key (search is off without one)
  CONCORD_GIF_BASE, CONCORD_GIF_CONTENTFILTER
                             provider API base and content rating
  APNS_AUTH_KEY_P8, APNS_KEY_ID, APNS_TEAM_ID, APNS_TOPIC, APNS_PRODUCTION,
  FCM_SERVICE_ACCOUNT_JSON   push wake credentials (push is off without them)
  CONCORD_PUSH_TOKENS        push token store file (default push-tokens.json)
`

func main() {
	if done, code := cli.Parse(flag.NewFlagSet("rendezvous", flag.ContinueOnError), os.Args[1:],
		"rendezvous node", usage, os.Stdout, os.Stderr); done {
		os.Exit(code)
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "rendezvous:", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The relay's reservation counts, for the census line (census.go).
	rc := newRelayCensus(relay.NewMetricsTracer())
	h, port, err := newNode(ctx, rc)
	if err != nil {
		return err
	}
	defer h.Close()

	// Full DHT server so provider records (used for rendezvous) are stored here.
	kdht, err := dht.New(h, dht.Mode(dht.ModeServer))
	if err != nil {
		return fmt.Errorf("start dht: %w", err)
	}
	defer kdht.Close()
	if err := kdht.Bootstrap(ctx); err != nil {
		return fmt.Errorf("bootstrap dht: %w", err)
	}

	// Encrypted store-and-forward mailbox: holds E2EE envelopes for members who
	// are offline, so a message reaches them on reconnect even when no other
	// peer is online. The node sees only opaque ciphertext + a 16-byte tag.
	// Bounded and in-memory (no disk, no storage cost to grow).
	mbox := mailbox.NewService(mailbox.New()).OnCensus(censusPrinter(os.Stdout, h, rc))
	// Optional push wake bridge: if APNs/FCM credentials are configured, register
	// a persistent token store (survives restarts, unlike envelopes) and a
	// notifier that sends contentless wakes on deposit. With no credentials this
	// is a no-op and the mailbox works exactly as before. See internal/mailbox/push.go.
	notifier, err := mailbox.NewNotifier()
	if err != nil {
		fmt.Fprintln(os.Stderr, "push notifier disabled:", err)
	} else if notifier != nil {
		tokPath := os.Getenv("CONCORD_PUSH_TOKENS")
		if tokPath == "" {
			tokPath = "push-tokens.json"
		}
		mbox.WithPush(mailbox.OpenPushStore(tokPath), notifier)
		fmt.Println("Push wake bridge enabled (tokens:", tokPath+").")
	}
	mbox.Attach(ctx, h)

	// TURN relay: lets a call hide participants' IPs from each other by relaying
	// media through this node (see turn.go). Off unless CONCORD_TURN_SECRET is
	// set. Its credential endpoint is served on the guest gateway below.
	ts := serveTURN(ctx)

	// This node's own STUN responder (see stun.go): lets two callers behind
	// home routers find a direct path without asking a third party for their
	// address. Off unless CONCORD_STUN_PORT is set. It does not need the relay;
	// with the relay off, /turn lists the responder alone.
	if stunPort := serveSTUN(ctx, os.Getenv("CONCORD_STUN_LISTEN"), os.Getenv("CONCORD_STUN_PORT")); stunPort != "" {
		if ts == nil {
			ts = &turnServer{public: os.Getenv("CONCORD_PUBLIC_HOST")}
		}
		ts.stunPort = stunPort
	}

	// Guest gateway: plain-HTTPS door for browser guests joining a meeting
	// (see guest.go). It relays their WebSocket to the meeting host and never
	// reads the meeting itself; it also serves TURN credentials when TURN is on.
	serveGuestGateway(ctx, h, ts)

	// GIF search proxy: members search Tenor through this node so that Google
	// never sees their IP or their search terms (see gifsearch.go). Always
	// registered — with no CONCORD_TENOR_KEY it answers "unavailable", which is
	// what lets the client explain the difference between an unconfigured node
	// and a broken one.
	serveGifSearch(ctx, h)

	fmt.Println("Concord rendezvous node running (DHT + relay + mailbox + guest gateway).")
	fmt.Println("PeerID:", h.ID())

	// When deployed behind a stable public hostname (e.g. fly.io), print the
	// exact address to share with friends — no manual multiaddr assembly.
	if host := os.Getenv("CONCORD_PUBLIC_HOST"); host != "" {
		fmt.Println("\n>>> SHARE THIS ADDRESS WITH YOUR FRIENDS <<<")
		fmt.Printf("  /dns/%s/tcp/%s/p2p/%s\n", host, port, h.ID())
		fmt.Printf("  /dns/%s/udp/%s/quic-v1/p2p/%s\n", host, port, h.ID())
		fmt.Printf("  %s/p2p/%s   (HTTPS-only networks)\n\n", p2pWSPublic(host), h.ID())
	}

	fmt.Println("Local bootstrap addresses:")
	for _, a := range h.Addrs() {
		fmt.Printf("  %s/p2p/%s\n", a, h.ID())
	}

	<-ctx.Done()
	fmt.Println("\nShutting down.")
	return nil
}

// newNode starts the libp2p host the environment describes, and the front of
// its TCP port when there is one, and returns it with its public port. A
// non-nil tracer is given the relay's metrics (the census line's counts).
func newNode(ctx context.Context, tracer relay.MetricsTracer) (host.Host, string, error) {
	port := os.Getenv("PORT")
	if port == "" {
		port = "4001"
	}
	// Behind a front that hides who is calling, the public TCP port is ours and
	// the node's own listener is on loopback (tcpedge.go).
	tcpListen := "/ip4/0.0.0.0/tcp/" + port
	edge, err := tcpEdgeOn()
	if err != nil {
		return nil, "", err
	}
	announce := p2pWSAddrs(p2pWSPublic(os.Getenv("CONCORD_PUBLIC_HOST")))
	if edge {
		tcpListen = "/ip4/127.0.0.1/tcp/" + p2pTCPPort()
		announce = tcpEdgeAddrs(os.Getenv("CONCORD_PUBLIC_HOST"), port, p2pTCPPort(), announce)
	}
	listen := []string{
		tcpListen,
		"/ip4/0.0.0.0/udp/" + port + "/quic-v1",
		// libp2p over the guest gateway's HTTPS port (p2pws.go).
		p2pWSListen(p2pWSPort()),
	}

	id, err := relayIdentity()
	if err != nil {
		return nil, "", err
	}
	priv, err := p2pcrypto.UnmarshalEd25519PrivateKey(id.PrivateKey())
	if err != nil {
		return nil, "", err
	}

	// Relay service for NAT'd peers. The resource numbers live in internal/net
	// (RendezvousRelayResources) so the tests that stand in for this node run
	// the same relay this node does. CONCORD_RELAY_* can tighten them for a
	// node that relays only signaling (see RendezvousRelayResourcesFromEnv);
	// unset, they are exactly Concord's.
	relayRes, err := cnet.RendezvousRelayResourcesFromEnv(os.Getenv)
	if err != nil {
		return nil, "", err
	}
	if l := relayRes.Limit; l != nil {
		fmt.Printf("Relay circuits capped at %d bytes and %s each (CONCORD_RELAY_CIRCUIT_*).\n", l.Data, l.Duration)
	}

	relayOpts := []relay.Option{relay.WithResources(relayRes)}
	if tracer != nil {
		relayOpts = append(relayOpts, relay.WithMetricsTracer(tracer))
	}
	h, err := libp2p.New(
		libp2p.Identity(priv),
		libp2p.ListenAddrStrings(listen...),
		libp2p.AddrsFactory(announce),
		libp2p.Security(noise.ID, noise.New),
		libp2p.EnableRelayService(relayOpts...),
		libp2p.EnableNATService(),
		// WITHOUT THIS THE RELAY NEVER STARTS, and nothing else in Concord works
		// for anyone behind a NAT.
		//
		// EnableRelayService does not start the relay; it hands it to a manager
		// that waits for AutoNAT to announce EvtLocalReachabilityChanged(Public)
		// — see go-libp2p p2p/host/relaysvc/relay.go. AutoNAT reaches that verdict
		// only when other peers dial us back unsolicited, and on a fly.io machine
		// that verdict may never arrive. Until it does, the node does not speak
		// circuit v2 at all: AutoRelay on every client rejects it with "doesn't
		// speak circuit v2", no client ever gets a reservation, and every NAT'd
		// device ends up advertising nothing but LAN addresses. Two people behind
		// two different routers then cannot reach each other, which presents as
		// "my phone shows no peers" and "my other device never comes online".
		//
		// A rendezvous is a public server by definition — it is deployed at a
		// known hostname precisely so it can be dialled. It has no business
		// inferring its own reachability, so it is told.
		libp2p.ForceReachabilityPublic(),
	)
	if err != nil {
		return nil, "", fmt.Errorf("start host: %w", err)
	}
	if edge {
		if !listening(h, p2pTCPPort()) {
			h.Close()
			return nil, "", fmt.Errorf("127.0.0.1:%s is taken: set CONCORD_P2P_TCP_PORT to a free port", p2pTCPPort())
		}
		ln, err := net.Listen("tcp4", "0.0.0.0:"+port)
		if err != nil {
			h.Close()
			return nil, "", fmt.Errorf("listen on tcp/%s: %w", port, err)
		}
		inbound := nodeInbound()
		go newTCPEdge("127.0.0.1:"+p2pTCPPort(), edgeTotalOf(inbound)).serve(ctx, ln)
		fmt.Printf("libp2p on tcp/%s takes each caller's address from the PROXY header. This machine holds %d incoming connections, %d of them on that port.\n", port, inbound, edgeTotalOf(inbound))
		if os.Getenv("FLY_APP_NAME") == "" {
			fmt.Fprintf(os.Stderr, "warning: whoever reaches tcp/%s without passing the front can name any address: close it to everything else (CONCORD_TCP_PROXY_PROTO)\n", port)
		}
		if os.Getenv("CONCORD_PUBLIC_HOST") == "" {
			fmt.Fprintln(os.Stderr, "warning: CONCORD_PUBLIC_HOST unset: devices are not told the node's tcp address, and can be reached through it only by others who know it")
		}
	}
	return h, port, nil
}

// relayIdentity returns a stable identity from CONCORD_RELAY_SEED (32-byte hex),
// or a fresh random one when unset.
func relayIdentity() (*identity.Identity, error) {
	seedHex := os.Getenv("CONCORD_RELAY_SEED")
	if seedHex == "" {
		fmt.Fprintln(os.Stderr, "warning: CONCORD_RELAY_SEED unset — using a random identity (PeerID changes each run)")
		return identity.Generate()
	}
	seed, err := hex.DecodeString(seedHex)
	if err != nil {
		return nil, fmt.Errorf("CONCORD_RELAY_SEED must be hex: %w", err)
	}
	return identity.FromSeed(seed)
}
