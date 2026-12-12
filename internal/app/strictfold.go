package app

import (
	mrand "math/rand/v2"
	"sort"
	"strings"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
)

// strictfold.go closes the governance backdating hole for channel access.
//
// The log is ordered by Seq, and Seq is a field its author picks. The live
// path refuses an op older than one it already holds from the same signer
// (ingestGovOps), but the sync path cannot, so a FORMER moderator with a
// modified client can sign an op dated inside his old tenure and every node
// folds it while he still had the power. For roles and bans that is a known,
// documented bound. For channel access it is the whole claim: "an excluded
// account cannot read" is false if an ex-admin can backdate his way back in.
//
// The fix is a seal. When an account's authority is reduced, someone who
// outranks it signs a seal op naming it and listing the hashes of its ops the
// sealer holds. From then on, in the STRICT fold, an op by that account
// positioned before the seal and not listed in it is void. Whatever the
// demoted account signs afterwards and dates into the past lands before the
// seal, is not listed, and changes nothing.
//
// The strict fold is used for channel access only. Roles, bans and everything
// else keep folding exactly as they do on every build, so there is no split
// between old and new builds anywhere else. With no seal in the log the strict
// fold is the normal fold (TestStrictFoldNoSealsIsNormal).
//
// The rule fails closed: an op the account really issued, but which had not
// reached the sealer, is void for channel access too. Revocation beats
// concurrent use.

// sealHashLen is how much of an op hash a seal lists: 128 bits, so a demoted
// signer cannot grind a backdated op whose hash collides with a listed one.
const sealHashLen = 32 // hex characters

// maxSealList bounds a seal's list.
const maxSealList = 20000

func sealHash(o govOp) string { return o.hash()[:sealHashLen] }

// sealAuthority is the set of bits that make an account worth sealing, and
// that a sealer must hold (with rank) to seal someone.
const sealAuthority = PermManageMembers | PermManageRoles | PermManageGuild | PermManageChannels |
	PermManageMessages | PermMuteMembers

// authority is what a seal protects: whether an account could sign ops that
// change state. Ranks matter because they bound what a role holder may touch.
type authority struct {
	owner bool
	perms Permission
	top   int
}

func (st *GuildState) authorityOf(cur, fpr string) authority {
	// A banned or removed account has none, whatever roles it still holds.
	if fpr != cur && (st.Banned[fpr] || st.Removed[fpr]) {
		return authority{}
	}
	return authority{owner: fpr == cur, perms: st.permsOf(cur, fpr) & sealAuthority, top: st.topPosition(cur, fpr)}
}

// reduced reports whether b is less than a: ownership lost, a bit lost, or a
// lower rank while still holding a bit.
func (a authority) reducedTo(b authority) bool {
	if a.owner && !b.owner {
		return true
	}
	if a.owner {
		return false
	}
	if a.perms&^b.perms != 0 {
		return true
	}
	return a.perms != 0 && b.top < a.top
}

// affectedBy names the accounts whose authority an op can change.
func (st *GuildState) affectedBy(cur string, o govOp) []string {
	switch o.Type {
	case "role_assign", "ban", "remove_member":
		return []string{o.Target}
	case "role_upsert", "role_delete":
		var out []string
		for fpr, rs := range st.MemberRoles {
			if containsStr(rs, o.RoleID) {
				out = append(out, fpr)
			}
		}
		sort.Strings(out)
		return out
	case "transfer_owner", "claim_heir":
		return []string{cur}
	}
	return nil
}

// validSealer reports whether signer may seal target at this point: the
// owner may seal anyone else; otherwise only a Manage Guild holder who
// outranks the target. (A Mute-only junior who could seal a retired admin
// with an empty list voided everything the admin had done, review C2.)
func (st *GuildState) validSealer(cur, signer, target string) bool {
	if target == "" || target == signer || target == cur {
		return false
	}
	if signer == cur {
		return true
	}
	return st.permsOf(cur, signer)&PermManageGuild != 0 && st.topPosition(cur, signer) > st.topPosition(cur, target)
}

