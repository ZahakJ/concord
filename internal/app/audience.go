package app

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/chanseal"
)

// audience.go is the key side of bot access (BOT-ACCESS.md §3.4): one key per
// audience instead of one per channel. A channel that the bot rule seals, and
// that no record of its own restricts, belongs to the audience named by the
// set of marked bots that may read it; its members are the guild's people
// plus those bots. Every channel with the same readers shares the key.
//
// The machinery is §7.7's, keyed by the audience id where a channel key is
// keyed by its channel: the same tables, the same sender rule (a key is used
// only if its recipients equal the readers by this node's own fold and
// roster, and the minter is one of them), the same caps, rotation,
// complaints and heads. What differs is the frame and the grant
// (chanseal.SealAudience, chanseal.MintAudience): the frame names the
// audience and carries the channel inside the ciphertext.

// scopeKind is how a channel's messages travel.
type scopeKind int

const (
	scopeOpen     scopeKind = iota // in the clear inside MLS, as always
	scopeChannel                   // under the channel's own key (§7.7)
	scopeAudience                  // under its audience's key (bot access)
)

// sealScopeLocked says how a channel's messages travel and under which key
// scope: the channel id, or the audience id. Caller holds s.mu (read).
func (s *Service) sealScopeLocked(guildID, channelID string) (scopeKind, string) {
	st, ok := s.accessStateLocked(guildID)
	if !ok {
		return scopeOpen, ""
	}
	if st.owner == "" {
		st.owner = s.effectiveOwnerLocked(guildID)
	}
	rec := s.recordParentLocked(guildID, channelID)
	if st.RestrictedIn(channelID, rec) {
		return scopeChannel, channelID
	}
	if st.GatedIn(channelID, rec) {
		return scopeAudience, audienceID(guildID, st.audienceBots(channelID, rec))
	}
	return scopeOpen, ""
}

func (s *Service) sealScope(guildID, channelID string) (scopeKind, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sealScopeLocked(guildID, channelID)
}

// channelSealed reports whether messages in the channel must travel sealed:
// restricted by its own record, or gated by the bot rule. Every lane that
// carries a channel's content asks this. channelRestricted (the record
// alone) is for features that refuse a channel with a limited readership.
func (s *Service) channelSealed(guildID, channelID string) bool {
	k, _ := s.sealScope(guildID, channelID)
	return k != scopeOpen
}

// channelGateOnly reports whether the channel is sealed by the bot rule alone:
// the case where an unsealed message is still taken, marked (§3.6).
func (s *Service) channelGateOnly(guildID, channelID string) bool {
	k, _ := s.sealScope(guildID, channelID)
	return k == scopeAudience
}

// sealPayload is the chokepoint of every sending lane: payload as it may go
// out for channelID, sealed in the form the channel's scope asks for. sealed
// reports whether it was. ownOnly limits the choice to keys this node minted.
func (s *Service) sealPayload(guildID, channelID string, payload []byte, ownOnly bool) (out []byte, sealed bool, err error) {
	s.waitGovRound(guildID, time.Duration(headWaitSend.get()))
	mode, k, kind, scope, err := s.sealKey(guildID, channelID, ownOnly)
	switch mode {
	case sealOpen:
		return payload, false, nil
	case sealWith:
	default:
		if err == nil {
			err = errCannotSeeHere
		}
		return nil, false, err
	}
	if kind == scopeAudience {
		out, err = chanseal.SealAudience(k, guildID, scope, channelID, payload)
	} else {
		out, err = chanseal.Seal(k, guildID, channelID, payload)
	}
	return out, err == nil, err
}

