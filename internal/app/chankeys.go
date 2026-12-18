package app

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ZahakJ/concord/internal/chanseal"
)

// chankeys.go holds the channel keys of restricted channels: which ones this
// node can open, which grants it has seen, and the one rule that carries the
// security of the whole feature, in channelSeal:
//
//	A node seals a message for channel c under key K only if, by its own
//	governance fold and its own MLS roster at that moment, recipients(K) equals
//	the allowed account set of c and the minter is in that set. If it holds
//	no such key it mints one, publishes the grant, then sends.
//
// Nothing about other nodes is trusted. A grant anyone publishes is only a
// candidate; it becomes a sending key here only if it passes that comparison.

// Key lifetimes. A key older than chanKeyRotate is replaced at the next send
// even if the allowed set has not changed, which bounds what one stolen key
// reads. A superseded key is kept chanKeyKeep for frames still in flight or
// stashed, then deleted: history never needs it (rows are stored decrypted).
var (
	chanKeyRotate = 7 * 24 * time.Hour
	chanKeyKeep   = 30 * 24 * time.Hour
)

// maxGrantBytes bounds a grant on the wire. 4096 recipients is about 300 KB.
const maxGrantBytes = 512 << 10

// maxGrantsPerChannel bounds the grants kept per channel. An allowed member
// minting in a loop costs the channel this many rows, not unbounded storage.
const maxGrantsPerChannel = 64

// Per-guild totals across all its restricted channels (review C6): grants held
// and keys unwrapped. At the cap the oldest one goes, never the key this node
// sends with or one a waiting frame needs (review N3): a flood evicts, it does
// not lock anyone out.
const (
	maxGrantsPerGuild = 1024
	maxKeysPerGuild   = 1024
)

// A minter's new grants are rate-limited, per guild: a burst of grantBurst
// (a membership change re-keys every restricted channel at once), then one
// per grantEvery. Past it a grant is not stored; the minter's next send
// carries the key again, or sync does.
var (
	grantBurst = tune(64)
	grantEvery = 2 * time.Second
)

// tunable is a limit the tests turn down or up while nodes are running.
// Atomic, because a plain variable written by a test as other nodes' receive
// loops read it is a data race, and -race fails the test for it.
type tunable struct{ v atomic.Int64 }

func tune(n int64) *tunable {
	t := &tunable{}
	t.v.Store(n)
	return t
}

func (t *tunable) get() int64 { return t.v.Load() }

// set changes the value and returns the one before.
func (t *tunable) set(n int64) int64 { return t.v.Swap(n) }

// Complaints (chan_key_bad): this node repeats one about a key at most every
// complainEvery, and heeds at most complaintBurst from one account, then one
// per complaintEvery (review N7).
const (
	complainEvery  = time.Minute
	complaintBurst = 16
	complaintEvery = 10 * time.Second
)

// grantSkew bounds a grant's Created against this clock (review P3): a grant
// from the future would stay "fresh" forever, and one older than the keep
// window opens nothing anyone still sends.
const grantSkew = 10 * time.Minute

// headWait is how long a grant's unknown governance head holds back sealing
// and serving its channel (review P1, N4). The op normally arrives with or
// before the grant. One head waits per minter; a minter whose head expired
// unfolded is not waited for again, so a forged head blocks once, briefly.
var (
	headWait = tune(int64(60 * time.Second))
	// headDistrust is how long a minter whose head expired unfolded is not
	// waited for again.
	headDistrust = time.Hour
	headWaitSend = tune(int64(3 * time.Second))
)

type chanKey struct {
	key        chanseal.Key
	guildID    string
	seenAt     int64 // unix seconds this device first held it
	superseded int64
}

type chanGrant struct {
	g      *chanseal.Grant
	raw    []byte
	seenAt int64
}

// chanKeyState is the in-memory cache of the two tables, loaded once.
type chanKeyState struct {
	mu     sync.Mutex
	loaded bool
	keys   map[string]map[chanseal.ID]*chanKey   // channel -> keys we can open
	grants map[string]map[chanseal.ID]*chanGrant // channel -> verified grants
	// sending is the key this node last sealed with, per channel, so the one
	// before it can be marked superseded when it changes.
	sending map[string]chanseal.ID
	// tainted keys are ones an allowed recipient said it cannot unwrap
	// (chan_key_bad, review C5): never chosen to send with again. Stored.
	tainted map[string]map[chanseal.ID]bool
	// complained: when this node last complained about a key.
	complained map[chanseal.ID]time.Time
	// grantRate and complaintRate are token buckets, by guild and account.
	grantRate     map[string]*bucket
	complaintRate map[string]*bucket
}

