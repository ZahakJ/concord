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

// validSealer reports whether signer may seal target at this point: the owner
// may seal anyone else; anyone else needs an authority bit and must outrank the
// target.
func (st *GuildState) validSealer(cur, signer, target string) bool {
	if target == "" || target == signer || target == cur {
		return false
	}
	if signer == cur {
		return true
	}
	return st.permsOf(cur, signer)&sealAuthority != 0 && st.topPosition(cur, signer) > st.topPosition(cur, target)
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
	ordered  []govOp
	skipped  map[int]bool
}

// replayStrict folds ops as replayGuildOpsIn does, except that an op by S
// positioned before an effective seal of S, and not listed in the nearest such
// seal, is skipped.
//
// "Effective" needs care, because whether a seal is valid depends on the state
// at its position, and that depends on which earlier ops were skipped — which
// depends on the seal. A demoted moderator who held manage-members could
// backdate a ban on his own sealer (bans carry no rank check), strip the
// sealer's roles, and so make the seal that should void the ban invalid. So
// seals are presumed valid: skips are decided from every seal not yet proven
// invalid, and a seal that turns out invalid in the fold that assumed it is
// disabled and the fold runs again. Each rerun disables one more seal, so it
// ends after at most one pass per seal, and in practice after one.
func replayStrict(guildID string, owner []byte, ops []govOp, verify func(govOp) bool) strictResult {
	var ordered []govOp
	for _, o := range canonicalOps(ops) {
		if verify(o) {
			ordered = append(ordered, o)
		}
	}
	disabled := map[int]bool{}
	for {
		res, bad := strictPass(guildID, owner, ordered, disabled)
		if bad < 0 {
			return res
		}
		disabled[bad] = true
	}
}

func isSeal(o govOp, guildID string) bool {
	return o.Type == "seal" && o.Color == guildBinding(guildID)
}

func strictPass(guildID string, owner []byte, ordered []govOp, disabled map[int]bool) (strictResult, int) {
	// Backwards: which ops are skipped. The nearest effective seal after an op
	// decides it; a seal that is itself skipped is not effective.
	skip := map[int]bool{}
	lists := map[int]map[string]bool{}
	next := map[string]int{} // signer fingerprint -> index of nearest effective seal after i
	for i := len(ordered) - 1; i >= 0; i-- {
		o := ordered[i]
		signer := o.signerFpr()
		if j, ok := next[signer]; ok && !lists[j][sealHash(o)] {
			skip[i] = true
		}
		if !skip[i] && !disabled[i] && isSeal(o, guildID) {
			if l := parseSealList(o.Name); l != nil && o.Target != "" {
				lists[i] = l
				next[o.Target] = i
			}
		}
	}

	cur := identity.FingerprintOf(owner)
	st := newGuildState()
	st.guildID = guildID
	needs := map[string]bool{}
	last := map[string]int{}
	for i, o := range ordered {
		if skip[i] {
			continue
		}
		signer := o.signerFpr()
		if _, effective := lists[i]; effective {
			if !st.validSealer(cur, signer, o.Target) {
				return strictResult{}, i
			}
			delete(needs, o.Target)
			last[o.Target] = i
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
		for k, f := range affected {
			if f != "" && before[k].reducedTo(st.authorityOf(cur, f)) {
				needs[f] = true
			}
		}
		// A ban or kick takes away the account's standing whatever its roles
		// (a kick strips none), so it counts as a reduction for anyone who
		// held authority.
		if (o.Type == "ban" || o.Type == "remove_member") && before != nil && (before[0].perms != 0 || before[0].owner) {
			needs[o.Target] = true
		}
	}
	st.owner = cur
	return strictResult{st: st, needsSeal: needs, lastSeal: last, ordered: ordered, skipped: skip}, -1
}

// sealListFor is what a seal of target issued now should list: the hashes of
// target's ops after its last effective seal, in log order.
func (r strictResult) sealListFor(target string) string {
	start := 0
	if j, ok := r.lastSeal[target]; ok {
		start = j + 1
	}
	var hs []string
	for i := start; i < len(r.ordered); i++ {
		if r.ordered[i].signerFpr() == target {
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
	for _, f := range targets {
		lists = append(lists, r.sealListFor(f))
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
