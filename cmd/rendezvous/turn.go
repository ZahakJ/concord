package main

// A TURN relay, so a Concord call connects when the two networks defeat a
// direct path, and so a call can hide the participants' IP addresses from each
// other. docs/CALL-RELAY.md is the design; this file is its slices 1 and 2.
//
// WebRTC is peer-to-peer: by default the two ends connect directly, which means
// each learns the other's IP. When a client uses `iceTransportPolicy:
// "relay"`, it offers ONLY relayed candidates, so its real address never leaves
// its machine. If BOTH ends relay, the media flows client → relay → client and
// neither peer sees the other's IP. The relay does (it has to, to forward), but
// media stays DTLS-SRTP encrypted end-to-end and the relay never holds a key.
//
// Auth is the coturn "REST" scheme (RFC 8489 §9.2): the credential endpoint
// derives username/password pairs from a shared secret, so the secret itself
// never ships to any client. The username carries a room and the time by which
// the credential must first be used (credentials below).

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pion/logging"
	"github.com/pion/turn/v4"

	"github.com/ZahakJ/concord/internal/mediarelay"
	"github.com/ZahakJ/concord/internal/relayprobe"
)

// A credential's life. It must be used to allocate within turnBeginWithin of
// being issued; an allocation made in time keeps refreshing, and keeps its
// permissions, until turnCeiling after issue. Neither is the length of a call
// in the ordinary case: a call that started in time runs as long as it lasts,
// up to the ceiling. A leaked credential is good for five minutes and only in
// its own room.
const (
	turnBeginWithin = 5 * time.Minute
	turnCeiling     = 12 * time.Hour
)

// Per-address budget for /turn. Minting a credential is one HMAC, so the cost
// being bounded here is not CPU: each pair is a licence to push media through
// the operator's relay, and the endpoint has to stay open to unauthed guests,
// so an address is the only handle there is. One call per peer connection
// means a burst of 20 covers page reloads and renegotiation while a harvester
// gets one every ten seconds. A credential with no room (today's clients,
// until the call layer sends room tokens) gets a smaller budget.
const (
	turnCredsRate          = 0.1
	turnCredsBurst         = 20.0
	turnUnscopedCredsRate  = 1.0 / 30
	turnUnscopedCredsBurst = 16.0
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
	// turnRoomAllocs bounds a room: the two ends of one peer connection and
	// the overlap of an ICE restart.
	turnRoomAllocs = 4
	// turnUnscopedAllocs bounds what one credential with no room allocates.
	// A web engine allocates once per local network, so the cap is what keeps
	// one connection on a machine with many networks from taking more than
	// it needs. The app gives every connection, and every ICE restart, a
	// credential of its own (frontend/src/lib/voice.js, _takeIce), so this
	// bounds a connection, not a call.
	turnUnscopedAllocs = 2
	// turnAllocsPerAddr bounds the allocations of one client address (a /64
	// for IPv6). A meeting's host holds two for each relayed connection, and
	// guests at the host's own address (a second browser, a phone on the
	// same wifi) share the address: sixteen is a host with six others and
	// two guests at home. It was four, which left a meeting's third
	// connection with no relay at all.
	turnAllocsPerAddr = 16
	// turnAllocPackets is the most datagrams a second one allocation may
	// send: voice is 50, video at the call layer's cap under 150.
	turnAllocPackets = 500
	// turnAllocBurstPerAddr and turnAllocEvery bound how often one client
	// address may begin an allocation: thirty-two at once, then one every two
	// seconds. An engine asks once per local network for each connection, so
	// a meeting's host on a machine with five networks asks five times a
	// connection. It is what keeps the relay's address pool from being
	// walked round (mediarelay.Switch) by one client.
	turnAllocBurstPerAddr = 32.0
	turnAllocEvery        = 2 * time.Second
	// turnDailyGB is the default daily budget, in gigabytes written to
	// clients (10^9 bytes, packet headers counted): about 180 hours of voice, and at the host's listed price at most
	// about 6 USD a month were it spent every day. CONCORD_TURN_DAILY_GB sets
	// it.
	turnDailyGB = 10
	// turnCheckEvery is how often the node proves its relay to itself.
	turnCheckEvery = 10 * time.Minute
)