// maySeal reports whether an account could ever seal: the owner, or a holder
// of Manage Guild. The normal fold records it (GuildState.Sealers); a seal from
// anyone else is refused at ingest and never considered by the strict fold.
func (st *GuildState) maySeal(cur, fpr string) bool {
	return fpr == cur || st.permsOf(cur, fpr)&PermManageGuild != 0
}

func parseSealList(name string) map[string]bool {
	out := map[string]bool{}
	if name == "" {
		return out
	}
	parts := strings.Split(name, ",")
	if len(parts) > maxSealList {
		return nil
	}
	for _, p := range parts {
		if len(p) != sealHashLen {
			return nil
		}
		out[p] = true
	}
	return out
}

// applySealOp is the NORMAL fold's view of a seal: audit only. It records that
// an authorized member sealed someone and changes nothing.
func (st *GuildState) applySealOp(cur, signer string, o govOp) bool {
	if st.guildID == "" || o.Color != guildBinding(st.guildID) {
		return false
	}
	if parseSealList(o.Name) == nil {
		return false
	}
	return st.validSealer(cur, signer, o.Target)
}

// strictResult is the strict fold's output: the state channel access is judged
// from, plus what the sealing machinery needs.
type strictResult struct {
	st GuildState
	// needsSeal: accounts whose authority was reduced after their last
	// effective seal (or ever, with no seal) — the ones still able to backdate.
	needsSeal map[string]bool
	// lastSeal: index into ordered of each account's last effective seal.
	lastSeal map[string]int
	// reducedAt: index of the op that last reduced each account in needsSeal.
	reducedAt map[string]int
	ordered   []govOp
	skipped   map[int]bool
	// sealers: accounts that ever held seal authority in the normal fold.
	sealers map[string]bool
}

// Bounds on the strict fold (review C3). A seal costs a fold to check, so the
// number considered is capped per signer and per guild, and the total work is
// budgeted. Past the budget the remaining seals are presumed valid: that can
// only skip more, and skipping fails closed for channel access.
const (
	maxSealsPerSigner = 16
	maxSealsPerGuild  = 256
	strictWorkBudget  = 400_000 // op applications across all passes, about a second
	maxUnskipRounds   = 6
)

// replayStrict folds ops as replayGuildOpsIn does, except that an op by S
// positioned before an accepted seal of S, listed by no accepted seal of S
// after it, and made while S held more authority than S holds at that seal,
// is skipped.
//
// Which seals are accepted is decided monotonically, in log order. A seal joins
// only if every seal of the resulting set is valid in the fold that presumes
// exactly that set, a seal may presume itself, and a seal once accepted is
// never dropped. So a bogus seal added later can never disable a good one
// (review C1): it is either consistent with every seal already in, or it is
// left out. A seal skipped by a later seal of its own signer is simply not
// effective.
//
// A channel_access op that ends up skipped never opens anything: the channel
// keeps the record that survives, or becomes owner-only (failClosed).
func replayStrict(guildID string, owner []byte, ops []govOp, verify func(govOp) bool) strictResult {
	var ordered []govOp
	for _, o := range canonicalOps(ops) {
		if verify(o) {
			ordered = append(ordered, o)
		}
	}
	// The normal fold, once: it names who could ever seal.
	plain := strictPass(guildID, owner, ordered, nil, nil)
	lists := map[int]map[string]bool{}
	var cands []int
	perSigner := map[string]int{}
	for i, o := range ordered {
		if !isSeal(o, guildID) || o.Target == "" {
			continue
		}
		signer := o.signerFpr()
		if !plain.sealers[signer] || perSigner[signer] >= maxSealsPerSigner || len(cands) >= maxSealsPerGuild {
			continue
		}
		l := parseSealList(o.Name)
		if l == nil {
			continue
		}
		perSigner[signer]++
		lists[i] = l
		cands = append(cands, i)
	}
	if len(cands) == 0 {
		plain.result.sealers = plain.sealers
		return plain.result
	}
	accepted := map[int]bool{}
	work := len(ordered)
	var best *passOut
	for k, c := range cands {
		if work+len(ordered)*(maxUnskipRounds+1) > strictWorkBudget {
			// Out of budget: presume the rest valid. More skipping, fail closed.
			for _, r := range cands[k:] {
				accepted[r] = true
			}
			best = nil
			break
		}
		accepted[c] = true
		out, ok, cost := settle(guildID, owner, ordered, accepted, lists)
		work += cost
		if !ok {
			delete(accepted, c)
			continue
		}
		best = &out
	}
	if best == nil {
		out, _, _ := settle(guildID, owner, ordered, accepted, lists)
		best = &out
	}
	best.result.sealers = plain.sealers
	return best.result
}