// bucket is a token bucket: up to burst at once, one more every `every`.
type bucket struct {
	tokens float64
	at     time.Time
}

func takeToken(m map[string]*bucket, key string, burst int, every time.Duration, now time.Time) bool {
	b := m[key]
	if b == nil {
		if len(m) > 4096 {
			for k := range m { // bounded: forget someone else's bucket
				delete(m, k)
				break
			}
		}
		b = &bucket{tokens: float64(burst), at: now}
		m[key] = b
	}
	b.tokens += now.Sub(b.at).Seconds() / every.Seconds()
	if b.tokens > float64(burst) {
		b.tokens = float64(burst)
	}
	b.at = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func (s *Service) chanKeysLocked() *chanKeyState {
	c := &s.chanKeys
	if c.loaded {
		return c
	}
	c.loaded = true
	c.keys = map[string]map[chanseal.ID]*chanKey{}
	c.grants = map[string]map[chanseal.ID]*chanGrant{}
	c.sending = map[string]chanseal.ID{}
	c.tainted = map[string]map[chanseal.ID]bool{}
	c.complained = map[chanseal.ID]time.Time{}
	c.grantRate = map[string]*bucket{}
	c.complaintRate = map[string]*bucket{}
	if s.store == nil {
		return c
	}
	if ts, err := s.store.ChannelTaints(); err == nil {
		for ch, ids := range ts {
			for _, raw := range ids {
				if len(raw) == chanseal.IDSize {
					var id chanseal.ID
					copy(id[:], raw)
					if c.tainted[ch] == nil {
						c.tainted[ch] = map[chanseal.ID]bool{}
					}
					c.tainted[ch][id] = true
				}
			}
		}
	}
	if rows, err := s.store.ChannelKeys(); err == nil {
		for _, r := range rows {
			if len(r.Key) != chanseal.KeySize {
				continue
			}
			var k chanseal.Key
			copy(k[:], r.Key)
			c.put(r.ChannelID, &chanKey{key: k, guildID: r.GuildID, seenAt: r.SeenAt, superseded: r.Superseded})
		}
	}
	if rows, err := s.store.ChannelGrants(); err == nil {
		for _, r := range rows {
			var g chanseal.Grant
			if json.Unmarshal(r.Raw, &g) != nil || g.Verify() != nil {
				continue
			}
			c.putGrant(&g, r.Raw, r.SeenAt)
		}
	}
	return c
}

func (c *chanKeyState) put(channelID string, k *chanKey) {
	if c.keys[channelID] == nil {
		c.keys[channelID] = map[chanseal.ID]*chanKey{}
	}
	c.keys[channelID][chanseal.IDOf(k.key)] = k
}

// evicted is a grant (and its key, if held) dropped to make room.
type evicted struct {
	channel string
	id      chanseal.ID
}

// evictOldestLocked drops the oldest grant, in one channel (channelID set) or
// across a guild, with its key, sparing the key each channel sends with and
// any key a waiting frame names (keep). Reports what it dropped.
func (c *chanKeyState) evictOldestLocked(guildID, channelID string, keep func(ch string, id chanseal.ID) bool) (evicted, bool) {
	var best evicted
	var at int64 = -1
	for ch, m := range c.grants {
		if channelID != "" && ch != channelID {
			continue
		}
		for id, gr := range m {
			if gr.g.Guild != guildID || id == c.sending[ch] || keep(ch, id) {
				continue
			}
			if at < 0 || gr.seenAt < at {
				best, at = evicted{ch, id}, gr.seenAt
			}
		}
	}
	if at < 0 {
		return evicted{}, false
	}
	delete(c.grants[best.channel], best.id)
	delete(c.keys[best.channel], best.id)
	return best, true
}

// maxStrayAudienceGrants bounds the audience grants a guild holds for
// audiences this node's fold does not have: the ones taken on trust while an
// access change is on its way. A change in flight needs one or two.
const maxStrayAudienceGrants = 8

// audienceGrantSlack is how many recipients past twice the roster an audience
// grant may name.
const audienceGrantSlack = 64

// evictStrayAudiencesLocked makes room for one more grant of an audience that
// is not in known: the oldest such grants of the guild go, with their keys,
// sparing the key a scope sends with and any a waiting frame names.
func (c *chanKeyState) evictStrayAudiencesLocked(guildID string, known map[string]bool, keep func(ch string, id chanseal.ID) bool) []evicted {
	type stray struct {
		e  evicted
		at int64
	}
	var all []stray
	n := 0
	for sc, m := range c.grants {
		if !isAudienceID(sc) || known[sc] {
			continue
		}
		for id, gr := range m {
			if gr.g.Guild != guildID {
				continue
			}
			n++
			if id != c.sending[sc] && !keep(sc, id) {
				all = append(all, stray{evicted{sc, id}, gr.seenAt})
			}
		}
	}
	if n < maxStrayAudienceGrants {
		return nil
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at < all[j].at })
	var out []evicted
	for _, x := range all {
		if n < maxStrayAudienceGrants {
			break
		}
		delete(c.grants[x.e.channel], x.e.id)
		delete(c.keys[x.e.channel], x.e.id)
		if len(c.grants[x.e.channel]) == 0 {
			delete(c.grants, x.e.channel)
		}
		out = append(out, x.e)
		n--
	}
	return out
}

