package app

// The call media relay, app side (see internal/mediarelay for the mechanism
// and docs/DESIGN.md §9.3 for the reasoning).
//
// Stage 1 is the endpoint relay: a desktop carries the media of calls it is
// itself in, for a caller who cannot reach it directly (a phone behind carrier
// NAT). Both webviews allocate on that desktop's embedded TURN server, the
// phone's through a tunnel on the libp2p connection the two cores already
// hold. Relaying for calls this node is not in is stage 2.

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/mediarelay"
	cnet "github.com/ZahakJ/concord/internal/net"
)

type mediaRelay struct {
	mu     sync.Mutex
	server *mediarelay.Server // nil on a phone
	client *mediarelay.Client
	on     atomic.Bool // the switch, desktop only
	// letIn holds, per call, the peers this node's own page has asked a relay
	// for (CallRelayFor): the page is what knows who is past a lock, so a
	// peer it never connected to is not relayed for. Guarded by mu.
	letIn map[string]map[peer.ID]bool
}

// CallRelay is one extra ICE server for one peer connection of a call.
type CallRelay struct {
	IceServer IceServer `json:"iceServer"`
	// Circuit: the libp2p path under the relay is a circuit through the
	// rendezvous, so the call should hold itself to voice and low-bitrate
	// video.
	Circuit bool `json:"circuit"`
	// Relay is the peer ID of the node relaying: this one or the other party.
	Relay string `json:"relay"`
}

// MediaRelayState is what the settings page shows.
type MediaRelayState struct {
	// Available: this device can serve (a desktop). A phone only uses one.
	Available bool `json:"available"`
	On        bool `json:"on"`
}

// MediaRelayAvailable reports whether this build can serve a relay at all:
// a desktop can, a phone only uses one.
func MediaRelayAvailable() bool { return !cnet.OnMobile() }

var errRelayOff = errors.New("app: media relay is off")

func (s *Service) startMediaRelay() {
	s.relay.client = &mediarelay.Client{
		Open:      s.host.OpenMediaRelay,
		Direct:    s.host.HasDirect,
		SharedHop: s.host.IsRendezvous,
	}
	if cnet.OnMobile() {
		return
	}
	s.relay.server = mediarelay.NewServer(mediarelay.Config{
		Self:      s.host.PeerID(),
		Gate:      s.mediaRelayGate,
		Admit:     s.mediaRelayAdmit,
		SharedHop: s.host.IsRendezvous,
	})
	s.SetMediaRelay(!LoadNetConfig(s.dataDir).MediaRelayOff)
}

func (s *Service) stopMediaRelay() {
	if s.relay.server != nil {
		s.relay.server.Close()
	}
	if s.relay.client != nil {
		s.relay.client.Close()
	}
}

// SetMediaRelay turns serving on or off for the running session. Off, the
// handler is unregistered (identify tells our peers) and every relayed call
// ends; the calls themselves fall back to whatever else connects them.
func (s *Service) SetMediaRelay(on bool) {
	srv := s.relay.server
	if srv == nil {
		return
	}
	s.relay.mu.Lock()
	defer s.relay.mu.Unlock()
	s.relay.on.Store(on)
	if on {
		srv.Reopen()
		s.host.ServeMediaRelay(srv.HandleStream)
		return
	}
	s.host.StopMediaRelay()
	srv.Close()
}

// MediaRelay reports the switch.
func (s *Service) MediaRelay() MediaRelayState {
	return MediaRelayState{Available: s.relay.server != nil, On: s.relay.server != nil && s.relay.on.Load()}
}

// mediaRelayGate is asked before a byte of a relay stream is read: a member
// of a guild we share (the circuit relay's own test) or a known contact, and
// not blocked. The roster check proper is mediaRelayAdmit's.
func (s *Service) mediaRelayGate(p peer.ID) bool {
	fpr := s.presence(p).Fingerprint
	if fpr == "" || s.IsBlocked(fpr) {
		return false
	}
	return s.host.IsMember(p) || s.knownContact(fpr)
}

// mediaRelayAdmit decides whether p may relay through this node for
// channelID now, and is asked again every 30 seconds while it does: the switch
// is on, this node is in that call (stage 1: endpoint relay only), p's account
// is a member of the call by this node's own MLS roster, p is in this node's
// voice roster for the room (heard announcing a join within its TTL), and
// this node's page has opened a connection to p, which it does only past the
// room's lock.
func (s *Service) mediaRelayAdmit(p peer.ID, channelID string) error {
	if !s.relay.on.Load() {
		return errRelayOff
	}
	if !s.InVoiceRoom(channelID) {
		return errors.New("app: not in that call")
	}
	if p == s.host.PeerID() {
		return nil
	}
	fpr := s.presence(p).Fingerprint
	if s.IsBlocked(fpr) || !s.callMember(channelID, fpr) {
		return errors.New("app: not a member of that call")
	}
	if !s.inVoiceRoster(channelID, p) {
		s.forgetRelayPeer(channelID, p) // gone quiet: the page must let it in again
		return errors.New("app: not in the room")
	}
	s.relay.mu.Lock()
	let := s.relay.letIn[channelID][p]
	s.relay.mu.Unlock()
	if !let {
		return errors.New("app: not let into the call by this page")
	}
	return nil
}

