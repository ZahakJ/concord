package app

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/chanseal"
	"github.com/ZahakJ/concord/internal/domain"
)

// chanlane.go is the message path of a restricted channel: sealing on send,
// opening on receive, and the small stash for sealed frames that arrived
// before their key did.
//
// The stash cannot be the ciphertext stash every other undecryptable message
// goes to (guild.go). That one retries the MLS decrypt, and MLS spends a
// message's secret the first time it opens it: by the time we know the inner
// frame is sealed under a key we lack, the MLS frame cannot be opened again.
// So what waits here is the inner frame, with the sender MLS authenticated.

var errCannotPostHere = errors.New("app: you can read but not post here")
var errCannotSeeHere = errors.New("app: you don't have access to this channel")

// sealForSend is sendCore's half of the chokepoint: the payload to hand MLS,
// sealed if the channel is restricted.
func (s *Service) sealForSend(guildID, channelID string, payload []byte, posted bool) ([]byte, error) {
	if posted && !s.canSendChannel(guildID, channelID, s.id.Fingerprint()) {
		if !s.canSeeChannel(guildID, channelID, s.id.Fingerprint()) {
			return nil, errCannotSeeHere
		}
		return nil, errCannotPostHere
	}
	out, _, err := s.sealPayload(guildID, channelID, payload, false)
	return out, err
}

// frameVerdict is what openChannelFrame decided.
type frameVerdict int

const (
	frameOpened frameVerdict = iota
	frameDrop                // not for us, or not acceptable: finished
	frameWait                // ours to read, key not here yet: stash
)

// keyForFrame is the key a frame names, unwrapping it from a held grant if the
// key itself is not stored yet (the grant may have arrived while governance
// here had not yet let us in).
func (s *Service) keyForFrame(guildID, channelID string, id chanseal.ID) (chanseal.Key, bool) {
	if k, ok := s.channelKeyByID(guildID, channelID, id); ok {
		return k, true
	}
	s.chanKeys.mu.Lock()
	gr := s.chanKeysLocked().grants[channelID][id]
	s.chanKeys.mu.Unlock()
	if gr == nil {
		return chanseal.Key{}, false
	}
	s.acceptGrant(guildID, gr.raw, "")
	return s.channelKeyByID(guildID, channelID, id)
}

// openChannelFrame opens an inner frame the guild's MLS group carried. A frame
// for a channel this account may not see is dropped quietly: not stashed, and
// never a reason to show "Catching up…", which is reserved for MLS trouble.
func (s *Service) openChannelFrame(carrier string, frame []byte) (domain.Message, frameVerdict) {
	ch, pt, v := s.openSealed(carrier, frame, nil)
	if v != frameOpened {
		return domain.Message{}, v
	}
	var m domain.Message
	if json.Unmarshal(pt, &m) != nil || m.ChannelID != ch {
		// The AEAD binds the frame to its channel; the message inside must
		// name the same one, or a sealed frame could carry a row elsewhere.
		return domain.Message{}, frameDrop
	}
	return m, frameOpened
}

// sealedWait is one inner frame waiting for its key.
type sealedWait struct {
	carrier           string
	frame             []byte
	senderID, sendKey []byte
	flagged           bool
	at                time.Time
}

// sealedStash bounds what waits: a member flooding frames under a key id that
// will never come costs this many entries for this long, then nothing.
const (
	sealedStashCap      = 256
	sealedStashPerGuild = 64
	sealedStashTTL      = 30 * time.Minute
)

type sealedStash struct {
	mu sync.Mutex
	q  []sealedWait
	// asked: when a guild's waiting frames last started a catch-up to fetch
	// their keys (askForWaitedKeys).
	asked map[string]time.Time
}

// keyAsk names one key a sync requester lacks the grant of: the channel or
// audience it is for, and the key id in hex.
type keyAsk struct {
	Scope string `json:"s"`
	ID    string `json:"k"`
}

// maxKeyAsks bounds the keys one request asks for and one answer serves.
const maxKeyAsks = 8

// waitedKeyAskEvery is how often a guild's waiting frames may start a
// catch-up of their own.
const waitedKeyAskEvery = 10 * time.Second

