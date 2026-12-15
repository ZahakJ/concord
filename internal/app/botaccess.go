package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"sort"

	"github.com/ZahakJ/concord/internal/domain"
)

// botaccess.go is the pure core of bot access, default-deny (BOT-ACCESS.md
// §3.3, §4): the guild's one bot_access record, which says whether accounts
// the owner marked as bots are denied by default and, for each bot, the
// channels it may read; and the gate every read of a channel asks of it.
//
// The gate only ever narrows. CanSee′ = CanSee ∧ gate: a channel's own record
// still applies, so a channel that keeps bots out keeps out a bot the table
// grants, and an account that is not a marked bot is never touched by it.

// botAccessIssuing gates ISSUING bot_access (and so the Bots screen's Save).
// The rule is opt-in, per guild: no build signs it on its own, a new guild
// included (BOT-ACCESS.md §6.2); only the guild's owner turns deny on. Off in
// this release: the first
// release ships everything that reads (the fold, audience keys, the tolerant
// receiver, chanSeal 2 in hello), and only the next turns issuing on, once
// self-update has moved most devices (BOT-ACCESS.md §6.3). CONCORD_BOT_ACCESS=1
// turns it on for tests and trials. Folding and enforcing a record that is in
// the log does not depend on it. Read on each use, so a test can set it.
func botAccessIssuing() bool { return os.Getenv("CONCORD_BOT_ACCESS") == "1" }

// BotAccessIssuing reports whether this build signs bot_access records.
func BotAccessIssuing() bool { return botAccessIssuing() }

// Caps on one record, enforced in replay (§4).
const (
	maxBotAccessBots     = 64
	maxBotAccessChannels = 256 // per bot
	maxBotAccessRecord   = 48 << 10
)

// ChanGrant is one channel a bot may read, and the time from which it may
// read it: unix seconds, 0 for all of the channel's history. The time limits
// what history sync serves the bot; live messages after the grant reach it
// because the channel's audience key is wrapped to it.
type ChanGrant struct {
	ID   string `json:"id"`
	From int64  `json:"from,omitempty"`
}

// BotGrant is one bot's line of the record: every channel, or a list.
type BotGrant struct {
	Bot      string      `json:"bot"`
	All      bool        `json:"all,omitempty"`
	Channels []ChanGrant `json:"ch,omitempty"`
}

// BotAccessRec is the guild's bot_access record. Deny false is "bots read as
// any member does" and lists nothing; Deny true lists each bot's grants. A bot
// the list does not name reads nothing.
type BotAccessRec struct {
	Deny bool       `json:"deny"`
	Bots []BotGrant `json:"bots,omitempty"`
}

// grantOf is the bot's line, nil if it has none.
func (r *BotAccessRec) grantOf(fpr string) *BotGrant {
	if r == nil {
		return nil
	}
	i := sort.Search(len(r.Bots), func(i int) bool { return r.Bots[i].Bot >= fpr })
	if i < len(r.Bots) && r.Bots[i].Bot == fpr {
		return &r.Bots[i]
	}
	return nil
}

// channel is the bot's grant for one channel id, if listed.
func (g *BotGrant) channel(id string) (ChanGrant, bool) {
	if g == nil {
		return ChanGrant{}, false
	}
	i := sort.Search(len(g.Channels), func(i int) bool { return g.Channels[i].ID >= id })
	if i < len(g.Channels) && g.Channels[i].ID == id {
		return g.Channels[i], true
	}
	return ChanGrant{}, false
}

func (r BotAccessRec) valid() bool {
	if !r.Deny {
		return len(r.Bots) == 0 // one spelling for "allowed by default"
	}
	if len(r.Bots) > maxBotAccessBots {
		return false
	}
	for i, b := range r.Bots {
		if b.Bot == "" || len(b.Bot) > maxAccessIDLen || (i > 0 && b.Bot <= r.Bots[i-1].Bot) {
			return false
		}
		if b.All == (len(b.Channels) > 0) {
			return false // every channel, or a non-empty list: never both, never neither
		}
		if len(b.Channels) > maxBotAccessChannels {
			return false
		}
		for j, c := range b.Channels {
			if c.ID == "" || len(c.ID) > maxAccessIDLen || c.From < 0 ||
				(j > 0 && c.ID <= b.Channels[j-1].ID) {
				return false
			}
		}
	}
	return true
}

// encode is the canonical text of a record.
func (r BotAccessRec) encode() string {
	b, _ := json.Marshal(r)
	return string(b)
}

