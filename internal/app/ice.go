package app

// Client side of IP-private calls (see cmd/rendezvous/turn.go for the relay).
//
// A member's app fetches ICE configuration — the rendezvous's own STUN
// responder when it runs one, plus a TURN relay with fresh short-lived
// credentials — from the rendezvous it already bootstraps through. No server
// outside that rendezvous is ever listed. The frontend adds these to its RTCPeerConnection and, when the user
// wants IP privacy (or when a browser guest is in the call), forces
// `iceTransportPolicy: "relay"` so its real address never leaves the machine.
//
// Fetching over HTTP leaks nothing new: the app is already connected to this
// same rendezvous over libp2p, so it already knows our IP. The win is that our
// CALL PEERS stop learning it.

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"time"
)

// IceServer is the RTCIceServer shape the browser expects.
type IceServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

// IceConfig is what the frontend needs to open an (optionally relayed) call.
type IceConfig struct {
	IceServers []IceServer `json:"iceServers"`
	// RelayAvailable is true when a TURN relay is configured, i.e. when hiding
	// your IP is actually possible. The privacy page says so without it.
	RelayAvailable bool `json:"relayAvailable"`
	// PeerRelayOnly is for the browser suite only: calls use relay-only ICE
	// with the member relay as their one server, so a spec can prove media
	// crosses it. Set only by CONCORD_E2E_PEER_RELAY_ONLY=1 in the core's
	// environment, which the e2e harness alone sets.
	PeerRelayOnly bool `json:"peerRelayOnly,omitempty"`
	// RelayBusy: the rendezvous runs a relay and held it back from this
	// answer (this address's credentials are spent for now, or the relay is
	// over its day or failed its probe). Not the same as no relay: a call
	// that must hide its address waits for one rather than going direct.
	RelayBusy bool `json:"relayBusy,omitempty"`
	// Status says what the rendezvous answered: IceOK, or why IceServers is
	// empty (IceNoRendezvous, IceNotOffered, IceUnreachable). A client shows
	// the last three; a call started without saying so looks like one that is
	// still connecting, for as long as anyone waits.
	Status string `json:"status,omitempty"`
}

// What the rendezvous said when asked for call servers (IceConfig.Status).
const (
	// IceOK: the rendezvous listed at least one server.
	IceOK = "ok"
	// IceNoRendezvous: no rendezvous with a gateway is configured, so there
	// was nobody to ask.
	IceNoRendezvous = "no-rendezvous"
	// IceNotOffered: the rendezvous answered, and it runs neither a STUN
	// responder nor a relay. A redeploy changes that; asking again does not.
	IceNotOffered = "not-offered"
	// IceUnreachable: the rendezvous did not give a usable answer in the time
	// a call start can wait, after asking more than once.
	IceUnreachable = "unreachable"
)

// How the gateway is asked. A call start waits on this, so the whole of it is
// bounded: three tries of three seconds, a short pause between them.
var (
	iceFetchTries   = 3
	iceFetchTimeout = 3 * time.Second
	iceFetchPause   = 400 * time.Millisecond
)

// CallIceServers returns ICE configuration for a call, fetching fresh TURN
// credentials from the rendezvous gateway when one is deployed. A call is
// never blocked by the relay being absent or unreachable: it then gets no
// server of the rendezvous's. It is never left to find that out by itself
// either. An empty list is one of three things, Status says which, and each
// is written to the log and the call log, because a call with no STUN answer
// and no relay offers its local addresses alone and connects two people on
// different networks only by luck, and used to do so without a word anywhere.
func (s *Service) CallIceServers() IceConfig {
	if os.Getenv("CONCORD_E2E_PEER_RELAY_ONLY") == "1" {
		return IceConfig{IceServers: []IceServer{}, PeerRelayOnly: true}
	}
	cfg := fetchIce(s.ctx, s.guestGatewayBase())
	if cfg.Status != IceOK {
		log.Printf("concord/app: NO CALL SERVERS (%s): calls from this device offer local addresses only and will not connect across networks unless a member's computer relays them", cfg.Status)
		s.LogCall("error", map[string]any{"reason": "ice-" + cfg.Status})
	}
	return cfg
}

// fetchIce asks the gateway at base for its call servers. A transport error,
// a 5xx, a 429 and a body that is not the list are passing trouble and are
// asked again; a 404 is the gateway saying it has neither server, and so is a
// list with nothing in it.
func fetchIce(ctx context.Context, base string) IceConfig {
	none := noIce
	if base == "" {
		return none(IceNoRendezvous)
	}
	for try := 0; try < iceFetchTries; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return none(IceUnreachable)
			case <-time.After(iceFetchPause):
			}
		}
		servers, busy, final, ok := fetchIceOnce(ctx, base)
		if ok && busy && try < iceFetchTries-1 {
			continue // a credential may free up a moment later
		}
		if !ok {
			if final {
				return none(IceNotOffered)
			}
			continue
		}
		// A relay is present only if at least one server is a turn: URL.
		relay := false
		for _, srv := range servers {
			for _, u := range srv.URLs {
				if len(u) >= 5 && u[:5] == "turn:" {
					relay = true
				}
			}
		}
		return IceConfig{IceServers: servers, RelayAvailable: relay, RelayBusy: busy && !relay, Status: IceOK}
	}
	return none(IceUnreachable)
}

// noIce is the configuration when the rendezvous gave no servers: none at all,
// and why. This layer reports only what the rendezvous itself offers; whether
// a public STUN server is added on top is the frontend's decision, because it
// depends on a setting the user owns (frontend/src/lib/callice.js).
func noIce(status string) IceConfig {
	return IceConfig{IceServers: []IceServer{}, Status: status}
}

// stagedRelayBuild is "1" in a development build made with
// DEV_STAGED_RELAY=1 (Makefile): a phone, which has no environment to set.
var stagedRelayBuild string

// icePath is what the gateway is asked. CONCORD_DEV_STAGED_RELAY=1, or a
// build made with DEV_STAGED_RELAY=1, asks for the relay a rendezvous runs and
// does not list yet (/turn?staged=1): a development switch, for proving a
// staged relay with real calls before the operator advertises it
// (docs/CALL-RELAY.md, proving step 4). No release sets it.
func icePath() string {
	if os.Getenv("CONCORD_DEV_STAGED_RELAY") == "1" || stagedRelayBuild == "1" {
		return "/turn?staged=1"
	}
	return "/turn"
}

// fetchIceOnce is one request. ok: servers is the gateway's list. Otherwise
// final says whether the answer was the gateway's own (it offers none) or
// trouble that another try may get past.
// busy: the gateway said it held its relay back from this answer.
func fetchIceOnce(ctx context.Context, base string) (servers []IceServer, busy, final, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, iceFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+icePath(), nil)
	if err != nil {
		return nil, false, true, false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, false, false, false
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, false, true, false
	case resp.StatusCode != http.StatusOK:
		return nil, false, false, false
	}
	var out struct {
		IceServers []IceServer `json:"iceServers"`
		Relay      string      `json:"relay"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil {
		return nil, false, false, false
	}
	if len(out.IceServers) == 0 {
		return nil, false, true, false
	}
	return out.IceServers, out.Relay == "busy", false, true
}
