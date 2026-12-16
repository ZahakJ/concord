package app

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// botaccess_svc.go wires the bot rule (botaccess.go) into the service: the
// op that signs it, and the reads the lanes and screens use.

// issueBotAccess signs one bot_access op carrying text, one version past every
// bot_access this device's log holds.
func (s *Service) issueBotAccess(guildID, text string) error {
	ver := int64(1)
	s.mu.RLock()
	for _, o := range s.govOps[guildID] {
		if o.Type == "bot_access" && o.Seconds >= ver {
			ver = o.Seconds + 1
		}
	}
	s.mu.RUnlock()
	return s.issueGovOp(guildID, govOp{Type: "bot_access", Name: text, Color: guildBinding(guildID), Seconds: ver})
}

// botHistoryFrom is the time before which history sync serves fpr nothing of
// the channel: the from-time of the bot's grant for it, or for the granted
// parents a thread of it has (the latest of them). 0 for anyone the record
// does not hold to a time: a person, the owner, a bot of every channel, or
// any account while there is no deny record.
func (s *Service) botHistoryFrom(guildID, channelID, fpr string) int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.accessStateLocked(guildID)
	if !ok || !st.IsBot(fpr) || st.BotAccess == nil || !st.BotAccess.Deny {
		return 0
	}
	if st.owner == "" {
		st.owner = s.effectiveOwnerLocked(guildID)
	}
	if fpr == st.owner {
		return 0
	}
	g := st.BotAccess.grantOf(fpr)
	if g == nil || g.All {
		return 0
	}
	var from int64
	chans := append([]string{channelID}, st.signedParents(channelID, g)...)
	for _, c := range chans {
		if cg, ok := g.channel(c); ok && cg.From > from {
			from = cg.From
		}
	}
	return from
}

// refetchEarlierGrants is an honest bot's half of a grant whose from-time
// moved earlier (BOT-ACCESS.md §6.1, "granting it again brings history back
// from the time the grant says"): its copy of the channel, which sync filled
// only from the later time, is dropped with its sync marks, so the next sync
// serves the channel again from the new time. Only on a from-time this device
// saw before; never for a person.
func (s *Service) refetchEarlierGrants(guildID string, channels []string) {
	self := s.id.Fingerprint()
	if !s.IsMarkedBot(guildID, self) {
		return
	}
	var refetch []string
	s.exclMu.Lock()
	if s.botFrom == nil {
		s.botFrom = map[string]int64{}
	}
	for _, ch := range channels {
		if !s.canSeeChannel(guildID, ch, self) {
			delete(s.botFrom, ch)
			continue
		}
		from := s.botHistoryFrom(guildID, ch, self)
		if prev, seen := s.botFrom[ch]; seen && from < prev {
			refetch = append(refetch, ch)
		}
		s.botFrom[ch] = from
	}
	s.exclMu.Unlock()
	for _, ch := range refetch {
		_ = s.store.PurgeChannel(ch)
	}
}

// ---- the calls of BOT-ACCESS.md §5 ----

// BotRow is one marked (or declared) bot, as the Bots screen lists it. Every
// field is computed here; the screen draws it.
type BotRow struct {
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
	// Owner: whose bot the owner's mark says it is ("" for a plain mark).
	Owner string `json:"owner,omitempty"`
	// Marked by the owner (this reign, or held); Declares: says it is a bot.
	Marked   bool `json:"marked"`
	Declares bool `json:"declares"`
	InGuild  bool `json:"inGuild"`
	// OldBuild: a device of it was last seen on a build that cannot open
	// audience keys; under the rule it would read nothing, even where granted.
	OldBuild bool `json:"oldBuild"`
	// Reads, in the record's words: "every channel", "nothing", "3 channels",
	// or "every open channel" while there is no deny record.
	Reads string `json:"reads"`
	// Grant is the bot's line of the record, nil without one.
	Grant *BotGrant `json:"grant,omitempty"`
}

// BotChannel is a channel the record can name.
type BotChannel struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Category string `json:"category,omitempty"`
	// Restricted: its own record limits who reads it; a bot granted here
	// still needs the channel's record to let it in.
	Restricted bool `json:"restricted,omitempty"`
}

