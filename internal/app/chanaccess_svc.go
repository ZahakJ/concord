package app

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/ZahakJ/concord/internal/domain"
)

// chanaccess_svc.go wires the pure access rules (chanaccess.go) into the
// service: the setters that issue the ops, and the reads every lane and the
// settings screen use. Every access decision goes through accessState, so there
// is one place that says WHICH fold access is judged from.

var errChanAccessOff = errors.New("app: per-channel access is not enabled in this build")

// accessStateLocked is the folded state channel access is judged from: the
// normal fold. Access ops count only when the current owner signed them
// (chanaccess.go), and nothing can backdate the owner's signature, so no
// second fold is needed. Caller holds s.mu (read).
func (s *Service) accessStateLocked(guildID string) (GuildState, bool) {
	st, ok := s.govState[guildID]
	if ok && s.ownerUnverified[guildID] {
		st.owner = ""
	}
	return st, ok
}

// canSeeChannel reports whether the account may read the channel of guildID.
// An unknown guild folds to "open": there is no record restricting anything.
func (s *Service) canSeeChannel(guildID, channelID, fpr string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.accessStateLocked(guildID)
	if !ok {
		return true
	}
	if st.owner == "" {
		st.owner = s.effectiveOwnerLocked(guildID)
	}
	return st.CanSeeIn(channelID, s.recordParentLocked(guildID, channelID), fpr)
}

// recordParentLocked is the parent a channel's record names: the forum or
// text channel a thread lives under, "" for anything else. Read whatever the
// record's Type says (a moderator can retype a channel, never re-parent it).
// Caller holds s.mu.
func (s *Service) recordParentLocked(guildID, channelID string) string {
	g := s.guilds[guildID]
	if g == nil {
		return ""
	}
	for i := range g.Channels {
		if g.Channels[i].ID == channelID {
			return g.Channels[i].Parent
		}
	}
	return ""
}

// canSendChannel is canSeeChannel for the advisory send right.
func (s *Service) canSendChannel(guildID, channelID, fpr string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.accessStateLocked(guildID)
	if !ok {
		return true
	}
	if st.owner == "" {
		st.owner = s.effectiveOwnerLocked(guildID)
	}
	return st.CanSendIn(channelID, s.recordParentLocked(guildID, channelID), fpr)
}

// channelRestricted reports whether messages in the channel must be sealed.
func (s *Service) channelRestricted(guildID, channelID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.accessStateLocked(guildID)
	return ok && st.RestrictedIn(channelID, s.recordParentLocked(guildID, channelID))
}

// ChannelAccessView is what the settings screen and the bridge read: the
// record, and who it adds up to among the guild's current members, computed by
// the same CanSee the node enforces with.
type ChannelAccessView struct {
	ACL        ChanACL  `json:"acl"`
	Restricted bool     `json:"restricted"`
	Allowed    []string `json:"allowed"`  // members who may read, sorted
	Excluded   []string `json:"excluded"` // members who may not, sorted
	Muted      []string `json:"muted"`    // members who may read but not post
	CanView    bool     `json:"canView"`  // this account
	CanSend    bool     `json:"canSend"`  // this account
	CanEdit    bool     `json:"canEdit"`  // this account may change the record
	Enabled    bool     `json:"enabled"`  // this build issues access ops
	// Legacy: the guild predates owners pinned by the guild's key, and no
	// access is enforced in it (review L1).
	Legacy bool `json:"legacy,omitempty"`
	// Held: the record is from an earlier owner, or the owner is unverified;
	// the channel is closed to all but the owner until the owner signs it
	// again (review O1, L2).
	Held bool `json:"held,omitempty"`
	// HeldAll is, for the owner only, every held record in the guild and the
	// number of held bot decisions: what the owner is asked to confirm when
	// their device did not hold it before the handover (review F2, F3).
	HeldAll *HeldAccess `json:"heldAll,omitempty"`
	// Disputed: this device refused a conflicting change of owner and holds
	// access closed until the user resolves it (review G1).
	Disputed bool `json:"disputed,omitempty"`
	// OldBuilds counts allowed members with a device last seen (since this
	// app started) on a build that cannot read sealed channels (D7).
	OldBuilds int `json:"oldBuilds"`
	// Bots is the members marked as bots, sorted: what "Bots" switches off.
	Bots []string `json:"bots"`
	// Sealed: the channel's messages travel sealed, by its own record or by
	// the guild's bot rule (BOT-ACCESS.md). BotReaders is every marked bot,
	// whether it may read the channel, and why, in the gate's words.
	Sealed     bool        `json:"sealed"`
	BotReaders []BotReader `json:"botReaders"`
}

