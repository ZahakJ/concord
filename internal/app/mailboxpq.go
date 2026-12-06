package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"strings"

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
// the downgrade check waits until MLS has authenticated the message inside:
// a classical envelope from a pinned device is refused, unless it carries
// that device's own advert, which is what an updated sender does while it
// has not learned OUR key yet. A refused envelope is authentic: it is kept in
// the store with its message (store.KeepRefusedEnvelope) and logged, never
// dropped. require_pq refuses every classical envelope.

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
		if a, err := mbxseal.ParseAdvert(p.Advert); err == nil {
			s.mbxPins[pinKey(p.Account, p.Device)] = a
		}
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
	for _, raw := range raws {
		a, err := mbxseal.ParseAdvert(raw)
		if err != nil || identity.FingerprintOf(a.Account) != fingerprint {
			continue
		}
		s.pinMailboxAdvert(fingerprint, a)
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
	keys := append(append([]byte(nil), a.Pub.X25519[:]...), a.Pub.KEM...)
	if _, err := s.store.PinMailboxDevice(a.Device, account, keys, a.Raw); err != nil {
		if errors.Is(err, store.ErrPinChanged) {
			log.Printf("concord/app: mailbox: %s advertised different hybrid keys for a pinned device; kept the pin", account)
		}
		return
	}
	s.mbxPinMu.Lock()
	s.mbxPins[pinKey(account, a.Device)] = a
	s.mbxPinMu.Unlock()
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
func (s *Service) receiveMailboxEnvelope(env []byte) {
	plain, version, err := s.mbxKeys.Open(env)
	if err != nil {
		return
	}
	if version == 2 && s.mbxAdvert == nil {
		return // the classical-only stand-in cannot read version 2
	}
	var p mbxPayload
	if json.Unmarshal(plain, &p) != nil || len(p.GroupID) == 0 {
		return
	}
	s.receiveCiphertextVia(p.GroupID, p.CT, &mbxLane{version: version, advert: p.Q, env: env})
}

// admitMailbox is the downgrade gate, run after MLS decrypted a mailbox
// message and authenticated its sender. False means refused: the envelope and
// its message are kept in the store and logged.
func (s *Service) admitMailbox(groupID, senderCred, plaintext []byte, lane *mbxLane) bool {
	if s.mbxAdvert == nil {
		return true
	}
	account, device := accountFingerprintOf(senderCred), mailboxKeyOf(senderCred)
	var carried *mbxseal.Advert
	if len(lane.advert) > 0 {
		if a, err := mbxseal.ParseAdvert(lane.advert); err == nil &&
			identity.FingerprintOf(a.Account) == account && bytes.Equal(a.Device, device) {
			carried = a
			s.pinMailboxAdvert(account, a)
		}
	}
	if lane.version == 2 {
		return true
	}
	var reason string
	switch pin := s.mbxPin(account, device); {
	case s.mbxRequirePQ.Load():
		reason = "classical envelope; require_pq is on"
	case pin != nil && (carried == nil || !sameKeys(carried.Pub, pin.Pub)):
		reason = "classical envelope from a device pinned to hybrid envelopes"
	default:
		return true
	}
	if err := s.store.KeepRefusedEnvelope(store.RefusedEnvelope{
		Device: device, Account: account, GroupID: groupID,
		Envelope: lane.env, Plaintext: plaintext, Reason: reason,
	}); err != nil {
		log.Printf("concord/app: mailbox: refused an envelope from %s (%s) and could not keep it: %v", account, reason, err)
		return false
	}
	log.Printf("concord/app: mailbox: refused an envelope from %s (%s); kept", account, reason)
	return false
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

// MailboxRefused lists the mailbox envelopes refused by policy, with the
// messages they carried.
func (s *Service) MailboxRefused() ([]store.RefusedEnvelope, error) {
	return s.store.RefusedEnvelopes()
}