// sealKey decides the scope and returns the key to seal with, minting one when
// it must. It is channelSeal for both scopes.
func (s *Service) sealKey(guildID, channelID string, ownOnly bool) (sealMode, chanseal.Key, scopeKind, string, error) {
	kind, scope := s.sealScope(guildID, channelID)
	if kind == scopeOpen {
		return sealOpen, chanseal.Key{}, kind, "", nil
	}
	self := s.id.Fingerprint()
	if !s.canSeeChannel(guildID, channelID, self) {
		return sealDenied, chanseal.Key{}, kind, scope, nil
	}
	allowed, keys, err := s.allowedNow(guildID, channelID)
	if err != nil {
		return sealDenied, chanseal.Key{}, kind, scope, err
	}
	// The sender rule picks the lowest acceptable key id, so nodes converge.
	// Under a key this node minted itself it never waits; otherwise an access
	// change this node has not folded, named by a grant, may make its set
	// stale: it gives the op a moment, then falls back to a key of its own,
	// or refuses (review P1, N4).
	if id, own, ok := s.chooseChannelKey(guildID, scope, allowed, ownOnly); ok {
		if own || s.waitHeads(guildID, channelID, time.Duration(headWaitSend.get())) {
			mode, k, err := s.useChannelKey(scope, id)
			return mode, k, kind, scope, err
		}
		if id, _, ok := s.chooseChannelKey(guildID, scope, allowed, true); ok {
			mode, k, err := s.useChannelKey(scope, id)
			return mode, k, kind, scope, err
		}
		return sealDenied, chanseal.Key{}, kind, scope, errCatchingUp
	}
	if !s.waitHeads(guildID, channelID, time.Duration(headWaitSend.get())) {
		return sealDenied, chanseal.Key{}, kind, scope, errCatchingUp
	}
	v := chanseal.GrantChannel
	if kind == scopeAudience {
		v = chanseal.GrantAudience
	}
	k, err := s.mintKey(v, guildID, scope, allowed, keys)
	if err != nil {
		return sealDenied, chanseal.Key{}, kind, scope, err
	}
	return sealWith, k, kind, scope, nil
}

// ephKey is a key a sync responder wrapped to this account alone for one
// answer (sealServer): used to open that answer, never stored, never sent
// under.
type ephKey struct {
	key        chanseal.Key
	recipients []string
}

// openSealed opens a sealed frame of either form that arrived in guildID. It
// returns the channel the frame is for, as the AEAD authenticated it, and the
// plaintext. A frame this account may not read is dropped; one it may read
// whose key has not arrived waits.
//
// For an audience frame the channel is inside the ciphertext, so it is known
// only once opened, and then the frame is dropped unless the channel belongs
// to the frame's audience by this node's own fold, or every account the key
// was wrapped to may read the channel (audienceAccepts).
func (s *Service) openSealed(guildID string, frame []byte, eph map[chanseal.ID]ephKey) (string, []byte, frameVerdict) {
	scope, id, audience, ok := chanseal.PeekScope(frame)
	if !ok || guildID == "" {
		return "", nil, frameDrop
	}
	self := s.id.Fingerprint()
	if !audience {
		if isAudienceID(scope) || !s.channelIn(guildID, scope) || !s.canSeeChannel(guildID, scope, self) {
			return "", nil, frameDrop
		}
		k, ok := s.keyForFrame(guildID, scope, id)
		if !ok {
			return "", nil, frameWait
		}
		opened, pt, err := chanseal.Open(k, guildID, frame)
		if err != nil || opened != scope {
			return "", nil, frameDrop
		}
		return scope, pt, frameOpened
	}
	if !isAudienceID(scope) {
		return "", nil, frameDrop
	}
	var k chanseal.Key
	var recipients []string
	if e, ok := eph[id]; ok {
		k, recipients = e.key, e.recipients
	} else if k, ok = s.keyForFrame(guildID, scope, id); !ok {
		if s.selfInAudience(guildID, scope) {
			return "", nil, frameWait
		}
		return "", nil, frameDrop
	}
	aud, ch, pt, err := chanseal.OpenAudience(k, guildID, frame)
	if err != nil || aud != scope {
		return "", nil, frameDrop
	}
	if !s.channelIn(guildID, ch) || !s.canSeeChannel(guildID, ch, self) ||
		!s.audienceAccepts(guildID, scope, id, ch, recipients) {
		return "", nil, frameDrop
	}
	return ch, pt, frameOpened
}