// BotReader is one marked bot as a channel's screen shows it.
type BotReader struct {
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
	CanRead     bool   `json:"canRead"`
	// Reason: "granted", "every channel", "open to all", "channel rule",
	// "denied", "held", "owner".
	Reason string `json:"reason"`
	From   int64  `json:"from,omitempty"`
}

// ChannelAccess answers for one channel. preview, when non-nil, is a record not
// yet saved: the answer is what saving it would do, which is how the screen
// shows who would lose access before anyone clicks.
func (s *Service) ChannelAccess(guildID, channelID string, preview *ChanACL) ChannelAccessView {
	roster := s.guildMemberFingerprints(guildID)
	var unusable map[string]bool
	if ms := s.guildMemberSet(guildID); ms != nil {
		unusable = ms.unusable
	}
	self := s.id.Fingerprint()
	s.mu.RLock()
	st, ok := s.accessStateLocked(guildID)
	if !ok {
		st = newGuildState()
	}
	if st.owner == "" {
		st.owner = s.effectiveOwnerLocked(guildID)
	}
	rec := s.recordParentLocked(guildID, channelID)
	legacy := ok && !accessFoldable(s.guilds[guildID])
	s.mu.RUnlock()
	if preview != nil {
		// A private copy of the maps the preview touches.
		m := make(map[string]ChanACL, len(st.ChanAccess)+1)
		for k, v := range st.ChanAccess {
			m[k] = v
		}
		if p := preview.normalize(); p.open() {
			delete(m, channelID)
		} else {
			m[channelID] = p
		}
		st.ChanAccess = m
		h := make(map[string]ChanACL, len(st.Held))
		for k, v := range st.Held {
			if k != channelID {
				h[k] = v
			}
		}
		st.Held = h
	}
	v := ChannelAccessView{
		ACL:        st.ChannelACL(channelID),
		Restricted: st.RestrictedIn(channelID, rec),
		Allowed:    []string{},
		Excluded:   []string{},
		Muted:      []string{},
		Bots:       []string{},
		CanView:    st.CanSeeIn(channelID, rec, self),
		CanSend:    st.CanSendIn(channelID, rec, self),
		CanEdit:    chanAccessEnabled && self == st.owner && !legacy && !st.accessDisputed,
		Enabled:    chanAccessEnabled,
		Legacy:     legacy,
		Held:       st.held(channelID),
		Disputed:   st.accessDisputed,
		Sealed:     st.SealedIn(channelID, rec),
		BotReaders: []BotReader{},
	}
	for _, b := range st.markedBots() {
		r := BotReader{Fingerprint: b, Name: s.govActorName(guildID, b), CanRead: st.CanSeeIn(channelID, rec, b), Reason: st.botReadReason(channelID, rec, b)}
		if g := st.BotAccess.grantOf(b); g != nil && st.BotAccess.Deny {
			if cg, ok := g.channel(channelID); ok {
				r.From = cg.From
			}
		}
		v.BotReaders = append(v.BotReaders, r)
	}
	for _, f := range roster {
		if st.IsBot(f) {
			v.Bots = append(v.Bots, f)
		}
		switch {
		case !st.CanSeeIn(channelID, rec, f), v.Restricted && unusable[f]:
			v.Excluded = append(v.Excluded, f)
		case !st.CanSendIn(channelID, rec, f):
			v.Allowed = append(v.Allowed, f)
			v.Muted = append(v.Muted, f)
		default:
			v.Allowed = append(v.Allowed, f)
		}
	}
	if self == st.owner && !st.accessDisputed && (len(st.Held) > 0 || len(st.HeldBots) > 0) {
		h := s.HeldAccessOf(guildID)
		v.HeldAll = &h
	}
	sort.Strings(v.Allowed)
	sort.Strings(v.Excluded)
	sort.Strings(v.Muted)
	sort.Strings(v.Bots)
	if v.Restricted {
		v.OldBuilds = s.oldBuildCount(v.Allowed)
	}
	return v
}