// normalize sorts and dedupes a record built in any order: the later line for
// a repeated bot, the later grant for a repeated channel, empty lines dropped.
// encode of the result is canonical if it is within the caps.
func (r BotAccessRec) normalize() BotAccessRec {
	out := BotAccessRec{Deny: r.Deny}
	if !r.Deny {
		return out
	}
	byBot := map[string]BotGrant{}
	for _, b := range r.Bots {
		if b.Bot == "" {
			continue
		}
		byBot[b.Bot] = b
	}
	for _, b := range byBot {
		g := BotGrant{Bot: b.Bot, All: b.All}
		if !b.All {
			byCh := map[string]ChanGrant{}
			for _, c := range b.Channels {
				if c.ID == "" {
					continue
				}
				if c.From < 0 {
					c.From = 0
				}
				byCh[c.ID] = c
			}
			for _, c := range byCh {
				g.Channels = append(g.Channels, c)
			}
			sort.Slice(g.Channels, func(i, j int) bool { return g.Channels[i].ID < g.Channels[j].ID })
			if len(g.Channels) == 0 {
				continue // reads nothing: the same as no line
			}
		}
		out.Bots = append(out.Bots, g)
	}
	sort.Slice(out.Bots, func(i, j int) bool { return out.Bots[i].Bot < out.Bots[j].Bot })
	return out
}

// parseBotAccess reads a bot_access record and refuses anything not in
// canonical form, in replay, so every honest node refuses the same op.
func parseBotAccess(s string) (BotAccessRec, bool) {
	if len(s) == 0 || len(s) > maxBotAccessRecord {
		return BotAccessRec{}, false
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(s)))
	dec.DisallowUnknownFields()
	var r BotAccessRec
	if err := dec.Decode(&r); err != nil || dec.More() {
		return BotAccessRec{}, false
	}
	if !r.valid() || r.encode() != s {
		return BotAccessRec{}, false
	}
	return r, true
}

// heldBotAccessPlaceholder is what a fold holds when it knows a bot_access op
// exists but cannot count it (owner unverified or disputed): deny, no grants.
var heldBotAccessPlaceholder = &BotAccessRec{Deny: true}

// botAccessClosing reports whether the guild's bot rule can keep a bot out of
// anything: a deny record of this reign, or any held one (§3.3 rules 3-5).
func (st GuildState) botAccessClosing() bool {
	if st.BotAccess != nil {
		return st.BotAccess.Deny || st.accessDisputed
	}
	return st.HeldBotAccess != nil
}

// botGate is the gate of §3.3, asked of one channel (not its parents: CanSeeIn
// asks it of each) and one account.
//
//  1. An account that is not a marked bot passes; a held mark is a mark.
//  2. The owner passes.
//  3. With no record in the log, everyone passes.
//  4. With the record held, or the owner disputed, no bot passes.
//  5. With bots allowed by default, every bot passes.
//  6. Otherwise a bot passes where the record grants it: every channel, the
//     channel itself, or a thread whose signed parents are all granted.
func (st GuildState) botGate(channelID, fpr string) bool {
	if !st.IsBot(fpr) {
		return true
	}
	if fpr == st.owner && !st.accessDisputed {
		return true
	}
	if st.BotAccess == nil {
		return st.HeldBotAccess == nil
	}
	if st.accessDisputed {
		return false
	}
	if !st.BotAccess.Deny {
		return true
	}
	g := st.BotAccess.grantOf(fpr)
	if g == nil {
		return false
	}
	if g.All {
		return true
	}
	if _, ok := g.channel(channelID); ok {
		return true
	}
	ps := st.signedParents(channelID, g)
	if len(ps) == 0 {
		return false
	}
	for _, p := range ps {
		if _, ok := g.channel(p); !ok {
			return false
		}
	}
	return true
}

// signedParents are the parents of a thread that no member can forge: the
// granted channels its id was made under (domain.NewThreadID), and those the
// owner's thread_bind ops name. A channel record's Parent is unsigned and
// never counts here, so a forged record that calls a private channel a thread
// of a granted one lets no bot in (§3.3).
func (st GuildState) signedParents(channelID string, g *BotGrant) []string {
	var ps []string
	for _, b := range st.ThreadBinds[channelID] {
		ps = append(ps, b.Parent)
	}
	if len(channelID) == 32 {
		for _, c := range g.Channels {
			if domain.ThreadOf(channelID, c.ID) && !containsStr(ps, c.ID) {
				ps = append(ps, c.ID)
			}
		}
	}
	return ps
}