// inVoiceRoster reports whether p has announced a join in channelID recently
// enough to count as in the room (voiceroom.go).
func (s *Service) inVoiceRoster(channelID string, p peer.ID) bool {
	s.voiceMu.Lock()
	defer s.voiceMu.Unlock()
	at, ok := s.voicePeers[channelID][p]
	return ok && time.Since(at) <= voicePeerTTL
}

// letIntoRelay records that this node's page connects to p in channelID.
func (s *Service) letIntoRelay(channelID string, p peer.ID) {
	s.relay.mu.Lock()
	defer s.relay.mu.Unlock()
	if s.relay.letIn == nil {
		s.relay.letIn = map[string]map[peer.ID]bool{}
	}
	if s.relay.letIn[channelID] == nil {
		s.relay.letIn[channelID] = map[peer.ID]bool{}
	}
	if len(s.relay.letIn[channelID]) < 64 {
		s.relay.letIn[channelID][p] = true
	}
}

// forgetRelayPeer drops p from channelID's let-in set: it left the room, or
// its joins stopped. relay.mu is taken last, under voiceMu if the caller holds
// it, and nothing takes voiceMu under relay.mu.
func (s *Service) forgetRelayPeer(channelID string, p peer.ID) {
	s.relay.mu.Lock()
	defer s.relay.mu.Unlock()
	delete(s.relay.letIn[channelID], p)
	if len(s.relay.letIn[channelID]) == 0 {
		delete(s.relay.letIn, channelID)
	}
}

// CallRelayFor returns the relay a peer connection to peerID in channelID's
// call should offer as one more ICE server, or nil when there is none.
//
// Both ends of a connection must allocate on the same relay, because relayed
// addresses mean something only inside one. Stage 1 uses one of the two
// endpoints, which each side can work out alone: whichever serves, and if both
// do, the lower peer ID. The other side's answer comes from identify, so a
// disagreement (identify not yet in) costs a relay candidate that pairs with
// nothing, and the call behaves as it would without a relay.
func (s *Service) CallRelayFor(channelID, peerID string) (*CallRelay, error) {
	t0 := time.Now()
	r, err := s.callRelayFor(channelID, peerID)
	ev := map[string]any{"peer": peerID, "ms": float64(time.Since(t0).Milliseconds())}
	switch {
	case err != nil:
		ev["result"], ev["err"] = "error", err.Error()
	case r == nil:
		ev["result"] = "none"
	default:
		ev["result"], ev["circuit"] = "granted", r.Circuit
		if r.Relay == s.host.PeerID().String() {
			ev["role"] = "self"
		} else {
			ev["role"] = "peer"
		}
	}
	s.LogCall("relay", ev)
	return r, err
}

func (s *Service) callRelayFor(channelID, peerID string) (*CallRelay, error) {
	if strings.HasPrefix(peerID, "guest:") {
		return nil, nil // a browser guest has no libp2p identity to tunnel over
	}
	pid, err := peer.Decode(peerID)
	if err != nil {
		return nil, err
	}
	if pid == s.host.PeerID() || !s.InVoiceRoom(channelID) {
		return nil, nil
	}
	if fpr := s.presence(pid).Fingerprint; s.IsBlocked(fpr) || !s.callMember(channelID, fpr) {
		return nil, nil
	}
	self := s.host.PeerID()
	selfServes := s.relay.server != nil && s.relay.on.Load()
	peerServes := s.host.ServesMediaRelay(pid)
	switch {
	case selfServes && (!peerServes || self < pid):
		s.letIntoRelay(channelID, pid)
		g, err := s.relay.server.LocalGrant(channelID)
		if err != nil {
			return nil, nil
		}
		// CONCORD_E2E_RELAY_CIRCUIT=1 makes an end-to-end test's direct
		// connection count as a circuit, so its call takes the circuit's caps.
		if s.host.HasConnection(pid) && (s.host.OnSharedCircuit(pid) || os.Getenv("CONCORD_E2E_RELAY_CIRCUIT") == "1") {
			s.relay.server.SetCircuit(channelID)
			g.Circuit = true
		}
		return callRelay(g, self), nil
	case peerServes && s.relay.client != nil:
		ctx, cancel := context.WithTimeout(s.ctx, 8*time.Second)
		defer cancel()
		g, err := s.relay.client.Grant(ctx, pid, channelID)
		if errors.Is(err, mediarelay.ErrRefused) {
			// The relay's page had not let this peer in yet (it waits a few
			// seconds for that): ask once more, for a page slower than that.
			g, err = s.relay.client.Grant(ctx, pid, channelID)
		}
		if err != nil {
			return nil, nil
		}
		if os.Getenv("CONCORD_E2E_RELAY_CIRCUIT") == "1" {
			g.Circuit = true
		}
		return callRelay(g, pid), nil
	}
	return nil, nil
}

func callRelay(g mediarelay.Grant, relay peer.ID) *CallRelay {
	return &CallRelay{
		IceServer: IceServer{URLs: []string{g.URL}, Username: g.Username, Credential: g.Credential},
		Circuit:   g.Circuit,
		Relay:     relay.String(),
	}
}

// endCallRelay closes this node's relay state for a call it left: the pipes
// it used and the relay it served.
func (s *Service) endCallRelay(channelID string) {
	s.relay.mu.Lock()
	delete(s.relay.letIn, channelID)
	s.relay.mu.Unlock()
	if s.relay.client != nil {
		s.relay.client.CloseChannel(channelID)
	}
	if s.relay.server != nil {
		s.relay.server.CloseCall(channelID)
	}
}