// channelIn reports whether this node tracks channelID as a channel of guildID.
func (s *Service) channelIn(guildID, channelID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, ok := s.channelToGuild[channelID]
	return ok && g == guildID
}

// audienceAccepts is the receiver's rule for an audience frame for channel
// ch (§3.4): ch belongs to that audience by this node's fold; or, while the
// fold and the sender's disagree (an access change on its way), every account
// the key was wrapped to may read ch, so nobody who could open the frame was
// kept out of the channel. A channel restricted by its own record takes only
// frames under its own key.
func (s *Service) audienceAccepts(guildID, aud string, id chanseal.ID, ch string, recipients []string) bool {
	kind, scope := s.sealScope(guildID, ch)
	if kind == scopeAudience && scope == aud {
		return true
	}
	if kind == scopeChannel {
		return false
	}
	if recipients == nil {
		s.chanKeys.mu.Lock()
		if gr := s.chanKeysLocked().grants[aud][id]; gr != nil {
			recipients = gr.g.Recipients
		}
		s.chanKeys.mu.Unlock()
	}
	if len(recipients) == 0 {
		return false
	}
	for _, r := range recipients {
		if !s.canSeeChannel(guildID, ch, r) {
			return false
		}
	}
	return true
}

// selfInAudience reports whether this account reads some channel of guildID
// that belongs to audience aud: whether a frame under a key it lacks is worth
// waiting for. Cached per fold and channel count.
func (s *Service) selfInAudience(guildID, aud string) bool {
	s.mu.RLock()
	gen := s.govGen[guildID]
	g := s.guilds[guildID]
	var ids []string
	if g != nil {
		ids = make([]string, 0, len(g.Channels))
		for _, c := range g.Channels {
			ids = append(ids, c.ID)
		}
	}
	s.mu.RUnlock()
	s.audMu.Lock()
	if c, ok := s.audSelf[guildID]; ok && c.gen == gen && c.n == len(ids) {
		in := c.in[aud]
		s.audMu.Unlock()
		return in
	}
	s.audMu.Unlock()
	in := map[string]bool{}
	self := s.id.Fingerprint()
	for _, ch := range ids {
		if k, sc := s.sealScope(guildID, ch); k == scopeAudience && !in[sc] && s.canSeeChannel(guildID, ch, self) {
			in[sc] = true
		}
	}
	s.audMu.Lock()
	if s.audSelf == nil {
		s.audSelf = map[string]audSelfEntry{}
	}
	s.audSelf[guildID] = audSelfEntry{gen: gen, n: len(ids), in: in}
	s.audMu.Unlock()
	return in[aud]
}

type audSelfEntry struct {
	gen uint64
	n   int
	in  map[string]bool
}

// audienceRep is a channel of guildID that belongs to audience aud by this
// node's fold, "" if none does.
func (s *Service) audienceRep(guildID, aud string) string {
	s.mu.RLock()
	g := s.guilds[guildID]
	var ids []string
	if g != nil {
		for _, c := range g.Channels {
			ids = append(ids, c.ID)
		}
	}
	s.mu.RUnlock()
	for _, ch := range ids {
		if k, sc := s.sealScope(guildID, ch); k == scopeAudience && sc == aud {
			return ch
		}
	}
	return ""
}

// audiencesNow is every audience some channel of guildID belongs to by this
// node's fold.
func (s *Service) audiencesNow(guildID string) map[string]bool {
	s.mu.RLock()
	g := s.guilds[guildID]
	var ids []string
	if g != nil {
		for _, c := range g.Channels {
			ids = append(ids, c.ID)
		}
	}
	s.mu.RUnlock()
	out := map[string]bool{}
	for _, ch := range ids {
		if k, sc := s.sealScope(guildID, ch); k == scopeAudience {
			out[sc] = true
		}
	}
	return out
}