// keysWaited lists the keys the guild's waiting frames name, newest first.
func (st *sealedStash) keysWaited(carrier string) []keyAsk {
	st.mu.Lock()
	defer st.mu.Unlock()
	var out []keyAsk
	seen := map[keyAsk]bool{}
	for i := len(st.q) - 1; i >= 0 && len(out) < maxKeyAsks; i-- {
		w := st.q[i]
		if w.carrier != carrier {
			continue
		}
		sc, id, _, ok := chanseal.PeekScope(w.frame)
		if !ok {
			continue
		}
		a := keyAsk{Scope: sc, ID: hex.EncodeToString(id[:])}
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	return out
}

// mayAsk reports whether the guild's waiting frames may start a catch-up now,
// and notes that they did.
func (st *sealedStash) mayAsk(carrier string, now time.Time) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if at, ok := st.asked[carrier]; ok && now.Sub(at) < waitedKeyAskEvery {
		return false
	}
	if st.asked == nil || len(st.asked) > 1024 {
		st.asked = map[string]time.Time{}
	}
	st.asked[carrier] = now
	return true
}

// askForWaitedKeys starts a catch-up for a guild that has a sealed frame
// waiting for its key (review A2). A grant is published once, when its key is
// minted; a device that was offline then holds no grant, and every frame under
// that key waited here until a catch-up brought the same rows as history, up
// to a minute later, for as long as the key stayed in use. The request names
// the keys (NeedKeys) and a member that holds a grant sends it.
func (s *Service) askForWaitedKeys(guildID string) {
	if s.host == nil || !s.sealedWaiting.mayAsk(guildID, time.Now()) {
		return
	}
	go s.syncGuildFromAnyPeer(guildID)
}

// serveAskedGrants adds to a sync answer the grants the requester asked for
// by key: only ones this node holds, of this guild, that name the requester
// among their recipients, and only while the answer stays inside its cap. A
// grant is its minter's signed, public statement and its wraps open for their
// recipients alone, so relaying one tells the requester nothing it was not
// sent already.
func (s *Service) serveAskedGrants(guildID, requester string, asks []keyAsk, p *syncPayload) {
	if len(asks) == 0 || requester == "" {
		return
	}
	if len(asks) > maxKeyAsks {
		asks = asks[:maxKeyAsks]
	}
	var used int
	for _, a := range asks {
		raw, err := hex.DecodeString(a.ID)
		if err != nil || len(raw) != chanseal.IDSize || len(a.Scope) > maxAccessIDLen {
			continue
		}
		var id chanseal.ID
		copy(id[:], raw)
		s.chanKeys.mu.Lock()
		gr := s.chanKeysLocked().grants[a.Scope][id]
		s.chanKeys.mu.Unlock()
		if gr == nil || gr.g.Guild != guildID || !containsSorted(gr.g.Recipients, requester) {
			continue
		}
		// A channel's grant only to an account that may read the channel now.
		if gr.g.V != chanseal.GrantAudience && !s.canSeeChannel(guildID, a.Scope, requester) {
			continue
		}
		already := false
		for _, have := range p.Grants[a.Scope] {
			if bytes.Equal(have, gr.raw) {
				already = true
				break
			}
		}
		if already {
			continue
		}
		if used == 0 {
			b, _ := json.Marshal(p)
			used = len(b)
		}
		// base64 inside JSON, and the key and punctuation around it.
		cost := len(gr.raw) + len(a.Scope) + 16
		if used+cost > syncSealedCap {
			continue
		}
		used += cost
		if p.Grants == nil {
			p.Grants = map[string][]json.RawMessage{}
		}
		p.Grants[a.Scope] = append(p.Grants[a.Scope], gr.raw)
	}
}

func (st *sealedStash) add(w sealedWait) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.pruneLocked(w.at)
	// One guild may not fill the stash for every other (review P5): past its
	// quota its own oldest frame goes.
	mine, first := 0, -1
	for i, x := range st.q {
		if x.carrier == w.carrier {
			if first < 0 {
				first = i
			}
			mine++
		}
	}
	if mine >= sealedStashPerGuild && first >= 0 {
		st.q = append(st.q[:first], st.q[first+1:]...)
	} else if len(st.q) >= sealedStashCap {
		st.q = st.q[1:]
	}
	st.q = append(st.q, w)
}

func (st *sealedStash) pruneLocked(now time.Time) {
	i := 0
	for i < len(st.q) && now.Sub(st.q[i].at) > sealedStashTTL {
		i++
	}
	st.q = st.q[i:]
}

