package app

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/compactcode"
)

// botinvite.go is admission under the bot rule (BOT-ACCESS.md §7): the bot
// invite, which marks whoever redeems it before it is admitted, and mark
// before admit for every honest committer, which holds a declared bot back
// until the owner has decided on it.

// botInvitePrefix starts a bot invite: a CI1 body, then the token. Builds
// without the feature do not read it, so a bot invite can never be redeemed
// as an ordinary one by a client that would not carry the token.
const botInvitePrefix = "CB1"

// botInviteTTL is how long a bot invite may be redeemed; one use.
const botInviteTTL = 7 * 24 * time.Hour

// maxBotInvites bounds the bot invites one device holds open.
const maxBotInvites = 64

type botInvite struct {
	guildID string
	until   time.Time
}

type botInviteState struct {
	mu      sync.Mutex
	loaded  bool
	tokens  map[string]botInvite
	pending map[string]map[string]PendingBot // guild -> fpr -> request
}

// PendingBot is a declared bot that asked to join while the bot rule was on
// and the owner had not decided on it: the owner's "a bot is asking to join".
type PendingBot struct {
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
	Via         string `json:"via"` // the member whose device holds the request
	At          int64  `json:"at"`  // unix seconds
}

const maxPendingBots = 64

func encodeBotInvite(ic inviteCode, token string) string {
	b := appendInviteBody(make([]byte, 0, 256), ic)
	b = compactcode.AppendString(b, token)
	return botInvitePrefix + base64.RawURLEncoding.EncodeToString(b)
}

func decodeBotInvite(s string) (inviteCode, error) {
	ic, _, err := decodeBotInviteTok(s)
	return ic, err
}

func decodeBotInviteTok(s string) (inviteCode, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return inviteCode{}, "", errors.New("app: bad invite code")
	}
	r := compactcode.NewReader(raw)
	ic := readInviteBody(r, true)
	tok := r.String()
	if r.Err() != nil || r.More() || ic.GuildID == "" || ic.OwnerID == "" || len(tok) != 32 {
		return inviteCode{}, "", errors.New("app: bad invite code")
	}
	return ic, tok, nil
}

// botInviteToken is a bot invite's token, "" for any other code. The token
// is kept out of inviteCode, whose fields the formal model names.
func botInviteToken(code string) string {
	rest, ok := strings.CutPrefix(code, botInvitePrefix)
	if !ok {
		return ""
	}
	_, tok, err := decodeBotInviteTok(rest)
	if err != nil {
		return ""
	}
	return tok
}

// botInviteSettingKey is where this device keeps its open bot invites.
const botInviteSettingKey = "bot_invites"

type botInviteRow struct {
	Token string `json:"t"`
	Guild string `json:"g"`
	Until int64  `json:"u"`
}

func (s *Service) botInvitesLocked() *botInviteState {
	b := &s.botInv
	if b.loaded {
		return b
	}
	b.loaded = true
	b.tokens = map[string]botInvite{}
	b.pending = map[string]map[string]PendingBot{}
	if s.store == nil {
		return b
	}
	if raw, err := s.store.GetSetting(botInviteSettingKey); err == nil && raw != "" {
		var rows []botInviteRow
		if json.Unmarshal([]byte(raw), &rows) == nil {
			for _, r := range rows {
				b.tokens[r.Token] = botInvite{guildID: r.Guild, until: time.Unix(r.Until, 0)}
			}
		}
	}
	return b
}

func (s *Service) saveBotInvitesLocked(b *botInviteState) {
	if s.store == nil {
		return
	}
	now := time.Now()
	rows := []botInviteRow{}
	for t, v := range b.tokens {
		if now.Before(v.until) {
			rows = append(rows, botInviteRow{Token: t, Guild: v.guildID, Until: v.until.Unix()})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Token < rows[j].Token })
	raw, _ := json.Marshal(rows)
	_ = s.store.SetSetting(botInviteSettingKey, string(raw))
}

