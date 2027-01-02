package app

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/mailbox"
)

// Client-side mailbox integration. When a group member is offline we deposit
// a sealed envelope (hybrid ML-KEM-768 + X25519, version 2, to a device that
// advertised it; the classical version 1 otherwise: see mailboxpq.go) (the same MLS ciphertext that would have gone over
// gossipsub, wrapped for the recipient) into their mailbox on the rendezvous
// node. On reconnect we drain our own mailbox and feed the envelopes through
// the normal receive path. The node learns nothing: envelopes are sealed to
// the recipient and addressed by an opaque tag derived from their account key.

// mbxPayload is what a sealed envelope carries — the group and its ciphertext,
// exactly what a live gossipsub delivery would be — and, from a build that
// seals version 2, the sending device's signed advert (Q). Older builds
// ignore Q. It is how an updated sender that has not learned our hybrid key
// yet tells us so, and one more way we learn theirs (mailboxpq.go).
type mbxPayload struct {
	GroupID []byte `json:"g"`
	CT      []byte `json:"c"`
	Q       []byte `json:"q,omitempty"`
}

// MailboxPub returns this peer's mailbox public key (shared over E2EE profiles
// so others can seal offline envelopes to us).
func (s *Service) MailboxPub() []byte {
	return append([]byte(nil), s.mbxPub[:]...)
}

// depositForOffline seals the ciphertext to any group members who are not
// currently connected and deposits it in their mailbox on each rendezvous node.
// Best-effort and asynchronous — live delivery still goes over gossipsub.
func (s *Service) depositForOffline(groupID []byte, ct []byte) {
	s.depositForOfflineIn(groupID, ct, "", "")
}

// mayDepositFor reports whether the device behind cred may get a mailbox copy
// of a message in channelID: always, unless the channel is restricted and the
// device's account may not see it.
func (s *Service) mayDepositFor(restricted bool, guildID, channelID string, cred []byte) bool {
	return !restricted || s.canSeeChannel(guildID, channelID, accountFingerprintOf(cred))
}

// depositForOfflineIn is depositForOffline for a message in channelID of
// guildID: for a restricted channel only devices of accounts allowed in it get
// a deposit (chanaccess.go). Empty ids mean no channel filter.
func (s *Service) depositForOfflineIn(groupID []byte, ct []byte, guildID, channelID string) {
	restricted := guildID != "" && channelID != "" && s.channelSealed(guildID, channelID)
	nodes := s.mailboxNodes()
	if len(nodes) == 0 {
		return
	}
	// Which members are offline right now?
	creds, err := s.mls.Members(s.ctx, groupID)
	if err != nil {
		return
	}
	// Keyed by DEVICE, not account. A mailbox is per-device (mailboxKeyOf), so
	// asking "is this account online?" skipped exactly the leaves that needed
	// the deposit: our own phone, because self was seeded as online and shares
	// our fingerprint, and anyone else's phone whenever their desktop happened
	// to be connected. One account, two devices, and only one of them ever got
	// the mail — which for a phone, asleep most of the day, is the delivery path
	// that mattered most.
	online := map[string]bool{string(mailboxKeyOf(s.myCredential)): true}
	for _, p := range s.host.Peers() {
		// A peer whose only connection is relay-limited is NOT online for this
		// purpose. Gossipsub refuses to publish over a limited connection, so
		// the message this deposit backs up will never reach them live — and
		// counting them as online used to mean the mailbox skipped them too,
		// closing BOTH delivery paths at once: the device showed online, sent
		// into the void, and nothing anywhere said so. Against a relay that
		// still meters circuits (an un-upgraded rendezvous), this deposit is
		// the only way a message crosses at all.
		if s.host.LimitedOnly(p) {
			continue
		}
		if pub, err := p.ExtractPublicKey(); err == nil {
			if raw, err := pub.Raw(); err == nil {
				online[string(raw)] = true
			}
		}
	}

	answer := s.answerComesByMail(guildID, creds, online)
	payload := s.mbxPayloadFor(groupID, ct)
	bare, _ := json.Marshal(mbxPayload{GroupID: groupID, CT: ct})
	type left struct {
		target string
		env    []byte
		own    bool // for a device of ours: no answer comes of that
	}
	var all []left
	for _, cred := range creds {
		if online[string(mailboxKeyOf(cred))] {
			continue
		}
		if !s.mayDepositFor(restricted, guildID, channelID, cred) {
			continue
		}
		env, v, ok := s.mbxSealFor(cred, payload)
		if ok && v == 2 && len(env) > mailbox.MaxEnvelope {
			// The advert is a convenience; the message is not. Without it
			// the envelope may fit. Only for version 2: a classical
			// envelope without the advert reads as a downgrade to a
			// device that has pinned us.
			env, _, ok = s.mbxSealFor(cred, bare)
		}
		if !ok {
			continue // we don't know their mailbox key yet
		}
		s.noteDepositFor(cred) // link journal hook; changes nothing here
		all = append(all, left{mailbox.MailboxID(mailboxKeyOf(cred)), env, accountFingerprintOf(cred) == s.id.Fingerprint()})
	}
	// Each node on its own, so one that does not answer keeps nobody's copy
	// from another.
	for _, node := range nodes {
		go func() {
			for _, l := range all {
				if s.mbxDeposit(node, l.target, l.env) && answer && !l.own {
					s.noteMailTalk(mailTalkAnswer)
				}
			}
		}()
	}
}