// SetChannelAccess replaces a channel's access record. Owner and Manage Guild.
func (s *Service) SetChannelAccess(guildID, channelID string, acl ChanACL) error {
	if !chanAccessEnabled {
		return errChanAccessOff
	}
	if s.accessLegacy(guildID) {
		return errAccessLegacy
	}
	if s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return fmt.Errorf("app: only the guild's owner can change who sees a channel")
	}
	if s.accessDisputed(guildID) {
		return errOwnerDisputed
	}
	s.mu.RLock()
	owner, known := s.channelToGuild[channelID]
	kind := ""
	if g, ok := s.guilds[guildID]; ok {
		kind = g.Kind
	}
	s.mu.RUnlock()
	if !known || owner != guildID {
		return fmt.Errorf("app: unknown channel")
	}
	acl = acl.normalize()
	if !acl.open() {
		// Guilds only: DMs, group DMs and meetings are already small groups.
		if kind != "" {
			return fmt.Errorf("app: channel access is for guild channels")
		}
		ch := s.channelByID(guildID, channelID)
		// A thread (a forum post, or one started from a message) takes its
		// parent's access and has none of its own (stage 7).
		if ch.Type == "thread" || ch.Parent != "" {
			return fmt.Errorf("app: a thread follows its channel's access; change the channel's instead")
		}
		if acl.Restricted() && len(ch.Links) > 0 {
			return fmt.Errorf("app: this channel publishes to other channels; remove those first")
		}
	}
	text := acl.encode()
	if _, ok := parseChanACL(text); !ok {
		return fmt.Errorf("app: that access list is not valid (too many roles or people?)")
	}
	if err := s.issueChannelAccess(guildID, channelID, text); err != nil {
		return err
	}
	if acl.Restricted() {
		s.bindThreadsOf(guildID, channelID)
	}
	return nil
}

// errAccessLegacy is the refusal in a guild whose owner its group id does not
// pin (review L1).
var errAccessLegacy = errors.New("app: this guild was created before owners were tied to the guild's key, so channel access cannot be enforced here; a new guild can")

// accessDisputed reports whether this device holds the guild's access
// closed over an unresolved ownership conflict (review G1).
func (s *Service) accessDisputed(guildID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.govState[guildID].accessDisputed
}

// accessLegacy reports whether channel access is off in the guild (L1).
func (s *Service) accessLegacy(guildID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, ok := s.guilds[guildID]
	return ok && !accessFoldable(g)
}

// issueChannelAccess signs one channel_access op carrying text.
func (s *Service) issueChannelAccess(guildID, channelID, text string) error {
	ver := int64(1)
	s.mu.RLock()
	for _, o := range s.govOps[guildID] {
		if o.Type == "channel_access" && o.ChannelID == channelID && o.Seconds >= ver {
			ver = o.Seconds + 1
		}
	}
	s.mu.RUnlock()
	return s.issueGovOp(guildID, govOp{
		Type: "channel_access", ChannelID: channelID, Name: text,
		Color: guildBinding(guildID), Seconds: ver,
	})
}

// MarkBot marks or unmarks an account as a bot. Owner and Manage Members, the
// people who admit and kick.
func (s *Service) MarkBot(guildID, fpr string, bot bool) error {
	name := ""
	if bot {
		// The owner's own agent keeps the owner's name on its mark.
		if _, ours := s.ourAgent(fpr); ours {
			name = s.id.Fingerprint()
		}
	}
	return s.markBot(guildID, fpr, bot, name)
}

// markBot signs one bot_mark. owner is "" for a plain mark, or this
// account's own fingerprint to say the bot is ours (agentlink.go); the fold
// takes no other.
func (s *Service) markBot(guildID, fpr string, bot bool, owner string) error {
	if !chanAccessEnabled {
		return errChanAccessOff
	}
	if fpr == "" {
		return fmt.Errorf("app: no member named")
	}
	if s.accessLegacy(guildID) {
		return errAccessLegacy
	}
	if s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return fmt.Errorf("app: only the guild's owner can mark bots")
	}
	if owner != "" && (!bot || owner != s.id.Fingerprint()) {
		return fmt.Errorf("app: a bot can be marked as this account's only")
	}
	return s.issueGovOp(guildID, govOp{Type: "bot_mark", Target: fpr, Add: bot, Name: owner, Color: guildBinding(guildID)})
}

// BotOwner returns whose bot the guild owner's mark says an account is: the
// owner's own fingerprint when they marked it as their bot, else "".
func (s *Service) BotOwner(guildID, fpr string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.accessStateLocked(guildID)
	if !ok {
		return ""
	}
	return st.BotOwner(fpr)
}

// IsMarkedBot reports the governance bot mark for one account.
func (s *Service) IsMarkedBot(guildID, fpr string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.accessStateLocked(guildID)
	return ok && st.IsBot(fpr)
}

