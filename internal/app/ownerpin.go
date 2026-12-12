package app

import (
	"log"
	"sort"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/store"
)

// ownerpin.go keeps the ownership chain this device has seen from being
// rewritten (review O2), and has a new owner sign the access records of the
// reign before theirs again (review O1).
//
// Seq is a field its signer picks. A former owner can therefore sign a
// handover dated before the one that removed them, naming someone else, and a
// fold that meets both takes the earlier: the guild goes to the former owner's
// choice. The live path already refuses an op older than its signer's newest
// (ingestGovOps); a sync backfill cannot, because old ops arriving late is
// what a backfill is. So every handover is pinned the first time this device
// folds it, and an ownership or access op by the same signer that would sort
// before a pinned handover is refused, whichever path it came by, and the
// guild says so. A device that meets both ops at once (a new joiner) still
// takes the earlier one; nothing short of ops naming the log head they were
// built on closes that (docs/DESIGN.md).

// pinRefused are the op types a signer may not date before their own pinned
// handover: the ownership chain, and the access ops (held across the cut
// anyway; refusing them keeps a former owner's late grab out of what the new
// owner re-signs).
var pinRefused = map[string]bool{
	"transfer_owner": true, "set_heir": true, "claim_heir": true,
	"channel_access": true, "bot_mark": true, "thread_bind": true, "thread_unbind": true,
}

// loadOwnerPinsLocked reads the pins once. Caller holds s.mu (write).
func (s *Service) loadOwnerPinsLocked() {
	if s.ownerPins != nil {
		return
	}
	s.ownerPins = map[string][]store.OwnerPin{}
	s.ownerConflicts = map[string]int64{}
	if s.store == nil {
		return
	}
	if ps, err := s.store.OwnerPins(); err == nil {
		for _, p := range ps {
			s.ownerPins[p.GuildID] = append(s.ownerPins[p.GuildID], p)
		}
	}
	if cs, err := s.store.OwnerConflicts(); err == nil {
		s.ownerConflicts = cs
	}
}

// pinHandoversLocked pins each handover the fold applied that is not pinned
// yet. Caller holds s.mu (write).
func (s *Service) pinHandoversLocked(guildID string, st GuildState) {
	if len(st.handovers) == 0 {
		return
	}
	s.loadOwnerPinsLocked()
	for _, o := range st.handovers {
		h := o.hash()
		pinned := false
		for _, p := range s.ownerPins[guildID] {
			if p.Hash == h {
				pinned = true
				break
			}
		}
		if pinned {
			continue
		}
		p := store.OwnerPin{GuildID: guildID, Hash: h, Signer: o.signerFpr(), Seq: o.Seq, Time: o.Time}
		s.ownerPins[guildID] = append(s.ownerPins[guildID], p)
		if s.store != nil {
			_ = s.store.PinOwnerOp(p)
		}
	}
}

// rewritesPinLocked reports whether o is an ownership or access op by a
// signer with a pinned handover that o would sort before. Caller holds s.mu
// (write).
func (s *Service) rewritesPinLocked(guildID string, o govOp) bool {
	if !pinRefused[o.Type] {
		return false
	}
	s.loadOwnerPinsLocked()
	pins := s.ownerPins[guildID]
	if len(pins) == 0 {
		return false
	}
	signer, h := o.signerFpr(), o.hash()
	for _, p := range pins {
		if p.Signer != signer || p.Hash == h {
			continue
		}
		before := o.Seq < p.Seq ||
			o.Seq == p.Seq && (o.Time < p.Time || o.Time == p.Time && h < p.Hash)
		if before {
			return true
		}
	}
	return false
}

// noteOwnerConflict records and reports a refused rewrite.
func (s *Service) noteOwnerConflict(guildID string) {
	now := time.Now().Unix()
	s.mu.Lock()
	s.loadOwnerPinsLocked()
	s.ownerConflicts[guildID] = now
	s.mu.Unlock()
	if s.store != nil {
		_ = s.store.NoteOwnerConflict(guildID, now)
	}
	log.Printf("concord/app: guild %s: refused a governance op dated before its signer handed the guild on", guildID)
	s.emitGuildUpdate()
}

// OwnerConflict reports when this device last refused a rewrite of the
// guild's ownership chain (unix seconds), 0 for never.
func (s *Service) OwnerConflict(guildID string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadOwnerPinsLocked()
	return s.ownerConflicts[guildID]
}

// forgetOwnerPins drops a guild's pins when the guild is left.
func (s *Service) forgetOwnerPins(guildID string) {
	s.mu.Lock()
	s.loadOwnerPinsLocked()
	delete(s.ownerPins, guildID)
	delete(s.ownerConflicts, guildID)
	s.mu.Unlock()
	if s.store != nil {
		_ = s.store.DeleteGuildOwnerPins(guildID)
	}
}

// accessFoldable reports whether a guild's channel access is honoured: its
// owner is pinned by its group id (review L1). A guild from before the founder
// scheme takes its owner from a record anyone could have sent, so an access op
// in it proves nothing. Caller holds s.mu.
func accessFoldable(g *domain.Guild) bool {
	return g != nil && g.Kind == "" && domain.IsFounderGroupID(g.GroupID)
}

// maybeResign has a new owner sign again what the reign before theirs left
// held (review O1): every access record and bot decision. Until it does, a
// held channel is closed to all but the owner and a held mark still counts.
func (s *Service) maybeResign(guildID string) {
	if !chanAccessEnabled {
		return
	}
	self := s.id.Fingerprint()
	s.mu.RLock()
	st, ok := s.govState[guildID]
	if !ok || s.ownerUnverified[guildID] || st.owner != self || len(st.Held)+len(st.HeldBots) == 0 {
		s.mu.RUnlock()
		return
	}
	chans := make([]string, 0, len(st.Held))
	for c := range st.Held {
		chans = append(chans, c)
	}
	acls := make(map[string]ChanACL, len(chans))
	for _, c := range chans {
		acls[c] = st.Held[c]
	}
	bots := make(map[string]bool, len(st.HeldBots))
	for f, b := range st.HeldBots {
		bots[f] = b
	}
	s.mu.RUnlock()
	s.botMarkMu.Lock()
	if s.resigning == nil {
		s.resigning = map[string]bool{}
	}
	if s.resigning[guildID] {
		s.botMarkMu.Unlock()
		return
	}
	s.resigning[guildID] = true
	s.botMarkMu.Unlock()
	sort.Strings(chans)
	fprs := make([]string, 0, len(bots))
	for f := range bots {
		fprs = append(fprs, f)
	}
	sort.Strings(fprs)
	go func() {
		defer func() {
			s.botMarkMu.Lock()
			delete(s.resigning, guildID)
			s.botMarkMu.Unlock()
		}()
		for _, c := range chans {
			if err := s.issueChannelAccess(guildID, c, acls[c].encode()); err != nil {
				log.Printf("concord/app: guild %s: re-signing channel access: %v", guildID, err)
				return
			}
		}
		for _, f := range fprs {
			if err := s.issueGovOp(guildID, govOp{Type: "bot_mark", Target: f, Add: bots[f], Color: guildBinding(guildID)}); err != nil {
				log.Printf("concord/app: guild %s: re-signing bot marks: %v", guildID, err)
				return
			}
		}
	}()
}