// settle folds with a given seal set, then un-skips ops the effect rule spares
// (the target's authority at the seal is not lower than at the op), and folds
// again, until nothing changes or the rounds run out (then the skips stand).
// ok reports whether every effective seal of the set was valid.
func settle(guildID string, owner []byte, ordered []govOp, accepted map[int]bool, lists map[int]map[string]bool) (passOut, bool, int) {
	spared := map[int]bool{}
	cost := 0
	var out passOut
	for round := 0; round <= maxUnskipRounds; round++ {
		out = strictPass(guildID, owner, ordered, &sealSet{accepted: accepted, lists: lists}, spared)
		cost += len(ordered)
		if !out.valid {
			return out, false, cost
		}
		grew := false
		for i, js := range out.skippedBy {
			if spared[i] {
				continue
			}
			reduced := false
			for _, j := range js {
				if out.authAt[i].reducedTo(out.authAt[j]) {
					reduced = true
					break
				}
			}
			if !reduced {
				spared[i] = true
				grew = true
			}
		}
		if !grew {
			break
		}
	}
	return out, true, cost
}

func isSeal(o govOp, guildID string) bool {
	return o.Type == "seal" && o.Color == guildBinding(guildID)
}

// sealSet is the seals a pass presumes, with their parsed lists.
type sealSet struct {
	accepted map[int]bool
	lists    map[int]map[string]bool
}

type passOut struct {
	result strictResult
	// valid: every effective seal's sealer was valid at its position.
	valid bool
	// sealers: who could ever seal, by this pass (the normal fold's answer
	// when the set is nil).
	sealers map[string]bool
	// skippedBy: op index -> the effective seals of its signer after it.
	skippedBy map[int][]int
	// authAt: the authority of an op's signer just before it, and of a seal's
	// target at the seal.
	authAt map[int]authority
}