// evictOldestKeyLocked drops the oldest key of a guild that has no grant
// left (or the oldest at all), sparing sending and waited-on keys.
func (c *chanKeyState) evictOldestKeyLocked(guildID string, keep func(ch string, id chanseal.ID) bool) (evicted, bool) {
	var best evicted
	var at int64 = -1
	for ch, m := range c.keys {
		for id, k := range m {
			if k.guildID != guildID || id == c.sending[ch] || keep(ch, id) {
				continue
			}
			if at < 0 || k.seenAt < at {
				best, at = evicted{ch, id}, k.seenAt
			}
		}
	}
	if at < 0 {
		return evicted{}, false
	}
	delete(c.keys[best.channel], best.id)
	delete(c.grants[best.channel], best.id)
	return best, true
}

// dropEvicted removes evicted grants and keys from the store.
func (s *Service) dropEvicted(ev []evicted) {
	if s.store == nil {
		return
	}
	for _, e := range ev {
		_ = s.store.DeleteChannelGrant(e.channel, e.id[:])
		_ = s.store.DeleteChannelKey(e.channel, e.id[:])
	}
}

// guildTotalsLocked counts the grants and keys held for a guild's channels.
func (c *chanKeyState) guildTotalsLocked(guildID string) (grants, keys int) {
	for _, m := range c.grants {
		for _, gr := range m {
			if gr.g.Guild == guildID {
				grants++
			}
		}
	}
	for _, m := range c.keys {
		for _, k := range m {
			if k.guildID == guildID {
				keys++
			}
		}
	}
	return grants, keys
}

func (c *chanKeyState) putGrant(g *chanseal.Grant, raw []byte, seenAt int64) {
	if c.grants[g.Channel] == nil {
		c.grants[g.Channel] = map[chanseal.ID]*chanGrant{}
	}
	c.grants[g.Channel][g.ID()] = &chanGrant{g: g, raw: raw, seenAt: seenAt}
}

// sealMode is channelSeal's answer.
type sealMode int

const (
	sealOpen   sealMode = iota // not restricted: today's path, unchanged
	sealWith                   // seal under the returned key
	sealDenied                 // this account may not post here (not allowed to view)
)

var errNoRoster = errors.New("app: guild roster unavailable")

// allowedNow is the channel's allowed account set by this node's strict fold
// and MLS roster, and the roster's account keys.
//
// It is asked on every send to a restricted channel, and in a large guild the
// set costs more than the seal (155 µs at 2,000 members), so it is kept per
// channel for as long as neither input changes: the fold generation (bumped on
// every rebuild) and the roster snapshot (replaced when membership changes).
func (s *Service) allowedNow(guildID, channelID string) (allowed []string, keys map[string][]byte, err error) {
	ms := s.guildMemberSet(guildID)
	if ms == nil {
		return nil, nil, errNoRoster
	}
	s.mu.RLock()
	st, ok := s.accessStateLocked(guildID)
	if ok && st.owner == "" {
		st.owner = s.effectiveOwnerLocked(guildID)
	}
	gen := s.govGen[guildID]
	rec := s.recordParentLocked(guildID, channelID)
	// A member that says it is a bot and that the owner has not decided on yet
	// gets no wrap where bots are kept out (review Q4): the owner's mark may
	// still be on its way, and leaving one account out only narrows the set.
	var declared map[string]bool
	botsOut := false
	if ok {
		for _, c := range append([]string{channelID}, st.parentsOf(channelID, rec)...) {
			if a, has := st.ChanAccess[c]; has && a.View.Bots {
				botsOut = true
			}
		}
		// The bot rule likewise: an account that says it is a bot and that the
		// owner has not decided on is left out of every audience (§3.4).
		botsOut = botsOut || st.GatedIn(channelID, rec)
	}
	if botsOut {
		for _, f := range ms.list {
			if (s.profiles[f].Bot || s.declaredBots[f]) && !st.BotDecided[f] {
				if declared == nil {
					declared = map[string]bool{}
				}
				declared[f] = true
			}
		}
	}
	s.mu.RUnlock()
	if !ok {
		return nil, nil, errNoRoster
	}
	ck := guildID + "\x00" + channelID + "\x00" + rec
	s.allowedMu.Lock()
	if c, hit := s.allowedCache[ck]; hit && c.gen == gen && c.ms == ms && c.declared == len(declared) {
		s.allowedMu.Unlock()
		return c.set, ms.keys, nil
	}
	s.allowedMu.Unlock()
	set := ms.usable(st.AllowedSetIn(channelID, rec, ms.list))
	if len(declared) > 0 {
		kept := set[:0:0]
		for _, f := range set {
			if !declared[f] {
				kept = append(kept, f)
			}
		}
		set = kept
	}
	s.allowedMu.Lock()
	if s.allowedCache == nil {
		s.allowedCache = map[string]allowedEntry{}
	}
	s.allowedCache[ck] = allowedEntry{gen: gen, ms: ms, set: set, declared: len(declared)}
	s.allowedMu.Unlock()
	return set, ms.keys, nil
}

