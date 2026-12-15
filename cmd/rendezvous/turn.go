package main

// A TURN relay, so a Concord call can hide the participants' IP addresses from
// each other.
//
// WebRTC is peer-to-peer: by default the two ends connect directly, which means
// each learns the other's IP. For a call between friends that's fine. For a
// MEETING LINK you paste somewhere public, it is a deanonymization vector — a
// stranger who clicks it would otherwise see your home IP, and you theirs.
//
// TURN fixes this the standard way: when a client uses `iceTransportPolicy:
// "relay"`, it offers ONLY relayed candidates, so its real address never leaves
// its machine. If BOTH ends relay, the media flows client → TURN → client and
// neither peer sees the other's IP. The relay does (it has to, to forward), but
// the relay is already untrusted infrastructure that never sees plaintext:
// media stays DTLS-SRTP encrypted end-to-end. It moves the metadata from "any
// stranger with a link" to "the one relay you already bootstrap through".
//
// Auth is time-windowed HMAC (the coturn "REST" scheme, RFC 8489 §9.2, which
// pion/turn's NewLongTermAuthHandler validates): the credential endpoint issues
// short-lived username/password pairs derived from a shared secret, so the
// secret itself never ships to any client.

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/pion/logging"
	"github.com/pion/turn/v4"

	"github.com/ZahakJ/concord/internal/mediarelay"
	"github.com/ZahakJ/concord/internal/relayprobe"
)

// turnCredTTL is how long an issued TURN credential is valid. Short: a client
// fetches fresh creds when it starts a call, so a leaked pair is stale within
// the hour.
const turnCredTTL = time.Hour

// Per-IP budget for /turn. Minting a credential is one HMAC, so the cost being
// bounded here is not CPU: each pair is an hour's authorization to push media
// through the operator's relay, and the endpoint has to stay open to unauthed
// guests, so an IP is the only handle there is. One call per client per call
// setup means a burst of 20 covers page reloads and renegotiation while a
// harvester collecting credentials to hand around gets one every ten seconds.
const (
	turnCredsRate  = 0.1
	turnCredsBurst = 20.0
)

// The relay's ceilings. Tunables to set by measurement (docs/CALL-RELAY.md),
// not promises.
const (
	// turnMaxAllocs bounds the allocations held at once. A call between two
	// people holds two; an ICE restart briefly holds a third and fourth.
	turnMaxAllocs = 64
	// turnAllocRate is the most one allocation may send, in bytes per second:
	// 512 kbit/s, voice and low-bitrate video, the same ceiling a call takes
	// on a circuit through this node.
	turnAllocRate = 512e3 / 8
	// turnGlobalRate is the most the whole relay carries: 8 Mbit/s.
	turnGlobalRate = 8e6 / 8
)

// serveTURN starts the TURN relay when CONCORD_TURN_SECRET is set (no secret =
// feature off). It listens on CONCORD_TURN_PORT (default 3478) over TCP, which
// passes the restrictive networks that most need a relay.
//
// The relay binds no relayed socket. A TURN server normally gives each client
// a UDP port on the host and advertises it, and two clients that both relay
// then need the host to deliver a packet addressed to its own public address.
// A container behind a proxy edge cannot: on fly.io those packets were dropped
// (measured, July 2026), so the relay authenticated, allocated and carried
// nothing. Here an allocation's relayed address is a queue in this process
// (internal/mediarelay, the data plane the member relay already uses), and a
// packet from one allocation to another never leaves it. Both ends of a call
// allocate on this node, so that is the only path a call needs.
//
// It is also the only path there is. The relay has no code that sends to an
// IP address, so it cannot be an open relay, an amplifier, or a pivot into the
// operator's network: a permission is granted only towards a live allocation,
// and a packet for anything else is dropped. The filter that used to refuse
// private addresses is gone because there is nothing left for it to filter.
//
// A relay that starts is not yet a relay that is listed. /turn names it only
// when CONCORD_TURN_ADVERTISE=1 and the node has carried bytes between two
// allocations of its own at start; until then it answers only /turn?staged=1,
// which is what the release probe asks (scripts/release-rendezvous.sh relay
// --staged) to prove the deployed relay from outside before any app is told
// about it.
func serveTURN(ctx context.Context) *turnServer {
	secret := os.Getenv("CONCORD_TURN_SECRET")
	if secret == "" {
		return nil
	}
	public := os.Getenv("CONCORD_PUBLIC_HOST") // the fly hostname clients dial
	port := os.Getenv("CONCORD_TURN_PORT")
	if port == "" {
		port = "3478"
	}
	tcpListener, err := net.Listen("tcp", "0.0.0.0:"+port)
	if err != nil {
		fmt.Fprintln(os.Stderr, "turn: listen:", err)
		return nil
	}
	realm := public
	if realm == "" {
		realm = "concord"
	}
	ts := &turnServer{secret: secret, public: public, port: port, advertise: os.Getenv("CONCORD_TURN_ADVERTISE") == "1"}
	if err := ts.start(tcpListener, realm); err != nil {
		fmt.Fprintln(os.Stderr, "turn: start:", err)
		_ = tcpListener.Close()
		return nil
	}
	fmt.Println("TURN relay listening on :" + port + " (tcp) realm=" + realm)

	// A dead relay is worse than none, so the node proves its own before it
	// lists it: two allocations through the real listener, bytes each way.
	// This catches a broken data plane. It cannot catch a platform that does
	// not deliver the port from outside; the release probe does that.
	user, pass, _ := ts.credentials()
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	_, err = relayprobe.Carry(pctx, "turn:"+net.JoinHostPort("127.0.0.1", port)+"?transport=tcp", user, pass)
	cancel()
	switch {
	case err != nil:
		ts.advertise = false
		fmt.Fprintln(os.Stderr, "turn: NOT LISTED: the relay failed to carry bytes between two allocations of its own:", err)
	case !ts.advertise:
		fmt.Println("TURN relay carries bytes but is not listed: /turn?staged=1 only, until CONCORD_TURN_ADVERTISE=1.")
	default:
		fmt.Println("TURN relay carries bytes and is listed at /turn.")
	}

	go func() {
		<-ctx.Done()
		_ = ts.server.Close()
		ts.sw.Close()
	}()
	return ts
}

