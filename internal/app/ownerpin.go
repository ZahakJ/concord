package app

import (
	"errors"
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
// folds it, and an ownership op by the same signer that would sort before a
// pinned handover is refused, whichever path it came by, and the guild says
// so.
//
// The signer of a claim is the heir, not the owner it removes, so a pin keyed
// on the signer alone left the dethroned owner free to sign, after the claim,
// a ban of the heir or a revocation dated before it: the fold then voids the
// claim, on the live path (his own Seq was never above the claim's) and on
// sync alike. So a pin also names the owner its handover dethroned (for a
// transfer, the signer itself), and that account's authority ops dated before
// the pin are refused the same way (dethronedExempt lists what is not). The
// cost is the one transfer pins already had: a ban the old owner really did
// sign just before the claim, reaching a device only after it pinned the
// claim, is refused there and taken on a device that met it first. Which side
// a device lands on is fixed by what it had folded when the claim was pinned,
// the refusing side raises the ownership conflict, and neither side changes
// its mind on a later sync (docs/DESIGN.md). Pins are made only once the device's log is caught up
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

// dethronedExempt are the op types the owner a pinned handover dethroned may
// still date before it; every other type is refused from him there. Access
// ops are held across the cut (cutReign) and the new owner reviews the late
// ones (review G2), and every member must hold the same ones; post_meta on
// one's own post needs no authority.
var dethronedExempt = map[string]bool{
	"post_meta": true, "channel_access": true, "bot_mark": true,
	"thread_bind": true, "thread_unbind": true, "bot_access": true,
}

// handover is a transfer_owner or claim_heir the fold applied, and the owner
// it dethroned.
type handover struct {
	op   govOp
	from string
}

// sortsBefore reports whether op o (hash h) folds before the pinned handover
// p, in canonicalOps order.
func sortsBefore(o govOp, h string, p store.OwnerPin) bool {
	return o.Seq < p.Seq ||
		o.Seq == p.Seq && (o.Time < p.Time || o.Time == p.Time && h < p.Hash)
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
	if len(st.handovers) == 0 {
		return
	}
	s.loadOwnerPinsLocked()
	for _, ho := range st.handovers {
		h := ho.op.hash()
		pinned := false
		for i, p := range s.ownerPins[guildID] {
			if p.Hash == h {
				pinned = true
				// A pin stored before the dethroned column: the fold applies
				// its handover, so it names the owner exactly.
				if p.Dethroned == "" && ho.from != "" {
					s.ownerPins[guildID][i].Dethroned = ho.from
					if s.store != nil {
						_ = s.store.SetOwnerPinDethroned(guildID, h, ho.from)
					}
				}
				break
			}
		}
		if pinned || !s.govCaughtUp[guildID] {
			continue
		}
		o := ho.op
		p := store.OwnerPin{GuildID: guildID, Hash: h, Signer: o.signerFpr(), Seq: o.Seq, Time: o.Time, Dethroned: ho.from}
		s.ownerPins[guildID] = append(s.ownerPins[guildID], p)
		if s.store != nil {
			_ = s.store.PinOwnerOp(p)
		}
	}
}

// backfillDethronedLocked names the dethroned owner of each pin stored before
// the column whose handover the fold does not apply (pinHandoversLocked named
// the rest), and repairs a log that took a rewrite of a pinned claim before
// this build refused it. It reports whether it changed the log, so the caller
// folds again. Caller holds s.mu (write).
//
// A pinned claim was applied when it was pinned. An op by the owner who named
// the heir, dated after his last naming of the heir and before the claim, that
// is a transfer, another set_heir, or a ban of the heir, voids the claim
// wherever it folds (a ban the owner lifted again before the claim aside, and
// dropping that one changes nothing but the roles the heir kept); so those
// came after the pin, and they are exactly what this build refuses at ingest.
// They are dropped from the log, and the guild raises the ownership conflict,
// since the owner changes here: an older build may equally have settled on
// the old owner after an honest revocation that raced the claim. A claim voided some other way (a ban dated before the
// naming, say) is not guessed at: the guild raises the ownership conflict.
// A transfer pin's rewrites are other authority ops (roles, bans) that do not
// void it and cannot be told from honest ones after the fact; they stay.
func (s *Service) backfillDethronedLocked(guildID string) bool {
	s.loadOwnerPinsLocked()
	pins := s.ownerPins[guildID]
	var todo []int
	for i, p := range pins {
		if p.Dethroned == "" {
			todo = append(todo, i)
		}
	}
	if len(todo) == 0 {
		return false
	}
	g := s.guilds[guildID]
	ops := s.govOps[guildID]
	byHash := make(map[string]govOp, len(ops))
	for _, o := range ops {
		byHash[o.hash()] = o
	}
	changed := false
	for _, i := range todo {
		p := pins[i]
		d := store.DethronedUnknown
		o, held := byHash[p.Hash]
		switch {
		case !held:
		case o.Type == "transfer_owner":
			d = p.Signer // only the reigning owner's transfer applies
		case o.Type == "claim_heir":
			if named, drop := s.legacyClaimRepairLocked(guildID, g, o, p); named != "" {
				d = named
				if len(drop) > 0 {
					s.dropGovOpsLocked(guildID, drop, nil)
					// The owner changes here: say so, as for a refusal.
					s.raiseConflictLocked(guildID)
					changed = true
					log.Printf("concord/app: guild %s: dropped %d governance ops dated before a pinned handover by the owner it replaced", guildID, len(drop))
				}
			}
		}
		pins[i].Dethroned = d
		if s.store != nil {
			_ = s.store.SetOwnerPinDethroned(guildID, p.Hash, d)
		}
	}
	return changed
}

// legacyClaimRepairLocked names the owner a pinned claim dethroned, from a
// log in which the claim no longer applies, and lists the ops to drop for it
// to apply again (see backfillDethronedLocked). With nothing it can name or
// drop that brings the claim back, it raises the conflict. Caller holds s.mu
// (write).
func (s *Service) legacyClaimRepairLocked(guildID string, g *domain.Guild, claim govOp, p store.OwnerPin) (string, []string) {
	if g == nil {
		return "", nil
	}
	heir := claim.signerFpr()
	ops := s.govOps[guildID]
	_, verdicts := replayGuildFold(guildID, accessFoldable(g), s.foldAnchorLocked(g), ops, true, s.govSigs.verify)
	// The naming: the latest set_heir for this heir dated before the claim,
	// preferring one the fold applied over one it merely verified.
	var naming *govOp
	namingApplied := false
	for _, o := range canonicalOps(ops) {
		h := o.hash()
		if !sortsBefore(o, h, p) {
			break
		}
		if o.Type != "set_heir" || o.Target != heir {
			continue
		}
		v := verdicts[h]
		if !v.Verified || namingApplied && !v.Applied {
			continue
		}
		oc := o
		naming, namingApplied = &oc, v.Applied
	}
	if naming == nil {
		s.raiseConflictLocked(guildID)
		return "", nil
	}
	from := naming.signerFpr()
	nh := naming.hash()
	var drop []string
	keep := make([]govOp, 0, len(ops))
	for _, o := range ops {
		h := o.hash()
		voids := o.Type == "transfer_owner" || o.Type == "set_heir" && o.Target != heir || o.Type == "ban" && o.Target == heir
		pn := store.OwnerPin{Seq: naming.Seq, Time: naming.Time, Hash: nh}
		if voids && o.signerFpr() == from && sortsBefore(o, h, p) && !sortsBefore(o, h, pn) && h != nh {
			drop = append(drop, h)
			continue
		}
		keep = append(keep, o)
	}
	if len(drop) > 0 {
		st, _ := replayGuildFold(guildID, accessFoldable(g), s.foldAnchorLocked(g), keep, false, s.govSigs.verify)
		for _, ho := range st.handovers {
			if ho.op.hash() == p.Hash {
				return from, drop
			}
		}
	}
	s.raiseConflictLocked(guildID)
	return from, nil
}

// dropGovOpsLocked takes ops out of a guild's log, in memory, and on disk
// for those named in stored (ops recorded but not yet saved are in mem only).
// Caller holds s.mu (write).
func (s *Service) dropGovOpsLocked(guildID string, stored []string, mem map[string]bool) {
	gone := make(map[string]bool, len(stored)+len(mem))
	for h := range mem {
		gone[h] = true
	}
	for _, h := range stored {
		gone[h] = true
		if s.store != nil {
			_ = s.store.DeleteGuildOp(guildID, h)
		}
	}
	for h := range gone {
		delete(s.govHashes[guildID], h)
	}
	kept := s.govOps[guildID][:0:0]
	for _, o := range s.govOps[guildID] {
		if !gone[o.hash()] {
			kept = append(kept, o)
		}
	}
	s.govOps[guildID] = kept
}

// breaksPinsLocked is the state-based half of the pin guard (the signer-
// based half is rewritesPinLocked): of news, just recorded in the log, the
// ops without which every pinned handover the current fold applies would
// still apply. Any signer can void a claim by dating an op before it (a
// moderator's ban of the heir, say), not only the owner it dethroned, so
// what is checked is the outcome: a pinned handover that applied must still
// apply. Only ops dated before such a pin can void it, so a batch with none
// costs nothing; otherwise one trial fold, and one per op only when that
// fold loses a pin. quiet: every pin it would break is settled. Caller holds
// s.mu (write).
func (s *Service) breaksPinsLocked(guildID string, news []govOp) (bad map[string]bool, quiet bool) {
	g := s.guilds[guildID]
	if g == nil || s.ownerUnverified[guildID] {
		return nil, false
	}
	s.loadOwnerPinsLocked()
	pinned := map[string]store.OwnerPin{}
	for _, p := range s.ownerPins[guildID] {
		pinned[p.Hash] = p
	}
	var live []store.OwnerPin
	for _, ho := range s.govState[guildID].handovers {
		if p, ok := pinned[ho.op.hash()]; ok {
			live = append(live, p)
		}
	}
	if len(live) == 0 {
		return nil, false
	}
	early := false
	for _, o := range news {
		h := o.hash()
		for _, p := range live {
			if sortsBefore(o, h, p) {
				early = true
			}
		}
	}
	if !early {
		return nil, false
	}
	fold := func(ops []govOp) []store.OwnerPin {
		st, _ := replayGuildFold(guildID, accessFoldable(g), s.foldAnchorLocked(g), ops, false, s.govSigs.verify)
		have := map[string]bool{}
		for _, ho := range st.handovers {
			have[ho.op.hash()] = true
		}
		var lost []store.OwnerPin
		for _, p := range live {
			if !have[p.Hash] {
				lost = append(lost, p)
			}
		}
		return lost
	}
	if len(fold(s.govOps[guildID])) == 0 {
		return nil, false
	}
	isNew := make(map[string]bool, len(news))
	for _, o := range news {
		isNew[o.hash()] = true
	}
	base := make([]govOp, 0, len(s.govOps[guildID]))
	for _, o := range s.govOps[guildID] {
		if !isNew[o.hash()] {
			base = append(base, o)
		}
	}
	bad = map[string]bool{}
	quiet = true
	for _, o := range canonicalOps(news) {
		if lost := fold(append(base[:len(base):len(base)], o)); len(lost) > 0 {
			bad[o.hash()] = true
			for _, p := range lost {
				quiet = quiet && p.Settled
			}
			continue
		}
		base = append(base, o)
	}
	return bad, quiet
}

// undoneByHandover are the op types whose standing a late handover may not
// take away (handoverUndoesLocked): a revocation or change of the heir, a
// ban or kick, and the ownership ops themselves.
var undoneByHandover = map[string]bool{
	"set_heir": true, "transfer_owner": true, "claim_heir": true, "ban": true, "remove_member": true,
}

// handoverUndoesLocked: of news, just recorded in the log, the handovers
// (claim_heir, transfer_owner) that, folded, would make an op this device
// already held and applied stop applying. A claim is valid whenever the heir
// uses it, so an heir the owner has since revoked or banned could date a
// claim before the revocation and take the guild anyway; the fold cannot see
// that the revocation came first, this device can. Only once the log is
// caught up, as for pins. An honest claim that reaches a device only after
// the owner's later ops is refused there as well: the split the pins accept.
// Caller holds s.mu (write).
func (s *Service) handoverUndoesLocked(guildID string, news []govOp) map[string]bool {
	g := s.guilds[guildID]
	if g == nil || s.ownerUnverified[guildID] || !s.govCaughtUp[guildID] {
		return nil
	}
	has := false
	isNew := make(map[string]bool, len(news))
	for _, o := range news {
		isNew[o.hash()] = true
		has = has || o.Type == "claim_heir" || o.Type == "transfer_owner"
	}
	if !has {
		return nil
	}
	base := make([]govOp, 0, len(s.govOps[guildID]))
	for _, o := range s.govOps[guildID] {
		if !isNew[o.hash()] {
			base = append(base, o)
		}
	}
	access := accessFoldable(g)
	anchor := s.foldAnchorLocked(g)
	_, before := replayGuildFold(guildID, access, anchor, base, true, s.govSigs.verify)
	held := base[:len(base):len(base)]
	var bad map[string]bool
	for _, o := range canonicalOps(news) {
		if o.Type != "claim_heir" && o.Type != "transfer_owner" {
			held = append(held, o)
			continue
		}
		_, after := replayGuildFold(guildID, access, anchor, append(held[:len(held):len(held)], o), true, s.govSigs.verify)
		undone := false
		for _, b := range base {
			if !undoneByHandover[b.Type] {
				continue
			}
			h := b.hash()
			if before[h].Applied && !after[h].Applied {
				undone = true
				break
			}
		}
		if undone {
			if bad == nil {
				bad = map[string]bool{}
			}
			bad[o.hash()] = true
			continue
		}
		held = append(held, o)
	}
	return bad
}

// raiseConflictLocked records an ownership conflict for the guild. Caller
// holds s.mu (write); the fold that follows holds access closed.
func (s *Service) raiseConflictLocked(guildID string) {
	now := time.Now().Unix()
	s.ownerConflicts[guildID] = now
	s.ownerConflictN++
	if s.store != nil {
		_ = s.store.NoteOwnerConflict(guildID, now)
	}
	log.Printf("concord/app: guild %s: a pinned handover no longer applies here", guildID)
}

// rewritesPinLocked reports whether o would sort before a pinned handover and
// is either an ownership op by the handover's signer or an authority op by the
// owner it dethroned, and whether every pin it rewrites is settled (refused
// quietly, review H2). reordered says o came live as a late op of its
// signer's latest burst (reorderedLocked): an outgoing owner's own ops of the
// burst that ended in his transfer are his to order, so they are not refused
// by that transfer's pin. Caller holds s.mu (write).
func (s *Service) rewritesPinLocked(guildID string, o govOp, reordered bool) (refused, quiet bool) {
	s.loadOwnerPinsLocked()
	pins := s.ownerPins[guildID]
	if len(pins) == 0 {
		return false, false
	}
	signer, h := o.signerFpr(), o.hash()
	quiet = true
	for _, p := range pins {
		if p.Hash == h || !sortsBefore(o, h, p) {
			continue
		}
		hit := p.Signer == signer && pinRefused[o.Type] ||
			p.Dethroned == signer && !dethronedExempt[o.Type] && !(reordered && p.Dethroned == p.Signer)
		if hit {
			refused = true
			quiet = quiet && p.Settled
		}
	}
	return refused, refused && quiet
}

// noteGovResponder records an account that served this device the guild's
// governance log since it joined or started.
func (s *Service) noteGovResponder(guildID, fpr string) {
	if fpr == "" || s.id == nil || fpr == s.id.Fingerprint() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.govResponders == nil {
		s.govResponders = map[string]map[string]bool{}
	}
	if s.govResponders[guildID] == nil {
		s.govResponders[guildID] = map[string]bool{}
	}
	s.govResponders[guildID][fpr] = true
}

// maybeGovCaughtUp declares the guild's log caught up once enough distinct
// accounts have served it (review G1): two when the guild has more than two
// members, so that a former owner who is the only member a fresh device
// reaches cannot serve a bogus handover and have it pinned; one otherwise.
func (s *Service) maybeGovCaughtUp(guildID string) {
	need := 1
	if len(s.guildMemberFingerprints(guildID)) > 2 {
		need = 2
	}
	s.mu.RLock()
	n := len(s.govResponders[guildID])
	s.mu.RUnlock()
	if n >= need {
		s.markGovCaughtUp(guildID)
	}
}

// markGovCaughtUp records that the guild's log is caught up on this device
// since it joined or started, and pins the handovers its fold now holds.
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
	// Until the user resolves it, access here is held closed (review G1).
	s.rebuildGovStateLocked(guildID)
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

// ResolveOwnerConflict ends a refused rewrite of the ownership chain (review
// G1): the user keeps the owner this device knew. The pins become settled
// (review H2): a later rewrite against them by the same signer is refused
// without a new dispute, so a former owner cannot close the guild's channels
// again and again. There is deliberately no "ask the members again": it
// would drop the pins and let the backdated handover win the fold, one click
// away on a prompt the attacker can raise (review H1). A device that pinned
// the wrong owner leaves the guild and joins again.
func (s *Service) ResolveOwnerConflict(guildID string) error {
	s.mu.Lock()
	s.loadOwnerPinsLocked()
	if s.ownerConflicts[guildID] == 0 {
		s.mu.Unlock()
		return nil
	}
	delete(s.ownerConflicts, guildID)
	pins := s.ownerPins[guildID]
	for i := range pins {
		pins[i].Settled = true
	}
	s.rebuildGovStateLocked(guildID)
	s.mu.Unlock()
	if s.store != nil {
		if err := s.store.SettleOwnerConflict(guildID); err != nil {
			return err
		}
	}
	s.emitGuildUpdate()
	s.maybeResign(guildID)
	return nil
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
	// botAccess is the bot_access record held or counted, encoded ("" none).
	botAccess string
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
	switch {
	case prev.BotAccess != nil:
		sn.botAccess = prev.BotAccess.encode()
	case prev.HeldBotAccess != nil && prev.HeldBotAccess != heldBotAccessPlaceholder:
		sn.botAccess = prev.HeldBotAccess.encode()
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
	// Only a device already caught up before the handover knows what it held
	// (review: a fresh second device of the new owner would otherwise take
	// a record planted alongside the handover for one it had).
	if hadPrev && prev.owner != self && prev.owner != "" && s.govCaughtUp[guildID] {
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
	bot          string // a bot decision, or
	marked       bool
	botAccess    string // the bot_access record, encoded
}

// heldItemsLocked lists what is held now that this device held, with the
// same value, just before it folded the handover: what it signs on its own,
// and what "Keep all" covers. A held item that is not in that snapshot
// arrived after the handover (lateLocked) and is only ever kept one at a
// time, by the owner, or discarded (review G2): a former owner can still sign
// ops dated inside their old reign. Caller holds s.mu.
func (s *Service) heldItemsLocked(guildID string) []resignItem {
	st := s.govState[guildID]
	sn, have := s.preHandover[guildID]
	if !have {
		return nil
	}
	var out []resignItem
	for c, a := range st.Held {
		enc := a.encode()
		if sn.chans[c] != enc {
			continue
		}
		out = append(out, resignItem{channel: c, acl: enc})
	}
	for f, b := range st.HeldBots {
		if v, ok := sn.bots[f]; !ok || v != b {
			continue
		}
		out = append(out, resignItem{bot: f, marked: b})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].channel+"\x00"+out[i].bot < out[j].channel+"\x00"+out[j].bot
	})
	// The bot rule last: the marks it names are signed again first, so no
	// fold of the new reign ever has the rule without its bots marked.
	if h := st.HeldBotAccess; h != nil && h != heldBotAccessPlaceholder && sn.botAccess == h.encode() {
		out = append(out, resignItem{botAccess: sn.botAccess})
	}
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
	if ok && !s.ownerUnverified[guildID] && !st.accessDisputed && st.owner == self &&
		(len(st.Held)+len(st.HeldBots) > 0 || st.HeldBotAccess != nil) {
		items = s.heldItemsLocked(guildID)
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
		still := st.owner == self && !s.ownerUnverified[guildID] && !st.accessDisputed
		switch {
		case it.botAccess != "":
			still = still && st.HeldBotAccess != nil && st.HeldBotAccess != heldBotAccessPlaceholder &&
				st.HeldBotAccess.encode() == it.botAccess
		case it.bot == "":
			a, held := st.Held[it.channel]
			still = still && held && a.encode() == it.acl
		default:
			b, held := st.HeldBots[it.bot]
			still = still && held && b == it.marked
		}
		s.mu.RUnlock()
		if !still {
			continue
		}
		var err error
		switch {
		case it.botAccess != "":
			// Re-signing what was already the rule; not an act of issuing a new
			// one, so it runs whatever botAccessIssuing says (review F4).
			err = s.issueBotAccess(guildID, it.botAccess)
		case it.bot == "":
			err = s.issueChannelAccess(guildID, it.channel, it.acl)
		default:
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
	// Late: this device did not hold the record, with this value, before it
	// folded the handover. It may be a former owner's op dated inside their
	// old reign (review G2).
	Late bool `json:"late,omitempty"`
}

// HeldAccess is what the owner is asked to confirm: every held channel this
// device's log knows of (the same log every member folds, so the channels
// other members hold closed), and the held bot decisions.
type HeldAccess struct {
	Channels []HeldChannel `json:"channels"`
	Bots     int           `json:"bots"`
	LateBots int           `json:"lateBots,omitempty"`
	// BotAccess: the bot rule is held (no bot reads anything until it is
	// signed again). BotAccessLate: it arrived after this device folded the
	// handover, and is kept or replaced only by the owner, from the Bots
	// screen (BOT-ACCESS.md §4).
	BotAccess     bool `json:"botAccess,omitempty"`
	BotAccessLate bool `json:"botAccessLate,omitempty"`
}

// lateLocked reports, for the guild's owner, which held records and bot
// decisions arrived after this device folded the handover. Caller holds s.mu.
func (s *Service) lateLocked(guildID string) (chans map[string]bool, bots int) {
	st := s.govState[guildID]
	sn, have := s.preHandover[guildID]
	chans = map[string]bool{}
	for c, a := range st.Held {
		if !have || sn.chans[c] != a.encode() {
			chans[c] = true
		}
	}
	for f, b := range st.HeldBots {
		if v, ok := sn.bots[f]; !have || !ok || v != b {
			bots++
		}
	}
	return chans, bots
}

// HeldLate counts, for this device's own guilds only, held records that
// arrived after the handover: what the owner is told to review (review G2).
func (s *Service) HeldLate(guildID string) int {
	if s.id == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.govState[guildID]
	if !ok || st.owner != s.id.Fingerprint() || st.accessDisputed || len(st.Held) == 0 {
		return 0
	}
	late, _ := s.lateLocked(guildID)
	return len(late)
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
	late, lateBots := s.lateLocked(guildID)
	out.LateBots = lateBots
	if h := st.HeldBotAccess; h != nil {
		out.BotAccess = true
		sn, have := s.preHandover[guildID]
		out.BotAccessLate = !have || h == heldBotAccessPlaceholder || sn.botAccess != h.encode()
	}
	s.mu.RUnlock()
	for c, a := range held {
		name := s.channelByID(guildID, c).Name
		out.Channels = append(out.Channels, HeldChannel{ID: c, Name: name, Rule: s.describeChanACL(guildID, a.encode(), roleNames), Late: late[c]})
	}
	sort.Slice(out.Channels, func(i, j int) bool { return out.Channels[i].ID < out.Channels[j].ID })
	return out
}

// ConfirmHeld is the owner signing held records again after looking at them:
// one channel's, whatever its origin, or with channelID "" every held record
// and bot decision this device held before the handover. "Keep all" never
// covers what arrived after it (review G2).
func (s *Service) ConfirmHeld(guildID, channelID string) (int, error) {
	if err := s.heldOwnerCheck(guildID); err != nil {
		return 0, err
	}
	var items []resignItem
	s.mu.RLock()
	if channelID == "" {
		items = s.heldItemsLocked(guildID)
	} else if a, ok := s.govState[guildID].Held[channelID]; ok {
		items = []resignItem{{channel: channelID, acl: a.encode()}}
	}
	s.mu.RUnlock()
	return s.resignHeld(guildID, items)
}

// DiscardHeld is the owner turning down a held record: the channel is signed
// open (review G2), which is what it was before a former owner's late op, or
// what the owner may restrict again from the editor.
func (s *Service) DiscardHeld(guildID, channelID string) error {
	if err := s.heldOwnerCheck(guildID); err != nil {
		return err
	}
	s.mu.RLock()
	_, held := s.govState[guildID].Held[channelID]
	s.mu.RUnlock()
	if !held {
		return fmt.Errorf("app: that channel has nothing waiting")
	}
	open := ChanACL{View: AccessRule{Mode: accessOpen}, Send: AccessRule{Mode: accessOpen}}
	return s.issueChannelAccess(guildID, channelID, open.encode())
}

// heldOwnerCheck: only the owner, and not while the ownership is disputed.
func (s *Service) heldOwnerCheck(guildID string) error {
	if s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return fmt.Errorf("app: only the guild's owner can confirm these")
	}
	s.mu.RLock()
	disputed := s.govState[guildID].accessDisputed
	s.mu.RUnlock()
	if disputed {
		return errOwnerDisputed
	}
	return nil
}

// errOwnerDisputed refuses access changes while this device has an
// unresolved ownership conflict for the guild (review G1).
var errOwnerDisputed = errors.New("app: this device saw a conflicting change of owner; resolve it in the banner first")
