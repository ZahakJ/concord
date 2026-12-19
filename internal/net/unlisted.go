package net

import (
	"context"
	"errors"
	"sync"
	"time"

	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
)

// An unlisted node (docs/UNLISTED.md) stays out of the rendezvous listing but
// keeps everything else the rendezvous gives: relay, hole punching, mailbox.
// This file holds what differs: a DHT that talks to the rendezvous only, and
// the loop that finds contacts by peer ID when the listing cannot.

const (
	// lookupRound is how often the loop looks for missing contacts.
	lookupRound = 30 * time.Second
	// lookupsPerRound caps lookups in one round, so a node with many
	// unreachable contacts costs its rendezvous a trickle, not a burst.
	lookupsPerRound = 8
	// lookupMaxBackoff caps how long one contact that keeps failing is left
	// alone between attempts.
	lookupMaxBackoff = 10 * time.Minute
	// lookupTimeout bounds one lookup and the dial that follows it.
	lookupTimeout = 20 * time.Second
)

// unlistedDHTOptions makes the DHT a client that queries and routes through the
// configured rendezvous nodes only. Without the filters, any stranger who joins
// the rendezvous's DHT as a server is handed out as a "closer peer", and this
// node's own lookups, self-lookup and table refresh would dial it, telling it
// this node's addresses and whom it is looking for. The query filter does not
// apply to a lookup's target (kad-dht query.go), so FindPeer still reaches the
// contact it is looking for.
func unlistedDHTOptions(boot []peer.AddrInfo) []dht.Option {
	allowed := make(map[peer.ID]bool, len(boot))
	for _, b := range boot {
		allowed[b.ID] = true
	}
	return []dht.Option{
		dht.Mode(dht.ModeClient),
		dht.BootstrapPeers(boot...),
		dht.QueryFilter(func(_ any, ai peer.AddrInfo) bool { return allowed[ai.ID] }),
		dht.RoutingTableFilter(func(_ any, p peer.ID) bool { return allowed[p] }),
	}
}

// SetContacts installs an unlisted node's lookup set and the set it may dial
// from the listing (lookup when allowed is nil), for an app that can only
// build them once the host exists, and wakes the loops to use them at once.
// Has no effect on a listed node.
func (n *Host) SetContacts(lookup, allowed func() []peer.ID) {
	n.mu.Lock()
	n.contacts, n.allowed = lookup, allowed
	unlisted := n.unlisted
	n.mu.Unlock()
	if unlisted {
		n.kickNetwork()
	}
}

// Unlisted reports whether this node runs unlisted.
func (n *Host) Unlisted() bool {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.unlisted
}

// mayLookUp reports whether this node may ask the DHT where p is. A listed
// node may ask for anyone. An unlisted node asks only for peers in its lookup
// set, those that proved their own key to it and its own devices (UNLISTED.md
// point 6): any other lookup would tell the rendezvous whom it seeks and
// could be steered by a member at a peer that never proved anything.
func (n *Host) mayLookUp(p peer.ID) bool {
	n.mu.RLock()
	unlisted, lookup := n.unlisted, n.contacts
	n.mu.RUnlock()
	if !unlisted {
		return true
	}
	if lookup == nil {
		return false
	}
	for _, id := range lookup() {
		if id == p {
			return true
		}
	}
	return false
}

func (n *Host) contactFunc() func() []peer.ID {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if !n.unlisted {
		return nil
	}
	return n.contacts
}

func (n *Host) allowFunc() func() []peer.ID {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if n.allowed != nil {
		return n.allowed
	}
	return n.contacts
}