// BotAccessView is the answer of BotAccess.
type BotAccessView struct {
	// Record is the rule as folded: this reign's, or the held one. Nil with
	// none: bots read as any member does.
	Record  *BotAccessRec `json:"record,omitempty"`
	Version int64         `json:"version"`
	// On: the rule denies bots by default (or is held closed) in this guild.
	On       bool `json:"on"`
	Held     bool `json:"held,omitempty"`
	HeldLate bool `json:"heldLate,omitempty"`
	Disputed bool `json:"disputed,omitempty"`
	Legacy   bool `json:"legacy,omitempty"`
	// Enabled: this build signs the record. CanEdit: this account may.
	Enabled bool `json:"enabled"`
	CanEdit bool `json:"canEdit"`
	// Bots are the marked bots, and members who say they are bots.
	Bots []BotRow `json:"bots"`
	// Channels the record can name: the guild's channels, threads left out
	// (a thread follows its channel).
	Channels []BotChannel `json:"channels"`
	// OldBuilds names the members last seen on a build that cannot read what
	// the rule seals; with the rule on, the guild goes mostly quiet for them
	// until they update. The owner may sign anyway.
	OldBuilds []string `json:"oldBuilds"`
	// Suggested is, while there is no record, one that keeps every bot
	// working where it works today (§6.1).
	Suggested *BotAccessRec `json:"suggested,omitempty"`
	// Pending: declared bots waiting for the owner's decision.
	Pending []PendingBot `json:"pending"`
	// Now is the core's clock, unix seconds: what "from now on" means.
	Now int64 `json:"now"`
}

// BotAccess answers for one guild.
func (s *Service) BotAccess(guildID string) BotAccessView {
	self := s.id.Fingerprint()
	roster := s.guildMemberFingerprints(guildID)
	inGuild := map[string]bool{}
	for _, f := range roster {
		inGuild[f] = true
	}
	s.mu.RLock()
	st, ok := s.accessStateLocked(guildID)
	if !ok {
		st = newGuildState()
	}
	if st.owner == "" {
		st.owner = s.effectiveOwnerLocked(guildID)
	}
	legacy := ok && !accessFoldable(s.guilds[guildID])
	var chans []domain.Channel
	if g := s.guilds[guildID]; g != nil {
		chans = append(chans, g.Channels...)
	}
	declared := map[string]bool{}
	for _, f := range roster {
		if s.profiles[f].Bot || s.declaredBots[f] {
			declared[f] = true
		}
	}
	s.mu.RUnlock()
	v := BotAccessView{
		Bots: []BotRow{}, Channels: []BotChannel{}, OldBuilds: []string{}, Pending: []PendingBot{},
		Disputed: st.accessDisputed, Legacy: legacy, Enabled: botAccessIssuing(),
		On: st.botAccessClosing(), Now: time.Now().Unix(),
	}
	v.CanEdit = botAccessIssuing() && self == st.owner && !legacy && !st.accessDisputed
	switch {
	case st.BotAccess != nil:
		v.Record, v.Version = st.BotAccess, st.BotAccessVer
	case st.HeldBotAccess != nil:
		v.Held, v.Version = true, st.heldBotAccessVer
		if st.HeldBotAccess != heldBotAccessPlaceholder {
			v.Record = st.HeldBotAccess
		}
		if self == st.owner {
			v.HeldLate = s.HeldAccessOf(guildID).BotAccessLate
		}
	}
	for _, c := range chans {
		if c.Type == "thread" || c.Parent != "" {
			continue
		}
		v.Channels = append(v.Channels, BotChannel{ID: c.ID, Name: c.Name, Type: c.ChannelType(),
			Category: c.Category, Restricted: st.ChannelRestricted(c.ID)})
	}
	bots := map[string]bool{}
	for _, f := range st.markedBots() {
		bots[f] = true
	}
	for f := range declared {
		bots[f] = true
	}
	old := map[string]bool{}
	for _, f := range s.oldBuildAccounts(roster, chanSealAudiences) {
		old[f] = true
		v.OldBuilds = append(v.OldBuilds, f)
	}
	for f := range bots {
		row := BotRow{
			Fingerprint: f, Name: s.govActorName(guildID, f), Owner: st.BotOwner(f),
			Marked: st.IsBot(f), Declares: declared[f], InGuild: inGuild[f], OldBuild: old[f],
		}
		switch {
		case !row.Marked:
			row.Reads = "every channel, until the owner decides"
		case v.Record == nil && !v.Held:
			row.Reads = "every open channel"
		case v.Held:
			row.Reads = "nothing, until the owner confirms the rule"
		case !v.Record.Deny:
			row.Reads = "every open channel"
		default:
			g := v.Record.grantOf(f)
			switch {
			case f == st.owner:
				row.Reads = "every channel"
			case g == nil:
				row.Reads = "nothing"
			case g.All:
				row.Reads = "every channel"
				row.Grant = g
			case len(g.Channels) == 1:
				row.Reads = "1 channel"
				row.Grant = g
			default:
				row.Reads = fmt.Sprintf("%d channels", len(g.Channels))
				row.Grant = g
			}
		}
		v.Bots = append(v.Bots, row)
	}
	sort.Slice(v.Bots, func(i, j int) bool { return v.Bots[i].Fingerprint < v.Bots[j].Fingerprint })
	if v.Record == nil && !v.Held {
		v.Suggested = s.suggestBotAccess(guildID, st, v.Channels)
	}
	if self == st.owner {
		v.Pending = s.PendingBots(guildID)
	}
	return v
}

