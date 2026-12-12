package app

import (
	"bytes"
	"encoding/json"
	"os"
	"sort"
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
// Folding them and enforcing what they say does not depend on it: a build that
// knows the rule follows the log, and with no op in the log every channel is
// open and every path runs exactly as before.
var chanAccessEnabled = os.Getenv("CONCORD_CHANNEL_ACCESS") == "1"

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
	if r.Bots && st.Bots[fpr] {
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
	a, ok := st.ChanAccess[channelID]
	if !ok || a.View.isOpen() {
		return true
	}
	return st.accessFor(a.View, fpr)
}

// CanSend reports whether the account may post in the channel. Advisory: see
// the file comment. An account that may not view may not send either.
func (st GuildState) CanSend(channelID, fpr string) bool {
	a, ok := st.ChanAccess[channelID]
	if !ok {
		return true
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

// maxThreadBinds bounds the parents bindings can give one thread.
const maxThreadBinds = 4

// threadBind is one thread_bind: the parent it ties the thread to, and who
// signed it.
type threadBind struct {
	Parent, Signer string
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
// names, and those signed thread_bind ops name. A channel whose record names
// no parent is not a thread and has none: bindings are for threads only, or a
// member who reads two channels could bind an open one under a restricted one
// and close it to everyone else.
func (st GuildState) parentsOf(channelID, rec string) []string {
	if rec == "" || rec == channelID {
		return nil
	}
	ps := []string{rec}
	for _, b := range st.ThreadBinds[channelID] {
		// A binding counts only from someone who reads the parent the record
		// names: a stranger to the thread cannot narrow it either. When the
		// record is forged (an open parent), everyone reads that, so the
		// honest binding still counts and keeps the thread closed.
		if b.Parent != rec && !containsStr(ps, b.Parent) && (b.Signer == st.owner || st.CanSee(rec, b.Signer)) {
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
	return ok && a.Restricted()
}

// ChannelACL returns the channel's record (open when there is none).
func (st GuildState) ChannelACL(channelID string) ChanACL {
	if a, ok := st.ChanAccess[channelID]; ok {
		return a
	}
	return ChanACL{View: AccessRule{Mode: accessOpen}, Send: AccessRule{Mode: accessOpen}}
}

// IsBot reports whether a moderator has marked the account as a bot.
func (st GuildState) IsBot(fpr string) bool { return st.Bots[fpr] }

// applyChanAccessOp folds channel_access and bot_mark. Both are refused unless
// bound to this guild.
func (st *GuildState) applyChanAccessOp(cur, signer string, o govOp) bool {
	isOwner := signer == cur
	if st.guildID == "" || o.Color != guildBinding(st.guildID) {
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
	case "thread_bind":
		// Ties a thread to a parent channel (stage 7). It can only narrow who
		// reads the thread: a thread is read by who may read EVERY parent it
		// has, so a binding nobody wanted cuts its audience, never widens it.
		// That is why the first binding need not win, and a backdated one
		// gains nothing. The signer must read the parent and the thread as it
		// stands, so a stranger to the thread cannot touch it.
		th, parent := o.ChannelID, o.Target
		if th == "" || parent == "" || th == parent || len(th) > maxAccessIDLen || len(parent) > maxAccessIDLen {
			return false
		}
		if len(st.ThreadBinds[parent]) > 0 || st.boundTo(th, parent) || len(st.ThreadBinds[th]) >= maxThreadBinds {
			return false // no chains, no repeats, bounded
		}
		if !st.CanSee(parent, signer) { // the owner passes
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
		st.BotDecided[o.Target] = true
	default:
		return false
	}
	return true
}
