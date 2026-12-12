package app

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
)

// An agent is a bot with an owner: an account that declares itself a bot and
// carries a person's signed word that it is theirs. Clients show that word
// next to the bot tag, so everyone in a chat can see whose it is.
//
// Two signed statements carry it, both by the OWNER's account key:
//
//   - A grant: "this fingerprint is my agent". The owner hands it to the agent
//     over their pairing DM, and the agent presents it in its own profile
//     announce. A receiver takes a grant only from the account it names, in an
//     announce where that account says it is a bot, and checks the signature
//     itself. So a bot cannot claim an owner who did not sign, and an owner
//     cannot hang the label on an account that does not present it.
//   - A stamp: "my grants signed before this moment are void". It rides the
//     owner's own profile announce. That is revocation: the owner signs a new
//     stamp and gives the agents it keeps a fresh grant.
//
// Nothing here lets an agent act for its owner. The statements are about the
// agent; the owner's key signs them in the owner's app and never leaves it.
//
// Both ride the profile frame as optional fields and are taken straight off
// it (applyProfileMeta), never stored in a Profile and never relayed in a
// sync roster: what counts is that the account itself said it. An older
// build ignores both fields. A frame without them clears nothing, because a
// linked device or an older build of the same account sends exactly that;
// only a stamp, or a newer grant, replaces what a receiver holds.

const (
	agentLinkVersion = 1
	agentGrantDomain = "concord/agent-grant/v1\x00"
	agentEpochDomain = "concord/agent-epoch/v1\x00"

	agentGrantsKey = "agent.grants" // settings: grants learned or issued, by agent
	agentEpochsKey = "agent.epochs" // settings: stamps learned or signed, by owner
	agentOwnKey    = "agent.own"    // settings: the grant this account presents
	agentListKey   = "agent.list"   // settings: the agents this device paired

	// AgentControlPrefix starts a control line: what an owner's app sends its
	// agent over their pairing DM (docs/BOTS.md).
	AgentControlPrefix = "!agent "

	// maxOwnedAgents bounds one owner's list, and maxAgentChannels the
	// channels noted for one agent. Both are far above any real use.
	maxOwnedAgents   = 32
	maxAgentChannels = 256
)

// AgentGrant is an owner's signed statement that an account is their agent.
type AgentGrant struct {
	V     int    `json:"v"`
	Owner []byte `json:"owner"` // the owner's account public key
	Agent string `json:"agent"` // the agent's fingerprint
	At    int64  `json:"at"`    // when the owner signed it, unix milliseconds
	Sig   []byte `json:"sig"`
}

// AgentEpoch is an owner's signed statement that every grant of theirs
// signed before NotBefore is void.
type AgentEpoch struct {
	V         int    `json:"v"`
	Owner     []byte `json:"owner"`
	NotBefore int64  `json:"nb"`
	Sig       []byte `json:"sig"`
}

// agentSigned is what a statement's signature covers. The public key has a
// fixed length and the stamp a fixed width, so the agent's fingerprint (a
// grant only) is whatever follows and no two statements share bytes.
func agentSigned(domain string, owner []byte, at int64, agent string) []byte {
	m := make([]byte, 0, len(domain)+len(owner)+8+len(agent))
	m = append(m, domain...)
	m = append(m, owner...)
	m = binary.BigEndian.AppendUint64(m, uint64(at))
	return append(m, agent...)
}

func signAgentGrant(id *identity.Identity, agent string, at int64) AgentGrant {
	pub := []byte(id.PublicKey())
	return AgentGrant{V: agentLinkVersion, Owner: pub, Agent: agent, At: at,
		Sig: id.Sign(agentSigned(agentGrantDomain, pub, at, agent))}
}

func signAgentEpoch(id *identity.Identity, notBefore int64) AgentEpoch {
	pub := []byte(id.PublicKey())
	return AgentEpoch{V: agentLinkVersion, Owner: pub, NotBefore: notBefore,
		Sig: id.Sign(agentSigned(agentEpochDomain, pub, notBefore, ""))}
}

// valid reports whether the grant is well formed and its owner signed it. An
// account is never its own agent.
func (g *AgentGrant) valid() bool {
	if g == nil || g.V != agentLinkVersion || len(g.Owner) != ed25519.PublicKeySize ||
		len(g.Sig) != ed25519.SignatureSize || g.At <= 0 || g.Agent == "" || len(g.Agent) > 64 {
		return false
	}
	if identity.FingerprintOf(g.Owner) == g.Agent {
		return false
	}
	return identity.Verify(g.Owner, agentSigned(agentGrantDomain, g.Owner, g.At, g.Agent), g.Sig)
}