func (st *sealedStash) takeFor(carrier string) []sealedWait {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.pruneLocked(time.Now())
	var out, keep []sealedWait
	for _, w := range st.q {
		if w.carrier == carrier {
			out = append(out, w)
		} else {
			keep = append(keep, w)
		}
	}
	st.q = keep
	return out
}

// waitingOn reports whether a waiting frame names this key.
func (st *sealedStash) waitingOn(channelID string, id chanseal.ID) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, w := range st.q {
		if sc, k, _, ok := chanseal.PeekScope(w.frame); ok && sc == channelID && k == id {
			return true
		}
	}
	return false
}

// dropChannel forgets every waiting frame sealed for a channel.
func (st *sealedStash) dropChannel(channelID string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	keep := st.q[:0]
	for _, w := range st.q {
		if sc, _, _, ok := chanseal.PeekScope(w.frame); ok && sc == channelID {
			continue
		}
		keep = append(keep, w)
	}
	st.q = keep
}

// dropCarrier forgets every waiting frame of a guild.
func (st *sealedStash) dropCarrier(carrier string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	keep := st.q[:0]
	for _, w := range st.q {
		if w.carrier != carrier {
			keep = append(keep, w)
		}
	}
	st.q = keep
}

func (st *sealedStash) len() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	return len(st.q)
}

// deliverInner delivers the plaintext of one MLS frame from the channel lane:
// a sealed frame is opened (or stashed), anything else is a plain message.
func (s *Service) deliverInner(carrier string, plaintext, senderID, senderKey []byte, flagged bool) {
	if chanseal.IsSealed(plaintext) {
		m, v := s.openChannelFrame(carrier, plaintext)
		switch v {
		case frameOpened:
			s.deliverMessageAs(carrier, m, senderID, senderKey, flagged, true)
		case frameWait:
			s.sealedWaiting.add(sealedWait{carrier: carrier, frame: append([]byte(nil), plaintext...),
				senderID: senderID, sendKey: senderKey, flagged: flagged, at: time.Now()})
			s.askForWaitedKeys(carrier)
		}
		return
	}
	var m domain.Message
	if err := json.Unmarshal(plaintext, &m); err != nil {
		return
	}
	s.deliverMessageAs(carrier, m, senderID, senderKey, flagged, false)
}

// onChannelKeyLearned retries the frames that were waiting for a key. One still
// waiting goes back with its first arrival time, so the TTL still runs out.
func (s *Service) onChannelKeyLearned(guildID string) {
	for _, w := range s.sealedWaiting.takeFor(guildID) {
		m, v := s.openChannelFrame(w.carrier, w.frame)
		switch v {
		case frameOpened:
			s.deliverMessageAs(w.carrier, m, w.senderID, w.sendKey, w.flagged, true)
		case frameWait:
			s.sealedWaiting.add(w)
		}
	}
}

// syncSealedCap is the most a payload may grow to once restricted channels are
// sealed and their grants added: the response base64s the MLS ciphertext, and
// the transport stops at 1 MiB.
const syncSealedCap = 760 * 1024

// sealSyncPayload is the responder's half for sealed channels. Their rows
// (gathered only for a requester this node's strict fold allows) leave the
// plain Messages map and travel sealed (sealServer: a restricted channel under
// a current channel key with its grant, a gated one under a key wrapped to the
// requester alone): a responder bug that put the wrong rows in Messages still
// could not reach someone who holds no wrap. It reports whether it had to hold
// a channel back for the next round.
func (s *Service) sealSyncPayload(guildID string, p *syncPayload, z *sealServer) (heldBack bool) {
	for ch, rows := range p.Messages {
		if !s.channelSealed(guildID, ch) {
			continue
		}
		delete(p.Messages, ch)
		raw, _ := json.Marshal(rows)
		frame, grants, err := z.seal(ch, raw)
		if err != nil {
			delete(p.Through, ch)
			continue
		}
		if p.Sealed == nil {
			p.Sealed = map[string][]byte{}
		}
		if p.Grants == nil {
			p.Grants = map[string][]json.RawMessage{}
		}
		p.Sealed[ch] = frame
		if len(grants) > 0 {
			p.Grants[ch] = grants
		}
		if b, _ := json.Marshal(p); len(b) > syncSealedCap {
			delete(p.Sealed, ch)
			if len(grants) > 0 {
				delete(p.Grants, ch)
				if z.eph != nil && len(p.Sealed) == 0 && len(p.SealedCells) == 0 {
					z.eph = nil // nothing went out under it
				}
			}
			delete(p.Through, ch)
			heldBack = true
		}
	}
	return heldBack
}