// allowedEntry is one cached allowed set and what it was computed from.
type allowedEntry struct {
	gen      uint64
	ms       *memberSet
	set      []string
	declared int
}

// channelSeal is the chokepoint every lane asks: open, the key to seal with,
// or not allowed. It mints when it must.
func (s *Service) channelSeal(guildID, channelID string) (sealMode, chanseal.Key, error) {
	return s.channelSealAs(guildID, channelID, false)
}

// channelSealAs is channelSeal; ownOnly restricts the choice to keys this node
// minted (a sync responder, review C5: its own wraps are the ones it knows to
// be honest, so the requester can open what it is served). Both scopes go
// through sealKey (audience.go).
func (s *Service) channelSealAs(guildID, channelID string, ownOnly bool) (sealMode, chanseal.Key, error) {
	mode, k, _, _, err := s.sealKey(guildID, channelID, ownOnly)
	return mode, k, err
}

// pickChannelKey chooses a key by the sender rule and records it as the one
// this node sends with.
func (s *Service) pickChannelKey(guildID, channelID string, allowed []string, ownOnly bool) (chanseal.Key, bool) {
	id, _, ok := s.chooseChannelKey(guildID, channelID, allowed, ownOnly)
	if !ok {
		return chanseal.Key{}, false
	}
	_, k, err := s.useChannelKey(channelID, id)
	return k, err == nil
}

// useChannelKey records id as the key this node sends with in the channel.
func (s *Service) useChannelKey(channelID string, id chanseal.ID) (sealMode, chanseal.Key, error) {
	s.chanKeys.mu.Lock()
	defer s.chanKeys.mu.Unlock()
	c := s.chanKeysLocked()
	k := c.keys[channelID][id]
	if k == nil {
		return sealDenied, chanseal.Key{}, errCatchingUp
	}
	s.noteSendingLocked(c, channelID, id, time.Now().Unix())
	return sealWith, k.key, nil
}

// chooseChannelKey applies the sender rule to the grants held: recipients
// equal to allowed, minter in allowed, key held, not tainted and not due for
// rotation. Among several, the lowest key id, so nodes that hold the same
// grants agree. own reports whether this node minted it.
func (s *Service) chooseChannelKey(guildID, channelID string, allowed []string, ownOnly bool) (id chanseal.ID, own, ok bool) {
	now := time.Now().Unix()
	self := s.id.Fingerprint()
	s.chanKeys.mu.Lock()
	defer s.chanKeys.mu.Unlock()
	c := s.chanKeysLocked()
	var best *chanKey
	var bestID chanseal.ID
	bestOwn := false
	for id, gr := range c.grants[channelID] {
		k := c.keys[channelID][id]
		if k == nil || k.guildID != guildID || gr.g.Guild != guildID {
			continue
		}
		if !equalSorted(gr.g.Recipients, allowed) || !containsSorted(allowed, fingerprintOfKey(gr.g.Minter)) {
			continue
		}
		if c.tainted[channelID][id] || (ownOnly && fingerprintOfKey(gr.g.Minter) != self) {
			continue
		}
		if time.Duration(now-k.seenAt)*time.Second > chanKeyRotate {
			continue
		}
		if best == nil || bytes.Compare(id[:], bestID[:]) < 0 {
			best, bestID, bestOwn = k, id, fingerprintOfKey(gr.g.Minter) == self
		}
	}
	return bestID, bestOwn, best != nil
}

