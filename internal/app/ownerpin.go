package app

import (
	"fmt"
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
// guild says so. Pins are made only once the device's log is caught up
// (pinHandoversLocked); pins already stored keep refusing after a restart,
// since they were made on a caught-up log. A device that meets both ops at
// once before it is caught up (a new joiner) still takes the earlier one;
// nothing short of ops naming the log head they were built on closes that
// (docs/DESIGN.md).

// pinRefused are the op types a signer may not date before their own pinned
// handover: the ownership chain. Access ops are not refused: they are held
// across the cut anyway, every member must hold the same ones for the new
// owner to see what they hold closed, and nothing the new owner did not
// already hold is signed without asking (maybeResign).
var pinRefused = map[string]bool{
	"transfer_owner": true, "set_heir": true, "claim_heir": true,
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
// yet, once this guild's log is caught up on this device (review F1): a
// device that joined or started a moment ago may hold a handover a former
// owner sent it while the real, earlier one is still on its way, and pinning
// that would refuse the real one for good. Until the first governance sync
// round completes, handovers fold provisionally and the round re-judges them.
// Caller holds s.mu (write).
func (s *Service) pinHandoversLocked(guildID string, st GuildState) {
	if len(st.handovers) == 0 || !s.govCaughtUp[guildID] {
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

// markGovCaughtUp records that a governance sync round for the guild has
// completed on this device since it joined or started, and pins the
// handovers its fold now holds.
func (s *Service) markGovCaughtUp(guildID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.govCaughtUp[guildID] {
		return
	}
	if s.govCaughtUp == nil {
		s.govCaughtUp = map[string]bool{}
	}
	s.govCaughtUp[guildID] = true
	if st, ok := s.govState[guildID]; ok && !s.ownerUnverified[guildID] {
		s.pinHandoversLocked(guildID, st)
	}
}

// firstRefusalLocked reports whether this refused op has not been refused
// before, so the conflict is raised once per op rather than on every sync
// that carries it again (review F2). Caller holds s.mu (write).
func (s *Service) firstRefusalLocked(guildID, hash string) bool {
	if s.refusedOps == nil {
		s.refusedOps = map[string]map[string]bool{}
	}
	m := s.refusedOps[guildID]
	if m == nil {
		m = map[string]bool{}
		s.refusedOps[guildID] = m
	}
	if m[hash] {
		return false
	}
	if len(m) >= 4096 {
		return false // a flood of rewrites: the first ones already said so
	}
	m[hash] = true
	return true
}

// noteOwnerConflict records and reports a refused rewrite.
func (s *Service) noteOwnerConflict(guildID string) {
	now := time.Now().Unix()
	s.mu.Lock()
	s.loadOwnerPinsLocked()
	s.ownerConflicts[guildID] = now
	s.ownerConflictN++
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

// heldSnapshot is what a device held just before it folded the handover that
// made it owner: each channel's record (encoded) and each bot decision. Only
// a held item equal to what is in it is re-signed without asking (review F3):
// anything else arrived with or after the handover, and the owner looks first.
type heldSnapshot struct {
	chans map[string]string
	bots  map[string]bool
}

// snapshotBeforeHandover is heldSnapshot of a fold.
func snapshotBeforeHandover(prev GuildState) heldSnapshot {
	sn := heldSnapshot{chans: map[string]string{}, bots: map[string]bool{}}
	for c, a := range prev.Held {
		sn.chans[c] = a.encode()
	}
	for c, a := range prev.ChanAccess {
		sn.chans[c] = a.encode()
	}
	for f, b := range prev.HeldBots {
		sn.bots[f] = b
	}
	for f := range prev.BotDecided {
		sn.bots[f] = prev.Bots[f]
	}
	return sn
}

// noteHandoverLocked keeps the snapshot when this device's fold first makes
// it owner, and drops it when it is not. Caller holds s.mu (write).
func (s *Service) noteHandoverLocked(guildID string, prev GuildState, hadPrev bool, st GuildState) {
	self := ""
	if s.id != nil {
		self = s.id.Fingerprint()
	}
	if self == "" || st.owner != self || s.ownerUnverified[guildID] {
		delete(s.preHandover, guildID)
		return
	}
	if hadPrev && prev.owner != self && prev.owner != "" {
		if s.preHandover == nil {
			s.preHandover = map[string]heldSnapshot{}
		}
		s.preHandover[guildID] = snapshotBeforeHandover(prev)
	}
}

// resignItem is one held record or mark to sign again, with the value it
// must still have when signed.
type resignItem struct {
	channel, acl string // a channel record (acl encoded), or
	bot          string // a bot decision
	marked       bool
}

// heldItemsLocked lists what is held now; auto, only what the snapshot taken
// at the handover also holds with the same value. Caller holds s.mu.
func (s *Service) heldItemsLocked(guildID string, auto bool) []resignItem {
	st := s.govState[guildID]
	sn, have := s.preHandover[guildID]
	if auto && !have {
		return nil
	}
	var out []resignItem
	for c, a := range st.Held {
		enc := a.encode()
		if auto && sn.chans[c] != enc {
			continue
		}
		out = append(out, resignItem{channel: c, acl: enc})
	}
	for f, b := range st.HeldBots {
		if v, ok := sn.bots[f]; auto && (!ok || v != b) {
			continue
		}
		out = append(out, resignItem{bot: f, marked: b})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].channel+"\x00"+out[i].bot < out[j].channel+"\x00"+out[j].bot
	})
	return out
}

// maybeResign has a new owner sign again what the reign before theirs left
// held (review O1), but on its own only what this device already held when
// it folded the handover (review F3); the rest waits for the owner
// (ConfirmHeld). It runs whatever the flag says (review F4): records exist
// only because some build issued them, and a new owner without the flag must
// not be left with channels closed to everyone else.
func (s *Service) maybeResign(guildID string) {
	if s.id == nil {
		return
	}
	self := s.id.Fingerprint()
	s.mu.RLock()
	st, ok := s.govState[guildID]
	var items []resignItem
	if ok && !s.ownerUnverified[guildID] && st.owner == self && len(st.Held)+len(st.HeldBots) > 0 {
		items = s.heldItemsLocked(guildID, true)
	}
	s.mu.RUnlock()
	if len(items) == 0 {
		return
	}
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
	go func() {
		defer func() {
			s.botMarkMu.Lock()
			delete(s.resigning, guildID)
			s.botMarkMu.Unlock()
		}()
		if _, err := s.resignHeld(guildID, items); err != nil {
			log.Printf("concord/app: guild %s: re-signing held access: %v", guildID, err)
		}
	}()
}

// resignHeld signs each item again if, read under the lock just before its
// op is signed, it is still held with the same value and this device still
// owns the guild (review F4: what changed meanwhile is not signed blind). It
// reports how many ops it issued.
func (s *Service) resignHeld(guildID string, items []resignItem) (int, error) {
	self := s.id.Fingerprint()
	n := 0
	for _, it := range items {
		s.mu.RLock()
		st := s.govState[guildID]
		still := st.owner == self && !s.ownerUnverified[guildID]
		if it.bot == "" {
			a, held := st.Held[it.channel]
			still = still && held && a.encode() == it.acl
		} else {
			b, held := st.HeldBots[it.bot]
			still = still && held && b == it.marked
		}
		s.mu.RUnlock()
		if !still {
			continue
		}
		var err error
		if it.bot == "" {
			err = s.issueChannelAccess(guildID, it.channel, it.acl)
		} else {
			err = s.issueGovOp(guildID, govOp{Type: "bot_mark", Target: it.bot, Add: it.marked, Color: guildBinding(guildID)})
		}
		if err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// HeldChannel is one channel whose record an earlier owner set and the
// current owner has not signed again.
type HeldChannel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Rule string `json:"rule"` // the record, in words
}

// HeldAccess is what the owner is asked to confirm: every held channel this
// device's log knows of (the same log every member folds, so the channels
// other members hold closed), and the held bot decisions.
type HeldAccess struct {
	Channels []HeldChannel `json:"channels"`
	Bots     int           `json:"bots"`
}

// HeldAccessOf lists what is held in a guild, for its owner.
func (s *Service) HeldAccessOf(guildID string) HeldAccess {
	out := HeldAccess{Channels: []HeldChannel{}}
	s.mu.RLock()
	st := s.govState[guildID]
	roleNames := make(map[string]string, len(st.Roles))
	for id, r := range st.Roles {
		roleNames[id] = r.Name
	}
	held := make(map[string]ChanACL, len(st.Held))
	for c, a := range st.Held {
		held[c] = a
	}
	out.Bots = len(st.HeldBots)
	s.mu.RUnlock()
	for c, a := range held {
		name := s.channelByID(guildID, c).Name
		out.Channels = append(out.Channels, HeldChannel{ID: c, Name: name, Rule: s.describeChanACL(guildID, a.encode(), roleNames)})
	}
	sort.Slice(out.Channels, func(i, j int) bool { return out.Channels[i].ID < out.Channels[j].ID })
	return out
}

// ConfirmHeld is the owner signing held records again after looking at them:
// one channel's, or with channelID "" every held record and bot decision.
func (s *Service) ConfirmHeld(guildID, channelID string) (int, error) {
	if s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return 0, fmt.Errorf("app: only the guild's owner can confirm these")
	}
	s.mu.RLock()
	items := s.heldItemsLocked(guildID, false)
	s.mu.RUnlock()
	if channelID != "" {
		var one []resignItem
		for _, it := range items {
			if it.channel == channelID {
				one = append(one, it)
			}
		}
		items = one
	}
	return s.resignHeld(guildID, items)
}