// MarkedBots lists the accounts marked as bots in a guild, sorted.
func (s *Service) MarkedBots(guildID string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.accessStateLocked(guildID)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(st.Bots)+len(st.HeldBots))
	for f := range st.Bots {
		out = append(out, f)
	}
	for f, b := range st.HeldBots {
		if b {
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out
}

// ChannelAccessFlags is the cheap per-channel read the channel list uses:
// whether the channel is sealed, and whether this account may view and post.
func (s *Service) ChannelAccessFlags(guildID, channelID string) (restricted, canView, canSend bool) {
	self := s.id.Fingerprint()
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.accessStateLocked(guildID)
	if !ok {
		return false, true, true
	}
	rec := s.recordParentLocked(guildID, channelID)
	has := false
	for _, c := range append([]string{channelID}, st.parentsOf(channelID, rec)...) {
		if st.HasRecord(c) {
			has = true
			break
		}
	}
	// The bot rule may keep this account out of a channel no record names.
	if !has && !st.botAccessClosing() {
		return false, true, true
	}
	if st.owner == "" {
		st.owner = s.effectiveOwnerLocked(guildID)
	}
	return st.RestrictedIn(channelID, rec), st.CanSeeIn(channelID, rec, self), st.CanSendIn(channelID, rec, self)
}

// autoMarkBot turns an account's own bot declaration (Profile.Bot, set by
// concord --bot) into a governance bot mark (D6). Only the owner's client acts
// (a mark is owner-signed), only with the flag on, and never against the
// owner's decision: an account any bot_mark op has named, marked or unmarked,
// is left as decided. now marks synchronously: at admission, before the
// commit that adds the bot (review Q4).
func (s *Service) autoMarkBot(guildID, fpr string, now bool) {
	if !chanAccessEnabled || fpr == "" || fpr == s.id.Fingerprint() {
		return
	}
	if s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return
	}
	// Our own agent is marked as ours. One marked plain before (it left and
	// comes back) gets our name at admission, unless we said it is not a bot;
	// never on a mere announce, where another device of ours may not have
	// heard a revoke yet. ApproveAgent names it in guilds it is already in.
	_, ours := s.ourAgent(fpr)
	s.mu.RLock()
	st, ok := s.accessStateLocked(guildID)
	_, held := st.HeldBots[fpr]
	decided := ok && (st.BotDecided[fpr] || held) // a held decision is re-signed (maybeResign)
	upgrade := now && ok && ours && st.Bots[fpr] && st.BotOwner(fpr) != s.id.Fingerprint()
	s.mu.RUnlock()
	if !ok || (decided && !upgrade) {
		return
	}
	if now {
		_ = s.MarkBot(guildID, fpr, true)
		return
	}
	key := guildID + "/" + fpr
	s.botMarkMu.Lock()
	if s.botMarking == nil {
		s.botMarking = map[string]bool{}
	}
	if s.botMarking[key] {
		s.botMarkMu.Unlock()
		return
	}
	s.botMarking[key] = true
	s.botMarkMu.Unlock()
	go func() {
		if err := s.MarkBot(guildID, fpr, true); err != nil {
			s.botMarkMu.Lock()
			delete(s.botMarking, key) // let a later announce try again
			s.botMarkMu.Unlock()
		}
	}()
}

// noteDeclaredBot remembers that an account said it is a bot, across
// restarts (review L3): until the owner decides, it gets no key where bots
// are kept out. A declaration is never withdrawn here; the owner's unmark is
// the decision that lets it in.
func (s *Service) noteDeclaredBot(fpr string) {
	if fpr == "" {
		return
	}
	s.mu.Lock()
	if s.declaredBots[fpr] {
		s.mu.Unlock()
		return
	}
	if s.declaredBots == nil {
		s.declaredBots = map[string]bool{}
	}
	s.declaredBots[fpr] = true
	s.mu.Unlock()
	if s.store != nil {
		_ = s.store.SaveDeclaredBot(fpr)
	}
	s.allowedMu.Lock()
	s.allowedCache = nil // a cached set may have counted it in
	s.allowedMu.Unlock()
}

// chanSealVersion is what this build sends in hello as ChanSeal: 1 reads
// sealed channels (§7.7), 2 also reads audience keys (BOT-ACCESS.md §6.3).
const chanSealVersion = 2

// Hello versions that read each kind of sealing.
const (
	chanSealChannels  = 1
	chanSealAudiences = 2
)