// suggestBotAccess is the record that changes nothing that works today
// (§6.1): each marked bot keeps the channels it has posted in (by this
// device's history), the rooms a bridge mirrors, and the channels a paired
// agent of this account was told it may answer in, each with all of its
// history, since the bot already holds it. It never suggests "every
// channel"; the owner chooses that in words.
func (s *Service) suggestBotAccess(guildID string, st GuildState, chans []BotChannel) *BotAccessRec {
	ids := make([]string, 0, len(chans))
	known := map[string]bool{}
	for _, c := range chans {
		ids = append(ids, c.ID)
		known[c.ID] = true
	}
	rec := BotAccessRec{Deny: true}
	add := map[string]map[string]bool{}
	put := func(bot, ch string) {
		if !known[ch] {
			return
		}
		if add[bot] == nil {
			add[bot] = map[string]bool{}
		}
		add[bot][ch] = true
	}
	for _, b := range st.markedBots() {
		if b == st.owner {
			continue
		}
		if key := s.accountKeyFor(guildID, b); key != nil && s.store != nil {
			if counts, err := s.store.PostCounts(key, ids); err == nil {
				for ch := range counts {
					put(b, ch)
				}
			}
		}
	}
	if p := s.BridgePolicyFor(guildID, "discord"); p != nil && st.IsBot(p.Bridge) {
		for _, r := range p.Rooms {
			if r.Mode != "ended" {
				put(p.Bridge, r.Channel)
			}
		}
	}
	for _, a := range s.Agents() {
		if !st.IsBot(a.Fingerprint) {
			continue
		}
		for ch := range a.Channels {
			put(a.Fingerprint, ch)
		}
	}
	for bot, cs := range add {
		g := BotGrant{Bot: bot}
		for ch := range cs {
			g.Channels = append(g.Channels, ChanGrant{ID: ch})
		}
		rec.Bots = append(rec.Bots, g)
	}
	rec = rec.normalize()
	return &rec
}

// accountKeyFor is a member's account key from the guild's roster, nil if it
// is not a member.
func (s *Service) accountKeyFor(guildID, fpr string) []byte {
	if ms := s.guildMemberSet(guildID); ms != nil {
		return ms.keys[fpr]
	}
	return nil
}

var errBotAccessOff = errors.New("app: this build does not sign bot access yet; it reads a record another build signed")

