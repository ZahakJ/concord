package app

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ZahakJ/concord/internal/identity"
)

// govern.go is the service-level wiring for guild governance: it turns the pure
// GuildState replay (govstate.go) into live, persisted, gossiped state and
// exposes the role/moderation actions. Signed ops propagate over the guild-meta
// topic and ride along in history sync, so every member converges on the same
// roles, assignments, and banlist.

// rebuildGovStateLocked recomputes a guild's folded governance state from its op
// log. Caller must hold s.mu.
func (s *Service) rebuildGovStateLocked(guildID string) {
	g, ok := s.guilds[guildID]
	if !ok {
		return
	}
	st, _ := replayGuildFold(guildID, accessFoldable(g), s.foldAnchorLocked(g), s.govOps[guildID], false, s.govSigs.verify)
	if s.ownerUnverified[guildID] {
		// No anchor: nobody is owner, and no fingerprint stands in for one.
		st.owner = ""
	} else {
		s.loadOwnerPinsLocked()
		s.pinHandoversLocked(guildID, st)
		if s.backfillDethronedLocked(guildID) {
			st, _ = replayGuildFold(guildID, accessFoldable(g), s.foldAnchorLocked(g), s.govOps[guildID], false, s.govSigs.verify)
			s.pinHandoversLocked(guildID, st)
		}
		s.loadOwnerPinsLocked()
		if s.ownerConflicts[guildID] != 0 {
			st.disputeAccess(s.govOps[guildID], s.govSigs.verify)
		}
	}
	prev, hadPrev := s.govState[guildID]
	s.noteHandoverLocked(guildID, prev, hadPrev, st)
	s.govState[guildID] = st
	if s.govGen == nil {
		s.govGen = map[string]uint64{}
	}
	s.govGen[guildID]++
}

// effectiveOwnerLocked is the guild's CURRENT owner fingerprint: the head of
// the replayed transfer_owner chain, or the founding owner when no transfer
// ever happened. Every authority decision must root HERE — rooting at
// guild.OwnerID would let a dethroned founder keep ruling. The founding key
// keeps only its non-authority roles (invite dialing, the Notes self-DM
// identity check). Caller must hold s.mu.
func (s *Service) effectiveOwnerLocked(guildID string) string {
	if s.ownerUnverified[guildID] {
		return ""
	}
	if st, ok := s.govState[guildID]; ok && st.owner != "" {
		return st.owner
	}
	// No folded state yet (no ops ingested / guild just tracked): the founder.
	if g, ok := s.guilds[guildID]; ok {
		return identity.FingerprintOf(g.OwnerID)
	}
	return ""
}

// effectiveOwner is effectiveOwnerLocked for callers that don't hold s.mu.
// Empty for an unknown guild — callers compare against non-empty fingerprints.
func (s *Service) effectiveOwner(guildID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.effectiveOwnerLocked(guildID)
}

// govStateCopy returns a deep copy of a guild's state so callers can't mutate
// the live maps. Caller must hold s.mu (read).
func (st GuildState) copy() GuildState {
	out := newGuildState()
	out.owner = st.owner
	out.heir = st.heir
	out.guildID = st.guildID
	for k, v := range st.ChanAccess {
		out.ChanAccess[k] = v // ChanACL's slices are never mutated after parse
	}
	for k, v := range st.Bots {
		out.Bots[k] = v
	}
	for k, v := range st.BotDecided {
		out.BotDecided[k] = v
	}
	for k, v := range st.BotOwners {
		out.BotOwners[k] = v
	}
	for k, v := range st.ThreadBinds {
		out.ThreadBinds[k] = v // replaced, never appended to in place
	}
	for k, v := range st.Held {
		out.Held[k] = v
	}
	for k, v := range st.HeldBots {
		out.HeldBots[k] = v
	}
	out.BotAccess, out.BotAccessVer = st.BotAccess, st.BotAccessVer
	out.HeldBotAccess, out.heldBotAccessVer = st.HeldBotAccess, st.heldBotAccessVer
	out.handovers = append([]handover(nil), st.handovers...)
	out.accessOff = st.accessOff
	out.accessDisputed = st.accessDisputed
	for k, v := range st.Roles {
		out.Roles[k] = v
	}
	for k, v := range st.MemberRoles {
		out.MemberRoles[k] = append([]string(nil), v...)
	}
	for k, v := range st.Banned {
		out.Banned[k] = v
	}
	for k, v := range st.Removed {
		out.Removed[k] = v
	}
	for k, v := range st.Muted {
		out.Muted[k] = v
	}
	for k, v := range st.SlowMode {
		out.SlowMode[k] = v
	}
	for k, v := range st.Retention {
		out.Retention[k] = v
	}
	return out
}

// GovState returns a snapshot of a guild's governance state.
func (s *Service) GovState(guildID string) GuildState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if st, ok := s.govState[guildID]; ok {
		return st.copy()
	}
	return newGuildState()
}

// isBanned reports whether a fingerprint is barred from a guild.
func (s *Service) isBanned(guildID, fingerprint string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if st, ok := s.govState[guildID]; ok {
		return st.Banned[fingerprint]
	}
	return false
}

// isRemoved reports whether a fingerprint was kicked out of a guild and has not
// been let back in. Consulted at the admission gate alongside the banlist: those
// two are the only reasons an honest committer refuses to seat someone.
func (s *Service) isRemoved(guildID, fingerprint string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if st, ok := s.govState[guildID]; ok {
		return st.Removed[fingerprint]
	}
	return false
}

// RemovedFingerprints lists the members a moderator kicked out and has not let
// back in. Bans are NOT included — those have their own screen — so the list is
// exactly "people a Readmit would bring back".
func (s *Service) RemovedFingerprints(guildID string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.govState[guildID]
	if !ok {
		return nil
	}
	out := make([]string, 0, len(st.Removed))
	for fpr := range st.Removed {
		if !st.Banned[fpr] {
			out = append(out, fpr)
		}
	}
	sort.Strings(out)
	return out
}

// ingestGovOp validates and records a governance op (from any source: local
// action, gossip, or sync). Dedupes by content hash, persists, appends, refolds
// state, refreshes the UI. Returns true if the op was new.
func (s *Service) ingestGovOp(guildID string, o govOp, live bool) bool {
	return s.ingestGovOps(guildID, []govOp{o}, live) > 0
}