func strictPass(guildID string, owner []byte, ordered []govOp, set *sealSet, spared map[int]bool) passOut {
	// Backwards: which ops are skipped. An op is saved if any effective seal
	// of its signer after it lists it; a seal that is itself skipped is not
	// effective.
	skip := map[int]bool{}
	skippedBy := map[int][]int{}
	after := map[string][]int{} // target -> effective seals after i, nearest first
	if set != nil {
		for i := len(ordered) - 1; i >= 0; i-- {
			o := ordered[i]
			signer := o.signerFpr()
			if js := after[signer]; len(js) > 0 && !spared[i] {
				listed := false
				for _, j := range js {
					if set.lists[j][sealHash(o)] {
						listed = true
						break
					}
				}
				if !listed {
					skip[i] = true
					skippedBy[i] = js
				}
			}
			if !skip[i] && set.accepted[i] {
				after[o.Target] = append([]int{i}, after[o.Target]...)
			}
		}
	}

	cur := identity.FingerprintOf(owner)
	st := newGuildState()
	st.guildID = guildID
	st.bindFloor = bindFloorOf(guildID, ordered, func(govOp) bool { return true })
	needs := map[string]bool{}
	reducedAt := map[string]int{}
	last := map[string]int{}
	sealers := map[string]bool{cur: true}
	authAt := map[int]authority{}
	valid := true
	accessSkipped := map[string]int{} // channel -> last voided access op
	accessApplied := map[string]int{} // channel -> last applied access op
	for i, o := range ordered {
		signer := o.signerFpr()
		if set != nil {
			if len(skippedBy[i]) > 0 || (skip[i] == false && set.accepted[i]) {
				authAt[i] = st.authorityOf(cur, signer)
			}
		}
		if skip[i] {
			if o.Type == "channel_access" {
				accessSkipped[o.ChannelID] = i
			}
			continue
		}
		if set != nil && set.accepted[i] {
			authAt[i] = st.authorityOf(cur, o.Target)
			if !st.validSealer(cur, signer, o.Target) {
				valid = false
			}
			delete(needs, o.Target)
			last[o.Target] = i
			continue
		}
		// Inside the strict fold an account without standing (banned or
		// removed) acts on nothing, whatever roles it still holds: that is
		// what authorityOf says, and the effect rule must agree with it.
		if set != nil && signer != cur && (st.Banned[signer] || st.Removed[signer]) {
			continue
		}
		// Inside the strict fold a ban or kick needs rank, like everything
		// else that touches a member: a demoted moderator's backdated ban
		// on his own sealer must not be what unseats the seal (review C1).
		if set != nil && (o.Type == "ban" || o.Type == "remove_member") && signer != cur &&
			st.topPosition(cur, signer) <= st.topPosition(cur, o.Target) {
			continue
		}
		affected := st.affectedBy(cur, o)
		before := make([]authority, len(affected))
		for k, f := range affected {
			before[k] = st.authorityOf(cur, f)
		}
		if !st.applyGovOp(&cur, o) {
			continue
		}
		if o.Type == "channel_access" {
			accessApplied[o.ChannelID] = i
		}
		for k, f := range affected {
			if f == "" {
				continue
			}
			now := st.authorityOf(cur, f)
			if before[k].reducedTo(now) {
				needs[f] = true
				reducedAt[f] = i
			}
			if st.maySeal(cur, f) {
				sealers[f] = true
			}
		}
		sealers[cur] = true
		if (o.Type == "ban" || o.Type == "remove_member") && before != nil && (before[0].perms != 0 || before[0].owner) {
			needs[o.Target] = true
			reducedAt[o.Target] = i
		}
	}
	st.owner = cur
	voided := map[string]bool{}
	for ch, i := range accessSkipped {
		if j, ok := accessApplied[ch]; !ok || j < i {
			voided[ch] = true
		}
	}
	failClosed(&st, voided)
	return passOut{
		result:    strictResult{st: st, needsSeal: needs, reducedAt: reducedAt, lastSeal: last, ordered: ordered, skipped: skip},
		valid:     valid,
		sealers:   sealers,
		skippedBy: skippedBy,
		authAt:    authAt,
	}
}

// ownerOnly is the record a channel falls back to when a change to it was
// voided and nothing restrictive survives: only the owner may read.
var ownerOnly = ChanACL{View: AccessRule{Mode: accessOnly}, Send: AccessRule{Mode: accessOpen}}

// failClosed makes sure a voided channel_access op never leaves its channel
// more open than a record someone validly set. It acts only where the voided
// op is the channel's latest access change: the surviving record stands if it
// restricts, and otherwise the channel is owner-only until someone with the
// authority sets it again (a later valid op is the latest, and stands).
func failClosed(st *GuildState, voided map[string]bool) {
	for ch := range voided {
		if a, ok := st.ChanAccess[ch]; ok && !a.View.isOpen() {
			continue
		}
		st.ChanAccess[ch] = ownerOnly
	}
}

// sealListFor is what a seal of target issued now should list: the hashes of
// target's ops after its last effective seal, in log order.
//
// seen, when given, says when this node first saw an op (0: before anything).
// An op positioned before the reduction but first seen after it is exactly
// what a backdater sends: it is left out, and so voided (review P2).
func (r strictResult) sealListFor(target string, seen ...func(hash string) uint64) string {
	var cut uint64
	red, hasRed := r.reducedAt[target]
	if len(seen) > 0 && hasRed {
		cut = seen[0](r.ordered[red].hash())
	}
	start := 0
	if j, ok := r.lastSeal[target]; ok {
		start = j + 1
	}
	var hs []string
	for i := start; i < len(r.ordered); i++ {
		if r.ordered[i].signerFpr() == target {
			if cut > 0 && i < red && seen[0](r.ordered[i].hash()) > cut {
				continue
			}
			hs = append(hs, sealHash(r.ordered[i]))
		}
	}
	if len(hs) > maxSealList {
		hs = hs[len(hs)-maxSealList:]
	}
	return strings.Join(hs, ",")
}