// unscopedRoom is the class every credential without a room pairs within.
// Such allocations reach each other (today's clients ask /turn with no room,
// each end on its own), never a scoped room's; each such credential is its own
// count of turnUnscopedAllocs.
const unscopedRoom = "unscoped"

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
// operator's network: a permission is granted only towards a live allocation
// in the asker's own room, and a packet for anything else is dropped.
//
// A relay that starts is not yet a relay that is listed. /turn names it only
// when all of these hold: CONCORD_TURN_ADVERTISE=1; the node's own self-check,
// at start and every ten minutes, last carried bytes between two allocations
// of its own; and the day's byte budget is not spent. Without the first it
// answers only /turn?staged=1, which is what the release probe asks
// (scripts/release-rendezvous.sh relay --staged) to prove the deployed relay
// from outside before any app is told about it.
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
	budget, err := turnBudget(os.Getenv("CONCORD_TURN_DAILY_GB"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "turn:", err, "- relay off")
		return nil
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
	ts := &turnServer{
		secret: secret, public: public, port: port,
		advertise:  os.Getenv("CONCORD_TURN_ADVERTISE") == "1",
		budget:     budget,
		trustProxy: behindFly,
	}
	if err := ts.start(tcpListener, realm); err != nil {
		fmt.Fprintln(os.Stderr, "turn: start:", err)
		_ = tcpListener.Close()
		return nil
	}
	proxy := ""
	if ts.trustProxy {
		proxy = ", client addresses from the edge's PROXY header"
	}
	fmt.Printf("TURN relay listening on :%s (tcp) realm=%s, daily budget %.1f GB%s\n", port, realm, float64(budget)/1e9, proxy)

	// A dead relay is worse than none, so the node proves its own before it
	// lists it, and keeps proving it: two allocations through the real
	// listener, bytes each way. This catches a broken data plane. It cannot
	// catch a platform that does not deliver the port from outside; the
	// release probe does that.
	ts.checkURL = "turn:" + net.JoinHostPort("127.0.0.1", port) + "?transport=tcp"
	ts.selfCheck(ctx)
	go func() {
		tick := time.NewTicker(turnCheckEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				ts.selfCheck(ctx)
			}
		}
	}()

	go func() {
		<-ctx.Done()
		_ = ts.server.Close()
		ts.sw.Close()
	}()
	return ts
}

// turnBudget parses CONCORD_TURN_DAILY_GB: gigabytes a day, default
// turnDailyGB. There is no "unlimited": a relay without a budget is a bill
// without one.
func turnBudget(v string) (int64, error) {
	if v == "" {
		return turnDailyGB * 1e9, nil
	}
	gb, err := strconv.ParseFloat(v, 64)
	if err != nil || !(gb > 0 && gb <= 10000) {
		return 0, fmt.Errorf("CONCORD_TURN_DAILY_GB=%q is not a number of gigabytes above 0 and at most 10000", v)
	}
	return int64(gb * 1e9), nil
}

// selfCheck carries bytes between two allocations of the node's own, through
// its own listener, and lists or unlists the relay on the result.
func (t *turnServer) selfCheck(ctx context.Context) {
	user, pass, _ := t.credentials(randomRoom())
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	_, err := relayprobe.Carry(pctx, t.checkURL, user, pass)
	cancel()
	if ctx.Err() != nil {
		return
	}
	first := !t.checked.Swap(true)
	was := t.healthy.Swap(err == nil)
	switch {
	case err != nil && (was || first):
		fmt.Fprintln(os.Stderr, "turn: NOT LISTED: the relay failed to carry bytes between two allocations of its own:", err)
	case err == nil && !was && !t.advertise:
		fmt.Println("TURN relay carries bytes but is not listed: /turn?staged=1 only, until CONCORD_TURN_ADVERTISE=1.")
	case err == nil && !was:
		fmt.Println("TURN relay carries bytes and is listed at /turn.")
	}
}