// registerMailbox tells a rendezvous node we own our mailbox so it will accept
// deposits for us (anti-spam gate).
func (s *Service) registerMailbox(node peer.ID) {
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	_, _ = mailbox.RequestOn(ctx, s.host.Libp2p(), node, mailbox.Request{Op: "register"})
}

// RegisterPush binds a device push token to our mailbox on every connected
// rendezvous node, so a deposit that lands while we're offline triggers a
// contentless wake. platform is "apns" or "fcm". Best-effort and idempotent;
// the mobile shell calls it after login and on token rotation. A no-op when no
// rendezvous node is connected (re-registration happens on the next connect via
// the mailbox-register path is per-node; push tokens are pushed here explicitly).
func (s *Service) RegisterPush(platform, token string) {
	if platform == "" || token == "" {
		return
	}
	for _, node := range s.mailboxNodes() {
		ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
		_, _ = mailbox.RequestOn(ctx, s.host.Libp2p(), node, mailbox.Request{
			Op: "register-push", Platform: platform, Token: token,
		})
		cancel()
	}
}

// UnregisterPush removes a device token from our mailbox on all connected nodes
// (e.g. on logout).
func (s *Service) UnregisterPush(token string) {
	if token == "" {
		return
	}
	for _, node := range s.mailboxNodes() {
		ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
		_, _ = mailbox.RequestOn(ctx, s.host.Libp2p(), node, mailbox.Request{
			Op: "unregister-push", Token: token,
		})
		cancel()
	}
}

// mbxDeposit leaves one envelope and reports whether the node took it. There is
// no second try, so a link that stalls is given longer than a question is.
func (s *Service) mbxDeposit(node peer.ID, target string, env []byte) bool {
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	defer cancel()
	resp, err := mailbox.RequestOn(ctx, s.host.Libp2p(), node, mailbox.Request{
		Op: "deposit", Target: target, Envelope: env,
		TTLSeconds: int64((14 * 24 * time.Hour).Seconds()),
	})
	s.noteMailboxDeposit(resp, err) // link journal hook; changes nothing here
	return err == nil && resp.OK
}

// drainMailbox pulls our pending envelopes from a node, applies them through
// the normal receive path, and acks the ones we processed so the node deletes
// them. One reader of a node at a time: an envelope is handed out until it is
// acked, and MLS reads a message once, so a second reader would take its copy
// for a message it cannot read and start a recovery.
func (s *Service) drainMailbox(node peer.ID) {
	mu := s.mbxDrainLock(node)
	mu.Lock()
	defer mu.Unlock()
	s.drainMailboxLocked(node)
}

// drainMailboxIfFree is drainMailbox in the background, and nothing if the
// node is being read: one that does not answer gathers no readers.
func (s *Service) drainMailboxIfFree(node peer.ID) {
	if mu := s.mbxDrainLock(node); mu.TryLock() {
		go func() {
			defer mu.Unlock()
			s.drainMailboxLocked(node)
		}()
	}
}

func (s *Service) mbxDrainLock(node peer.ID) *sync.Mutex {
	mu, _ := s.mbxDrains.LoadOrStore(node, &sync.Mutex{})
	return mu.(*sync.Mutex)
}

