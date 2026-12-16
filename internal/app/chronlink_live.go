package app

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
)

// A link on live rows (docs/DISCORD-BRIDGE.md 8.5 and 15.3).
//
// An archive link is the member's consent to be shown as an author of the
// past. What that Discord account posts through the mirror from now on is
// more, so the link reaches a mirrored row only with a record of its own:
// the member's signature over the evidence and on/off, kept as a look record
// is (highest n wins, false wins a tie), stored beside the look under
// "live:<kind>". Without it a mirrored row of a linked author is still drawn
// as that author, with no link mark and no current look.

const (
	linkLiveDomain = "concord-bridge-link-live/v1"
	liveKindPrefix = "live:"
)

// liveSigningBytes: domain, guild id, network, evidence kind, evidence id,
// account pubkey, on as one byte, n as eight bytes big-endian, each
// length-prefixed.
func liveSigningBytes(guildID string, key []byte, kind string, evidence []byte, on bool, n uint64) []byte {
	b := byte(0)
	if on {
		b = 1
	}
	var nb [8]byte
	binary.BigEndian.PutUint64(nb[:], n)
	return lpString([]byte(linkLiveDomain), []byte(guildID), []byte("discord"), []byte(kind), evidence, key, []byte{b}, nb[:])
}

// liveDrawn says whether a mirrored row of the author the link l is for is
// drawn as linked: the entry valid and not in conflict, the evidence
// confirmed, the member seated, and the member's live record on.
func (s *Service) liveDrawn(guildID string, v linkView, l resolvedLink, looks lookIndex) bool {
	if cur, ok := v.Links[l.Author]; !ok || cur.KeyFpr != l.KeyFpr || v.Conflicts[l.Author] {
		return false
	}
	if !evidenceConfirmed(l.Evidence) {
		return false
	}
	if !looks[l.KeyFpr+"|"+liveKindPrefix+l.Evidence.Kind+"|"+l.Evidence.ID] {
		return false
	}
	return s.linkSeated(guildID, l.KeyFpr)
}

// ChronicleLinkSetLive records the viewer's choice for the author linked to
// them: whether what their Discord account posts through the mirror is shown
// as linked to them.
func (s *Service) ChronicleLinkSetLive(guildID string, author int, on bool) error {
	if err := s.mintBarred(guildID); err != nil {
		return err
	}
	v := s.guildLinkView(guildID)
	l, ok := v.Links[author]
	if !ok {
		return fmt.Errorf("app: that author has no link")
	}
	if l.KeyFpr != s.id.Fingerprint() {
		return fmt.Errorf("app: only the member linked to this author can choose this")
	}
	return s.signLive(guildID, l.Evidence.Kind, l.Evidence.ID, on)
}

func (s *Service) signLive(guildID, kind, evidence string, on bool) error {
	self := s.id.Fingerprint()
	n := s.lookN(guildID)
	if cur, ok := s.store.LinkLook(guildID, self, liveKindPrefix+kind, evidence); ok && cur.N > n {
		n = cur.N
	}
	if n >= math.MaxInt64 {
		return fmt.Errorf("app: the choice cannot be counted further")
	}
	n++
	rec := linkLook{V: linkVersion, Guild: guildID, Key: s.id.PublicKey(), Kind: kind, Evidence: evidence, Look: on, N: n, Live: true}
	rec.Sig = s.id.Sign(rec.signingBytes())
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if !s.ingestLinkLook(guildID, raw) {
		return fmt.Errorf("app: the choice could not be stored")
	}
	s.publishLinkRecord(guildID, "link_look", raw)
	s.emitGuildUpdate()
	return nil
}

// The claim sheet's box (15.3): the member's wish, held on their own device
// until the link exists, since a live record must name evidence the table
// holds.
func liveIntentKey(guildID, claimID string) string {
	return "chronlink_live_intent/" + guildID + "/" + claimID
}

// ChronicleLinkLiveIntent keeps the viewer's choice for one of their own
// pending claims, to be signed once the owner confirms it.
func (s *Service) ChronicleLinkLiveIntent(guildID, claimID string, on bool) error {
	if !hex32Re.MatchString(claimID) {
		return fmt.Errorf("app: no such claim")
	}
	mine := false
	for _, c := range s.ownClaimLog(guildID) {
		if c.ID == claimID {
			mine = true
		}
	}
	if !mine {
		return fmt.Errorf("app: no such claim of yours")
	}
	v := "0"
	if on {
		v = "1"
	}
	if err := s.store.SetSetting(liveIntentKey(guildID, claimID), v); err != nil {
		return err
	}
	s.flushLiveIntents(guildID)
	return nil
}

// flushLiveIntents signs the live record for each of the viewer's links
// whose claim carried the wish, once, when the link first appears.
func (s *Service) flushLiveIntents(guildID string) {
	self := s.id.Fingerprint()
	v := s.guildLinkView(guildID)
	for _, l := range v.Links {
		if l.KeyFpr != self || l.Evidence.Kind != evHand {
			continue
		}
		key := liveIntentKey(guildID, l.Evidence.ID)
		want, err := s.store.GetSetting(key)
		if err != nil || want == "" {
			continue
		}
		if _, held := s.store.LinkLook(guildID, self, liveKindPrefix+evHand, l.Evidence.ID); !held {
			if s.signLive(guildID, evHand, l.Evidence.ID, want == "1") != nil {
				continue
			}
		}
		_ = s.store.SetSetting(key, "")
	}
}

// liveOn is the viewer's own live choice for a link, for their card.
func liveOn(looks lookIndex, l resolvedLink) bool {
	return looks[l.KeyFpr+"|"+liveKindPrefix+l.Evidence.Kind+"|"+l.Evidence.ID]
}
