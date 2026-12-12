package app

import (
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
	mode, k, err := s.channelSeal(guildID, channelID)
	switch mode {
	case sealOpen:
		return payload, nil
	case sealWith:
		return chanseal.Seal(k, guildID, channelID, payload)
	default:
		if err != nil {
			return nil, err
		}
		return nil, errCannotSeeHere
	}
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
	ch, id, ok := chanseal.Peek(frame)
	if !ok || carrier == "" {
		return domain.Message{}, frameDrop
	}
	s.mu.RLock()
	owner, tracked := s.channelToGuild[ch]
	s.mu.RUnlock()
	if !tracked || owner != carrier {
		return domain.Message{}, frameDrop
	}
	if !s.canSeeChannel(carrier, ch, s.id.Fingerprint()) {
		return domain.Message{}, frameDrop
	}
	k, ok := s.keyForFrame(carrier, ch, id)
	if !ok {
		return domain.Message{}, frameWait
	}
	opened, pt, err := chanseal.Open(k, carrier, frame)
	if err != nil || opened != ch {
		return domain.Message{}, frameDrop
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
		if ch, k, ok := chanseal.Peek(w.frame); ok && ch == channelID && k == id {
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
		if ch, _, ok := chanseal.Peek(w.frame); ok && ch == channelID {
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

// sealSyncPayload is the responder's half for restricted channels. Their rows
// (gathered only for a requester this node's strict fold allows) leave the
// plain Messages map and travel sealed under a current channel key, with the
// grant that opens it: a responder bug that put the wrong rows in Messages
// still could not reach someone who holds no wrap. It reports whether it had
// to hold a channel back for the next round.
func (s *Service) sealSyncPayload(guildID string, p *syncPayload) (heldBack bool) {
	for ch, rows := range p.Messages {
		if !s.channelRestricted(guildID, ch) {
			continue
		}
		delete(p.Messages, ch)
		mode, k, err := s.channelSealAs(guildID, ch, true)
		if err != nil || mode != sealWith {
			delete(p.Through, ch)
			continue
		}
		raw, _ := json.Marshal(rows)
		frame, err := chanseal.Seal(k, guildID, ch, raw)
		if err != nil {
			delete(p.Through, ch)
			continue
		}
		if p.Sealed == nil {
			p.Sealed = map[string][]byte{}
			p.Grants = map[string][]json.RawMessage{}
		}
		p.Sealed[ch] = frame
		id := chanseal.IDOf(k)
		s.chanKeys.mu.Lock()
		if gr := s.chanKeysLocked().grants[ch][id]; gr != nil {
			p.Grants[ch] = []json.RawMessage{gr.raw}
		}
		s.chanKeys.mu.Unlock()
		if b, _ := json.Marshal(p); len(b) > syncSealedCap {
			delete(p.Sealed, ch)
			delete(p.Grants, ch)
			delete(p.Through, ch)
			heldBack = true
		}
	}
	return heldBack
}

// openSyncSealed is the requester's half: grants first, then each sealed
// channel opened back into Messages, so the row loop that follows treats them
// exactly like any other rows. Restricted rows, sealed or not, are taken only
// from a responder our own fold allows in the channel, and only if we are
// allowed ourselves; an older build serving pre-restriction history in the
// clear is accepted on the same terms.
func (s *Service) openSyncSealed(guildID string, p *syncPayload, servedBy string) {
	self := s.id.Fingerprint()
	learned := false
	for _, raws := range p.Grants {
		for _, raw := range raws {
			if _, ok := s.acceptGrant(guildID, raw, ""); ok {
				learned = true
			}
		}
	}
	if learned {
		defer s.onChannelKeyLearned(guildID)
	}
	for ch := range p.Messages {
		if s.channelRestricted(guildID, ch) &&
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
		fch, id, ok := chanseal.Peek(frame)
		if !ok || fch != ch {
			continue
		}
		k, ok := s.keyForFrame(guildID, ch, id)
		if !ok {
			continue
		}
		opened, pt, err := chanseal.Open(k, guildID, frame)
		if err != nil || opened != ch {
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
	if !known || !s.channelRestricted(guildID, channelID) {
		return payload, true
	}
	mode, k, err := s.channelSeal(guildID, channelID)
	if err != nil || mode != sealWith {
		return nil, false
	}
	out, err := chanseal.Seal(k, guildID, channelID, payload)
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
		return data, !s.channelRestricted(guildID, channelID)
	}
	ch, id, ok := chanseal.Peek(data)
	if !ok || ch != channelID || !s.canSeeChannel(guildID, channelID, s.id.Fingerprint()) {
		return nil, false
	}
	k, ok := s.keyForFrame(guildID, channelID, id)
	if !ok {
		return nil, false
	}
	opened, pt, err := chanseal.Open(k, guildID, data)
	if err != nil || opened != channelID {
		return nil, false
	}
	return pt, true
}

// sideTopicWanted reports whether this node should listen on a channel's side
// topics at all: an account excluded from a restricted channel does not.
func (s *Service) sideTopicWanted(guildID, channelID string) bool {
	return !s.channelRestricted(guildID, channelID) || s.canSeeChannel(guildID, channelID, s.id.Fingerprint())
}

// sealableMeta are the guild-meta types that name a channel's messages and so
// are sealed for a restricted channel (chanaccess_lanes_test.go classifies the
// rest).
var sealableMeta = map[string]bool{"delivered": true, "read_receipt": true}

// sealMetaFor wraps a channel-naming meta frame for a restricted channel in a
// "sealed" frame. ok false: this account may not see the channel; send nothing.
func (s *Service) sealMetaFor(guildID string, meta guildMeta) (guildMeta, bool) {
	if !sealableMeta[meta.Type] || meta.ChannelID == "" || !s.channelRestricted(guildID, meta.ChannelID) {
		return meta, true
	}
	inner, _ := json.Marshal(meta)
	mode, k, err := s.channelSeal(guildID, meta.ChannelID)
	if err != nil || mode != sealWith {
		return guildMeta{}, false
	}
	frame, err := chanseal.Seal(k, guildID, meta.ChannelID, inner)
	if err != nil {
		return guildMeta{}, false
	}
	return guildMeta{Type: "sealed", Sealed: frame}, true
}

// openSealedMeta opens a "sealed" meta frame back into the frame it carries.
// Only a sealable type, naming the channel the seal is bound to, comes out.
func (s *Service) openSealedMeta(guildID string, frame []byte) (guildMeta, bool) {
	ch, id, ok := chanseal.Peek(frame)
	if !ok || !s.canSeeChannel(guildID, ch, s.id.Fingerprint()) {
		return guildMeta{}, false
	}
	k, ok := s.keyForFrame(guildID, ch, id)
	if !ok {
		return guildMeta{}, false
	}
	opened, pt, err := chanseal.Open(k, guildID, frame)
	if err != nil || opened != ch {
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
		excluded := s.channelRestricted(guildID, ch) && !s.canSeeChannel(guildID, ch, self)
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
	if len(leave)+len(back) > 0 {
		s.emitGuildUpdate()
	}
}
