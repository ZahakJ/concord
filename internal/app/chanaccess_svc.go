package app

import (
	"errors"
	"fmt"
	"sort"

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
func (s *Service) rebuildStrictLocked(guildID string, g *domain.Guild) {
	ops := s.govOps[guildID]
	if !usesChannelAccess(ops) {
		delete(s.govStrict, guildID)
		return
	}
	if s.govStrict == nil {
		s.govStrict = map[string]*strictResult{}
	}
	r := replayStrict(guildID, s.foldAnchorLocked(g), ops, s.govSigs.verify)
	s.govStrict[guildID] = &r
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
}

// ChannelAccess answers for one channel. preview, when non-nil, is a record not
// yet saved: the answer is what saving it would do, which is how the screen
// shows who would lose access before anyone clicks.
func (s *Service) ChannelAccess(guildID, channelID string, preview *ChanACL) ChannelAccessView {
	roster := s.guildMemberFingerprints(guildID)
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
		CanView:    st.CanSee(channelID, self),
		CanSend:    st.CanSend(channelID, self),
		CanEdit:    chanAccessEnabled && (self == st.owner || st.Can(st.owner, self, PermManageGuild)),
		Enabled:    chanAccessEnabled,
	}
	for _, f := range roster {
		switch {
		case !st.CanSee(channelID, f):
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
