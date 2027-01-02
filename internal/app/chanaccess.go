package app

import (
	"bytes"
	"encoding/json"
	"os"
	"sort"

	"github.com/ZahakJ/concord/internal/domain"
)

// chanaccess.go is the pure core of per-channel access: the access record a
// channel_access op carries, the bot marks bot_mark ops set, and the two
// questions every other lane asks of them, CanSee and CanSend.
//
// The two rights are enforced differently and the difference matters:
//
//   - VIEW is cryptographic. The allowed account set of a channel (CanSee over
//     the MLS roster) is exactly who a channel key is wrapped to (chanseal), so
//     an account outside it cannot read the channel whatever its client does.
//   - SEND is advisory, like a guild mute. Honest clients drop a message from
//     an account denied send and refuse to send one themselves; a modified
//     client can still post, and honest clients still drop it. A "listener"
//     role denied send is a per-channel mute.
//
// Both rights share one rule shape, one precedence and one evaluator, so a mute
// and an exclusion are the same sentence with a different verb.

// chanAccessEnabled gates ISSUING the new ops (and so the settings screen).
// On by default; CONCORD_CHANNEL_ACCESS=0 turns it off. Folding the ops and
// enforcing what they say does not depend on it: a build that knows the rule
// follows the log, and with no op in the log every channel is open and every
// path runs exactly as before.
var chanAccessEnabled = os.Getenv("CONCORD_CHANNEL_ACCESS") != "0"

// Access modes.
const (
	accessOpen = "open" // everyone in the guild
	accessDeny = "deny" // everyone except the denied
	accessOnly = "only" // only the allowed
)

// Caps, enforced in replay so a hand-made op folds the same everywhere.
const (
	maxAccessRoles  = 64  // role ids per rule, deny and allow together
	maxAccessPeople = 256 // fingerprints per rule, deny and allow together
	maxAccessIDLen  = 64  // one role id or fingerprint
	maxAccessRecord = 48 << 10
)

// AccessRule is one right's rule. Bots means "deny accounts a moderator has
// marked as bots"; it applies in both deny and only modes.
type AccessRule struct {
	Mode        string   `json:"m"`
	Bots        bool     `json:"b,omitempty"`
	DenyRoles   []string `json:"dr,omitempty"`
	DenyPeople  []string `json:"dp,omitempty"`
	AllowRoles  []string `json:"ar,omitempty"`
	AllowPeople []string `json:"ap,omitempty"`
}

// ChanACL is a channel's access record: who may read it, and who may post.
// Send is judged only for accounts that may view.
type ChanACL struct {
	View AccessRule `json:"v"`
	Send AccessRule `json:"s"`
}

func (r AccessRule) isOpen() bool { return r.Mode == accessOpen }

// Restricted reports whether the record limits who may read the channel,
// which is what decides whether its messages are sealed.
func (a ChanACL) Restricted() bool { return !a.View.isOpen() }

// open reports whether the record changes nothing at all.
func (a ChanACL) open() bool { return a.View.isOpen() && a.Send.isOpen() }

func sortedUnique(s []string) bool {
	for i := range s {
		if s[i] == "" || len(s[i]) > maxAccessIDLen {
			return false
		}
		if i > 0 && s[i] <= s[i-1] {
			return false
		}
	}
	return true
}

func (r AccessRule) valid() bool {
	switch r.Mode {
	case accessOpen:
		// Everyone: nothing else may be said, so "open" has one spelling.
		return !r.Bots && len(r.DenyRoles)+len(r.DenyPeople)+len(r.AllowRoles)+len(r.AllowPeople) == 0
	case accessDeny:
		if len(r.AllowRoles) > 0 {
			return false // allowRoles means something only in "only"
		}
	case accessOnly:
	default:
		return false
	}
	if len(r.DenyRoles)+len(r.AllowRoles) > maxAccessRoles ||
		len(r.DenyPeople)+len(r.AllowPeople) > maxAccessPeople {
		return false
	}
	return sortedUnique(r.DenyRoles) && sortedUnique(r.DenyPeople) &&
		sortedUnique(r.AllowRoles) && sortedUnique(r.AllowPeople)
}

// encode is the canonical text of a record: what an issuing node puts in the
// op, and what parseChanACL insists on getting back byte for byte.
func (a ChanACL) encode() string {
	b, _ := json.Marshal(a)
	return string(b)
}