// audienceMinterOK is acceptGrant's test of an audience grant's minter. With
// the audience known here, the minter must be one of its readers. With it
// not known (this node has not folded the first mark yet, or the change that
// made the audience), the grant is still taken (§3.6: a grant decides what
// its holder can open, not what anyone sends under), but only from an
// account that neither is a marked bot nor says it is one.
func (s *Service) audienceMinterOK(guildID, aud, minter string) bool {
	if rep := s.audienceRep(guildID, aud); rep != "" {
		return s.canSeeChannel(guildID, rep, minter)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.accessStateLocked(guildID)
	if ok && st.IsBot(minter) {
		return false
	}
	return !s.profiles[minter].Bot && !s.declaredBots[minter]
}

// mintKey draws a key, wraps it to exactly allowed, stores it, and publishes
// the grant: a channel's (v1) or an audience's (v2) under scope.
func (s *Service) mintKey(v int, guildID, scope string, allowed []string, keys map[string][]byte) (chanseal.Key, error) {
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
	var g *chanseal.Grant
	if v == chanseal.GrantAudience {
		g, err = chanseal.MintAudience(k, guildID, scope, rs, s.id.PrivateKey(), now, s.govHead(guildID))
	} else {
		g, err = chanseal.MintAt(k, guildID, scope, rs, s.id.PrivateKey(), now, s.govHead(guildID))
	}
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
	c.put(scope, &chanKey{key: k, guildID: guildID, seenAt: now})
	c.putGrant(g, raw, now)
	s.noteSendingLocked(c, scope, id, now)
	s.chanKeys.mu.Unlock()
	if s.store != nil {
		_ = s.store.SaveChannelKey(guildID, scope, id[:], k[:], now)
		_ = s.store.SaveChannelGrant(guildID, scope, id[:], raw, now)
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

// ---- serving: history and panel sync (§3.4 "History") ----

// sealServer seals what one sync answer carries for one requester. A
// restricted channel goes under a current channel key this node minted, with
// its grant, as before. A gated channel goes under one key minted for this
// answer and wrapped to the requester alone: it costs one wrap, not one per
// member, and the key is never stored or sent under again by either side.
type sealServer struct {
	s                  *Service
	guildID, requester string
	eph                *chanseal.Key
	ephGrant           json.RawMessage
	failed             bool
}

func (s *Service) newSealServer(guildID, requester string) *sealServer {
	return &sealServer{s: s, guildID: guildID, requester: requester}
}

var errServeKey = errors.New("app: cannot wrap a key to the requester")

// seal seals raw for channel ch. grants are the grants to add to the answer
// for it (nil when they are already in it).
func (z *sealServer) seal(ch string, raw []byte) (frame []byte, grants []json.RawMessage, err error) {
	s := z.s
	kind, scope := s.sealScope(z.guildID, ch)
	switch kind {
	case scopeOpen:
		return nil, nil, errors.New("app: not sealed")
	case scopeChannel:
		mode, k, err := s.channelSealAs(z.guildID, ch, true)
		if err != nil || mode != sealWith {
			if err == nil {
				err = errCannotSeeHere
			}
			return nil, nil, err
		}
		frame, err := chanseal.Seal(k, z.guildID, ch, raw)
		if err != nil {
			return nil, nil, err
		}
		id := chanseal.IDOf(k)
		s.chanKeys.mu.Lock()
		if gr := s.chanKeysLocked().grants[ch][id]; gr != nil {
			grants = []json.RawMessage{gr.raw}
		}
		s.chanKeys.mu.Unlock()
		return frame, grants, nil
	}
	if !s.canSeeChannel(z.guildID, ch, s.id.Fingerprint()) || !s.canSeeChannel(z.guildID, ch, z.requester) {
		return nil, nil, errCannotSeeHere
	}
	if z.eph == nil {
		if z.failed {
			return nil, nil, errServeKey
		}
		ms := s.guildMemberSet(z.guildID)
		if ms == nil || ms.unusable[z.requester] || len(ms.keys[z.requester]) != ed25519.PublicKeySize {
			z.failed = true
			return nil, nil, errServeKey
		}
		k, err := chanseal.NewKey()
		if err != nil {
			return nil, nil, err
		}
		g, err := chanseal.MintAudience(k, z.guildID, scope,
			[]chanseal.Recipient{{Fingerprint: z.requester, AccountKey: ms.keys[z.requester]}},
			s.id.PrivateKey(), time.Now().Unix(), "")
		if err != nil {
			z.failed = true
			return nil, nil, err
		}
		gr, err := json.Marshal(g)
		if err != nil {
			return nil, nil, err
		}
		z.eph, z.ephGrant = &k, gr
		grants = []json.RawMessage{gr}
	}
	frame, err = chanseal.SealAudience(*z.eph, z.guildID, scope, ch, raw)
	return frame, grants, err
}

// openServed takes the one-answer keys out of a sync answer's grants: audience
// grants minted by the account that served the answer and wrapped to this
// account. Anything else in the list is an ordinary grant (acceptGrant).
func (s *Service) openServed(guildID string, raws []json.RawMessage, servedBy string) (eph map[chanseal.ID]ephKey, rest []json.RawMessage) {
	self := s.id.Fingerprint()
	for _, raw := range raws {
		var g chanseal.Grant
		if len(raw) > maxGrantBytes || json.Unmarshal(raw, &g) != nil || g.Verify() != nil ||
			g.V != chanseal.GrantAudience || g.Guild != guildID || !isAudienceID(g.Channel) {
			rest = append(rest, raw)
			continue
		}
		if fingerprintOfKey(g.Minter) != servedBy || len(g.Recipients) != 1 || g.Recipients[0] != self {
			rest = append(rest, raw) // a live audience grant relayed: stored the usual way
			continue
		}
		if now := time.Now(); g.Created > now.Add(grantSkew).Unix() || g.Created < now.Add(-chanKeyKeep).Unix() {
			continue
		}
		k, err := g.Unwrap(self, s.id.PrivateKey())
		if err != nil {
			continue
		}
		if eph == nil {
			eph = map[chanseal.ID]ephKey{}
		}
		eph[g.ID()] = ephKey{key: k, recipients: g.Recipients}
	}
	return eph, rest
}

// dropStaleAudienceKeys is an honest bot's half of losing a channel (§6.1):
// it keeps no key of an audience it no longer reads any channel of. A person
// keeps them; an audience a person was in stays one they may read.
func (s *Service) dropStaleAudienceKeys(guildID string) {
	self := s.id.Fingerprint()
	if !s.IsMarkedBot(guildID, self) {
		return
	}
	s.mu.RLock()
	var ids []string
	if g := s.guilds[guildID]; g != nil {
		for _, c := range g.Channels {
			ids = append(ids, c.ID)
		}
	}
	s.mu.RUnlock()
	keep := map[string]bool{}
	for _, ch := range ids {
		if k, sc := s.sealScope(guildID, ch); k == scopeAudience && s.canSeeChannel(guildID, ch, self) {
			keep[sc] = true
		}
	}
	var drop []string
	s.chanKeys.mu.Lock()
	c := s.chanKeysLocked()
	for sc, m := range c.keys {
		if !isAudienceID(sc) || keep[sc] {
			continue
		}
		for _, k := range m {
			if k.guildID == guildID {
				drop = append(drop, sc)
				break
			}
		}
	}
	s.chanKeys.mu.Unlock()
	for _, sc := range drop {
		s.forgetChannelSecrets(sc)
	}
}

// guildKnown reports whether guildID is a guild (not a DM or group) this node
// tracks.
func (s *Service) guildKnown(guildID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, ok := s.guilds[guildID]
	return ok && g.Kind == ""
}

// botReadsOnly names a marked bot that may read channel y and not channel x,
// "" if there is none: what refuses publishing x into y.
func (s *Service) botReadsOnly(guildID, y, x string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.accessStateLocked(guildID)
	if !ok {
		return ""
	}
	if st.owner == "" {
		st.owner = s.effectiveOwnerLocked(guildID)
	}
	ry, rx := s.recordParentLocked(guildID, y), s.recordParentLocked(guildID, x)
	for _, b := range st.markedBots() {
		if st.CanSeeIn(y, ry, b) && !st.CanSeeIn(x, rx, b) {
			return b
		}
	}
	return ""
}

// ---- the governance round after an add (BOT-ACCESS.md §3.6) ----
//
// A device that sees an account join runs a governance round before its next
// send to a guild channel, and waits for it at most headWaitSend (three
// seconds): the owner signs a bot's mark before the commit that admits it,
// and a device that has not folded that mark yet would send the new bot its
// first messages in the clear.

type govRoundState struct {
	mu      sync.Mutex
	rosters map[string]map[string]bool // guild -> accounts last seen in it
	pending map[string]chan struct{}   // guild -> closed when the round ends
}

// noteRosterForGovRound compares a freshly read roster with the last one and
// starts a round when it holds an account the last did not.
func (s *Service) noteRosterForGovRound(guildID string, ms *memberSet) {
	if s.id == nil || !s.guildKnown(guildID) || s.accessLegacy(guildID) {
		return
	}
	r := &s.govRound
	r.mu.Lock()
	if r.rosters == nil {
		r.rosters = map[string]map[string]bool{}
		r.pending = map[string]chan struct{}{}
	}
	prev, had := r.rosters[guildID]
	cur := make(map[string]bool, len(ms.list))
	var added []string
	for _, f := range ms.list {
		cur[f] = true
		if had && !prev[f] {
			added = append(added, f)
		}
	}
	r.rosters[guildID] = cur
	if len(added) == 0 || r.pending[guildID] != nil {
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	// Only where it can matter: the guild has a bot rule this device knows
	// of, or the account that came in is a bot by mark or by its own word.
	// Elsewhere (every guild that has not opted in) nothing changes.
	if !s.botRuleOn(guildID) && !s.anyBot(guildID, added) {
		return
	}
	r.mu.Lock()
	if r.pending[guildID] != nil {
		r.mu.Unlock()
		return
	}
	done := make(chan struct{})
	r.pending[guildID] = done
	r.mu.Unlock()
	go func() {
		defer func() {
			r.mu.Lock()
			delete(r.pending, guildID)
			r.mu.Unlock()
			close(done)
		}()
		s.runGovRound(guildID)
	}()
}

// runGovRound syncs the guild from one connected member, the owner's device
// first: a sync carries the governance log.
func (s *Service) runGovRound(guildID string) {
	if s.host == nil {
		return
	}
	owner := s.effectiveOwner(guildID)
	var pick peer.ID
	for _, p := range s.host.Peers() {
		f := s.presence(p).Fingerprint
		if f == "" || f == s.id.Fingerprint() || !s.guildHasMember(guildID, f) {
			continue
		}
		if pick == "" || f == owner {
			pick = p
		}
		if f == owner {
			break
		}
	}
	if pick != "" {
		_ = s.syncGuildFromPeerOnce(guildID, pick)
	}
}

// waitGovRound waits, at most d, for a round the guild has running.
func (s *Service) waitGovRound(guildID string, d time.Duration) {
	s.govRound.mu.Lock()
	done := s.govRound.pending[guildID]
	s.govRound.mu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(d):
	case <-s.ctx.Done():
	}
}

// anyBot reports whether any of fprs is marked a bot in the guild, or says
// it is one.
func (s *Service) anyBot(guildID string, fprs []string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.accessStateLocked(guildID)
	for _, f := range fprs {
		if (ok && st.IsBot(f)) || s.profiles[f].Bot || s.declaredBots[f] {
			return true
		}
	}
	return false
}