// ingestGovOps is ingestGovOp for a batch: every op is checked exactly as it
// would be alone, the new ones are recorded together, and the log is folded
// and the UI told ONCE. It returns how many ops were new.
//
// A sync payload carries a guild's whole governance log, and ingesting it an
// op at a time re-folded the entire log per op — every signature on it
// verified again each time — under the service's write lock, then redrew the
// guild list per op. K ops cost K folds of up to K ops: a 500-op log took
// seconds with every reader of guild state queued behind it.
func (s *Service) ingestGovOps(guildID string, ops []govOp, live bool) int {
	// The checks that need no lock, first. Each is the same question asked of
	// each op alone, so batching cannot change an answer.
	ok := ops[:0:0]
	for _, o := range ops {
		if !s.govSigs.verify(o) {
			continue
		}
		// transfer_owner receive-side gate: the named heir must be a CURRENT
		// member of the guild's MLS group. This lives at ingest rather than
		// replay because replay must stay a deterministic function of the
		// recorded log, while membership is a moving fact — every honest peer
		// runs this same gate independently before the op ever enters its log.
		// A dropped op is not remembered as seen, so if it merely outran the
		// target's join commit, the next sync re-delivery lands it.
		if o.Type == "transfer_owner" && !s.guildHasMember(guildID, o.Target) {
			continue
		}
		// set_heir names a future owner, so it runs the same gate on its Target
		// (an empty Target is a revocation and always passes). claim_heir's
		// future owner is its SIGNER, so the gate keys on that — an heir who has
		// since left the guild cannot claim it from outside.
		if o.Type == "set_heir" && o.Target != "" && !s.guildHasMember(guildID, o.Target) {
			continue
		}
		if o.Type == "claim_heir" && !s.guildHasMember(guildID, o.signerFpr()) {
			continue
		}
		ok = append(ok, o)
	}
	if len(ok) == 0 {
		return 0
	}
	type fresh struct {
		o    govOp
		hash string
	}
	var added []fresh
	rewrote := false
	s.mu.Lock()
	for _, o := range ok {
		// BACKDATING GUARD (live path only).
		//
		// replayGuildOps folds the log in Seq order, and Seq is a plain signed
		// field: its author picks it. So a member who LOST authority could sign
		// a new op carrying a Seq from before they lost it, and replay would
		// fold it while they still had the power to issue it: a former
		// moderator's backdated ban, or a former owner's backdated
		// set_heir/claim_heir pair taking the guild back. This compares the
		// signer's OWN ops only, so it says nothing about a dethroned owner
		// dating an op before a handover someone else signed (an heir's
		// claim): that, and every ownership rewrite, is refused on every
		// path by rewritesPinLocked.
		//
		// A signer's own ops only ever move forward, so an op arriving LIVE
		// that claims a Seq at or below one we already hold from that same
		// signer is backdated by construction. Refuse it.
		//
		// Only the live path: a sync backfill legitimately replays a signer's
		// older ops out of order, and rejecting those would fork our log from
		// the peer we are catching up with. The bound this leaves is narrow and
		// worth stating — a peer that has not yet seen the transfer has nothing
		// newer from that signer to compare against, so it can still accept the
		// forgery until it syncs. Closing that needs ops to commit to the log
		// head they were built on, which is a protocol change, not a check (see
		// docs/DESIGN.md).
		//
		// Gossip does not keep order, though: an owner who makes a role and
		// assigns it publishes Seq 4 then 5, and a member that gets 5 first
		// used to refuse 4 as backdated, so the role never arrived until a
		// sync. So an op of the signer's latest burst that arrives late is
		// taken when its Seq is above everything this device held as the
		// burst began (reorderedLocked): it folds before nothing held when
		// the burst began, only before the signer's own ops of the burst.
		reordered := false
		if live && o.Seq <= s.highestSeqBySignerLocked(guildID, o.signerFpr()) {
			if !s.reorderedLocked(guildID, o) {
				continue
			}
			reordered = true
		}
		if s.govHashes[guildID] == nil {
			s.govHashes[guildID] = map[string]bool{}
		}
		hash := o.hash()
		if s.govHashes[guildID][hash] { // O(1) dedup instead of re-hashing the whole log
			continue
		}
		// The same guard for every path, for the ops that move or use
		// ownership: dated before a handover its signer made, or an
		// authority op dated before a handover that dethroned its signer
		// (ownerpin.go). After the dedup: an op already held is no rewrite.
		if refused, quiet := s.rewritesPinLocked(guildID, o, reordered); refused {
			if !quiet && s.firstRefusalLocked(guildID, hash) {
				rewrote = true
			}
			continue
		}
		s.govHashes[guildID][hash] = true
		if live {
			s.noteLiveSeqLocked(guildID, o)
		}
		s.recordGovOpLocked(guildID, o)
		added = append(added, fresh{o, hash})
	}
	// Whoever signed them: new ops that would void a pinned handover this
	// device's fold applies are refused (ownerpin.go, breaksPinsLocked).
	if len(added) > 0 {
		news := make([]govOp, len(added))
		for i, a := range added {
			news[i] = a.o
		}
		bad, quiet := s.breaksPinsLocked(guildID, news)
		if late := s.handoverUndoesLocked(guildID, news); len(late) > 0 {
			if bad == nil {
				bad, quiet = map[string]bool{}, true
			}
			for h := range late {
				bad[h] = true
			}
			quiet = false
		}
		if len(bad) > 0 {
			s.dropGovOpsLocked(guildID, nil, bad)
			kept := added[:0]
			for _, a := range added {
				if !bad[a.hash] {
					kept = append(kept, a)
				} else if !quiet && s.firstRefusalLocked(guildID, a.hash) {
					rewrote = true
				}
			}
			added = kept
		}
	}
	if len(added) > 0 {
		s.rebuildGovStateLocked(guildID)
	}
	s.mu.Unlock()
	if rewrote {
		s.noteOwnerConflict(guildID)
	}
	if len(added) > 0 {
		s.maybeResign(guildID)
		for _, a := range added {
			if live && a.o.Type == "remove_member" {
				s.stripKickedRoles(guildID, a.o)
			}
		}
	}
	if len(added) == 0 {
		return 0
	}

	removesUs := false
	for _, a := range added {
		// An op the fold's one-time repair took out again meanwhile
		// (backfillDethronedLocked) is not written back.
		s.mu.RLock()
		held := s.govHashes[guildID][a.hash]
		s.mu.RUnlock()
		if !held {
			continue
		}
		raw, _ := json.Marshal(a.o)
		_ = s.store.SaveGuildOp(guildID, a.hash, raw)
		if s.id != nil && (a.o.Type == "remove_member" || a.o.Type == "ban") && a.o.Target == s.id.Fingerprint() {
			removesUs = true
		}
		// A kick/ban targeting us carries the sentence the banner should show.
		// The MLS commit that blanks our leaf often arrives first, so this
		// fills the reason in if noteEvicted ran before the op was in the log.
		if s.id != nil && (a.o.Type == "remove_member" || a.o.Type == "ban") && a.o.Target == s.id.Fingerprint() && a.o.Name != "" {
			s.rememberEvictedReason(guildID, a.o.Name)
		}
		// And the ban itself, when its commit outran it: "removed" promises a
		// way back that a ban does not have.
		if s.id != nil && a.o.Type == "ban" && a.o.Target == s.id.Fingerprint() && s.EvictedFrom(guildID) == evictedKicked && s.isBanned(guildID, a.o.Target) {
			s.noteEvicted(guildID, evictedBanned)
		}
	}
	// Our account was just removed or banned. Asked only when an op naming us
	// is new, so an op we already held cannot put a rejoined device back out;
	// and decided on the folded state, so a readmit in the same batch wins.
	if removesUs {
		s.noteGovernanceRemoval(guildID)
	}
	// A ban takes the banned account's links off the history and holds
	// their names, in an edition only the owner's device signs
	// (chronlink_custody.go). Outside the lock and the ingest.
	for _, a := range added {
		if a.o.Type == "ban" && s.id != nil && s.effectiveOwner(guildID) == s.id.Fingerprint() {
			s.kickCustodyJob(guildID, "ban", s.custodyAfterBan)
			break
		}
	}
	// A name's line: the register check counts from its arrival.
	for _, a := range added {
		switch a.o.Type {
		case "link_add", "link_remove", "persona_hold", "persona_open", "persona_offer", "persona_mode":
			s.kickCustodyJob(guildID, "regcheck", s.noteRegisterCheck)
		default:
			continue
		}
		break
	}
	for _, a := range added {
		if isChannelLayoutOp(a.o.Type) {
			s.settleChannelLayout(guildID)
			break
		}
	}
	s.emitGuildUpdate()
	// An exclusion of this account from a restricted channel (chanlane.go).
	s.enforceExclusions(guildID)
	// Actions from a member let back in, held until their readmit arrived.
	for _, a := range added {
		if a.o.Type == "readmit" && !s.isRemoved(guildID, a.o.Target) {
			s.releaseForReadmit(guildID, a.o.Target)
		}
	}
	return len(added)
}