// noteChanSealCap records one device's hello: the ChanSeal version its build
// sends. Memory only; an account is judged by the devices seen this run.
func (s *Service) noteChanSealCap(account, device string, version int) {
	if account == "" || device == "" {
		return
	}
	s.sealCapMu.Lock()
	defer s.sealCapMu.Unlock()
	if s.sealCaps == nil {
		s.sealCaps = map[string]map[string]int{}
	}
	m := s.sealCaps[account]
	if m == nil {
		m = map[string]int{}
		s.sealCaps[account] = m
	}
	m[device] = version
}

// oldBuildCount counts the accounts in fprs with any device last seen on a
// build that cannot read sealed channels.
func (s *Service) oldBuildCount(fprs []string) int {
	return len(s.oldBuildAccounts(fprs, chanSealChannels))
}

// oldBuildAccounts lists the accounts in fprs with any device last seen on a
// build whose ChanSeal is below need.
func (s *Service) oldBuildAccounts(fprs []string, need int) []string {
	s.sealCapMu.Lock()
	defer s.sealCapMu.Unlock()
	var out []string
	for _, f := range fprs {
		for _, v := range s.sealCaps[f] {
			if v < need {
				out = append(out, f)
				break
			}
		}
	}
	return out
}

// ChannelAccessEnabled reports whether this build issues channel-access ops
// (on unless CONCORD_CHANNEL_ACCESS=0).
func ChannelAccessEnabled() bool { return chanAccessEnabled }

// describeChanACL renders an access record for the moderation log: "everyone
// except bots, Guests and Sam; posting: everyone except Listeners". An
// unreadable record says so rather than guessing.
func (s *Service) describeChanACL(guildID, raw string, roleNames map[string]string) string {
	acl, ok := parseChanACL(raw)
	if !ok {
		return "an unreadable access record"
	}
	out := s.describeRule(guildID, acl.View, "everyone", roleNames)
	if !acl.Send.isOpen() {
		out += "; posting: " + s.describeRule(guildID, acl.Send, "everyone who can read", roleNames)
	}
	return out
}

// describeRule is one rule of a record in words: "everyone except bots and
// Guests", "only Moderators and Sam, never bots". all names the open set.
func (s *Service) describeRule(guildID string, r AccessRule, all string, roleNames map[string]string) string {
	names := func(roles, people []string) []string {
		var out []string
		for _, r := range roles {
			if n := roleNames[r]; n != "" {
				out = append(out, n)
			} else {
				out = append(out, "a deleted role")
			}
		}
		for _, p := range people {
			out = append(out, s.govActorName(guildID, p))
		}
		return out
	}
	list := func(xs []string) string {
		switch len(xs) {
		case 0:
			return ""
		case 1:
			return xs[0]
		}
		return strings.Join(xs[:len(xs)-1], ", ") + " and " + xs[len(xs)-1]
	}
	var deny []string
	if r.Bots {
		deny = append(deny, "bots")
	}
	deny = append(deny, names(r.DenyRoles, r.DenyPeople)...)
	switch r.Mode {
	case accessDeny:
		if len(deny) == 0 {
			return all
		}
		return all + " except " + list(deny)
	case accessOnly:
		allow := names(r.AllowRoles, r.AllowPeople)
		out := "only " + list(allow)
		if len(allow) == 0 {
			out = "only the owner"
		}
		if len(deny) > 0 {
			out += ", never " + list(deny)
		}
		return out
	}
	return all
}

// ChannelAccessSummary is who may read a restricted channel, in a few words
// for its header: "everyone except bots", "only Moderators and Sam". A thread
// answers with the record it inherits. "" for a channel anyone can read.
func (s *Service) ChannelAccessSummary(guildID, channelID string) string {
	s.mu.RLock()
	st, ok := s.accessStateLocked(guildID)
	if !ok {
		s.mu.RUnlock()
		return ""
	}
	rec := s.recordParentLocked(guildID, channelID)
	if !st.RestrictedIn(channelID, rec) {
		s.mu.RUnlock()
		return ""
	}
	acl, held := st.ChannelACL(channelID), st.held(channelID)
	if acl.View.isOpen() {
		for _, p := range st.parentsOf(channelID, rec) {
			if a := st.ChannelACL(p); !a.View.isOpen() {
				acl, held = a, st.held(p)
				break
			}
		}
	}
	roleNames := make(map[string]string, len(st.Roles))
	for id, r := range st.Roles {
		roleNames[id] = r.Name
	}
	s.mu.RUnlock()
	if held || acl.View.isOpen() {
		// Closed to all but the owner until the owner confirms it.
		return "only the owner, until confirmed"
	}
	return s.describeRule(guildID, acl.View, "everyone", roleNames)
}

