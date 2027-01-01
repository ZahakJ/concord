package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/ZahakJ/concord/internal/chanseal"
	"github.com/ZahakJ/concord/internal/crypto/mls"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/mbxseal"
	"github.com/ZahakJ/concord/internal/store"
)

// Post-quantum mailbox (envelope version 2, internal/mbxseal).
//
// WHICH VERSION WE SEAL. Mailboxes are per device, and so is the choice: an
// account may run an updated desktop beside a phone that has not updated,
// and an envelope the phone cannot open is a lost message. A device that
// opens version 2 says so with an advert, signed by its account key, naming
// its device key. Adverts travel in profile announces (every device lists its
// account's), and inside mailbox payloads. On first sight of a valid advert
// we pin (account, device) in the store; from then on that device gets only
// version 2. A device that never advertised gets version 1, as before.
//
// WHAT WE ACCEPT. Version 1 still opens, and the envelope names no sender, so
// the downgrade check waits until MLS has authenticated the message inside.
// A classical envelope from a pinned device that does not carry that
// device's own advert (which is what an updated sender carries while it has
// not learned OUR key yet) is a downgrade: the message is delivered, since
// MLS authenticated it and refusing would only lose it, and the event is
// recorded and logged (store.KeepRefusedEnvelope, Delivered). require_pq
// holds every classical envelope instead: the message is kept, sealed, out
// of the conversation, where the owner sees it and can release or discard
// it (MailboxRefused, ReleaseMailboxRefused, DiscardMailboxRefused).

// mbxDebug (CONCORD_DEBUG_MAILBOX=1) logs the version and first byte of
// every envelope sealed and drained, so an interop run can show which
// version crossed the node (scripts/interop-pqmail.py).
var mbxDebug = os.Getenv("CONCORD_DEBUG_MAILBOX") == "1"

// requirePQSetting is the store setting behind require_pq ("1" = on).
const requirePQSetting = "mailbox_require_pq"

// initMailboxKeys derives the mailbox keys from the account seed, signs this
// device's advert, and loads the pins. classicalOnly stands in for an older
// build (tests): no advert, version 1 only, no pins, no gate.
func (s *Service) initMailboxKeys(classicalOnly bool) error {
	k, err := mbxseal.DeriveKeys(s.id.Seed())
	if err != nil {
		return err
	}
	s.mbxKeys = k
	s.mbxPub = k.Public().X25519
	s.mbxPins = map[string]*mbxseal.Advert{}
	if classicalOnly {
		return nil
	}
	if s.mbxAdvert, err = mbxseal.SignAdvert(s.id.PrivateKey(), mailboxKeyOf(s.myCredential), k.Public()); err != nil {
		return err
	}
	if v, _ := s.store.GetSetting(requirePQSetting); v == "1" {
		s.mbxRequirePQ.Store(true)
	}
	pins, err := s.store.MailboxPins()
	if err != nil {
		return err
	}
	for _, p := range pins {
		a, err := mbxseal.ParseAdvert(p.Advert)
		// The row must agree with the signed advert it holds.
		if err != nil || identity.FingerprintOf(a.Account) != p.Account || !bytes.Equal(a.Device, p.Device) ||
			!bytes.Equal(p.Keys, advertKeys(a.Pub)) {
			log.Printf("concord/app: mailbox: ignored a pin row that does not match its advert (%s)", p.Account)
			continue
		}
		s.mbxPins[pinKey(p.Account, p.Device)] = a
	}
	return nil
}

func pinKey(account string, device []byte) string { return account + "\x00" + string(device) }

func (s *Service) mbxPin(account string, device []byte) *mbxseal.Advert {
	s.mbxPinMu.RLock()
	defer s.mbxPinMu.RUnlock()
	return s.mbxPins[pinKey(account, device)]
}

func (s *Service) mbxPinned(account string, device []byte) bool {
	return s.mbxPin(account, device) != nil
}

func advertKeys(p mbxseal.Public) []byte {
	return append(append([]byte(nil), p.X25519[:]...), p.KEM...)
}