// Sealing delays. The node that issued a reduction seals at once, after its op
// is published. Every other node that could seal waits, so that one seal, not
// one per moderator, is the usual outcome: the owner briefly, anyone else
// longer and at a random point, re-checking before it signs.
var (
	sealDelayOwner = 3 * time.Second
	sealDelayOther = 20 * time.Second
	sealJitter     = 20 * time.Second
)

// sealsDue lists the seals this node may issue now: accounts whose authority
// was reduced with no effective seal since, that this node can validly seal.
func (s *Service) sealsDue(guildID string) (targets, lists []string) {
	if s.id == nil {
		return nil, nil
	}
	self := s.id.Fingerprint()
	s.mu.RLock()
	defer s.mu.RUnlock()
	r := s.govStrict[guildID]
	if r == nil || s.ownerUnverified[guildID] {
		return nil, nil
	}
	st := r.st
	for f := range r.needsSeal {
		if st.validSealer(st.owner, self, f) {
			targets = append(targets, f)
		}
	}
	sort.Strings(targets)
	seen := func(h string) uint64 { return s.govSeen[h] }
	for _, f := range targets {
		lists = append(lists, r.sealListFor(f, seen))
	}
	return targets, lists
}

// issueSeals signs every seal sealsDue names.
func (s *Service) issueSeals(guildID string) {
	targets, lists := s.sealsDue(guildID)
	for i, f := range targets {
		_ = s.issueGovOp(guildID, govOp{Type: "seal", Target: f, Name: lists[i], Color: guildBinding(guildID)})
	}
}

// scheduleSealCheck runs issueSeals after the delay for this node's rank, once
// per guild at a time.
func (s *Service) scheduleSealCheck(guildID string) {
	if s.id == nil {
		return
	}
	s.mu.Lock()
	if s.govStrict[guildID] == nil || len(s.govStrict[guildID].needsSeal) == 0 {
		s.mu.Unlock()
		return
	}
	if s.sealTimers == nil {
		s.sealTimers = map[string]bool{}
	}
	if s.sealTimers[guildID] {
		s.mu.Unlock()
		return
	}
	s.sealTimers[guildID] = true
	delay := sealDelayOther + time.Duration(mrand.Int64N(int64(sealJitter)+1))
	if s.effectiveOwnerLocked(guildID) == s.id.Fingerprint() {
		delay = sealDelayOwner
	}
	s.mu.Unlock()
	time.AfterFunc(delay, func() {
		s.mu.Lock()
		delete(s.sealTimers, guildID)
		s.mu.Unlock()
		if s.ctx.Err() != nil {
			return
		}
		s.issueSeals(guildID)
	})
}

// sealIngestOKLocked decides whether a seal op may enter the log: its signer
// ever held seal authority (the strict fold's normal pass records who), and
// the signer and the guild are under their caps. Caller holds s.mu.
func (s *Service) sealIngestOKLocked(guildID string, o govOp) bool {
	signer := o.signerFpr()
	if r := s.govStrict[guildID]; r != nil && r.sealers != nil {
		if !r.sealers[signer] {
			return false
		}
	} else if st, ok := s.govState[guildID]; !ok || !st.maySeal(s.effectiveOwnerLocked(guildID), signer) {
		return false
	}
	mine, all := 0, 0
	for _, x := range s.govOps[guildID] {
		if x.Type == "seal" {
			all++
			if x.signerFpr() == signer {
				mine++
			}
		}
	}
	return mine < 4*maxSealsPerSigner && all < 2*maxSealsPerGuild
}