// contactSet is the set an unlisted node may dial from discovery, or nil on a
// listed node, which dials every provider as it always has. An unlisted node
// with no lookup set yet dials nobody.
func (n *Host) contactSet() map[peer.ID]bool {
	n.mu.RLock()
	unlisted := n.unlisted
	n.mu.RUnlock()
	if !unlisted {
		return nil
	}
	f := n.allowFunc()
	if f == nil {
		return map[peer.ID]bool{}
	}
	ids := f()
	set := make(map[peer.ID]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set
}

// lookupEnv is what the lookup loop needs from a host, so a test can drive it
// with a fake network and a fake clock.
type lookupEnv interface {
	wanted() []peer.ID
	isConnected(peer.ID) bool
	// findAndDial resolves the peer and connects. An error means no
	// connection resulted, whatever the reason: a lookup that answers with
	// a departed peer's stale addresses fails here, at the dial.
	findAndDial(ctx context.Context, p peer.ID) error
	now() time.Time
}

type backoff struct {
	next time.Time
	wait time.Duration
}

// lookupState is the per-contact backoff, keyed on failed connects.
type lookupState struct {
	mu    sync.Mutex
	after map[peer.ID]backoff
}

// reset forgets every backoff: called when the network comes back, which says
// the last failures were not about the contacts themselves.
func (st *lookupState) reset() {
	st.mu.Lock()
	st.after = map[peer.ID]backoff{}
	st.mu.Unlock()
}

// lookupRoundOnce runs one round and returns the peers it tried. Contacts are
// taken in the order wanted() gives them (most wanted first), skipping those
// connected or still backing off, at most lookupsPerRound of them.
func lookupRoundOnce(ctx context.Context, env lookupEnv, st *lookupState) []peer.ID {
	ids := env.wanted()
	now := env.now()

	st.mu.Lock()
	if st.after == nil {
		st.after = map[peer.ID]backoff{}
	}
	connected := make(map[peer.ID]bool, len(ids))
	for _, id := range ids {
		if env.isConnected(id) {
			connected[id] = true
		}
	}
	var pick []peer.ID
	seen := make(map[peer.ID]bool, len(ids))
	for _, id := range ids {
		if seen[id] || connected[id] {
			continue
		}
		seen[id] = true
		if b, ok := st.after[id]; ok && now.Before(b.next) {
			continue
		}
		pick = append(pick, id)
		if len(pick) == lookupsPerRound {
			break
		}
	}
	st.mu.Unlock()

	errs := make([]error, len(pick))
	var wg sync.WaitGroup
	for i, id := range pick {
		wg.Add(1)
		go func(i int, id peer.ID) {
			defer wg.Done()
			lc, cancel := context.WithTimeout(ctx, lookupTimeout)
			defer cancel()
			errs[i] = env.findAndDial(lc, id)
		}(i, id)
	}
	wg.Wait()

	st.mu.Lock()
	for i, id := range pick {
		if errs[i] == nil {
			delete(st.after, id)
			continue
		}
		w := st.after[id].wait * 2
		if w < lookupRound {
			w = lookupRound
		}
		if w > lookupMaxBackoff {
			w = lookupMaxBackoff
		}
		st.after[id] = backoff{next: now.Add(w), wait: w}
	}
	st.mu.Unlock()
	return pick
}

// lookupLoop runs rounds for the life of the host, on the paced round interval,
// and starts afresh whenever the network comes back.
func (n *Host) lookupLoop(env lookupEnv, st *lookupState) {
	// A lookup into an empty routing table cannot succeed; wait for the
	// rendezvous first, as the advertise loop does.
	if kd, ok := n.kdht.(*dht.IpfsDHT); ok {
		n.waitRoutingTable(kd, lookupRound)
	}
	for {
		lookupRoundOnce(n.ctx, env, st)
		select {
		case <-n.ctx.Done():
			return
		case <-n.netKick():
			st.reset()
		case <-time.After(n.pace(lookupRound)):
		}
	}
}

// The Host is its own lookupEnv.

func (n *Host) wanted() []peer.ID {
	f := n.contactFunc()
	if f == nil {
		return nil
	}
	return f()
}

func (n *Host) isConnected(p peer.ID) bool {
	return n.h.Network().Connectedness(p) == network.Connected
}

var errNoAddrs = errors.New("net: lookup found no address")

func (n *Host) findAndDial(ctx context.Context, p peer.ID) error {
	// An address we already hold (a remembered peer, an invite) is tried
	// first: a Kademlia walk to re-learn it is pure latency, and it tells the
	// rendezvous nothing.
	if len(n.h.Peerstore().Addrs(p)) > 0 {
		if err := n.h.Connect(ctx, peer.AddrInfo{ID: p}); err == nil {
			return nil
		}
	}
	pi, err := n.FindPeer(ctx, p)
	if err != nil {
		return err
	}
	if len(pi.Addrs) == 0 {
		return errNoAddrs
	}
	return n.h.Connect(ctx, pi)
}

func (n *Host) now() time.Time { return time.Now() }