// pinsOf lists account's pinned devices.
func (s *Service) pinsOf(account string) [][]byte {
	s.mbxPinMu.RLock()
	defer s.mbxPinMu.RUnlock()
	var out [][]byte
	for _, a := range s.mbxPins {
		if identity.FingerprintOf(a.Account) == account {
			out = append(out, a.Device)
		}
	}
	return out
}

func sameKeys(a, b mbxseal.Public) bool {
	return a.X25519 == b.X25519 && bytes.Equal(a.KEM, b.KEM)
}

// learnMailboxAdverts pins the valid adverts among raws that the account
// named by fingerprint signed. Anything else is ignored: an advert only
// speaks for the account that signed it, and the pin is keyed by (account,
// device), so naming another account's device key gains nothing.
func (s *Service) learnMailboxAdverts(fingerprint string, raws [][]byte) {
	if s.mbxAdvert == nil || fingerprint == "" {
		return
	}
	if len(raws) > store.MaxPinsPerAccount {
		raws = raws[:store.MaxPinsPerAccount]
	}
	known := map[string]bool{}
	s.mbxPinMu.RLock()
	for _, a := range s.mbxPins {
		known[string(a.Raw)] = true
	}
	s.mbxPinMu.RUnlock()
	learned := false
	for _, raw := range raws {
		if known[string(raw)] {
			continue // already pinned, byte for byte: nothing to verify
		}
		a, err := mbxseal.ParseAdvert(raw)
		if err != nil || identity.FingerprintOf(a.Account) != fingerprint {
			continue
		}
		s.pinMailboxAdvert(fingerprint, a)
		learned = true
	}
	// An offer of a name may be waiting for this account's keys
	// (chronlink_offer_give.go).
	if learned {
		s.offersAwaitAdvert(fingerprint)
	}
}

// pinMailboxAdvert pins a verified advert of account's.
func (s *Service) pinMailboxAdvert(account string, a *mbxseal.Advert) {
	if account == s.id.Fingerprint() {
		// Our own account: never our own device, and never keys other than
		// the ones our seed gives (every device derives the same).
		if bytes.Equal(a.Device, mailboxKeyOf(s.myCredential)) || !sameKeys(a.Pub, s.mbxKeys.Public()) {
			return
		}
	}
	if have := s.mbxPin(account, a.Device); have != nil && sameKeys(have.Pub, a.Pub) {
		return
	}
	keys := advertKeys(a.Pub)
	_, err := s.store.PinMailboxDevice(a.Device, account, keys, a.Raw)
	if errors.Is(err, store.ErrTooManyPins) {
		// The bound is reached. Pins of devices that are in no roster of
		// ours any more are stale: drop them and try once more.
		log.Printf("concord/app: mailbox: %s has %d pinned devices; evicting those in no roster", account, store.MaxPinsPerAccount)
		if n := s.evictStalePins(account); n > 0 {
			_, err = s.store.PinMailboxDevice(a.Device, account, keys, a.Raw)
		}
		if err != nil {
			log.Printf("concord/app: mailbox: could not pin a device of %s: %v", account, err)
		}
	}
	if err != nil {
		if errors.Is(err, store.ErrPinChanged) {
			log.Printf("concord/app: mailbox: %s advertised different hybrid keys for a pinned device; kept the pin", account)
		}
		return
	}
	s.mbxPinMu.Lock()
	s.mbxPins[pinKey(account, a.Device)] = a
	s.mbxPinMu.Unlock()
}