// recordGovOpLocked appends an op to a guild's log and keeps the derived
// indexes in step. Callers hold s.mu.
//
// The indexes exist because the backdating guard used to answer "what is the
// highest Seq I hold from this signer?" by walking the entire log and taking a
// fingerprint of every op's signer key on the way — a hash per op per ingest,
// on a log that only ever grows, in the path every live governance message
// travels. Maintaining the two maxima as ops arrive costs one comparison.
func (s *Service) recordGovOpLocked(guildID string, o govOp) {
	s.govOps[guildID] = append(s.govOps[guildID], o)
	if s.govHighSeq == nil {
		s.govHighSeq = map[string]map[string]uint64{}
	}
	if s.govTopSeq == nil {
		s.govTopSeq = map[string]uint64{}
	}
	if s.govHighSeq[guildID] == nil {
		s.govHighSeq[guildID] = map[string]uint64{}
	}
	if signer := o.signerFpr(); o.Seq > s.govHighSeq[guildID][signer] {
		s.govHighSeq[guildID][signer] = o.Seq
	}
	if o.Seq > s.govTopSeq[guildID] {
		s.govTopSeq[guildID] = o.Seq
	}
}

// reorderWindow is how long after a signer's live op raised its high an op
// it published just before may still arrive out of order; reorderSlack is how
// far past this device's top Seq that op may sit for its burst to count as
// one an honest client made (an honest issuer takes its own top plus one, and
// this device lags it only by the burst's ops still on the way).
const (
	reorderWindow = 15 * time.Second
	reorderSlack  = 4
)

// govBurst is the guild's top Seq on this device when a signer's latest
// burst of live ops began, and when that was.
type govBurst struct {
	floor uint64
	at    time.Time
	ok    bool
}

// noteLiveSeqLocked marks the start of a signer's burst when a live op
// raises its high Seq. Callers hold s.mu and call it before recording o.
func (s *Service) noteLiveSeqLocked(guildID string, o govOp) {
	signer := o.signerFpr()
	if o.Seq <= s.highestSeqBySignerLocked(guildID, signer) {
		return
	}
	if s.govBursts == nil {
		s.govBursts = map[string]map[string]govBurst{}
	}
	if s.govBursts[guildID] == nil {
		s.govBursts[guildID] = map[string]govBurst{}
	}
	if b, ok := s.govBursts[guildID][signer]; !ok || time.Since(b.at) > reorderWindow {
		top := s.govTopSeq[guildID]
		s.govBursts[guildID][signer] = govBurst{floor: top, at: time.Now(), ok: o.Seq-top <= reorderSlack}
	}
}

// reorderedLocked: o is at or below its signer's high only because ops the
// signer published after it arrived first. Its Seq is above every op this
// device held when that burst began and within reorderSlack of it, the burst
// is recent and honest-shaped, and no op of the signer's already holds the
// Seq. So it can fold before nothing held when the burst began. Callers hold
// s.mu.
func (s *Service) reorderedLocked(guildID string, o govOp) bool {
	signer := o.signerFpr()
	b, ok := s.govBursts[guildID][signer]
	if !ok || !b.ok || time.Since(b.at) > reorderWindow || o.Seq <= b.floor || o.Seq > b.floor+reorderSlack {
		return false
	}
	for _, h := range s.govOps[guildID] {
		if h.Seq == o.Seq && h.signerFpr() == signer {
			return false
		}
	}
	return true
}

// highestSeqBySignerLocked is the highest Seq we already hold from one signer
// in a guild. Callers hold s.mu.
func (s *Service) highestSeqBySignerLocked(guildID, signerFpr string) uint64 {
	return s.govHighSeq[guildID][signerFpr]
}

// nextGovSeq returns one past the highest op seq known for the guild.
func (s *Service) nextGovSeq(guildID string) uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.govTopSeq[guildID] + 1
}