// openSyncSealed is the requester's half: grants first (the one-answer keys
// apart, never stored), then each sealed channel opened back into Messages,
// so the row loop that follows treats them exactly like any other rows.
// Sealed rows, sealed or not, are taken only from a responder our own fold
// allows in the channel, and only if we are allowed ourselves; an older build
// serving pre-restriction history in the clear is accepted on the same terms.
func (s *Service) openSyncSealed(guildID string, p *syncPayload, servedBy string) {
	self := s.id.Fingerprint()
	learned := false
	var all []json.RawMessage
	for _, raws := range p.Grants {
		all = append(all, raws...)
	}
	eph, rest := s.openServed(guildID, all, servedBy)
	p.eph = eph
	for _, raw := range rest {
		if _, ok := s.acceptGrant(guildID, raw, ""); ok {
			learned = true
		}
	}
	if learned {
		defer s.onChannelKeyLearned(guildID)
	}
	for ch := range p.Messages {
		if s.channelSealed(guildID, ch) &&
			(!s.canSeeChannel(guildID, ch, self) || !s.canSeeChannel(guildID, ch, servedBy)) {
			delete(p.Messages, ch)
			delete(p.Through, ch) // not taken, so not passed: ask someone else
		}
	}
	through := map[string]syncThrough{}
	for ch, frame := range p.Sealed {
		// Whatever does not open here must not move the cursor past it.
		if t, ok := p.Through[ch]; ok {
			through[ch] = t
			delete(p.Through, ch)
		}
		if !s.canSeeChannel(guildID, ch, self) || !s.canSeeChannel(guildID, ch, servedBy) {
			continue
		}
		opened, pt, v := s.openSealed(guildID, frame, eph)
		if v != frameOpened || opened != ch {
			continue
		}
		var rows []domain.Message
		if json.Unmarshal(pt, &rows) != nil {
			continue
		}
		kept := rows[:0]
		for _, m := range rows {
			if m.ChannelID == ch {
				kept = append(kept, m)
			}
		}
		if p.Messages == nil {
			p.Messages = map[string][]domain.Message{}
		}
		p.Messages[ch] = kept
		if t, ok := through[ch]; ok {
			p.Through[ch] = t // opened: the cursor may move as for any channel
		}
	}
}

// ---- side lanes: typing, voice presence and control, receipts ----
//
// These travel plaintext on topics any member can derive (typing, voice) or as
// guild-meta frames (receipts). For a restricted channel they carry the same
// channel key as its messages; everything else is byte for byte as before.

// sealSide is a side-lane payload as it may go out: sealed for a restricted
// channel, as is otherwise. ok is false when this account may not see the
// channel, and nothing should be sent.
func (s *Service) sealSide(channelID string, payload []byte) ([]byte, bool) {
	guildID, known := s.channelGuild(channelID)
	if !known {
		return payload, true
	}
	out, _, err := s.sealPayload(guildID, channelID, payload, false)
	return out, err == nil
}

// openSide is the receive half: for a restricted channel only a sealed payload
// this account can open; a sealed payload on an open channel is opened if it
// can be (the record may have just changed) and dropped if not.
func (s *Service) openSide(channelID string, data []byte) ([]byte, bool) {
	guildID, known := s.channelGuild(channelID)
	if !known {
		return nil, false
	}
	sealed := chanseal.IsSealed(data)
	if !sealed {
		// A channel the bot rule alone seals takes a plain side signal too,
		// as it takes a plain message (§3.6): an older build sends it so.
		return data, !s.channelRestricted(guildID, channelID)
	}
	ch, pt, v := s.openSealed(guildID, data, nil)
	if v != frameOpened || ch != channelID {
		return nil, false
	}
	return pt, true
}

// sideTopicWanted reports whether this node should listen on a channel's side
// topics at all: an account excluded from a restricted channel does not.
func (s *Service) sideTopicWanted(guildID, channelID string) bool {
	return !s.channelSealed(guildID, channelID) || s.canSeeChannel(guildID, channelID, s.id.Fingerprint())
}