// noteSendingLocked records the key now used to send and supersedes the one
// before it. Caller holds s.chanKeys.mu.
func (s *Service) noteSendingLocked(c *chanKeyState, channelID string, id chanseal.ID, now int64) {
	prev, had := c.sending[channelID]
	if had && prev == id {
		return
	}
	c.sending[channelID] = id
	if had {
		if k := c.keys[channelID][prev]; k != nil && k.superseded == 0 {
			k.superseded = now
			if s.store != nil {
				_ = s.store.SupersedeChannelKey(channelID, prev[:], now)
			}
		}
	}
}

// mintChannelKey draws a channel key and publishes its grant (mintKey).
func (s *Service) mintChannelKey(guildID, channelID string, allowed []string, keys map[string][]byte) (chanseal.Key, error) {
	return s.mintKey(chanseal.GrantChannel, guildID, channelID, allowed, keys)
}

// acceptGrant takes a grant from the meta lane (liveMinter is the MLS sender's
// account fingerprint, which must be the minter) or from sync (liveMinter
// empty: the signature alone vouches). It is stored if it verifies; its key is
// unwrapped if it names this account. Returns the key id when a new key was
// learned.
func (s *Service) acceptGrant(guildID string, raw []byte, liveMinter string) (chanseal.ID, bool) {
	if len(raw) == 0 || len(raw) > maxGrantBytes {
		return chanseal.ID{}, false
	}
	var g chanseal.Grant
	if json.Unmarshal(raw, &g) != nil || g.Verify() != nil || g.Guild != guildID {
		return chanseal.ID{}, false
	}
	if liveMinter != "" && fingerprintOfKey(g.Minter) != liveMinter {
		return chanseal.ID{}, false
	}
	if now := time.Now(); g.Created > now.Add(grantSkew).Unix() || g.Created < now.Add(-chanKeyKeep).Unix() {
		return chanseal.ID{}, false
	}
	minter := fingerprintOfKey(g.Minter)
	if !containsSorted(g.Recipients, minter) {
		return chanseal.ID{}, false
	}
	// mayUnwrap: whether this account takes the key out of the grant. A
	// channel's only while it may see the channel now (an excluded account
	// that happens to hold an older wrap does not resurrect the key); an
	// audience's whenever it is named, since which channel a frame under it
	// is for, and whether that is acceptable, is judged as each frame opens
	// (openSealed).
	mayUnwrap := func() bool { return true }
	unknownAud := false
	switch {
	case g.V == chanseal.GrantAudience:
		// An audience grant (BOT-ACCESS.md §3.4): only in a guild whose access
		// ops fold, and only from a minter audienceMinterOK takes.
		if !isAudienceID(g.Channel) || s.accessLegacy(guildID) || !s.guildKnown(guildID) ||
			!s.audienceMinterOK(guildID, g.Channel, minter) {
			return chanseal.ID{}, false
		}
		// A grant is as large as its recipient list, and nothing above ties
		// that list to the guild. No audience is larger than the roster; the
		// slack is for joins this node has not applied yet.
		if ms := s.guildMemberSet(guildID); ms == nil || len(g.Recipients) > 2*len(ms.list)+audienceGrantSlack {
			return chanseal.ID{}, false
		}
		// An audience this node's fold does not have (review A1). The grant
		// is taken so that nothing is lost while the owner's rule is on its
		// way (§3.6), and in a guild with no rule at all that is every
		// audience anyone cares to name. So only a grant that hands this
		// account a key, and few of them: a member cannot fill the tables
		// of a guild whose owner never turned the rule on.
		if s.audienceRep(guildID, g.Channel) == "" {
			if !containsSorted(g.Recipients, s.id.Fingerprint()) {
				return chanseal.ID{}, false
			}
			unknownAud = true
		}
	case g.V == chanseal.GrantChannel && !isAudienceID(g.Channel):
		// Only for a channel this node tracks in this guild and holds
		// restricted now (review C6): nobody can make it store grants for ids
		// it has never heard of.
		s.mu.RLock()
		owner, known := s.channelToGuild[g.Channel]
		s.mu.RUnlock()
		if !known || owner != guildID || !s.channelRestricted(guildID, g.Channel) {
			return chanseal.ID{}, false
		}
		// Only a minter allowed in the channel by our own fold, and named in
		// its own grant. An excluded member's grant is refused here rather
		// than merely never chosen, so nobody outside the channel can make us
		// store anything.
		if !s.canSeeChannel(guildID, g.Channel, minter) {
			return chanseal.ID{}, false
		}
		ch := g.Channel
		mayUnwrap = func() bool { return s.canSeeChannel(guildID, ch, s.id.Fingerprint()) }
	default:
		return chanseal.ID{}, false
	}
	id := g.ID()
	now := time.Now().Unix()
	var knownAuds map[string]bool
	if unknownAud {
		knownAuds = s.audiencesNow(guildID) // before chanKeys.mu: it reads the fold
	}
	s.chanKeys.mu.Lock()
	c := s.chanKeysLocked()
	_, haveGrant := c.grants[g.Channel][id]
	_, haveKey := c.keys[g.Channel][id]
	var ev []evicted
	if !haveGrant {
		if !takeToken(c.grantRate, guildID+"\x00"+minter, int(grantBurst.get()), grantEvery, time.Now()) {
			s.chanKeys.mu.Unlock()
			return chanseal.ID{}, false
		}
		keep := s.sealedWaiting.waitingOn
		if unknownAud {
			ev = append(ev, c.evictStrayAudiencesLocked(guildID, knownAuds, keep)...)
		}
		if len(c.grants[g.Channel]) >= maxGrantsPerChannel {
			if e, ok := c.evictOldestLocked(guildID, g.Channel, keep); ok {
				ev = append(ev, e)
			}
		}
		for total, _ := c.guildTotalsLocked(guildID); total >= maxGrantsPerGuild; total-- {
			e, ok := c.evictOldestLocked(guildID, "", keep)
			if !ok {
				break
			}
			ev = append(ev, e)
		}
		c.putGrant(&g, raw, now)
	}
	s.chanKeys.mu.Unlock()
	s.dropEvicted(ev)
	if !haveGrant && s.store != nil {
		_ = s.store.SaveChannelGrant(guildID, g.Channel, id[:], raw, now)
	}
	if g.Head != "" {
		s.noteHead(guildID, g.Channel, minter, g.Head)
	}
	if haveKey {
		return id, false
	}
	self := s.id.Fingerprint()
	if !containsSorted(g.Recipients, self) || !mayUnwrap() {
		return id, false
	}
	k, err := g.Unwrap(self, s.id.PrivateKey())
	if err != nil {
		// Named, allowed, and the wrap does not open: the minter wrapped
		// garbage for this account. Say so, so honest senders stop using
		// this key (review C5).
		if containsSorted(g.Recipients, self) {
			s.complainKey(guildID, g.Channel, id)
		}
		return id, false
	}
	s.chanKeys.mu.Lock()
	c = s.chanKeysLocked()
	ev = ev[:0]
	for _, keys := c.guildTotalsLocked(guildID); keys >= maxKeysPerGuild; keys-- {
		e, ok := c.evictOldestKeyLocked(guildID, s.sealedWaiting.waitingOn)
		if !ok {
			break
		}
		ev = append(ev, e)
	}
	c.put(g.Channel, &chanKey{key: k, guildID: guildID, seenAt: now})
	s.chanKeys.mu.Unlock()
	s.dropEvicted(ev)
	if s.store != nil {
		_ = s.store.SaveChannelKey(guildID, g.Channel, id[:], k[:], now)
	}
	return id, true
}

