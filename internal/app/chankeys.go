package app

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/chanseal"
)

// chankeys.go holds the channel keys of restricted channels: which ones this
// node can open, which grants it has seen, and the one rule that carries the
// security of the whole feature, in channelSeal:
//
//	A node seals a message for channel c under key K only if, by its own
//	strict fold and its own MLS roster at that moment, recipients(K) equals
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
// and keys unwrapped. Past them a new grant is refused, not stored.
const (
	maxGrantsPerGuild = 1024
	maxKeysPerGuild   = 1024
)

// grantSkew bounds a grant's Created against this clock (review P3): a grant
// from the future would stay "fresh" forever, and one older than the keep
// window opens nothing anyone still sends.
const grantSkew = 10 * time.Minute

// headWait is how long a grant's unknown governance head holds back sealing
// and serving (review P1). The op normally arrives with or before the grant;
// the bound stops a forged head from blocking a channel for good.
var (
	headWait     = 60 * time.Second
	headWaitSend = 3 * time.Second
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
	// (chan_key_bad, review C5): never chosen to send with again.
	tainted map[string]map[chanseal.ID]bool
	// complained: keys this node has already complained about.
	complained map[chanseal.ID]bool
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
	c.complained = map[chanseal.ID]bool{}
	if s.store == nil {
		return c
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

// dropOldestGrantLocked forgets the oldest grant of a channel whose key is not
// the one this node sends with, and returns its id for the store to delete.
func (c *chanKeyState) dropOldestGrantLocked(channelID string) (chanseal.ID, bool) {
	var oldest chanseal.ID
	var at int64 = -1
	for id, gr := range c.grants[channelID] {
		if id == c.sending[channelID] {
			continue
		}
		if at < 0 || gr.seenAt < at {
			oldest, at = id, gr.seenAt
		}
	}
	if at >= 0 {
		delete(c.grants[channelID], oldest)
		return oldest, true
	}
	return chanseal.ID{}, false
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
	s.mu.RUnlock()
	if !ok {
		return nil, nil, errNoRoster
	}
	ck := guildID + "\x00" + channelID
	s.allowedMu.Lock()
	if c, hit := s.allowedCache[ck]; hit && c.gen == gen && c.ms == ms {
		s.allowedMu.Unlock()
		return c.set, ms.keys, nil
	}
	s.allowedMu.Unlock()
	set := ms.usable(st.AllowedSet(channelID, ms.list))
	s.allowedMu.Lock()
	if s.allowedCache == nil {
		s.allowedCache = map[string]allowedEntry{}
	}
	s.allowedCache[ck] = allowedEntry{gen: gen, ms: ms, set: set}
	s.allowedMu.Unlock()
	return set, ms.keys, nil
}

// allowedEntry is one cached allowed set and what it was computed from.
type allowedEntry struct {
	gen uint64
	ms  *memberSet
	set []string
}

// channelSeal is the chokepoint every lane asks: open, the key to seal with,
// or not allowed. It mints when it must.
func (s *Service) channelSeal(guildID, channelID string) (sealMode, chanseal.Key, error) {
	return s.channelSealAs(guildID, channelID, false)
}

// channelSealAs is channelSeal; ownOnly restricts the choice to keys this node
// minted (a sync responder, review C5: its own wraps are the ones it knows to
// be honest, so the requester can open what it is served).
func (s *Service) channelSealAs(guildID, channelID string, ownOnly bool) (sealMode, chanseal.Key, error) {
	if !s.channelRestricted(guildID, channelID) {
		return sealOpen, chanseal.Key{}, nil
	}
	self := s.id.Fingerprint()
	if !s.canSeeChannel(guildID, channelID, self) {
		return sealDenied, chanseal.Key{}, nil
	}
	// Someone allowed minted against a governance op this node has not folded:
	// its allowed set may be stale. Give the op a moment, then refuse.
	if !s.waitHeads(guildID, headWaitSend) {
		return sealDenied, chanseal.Key{}, errCatchingUp
	}
	allowed, keys, err := s.allowedNow(guildID, channelID)
	if err != nil {
		return sealDenied, chanseal.Key{}, err
	}
	if k, ok := s.pickChannelKey(guildID, channelID, allowed, ownOnly); ok {
		return sealWith, k, nil
	}
	k, err := s.mintChannelKey(guildID, channelID, allowed, keys)
	if err != nil {
		return sealDenied, chanseal.Key{}, err
	}
	return sealWith, k, nil
}

// pickChannelKey applies the sender rule to the grants held: recipients equal
// to allowed, minter in allowed, key held and not due for rotation. Among
// several, the lowest key id, so nodes that hold the same grants agree.
func (s *Service) pickChannelKey(guildID, channelID string, allowed []string, ownOnly bool) (chanseal.Key, bool) {
	now := time.Now().Unix()
	self := s.id.Fingerprint()
	s.chanKeys.mu.Lock()
	defer s.chanKeys.mu.Unlock()
	c := s.chanKeysLocked()
	var best *chanKey
	var bestID chanseal.ID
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
			best, bestID = k, id
		}
	}
	if best == nil {
		return chanseal.Key{}, false
	}
	s.noteSendingLocked(c, channelID, bestID, now)
	return best.key, true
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

// mintChannelKey draws a key, wraps it to exactly allowed, stores it, and
// publishes the grant on the guild-meta topic.
func (s *Service) mintChannelKey(guildID, channelID string, allowed []string, keys map[string][]byte) (chanseal.Key, error) {
	rs := make([]chanseal.Recipient, 0, len(allowed))
	for _, f := range allowed {
		pk := keys[f]
		if len(pk) != ed25519.PublicKeySize {
			return chanseal.Key{}, errNoRoster
		}
		rs = append(rs, chanseal.Recipient{Fingerprint: f, AccountKey: pk})
	}
	k, err := chanseal.NewKey()
	if err != nil {
		return chanseal.Key{}, err
	}
	now := time.Now().Unix()
	g, err := chanseal.MintAt(k, guildID, channelID, rs, s.id.PrivateKey(), now, s.govHead(guildID))
	if err != nil {
		return chanseal.Key{}, err
	}
	raw, err := json.Marshal(g)
	if err != nil {
		return chanseal.Key{}, err
	}
	id := g.ID()
	s.chanKeys.mu.Lock()
	c := s.chanKeysLocked()
	c.put(channelID, &chanKey{key: k, guildID: guildID, seenAt: now})
	c.putGrant(g, raw, now)
	s.noteSendingLocked(c, channelID, id, now)
	s.chanKeys.mu.Unlock()
	if s.store != nil {
		_ = s.store.SaveChannelKey(guildID, channelID, id[:], k[:], now)
		_ = s.store.SaveChannelGrant(guildID, channelID, id[:], raw, now)
	}
	s.mu.RLock()
	var groupID []byte
	if g, ok := s.guilds[guildID]; ok {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if groupID != nil {
		s.publishMeta(groupID, guildMeta{Type: "chan_key", Grant: raw})
	}
	s.retireChannelKeys(now)
	return k, nil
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
	// Only for a channel this node tracks in this guild and holds restricted
	// now (review C6): nobody can make it store grants for ids it has never
	// heard of.
	s.mu.RLock()
	owner, known := s.channelToGuild[g.Channel]
	s.mu.RUnlock()
	if !known || owner != guildID || !s.channelRestricted(guildID, g.Channel) {
		return chanseal.ID{}, false
	}
	if now := time.Now(); g.Created > now.Add(grantSkew).Unix() || g.Created < now.Add(-chanKeyKeep).Unix() {
		return chanseal.ID{}, false
	}
	// Only a minter allowed in the channel by our own fold, and named in its
	// own grant. An excluded member's grant is refused here rather than merely
	// never chosen, so nobody outside the channel can make us store anything.
	minter := fingerprintOfKey(g.Minter)
	if !containsSorted(g.Recipients, minter) || !s.canSeeChannel(guildID, g.Channel, minter) {
		return chanseal.ID{}, false
	}
	id := g.ID()
	now := time.Now().Unix()
	s.chanKeys.mu.Lock()
	c := s.chanKeysLocked()
	_, haveGrant := c.grants[g.Channel][id]
	_, haveKey := c.keys[g.Channel][id]
	var evicted chanseal.ID
	var didEvict, refused bool
	if !haveGrant {
		if total, _ := c.guildTotalsLocked(guildID); total >= maxGrantsPerGuild {
			refused = true
		} else {
			if len(c.grants[g.Channel]) >= maxGrantsPerChannel {
				evicted, didEvict = c.dropOldestGrantLocked(g.Channel)
			}
			c.putGrant(&g, raw, now)
		}
	}
	s.chanKeys.mu.Unlock()
	if refused {
		return chanseal.ID{}, false
	}
	if didEvict && s.store != nil {
		_ = s.store.DeleteChannelGrant(g.Channel, evicted[:])
	}
	if !haveGrant && s.store != nil {
		_ = s.store.SaveChannelGrant(guildID, g.Channel, id[:], raw, now)
	}
	if g.Head != "" {
		s.noteHead(guildID, g.Head)
	}
	if haveKey {
		return id, false
	}
	self := s.id.Fingerprint()
	// Only for a channel this account may see now: an excluded account that
	// happens to hold an older wrap does not resurrect the key.
	if !s.canSeeChannel(guildID, g.Channel, self) {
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
	if _, keys := c.guildTotalsLocked(guildID); keys >= maxKeysPerGuild {
		s.chanKeys.mu.Unlock()
		return id, false
	}
	c.put(g.Channel, &chanKey{key: k, guildID: guildID, seenAt: now})
	s.chanKeys.mu.Unlock()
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

// ---- governance heads (review P1) ----

// govHead is this node's governance head for a guild: the hash of the newest
// op of its log in fold order. "" with no log.
func (s *Service) govHead(guildID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if r := s.govStrict[guildID]; r != nil && len(r.ordered) > 0 {
		return r.ordered[len(r.ordered)-1].hash()
	}
	return ""
}

// noteHead records a grant's head if this node has not folded that op.
func (s *Service) noteHead(guildID, head string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.govHashes[guildID][head] {
		return
	}
	if s.headsPending == nil {
		s.headsPending = map[string]map[string]time.Time{}
	}
	m := s.headsPending[guildID]
	if m == nil {
		m = map[string]time.Time{}
		s.headsPending[guildID] = m
	}
	if _, had := m[head]; !had && len(m) < 64 {
		m[head] = time.Now().Add(headWait)
	}
}

// headsClear reports whether no unfolded head holds the guild back, dropping
// heads that have since been folded or have expired.
func (s *Service) headsClear(guildID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.headsPending[guildID]
	now := time.Now()
	for h, until := range m {
		if s.govHashes[guildID][h] || now.After(until) {
			delete(m, h)
		}
	}
	return len(m) == 0
}

// waitHeads waits up to d for the guild's pending heads to be folded.
func (s *Service) waitHeads(guildID string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		if s.headsClear(guildID) {
			return true
		}
		if time.Now().After(deadline) || s.ctx.Err() != nil {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// ---- complaints (review C5) ----

// complainKey tells the guild this account cannot open its wrap in a grant,
// once per key. The frame is MLS-authenticated: its sender is the complainer.
func (s *Service) complainKey(guildID, channelID string, id chanseal.ID) {
	s.chanKeys.mu.Lock()
	c := s.chanKeysLocked()
	if c.complained[id] {
		s.chanKeys.mu.Unlock()
		return
	}
	c.complained[id] = true
	s.taintLocked(c, channelID, id)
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
// cannot open its wrap. Anyone else's complaint is ignored. A complainer can
// only make senders mint a fresh key, which is what it would get anyway.
func (s *Service) receiveKeyComplaint(guildID, actor, channelID string, keyID []byte) {
	if len(keyID) != chanseal.IDSize || !s.canSeeChannel(guildID, channelID, actor) {
		return
	}
	var id chanseal.ID
	copy(id[:], keyID)
	s.chanKeys.mu.Lock()
	defer s.chanKeys.mu.Unlock()
	c := s.chanKeysLocked()
	gr := c.grants[channelID][id]
	if gr == nil || gr.g.Guild != guildID || !containsSorted(gr.g.Recipients, actor) {
		return
	}
	s.taintLocked(c, channelID, id)
}

func (s *Service) taintLocked(c *chanKeyState, channelID string, id chanseal.ID) {
	if c.tainted[channelID] == nil {
		c.tainted[channelID] = map[chanseal.ID]bool{}
	}
	c.tainted[channelID][id] = true
	if c.sending[channelID] == id {
		delete(c.sending, channelID)
	}
}