func (e *AgentEpoch) valid() bool {
	if e == nil || e.V != agentLinkVersion || len(e.Owner) != ed25519.PublicKeySize ||
		len(e.Sig) != ed25519.SignatureSize || e.NotBefore <= 0 {
		return false
	}
	return identity.Verify(e.Owner, agentSigned(agentEpochDomain, e.Owner, e.NotBefore, ""), e.Sig)
}

// EncodeAgentGrant is the grant as one word of text, for a control line.
func EncodeAgentGrant(g AgentGrant) string {
	b, _ := json.Marshal(g)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeAgentGrant(text string) (AgentGrant, error) {
	var g AgentGrant
	if len(text) > 1024 {
		return g, errors.New("app: not an agent grant")
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil || json.Unmarshal(b, &g) != nil || !g.valid() {
		return g, errors.New("app: not an agent grant")
	}
	return g, nil
}

// OwnedAgent is one agent this device paired: where its pairing DM is, and
// this device's copy of where it was told to answer. The copy is for display.
// What the agent does is what its own policy says (cmd/concord/agent.go).
type OwnedAgent struct {
	Fingerprint string `json:"fingerprint"`
	Guild       string `json:"guild"`   // the pairing DM
	Channel     string `json:"channel"` // its one channel: where control lines go
	Since       int64  `json:"since"`   // unix milliseconds
	// Channels: channel id -> "owner" or "anyone". A channel not named is off.
	Channels map[string]string `json:"channels,omitempty"`
}

// agentState is everything the Service keeps about agents. It has its own
// lock (agentMu), and is loaded from the settings table on first use, so a
// Service built without Start, as tests do, works the same.
type agentState struct {
	loaded bool
	grants map[string]AgentGrant // by the agent's fingerprint
	epochs map[string]AgentEpoch // by the owner's fingerprint
	own    *AgentGrant           // what this account presents (a bot's)
	list   []OwnedAgent          // what this device paired (an owner's)
}

// agentsLocked returns the state, loading it once. Call with agentMu held.
func (s *Service) agentsLocked() *agentState {
	a := &s.agents
	if a.loaded {
		return a
	}
	a.loaded = true
	a.grants, a.epochs = map[string]AgentGrant{}, map[string]AgentEpoch{}
	if s.store == nil {
		return a
	}
	read := func(key string, into any) {
		if raw, err := s.store.GetSetting(key); err == nil && raw != "" {
			_ = json.Unmarshal([]byte(raw), into)
		}
	}
	var grants map[string]AgentGrant
	read(agentGrantsKey, &grants)
	for fpr, g := range grants {
		// Held to today's rules, whatever build stored it.
		if g.valid() && g.Agent == fpr {
			a.grants[fpr] = g
		}
	}
	var epochs map[string]AgentEpoch
	read(agentEpochsKey, &epochs)
	for fpr, e := range epochs {
		if e.valid() && identity.FingerprintOf(e.Owner) == fpr {
			a.epochs[fpr] = e
		}
	}
	var own AgentGrant
	read(agentOwnKey, &own)
	if own.valid() && own.Agent == s.id.Fingerprint() {
		a.own = &own
	}
	read(agentListKey, &a.list)
	return a
}

func (s *Service) saveAgentSetting(key string, v any) {
	if s.store == nil {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	_ = s.store.SetSetting(key, string(b))
}

// learnAgentLink takes what a profile announce carried. actor is the account
// that sent it (the MLS sender), and declaresBot whether the same announce
// said it is a bot. It reports whether anything a client shows has changed.
//
// The tables grow by at most one entry per account that announces to us,
// like the profiles themselves, and an entry's size is fixed by valid.
func (s *Service) learnAgentLink(actor string, declaresBot bool, g *AgentGrant, e *AgentEpoch) bool {
	if actor == "" || (g == nil && e == nil) {
		return false
	}
	changed := false
	s.agentMu.Lock()
	a := s.agentsLocked()
	// A grant, from the agent it names. Our own is set by SetAgentGrant, from
	// our owner's hand, and never learned back from the room.
	if g != nil && declaresBot && g.Agent == actor && actor != s.id.Fingerprint() {
		if prev, ok := a.grants[actor]; (!ok || g.At > prev.At) && g.valid() {
			a.grants[actor] = *g
			s.saveAgentSetting(agentGrantsKey, a.grants)
			changed = true
		}
	}
	// A stamp, from the owner it speaks for. That includes our own account:
	// a linked device learns what another one of ours signed.
	if e != nil && len(e.Owner) == ed25519.PublicKeySize && identity.FingerprintOf(e.Owner) == actor {
		if prev, ok := a.epochs[actor]; (!ok || e.NotBefore > prev.NotBefore) && e.valid() {
			a.epochs[actor] = *e
			s.saveAgentSetting(agentEpochsKey, a.epochs)
			changed = true
		}
	}
	s.agentMu.Unlock()
	return changed
}

// AgentOwner returns the fingerprint of the account that vouches for agent,
// or "" when none does: no grant was presented, or its owner has voided it.
func (s *Service) AgentOwner(agent string) string {
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	a := s.agentsLocked()
	g, ok := a.grants[agent]
	if !ok {
		return ""
	}
	owner := identity.FingerprintOf(g.Owner)
	if e, ok := a.epochs[owner]; ok && g.At < e.NotBefore {
		return ""
	}
	return owner
}

// ownAgentLink is what our own profile announce carries: the grant we
// present, if we are a bot with one, and our account's stamp, if it has
// signed one.
func (s *Service) ownAgentLink() (*AgentGrant, *AgentEpoch) {
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	a := s.agentsLocked()
	var g *AgentGrant
	if s.declaredBot && a.own != nil {
		c := *a.own
		g = &c
	}
	var e *AgentEpoch
	if ep, ok := a.epochs[s.id.Fingerprint()]; ok {
		e = &ep
	}
	return g, e
}

// ── The agent's side ────────────────────────────────────────────────────

// SetAgentGrant takes the grant our owner sent and presents it from now on.
// Only an account that declares itself a bot carries one.
func (s *Service) SetAgentGrant(text string) error {
	if !s.declaredBot {
		return errors.New("app: only a bot carries an agent grant")
	}
	g, err := decodeAgentGrant(text)
	if err != nil {
		return err
	}
	if g.Agent != s.id.Fingerprint() {
		return errors.New("app: this grant is for another account")
	}
	s.agentMu.Lock()
	a := s.agentsLocked()
	a.own = &g
	s.saveAgentSetting(agentOwnKey, g)
	s.agentMu.Unlock()
	s.announceProfileAll()
	return nil
}

// ClearAgentGrant stops presenting a grant.
func (s *Service) ClearAgentGrant() {
	s.agentMu.Lock()
	a := s.agentsLocked()
	a.own = nil
	if s.store != nil {
		_ = s.store.DeleteSetting(agentOwnKey)
	}
	s.agentMu.Unlock()
	s.announceProfileAll()
}

// ── The owner's side ────────────────────────────────────────────────────

// NewAgentInvite starts a pairing: a fresh DM this account founds, and the
// one-time code that lets an agent into it. The code is an ordinary DM
// invite. It carries nothing of this account's keys.
func (s *Service) NewAgentInvite() (code, guildID string, err error) {
	return s.newDMInvite()
}

// pairingDM checks that guildID is a DM this account founded and returns its
// channel and the other members.
func (s *Service) pairingDM(guildID string) (channel string, others []string, err error) {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var owner []byte
	var kind string
	if ok {
		owner, kind = g.OwnerID, g.Kind
		if len(g.Channels) > 0 {
			channel = g.Channels[0].ID
		}
	}
	s.mu.RUnlock()
	if !ok || kind != "dm" || channel == "" || identity.FingerprintOf(owner) != s.id.Fingerprint() {
		return "", nil, errors.New("app: not a pairing this device started")
	}
	creds, err := s.GuildMembers(guildID)
	if err != nil {
		return "", nil, err
	}
	seen := map[string]bool{s.id.Fingerprint(): true}
	for _, c := range creds {
		if f := accountFingerprintOf(c); f != "" && !seen[f] {
			seen[f] = true
			others = append(others, f)
		}
	}
	return channel, others, nil
}

// PendingAgent reports who has joined a pairing DM: the account's
// fingerprint and whether it says it is a bot. ok is false while nobody has.
func (s *Service) PendingAgent(guildID string) (fingerprint string, declaresBot, ok bool, err error) {
	_, others, err := s.pairingDM(guildID)
	if err != nil || len(others) == 0 {
		return "", false, false, err
	}
	if len(others) > 1 {
		return "", false, false, errors.New("app: more than one account used this pairing code; start over")
	}
	s.mu.RLock()
	declaresBot = s.declaredBots[others[0]]
	s.mu.RUnlock()
	return others[0], declaresBot, true, nil
}

// ApproveAgent makes the account that joined a pairing DM this account's
// agent: it is marked verified (the owner compared its fingerprint), and it
// is sent a grant to present. Only an account that says it is a bot can be an
// agent, so a person's account can never be labelled as one.
func (s *Service) ApproveAgent(guildID, fingerprint string) error {
	channel, _, err := s.pairingDM(guildID)
	if err != nil {
		return err
	}
	pending, declaresBot, ok, err := s.PendingAgent(guildID)
	if err != nil {
		return err
	}
	if !ok || pending != fingerprint {
		return errors.New("app: that account is not waiting in this pairing")
	}
	if !declaresBot {
		return errors.New("app: this account does not say it is a bot, so it cannot be an agent")
	}
	if err := s.VerifyFingerprint(fingerprint); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	s.agentMu.Lock()
	a := s.agentsLocked()
	known := false
	for _, o := range a.list {
		known = known || o.Fingerprint == fingerprint
	}
	if !known && len(a.list) >= maxOwnedAgents {
		s.agentMu.Unlock()
		return fmt.Errorf("app: at most %d agents", maxOwnedAgents)
	}
	// Never before our own stamp, or the grant would be void as signed.
	if e, ok := a.epochs[s.id.Fingerprint()]; ok && now < e.NotBefore {
		now = e.NotBefore
	}
	g := signAgentGrant(s.id, fingerprint, now)
	a.grants[fingerprint] = g
	s.saveAgentSetting(agentGrantsKey, a.grants)
	if !known {
		a.list = append(a.list, OwnedAgent{Fingerprint: fingerprint, Guild: guildID, Channel: channel, Since: now})
		s.saveAgentSetting(agentListKey, a.list)
	}
	s.agentMu.Unlock()
	if _, err := s.SendMessage(channel, AgentControlPrefix+"grant "+EncodeAgentGrant(g), "", ""); err != nil {
		return fmt.Errorf("app: the agent is approved, but the grant did not reach it: %w", err)
	}
	s.emitGuildUpdate()
	return nil
}

// Agents lists the agents this device paired, oldest first.
func (s *Service) Agents() []OwnedAgent {
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	a := s.agentsLocked()
	out := make([]OwnedAgent, 0, len(a.list))
	for _, o := range a.list {
		c := o
		c.Channels = make(map[string]string, len(o.Channels))
		for k, v := range o.Channels {
			c.Channels[k] = v
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Since < out[j].Since })
	return out
}

var errNotOurAgent = errors.New("app: not an agent of this device's")

// pairingClosedTo reports whether a join request for guildID must be refused
// because it is the pairing DM of an approved agent and the account asking is
// neither that agent nor this one. A pairing code is an ordinary invite: it
// names the DM and holds no secret, so it goes on working for whoever finds
// it in a terminal's history. Once the agent is approved the DM is for the
// two of them, since it is where the agent takes its owner's orders.
func (s *Service) pairingClosedTo(guildID, fingerprint string) bool {
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	for _, o := range s.agentsLocked().list {
		if o.Guild == guildID {
			return fingerprint != o.Fingerprint && fingerprint != s.id.Fingerprint()
		}
	}
	return false
}

// tellAgent sends one of our agents a control line over its pairing DM. A
// line that gives the agent something (private) is refused once that DM
// holds anyone else: it can carry an invite, and the agent would not obey it
// there anyway. One that takes something away is always sent.
func (s *Service) tellAgent(fingerprint, line string, private bool) error {
	var guild string
	s.agentMu.Lock()
	for _, o := range s.agentsLocked().list {
		if o.Fingerprint == fingerprint {
			guild = o.Guild
		}
	}
	s.agentMu.Unlock()
	if guild == "" {
		return errNotOurAgent
	}
	channel, others, err := s.pairingDM(guild)
	if err != nil {
		return err
	}
	if private && (len(others) != 1 || others[0] != fingerprint) {
		return errors.New("app: the pairing DM with this agent is no longer private; revoke it and pair again")
	}
	_, err = s.SendMessage(channel, AgentControlPrefix+line, "", "")
	return err
}

// AgentJoin asks an agent to join a guild, with an invite this account may
// give. Being a member lets it answer nowhere yet: each channel is its own
// choice (SetAgentChannel). A direct message is not a guild: an agent gets
// into a group DM the way a person does, by being added when it is made.
func (s *Service) AgentJoin(fingerprint, guildID string) error {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	dm := ok && g.Kind != ""
	s.mu.RUnlock()
	if dm {
		return errors.New("app: an agent is added to a guild, not to a direct message")
	}
	code, err := s.InviteCode(guildID)
	if err != nil {
		return err
	}
	return s.tellAgent(fingerprint, "join "+code, true)
}

// SetAgentChannel tells an agent where it may answer. mode is "off", "owner"
// (it answers this account only) or "anyone".
func (s *Service) SetAgentChannel(fingerprint, channelID, mode string) error {
	if mode != "off" && mode != "owner" && mode != "anyone" {
		return fmt.Errorf("app: unknown mode %q", mode)
	}
	if channelID == "" || strings.ContainsAny(channelID, " \t\r\n") {
		return errors.New("app: no channel given")
	}
	line := "allow " + channelID + " " + mode
	if mode == "off" {
		line = "deny " + channelID
	}
	if err := s.tellAgent(fingerprint, line, mode != "off"); err != nil {
		return err
	}
	s.agentMu.Lock()
	a := s.agentsLocked()
	for i := range a.list {
		if a.list[i].Fingerprint != fingerprint {
			continue
		}
		if a.list[i].Channels == nil {
			a.list[i].Channels = map[string]string{}
		}
		if mode == "off" {
			delete(a.list[i].Channels, channelID)
		} else if _, had := a.list[i].Channels[channelID]; had || len(a.list[i].Channels) < maxAgentChannels {
			a.list[i].Channels[channelID] = mode
		}
	}
	s.saveAgentSetting(agentListKey, a.list)
	s.agentMu.Unlock()
	return nil
}

// RevokeAgent ends an agent. Three things happen, and the first does not
// depend on the agent's cooperation:
//
//   - this account signs a new stamp, which voids the grant for everyone who
//     hears our next profile announce; the agents we keep get a fresh grant;
//   - the agent is told, and a well-behaved one leaves its guilds and will
//     not start again;
//   - it leaves this device's list.
//
// It cannot remove a member from a guild: an agent that ignores the word
// loses its owner's name everywhere and stays a plain bot where it is, until
// someone who may remove members does.
func (s *Service) RevokeAgent(fingerprint string) error {
	s.agentMu.Lock()
	a := s.agentsLocked()
	idx := -1
	for i, o := range a.list {
		if o.Fingerprint == fingerprint {
			idx = i
		}
	}
	if idx < 0 {
		s.agentMu.Unlock()
		return errNotOurAgent
	}
	gone := a.list[idx]
	a.list = append(a.list[:idx:idx], a.list[idx+1:]...)
	// The stamp is later than every grant we have signed, whatever the clock
	// says, so the one being revoked falls before it.
	self := s.id.Fingerprint()
	nb := time.Now().UnixMilli()
	if e, ok := a.epochs[self]; ok && nb <= e.NotBefore {
		nb = e.NotBefore + 1
	}
	for _, g := range a.grants {
		if identity.FingerprintOf(g.Owner) == self && nb <= g.At {
			nb = g.At + 1
		}
	}
	a.epochs[self] = signAgentEpoch(s.id, nb)
	delete(a.grants, fingerprint)
	type fresh struct {
		channel string
		grant   AgentGrant
	}
	var keep []fresh
	for _, o := range a.list {
		g := signAgentGrant(s.id, o.Fingerprint, nb)
		a.grants[o.Fingerprint] = g
		keep = append(keep, fresh{o.Channel, g})
	}
	s.saveAgentSetting(agentEpochsKey, a.epochs)
	s.saveAgentSetting(agentGrantsKey, a.grants)
	s.saveAgentSetting(agentListKey, a.list)
	s.agentMu.Unlock()

	// The stamp goes out first: it is the part that holds on its own.
	s.announceProfileAll()
	_, err := s.SendMessage(gone.Channel, AgentControlPrefix+"revoke", "", "")
	for _, k := range keep {
		_, _ = s.SendMessage(k.channel, AgentControlPrefix+"grant "+EncodeAgentGrant(k.grant), "", "")
	}
	s.emitGuildUpdate()
	if err != nil {
		return fmt.Errorf("app: the agent is revoked for everyone, but could not be told: %w", err)
	}
	return nil
}

// CancelAgentInvite drops a pairing that was not approved: the DM it made is
// left. So an abandoned setup leaves no empty conversation behind, its code
// stops working, and an account that used the code and was turned down is
// not left in a chat with this one. An approved agent's DM is not touched.
func (s *Service) CancelAgentInvite(guildID string) error {
	if _, _, err := s.pairingDM(guildID); err != nil {
		return err
	}
	s.agentMu.Lock()
	for _, o := range s.agentsLocked().list {
		if o.Guild == guildID {
			s.agentMu.Unlock()
			return nil
		}
	}
	s.agentMu.Unlock()
	return s.LeaveGuild(guildID)
}