// channelKeyByID is the key for a frame, if held.
func (s *Service) channelKeyByID(guildID, channelID string, id chanseal.ID) (chanseal.Key, bool) {
	s.chanKeys.mu.Lock()
	defer s.chanKeys.mu.Unlock()
	k := s.chanKeysLocked().keys[channelID][id]
	if k == nil || k.guildID != guildID {
		return chanseal.Key{}, false
	}
	return k.key, true
}

// channelGrantsFor is every grant held for the channel, raw, newest first: what
// a sync responder hands a member it serves the channel to.
func (s *Service) channelGrantsFor(channelID string) [][]byte {
	s.chanKeys.mu.Lock()
	defer s.chanKeys.mu.Unlock()
	gs := make([]*chanGrant, 0, len(s.chanKeysLocked().grants[channelID]))
	for _, gr := range s.chanKeys.grants[channelID] {
		gs = append(gs, gr)
	}
	sort.Slice(gs, func(i, j int) bool { return gs[i].seenAt > gs[j].seenAt })
	out := make([][]byte, len(gs))
	for i, gr := range gs {
		out[i] = gr.raw
	}
	return out
}

// forgetGuildChannelSecrets drops every channel key and grant of a guild: on
// leaving it, being removed from it, or deleting it (review C7).
func (s *Service) forgetGuildChannelSecrets(guildID string) {
	s.chanKeys.mu.Lock()
	c := s.chanKeysLocked()
	for ch, m := range c.keys {
		for id, k := range m {
			if k.guildID == guildID {
				delete(m, id)
			}
		}
		if len(m) == 0 {
			delete(c.keys, ch)
		}
	}
	for ch, m := range c.grants {
		for id, gr := range m {
			if gr.g.Guild == guildID {
				delete(m, id)
				if c.sending[ch] == id {
					delete(c.sending, ch)
				}
			}
		}
		if len(m) == 0 {
			delete(c.grants, ch)
		}
	}
	s.chanKeys.mu.Unlock()
	s.sealedWaiting.dropCarrier(guildID)
	if s.store != nil {
		_ = s.store.DeleteGuildChannelSecrets(guildID)
	}
}