// issueGovOp fills in seq/signer/time, signs, records, and broadcasts an op.
// Callers set Type and the op-specific fields. Replay re-validates authority on
// every peer, so a caller that shouldn't have issued it changes nothing.
//
// Nothing is issued from a copy that CannotRepairHere (mintBarred). Its Seq
// comes from a log that stopped at the backup, and a signed op stays valid for
// good: once any path brings the copy back, its log is served to the guild and
// the op folds in at a position from the past (see the sync-path note in
// ingestGovOps). The bar is here, not at the call sites, so that no op type can
// be missed; the public actions also ask first, so that a refused op does not
// leave its unsigned half (a channel renamed on the meta lane) applied.
func (s *Service) issueGovOp(guildID string, o govOp) error {
	if err := s.mintBarred(guildID); err != nil {
		return err
	}
	if c := membershipBinding(guildID, o.Type); c != "" {
		o.Color = c
	}
	// Seq is picked and then ingested without a lock between, so two issuers
	// on this device (a UI action and a background strip or re-sign) can
	// pick the same Seq, and the backdating guard then refuses the second.
	// That loss is retried with a fresh Seq; any other refusal is final.
	o.Signer = s.id.PublicKey()
	for try := 0; ; try++ {
		o.Seq = s.nextGovSeq(guildID)
		o.Time = time.Now().UnixNano()
		o.Sig = s.id.Sign(o.signingBytes())
		if s.ingestGovOp(guildID, o, true) {
			break
		}
		s.mu.RLock()
		lost := o.Seq <= s.highestSeqBySignerLocked(guildID, s.id.Fingerprint()) && !s.govHashes[guildID][o.hash()]
		s.mu.RUnlock()
		if !lost || try == 3 {
			return fmt.Errorf("app: governance op rejected locally")
		}
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	if ok {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if ok {
		raw, _ := json.Marshal(o)
		s.publishMeta(groupID, guildMeta{Type: "gov_op", GovOp: raw})
	}
	return nil
}

// hasPerm reports whether THIS peer holds a permission in the guild.
func (s *Service) hasPerm(guildID string, need Permission) bool {
	self := s.id.Fingerprint()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.guilds[guildID]; !ok {
		return false
	}
	if s.outOfGuildLocked(guildID, self) {
		return false
	}
	return s.govState[guildID].Can(s.effectiveOwnerLocked(guildID), self, need)
}

// outOfGuildLocked reports whether a fingerprint has been put out of the guild:
// kicked or banned in the log, or — for this device — told so by the guild
// itself (evicted.go). Caller holds s.mu.
//
// A role outlives the membership it was granted in: the log strips roles on a
// ban but not on a kick, and a member who is thrown out keeps the old epoch's
// keys and a full copy of the guild. Asked only "do they hold the bit", a
// kicked admin's own client kept offering Invite, minted working codes, and
// welcomed whoever redeemed one onto the dead epoch it was still sitting on —
// a convincing copy of the guild only the two of them could read. Nothing a
// removed member's client does can admit anyone to the real guild, so it must
// not pretend to: everything this device would ISSUE is refused here.
func (s *Service) outOfGuildLocked(guildID, fpr string) bool {
	if fpr == "" {
		return false
	}
	if s.id != nil && fpr == s.id.Fingerprint() && s.evicted[guildID] != "" {
		return true
	}
	st, ok := s.govState[guildID]
	if !ok {
		return false
	}
	return st.Removed[fpr] || st.Banned[fpr]
}

func (s *Service) canManageMembers(guildID string) bool {
	return s.hasPerm(guildID, PermManageMembers)
}

// memberHasPerm reports whether an arbitrary member (by fingerprint) holds a
// permission in the guild — used to authorize an inbound moderation action
// whose actor is the MLS-authenticated sender, not us. A member who has been
// removed or banned holds none: a kick does not strip roles in the log, so the
// roles alone do not answer it.
func (s *Service) memberHasPerm(guildID, fpr string, need Permission) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.guilds[guildID]; !ok {
		return false
	}
	if st, ok := s.govState[guildID]; ok && fpr != "" && (st.Removed[fpr] || st.Banned[fpr]) {
		return false
	}
	return s.govState[guildID].Can(s.effectiveOwnerLocked(guildID), fpr, need)
}

// outranks reports whether actor stands above target in the guild's hierarchy:
// the owner above everyone, otherwise a strictly higher top role. It is what an
// issuing client asks before it moderates anyone.
//
// The log's replay does not ask it. A moderator kicking or muting an admin is
// accepted on every peer, old and new, and refusing it there would split a
// guild between builds that fold the same op differently. So the rule lives on
// the issuing side — this build will not create such an op, and its menus do
// not offer it — and whether replay should enforce it is the owner's call.
func (s *Service) outranks(guildID, actor, target string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	owner := s.effectiveOwnerLocked(guildID)
	if actor == owner {
		return target != owner
	}
	if target == owner {
		return false
	}
	st := s.govState[guildID]
	return st.topPosition(owner, actor) > st.topPosition(owner, target)
}

// Outranks is the exported read, for the member list's menus.
func (s *Service) Outranks(guildID, actor, target string) bool {
	return s.outranks(guildID, actor, target)
}

// errOutranked is the refusal when a moderator aims at an equal or senior.
var errOutranked = fmt.Errorf("app: you can only do that to members whose highest role is below yours")

// stripRoles revokes, one signed op each, every role a removed member holds
// that this device may take away (manage-roles, and a role below its rank).
//
// The replay strips roles on a ban but not on a kick, so a kicked admin who
// came back through an invite was an admin again on arrival. Changing the
// replay would make builds disagree about who holds what; ordinary role_assign
// revocations fold the same way on every build.
//
// It returns the first removal that could not be signed, so a kick does not
// go ahead with a role left behind.
func (s *Service) stripRoles(guildID, targetFpr string) error {
	if !s.hasPerm(guildID, PermManageRoles) {
		return nil
	}
	me := s.id.Fingerprint()
	s.mu.RLock()
	owner := s.effectiveOwnerLocked(guildID)
	st := s.govState[guildID]
	mine := st.topPosition(owner, me)
	var drop []string
	for _, rid := range st.MemberRoles[targetFpr] {
		if r, ok := st.Roles[rid]; ok && (me == owner || r.Position < mine) {
			drop = append(drop, rid)
		}
	}
	s.mu.RUnlock()
	var first error
	for _, rid := range drop {
		if err := s.issueGovOp(guildID, govOp{Type: "role_assign", Target: targetFpr, RoleID: rid, Add: false}); err != nil {
			log.Printf("concord/app: guild %s: revoking role %s: %v", guildID, rid, err)
			if first == nil {
				first = err
			}
		}
	}
	return first
}

// stripKickedRoles is the owner's half of the stopgap above. A kick signed
// by a moderator without manage-roles leaves the member's roles in the log,
// and a kicked holder of manage-members can then sign a readmit of
// themselves that every build folds (docs/DESIGN.md 7.4). When the owner's
// device takes in such a kick, it signs the removals the kicker could not,
// and revokes the heir designation if the kick named the heir, which only
// the owner can do.
//
// This comes after the kick in the order, so a kicked member who places an
// op between the two still gets it folded; KickMember revokes first and has
// no such gap. It narrows the hole for kicks by moderators, it does not
// close it.
//
// Only the owner's devices do it, since the owner may take any role; only
// for a kick someone else signed, since KickMember strips its own; only for a
// kick that arrived live, since a catch-up may hold the kick and not yet the
// readmit after it; only when the kicker outranks the member and is not out
// themselves, since the fold has no rank check and a patched client could
// otherwise have the owner's own signature strip an admin; and only while the
// fold still says the member is out and holds something, read again after a
// short random wait (another of the owner's devices may already have done
// it) and just before signing. It runs off the ingest path, because the
// removals it signs are ingested in turn.
func (s *Service) stripKickedRoles(guildID string, kick govOp) {
	if s.id == nil || kick.Target == "" || kick.signerFpr() == s.id.Fingerprint() {
		return
	}
	if !s.kickStillWarrantsStrip(guildID, kick) {
		return
	}
	key := guildID + "|" + kick.Target
	s.botMarkMu.Lock()
	if s.stripping == nil {
		s.stripping = map[string]bool{}
	}
	if s.stripping[key] {
		s.botMarkMu.Unlock()
		return
	}
	s.stripping[key] = true
	s.botMarkMu.Unlock()
	go func() {
		defer func() {
			s.botMarkMu.Lock()
			delete(s.stripping, key)
			s.botMarkMu.Unlock()
		}()
		time.Sleep(stripJitter())
		if !s.kickStillWarrantsStrip(guildID, kick) {
			return
		}
		if s.GuildHeir(guildID) == kick.Target {
			if err := s.ClearHeir(guildID); err != nil {
				log.Printf("concord/app: guild %s: revoking a kicked heir: %v", guildID, err)
			}
		}
		_ = s.stripRoles(guildID, kick.Target)
	}()
}

// kickStillWarrantsStrip asks, of the fold as it stands, whether the owner
// should sign the removals for this kick: the kick itself folded (not merely
// some kick of the same member), its signer is not out and outranks the
// member, and the member is still out holding a role or the designation.
// Asked before the wait and again after it, since the kicker may have been
// demoted or put out meanwhile.
func (s *Service) kickStillWarrantsStrip(guildID string, kick govOp) bool {
	kicker := kick.signerFpr()
	if s.outOfGuild(guildID, kicker) || !s.outranks(guildID, kicker, kick.Target) ||
		!s.kickedHoldsRoles(guildID, kick.Target) {
		return false
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var ops []govOp
	var anchor []byte
	if ok {
		ops = append([]govOp(nil), s.govOps[guildID]...)
		anchor = s.foldAnchorLocked(g)
	}
	s.mu.RUnlock()
	if !ok {
		return false
	}
	_, verdicts := replayGuildOpsIn(guildID, anchor, ops, true, s.govSigs.verify)
	return verdicts[kick.hash()].Applied
}

// stripJitter spreads the owner's devices apart, so the second sees the
// first's removals before it signs its own.
func stripJitter() time.Duration {
	var b [2]byte
	_, _ = rand.Read(b[:])
	return time.Duration(int(b[0])<<8|int(b[1]))%1500*time.Millisecond + 200*time.Millisecond
}

// outOfGuild is outOfGuildLocked under the read lock.
func (s *Service) outOfGuild(guildID, fpr string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.outOfGuildLocked(guildID, fpr)
}

// kickedHoldsRoles: this device owns the guild, and the log records fpr as
// kicked (not banned: a ban strips roles in the fold, and a banned heir
// cannot claim) while still holding a role or the heir designation.
func (s *Service) kickedHoldsRoles(guildID, fpr string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.govState[guildID]
	if !ok || s.effectiveOwnerLocked(guildID) != s.id.Fingerprint() {
		return false
	}
	return st.Removed[fpr] && !st.Banned[fpr] && (len(st.MemberRoles[fpr]) > 0 || st.heir == fpr)
}

// ---- exported accessors for the bridge ----

// HasPermission reports whether this peer holds a permission bit in the guild.
func (s *Service) HasPermission(guildID string, perm Permission) bool {
	return s.hasPerm(guildID, perm)
}

// CanManageMembers reports whether this peer may invite/kick/ban in the guild.
func (s *Service) CanManageMembers(guildID string) bool { return s.canManageMembers(guildID) }

// MemberPermission returns a member's EFFECTIVE permission bitmask (union of its
// roles; the owner holds everything).
func (s *Service) MemberPermission(guildID, fingerprint string) Permission {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.guilds[guildID]; !ok {
		return 0
	}
	// Somebody the guild put out holds nothing in it, whatever roles the log
	// still lists against them: the viewer's own menus read this, and so does
	// every badge on the member list.
	if s.outOfGuildLocked(guildID, fingerprint) {
		return 0
	}
	return s.govState[guildID].permsOf(s.effectiveOwnerLocked(guildID), fingerprint)
}

// Roles returns a guild's role definitions.
func (s *Service) Roles(guildID string) []Role {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.govState[guildID]
	if !ok {
		return nil
	}
	out := make([]Role, 0, len(st.Roles))
	for _, r := range st.Roles {
		out = append(out, r)
	}
	return out
}

// MemberRoleIDs returns the role IDs assigned to a member.
func (s *Service) MemberRoleIDs(guildID, fingerprint string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if st, ok := s.govState[guildID]; ok {
		return append([]string(nil), st.MemberRoles[fingerprint]...)
	}
	return nil
}

// IsGuildOwner reports whether a fingerprint is the guild's CURRENT owner
// (the founding owner unless a transfer_owner chain moved it).
func (s *Service) IsGuildOwner(guildID, fingerprint string) bool {
	if fingerprint == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.effectiveOwnerLocked(guildID) == fingerprint
}

// BannedFingerprints returns the guild's banlist.
func (s *Service) BannedFingerprints(guildID string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.govState[guildID]
	if !ok {
		return nil
	}
	out := make([]string, 0, len(st.Banned))
	for fpr := range st.Banned {
		out = append(out, fpr)
	}
	return out
}

// ---- role actions ----

func newRoleID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "r_" + hex.EncodeToString(b[:])
}

// UpsertRole creates (roleID == "") or edits a role. Requires ManageRoles (or
// owner); replay enforces that the perms/position don't exceed the caller.
func (s *Service) UpsertRole(guildID, roleID, name, color string, perms Permission, position int) (string, error) {
	if !s.hasPerm(guildID, PermManageRoles) {
		return "", fmt.Errorf("app: you don't have permission to manage roles")
	}
	// The replay refuses a role above the issuer's own powers or rank, and it
	// did so silently: the op was signed, logged as "not permitted" and folded
	// to nothing, while this call handed back a fresh id for a role that never
	// existed. Ask the same questions first and say which one failed.
	me := s.id.Fingerprint()
	s.mu.RLock()
	owner := s.effectiveOwnerLocked(guildID)
	st := s.govState[guildID]
	mine, top := st.permsOf(owner, me), st.topPosition(owner, me)
	existing, editing := st.Roles[roleID]
	s.mu.RUnlock()
	if me != owner {
		if !mine.Has(perms & permAll) {
			return "", fmt.Errorf("app: you can only give a role permissions you have yourself")
		}
		if editing && existing.Position >= top {
			return "", fmt.Errorf("app: you can only edit roles below your own")
		}
		if position >= top {
			if editing || top <= 0 {
				return "", fmt.Errorf("app: a role you create or edit has to rank below your own")
			}
			// A new role defaults to the top of the list, which for anyone but
			// the owner is above themselves; place it just below instead.
			position = top - 1
		}
	}
	if roleID == "" {
		roleID = newRoleID()
	}
	err := s.issueGovOp(guildID, govOp{
		Type: "role_upsert", RoleID: roleID, Name: name, Color: color,
		Perms: uint32(perms & permAll), Position: position,
	})
	return roleID, err
}

// DeleteRole removes a role and unassigns it from everyone. Requires ManageRoles.
func (s *Service) DeleteRole(guildID, roleID string) error {
	if !s.hasPerm(guildID, PermManageRoles) {
		return fmt.Errorf("app: you don't have permission to manage roles")
	}
	return s.issueGovOp(guildID, govOp{Type: "role_delete", RoleID: roleID})
}

// AssignRole grants (add) or revokes (add=false) a role to a member. Requires
// ManageRoles; replay enforces the rank rules.
func (s *Service) AssignRole(guildID, targetFpr, roleID string, add bool) error {
	if !s.hasPerm(guildID, PermManageRoles) {
		return fmt.Errorf("app: you don't have permission to assign roles")
	}
	return s.issueGovOp(guildID, govOp{Type: "role_assign", Target: targetFpr, RoleID: roleID, Add: add})
}

// maxReasonRunes caps the note a moderator attaches to a kick, ban or mute. The
// reason is SIGNED and travels in every copy of the op, forever — it is a line
// for the next shift, not a case file.
const maxReasonRunes = 160

// sanitizeReason bounds the optional note on a moderation op. Control and
// invisible formatting codepoints are dropped rather than refused: a reason is
// a courtesy field, and failing a ban because someone pasted a newline would
// be the wrong trade. The guild's own copy of the op is what everyone reads,
// so this runs on the ISSUE side and again on nothing — replay never inspects
// it, which is why a hostile client can only ever hurt its own display.
func sanitizeReason(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		if r < 0x20 || r == 0x7f || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Cs, r) {
			continue
		}
		if n == maxReasonRunes {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

// BanMember bars a fingerprint and, if present, evicts it. Requires manage-members.
//
// The optional reason rides in the op's EXISTING Name field. That is not a
// shortcut: govOpsFor re-marshals every op from the decoded struct before
// relaying it, so a build that did not know a new field would strip it and
// break the signature for everyone downstream (govstate.go:85). Name is already
// on the struct and already unused by ban/mute/remove_member, so an older peer
// relays the reason byte-for-byte and simply does not print it.
func (s *Service) BanMember(guildID, targetFpr, reason string) error {
	if !s.canManageMembers(guildID) {
		return fmt.Errorf("app: you don't have permission to ban members")
	}
	if err := s.mintBarred(guildID); err != nil {
		return err
	}
	if !s.outranks(guildID, s.id.Fingerprint(), targetFpr) {
		return errOutranked
	}
	if err := s.issueGovOp(guildID, govOp{Type: "ban", Target: targetFpr, Name: sanitizeReason(reason)}); err != nil {
		return err
	}
	return s.removeMemberByFingerprint(guildID, targetFpr)
}

// KickMember throws a member out: the signed record first, then the MLS
// eviction. Requires manage-members.
//
// The ORDER is the point. The commit alone is a fact about one epoch, and the
// member it evicts is the one peer that cannot apply it — so their client
// correctly concludes it can no longer read the guild and asks to be re-added,
// down the same door a new joiner uses. Writing the record first means that
// request meets a guild which already knows the answer, on every member's
// device, whether or not they were online for the commit.
func (s *Service) KickMember(guildID, targetFpr, reason string) error {
	if !s.canManageMembers(guildID) {
		return fmt.Errorf("app: you don't have permission to remove members")
	}
	if err := s.mintBarred(guildID); err != nil {
		return err
	}
	if targetFpr == "" {
		return fmt.Errorf("app: no member given")
	}
	if targetFpr == s.effectiveOwner(guildID) {
		return fmt.Errorf("app: the owner cannot be removed")
	}
	if targetFpr == s.id.Fingerprint() {
		return fmt.Errorf("app: use Leave to remove yourself")
	}
	if !s.outranks(guildID, s.id.Fingerprint(), targetFpr) {
		return errOutranked
	}
	// The heir designation and the roles go BEFORE the kick. A kicked member
	// keeps their key, and the fold asks a signer only whether they hold the
	// permission, not whether the log has put them out (docs/DESIGN.md 7.4).
	// Revoked after the kick, there is a stretch of the order in which they
	// are out and still hold a role, or still the heir, and the signer picks
	// an op's place in the order: a readmit of themselves placed there folds
	// on every build, and so does a claim. Revoked first, any op they place
	// after the kick meets a signer with nothing to sign with.
	if s.GuildHeir(guildID) == targetFpr && s.IsGuildOwner(guildID, s.id.Fingerprint()) {
		if err := s.ClearHeir(guildID); err != nil {
			return err
		}
	}
	if err := s.stripRoles(guildID, targetFpr); err != nil {
		return fmt.Errorf("app: could not revoke their roles, so they were not kicked: %w", err)
	}
	if err := s.issueGovOp(guildID, govOp{Type: "remove_member", Target: targetFpr, Name: sanitizeReason(reason)}); err != nil {
		return fmt.Errorf("app: their roles were revoked, but the kick itself failed; try again: %w", err)
	}
	return s.removeMemberByFingerprint(guildID, targetFpr)
}

// ReadmitMember lifts a kick so the person can come back through the ordinary
// invite. It does not invite them and it does not lift a ban — it reopens the
// door, which is the whole difference between "kicked" and "banned".
func (s *Service) ReadmitMember(guildID, targetFpr string) error {
	if !s.canManageMembers(guildID) {
		return fmt.Errorf("app: you don't have permission to manage members")
	}
	if err := s.mintBarred(guildID); err != nil {
		return err
	}
	if targetFpr == "" {
		return fmt.Errorf("app: no member given")
	}
	if s.isBanned(guildID, targetFpr) {
		return fmt.Errorf("app: they're banned — lift the ban first")
	}
	// Whatever the kick could not strip (its issuer lacked manage-roles) goes
	// now, so the person comes back as a member and is promoted deliberately.
	_ = s.stripRoles(guildID, targetFpr)
	return s.issueGovOp(guildID, govOp{Type: "readmit", Target: targetFpr})
}

// TransferOwnership hands the guild to another member.
// It is ONE signed governance op: the MLS group is untouched (nobody joins,
// leaves, or re-keys), so messages and calls flow straight through it. The
// issue-side checks here are a courtesy; ingest re-checks membership and
// replay re-checks the owner chain on EVERY peer, so a client that skips
// this function convinces nobody (receive-side doctrine).
func (s *Service) TransferOwnership(guildID, targetFpr string) error {
	self := s.id.Fingerprint()
	if targetFpr == "" {
		return fmt.Errorf("app: no member chosen")
	}
	if !s.IsGuildOwner(guildID, self) {
		return fmt.Errorf("app: only the owner can transfer ownership")
	}
	if targetFpr == self {
		return fmt.Errorf("app: you already own this guild")
	}
	if !s.guildHasMember(guildID, targetFpr) {
		return fmt.Errorf("app: ownership can only be handed to a current member")
	}
	return s.issueGovOp(guildID, govOp{Type: "transfer_owner", Target: targetFpr})
}

// GuildHeir returns the fingerprint the current owner named as heir
// ("" = none). Derived from replay, so every peer reads the same answer.
func (s *Service) GuildHeir(guildID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if st, ok := s.govState[guildID]; ok {
		return st.heir
	}
	return ""
}

// SetHeir pre-authorizes a member to claim ownership of the guild (owner
// only). BE CLEAR ABOUT WHAT THIS IS: the heir can cash it AT ANY TIME, not
// just "if the owner disappears" — a liveness gate is unimplementable in a
// partitioned P2P network without risking two crowned owners, so we don't
// pretend to have one. The owner can revoke (ClearHeir) any time before it's
// used. Issue-side checks are a courtesy; ingest re-checks membership and
// replay re-checks the owner's signature on EVERY peer.
func (s *Service) SetHeir(guildID, targetFpr string) error {
	self := s.id.Fingerprint()
	if targetFpr == "" {
		return fmt.Errorf("app: no member chosen")
	}
	if !s.IsGuildOwner(guildID, self) {
		return fmt.Errorf("app: only the owner can name an heir")
	}
	if targetFpr == self {
		return fmt.Errorf("app: you already own this guild")
	}
	if !s.guildHasMember(guildID, targetFpr) {
		return fmt.Errorf("app: the heir must be a current member")
	}
	return s.issueGovOp(guildID, govOp{Type: "set_heir", Target: targetFpr})
}

// ClearHeir revokes the standing heir designation (owner only). An empty
// Target on a set_heir IS the revocation — one op type, one replay rule.
func (s *Service) ClearHeir(guildID string) error {
	if !s.IsGuildOwner(guildID, s.id.Fingerprint()) {
		return fmt.Errorf("app: only the owner can revoke an heir")
	}
	return s.issueGovOp(guildID, govOp{Type: "set_heir"})
}

// ClaimOwnership is the heir cashing the owner's pre-authorization: one signed
// governance op, MLS untouched, exactly like TransferOwnership but initiated
// by the successor. Replay only honors it when the signer matches the live
// designation, so a non-heir issuing this convinces nobody.
func (s *Service) ClaimOwnership(guildID string) error {
	self := s.id.Fingerprint()
	if s.IsGuildOwner(guildID, self) {
		return fmt.Errorf("app: you already own this guild")
	}
	if s.GuildHeir(guildID) != self {
		return fmt.Errorf("app: the owner has not named you their heir")
	}
	return s.issueGovOp(guildID, govOp{Type: "claim_heir"})
}

// UnbanMember lifts a ban. Requires manage-members.
func (s *Service) UnbanMember(guildID, targetFpr string) error {
	if !s.canManageMembers(guildID) {
		return fmt.Errorf("app: you don't have permission to unban members")
	}
	return s.issueGovOp(guildID, govOp{Type: "unban", Target: targetFpr})
}

// MuteMember times a member out for the given number of minutes (advisory —
// honest clients drop a muted member's messages until it lifts). Requires
// mute-members. minutes < 0 (MuteNoEnd) mutes with no end: until someone
// unmutes them, which is how a bot is made listen-only.
func (s *Service) MuteMember(guildID, targetFpr string, minutes int, reason string) error {
	if !s.hasPerm(guildID, PermMuteMembers) {
		return fmt.Errorf("app: you don't have permission to mute members")
	}
	if !s.outranks(guildID, s.id.Fingerprint(), targetFpr) {
		return errOutranked
	}
	until := muteDeadline(time.Now(), minutes)
	return s.issueGovOp(guildID, govOp{Type: "mute", Target: targetFpr, Until: until, Name: sanitizeReason(reason)})
}

// muteDeadline turns a picked duration into the unix second the mute lifts.
//
// 0 is the old default of ten minutes. A finite mute is clamped to a week HERE
// as well as in the UI, so a hand-made call cannot write a timed mute that
// outlives the guild — the replay stores whatever deadline the op names, and
// unlike slow mode there is no natural bound on a timestamp. The one mute
// past a week is the deliberate one, MuteNoEnd, and it is a fixed, named
// instant rather than "a very large number of minutes".
func muteDeadline(now time.Time, minutes int) int64 {
	if minutes < 0 {
		return MuteForever
	}
	if minutes == 0 {
		minutes = 10
	}
	if minutes > maxMuteMinutes {
		minutes = maxMuteMinutes
	}
	return now.Add(time.Duration(minutes) * time.Minute).Unix()
}

// maxMuteMinutes is one week — the longest timed mute the picker offers. Past
// this a timeout is really something else: a kick, or a mute with no end that
// says so.
const maxMuteMinutes = 7 * 24 * 60

// MuteNoEnd is the minutes value that asks for a mute with no end.
const MuteNoEnd = -1

// MuteForever is the deadline a mute with no end carries: the last second of
// 9999-12-31 UTC. Not MaxInt64: every client already treats Until as a date
// (it formats it, subtracts now from it, multiplies it by 1000 in JavaScript),
// and this one survives all of that. Clients that predate it simply see a
// mute that ends in the year 9999, which is the right behaviour.
const MuteForever int64 = 253402300799

// RetentionSeconds is the policy that applies to one channel, in seconds
// (0 = keep everything): the channel's override if it has one, else the
// guild-wide policy. Pass an empty channelID to read the guild-wide value
// itself rather than what any channel resolves to.
func (s *Service) RetentionSeconds(guildID, channelID string) int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.govState[guildID]
	if !ok {
		return 0
	}
	return s.retentionFor(st, channelID)
}

// SetRetention sets how long messages are kept, in seconds; 0 turns it off and
// keeps everything. channelID empty sets the guild-wide policy, otherwise it
// overrides that policy for one channel.
//
// This deletes other people's copies of the conversation on their machines, so
// it rides manage-guild rather than manage-channels. It is still only a request:
// there is no server to enforce it, an honest client prunes its own store, and a
// modified one can keep whatever it likes. Say that where the switch is, or the
// feature promises something it cannot deliver.
func (s *Service) SetRetention(guildID, channelID string, seconds int64) error {
	if !s.hasPerm(guildID, PermManageGuild) {
		return fmt.Errorf("app: you don't have permission to manage this guild")
	}
	if seconds < 0 {
		seconds = 0
	}
	return s.issueGovOp(guildID, govOp{Type: "retention", ChannelID: channelID, Seconds: seconds})
}

// retentionFor resolves the policy that applies to one channel, in seconds:
// the channel's own override, else the guild-wide policy, else 0 for "keep
// everything".
func (s *Service) retentionFor(st GuildState, channelID string) int64 {
	if v, ok := st.Retention[channelID]; ok {
		return v
	}
	return st.Retention[""]
}

// SetSlowMode sets a channel's posting interval (0 turns it off). A channel
// setting, so it rides manage-channels; enforcement is the same advisory
// two-legs mutes use — the sender's composer refuses, honest receivers drop.
func (s *Service) SetSlowMode(guildID, channelID string, seconds int64) error {
	if !s.hasPerm(guildID, PermManageChannels) {
		return fmt.Errorf("app: you don't have permission to manage channels")
	}
	if seconds < 0 {
		seconds = 0
	}
	if seconds > 21600 {
		seconds = 21600
	}
	return s.issueGovOp(guildID, govOp{Type: "slow_mode", ChannelID: channelID, Seconds: seconds})
}

// SlowModeSeconds is the channel's current interval (0 = off).
func (s *Service) SlowModeSeconds(guildID, channelID string) int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if st, ok := s.govState[guildID]; ok {
		return st.SlowMode[channelID]
	}
	return 0
}