// normalize sorts and dedupes the lists so a caller can build a record in any
// order; encode of the result is canonical.
func (a ChanACL) normalize() ChanACL {
	norm := func(s []string) []string {
		if len(s) == 0 {
			return nil
		}
		out := append([]string(nil), s...)
		sort.Strings(out)
		w := 0
		for i, v := range out {
			if v == "" || (i > 0 && v == out[i-1]) {
				continue
			}
			out[w] = v
			w++
		}
		if w == 0 {
			return nil
		}
		return out[:w]
	}
	for _, r := range []*AccessRule{&a.View, &a.Send} {
		if r.Mode == "" {
			r.Mode = accessOpen
		}
		r.DenyRoles, r.DenyPeople = norm(r.DenyRoles), norm(r.DenyPeople)
		r.AllowRoles, r.AllowPeople = norm(r.AllowRoles), norm(r.AllowPeople)
	}
	return a
}

// parseChanACL reads a channel_access record and refuses anything that is not
// in canonical form: unknown fields, unsorted or repeated lists, oversized
// lists, an unknown mode. The refusal happens in replay, so every honest node
// refuses the same op.
func parseChanACL(s string) (ChanACL, bool) {
	if len(s) == 0 || len(s) > maxAccessRecord {
		return ChanACL{}, false
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(s)))
	dec.DisallowUnknownFields()
	var a ChanACL
	if err := dec.Decode(&a); err != nil || dec.More() {
		return ChanACL{}, false
	}
	if !a.View.valid() || !a.Send.valid() || a.encode() != s {
		return ChanACL{}, false
	}
	return a, true
}

// guildBinding is what the new ops carry in Color. govOp has no guild id and
// its signature covers none, so without this an op signed by someone who is an
// admin of two guilds could be lifted from one into the other.
func guildBinding(guildID string) string { return "g:" + guildID }

// accessSubject is what a rule is evaluated against: one account in one
// folded state.
func (st GuildState) ruleAllows(r AccessRule, fpr string) bool {
	if r.isOpen() {
		return true
	}
	if containsStr(r.DenyPeople, fpr) {
		return false
	}
	if containsStr(r.AllowPeople, fpr) {
		return true
	}
	if r.Bots && st.IsBot(fpr) {
		return false
	}
	held := st.MemberRoles[fpr]
	for _, rid := range r.DenyRoles {
		if _, live := st.Roles[rid]; live && containsStr(held, rid) {
			return false
		}
	}
	if r.Mode == accessOnly {
		for _, rid := range r.AllowRoles {
			if _, live := st.Roles[rid]; live && containsStr(held, rid) {
				return true
			}
		}
		return false
	}
	return true
}

// CanSee reports whether the account may read the channel, by this state.
// Precedence: the owner is always in; a kicked or banned account never is; then
// a rule about a person beats a rule about a class, and at the same level deny
// beats allow. A deleted role matches nobody. Bots are not let in by
// "everyone" when the rule denies bots.
func (st GuildState) CanSee(channelID, fpr string) bool {
	return st.canSeeByRecord(channelID, fpr) && st.botGate(channelID, fpr)
}

// canSeeByRecord is CanSee before the bot gate: the channel's own record.
func (st GuildState) canSeeByRecord(channelID, fpr string) bool {
	a, ok := st.ChanAccess[channelID]
	if !ok {
		return !st.held(channelID) || (fpr != "" && fpr == st.owner && !st.accessDisputed)
	}
	if a.View.isOpen() {
		return true
	}
	return st.accessFor(a.View, fpr)
}

// CanSend reports whether the account may post in the channel. Advisory: see
// the file comment. An account that may not view may not send either.
func (st GuildState) CanSend(channelID, fpr string) bool {
	if !st.botGate(channelID, fpr) {
		return false
	}
	a, ok := st.ChanAccess[channelID]
	if !ok {
		return !st.held(channelID) || (fpr != "" && fpr == st.owner && !st.accessDisputed)
	}
	if !a.View.isOpen() && !st.accessFor(a.View, fpr) {
		return false
	}
	if a.Send.isOpen() {
		return true
	}
	return st.accessFor(a.Send, fpr)
}

func (st GuildState) accessFor(r AccessRule, fpr string) bool {
	if fpr == "" {
		return false
	}
	if fpr == st.owner {
		return true
	}
	if st.Banned[fpr] || st.Removed[fpr] {
		return false
	}
	return st.ruleAllows(r, fpr)
}