// evictStalePins drops account's pins for devices in no group roster we
// hold, and reports how many went.
func (s *Service) evictStalePins(account string) int {
	s.mu.RLock()
	var groups [][]byte
	for _, g := range s.guilds {
		groups = append(groups, g.GroupID)
	}
	s.mu.RUnlock()
	var live [][]byte
	for _, gid := range groups {
		creds, err := s.mls.Members(s.ctx, gid)
		if err != nil {
			return 0 // cannot tell who is live: evict nothing
		}
		for _, c := range creds {
			if accountFingerprintOf(c) == account {
				live = append(live, mailboxKeyOf(c))
			}
		}
	}
	n, err := s.store.EvictMailboxPins(account, live)
	if err != nil || n == 0 {
		return 0
	}
	s.mbxPinMu.Lock()
	for k, a := range s.mbxPins {
		if identity.FingerprintOf(a.Account) != account {
			continue
		}
		if !slices.ContainsFunc(live, func(d []byte) bool { return bytes.Equal(d, a.Device) }) {
			delete(s.mbxPins, k)
		}
	}
	s.mbxPinMu.Unlock()
	log.Printf("concord/app: mailbox: evicted %d stale pins of %s", n, account)
	return n
}

// ownMailboxAdverts is what our profile carries: this device's advert and
// those of our account's other devices that we have pinned, so a device that
// rarely announces is still known.
func (s *Service) ownMailboxAdverts() [][]byte {
	if s.mbxAdvert == nil {
		return nil
	}
	me := s.id.Fingerprint() + "\x00"
	var others [][]byte
	s.mbxPinMu.RLock()
	for k, a := range s.mbxPins {
		if strings.HasPrefix(k, me) {
			others = append(others, a.Raw)
		}
	}
	s.mbxPinMu.RUnlock()
	// Sorted, so the profile reads the same on every announce and the
	// skip-if-unchanged rule holds.
	slices.SortFunc(others, bytes.Compare)
	if len(others) > store.MaxPinsPerAccount-1 {
		others = others[:store.MaxPinsPerAccount-1]
	}
	return append([][]byte{s.mbxAdvert}, others...)
}

// mbxPayloadFor is the plaintext of a deposit: the group, its MLS ciphertext,
// and our advert.
func (s *Service) mbxPayloadFor(groupID, ct []byte) []byte {
	b, _ := json.Marshal(mbxPayload{GroupID: groupID, CT: ct, Q: s.mbxAdvert})
	return b
}

// mbxTargetFor picks the keys and version for the device behind a member
// credential: version 2 to a pinned device, version 1 to one that never
// advertised. ok is false when we know no key for it.
func (s *Service) mbxTargetFor(cred []byte) (pub mbxseal.Public, version int, ok bool) {
	account, device := accountFingerprintOf(cred), mailboxKeyOf(cred)
	if s.mbxAdvert != nil {
		if a := s.mbxPin(account, device); a != nil {
			return a.Pub, 2, true
		}
	}
	if account == s.id.Fingerprint() {
		// Our own other device, not (yet) known to open version 2. Its
		// classical key is ours: the pair derives from the account seed both
		// devices share, so no learned profile is needed for it (two devices
		// that only ever met over a relay may never have swapped profiles).
		return mbxseal.Public{X25519: s.mbxPub}, 1, true
	}
	x, ok := s.mailboxPubFor(account)
	return mbxseal.Public{X25519: x}, 1, ok
}

// mbxSealFor seals payload for the device behind cred.
func (s *Service) mbxSealFor(cred, payload []byte) ([]byte, int, bool) {
	pub, v, ok := s.mbxTargetFor(cred)
	if !ok {
		return nil, 0, false
	}
	var env []byte
	var err error
	if v == 2 {
		env, err = mbxseal.Seal(pub, payload)
	} else {
		env, err = mbxseal.SealV1(pub.X25519, payload)
	}
	if err != nil {
		return nil, 0, false
	}
	if mbxDebug {
		log.Printf("concord/app: mailbox debug: sealed version %d envelope, %d bytes, first byte 0x%02x", v, len(env), env[0])
	}
	return env, v, true
}

// mbxLane marks a ciphertext that arrived in a mailbox envelope, so the
// downgrade check runs once MLS names the sender, including after a retry
// from the stash.
type mbxLane struct {
	version int
	advert  []byte
	env     []byte
}

