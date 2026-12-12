package app

// The call media relay, app side (see internal/mediarelay for the mechanism
// and docs/DESIGN.md §9.4 for the reasoning).
//
// Stage 1 is the endpoint relay: a desktop carries the media of calls it is
// itself in, for a caller who cannot reach it directly (a phone behind carrier
// NAT). Both webviews allocate on that desktop's embedded TURN server, the
// phone's through a tunnel on the libp2p connection the two cores already
// hold. Relaying for calls this node is not in is stage 2.

import (
	"context"
	"errors"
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
		Open:   s.host.OpenMediaRelay,
		Direct: s.host.HasDirect,
	}
	if cnet.OnMobile() {
		return
	}
	s.relay.server = mediarelay.NewServer(mediarelay.Config{
		Self:  s.host.PeerID(),
		Gate:  s.mediaRelayGate,
		Admit: s.mediaRelayAdmit,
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
// is on, this node is in that call (stage 1: endpoint relay only), and p's
// account is a member of the call by this node's own MLS roster.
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
	return nil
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
		g, err := s.relay.server.LocalGrant(channelID)
		if err != nil {
			return nil, nil
		}
		if s.host.HasConnection(pid) && !s.host.HasDirect(pid) {
			s.relay.server.SetCircuit(channelID)
			g.Circuit = true
		}
		return callRelay(g, self), nil
	case peerServes && s.relay.client != nil:
		ctx, cancel := context.WithTimeout(s.ctx, 8*time.Second)
		defer cancel()
		g, err := s.relay.client.Grant(ctx, pid, channelID)
		if err != nil {
			return nil, nil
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
	if s.relay.client != nil {
		s.relay.client.CloseChannel(channelID)
	}
	if s.relay.server != nil {
		s.relay.server.CloseCall(channelID)
	}
}