// AllowedSet is the subset of roster (account fingerprints) that may read the
// channel, sorted. It is the recipient list a channel key must be wrapped to.
func (st GuildState) AllowedSet(channelID string, roster []string) []string {
	out := make([]string, 0, len(roster))
	for _, f := range roster {
		if st.CanSee(channelID, f) {
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out
}

// held reports whether a channel's record is held closed (see Held).
func (st GuildState) held(channelID string) bool {
	_, ok := st.Held[channelID]
	return ok
}

// maxThreadBinds bounds the parents bindings can give one thread.
const maxThreadBinds = 4

// threadBind is one thread_bind: the parent it ties the thread to, and who
// signed it (the owner of the day).
type threadBind struct {
	Parent, Signer string
}

// derivedParents are the restricted channels a thread's id was made under
// (domain.NewThreadID). Only restricted ones matter: an open parent narrows
// nothing.
func (st GuildState) derivedParents(channelID string) []string {
	var out []string
	for c := range st.ChanAccess {
		if domain.ThreadOf(channelID, c) {
			out = append(out, c)
		}
	}
	for c := range st.Held {
		if domain.ThreadOf(channelID, c) && !containsStr(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// isThread reports whether the fold knows channelID for a thread: bound to a
// parent, or made under a restricted one.
func (st GuildState) isThread(channelID string) bool {
	return len(st.ThreadBinds[channelID]) > 0 || len(st.derivedParents(channelID)) > 0
}

// isBindParent reports whether some binding names channelID as its parent.
func (st GuildState) isBindParent(channelID string) bool {
	for _, bs := range st.ThreadBinds {
		for _, b := range bs {
			if b.Parent == channelID {
				return true
			}
		}
	}
	return false
}

// boundTo reports whether a thread has a binding to parent.
func (st GuildState) boundTo(thread, parent string) bool {
	for _, b := range st.ThreadBinds[thread] {
		if b.Parent == parent {
			return true
		}
	}
	return false
}

// parentsOf is every parent a thread has: rec, the parent its channel record
// names; the restricted channel its id was made under; and those the owner's
// thread_bind ops name. The record is unsigned, so the last two are what hold
// when it is forged: a thread made under R stays R's whatever a record says
// (review T1), and an older thread the owner bound to R likewise.
func (st GuildState) parentsOf(channelID, rec string) []string {
	var ps []string
	if rec != "" && rec != channelID {
		ps = append(ps, rec)
	}
	if len(st.ChanAccess)+len(st.Held) > 0 {
		for _, p := range st.derivedParents(channelID) {
			if !containsStr(ps, p) {
				ps = append(ps, p)
			}
		}
	}
	for _, b := range st.ThreadBinds[channelID] {
		if !containsStr(ps, b.Parent) {
			ps = append(ps, b.Parent)
		}
	}
	return ps
}

// CanSeeIn is CanSee for a channel that may be a thread: the account must be
// able to read the channel and every parent it has.
func (st GuildState) CanSeeIn(channelID, rec, fpr string) bool {
	if !st.CanSee(channelID, fpr) {
		return false
	}
	for _, p := range st.parentsOf(channelID, rec) {
		if !st.CanSee(p, fpr) {
			return false
		}
	}
	return true
}

// CanSendIn is CanSend over the channel and every parent it has.
func (st GuildState) CanSendIn(channelID, rec, fpr string) bool {
	if !st.CanSend(channelID, fpr) {
		return false
	}
	for _, p := range st.parentsOf(channelID, rec) {
		if !st.CanSend(p, fpr) {
			return false
		}
	}
	return true
}

// RestrictedIn: sealed if the channel or any parent it has is restricted.
func (st GuildState) RestrictedIn(channelID, rec string) bool {
	if st.ChannelRestricted(channelID) {
		return true
	}
	for _, p := range st.parentsOf(channelID, rec) {
		if st.ChannelRestricted(p) {
			return true
		}
	}
	return false
}

// AllowedSetIn is AllowedSet by CanSeeIn.
func (st GuildState) AllowedSetIn(channelID, rec string, roster []string) []string {
	out := make([]string, 0, len(roster))
	for _, f := range roster {
		if st.CanSeeIn(channelID, rec, f) {
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out
}

// ChannelRestricted reports whether the channel's messages must be sealed.
func (st GuildState) ChannelRestricted(channelID string) bool {
	a, ok := st.ChanAccess[channelID]
	return ok && a.Restricted() || !ok && st.held(channelID)
}

// HasRecord reports whether the channel has an access record, counted or held.
func (st GuildState) HasRecord(channelID string) bool {
	_, ok := st.ChanAccess[channelID]
	return ok || st.held(channelID)
}

// ChannelACL returns the channel's record (open when there is none).
func (st GuildState) ChannelACL(channelID string) ChanACL {
	if a, ok := st.ChanAccess[channelID]; ok {
		return a
	}
	if a, ok := st.Held[channelID]; ok {
		return a
	}
	return ChanACL{View: AccessRule{Mode: accessOpen}, Send: AccessRule{Mode: accessOpen}}
}

// IsBot reports whether the owner has marked the account as a bot; a mark
// held from an earlier reign still counts.
func (st GuildState) IsBot(fpr string) bool { return st.Bots[fpr] || st.HeldBots[fpr] }

// BotOwner is the account the owner's mark says the bot belongs to, "" for a
// plain mark. Only a mark of this reign names one.
func (st GuildState) BotOwner(fpr string) string {
	if !st.Bots[fpr] {
		return ""
	}
	return st.BotOwners[fpr]
}

// cutReign is what a change of owner does to access (review O1): every record
// and bot decision so far is held, not counted, until the new owner signs it
// again. A former owner can still sign ops dated inside their own reign; this
// is why those can no longer decide anything. Thread bindings stay: they only
// ever narrow, and the new owner can unbind.
func (st *GuildState) cutReign(o govOp, from string) {
	st.handovers = append(st.handovers, handover{op: o, from: from})
	for c, a := range st.ChanAccess {
		st.Held[c] = a
	}
	st.ChanAccess = map[string]ChanACL{}
	for f := range st.BotDecided {
		st.HeldBots[f] = st.Bots[f]
	}
	st.Bots = map[string]bool{}
	st.BotDecided = map[string]bool{}
	st.BotOwners = map[string]string{}
	if st.BotAccess != nil {
		st.HeldBotAccess, st.heldBotAccessVer = st.BotAccess, st.BotAccessVer
		st.BotAccess, st.BotAccessVer = nil, 0
	}
}

// disputeAccess holds every record and mark, and closes every channel any
// access op names, to everyone (review G1): the device cannot tell which
// owner is real, so no owner's access op is followed and nothing that was
// restricted is sent open.
func (st *GuildState) disputeAccess(ops []govOp, verify func(govOp) bool) {
	for c, a := range st.ChanAccess {
		st.Held[c] = a
	}
	st.ChanAccess = map[string]ChanACL{}
	for f := range st.BotDecided {
		st.HeldBots[f] = st.Bots[f]
	}
	for f, b := range st.Bots {
		if b {
			st.HeldBots[f] = true
		}
	}
	st.Bots = map[string]bool{}
	st.BotDecided = map[string]bool{}
	st.BotOwners = map[string]string{}
	if st.BotAccess != nil {
		st.HeldBotAccess, st.heldBotAccessVer = st.BotAccess, st.BotAccessVer
		st.BotAccess, st.BotAccessVer = nil, 0
	}
	held := make(map[string]ChanACL, len(st.Held))
	for c, a := range st.Held {
		held[c] = a
	}
	st.holdNamedChannels(ops, verify)
	for c, a := range held {
		st.Held[c] = a
	}
	st.accessDisputed = true
}

// holdNamedChannels holds closed every channel an access op bound to this
// guild names, for a fold with no owner to judge them by (review L2): while
// the owner is unverified, a channel someone restricted must not read open.
func (st *GuildState) holdNamedChannels(ops []govOp, verify func(govOp) bool) {
	if st.guildID == "" {
		return
	}
	closed := ChanACL{View: AccessRule{Mode: accessOnly}, Send: AccessRule{Mode: accessOnly}}
	for _, o := range ops {
		// A bot_access op the fold cannot judge holds the bot rule closed:
		// no bot passes the gate until the owner is known (§3.3 rule 4).
		if o.Type == "bot_access" && o.Color == guildBinding(st.guildID) &&
			st.HeldBotAccess == nil && verify(o) {
			st.HeldBotAccess = heldBotAccessPlaceholder
		}
		if o.Type != "channel_access" || o.Color != guildBinding(st.guildID) ||
			o.ChannelID == "" || len(o.ChannelID) > maxAccessIDLen || !verify(o) {
			continue
		}
		if len(st.Held) >= maxHeldUnverified {
			return
		}
		st.Held[o.ChannelID] = closed
	}
}

// maxHeldUnverified bounds the channels an unverified fold holds closed.
const maxHeldUnverified = 4096

// applyChanAccessOp folds channel_access and bot_mark. Both are refused unless
// bound to this guild.
func (st *GuildState) applyChanAccessOp(cur, signer string, o govOp) bool {
	isOwner := signer == cur
	if st.accessOff || st.guildID == "" || o.Color != guildBinding(st.guildID) {
		return false
	}
	switch o.Type {
	case "channel_access":
		// The current owner only (cur follows transfer_owner and claim_heir).
		// Nothing but the owner's key makes the owner's signature, so no one
		// can backdate one: that is what lets channel access be judged from
		// the ordinary fold, with no seals and no second fold (review N1-N5).
		if !isOwner {
			return false
		}
		if o.ChannelID == "" || len(o.ChannelID) > maxAccessIDLen {
			return false
		}
		a, ok := parseChanACL(o.Name)
		if !ok {
			return false
		}
		if a.open() {
			delete(st.ChanAccess, o.ChannelID)
		} else {
			st.ChanAccess[o.ChannelID] = a
		}
		delete(st.Held, o.ChannelID)
	case "thread_bind", "thread_unbind":
		// Ties a thread made before thread ids named their parent to a
		// restricted channel (stage 7), so a forged record cannot open it.
		// The owner only (review T1, T2): a binding narrows who reads the
		// thread, and anyone else could use that to hide a thread of an
		// open channel. New threads need none (domain.NewThreadID).
		if !isOwner {
			return false
		}
		th, parent := o.ChannelID, o.Target
		if th == "" || parent == "" || th == parent || len(th) > maxAccessIDLen || len(parent) > maxAccessIDLen {
			return false
		}
		if o.Type == "thread_unbind" {
			if !st.boundTo(th, parent) {
				return false
			}
			var bs []threadBind
			for _, b := range st.ThreadBinds[th] {
				if b.Parent != parent {
					bs = append(bs, b)
				}
			}
			if len(bs) == 0 {
				delete(st.ThreadBinds, th)
			} else {
				st.ThreadBinds[th] = bs
			}
			return true
		}
		// The thread has no record of its own and is no binding's parent; the
		// parent is not itself a thread. No repeats, and few.
		if st.HasRecord(th) || st.isBindParent(th) || st.isThread(parent) ||
			st.boundTo(th, parent) || len(st.ThreadBinds[th]) >= maxThreadBinds {
			return false
		}
		bs := append(append([]threadBind(nil), st.ThreadBinds[th]...), threadBind{Parent: parent, Signer: signer})
		sort.Slice(bs, func(i, j int) bool { return bs[i].Parent < bs[j].Parent })
		st.ThreadBinds[th] = bs
	case "bot_mark":
		// The owner decides what is a bot, for the same reason as above: a
		// mark is what "keep bots out" acts on. A flag the bot set on itself
		// would be worthless: a hostile bot would not set it.
		if !isOwner {
			return false
		}
		if o.Target == "" || len(o.Target) > maxAccessIDLen {
			return false
		}
		if o.Add {
			st.Bots[o.Target] = true
		} else {
			delete(st.Bots, o.Target)
		}
		// Name may say whose bot it is, and only ever the signer: an owner
		// can call a bot their own and nobody else's. Any other Name is a
		// plain mark, as it is to a build that does not read Name, so every
		// build folds the same Bots. Name is an existing field: an older
		// build relays the op unchanged (govOp).
		if o.Add && o.Name != "" && o.Name == signer {
			st.BotOwners[o.Target] = signer
		} else {
			delete(st.BotOwners, o.Target)
		}
		st.BotDecided[o.Target] = true
		delete(st.HeldBots, o.Target)
	case "bot_access":
		// The owner of the day only (BOT-ACCESS.md §4): which bots read which
		// channels is decided by the one key nobody can backdate.
		return st.applyBotAccessOp(isOwner, o)
	default:
		return false
	}
	return true
}