// receiveMailboxEnvelope opens one drained envelope and passes its message to
// the receive path. One that does not open is not ours, or forged: dropped.
// It reports whether MLS read a message in it, which one made up, or read
// before, does not hold. What is done with the message does not matter.
func (s *Service) receiveMailboxEnvelope(env []byte) bool {
	plain, version, err := s.mbxKeys.Open(env)
	if err != nil {
		return false
	}
	if mbxDebug && len(env) > 0 {
		log.Printf("concord/app: mailbox debug: drained version %d envelope, %d bytes, first byte 0x%02x", version, len(env), env[0])
	}
	if version == 2 && s.mbxAdvert == nil {
		return false // the classical-only stand-in cannot read version 2
	}
	var p mbxPayload
	if json.Unmarshal(plain, &p) != nil || len(p.GroupID) == 0 {
		return false
	}
	return s.receiveCiphertextVia(p.GroupID, p.CT, &mbxLane{version: version, advert: p.Q, env: env})
}

// mbxNudgeEvery bounds the profile announces admitMailbox triggers.
const mbxNudgeEvery = 10 * time.Minute

// admitMailbox is the downgrade gate, run after MLS decrypted a mailbox
// message and authenticated its sender. False means held under require_pq:
// the message is kept out of the conversation, in the store.
func (s *Service) admitMailbox(carrier string, groupID []byte, msg *mls.Message, flagged bool, lane *mbxLane) bool {
	if s.mbxAdvert == nil {
		return true
	}
	senderCred := msg.SenderID
	account, device := accountFingerprintOf(senderCred), mailboxKeyOf(senderCred)
	pin := s.mbxPin(account, device)
	var carried *mbxseal.Advert
	switch {
	case len(lane.advert) == 0:
	case pin != nil && bytes.Equal(pin.Raw, lane.advert):
		carried = pin // the pinned advert, byte for byte: no need to verify again
	default:
		if a, err := mbxseal.ParseAdvert(lane.advert); err == nil &&
			identity.FingerprintOf(a.Account) == account && bytes.Equal(a.Device, device) {
			carried = a
			s.pinMailboxAdvert(account, a)
		}
	}
	if lane.version == 2 {
		return true
	}
	if carried != nil {
		// An updated sender that has not learned our key. Tell it.
		s.nudgeMailboxPeer(carrier, groupID, account)
	}
	var m domain.Message
	_ = json.Unmarshal(msg.Plaintext, &m)
	rec := store.RefusedEnvelope{
		Device: device, Account: account, GroupID: groupID,
		ChannelID: m.ChannelID, MessageID: m.ID, Sent: m.Sent.UnixNano(),
		SenderCred: senderCred, SenderKey: msg.SenderKey,
	}
	switch {
	case s.mbxRequirePQ.Load():
		rec.Reason = "classical envelope; require_pq is on"
		if flagged {
			rec.Reason += "; sender flagged"
		}
		rec.Envelope, rec.Plaintext = lane.env, msg.Plaintext
		if err := s.store.KeepRefusedEnvelope(rec); err != nil {
			// Never lose an authentic message to a failed write.
			log.Printf("concord/app: mailbox: could not hold a classical envelope from %s (%v); delivered it", account, err)
			return true
		}
		log.Printf("concord/app: mailbox: held a classical envelope from %s (require_pq)", account)
		s.emitMailboxHeld(account)
		return false
	case pin != nil && (carried == nil || !sameKeys(carried.Pub, pin.Pub)):
		rec.Reason = "classical envelope from a device pinned to hybrid envelopes"
		rec.Delivered = true
		if err := s.store.KeepRefusedEnvelope(rec); err != nil {
			log.Printf("concord/app: mailbox: could not record a classical envelope from %s: %v", account, err)
		}
		log.Printf("concord/app: mailbox: classical envelope from %s, a device pinned to hybrid envelopes; delivered and recorded", account)
		return true
	}
	return true
}