// slowModeWait: how much longer fpr must wait before posting in channelID
// (0 = free to post). The owner and channel/message managers are exempt — the
// interval paces the room, not the people running it.
// slowKind is the slow-mode pacing key for a member's rows of one kind: the
// fingerprint alone for plain messages (what the composer counts down), and
// fingerprint|kind for every other posted kind, so each kind is paced on its
// own on the send side and the receive side alike. The caller prefixes the
// channel id.
func slowKind(fpr, kind string) string {
	if kind == "" {
		return fpr
	}
	return fpr + "|" + kind
}

func (s *Service) slowModeWait(guildID, channelID, fpr, kind string, at time.Time) time.Duration {
	interval := s.SlowModeSeconds(guildID, channelID)
	if interval <= 0 {
		return 0
	}
	if s.memberHasPerm(guildID, fpr, PermManageMessages) ||
		s.memberHasPerm(guildID, fpr, PermManageChannels) {
		return 0
	}
	s.mu.RLock()
	last := s.slowSeen[channelID+"|"+slowKind(fpr, kind)]
	s.mu.RUnlock()
	if last == 0 {
		return 0
	}
	if remaining := interval - (at.Unix() - last); remaining > 0 {
		return time.Duration(remaining) * time.Second
	}
	return 0
}

func (s *Service) noteSlowSend(channelID, fpr string, at time.Time) {
	s.mu.Lock()
	if at.Unix() > s.slowSeen[channelID+"|"+fpr] {
		s.slowSeen[channelID+"|"+fpr] = at.Unix()
	}
	s.mu.Unlock()
}