// start runs the relay on ln.
func (t *turnServer) start(ln net.Listener, realm string) error {
	lf := logging.NewDefaultLoggerFactory()
	lf.DefaultLogLevel = logging.LogLevelError
	t.sw = mediarelay.NewSwitch(turnMaxAllocs, turnAllocRate, turnGlobalRate)
	t.sw.SetDailyBudget(t.budget)
	t.sw.SetPacketRate(turnAllocPackets)
	t.sw.MeterAtSocket()
	server, err := turn.NewServer(turn.ServerConfig{
		Realm:         realm,
		LoggerFactory: lf,
		AuthHandler:   t.auth,
		QuotaHandler:  t.quota,
		EventHandler: turn.EventHandler{
			OnAuth: func(src, _ net.Addr, _, _, _, _ string, ok bool) {
				if ok {
					t.conns.authed(src)
				}
			},
			OnAllocationCreated: t.allocated,
		},
		ListenerConfigs: []turn.ListenerConfig{{
			Listener:              relayListener{ln, t},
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
	// budget is the bytes a UTC day the relay carries (turnBudget).
	budget int64
	// healthy: the last self-check carried bytes. checked: one has run.
	healthy, checked atomic.Bool
	// checkURL is the node's own listener, for the self-check.
	checkURL string
	// trustProxy: read the edge's PROXY header for the client's address
	// (behind fly only, proxyproto.go).
	trustProxy bool
	// stunPort is the UDP port of this node's own STUN responder (stun.go),
	// empty when it is off. When set, /turn lists it. A node may run the
	// responder without the relay: then secret is empty and /turn lists the
	// responder alone.
	stunPort string
	// now is the clock credentials are minted and judged by (a test moves it).
	now func() time.Time
	// self reports a socket peer that is this node itself (default: a
	// loopback address); behind the edge only such a connection may come
	// without a PROXY header.
	self func(net.IP) bool

	// creds and unscoped rate-limit /turn per client address; answers is the
	// budget of answers to clients that have not authenticated (relayconn.go).
	// Values, not pointers: the zero value works, so a turnServer built
	// anywhere is never one handler away from a nil dereference.
	creds, unscoped, answers ipLimiter
	// allocs is the per-address budget of Allocate requests (quota).
	allocs ipLimiter
	conns  connTable
	// maxConns, when set, replaces turnMaxConns (a test).
	maxConns int
	// noProxyAt is when a connection without the edge's header was last
	// reported (noteNoProxy), in unix seconds.
	noProxyAt atomic.Int64
	// connTimes, when set, replaces the connection timeouts (relayconn.go).
	connTimes connTimes
}

func (t *turnServer) clock() time.Time {
	if t.now != nil {
		return t.now()
	}
	return time.Now()
}

func (t *turnServer) isSelf(ip net.IP) bool {
	if t.self != nil {
		return t.self(ip)
	}
	return ip.IsLoopback()
}

// listed reports whether /turn names the relay: it runs, it last proved
// itself, the day's budget is not spent, and it is advertised or the asker
// wants the staged relay.
func (t *turnServer) listed(staged bool) bool {
	return t.offered(staged) && t.healthy.Load() && (t.sw == nil || !t.sw.OverBudget())
}

// offered reports whether this node runs a relay the asker may be given at
// all, whether or not it can hand one out right now.
func (t *turnServer) offered(staged bool) bool {
	return t.secret != "" && (t.advertise || staged)
}

// A room token is 128 random bits in lowercase hex. The offerer draws one per
// peer connection and both ends ask /turn?room= with it (slice 4). A
// credential with no room gets a room of its own making: "u" and 64 random
// bits, so that two credentials minted in the same second are counted apart.
func randomRoom() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func unscopedToken() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "u" + hex.EncodeToString(b[:])
}

func isHex(s string) bool {
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func validRoom(r string) bool { return len(r) == 32 && isHex(r) }

func validUnscoped(r string) bool { return len(r) == 17 && r[0] == 'u' && isHex(r[1:]) }

// credentials mints a username/password for room. The username is
// "<begin-by unix time>:<room>"; the password is the HMAC over it, which a
// client turns into the long-term key (RFC 8489 §9.2) exactly as auth does.
func (t *turnServer) credentials(room string) (user, pass string, ttl int) {
	begin := t.clock().Add(turnBeginWithin).Unix()
	user = strconv.FormatInt(begin, 10) + ":" + room
	return user, t.password(user), int(turnBeginWithin.Seconds())
}

func (t *turnServer) password(user string) string {
	mac := hmac.New(sha1.New, []byte(t.secret))
	_, _ = mac.Write([]byte(user))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// turnCred is a parsed username.
type turnCred struct {
	beginBy time.Time
	room    string // the pairing class: the token, or unscopedRoom
	count   string // what the allocation counts against
	cap     int    // and how many that holds
}

// issued is when the credential was minted.
func (c turnCred) issued() time.Time { return c.beginBy.Add(-turnBeginWithin) }

// parseCred reads a username minted by credentials. Anything else is refused,
// before any key is derived for it.
func parseCred(user string) (turnCred, bool) {
	ts, room, ok := strings.Cut(user, ":")
	if !ok || len(ts) == 0 || len(ts) > 12 {
		return turnCred{}, false
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || sec <= 0 {
		return turnCred{}, false
	}
	c := turnCred{beginBy: time.Unix(sec, 0)}
	switch {
	case validRoom(room):
		c.room, c.count, c.cap = room, room, turnRoomAllocs
	case validUnscoped(room):
		c.room, c.count, c.cap = unscopedRoom, room, turnUnscopedAllocs
	default:
		return turnCred{}, false
	}
	return c, true
}

// auth is pion's AuthHandler, asked on every authenticated request. It
// accepts a well-formed credential until turnCeiling after it was issued;
// whether it may still begin an allocation is quota's question.
func (t *turnServer) auth(user, realm string, _ net.Addr) ([]byte, bool) {
	c, ok := parseCred(user)
	if !ok || t.clock().After(c.issued().Add(turnCeiling)) {
		return nil, false
	}
	return turn.GenerateAuthKey(user, realm, t.password(user)), true
}

// quota is pion's QuotaHandler, asked once per Allocate after the request has
// authenticated. An allocation begins only within turnBeginWithin of the
// credential's issue, only while the relay has budget, and only with a place
// in its room and under its client address's cap.
func (t *turnServer) quota(user, _ string, src net.Addr) bool {
	c, ok := parseCred(user)
	if !ok || t.clock().After(c.beginBy) {
		return false
	}
	ip := addrIP(src)
	if ip == nil {
		return false
	}
	key := limitKey(ip)
	if !t.allocs.allow(key, 1/turnAllocEvery.Seconds(), turnAllocBurstPerAddr) {
		return false
	}
	return t.sw.Reserve(src, c.room, c.count, c.cap, key, turnAllocsPerAddr)
}

// noteNoProxy says, at most once a minute, that a connection reached the
// relay behind the edge without the edge's PROXY header. Nothing outside
// reaches the port but through the edge, so this is the service declared
// without its proxy_proto handler: every client is being refused while the
// node's own self-check, which comes from loopback, goes on passing.
func (t *turnServer) noteNoProxy(from net.Addr) {
	now := time.Now().Unix()
	if last := t.noProxyAt.Load(); now-last < 60 || !t.noProxyAt.CompareAndSwap(last, now) {
		return
	}
	fmt.Fprintf(os.Stderr, "turn: REFUSING CLIENTS: a connection from %s came without the edge's PROXY header. Declare the service with handlers = [\"proxy_proto\"] (version v2), infra/rendezvous/fly.rendezvous.toml.\n", from)
}

// allocated binds an allocation pion has just made to the room quota reserved
// for it, to end at the credential's ceiling.
func (t *turnServer) allocated(src, _ net.Addr, _, user, _ string, relay net.Addr, _ int) {
	c, ok := parseCred(user)
	if !ok || !t.sw.Bind(src, relay, c.issued().Add(turnCeiling)) {
		fmt.Fprintln(os.Stderr, "turn: an allocation with no reservation was closed")
	}
}

func addrIP(a net.Addr) net.IP {
	switch v := a.(type) {
	case *net.TCPAddr:
		return v.IP
	case *net.UDPAddr:
		return v.IP
	}
	return nil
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
	// Relay is "busy" when the node runs a listed relay and left it out of
	// this answer because the asker's budget of credentials is spent. A
	// client must not read such an answer as a node without a relay: a
	// guest page that did would join directly and hand the host its address.
	Relay string `json:"relay,omitempty"`
}

// handleTURNCreds serves fresh ICE-server config (this node's own STUN
// responder when it runs one, plus this TURN relay with fresh credentials when
// it is listed) to any caller. It lists no server but this node. Whether a
// third party's STUN server is asked when this node runs none is the app's
// decision, behind a switch the user owns (frontend/src/lib/callice.js), not
// the operator's.
//
// ?room=<32 hex> scopes the credential to that room; without it the
// credential is unscoped (see unscopedRoom) and comes out of a second, smaller
// budget per address, past which the answer leaves the relay out.
// ?staged=1 lists a relay that runs and is not advertised (the release probe).
//
// It is intentionally open, because a guest joining a meeting link has no
// account. Open is bounded: per address here, and per room, per allocation,
// per node and per day in the relay.
func (t *turnServer) handleTURNCreds(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	q := r.URL.Query()
	room := q.Get("room")
	if room != "" && !validRoom(room) {
		http.Error(w, "room must be 32 lowercase hex digits", http.StatusBadRequest)
		return
	}
	ip := clientIP(r)
	if !t.creds.allow(ip, turnCredsRate, turnCredsBurst) {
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
	resp := turnCredsResponse{TTL: int(turnBeginWithin.Seconds()), IceServers: []iceServer{}}
	if t.stunPort != "" {
		resp.IceServers = append(resp.IceServers, iceServer{URLs: []string{"stun:" + net.JoinHostPort(host, t.stunPort)}})
	}
	// A credential with no room comes out of a second, smaller budget; past
	// it the answer still lists the STUN responder and leaves the relay out.
	staged := q.Get("staged") == "1"
	listed := t.listed(staged)
	if listed && room == "" && !t.unscoped.allow(ip, turnUnscopedCredsRate, turnUnscopedCredsBurst) {
		resp.Relay = "busy"
		listed = false
	}
	// A relay this node offers but holds back right now (the day's budget is
	// spent, or it failed its last health probe) is busy too, not absent: a
	// client told "no relay here" would go direct and hand its address to the
	// other end, and anyone able to spend the budget could make it do so.
	if !listed && t.offered(staged) {
		resp.Relay = "busy"
	}
	if listed {
		if room == "" {
			room = unscopedToken()
		}
		user, pass, ttl := t.credentials(room)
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
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(resp)
}