// nudgeMailboxPeer announces our profile (which carries our advert) to the
// group, at most once per mbxNudgeEvery per group.
func (s *Service) nudgeMailboxPeer(carrier string, groupID []byte, account string) {
	if carrier == "" {
		return
	}
	s.mbxNudgeMu.Lock()
	if s.mbxNudged == nil {
		s.mbxNudged = map[string]time.Time{}
	}
	last := s.mbxNudged[string(groupID)]
	now := time.Now()
	if !last.IsZero() && now.Sub(last) < mbxNudgeEvery {
		s.mbxNudgeMu.Unlock()
		return
	}
	s.mbxNudged[string(groupID)] = now
	s.mbxNudgeMu.Unlock()
	log.Printf("concord/app: mailbox: %s sealed us a classical envelope with its advert; announcing our profile to the group", account)
	go s.announceProfileForce(carrier)
}

func (s *Service) mbxNudgedAt(groupID []byte) time.Time {
	s.mbxNudgeMu.Lock()
	defer s.mbxNudgeMu.Unlock()
	return s.mbxNudged[string(groupID)]
}

// SetMailboxRequirePQ turns require_pq on or off: on, every classical
// (version 1) mailbox envelope is refused and kept.
func (s *Service) SetMailboxRequirePQ(on bool) error {
	v := ""
	if on {
		v = "1"
	}
	if err := s.store.SetSetting(requirePQSetting, v); err != nil {
		return err
	}
	s.mbxRequirePQ.Store(on)
	return nil
}

// MailboxRequirePQ reports require_pq.
func (s *Service) MailboxRequirePQ() bool { return s.mbxRequirePQ.Load() }

// MailboxRefused lists the classical envelopes the policy met: held ones
// (require_pq) with their messages, and delivered ones (a pinned device sent
// classical) as records.
func (s *Service) MailboxRefused() ([]store.RefusedEnvelope, error) {
	return s.store.RefusedEnvelopes()
}

// MailboxHeldCount is how many messages require_pq is holding.
func (s *Service) MailboxHeldCount() int {
	rs, err := s.store.RefusedEnvelopes()
	if err != nil {
		return 0
	}
	n := 0
	for _, r := range rs {
		if !r.Delivered {
			n++
		}
	}
	return n
}

// ReleaseMailboxRefused delivers a held message into its conversation, as it
// would have been delivered without require_pq, and forgets the row. A
// delivered record is simply forgotten.
func (s *Service) ReleaseMailboxRefused(id int64) error {
	r, ok, err := s.store.RefusedEnvelopeByID(id)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("no such held message")
	}
	if !r.Delivered {
		var carrier string
		s.mu.RLock()
		for gid, g := range s.guilds {
			if bytes.Equal(g.GroupID, r.GroupID) {
				carrier = gid
				break
			}
		}
		s.mu.RUnlock()
		if carrier == "" {
			return errors.New("the conversation of this message is gone")
		}
		flagged := strings.Contains(r.Reason, "sender flagged") || s.keyFlagged(carrier, r.SenderKey)
		// Sealed (a restricted channel) or plain, as the live lane takes it.
		if !chanseal.IsSealed(r.Plaintext) {
			var m domain.Message
			if err := json.Unmarshal(r.Plaintext, &m); err != nil {
				return errors.New("the held message does not read as a message")
			}
		}
		s.deliverInner(carrier, r.Plaintext, r.SenderCred, r.SenderKey, flagged)
	}
	return s.store.DeleteRefusedEnvelope(id)
}

// DiscardMailboxRefused forgets a row and, for a held one, its message.
func (s *Service) DiscardMailboxRefused(id int64) error {
	return s.store.DeleteRefusedEnvelope(id)
}

// OnMailboxHeld fires when require_pq holds a message; fn gets the sender's
// account fingerprint.
func (s *Service) OnMailboxHeld(fn func(account string)) {
	s.mbxNudgeMu.Lock()
	s.onMailboxHeld = append(s.onMailboxHeld, fn)
	s.mbxNudgeMu.Unlock()
}

func (s *Service) emitMailboxHeld(account string) {
	s.mbxNudgeMu.Lock()
	cbs := append([]func(string){}, s.onMailboxHeld...)
	s.mbxNudgeMu.Unlock()
	for _, cb := range cbs {
		cb(account)
	}
}