// BotInviteCode makes a one-use invite for a bot: whoever redeems it, on this
// device, is marked a bot before it is admitted, whether or not it says it
// is one. The owner only (only the owner's mark counts), and only where the
// guild's access ops fold.
func (s *Service) BotInviteCode(guildID string) (string, error) {
	if !chanAccessEnabled {
		return "", errChanAccessOff
	}
	if s.accessLegacy(guildID) {
		return "", errAccessLegacy
	}
	if s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return "", fmt.Errorf("app: only the guild's owner can invite a bot")
	}
	if s.accessDisputed(guildID) {
		return "", errOwnerDisputed
	}
	code, err := s.InviteCode(guildID)
	if err != nil {
		return "", err
	}
	ic, err := decodeInviteCode(code)
	if err != nil {
		return "", err
	}
	var tok [16]byte
	if _, err := rand.Read(tok[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(tok[:])
	s.botInv.mu.Lock()
	b := s.botInvitesLocked()
	now := time.Now()
	for t, v := range b.tokens {
		if !now.Before(v.until) {
			delete(b.tokens, t)
		}
	}
	if len(b.tokens) >= maxBotInvites {
		s.botInv.mu.Unlock()
		return "", fmt.Errorf("app: too many bot invites are open; wait for some to be used or to expire")
	}
	b.tokens[token] = botInvite{guildID: guildID, until: now.Add(botInviteTTL)}
	s.saveBotInvitesLocked(b)
	s.botInv.mu.Unlock()
	return encodeBotInvite(ic, token), nil
}

// takeBotInvite spends a bot invite of guildID, reporting whether it was open.
func (s *Service) takeBotInvite(guildID, token string) bool {
	s.botInv.mu.Lock()
	defer s.botInv.mu.Unlock()
	b := s.botInvitesLocked()
	v, ok := b.tokens[token]
	if !ok || v.guildID != guildID || !time.Now().Before(v.until) {
		return false
	}
	delete(b.tokens, token)
	s.saveBotInvitesLocked(b)
	return true
}

// botRuleOn reports whether the guild's bot rule is in force or held: the
// state in which a declared bot must be decided on before it is admitted.
func (s *Service) botRuleOn(guildID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.accessStateLocked(guildID)
	return ok && st.botAccessClosing()
}

// botAdmission is handleInviteRequest's bot step. It returns a refusal, or
// "" to go on to admission.
func (s *Service) botAdmission(guildID string, req inviteRequest) string {
	fpr := accountFingerprintOf(req.Credential)
	self := s.id.Fingerprint()
	isOwner := s.effectiveOwner(guildID) == self
	if req.BotToken != "" {
		// A bot invite names this device; an unknown, spent or expired token is
		// refused rather than served as an ordinary join, which would admit the
		// bot as a person.
		if !isOwner || !s.takeBotInvite(guildID, req.BotToken) {
			return "this bot invite is not valid any more; ask the guild's owner for a new one"
		}
		if !s.IsMarkedBot(guildID, fpr) {
			name := ""
			if _, ours := s.ourAgent(fpr); ours {
				name = self
			}
			if err := s.markBot(guildID, fpr, true, name); err != nil {
				return "could not mark the bot before admitting it; try again"
			}
		}
		s.noteDeclaredBot(fpr)
		return ""
	}
	if !req.Profile.Bot || isOwner {
		return "" // the owner marks a declared bot itself, in admitRound
	}
	// Mark before admit, for everyone (§7.1): with the rule on, a committer
	// that is not the owner admits a declared bot only once the owner has
	// decided on it. A held decision counts: it is still the owner's.
	s.mu.RLock()
	st, ok := s.accessStateLocked(guildID)
	_, heldDecision := st.HeldBots[fpr]
	decided := ok && (st.BotDecided[fpr] || heldDecision)
	on := ok && st.botAccessClosing()
	s.mu.RUnlock()
	if !on || decided {
		return ""
	}
	s.notePendingBot(guildID, PendingBot{Fingerprint: fpr, Name: req.Profile.Name, Via: self, At: time.Now().Unix()}, true)
	return "the guild's owner has to approve a bot before it joins; they have been asked. Try again once they have"
}

// notePendingBot records a bot waiting for the owner, and, from the device
// that holds the request, tells the guild so the owner's devices list it.
func (s *Service) notePendingBot(guildID string, p PendingBot, publish bool) {
	if !fprRe.MatchString(p.Fingerprint) || len(p.Name) > 64 {
		return
	}
	s.botInv.mu.Lock()
	b := s.botInvitesLocked()
	m := b.pending[guildID]
	if m == nil {
		m = map[string]PendingBot{}
		b.pending[guildID] = m
	}
	_, had := m[p.Fingerprint]
	if !had && len(m) >= maxPendingBots {
		s.botInv.mu.Unlock()
		return
	}
	m[p.Fingerprint] = p
	s.botInv.mu.Unlock()
	if !publish || had {
		return
	}
	s.mu.RLock()
	var groupID []byte
	if g, ok := s.guilds[guildID]; ok {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if groupID != nil {
		s.publishMeta(groupID, guildMeta{Type: "bot_asks", Fingerprint: p.Fingerprint, Name: p.Name})
	}
}

// receiveBotAsks takes a "bot_asks" frame: only from a member who may admit,
// and only kept while the account is undecided.
func (s *Service) receiveBotAsks(guildID, actor, target, name string) {
	if !s.memberHasPerm(guildID, actor, PermManageMembers) {
		return
	}
	s.notePendingBot(guildID, PendingBot{Fingerprint: target, Name: name, Via: actor, At: time.Now().Unix()}, false)
}

// PendingBots lists the bots waiting for the owner in a guild, dropping any
// the owner has since decided on.
func (s *Service) PendingBots(guildID string) []PendingBot {
	s.mu.RLock()
	st, ok := s.accessStateLocked(guildID)
	s.mu.RUnlock()
	s.botInv.mu.Lock()
	defer s.botInv.mu.Unlock()
	b := s.botInvitesLocked()
	out := []PendingBot{}
	for f, p := range b.pending[guildID] {
		if ok && st.BotDecided[f] {
			delete(b.pending[guildID], f)
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Fingerprint < out[j].Fingerprint })
	return out
}
