package app

import (
	"encoding/json"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// unsignedrule.go: what an unsigned row may claim on the catch-up lane.
//
// The live lane takes nothing unsigned from an account it has seen sign
// (deliverMessage). The catch-up lane kept every unsigned row under whatever
// sender it named, marked, because "no signature" is also the whole history
// of a guild from before signatures. Between the two a member could serve
// anybody an unsigned row under the owner's key, dated now: it was drawn as
// the owner's with a mark, it notified as a new message, and a script bot
// took it as the owner's word (review §40, N3).
//
// What tells the forgery from the history is when the account began to sign.
// Every build since 0.58 signs every message it sends, so an account's
// unsigned messages all come before its first signed one. The rule:
//
//   - An unsigned row, served by somebody other than its author's account,
//     that names an account known to sign and is dated at or after the
//     earliest message that account is known to have signed, is refused.
//
//   - An unsigned row dated before that, or naming an account never known to
//     sign, is history as before: stored and marked. It is never news
//     (sync.go), addresses nobody (mentions.go) and is in no inbox
//     (store.InboxCandidates), so a date the serving member chose buys
//     nothing but a marked line in the past.
//
//   - A row its author's own account serves is untouched (recordsig.go):
//     MLS proves the payload is theirs.
//
// "Known to sign" is kept as one time per account, the Sent of the earliest
// message proven signed by it: a live frame, or a row in a catch-up payload
// whose signature verified. Sent is inside the signature, so only the account
// can move its own floor. No signature is checked for this that was not
// checked already.

// maxSignedFrom bounds the floors kept. They are taken only for accounts seen
// live or in a guild's group, so the bound is a guard, not a working limit.
const maxSignedFrom = 16384

// sentNano is a message's Sent as UnixNano, when it is a time UnixNano can
// hold and a chat could have been written at.
func sentNano(t time.Time) (int64, bool) {
	if y := t.Year(); y < 2000 || y > 2200 {
		return 0, false
	}
	return t.UnixNano(), true
}

// syncedSigners is what one catch-up payload's signed rows prove: per account
// key, the earliest Sent among the rows whose signature verified.
type syncedSigners struct {
	from    map[string]int64 // string(account key) -> UnixNano
	members map[string]bool  // string(account key), read once when first asked
	looked  bool
}

// saw takes a row messageAttestationFrom kept. A row that still carries a
// signature there had it verified; a tombstone carries none.
func (g *syncedSigners) saw(m domain.Message) {
	if len(m.Sig) == 0 || m.Unverified {
		return
	}
	at, ok := sentNano(m.Sent)
	if !ok {
		return
	}
	if g.from == nil {
		g.from = map[string]int64{}
	}
	k := string(m.Sender)
	if cur, held := g.from[k]; !held || at < cur {
		g.from[k] = at
	}
}

// member reports whether the account key is in the guild's group now.
func (g *syncedSigners) member(s *Service, guildID string, sender []byte) bool {
	if !g.looked {
		g.looked = true
		g.members = map[string]bool{}
		if creds, err := s.GuildMembers(guildID); err == nil {
			for _, c := range creds {
				g.members[string(accountKeyOf(c))] = true
			}
		}
	}
	return g.members[string(sender)]
}

// noteSignedAt records that fpr signed a message sent at the given time.
func (s *Service) noteSignedAt(fpr string, sent time.Time) {
	if at, ok := sentNano(sent); ok {
		s.noteSignedFrom(map[string]int64{fpr: at})
	}
}

// noteSignedFrom lowers the floor of each account to the time given, and
// writes the setting once if any moved.
func (s *Service) noteSignedFrom(at map[string]int64) {
	if len(at) == 0 {
		return
	}
	st := s.seatsState()
	st.mu.Lock()
	moved := false
	for fpr, t := range at {
		cur, held := st.signedFrom[fpr]
		if held && cur <= t {
			continue
		}
		if !held && len(st.signedFrom) >= maxSignedFrom {
			continue
		}
		st.signedFrom[fpr] = t
		moved = true
	}
	var b []byte
	if moved {
		b, _ = json.Marshal(st.signedFrom)
	}
	st.mu.Unlock()
	if moved && s.store != nil {
		_ = s.store.SetSetting(signedFromSetting, string(b))
	}
}

// noteSyncedSigners keeps what a payload's signed rows proved, for the
// accounts that are members of the guild or were seen signing live. A key
// nobody here knows can sign rows too, and a floor for each would be a table
// any member could grow.
func (s *Service) noteSyncedSigners(guildID string, g *syncedSigners) {
	if len(g.from) == 0 {
		return
	}
	st := s.seatsState()
	at := map[string]int64{}
	for k, t := range g.from {
		fpr := accountFingerprintOf([]byte(k))
		st.mu.Lock()
		cur, held := st.signedFrom[fpr]
		seen := st.signers[fpr]
		st.mu.Unlock()
		if held && cur <= t {
			continue
		}
		if held || seen || g.member(s, guildID, []byte(k)) {
			at[fpr] = t
		}
	}
	s.noteSignedFrom(at)
}

// signedSince reports the time from which the account is known to sign.
//
// An account seen signing by a build that kept no time, or a member whose
// signed rows this device took before it kept one, is looked up once in the
// rows held: the earliest it signed. One seen signing live with no signed row
// left here (retention took them) signs from now.
func (s *Service) signedSince(guildID string, sender []byte, g *syncedSigners) (int64, bool) {
	fpr := accountFingerprintOf(sender)
	st := s.seatsState()
	st.mu.Lock()
	at, held := st.signedFrom[fpr]
	seen, looked := st.signers[fpr], st.signedLooked[fpr]
	st.mu.Unlock()
	if held {
		return at, true
	}
	if looked || s.store == nil || !(seen || g.member(s, guildID, sender)) {
		return 0, false
	}
	first, ok, err := s.store.FirstSignedSent(sender)
	if err != nil {
		return 0, false
	}
	if !ok && seen {
		first, ok = time.Now().UnixNano(), true
	}
	st.mu.Lock()
	if len(st.signedLooked) < maxSignedFrom {
		st.signedLooked[fpr] = true
	}
	st.mu.Unlock()
	if !ok {
		return 0, false
	}
	s.noteSignedFrom(map[string]int64{fpr: first})
	return first, true
}

// unsignedSinceSigning reports whether m, an unsigned row another member
// served, is dated at or after the time its named account began to sign. A
// date that is no date cannot be before anything.
func (s *Service) unsignedSinceSigning(guildID string, m domain.Message, g *syncedSigners) bool {
	floor, ok := s.signedSince(guildID, m.Sender, g)
	if !ok {
		return false
	}
	at, ok := sentNano(m.Sent)
	return !ok || at >= floor
}