// SetBotAccess signs a new record. baseVersion is the version the screen
// started from: if the guild's has moved since (another device of the owner
// signed one), nothing is signed. A grant with a negative from-time means
// "from now on" and is stamped with this device's clock; 0 is all history.
// With members on builds that cannot read what the rule seals, nothing is
// signed unless overrideOldBuilds says the owner has seen them (§6.3).
// Human only at the bridge: which bots read which channels is a person's
// decision.
func (s *Service) SetBotAccess(guildID string, rec BotAccessRec, baseVersion int64, overrideOldBuilds bool) error {
	if !botAccessIssuing() {
		return errBotAccessOff
	}
	if !chanAccessEnabled {
		return errChanAccessOff
	}
	if s.accessLegacy(guildID) {
		return errAccessLegacy
	}
	if s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return fmt.Errorf("app: only the guild's owner can decide which channels bots read")
	}
	if s.accessDisputed(guildID) {
		return errOwnerDisputed
	}
	s.mu.RLock()
	st, _ := s.accessStateLocked(guildID)
	cur := st.BotAccessVer
	if st.BotAccess == nil && st.HeldBotAccess != nil {
		cur = st.heldBotAccessVer
	}
	s.mu.RUnlock()
	if cur != baseVersion {
		return fmt.Errorf("app: the bot rule changed on another device since this screen opened; look again before saving")
	}
	now := time.Now().Unix()
	for i := range rec.Bots {
		for j := range rec.Bots[i].Channels {
			if rec.Bots[i].Channels[j].From < 0 {
				rec.Bots[i].Channels[j].From = now
			}
		}
	}
	rec = rec.normalize()
	text := rec.encode()
	if _, ok := parseBotAccess(text); !ok {
		return fmt.Errorf("app: that bot rule is not valid (more than %d bots, or %d channels for one bot?)", maxBotAccessBots, maxBotAccessChannels)
	}
	if rec.Deny && !overrideOldBuilds {
		if n := len(s.oldBuildAccounts(s.guildMemberFingerprints(guildID), chanSealAudiences)); n > 0 {
			return fmt.Errorf("app: %d members were last seen on a build that cannot read what this seals; save again to sign anyway", n)
		}
	}
	if err := s.issueBotAccess(guildID, text); err != nil {
		return err
	}
	// The owner's client binds the threads of each granted channel, so a
	// thread made before ids named their parent opens to the bot too (§3.3).
	for _, b := range rec.Bots {
		for _, c := range b.Channels {
			s.bindThreadsOf(guildID, c.ID)
		}
	}
	return nil
}

// ChannelBotsReading names the marked bots that may read the channel, sorted
// by name: the channel header's "who is listening". Nil when none is marked.
func (s *Service) ChannelBotsReading(guildID, channelID string) []string {
	s.mu.RLock()
	st, ok := s.accessStateLocked(guildID)
	if !ok || len(st.Bots)+len(st.HeldBots) == 0 {
		s.mu.RUnlock()
		return nil
	}
	if st.owner == "" {
		st.owner = s.effectiveOwnerLocked(guildID)
	}
	rec := s.recordParentLocked(guildID, channelID)
	var fprs []string
	for _, b := range st.markedBots() {
		if b != st.owner && st.CanSeeIn(channelID, rec, b) {
			fprs = append(fprs, b)
		}
	}
	s.mu.RUnlock()
	if len(fprs) == 0 {
		return nil
	}
	// In a room the guild's bridge mirrors, the bridge reading it is the
	// mirror itself, which the channel's own chip already says, quietly
	// ("Mirrored from Discord"); naming its account as a bot that reads
	// the room said it again, louder (DISCORD-BRIDGE 15.3).
	bridges := map[string]bool{}
	for net := range bridgeNets {
		if p := s.bridgePolicy(guildID, net); p != nil && inBridgeRooms(p, channelID) {
			bridges[fingerprintOfKey(p.Bridge)] = true
		}
	}
	var names []string
	for _, f := range fprs {
		if bridges[f] {
			continue
		}
		if s.guildHasMember(guildID, f) { // a mark made ahead of admission is nobody here yet
			names = append(names, s.govActorName(guildID, f))
		}
	}
	sort.Strings(names)
	return names
}