// start runs the relay on ln.
func (t *turnServer) start(ln net.Listener, realm string) error {
	lf := logging.NewDefaultLoggerFactory()
	lf.DefaultLogLevel = logging.LogLevelError
	t.sw = mediarelay.NewSwitch(turnMaxAllocs, turnAllocRate, turnGlobalRate)
	server, err := turn.NewServer(turn.ServerConfig{
		Realm:         realm,
		LoggerFactory: lf,
		// Time-windowed credentials: the same HMAC(secret, username) the
		// credential endpoint below issues.
		AuthHandler: turn.NewLongTermAuthHandler(t.secret, lf.NewLogger("turn")),
		ListenerConfigs: []turn.ListenerConfig{{
			Listener:              ln,
			RelayAddressGenerator: t.sw.Generator(),
			PermissionHandler:     t.sw.Permit,
		}},
	})
	if err != nil {
		return err
	}
	t.server = server
	return nil
}

type turnServer struct {
	server *turn.Server
	sw     *mediarelay.Switch
	secret string
	public string
	port   string
	// advertise: /turn lists the relay. Off, only /turn?staged=1 does.
	advertise bool
	// stunPort is the UDP port of this node's own STUN responder (stun.go),
	// empty when it is off. When set, /turn lists it. A node may run the
	// responder without the relay: then secret is empty and /turn lists the
	// responder alone.
	stunPort string

	// creds rate-limits /turn per client IP. A value, not a pointer: the zero
	// value works, so a turnServer built anywhere is never one credential
	// handler away from a nil dereference.
	creds ipLimiter
}

// credentials mints a fresh time-windowed username/password. Username is the
// expiry unix time (what NewLongTermAuthHandler parses); password is the HMAC
// over it, exactly as the handler recomputes to verify.
func (t *turnServer) credentials() (user, pass string, ttl int) {
	exp := time.Now().Add(turnCredTTL).Unix()
	user = strconv.FormatInt(exp, 10)
	mac := hmac.New(sha1.New, []byte(t.secret))
	_, _ = mac.Write([]byte(user))
	pass = base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return user, pass, int(turnCredTTL.Seconds())
}

// iceServer is the RTCIceServer shape a browser expects.
type iceServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

type turnCredsResponse struct {
	IceServers []iceServer `json:"iceServers"`
	TTL        int         `json:"ttl"`
}

// handleTURNCreds serves fresh ICE-server config (this node's own STUN
// responder when it runs one, plus this TURN relay with ephemeral creds) to any
// caller. It lists no server but this node. Whether a third party's STUN server
// is asked when this node runs none is the app's decision, behind a switch the
// user owns (frontend/src/lib/callice.js), not the operator's. It is intentionally open: the
// credentials are short-lived and the relay exists to be usable by unauthed
// guests joining a meeting link. It reveals nothing — the secret stays here.
//
// Open is not the same as unlimited, though: every issued pair is an hour of
// relay bandwidth someone else pays for, so the caller's IP is budgeted the
// same way the booking door budgets its visitors.
func (t *turnServer) handleTURNCreds(w http.ResponseWriter, r *http.Request) {
	if !t.creds.allow(clientIP(r), turnCredsRate, turnCredsBurst) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		http.Error(w, "too many credential requests — try again shortly", http.StatusTooManyRequests)
		return
	}
	host := t.public
	if host == "" {
		// Dev / direct-IP: derive the hostname from the request, WITHOUT the
		// gateway's port (the TURN relay listens on its own port). turn:host:port
		// must carry the TURN port, not the HTTPS one.
		host = r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
	}
	resp := turnCredsResponse{TTL: int(turnCredTTL.Seconds()), IceServers: []iceServer{}}
	if t.stunPort != "" {
		resp.IceServers = append(resp.IceServers, iceServer{URLs: []string{"stun:" + net.JoinHostPort(host, t.stunPort)}})
	}
	// The relay is listed when it is on and advertised; a relay still being
	// proved answers only the probe's ?staged=1, which no app sends.
	if t.secret != "" && (t.advertise || r.URL.Query().Get("staged") == "1") {
		user, pass, ttl := t.credentials()
		resp.TTL = ttl
		resp.IceServers = append(resp.IceServers, iceServer{
			// TURN over TCP (turns: would need the relay behind TLS; plain
			// turn: is fine here — the media inside is already DTLS-SRTP).
			URLs:       []string{"turn:" + host + ":" + t.port + "?transport=tcp"},
			Username:   user,
			Credential: pass,
		})
	}
	// Same-origin fetch from the guest page (connect-src 'self'); the member app
	// fetches server-side, so a permissive CORS header here is harmless and lets
	// the browser guest read it.
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(resp)
}