// sealableMeta are the guild-meta types that name a channel's messages and so
// are sealed for a restricted channel (chanaccess_lanes_test.go classifies the
// rest).
var sealableMeta = map[string]bool{"delivered": true, "read_receipt": true}

// sealMetaFor wraps a channel-naming meta frame for a restricted channel in a
// "sealed" frame. ok false: this account may not see the channel; send nothing.
func (s *Service) sealMetaFor(guildID string, meta guildMeta) (guildMeta, bool) {
	if !sealableMeta[meta.Type] || meta.ChannelID == "" || !s.channelSealed(guildID, meta.ChannelID) {
		return meta, true
	}
	inner, _ := json.Marshal(meta)
	frame, sealed, err := s.sealPayload(guildID, meta.ChannelID, inner, false)
	if err != nil || !sealed {
		return guildMeta{}, false
	}
	return guildMeta{Type: "sealed", Sealed: frame}, true
}

// openSealedMeta opens a "sealed" meta frame back into the frame it carries.
// Only a sealable type, naming the channel the seal is bound to, comes out.
func (s *Service) openSealedMeta(guildID string, frame []byte) (guildMeta, bool) {
	ch, pt, v := s.openSealed(guildID, frame, nil)
	if v != frameOpened {
		return guildMeta{}, false
	}
	var inner guildMeta
	if json.Unmarshal(pt, &inner) != nil || !sealableMeta[inner.Type] || inner.ChannelID != ch {
		return guildMeta{}, false
	}
	return inner, true
}

// ---- exclusion (D4) ----

// enforceExclusions runs after this guild's governance changed: for every
// restricted channel this account may no longer see, its keys and grants are
// dropped, its typing topic left and any call in it ended. Only the
// transition acts; a channel that becomes visible again is listened to again.
//
// History is deleted (rows, receipts, sync marks, media) only when the owner
// signed an exclusion of this very account: named in "keep out", or a bot the
// owner marked in a channel that keeps bots out (explicitExclusion). Anything
// less certain (a role change, a pending or unverified state) hides the
// channel and keeps what was received, because a deletion cannot be undone
// and governance a moderator can influence must not be able to cause one
// (review N5, Q1). This is the honest client's half of D4; a modified client
// keeps what it already decrypted, and the settings screen says so.
func (s *Service) enforceExclusions(guildID string) {
	if s.id == nil || s.store == nil {
		return
	}
	self := s.id.Fingerprint()
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	if !ok || g.Kind != "" {
		s.mu.RUnlock()
		return
	}
	groupID := g.GroupID
	ids := make([]string, 0, len(g.Channels))
	for _, c := range g.Channels {
		ids = append(ids, c.ID)
	}
	s.mu.RUnlock()
	var leave, purge, back []string
	s.exclMu.Lock()
	for _, ch := range ids {
		excluded := s.channelSealed(guildID, ch) && !s.canSeeChannel(guildID, ch, self)
		switch {
		case excluded && !s.chanExcluded[ch]:
			if s.chanExcluded == nil {
				s.chanExcluded = map[string]bool{}
			}
			s.chanExcluded[ch] = true
			leave = append(leave, ch)
			if s.explicitExclusion(guildID, ch, self) {
				purge = append(purge, ch)
			}
		case !excluded && s.chanExcluded[ch]:
			delete(s.chanExcluded, ch)
			back = append(back, ch)
		}
	}
	s.exclMu.Unlock()
	for _, ch := range leave {
		_ = s.LeaveVoiceBecause(ch, "")
		s.ps.Unsubscribe(domain.TypingTopicID(groupID, ch))
		s.forgetChannelSecrets(ch)
		s.sealedWaiting.dropChannel(ch)
	}
	for _, ch := range purge {
		_ = s.store.PurgeChannel(ch)
		_ = s.store.DeleteReadState([]string{ch})
	}
	if len(purge) > 0 {
		s.reapOrphanFiles() // large files only the purged messages named
	}
	for _, ch := range back {
		s.subscribeTyping(guildID, groupID, ch)
	}
	s.dropStaleAudienceKeys(guildID)
	s.refetchEarlierGrants(guildID, ids)
	if len(leave)+len(back) > 0 {
		s.emitGuildUpdate()
	}
}