// forgetChannelSecrets drops every key and grant of a channel: on exclusion
// (an honest client keeps nothing it may no longer read) and on delete.
func (s *Service) forgetChannelSecrets(channelID string) {
	s.chanKeys.mu.Lock()
	c := s.chanKeysLocked()
	delete(c.keys, channelID)
	delete(c.grants, channelID)
	delete(c.sending, channelID)
	s.chanKeys.mu.Unlock()
	if s.store != nil {
		_ = s.store.DeleteChannelSecrets(channelID)
	}
}

// retireChannelKeys deletes keys superseded more than chanKeyKeep ago.
func (s *Service) retireChannelKeys(now int64) {
	cutoff := now - int64(chanKeyKeep/time.Second)
	s.chanKeys.mu.Lock()
	c := s.chanKeysLocked()
	for ch, m := range c.keys {
		for id, k := range m {
			if k.superseded != 0 && k.superseded < cutoff {
				delete(m, id)
				delete(c.grants[ch], id)
			}
		}
	}
	s.chanKeys.mu.Unlock()
	if s.store != nil {
		_, _ = s.store.DeleteChannelKeysSupersededBefore(cutoff)
	}
}

func fingerprintOfKey(pub []byte) string {
	if len(pub) != ed25519.PublicKeySize {
		return ""
	}
	return accountFingerprintOf(pub)
}

