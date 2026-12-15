package app

import (
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/domain"
)

// dmgate.go keeps a conversation's gossip between its participants.
//
// A conversation's messages travel on gossipsub topics, and gossipsub sends a
// topic's messages to any connected peer that says it subscribes to it. The
// topic names are hashes only a participant can compute, but a node tells
// every peer it connects to which topics it holds. So a stranger on the same
// rendezvous, or a member of some guild shared with one participant, could
// read a direct message's topic off either end, subscribe, and receive every
// message of the conversation as it was sent: sealed, but with its moment,
// its exact size and which of the two published it, and the typing and call
// presence beside it in the clear.
//
// The gate is the peer filter the pubsub layer asks before a peer is taken
// into a topic's mesh or gossiped to
// (net.PubSub.SetPeerGate): for a topic of a direct conversation, only the
// devices seated in that conversation's group are sent anything. It covers
// direct messages, group DMs and Notes. A guild's topics are not gated here.
//
// What it does not do: the topic's name is still announced, so a connected
// peer can still see that two devices hold a topic in common.

// dmGate is read from gossipsub's event loop, so it has its own lock and
// never takes Service.mu or calls into the MLS engine while answering.
type dmGate struct {
	mu     sync.RWMutex
	topics map[string]string               // topic -> conversation (guild id)
	peers  map[string]map[peer.ID]struct{} // conversation -> its devices; absent: not known, everyone passes
	at     map[string]time.Time            // conversation -> when peers was read
	busy   map[string]bool                 // conversation -> a refresh is running
}

// dmGateStale is how old a roster may be before a refusal has it read again:
// a device seated a moment ago is refused at most once.
const dmGateStale = 3 * time.Second

func (s *Service) dmGateAllows(pid peer.ID, topic string) bool {
	g := &s.dmGate
	g.mu.RLock()
	conv, gated := g.topics[topic]
	if !gated {
		g.mu.RUnlock()
		return true
	}
	set, known := g.peers[conv]
	_, in := set[pid]
	stale := time.Since(g.at[conv]) > dmGateStale && !g.busy[conv]
	g.mu.RUnlock()
	if !known || in {
		return true
	}
	if stale {
		go s.refreshDMGate(conv)
	}
	return false
}

// gateDMTopics registers every topic of a direct conversation with the gate
// and reads its roster. Called when the conversation is tracked and when it
// gains a channel; anything else is left alone.
func (s *Service) gateDMTopics(g *domain.Guild) {
	if g == nil || g.Kind != "dm" || len(g.GroupID) == 0 {
		return
	}
	topics := []string{
		domain.ControlTopicID(g.GroupID),
		domain.GuildMetaTopicID(g.GroupID),
		domain.VoicePeekTopicID(g.GroupID),
	}
	for _, c := range g.Channels {
		topics = append(topics,
			domain.TopicID(g.GroupID, c.ID),
			domain.TypingTopicID(g.GroupID, c.ID),
			domain.VoiceTopicID(g.GroupID, c.ID))
	}
	gate := &s.dmGate
	gate.mu.Lock()
	if gate.topics == nil {
		gate.topics = map[string]string{}
		gate.peers = map[string]map[peer.ID]struct{}{}
		gate.at = map[string]time.Time{}
		gate.busy = map[string]bool{}
	}
	for _, t := range topics {
		gate.topics[t] = g.ID
	}
	gate.mu.Unlock()
	s.refreshDMGate(g.ID)
}

// dmGated reports whether a conversation is behind the gate.
func (s *Service) dmGated(guildID string) bool {
	s.dmGate.mu.RLock()
	defer s.dmGate.mu.RUnlock()
	_, ok := s.dmGate.at[guildID]
	return ok
}

// refreshDMGate reads a conversation's devices from its group. A roster that
// cannot be read (the group state is not on this device) leaves the
// conversation open, as it was before the gate, so that whoever can repair
// it is not shut out.
func (s *Service) refreshDMGate(guildID string) {
	gate := &s.dmGate
	gate.mu.Lock()
	if gate.busy[guildID] {
		gate.mu.Unlock()
		return
	}
	gate.busy[guildID] = true
	gate.mu.Unlock()

	var set map[peer.ID]struct{}
	s.forgetMemberSetOnly(guildID)
	if ms := s.guildMemberSet(guildID); ms != nil && len(ms.creds) > 0 {
		set = make(map[peer.ID]struct{}, len(ms.creds)+1)
		set[s.host.PeerID()] = struct{}{}
		for _, cred := range ms.creds {
			if id, ok := devicePeerID(mailboxKeyOf(cred)); ok {
				set[id] = struct{}{}
			}
		}
	}

	gate.mu.Lock()
	if set == nil {
		delete(gate.peers, guildID)
	} else {
		gate.peers[guildID] = set
	}
	gate.at[guildID] = time.Now()
	delete(gate.busy, guildID)
	gate.mu.Unlock()
}
