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

// accessStateLocked is the folded state channel access is judged from. Caller
// holds s.mu (read).
func (s *Service) accessStateLocked(guildID string) (GuildState, bool) {
	if _, dirty := s.strictJobs[guildID]; dirty && s.govStrict[guildID] == nil {
		// The first strict fold has not landed yet (refreshStrict runs it
		// right after the lock is let go). The normal fold is the one that
		// backdating fools, so it does not answer meanwhile: every channel
		// with a record is owner-only for that moment.
		st, ok := s.govState[guildID]
		if !ok {
			return st, false
		}
		closed := make(map[string]ChanACL, len(st.ChanAccess))
		for ch := range st.ChanAccess {
			closed[ch] = ownerOnly
		}
		st.ChanAccess = closed
		return st, true
	}
	if r := s.govStrict[guildID]; r != nil {
		st := r.st
		if s.ownerUnverified[guildID] {
			st.owner = ""
		}
		return st, true
	}
	st, ok := s.govState[guildID]
	return st, ok
}

// usesChannelAccess reports whether a log holds anything the strict fold is
// for. A guild that never restricted a channel pays for one fold, not two.
func usesChannelAccess(ops []govOp) bool {
	for _, o := range ops {
		if o.Type == "channel_access" || o.Type == "seal" {
			return true
		}
	}
	return false
}

// rebuildStrictLocked refolds the strict view. Caller holds s.mu.
//
// It does not fold: the strict fold can cost up to its work budget, which is
// too long to hold s.mu for (review C3). It snapshots the log and leaves a job;
// whoever let go of the lock runs refreshStrict, which folds unlocked and swaps
// the result in if nothing newer was queued meanwhile.
func (s *Service) rebuildStrictLocked(guildID string, g *domain.Guild) {
	ops := s.govOps[guildID]
	if !usesChannelAccess(ops) {
		delete(s.govStrict, guildID)
		delete(s.strictJobs, guildID)
		return
	}
	if s.strictJobs == nil {
		s.strictJobs = map[string]strictJob{}
	}
	s.strictSeq++
	s.strictJobs[guildID] = strictJob{
		ops:    append([]govOp(nil), ops...),
		anchor: s.foldAnchorLocked(g),
		seq:    s.strictSeq,
	}
	s.strictWant[guildID] = s.strictSeq
}

// strictJob is a strict fold waiting to run: the log as it stood.
type strictJob struct {
	ops    []govOp
	anchor []byte
	seq    uint64
}

// refreshStrict runs the queued strict fold for a guild without holding s.mu.
// Every path that rebuilds governance calls it after unlocking, so the caller
// sees its own change folded when it returns.
func (s *Service) refreshStrict(guildID string) {
	s.strictMu.Lock() // one strict fold at a time; the queue keeps only the newest
	defer s.strictMu.Unlock()
	s.mu.Lock()
	job, ok := s.strictJobs[guildID]
	s.mu.Unlock()
	if !ok {
		return
	}
	r := replayStrict(guildID, job.anchor, job.ops, s.govSigs.verify)
	s.mu.Lock()
	if s.strictWant[guildID] == job.seq {
		if s.govStrict == nil {
			s.govStrict = map[string]*strictResult{}
		}
		s.govStrict[guildID] = &r
		delete(s.strictJobs, guildID)
		if s.govGen == nil {
			s.govGen = map[string]uint64{}
		}
		s.govGen[guildID]++
	}
	s.mu.Unlock()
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
	return st.CanSee(channelID, fpr)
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
	return st.CanSend(channelID, fpr)
}