// markedBots is every account marked a bot, this reign or held, sorted.
func (st GuildState) markedBots() []string {
	out := make([]string, 0, len(st.Bots)+len(st.HeldBots))
	for f, b := range st.Bots {
		if b {
			out = append(out, f)
		}
	}
	for f, b := range st.HeldBots {
		if b && !st.Bots[f] {
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out
}

// audienceBots is the set of marked bots that may read a channel that is not
// restricted by its own record, sorted: what names its audience (§3.4). It is
// computed from owner-signed ops (marks, the record, thread binds) and the
// channel record's parent, which can only take bots out.
func (st GuildState) audienceBots(channelID, rec string) []string {
	var out []string
	for _, b := range st.markedBots() {
		if b == st.owner && !st.accessDisputed {
			continue // the owner is in every audience as the owner
		}
		if st.CanSeeIn(channelID, rec, b) {
			out = append(out, b)
		}
	}
	return out
}

// GatedIn reports whether the bot rule seals the channel: some marked bot may
// not read it (§3.3, "When a channel is sealed"). Read from owner-signed ops
// alone; neither the roster nor bans and kicks enter into it.
func (st GuildState) GatedIn(channelID, rec string) bool {
	if !st.botAccessClosing() {
		return false
	}
	for _, b := range st.markedBots() {
		if b == st.owner && !st.accessDisputed {
			continue
		}
		if !st.CanSeeIn(channelID, rec, b) {
			return true
		}
	}
	return false
}

// SealedIn reports whether the channel's messages are sealed: restricted by
// its own record (or a parent's), or gated.
func (st GuildState) SealedIn(channelID, rec string) bool {
	return st.RestrictedIn(channelID, rec) || st.GatedIn(channelID, rec)
}

// audiencePrefix starts every audience id. A channel id never contains a
// colon (domain.NewID, NewThreadID), so an audience id and a channel id can
// never be the same string in the key tables.
const audiencePrefix = "aud:"

// audienceID names the audience of a set of bots (sorted fingerprints) in a
// guild: the guild's people plus those bots. The guild is in the hash so an
// id is never shared between guilds in the key tables, which are keyed by
// scope alone.
func audienceID(guildID string, bots []string) string {
	h := sha256.New()
	h.Write([]byte("concord audience v1\x00"))
	h.Write([]byte(guildID))
	h.Write([]byte{0})
	for _, b := range bots {
		h.Write([]byte(b))
		h.Write([]byte{0})
	}
	return audiencePrefix + hex.EncodeToString(h.Sum(nil)[:16])
}

// isAudienceID reports whether a key scope names an audience.
func isAudienceID(s string) bool {
	return len(s) == len(audiencePrefix)+32 && s[:len(audiencePrefix)] == audiencePrefix
}

// BotReadReason says why a bot may or may not read a channel, for the
// screens: the record's words, computed by the gate.
func (st GuildState) botReadReason(channelID, rec, fpr string) string {
	switch {
	case !st.IsBot(fpr):
		return "not a bot"
	case fpr == st.owner && !st.accessDisputed:
		return "owner"
	case st.RestrictedIn(channelID, rec) && !st.CanSeeIn(channelID, rec, fpr) && st.botGate(channelID, fpr):
		return "channel rule"
	case st.BotAccess == nil && st.HeldBotAccess == nil:
		return "open to all"
	case st.BotAccess == nil, st.accessDisputed:
		return "held"
	case !st.BotAccess.Deny:
		return "open to all"
	}
	g := st.BotAccess.grantOf(fpr)
	switch {
	case g == nil:
		return "denied"
	case g.All:
		return "every channel"
	}
	if !st.CanSeeIn(channelID, rec, fpr) {
		return "denied"
	}
	return "granted"
}

// applyBotAccessOp folds one bot_access op: the current owner's, canonical,
// within the caps, bound to this guild (the caller checked the binding). It
// replaces the record whole and ends any hold.
func (st *GuildState) applyBotAccessOp(isOwner bool, o govOp) bool {
	if !isOwner || o.Seconds <= 0 {
		return false
	}
	r, ok := parseBotAccess(o.Name)
	if !ok {
		return false
	}
	st.BotAccess = &r
	st.BotAccessVer = o.Seconds
	st.HeldBotAccess = nil
	st.heldBotAccessVer = 0
	return true
}