func equalSorted(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func containsSorted(s []string, v string) bool {
	i := sort.SearchStrings(s, v)
	return v != "" && i < len(s) && s[i] == v
}

// usable drops the accounts whose key cannot take a wrap (review C4): one such
// member must not stop a channel key being minted for everyone else.
func (ms *memberSet) usable(set []string) []string {
	if len(ms.unusable) == 0 {
		return set
	}
	kept := set[:0:0]
	for _, f := range set {
		if !ms.unusable[f] {
			kept = append(kept, f)
		}
	}
	return kept
}

var errCatchingUp = errors.New("app: catching up with this guild's changes; try again in a moment")

// ---- governance heads (review P1, N4) ----

// accessKinds are the op types that change who may read a channel: what a
// grant's head names, and the only thing worth holding a send back for.
var accessKinds = map[string]bool{
	"channel_access": true, "bot_mark": true, "ban": true, "unban": true,
	"remove_member": true, "readmit": true, "role_assign": true,
	"role_upsert": true, "role_delete": true, "transfer_owner": true, "claim_heir": true,
	"thread_bind": true, "thread_unbind": true, "bot_access": true,
}

// govHead is this node's access head for a guild: the hash of the newest op
// in fold order that changes access. "" with none.
func (s *Service) govHead(guildID string) string {
	s.mu.RLock()
	ops := s.govOps[guildID]
	s.mu.RUnlock()
	ordered := canonicalOps(ops)
	for i := len(ordered) - 1; i >= 0; i-- {
		if accessKinds[ordered[i].Type] {
			return ordered[i].hash()
		}
	}
	return ""
}

// pendingHead is a grant's head this node has not folded.
type pendingHead struct {
	channel, head string
	until         time.Time
}

// noteHead records a grant's head if this node has not folded that op: one
// per minter. A minter whose last head expired unfolded is not waited for
// again (headsDistrust), so renewing fake heads blocks nothing.
func (s *Service) noteHead(guildID, channelID, minter, head string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.govHashes[guildID][head] || time.Now().Before(s.headsDistrust[guildID][minter]) {
		return
	}
	if s.headsPending == nil {
		s.headsPending = map[string]map[string]pendingHead{}
	}
	m := s.headsPending[guildID]
	if m == nil {
		m = map[string]pendingHead{}
		s.headsPending[guildID] = m
	}
	if _, waiting := m[minter]; waiting || len(m) >= 64 {
		return
	}
	m[minter] = pendingHead{channel: channelID, head: head, until: time.Now().Add(time.Duration(headWait.get()))}
}

// headsClear reports whether no unfolded head holds the channel back: one
// named by a grant for the channel or for any parent it has, since a change
// to who reads R is a change to who reads R's threads (review L4). Heads
// since folded are dropped; one that expired marks its minter distrusted for
// headDistrust (review L5: a minter whose op was only slow is waited for
// again later).
func (s *Service) headsClear(guildID, channelID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.headsPending[guildID]
	if len(m) == 0 {
		return true
	}
	now := time.Now()
	clear := true
	chans := []string{channelID}
	if st, ok := s.accessStateLocked(guildID); ok {
		chans = append(chans, st.parentsOf(channelID, s.recordParentLocked(guildID, channelID))...)
	}
	// A grant of the channel's audience names its head under the audience id.
	if k, aud := s.sealScopeLocked(guildID, channelID); k == scopeAudience {
		chans = append(chans, aud)
	}
	for minter, p := range m {
		switch {
		case s.govHashes[guildID][p.head]:
			delete(m, minter)
		case now.After(p.until):
			delete(m, minter)
			if s.headsDistrust == nil {
				s.headsDistrust = map[string]map[string]time.Time{}
			}
			if s.headsDistrust[guildID] == nil {
				s.headsDistrust[guildID] = map[string]time.Time{}
			}
			s.headsDistrust[guildID][minter] = now.Add(headDistrust)
		case containsStr(chans, p.channel):
			clear = false
		}
	}
	return clear
}

// waitHeads waits up to d for the channel's pending heads to be folded.
func (s *Service) waitHeads(guildID, channelID string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		if s.headsClear(guildID, channelID) {
			return true
		}
		if time.Now().After(deadline) || s.ctx.Err() != nil {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// ---- complaints (review C5, N7) ----

// complainKey tells the guild this account cannot open its wrap in a grant.
// Repeated, at most every complainEvery, while frames keep arriving under the
// key (keyForFrame retries the grant). The frame is MLS-authenticated: its
// sender is the complainer.
func (s *Service) complainKey(guildID, channelID string, id chanseal.ID) {
	now := time.Now()
	s.chanKeys.mu.Lock()
	c := s.chanKeysLocked()
	if last, ok := c.complained[id]; ok && now.Sub(last) < complainEvery {
		s.chanKeys.mu.Unlock()
		return
	}
	if len(c.complained) > 4096 {
		c.complained = map[chanseal.ID]time.Time{}
	}
	c.complained[id] = now
	s.taintLocked(c, guildID, channelID, id)
	s.chanKeys.mu.Unlock()
	s.mu.RLock()
	var groupID []byte
	if g, ok := s.guilds[guildID]; ok {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if groupID != nil {
		s.publishMeta(groupID, guildMeta{Type: "chan_key_bad", ChannelID: channelID, KeyID: id[:]})
	}
}

// receiveKeyComplaint taints a key when an allowed recipient of it says it
// cannot open its wrap. Anyone else's complaint is ignored, and one account's
// are rate-limited. A complainer can only make senders mint a fresh key,
// which is what it would get anyway.
func (s *Service) receiveKeyComplaint(guildID, actor, channelID string, keyID []byte) {
	if len(keyID) != chanseal.IDSize {
		return
	}
	// A channel key: the complainer must be allowed in the channel. An
	// audience key: being named in its grant (checked below) is the test.
	if !isAudienceID(channelID) && !s.canSeeChannel(guildID, channelID, actor) {
		return
	}
	var id chanseal.ID
	copy(id[:], keyID)
	s.chanKeys.mu.Lock()
	defer s.chanKeys.mu.Unlock()
	c := s.chanKeysLocked()
	gr := c.grants[channelID][id]
	if gr == nil || gr.g.Guild != guildID || !containsSorted(gr.g.Recipients, actor) || c.tainted[channelID][id] {
		return
	}
	if !takeToken(c.complaintRate, guildID+"\x00"+actor, complaintBurst, complaintEvery, time.Now()) {
		return
	}
	s.taintLocked(c, guildID, channelID, id)
}

// taintLocked marks a key never to send under again, here and in the store.
func (s *Service) taintLocked(c *chanKeyState, guildID, channelID string, id chanseal.ID) {
	if c.tainted[channelID] == nil {
		c.tainted[channelID] = map[chanseal.ID]bool{}
	}
	if !c.tainted[channelID][id] && s.store != nil {
		_ = s.store.TaintChannelKey(guildID, channelID, id[:])
	}
	c.tainted[channelID][id] = true
	if c.sending[channelID] == id {
		delete(c.sending, channelID)
	}
}
