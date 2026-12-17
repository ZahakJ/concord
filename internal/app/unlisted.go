package app

import (
	"encoding/json"
	"log"
	"sort"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// An unlisted node (docs/UNLISTED.md) stays out of the rendezvous listing, so
// the peers it must still reach have to be named. This builds two lists for
// the net layer, which knows nothing of guilds: whom to look up by peer ID,
// and whom it may dial when the listing offers them.

const (
	// unlistedGuildEnough is how many of one guild's peers being connected
	// stops the lookups for the rest: gossip needs a mesh, not a clique, and
	// each lookup tells the rendezvous one more member of the guild.
	unlistedGuildEnough = 4
	// unlistedDevicesPerAccount caps how many peer IDs one account adds to
	// the lookup set: its most recently seen devices.
	unlistedDevicesPerAccount = 4
	// unlistedProvenMax bounds the record of proven peers.
	unlistedProvenMax = 512
	// unlistedCacheTTL is how long a computed set is reused. Building one
	// reads every guild's roster, which is too much for every 15 s round.
	unlistedCacheTTL = 30 * time.Second
	// unlistedProvenKey is the settings key of the proven-peer record.
	unlistedProvenKey = "unlisted/proven/v1"
)

// provenPeer is a peer ID that proved, in a hello over a Noise-authenticated
// connection, that it holds the key its account certificate names
// (credentialBoundToPeer). An account certificate alone proves nothing about
// the device key it names, since the account signs it without the device, so
// only these peer IDs are ever looked up: a member cannot make this node dial
// a stranger by certifying the stranger's key.
type provenPeer struct {
	Fingerprint string `json:"f"`
	Seen        int64  `json:"s"`
}

type unlistedState struct {
	mu      sync.Mutex
	proven  map[string]provenPeer
	loaded  bool
	lookup  []peer.ID
	allow   []peer.ID
	builtAt time.Time
}

func (s *Service) unl() *unlistedState {
	s.unlistedOnce.Do(func() { s.unlisted = &unlistedState{} })
	return s.unlisted
}

func (u *unlistedState) load(s *Service) {
	if u.loaded {
		return
	}
	u.loaded = true
	u.proven = map[string]provenPeer{}
	raw, err := s.store.GetSetting(unlistedProvenKey)
	if err != nil || raw == "" {
		return
	}
	if err := json.Unmarshal([]byte(raw), &u.proven); err != nil {
		u.proven = map[string]provenPeer{}
	}
}

// noteProvenPeer records a peer whose hello credential was bound to its
// authenticated peer ID. Only on an unlisted node: nothing changes for others.
func (s *Service) noteProvenPeer(p peer.ID, fingerprint string) {
	if s.host == nil || !s.host.Unlisted() || fingerprint == "" {
		return
	}
	u := s.unl()
	u.mu.Lock()
	defer u.mu.Unlock()
	u.load(s)
	u.proven[p.String()] = provenPeer{Fingerprint: fingerprint, Seen: time.Now().Unix()}
	if len(u.proven) > unlistedProvenMax {
		var oldest string
		for id, pp := range u.proven {
			if oldest == "" || pp.Seen < u.proven[oldest].Seen {
				oldest = id
			}
		}
		delete(u.proven, oldest)
	}
	if b, err := json.Marshal(u.proven); err == nil {
		if err := s.store.SetSetting(unlistedProvenKey, string(b)); err != nil {
			log.Printf("concord/app: unlisted: could not save proven peers: %v", err)
		}
	}
	u.builtAt = time.Time{} // a new proof changes the sets
}

// Unlisted reports whether this node runs unlisted.
func (s *Service) Unlisted() bool { return s.host != nil && s.host.Unlisted() }

// unlistedLookupSet is whom to look up by peer ID, most wanted first.
func (s *Service) unlistedLookupSet() []peer.ID {
	lookup, _ := s.unlistedSets()
	return lookup
}

// unlistedAllowSet is whom the node may dial when the listing offers them:
// every proven peer and every recorded contact, with no stop rule, because
// dialling a listed contact costs no signal to the rendezvous.
func (s *Service) unlistedAllowSet() []peer.ID {
	_, allow := s.unlistedSets()
	return allow
}

func (s *Service) unlistedSets() (lookup, allow []peer.ID) {
	u := s.unl()
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.builtAt.IsZero() && time.Since(u.builtAt) < unlistedCacheTTL {
		return u.lookup, u.allow
	}
	u.load(s)
	u.lookup, u.allow = s.buildUnlistedSets(u.proven)
	u.builtAt = time.Now()
	return u.lookup, u.allow
}

func (s *Service) buildUnlistedSets(proven map[string]provenPeer) (lookup, allow []peer.ID) {
	self := s.host.PeerID()
	seenL, seenA := map[peer.ID]bool{}, map[peer.ID]bool{}
	addL := func(id peer.ID) {
		if id != "" && id != self && !seenL[id] {
			seenL[id] = true
			lookup = append(lookup, id)
		}
	}
	addA := func(id peer.ID) {
		if id != "" && id != self && !seenA[id] {
			seenA[id] = true
			allow = append(allow, id)
		}
	}
	// Own devices first, in both: their certificates are ours.
	for _, id := range s.otherDevicePeers() {
		addL(id)
		addA(id)
	}

	// Proven peers, grouped by account, newest first, capped per account.
	type entry struct {
		id   peer.ID
		seen int64
	}
	byAccount := map[string][]entry{}
	for idStr, pp := range proven {
		id, err := peer.Decode(idStr)
		if err != nil {
			continue
		}
		byAccount[pp.Fingerprint] = append(byAccount[pp.Fingerprint], entry{id, pp.Seen})
		addA(id)
	}
	accounts := make([]string, 0, len(byAccount))
	for fpr, es := range byAccount {
		sort.Slice(es, func(i, j int) bool { return es[i].seen > es[j].seen })
		if len(es) > unlistedDevicesPerAccount {
			es = es[:unlistedDevicesPerAccount]
		}
		byAccount[fpr] = es
		accounts = append(accounts, fpr)
	}
	// Most recently seen accounts first.
	sort.Slice(accounts, func(i, j int) bool { return byAccount[accounts[i]][0].seen > byAccount[accounts[j]][0].seen })

	if contacts, err := s.store.Contacts(); err == nil {
		for _, c := range contacts {
			if id, err := peer.Decode(c.PeerID); err == nil && c.Fingerprint != "" {
				addA(id)
			}
		}
	}

	connected := map[peer.ID]bool{}
	for _, p := range s.host.Peers() {
		connected[p] = true
	}
	s.mu.RLock()
	var dms, guilds []string
	for gid, g := range s.guilds {
		if g.Kind == "dm" {
			dms = append(dms, gid)
		} else {
			guilds = append(guilds, gid)
		}
	}
	s.mu.RUnlock()

	// Direct messages: one person, nobody else to carry their messages.
	for _, gid := range dms {
		for _, fpr := range accounts {
			if s.guildHasMember(gid, fpr) {
				for _, e := range byAccount[fpr] {
					addL(e.id)
				}
			}
		}
	}
	// Then guilds that are short of a mesh.
	for _, gid := range guilds {
		var members []peer.ID
		live := 0
		for _, fpr := range accounts {
			if !s.guildHasMember(gid, fpr) {
				continue
			}
			for _, e := range byAccount[fpr] {
				if connected[e.id] {
					live++
				}
				members = append(members, e.id)
			}
		}
		if live >= unlistedGuildEnough {
			continue
		}
		for _, id := range members {
			addL(id)
		}
	}
	return lookup, allow
}