// channelRestricted reports whether messages in the channel must be sealed.
func (s *Service) channelRestricted(guildID, channelID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.accessStateLocked(guildID)
	return ok && st.ChannelRestricted(channelID)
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
	// OldBuilds counts allowed members with a device last seen (since this
	// app started) on a build that cannot read sealed channels (D7).
	OldBuilds int `json:"oldBuilds"`
	// Bots is the members marked as bots, sorted: what "Bots" switches off.
	Bots []string `json:"bots"`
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
	s.mu.RUnlock()
	if preview != nil {
		// A private copy of the one map the preview touches.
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
	}
	v := ChannelAccessView{
		ACL:        st.ChannelACL(channelID),
		Restricted: st.ChannelRestricted(channelID),
		Allowed:    []string{},
		Excluded:   []string{},
		Muted:      []string{},
		Bots:       []string{},
		CanView:    st.CanSee(channelID, self),
		CanSend:    st.CanSend(channelID, self),
		CanEdit:    chanAccessEnabled && (self == st.owner || st.Can(st.owner, self, PermManageGuild)),
		Enabled:    chanAccessEnabled,
	}
	for _, f := range roster {
		if st.IsBot(f) {
			v.Bots = append(v.Bots, f)
		}
		switch {
		case !st.CanSee(channelID, f), v.Restricted && unusable[f]:
			v.Excluded = append(v.Excluded, f)
		case !st.CanSend(channelID, f):
			v.Allowed = append(v.Allowed, f)
			v.Muted = append(v.Muted, f)
		default:
			v.Allowed = append(v.Allowed, f)
		}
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
	if !s.hasPerm(guildID, PermManageGuild) {
		return fmt.Errorf("app: you don't have permission to manage the guild")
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
		// A thread's parent is an unsigned field, so a forged record could move
		// a thread out from under a restricted forum: forums and their posts
		// wait for signed thread bindings (design stage 7).
		if ch.Type == "forum" || ch.Type == "thread" || ch.Parent != "" {
			return fmt.Errorf("app: forums and their posts can't be restricted yet")
		}
		if acl.Restricted() && len(ch.Links) > 0 {
			return fmt.Errorf("app: this channel publishes to other channels; remove those first")
		}
	}
	text := acl.encode()
	if _, ok := parseChanACL(text); !ok {
		return fmt.Errorf("app: that access list is not valid (too many roles or people?)")
	}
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
	if !chanAccessEnabled {
		return errChanAccessOff
	}
	if fpr == "" {
		return fmt.Errorf("app: no member named")
	}
	if !s.hasPerm(guildID, PermManageMembers) {
		return fmt.Errorf("app: you don't have permission to manage members")
	}
	return s.issueGovOp(guildID, govOp{Type: "bot_mark", Target: fpr, Add: bot, Color: guildBinding(guildID)})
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
	out := make([]string, 0, len(st.Bots))
	for f := range st.Bots {
		out = append(out, f)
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
	if _, has := st.ChanAccess[channelID]; !has {
		return false, true, true
	}
	if st.owner == "" {
		st.owner = s.effectiveOwnerLocked(guildID)
	}
	return st.ChannelRestricted(channelID), st.CanSee(channelID, self), st.CanSend(channelID, self)
}

// autoMarkBot turns an account's own bot declaration (Profile.Bot, set by
// concord --bot) into a governance bot mark (D6). It acts only with the flag
// on, only where this account may mark bots, and never against a moderator's
// decision: an account any bot_mark op has named, marked or unmarked, is left
// as decided. At admission the admitting moderator marks; on a later
// announce (a bot that joined before this existed) only the owner does, so a
// guild of moderators does not race to publish the same op.
func (s *Service) autoMarkBot(guildID, fpr string, admitting bool) {
	if !chanAccessEnabled || fpr == "" || fpr == s.id.Fingerprint() {
		return
	}
	self := s.id.Fingerprint()
	if !admitting && s.effectiveOwner(guildID) != self {
		return
	}
	s.mu.RLock()
	st, ok := s.accessStateLocked(guildID)
	decided := ok && st.BotDecided[fpr]
	s.mu.RUnlock()
	if !ok || decided || !s.hasPerm(guildID, PermManageMembers) {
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

// chanSealVersion is what this build sends in hello as ChanSeal.
const chanSealVersion = 1

// noteChanSealCap records one device's hello: whether its build reads sealed
// channels. Memory only; an account is judged by the devices seen this run.
func (s *Service) noteChanSealCap(account, device string, capable bool) {
	if account == "" || device == "" {
		return
	}
	s.sealCapMu.Lock()
	defer s.sealCapMu.Unlock()
	if s.sealCaps == nil {
		s.sealCaps = map[string]map[string]bool{}
	}
	m := s.sealCaps[account]
	if m == nil {
		m = map[string]bool{}
		s.sealCaps[account] = m
	}
	m[device] = capable
}

// oldBuildCount counts the accounts in fprs with any device last seen on a
// build that cannot read sealed channels.
func (s *Service) oldBuildCount(fprs []string) int {
	s.sealCapMu.Lock()
	defer s.sealCapMu.Unlock()
	n := 0
	for _, f := range fprs {
		for _, capable := range s.sealCaps[f] {
			if !capable {
				n++
				break
			}
		}
	}
	return n
}

// ChannelAccessEnabled reports whether this build issues channel-access ops
// (CONCORD_CHANNEL_ACCESS=1 while the feature ships dark).
func ChannelAccessEnabled() bool { return chanAccessEnabled }

// describeChanACL renders an access record for the moderation log: "everyone
// except bots, Guests and Sam; posting: everyone except Listeners". An
// unreadable record says so rather than guessing.
func (s *Service) describeChanACL(guildID, raw string, roleNames map[string]string) string {
	acl, ok := parseChanACL(raw)
	if !ok {
		return "an unreadable access record"
	}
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
	rule := func(r AccessRule, all string) string {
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
	out := rule(acl.View, "everyone")
	if !acl.Send.isOpen() {
		out += "; posting: " + rule(acl.Send, "everyone who can read")
	}
	return out
}