// UnmuteMember lifts a mute. Requires mute-members.
func (s *Service) UnmuteMember(guildID, targetFpr string) error {
	if !s.hasPerm(guildID, PermMuteMembers) {
		return fmt.Errorf("app: you don't have permission to unmute members")
	}
	return s.issueGovOp(guildID, govOp{Type: "unmute", Target: targetFpr})
}

// mutedUntil returns the unix time a member is muted until (0 if not muted).
func (s *Service) mutedUntil(guildID, fpr string) int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if st, ok := s.govState[guildID]; ok {
		return st.Muted[fpr]
	}
	return 0
}

// isMuted reports whether a member is currently muted in the guild.
func (s *Service) isMuted(guildID, fpr string) bool {
	return s.mutedUntil(guildID, fpr) > time.Now().Unix()
}

// MutedUntil is the exported accessor (0 = not muted).
func (s *Service) MutedUntil(guildID, fpr string) int64 { return s.mutedUntil(guildID, fpr) }

// removeMemberByFingerprint issues the MLS Remove for a present member. It
// matches on the ACCOUNT fingerprint (accountFingerprintOf), not the raw leaf
// hash, and removes EVERY matching leaf — a member with linked devices has one
// leaf per device (each a device cert), and a ban that removed only the first
// would leave the banned account still decrypting and posting from another
// device. Mirrors the account-scoped removal in the bridge.
//
// Any leaf that could not be removed is an error, even when others went: a
// kick reported as done while one device of the account can still read the
// guild is a kick the moderator will not think to repeat. Repeating it is
// safe; it removes whatever leaves are left.
func (s *Service) removeMemberByFingerprint(guildID, targetFpr string) error {
	creds, err := s.GuildMembers(guildID)
	if err != nil {
		return err
	}
	var firstErr error
	removed, failed := 0, 0
	for _, cred := range creds {
		if accountFingerprintOf(cred) != targetFpr {
			continue
		}
		if err := s.RemoveMember(guildID, cred); err != nil {
			failed++
			if firstErr == nil {
				firstErr = err
			}
		} else {
			removed++
		}
	}
	if firstErr != nil && removed > 0 {
		return fmt.Errorf("app: removed %d of this member's devices, but %d are still in the guild: %w", removed, failed, firstErr)
	}
	return firstErr
}