// ChannelMembers is who a channel's members are: everyone in the guild who
// may read it, by the rule its key is wrapped with (the Allowed of
// ChannelAccess, which is CanSee less the members no sealed key can reach). A
// channel anyone can read has the guild's members. A member list, a member
// count or a mention picker for the channel reads this, not the guild roster.
func (s *Service) ChannelMembers(guildID, channelID string) []string {
	if s.channelSealed(guildID, channelID) {
		return s.ChannelAccess(guildID, channelID, nil).Allowed
	}
	out := append([]string{}, s.guildMemberFingerprints(guildID)...)
	sort.Strings(out)
	return out
}

// explicitExclusion reports whether the owner signed this account out of the
// channel by name: listed in "keep out", or marked a bot (owner-signed too) in
// a channel that keeps bots out without naming it as let in. Never while the
// guild's owner is unverified, and never on a record or mark of an earlier
// owner's reign (st.ChanAccess and st.Bots hold only the current reign's;
// review O1). The only ground for deleting history.
func (s *Service) explicitExclusion(guildID, channelID, fpr string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.ownerUnverified[guildID] {
		return false
	}
	st, ok := s.govState[guildID]
	if !ok || fpr == st.owner {
		return false
	}
	// The bot rule of this reign keeps a bot this reign marked out by the
	// owner's word (BOT-ACCESS.md §6.1). A held or disputed rule, or a held
	// mark, deletes nothing.
	if st.Bots[fpr] && st.BotAccess != nil && st.BotAccess.Deny && !st.accessDisputed && !st.botGate(channelID, fpr) {
		return true
	}
	a, has := st.ChanAccess[channelID]
	if !has || a.View.isOpen() || containsStr(a.View.AllowPeople, fpr) {
		return false
	}
	return containsStr(a.View.DenyPeople, fpr) || (a.View.Bots && st.Bots[fpr])
}

// bindThread signs a thread's tie to its parent channel (thread_bind, stage 7).
func (s *Service) bindThread(guildID, threadID, parentID string) error {
	return s.issueGovOp(guildID, govOp{Type: "thread_bind", ChannelID: threadID, Target: parentID, Color: guildBinding(guildID)})
}

// UnbindThread undoes a thread_bind: the owner's remedy for a thread tied to
// a channel it does not belong under (review T2).
func (s *Service) UnbindThread(guildID, threadID, parentID string) error {
	if !chanAccessEnabled {
		return errChanAccessOff
	}
	if s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return fmt.Errorf("app: only the guild's owner can untie a thread")
	}
	return s.issueGovOp(guildID, govOp{Type: "thread_unbind", ChannelID: threadID, Target: parentID, Color: guildBinding(guildID)})
}

// maxBindOnRestrict bounds the thread_bind ops restricting one channel issues.
const maxBindOnRestrict = 256

// bindThreadsOf ties the threads already under a channel to it, newest first,
// when the channel is restricted: their records' parents are unsigned, and a
// node that first hears of one from a forged record would otherwise take it
// for an open thread. Threads already tied are skipped.
func (s *Service) bindThreadsOf(guildID, parentID string) {
	s.mu.RLock()
	var ths []string
	if g := s.guilds[guildID]; g != nil {
		for i := len(g.Channels) - 1; i >= 0 && len(ths) < maxBindOnRestrict; i-- {
			c := g.Channels[i]
			if c.Parent != parentID {
				continue
			}
			// A record's Parent is unsigned. A thread whose id was made under
			// another channel belongs to that one, whatever its record says;
			// binding it here would let whoever reads parentID (a bot granted
			// it, BOT-ACCESS.md §3.3) into a thread of a channel they may not
			// read.
			other := false
			for _, x := range g.Channels {
				if x.ID != parentID && domain.ThreadOf(c.ID, x.ID) {
					other = true
					break
				}
			}
			if !other {
				ths = append(ths, c.ID)
			}
		}
	}
	st, _ := s.accessStateLocked(guildID)
	s.mu.RUnlock()
	for _, th := range ths {
		if st.boundTo(th, parentID) || domain.ThreadOf(th, parentID) {
			continue // tied already, or by its id
		}
		if err := s.bindThread(guildID, th, parentID); err != nil {
			return
		}
	}
}