// drainMailboxLocked is drainMailbox for who holds the node's mbxDrainLock.
func (s *Service) drainMailboxLocked(node peer.ID) {
	ctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
	defer cancel()
	resp, err := mailbox.RequestOn(ctx, s.host.Libp2p(), node, mailbox.Request{Op: "drain"})
	s.noteMailboxDrain(resp, err) // link journal hook; changes nothing here
	if err != nil || len(resp.Envelopes) == 0 {
		return
	}
	acked, read := s.receiveMailboxBatch(resp.Envelopes)
	if s.ctx.Err() != nil {
		return // closing: what failed for that reason is still to be read
	}
	ackCtx, ackCancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer ackCancel()
	_, err = mailbox.RequestOn(ackCtx, s.host.Libp2p(), node, mailbox.Request{Op: "ack", AckIDs: acked})
	// What could not be acked comes again, and reading it more often would only
	// have the same messages refused more often.
	if read && err == nil {
		s.noteMailTalk(mailTalkFor)
	}
}

// receiveMailboxBatch applies what a node handed out, and returns what to ack
// and whether MLS read any of it. One batch at a time: every node has a copy of
// each message, and two batches applied at once overtake each other, so that a
// delete can come before the message it is for and be dropped.
func (s *Service) receiveMailboxBatch(envs []mailbox.EnvelopeMsg) (acked []string, read bool) {
	s.mbxApplyMu.Lock()
	defer s.mbxApplyMu.Unlock()
	for _, e := range envs {
		// Every envelope is acked: one that does not open is not ours or
		// is forged, and one that opens is either delivered or, refused by
		// policy, kept in the store (receiveMailboxEnvelope).
		if s.receiveMailboxEnvelope(e.Data) {
			read = true
		}
		acked = append(acked, e.ID)
	}
	return acked, read
}

// mailboxSweep is how often we drain even though nothing has reconnected.
//
// The mailbox used to be drained on exactly two events: connecting to a
// rendezvous node, and an explicit Nudge. Both are about coming back, and the
// case that actually loses messages is the opposite one — staying put. A sender
// deposits for anyone it is not connected to, so two devices that are both
// online, both attached to the rendezvous, and simply not connected TO EACH
// OTHER will deposit for each other and neither will ever look. The mail sat
// there until somebody restarted, which is precisely the "I only see it much
// later" the whole of this work is about, and the one case where no amount of
// finding each other faster helps: if the two ends cannot form a connection at
// all, the mailbox is the only path there is.
const mailboxSweep = 3

// sweepMailbox drains our mailbox on a slow beat, independent of reconnects.
// Every third heal tick (~60s), so it costs one request per rendezvous node per
// minute rather than one every twenty seconds. Backgrounded, the heal tick
// itself is already one slow beat (see background.go), so drain on every tick —
// the mailbox is the delivery path of last resort and stretching it by another
// factor of three would turn "a bit later" into "when I open the app". back is
// the tick of somebody returning to the screen, which reads it at once, and
// again if a read was under way. It waits for no node: one can take minutes
// over an answer, and the healing runs on the same tick.
func (s *Service) sweepMailbox(back bool) {
	s.mbxTick++
	if !back && !s.backgrounded() && s.mbxTick%mailboxSweep != 0 {
		return
	}
	for _, node := range s.mailboxNodes() {
		if back {
			go s.drainMailbox(node)
		} else {
			s.drainMailboxIfFree(node)
		}
	}
}

// isMailboxNode reports whether a peer is one of our configured rendezvous
// nodes (which host the mailbox).
func (s *Service) isMailboxNode(p peer.ID) bool {
	for _, pi := range s.bootstrapPeers() {
		if pi.ID == p {
			return true
		}
	}
	return false
}

// mailboxNodes returns the peer IDs of the configured rendezvous/relay nodes
// that are currently connected (mailbox lives on them).
func (s *Service) mailboxNodes() []peer.ID {
	var out []peer.ID
	connected := map[peer.ID]bool{}
	for _, p := range s.host.Peers() {
		connected[p] = true
	}
	for _, pi := range s.bootstrapPeers() {
		if connected[pi.ID] {
			out = append(out, pi.ID)
		}
	}
	return out
}

// mailboxPubFor returns a peer's classical mailbox public key from their
// learned profile.
func (s *Service) mailboxPubFor(fingerprint string) ([32]byte, bool) {
	s.mu.RLock()
	p, ok := s.profiles[fingerprint]
	s.mu.RUnlock()
	var pub [32]byte
	if !ok || len(p.MailboxPub) != 32 {
		return pub, false
	}
	copy(pub[:], p.MailboxPub)
	return pub, true
}