// govOpsFor returns the raw op log for a guild (for a sync payload).
func (s *Service) govOpsFor(guildID string) []json.RawMessage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]json.RawMessage, 0, len(s.govOps[guildID]))
	for _, o := range s.govOps[guildID] {
		raw, _ := json.Marshal(o)
		out = append(out, raw)
	}
	return out
}

// ingestGovOpsRaw folds a batch of raw ops (from a sync payload) into state,
// as one batch (see ingestGovOps).
func (s *Service) ingestGovOpsRaw(guildID string, raws []json.RawMessage) {
	ops := make([]govOp, 0, len(raws))
	for _, raw := range raws {
		var o govOp
		if json.Unmarshal(raw, &o) == nil {
			ops = append(ops, o)
		}
	}
	s.ingestGovOps(guildID, ops, false)
}

// govSigCache remembers which governance signatures have already been checked.
//
// Replay re-verifies every op on every fold, which is right — the fold must not
// trust its input — and expensive, because the log only grows and an Ed25519
// verification is tens of microseconds. An op's signature over its own bytes
// is a fact that cannot change, so it is checked once per process. The key is
// the signed bytes' hash AND the signature: two ops with the same content and
// different signatures (one of them forged) are different ops here, and the
// forged one is never mistaken for its twin.
type govSigCache struct {
	mu sync.Mutex
	ok map[string]bool
}

func (c *govSigCache) verify(o govOp) bool {
	key := o.hash() + ":" + string(o.Sig)
	c.mu.Lock()
	v, seen := c.ok[key]
	c.mu.Unlock()
	if seen {
		return v
	}
	v = o.verifySig()
	c.mu.Lock()
	if c.ok == nil {
		c.ok = map[string]bool{}
	}
	c.ok[key] = v
	c.mu.Unlock()
	return v
}

func isOwnerCred(ownerID, cred []byte) bool {
	return len(ownerID) > 0 && string(ownerID) == string(cred)
}
