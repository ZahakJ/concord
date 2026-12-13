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
	"github.com/libp2p/go-libp2p/core/peer"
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
	agentSealedKey = "agent.sealed" // settings: pairing DMs closed for good, guild -> agent

	// AgentControlPrefix starts a control line: what an owner's app sends its
	// agent over their pairing DM (docs/BOTS.md).
	AgentControlPrefix = "!agent "

	// maxOwnedAgents bounds one owner's list, and maxAgentChannels the
	// channels noted for one agent. Both are far above any real use.
	maxOwnedAgents   = 32
	maxAgentChannels = 256
	// maxRelayedEpochs bounds the other owners' stamps one announce passes
	// on, and one announce is heard for.
	maxRelayedEpochs = 8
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
	// sealed: pairing DMs this account closed, by guild id, to the one agent
	// each may still admit ("" for none). Kept for good: neither a revoke nor
	// a restart reopens one, and every device of the account holds it.
	sealed map[string]string
}

// agentsLocked returns the state, loading it once. Call with agentMu held.
func (s *Service) agentsLocked() *agentState {
	a := &s.agents
	if a.loaded {
		return a
	}
	a.loaded = true
	a.grants, a.epochs, a.sealed = map[string]AgentGrant{}, map[string]AgentEpoch{}, map[string]string{}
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
	read(agentSealedKey, &a.sealed)
	if a.sealed == nil {
		a.sealed = map[string]string{}
	}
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
func (s *Service) learnAgentLink(actor string, declaresBot bool, g *AgentGrant, e *AgentEpoch, relayed []AgentEpoch) bool {
	if actor == "" || (g == nil && e == nil && len(relayed) == 0) {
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
	// A stamp, from whoever carries it: it is signed, so a copy passed on by
	// another member is as good as the owner's own announce. That includes
	// our own account's: a linked device learns what another one of ours
	// signed.
	stamps := relayed
	if len(stamps) > maxRelayedEpochs {
		stamps = stamps[:maxRelayedEpochs]
	}
	if e != nil {
		stamps = append([]AgentEpoch{*e}, stamps...)
	}
	// A passed-on stamp is kept only for an owner whose grant we hold, where
	// it changes what we show. So the table still grows by at most one entry
	// per account that announces to us, however many keys a member mints.
	owners := map[string]bool{actor: true}
	for _, g := range a.grants {
		owners[identity.FingerprintOf(g.Owner)] = true
	}
	learned := false
	for i := range stamps {
		e := &stamps[i]
		if len(e.Owner) != ed25519.PublicKeySize {
			continue
		}
		owner := identity.FingerprintOf(e.Owner)
		if !owners[owner] {
			continue
		}
		if prev, ok := a.epochs[owner]; (!ok || e.NotBefore > prev.NotBefore) && e.valid() {
			a.epochs[owner] = *e
			learned = true
		}
	}
	if learned {
		s.saveAgentSetting(agentEpochsKey, a.epochs)
		changed = true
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

// relayedAgentEpochs is the other owners' stamps our announce passes on:
// the newest few we hold, so a revocation reaches rooms its owner is not in.
func (s *Service) relayedAgentEpochs() []AgentEpoch {
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	a := s.agentsLocked()
	self := s.id.Fingerprint()
	out := make([]AgentEpoch, 0, len(a.epochs))
	for fpr, e := range a.epochs {
		if fpr != self {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].NotBefore != out[j].NotBefore {
			return out[i].NotBefore > out[j].NotBefore
		}
		return string(out[i].Owner) < string(out[j].Owner)
	})
	if len(out) > maxRelayedEpochs {
		out = out[:maxRelayedEpochs]
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ── The agent's side ────────────────────────────────────────────────────

// SetAgentGrant takes the grant our owner sent and presents it from now on.
// Only an account that declares itself a bot carries one, and only a grant
// its owner (the fingerprint the agent paired with) signed: any account can
// sign one naming this agent, and presenting that would hang a stranger's
// name on it.
func (s *Service) SetAgentGrant(text, owner string) error {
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
	if owner == "" || identity.FingerprintOf(g.Owner) != owner {
		return errors.New("app: this grant is not signed by this agent's owner")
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
//
// The pairing DM is sealed on the way: from now on it admits that agent and
// this account's own devices, and nobody else, for good (sealAgentPairing).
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
	idx := -1
	for i, o := range a.list {
		if o.Fingerprint == fingerprint {
			idx = i
		}
	}
	if idx < 0 && len(a.list) >= maxOwnedAgents {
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
	if idx < 0 {
		a.list = append(a.list, OwnedAgent{Fingerprint: fingerprint, Guild: guildID, Channel: channel, Since: now})
	} else {
		// Paired again: its orders go to the new DM from now on. The old one
		// was sealed when it was approved.
		a.list[idx].Guild, a.list[idx].Channel = guildID, channel
	}
	s.saveAgentSetting(agentListKey, a.list)
	s.agentMu.Unlock()
	s.sealAgentPairing(guildID, fingerprint)
	if _, err := s.SendMessage(channel, AgentControlPrefix+"grant "+EncodeAgentGrant(g), "", ""); err != nil {
		return fmt.Errorf("app: the agent is approved, but the grant did not reach it: %w", err)
	}
	s.emitGuildUpdate()
	return nil
}

// sealAgentPairing closes a pairing DM for good: it admits agent (none when
// "") and this account, and nobody else, whatever code they hold. The seal
// is kept here and told to the DM, where every device of this account hears
// it (learnAgentSeal): any of them can admit to a DM the account founded.
func (s *Service) sealAgentPairing(guildID, agent string) {
	s.agentMu.Lock()
	a := s.agentsLocked()
	if _, had := a.sealed[guildID]; !had {
		a.sealed[guildID] = agent
		s.saveAgentSetting(agentSealedKey, a.sealed)
	}
	s.agentMu.Unlock()
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var groupID []byte
	if ok {
		groupID = g.GroupID
	}
	s.mu.RUnlock()
	if ok {
		s.publishMeta(groupID, guildMeta{Type: "agent_seal", Fingerprint: agent})
	}
}

// learnAgentSeal takes a seal another device of this account put on a DM the
// account founded. Nobody else's seal is kept: it closes no door of ours.
// A seal is never replaced, so a late one cannot reopen or redirect it.
func (s *Service) learnAgentSeal(guildID, actor, agent string) {
	if actor == "" || actor != s.id.Fingerprint() {
		return
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	founded := ok && g.Kind == "dm" && identity.FingerprintOf(g.OwnerID) == actor
	s.mu.RUnlock()
	if !founded || len(agent) > 64 {
		return
	}
	s.agentMu.Lock()
	a := s.agentsLocked()
	if _, had := a.sealed[guildID]; !had {
		a.sealed[guildID] = agent
		s.saveAgentSetting(agentSealedKey, a.sealed)
	}
	s.agentMu.Unlock()
}

// Agents lists this account's agents, oldest first: the ones this device
// paired, and the ones another device of the account paired whose grant is
// in force and whose pairing DM this device holds.
func (s *Service) Agents() []OwnedAgent {
	s.agentMu.Lock()
	a := s.agentsLocked()
	out := make([]OwnedAgent, 0, len(a.list))
	listed := map[string]bool{}
	for _, o := range a.list {
		c := o
		c.Channels = make(map[string]string, len(o.Channels))
		for k, v := range o.Channels {
			c.Channels[k] = v
		}
		out = append(out, c)
		listed[o.Fingerprint] = true
	}
	var others []AgentGrant
	for _, g := range s.ourGrantsLocked(a) {
		if !listed[g.Agent] {
			others = append(others, g)
		}
	}
	s.agentMu.Unlock()
	for _, g := range others {
		if guild, channel := s.findPairingDM(g.Agent); guild != "" {
			out = append(out, OwnedAgent{Fingerprint: g.Agent, Guild: guild, Channel: channel, Since: g.At,
				Channels: map[string]string{}})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Since < out[j].Since })
	return out
}

// ourGrantsLocked is every grant this account signed that is still in force,
// whichever of its devices signed it. Call with agentMu held.
func (s *Service) ourGrantsLocked(a *agentState) []AgentGrant {
	self := s.id.Fingerprint()
	e, stamped := a.epochs[self]
	var out []AgentGrant
	for _, g := range a.grants {
		if identity.FingerprintOf(g.Owner) == self && (!stamped || g.At >= e.NotBefore) {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Agent < out[j].Agent })
	return out
}

// findPairingDM finds the pairing DM with an agent among the DMs this
// account founded: the one that holds exactly this account and the agent.
// It is how a device that did not pair an agent reaches it.
func (s *Service) findPairingDM(agent string) (guild, channel string) {
	self := s.PublicKey()
	var ids []string
	s.mu.RLock()
	for id, g := range s.guilds {
		if g.Kind == "dm" && string(g.OwnerID) == string(self) {
			ids = append(ids, id)
		}
	}
	s.mu.RUnlock()
	sort.Strings(ids)
	for _, id := range ids {
		if ch, others, err := s.pairingDM(id); err == nil && len(others) == 1 && others[0] == agent {
			return id, ch
		}
	}
	return "", ""
}

var errNotOurAgent = errors.New("app: not an agent of this account's")

// pairingClosedTo reports whether a join request for guildID must be refused
// because it is a pairing DM that was sealed (an agent was approved in it, or
// the pairing was cancelled) and the account asking is neither the agent it
// was sealed to nor this one. A pairing code is an ordinary invite: it names
// the DM and holds no secret, so it goes on working for whoever finds it in a
// terminal's history. The seal outlives a revoke, so a revoked agent's code
// does not open its old DM again.
//
// Every device of the account holds the seals: a live agent_seal frame
// tells the ones listening, and the own-device hello (agentSealsFor) tells
// the ones that were off or take the DM later. There is no guess from who
// is in a DM: a group DM with one's own agent in it is not a pairing.
func (s *Service) pairingClosedTo(guildID, fingerprint string) bool {
	self := s.id.Fingerprint()
	if fingerprint != "" && fingerprint == self {
		return false
	}
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	a := s.agentsLocked()
	if agent, ok := a.sealed[guildID]; ok {
		return agent == "" || fingerprint != agent
	}
	for _, o := range a.list {
		if o.Guild == guildID {
			return fingerprint != o.Fingerprint
		}
	}
	return false
}

// maxAgentSeals bounds the seals taken from one hello.
const maxAgentSeals = 4096

// agentSealsFor is the account's seals, for a proven device of our own
// account only (the hello), so a device that was off when a pairing was
// approved or cancelled, or that takes the DM later, holds the seal too.
func (s *Service) agentSealsFor(p peer.ID) map[string]string {
	if !s.ownDevice(p) {
		return nil
	}
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	a := s.agentsLocked()
	if len(a.sealed) == 0 {
		return nil
	}
	out := make(map[string]string, len(a.sealed))
	for g, agent := range a.sealed {
		out[g] = agent
	}
	return out
}

// adoptAgentSeals takes the seals a proven device of our own account holds.
// Taken whether or not this device holds the DM yet: it may take it later
// from that same hello's offers. A seal here is never replaced.
func (s *Service) adoptAgentSeals(from peer.ID, seals map[string]string) {
	if len(seals) == 0 || len(seals) > maxAgentSeals || !s.ownDevice(from) {
		return
	}
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	a := s.agentsLocked()
	changed := false
	for g, agent := range seals {
		if g == "" || len(g) > 128 || len(agent) > 64 {
			continue
		}
		if _, had := a.sealed[g]; !had {
			a.sealed[g] = agent
			changed = true
		}
	}
	if changed {
		s.saveAgentSetting(agentSealedKey, a.sealed)
	}
}

// agentChannel is where an agent of ours takes its orders: its pairing DM.
func (s *Service) agentChannel(fingerprint string) (guild string) {
	s.agentMu.Lock()
	a := s.agentsLocked()
	for _, o := range a.list {
		if o.Fingerprint == fingerprint {
			guild = o.Guild
		}
	}
	ours := false
	for _, g := range s.ourGrantsLocked(a) {
		ours = ours || g.Agent == fingerprint
	}
	s.agentMu.Unlock()
	if guild == "" && ours {
		guild, _ = s.findPairingDM(fingerprint)
	}
	return guild
}

// tellAgent sends one of our agents a control line over its pairing DM. A
// line that gives the agent something (private) is refused once that DM
// holds anyone else: it can carry an invite, and the agent would not obey it
// there anyway. One that takes something away is always sent.
func (s *Service) tellAgent(fingerprint, line string, private bool) error {
	guild := s.agentChannel(fingerprint)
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
//
// The invite is a bearer code and stays in the pairing DM's history. That
// history reaches only the DM's members, and the seal keeps those to the
// agent and this account; a revoke deletes the join lines as well.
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
// (it answers this account only) or "anyone". The line names the guild as
// well as the channel, so an allow cannot carry over to a channel of the
// same id elsewhere.
func (s *Service) SetAgentChannel(fingerprint, channelID, mode string) error {
	if mode != "off" && mode != "owner" && mode != "anyone" {
		return fmt.Errorf("app: unknown mode %q", mode)
	}
	if channelID == "" || strings.ContainsAny(channelID, " \t\r\n") {
		return errors.New("app: no channel given")
	}
	s.mu.RLock()
	guildID := s.channelToGuild[channelID]
	s.mu.RUnlock()
	if guildID == "" || strings.ContainsAny(guildID, " \t\r\n") {
		return errors.New("app: unknown channel")
	}
	line := "allow " + guildID + " " + channelID + " " + mode
	if mode == "off" {
		line = "deny " + guildID + " " + channelID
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

// RevokeAgent ends an agent. Any device of the account can: what it takes is
// a grant the account signed, and the account key every device holds. Four
// things happen, and the first does not depend on the agent's cooperation:
//
//   - this account signs a new stamp, which voids the grant for everyone who
//     hears it; every agent the account keeps (whichever device paired it)
//     gets a fresh grant;
//   - the join lines in the pairing DM are deleted, and the agent is told,
//     and a well-behaved one leaves its guilds and will not start again;
//   - this device hides the pairing DM (kept, so an agent that is off reads
//     the revoke line from history when it is back); it stays sealed on
//     every device of the account, so its code opens nothing;
//   - it leaves this device's list.
//
// It cannot remove a member from a guild: an agent that ignores the word
// loses its owner's name everywhere and stays a plain bot where it is, until
// someone who may remove members does.
func (s *Service) RevokeAgent(fingerprint string) error {
	s.agentMu.Lock()
	a := s.agentsLocked()
	self := s.id.Fingerprint()
	idx := -1
	for i, o := range a.list {
		if o.Fingerprint == fingerprint {
			idx = i
		}
	}
	keepGrants := s.ourGrantsLocked(a)
	ours := idx >= 0
	for _, g := range keepGrants {
		ours = ours || g.Agent == fingerprint
	}
	if !ours {
		s.agentMu.Unlock()
		return errNotOurAgent
	}
	var gone OwnedAgent
	if idx >= 0 {
		gone = a.list[idx]
		a.list = append(a.list[:idx:idx], a.list[idx+1:]...)
	}
	// The stamp is later than every grant we have signed, whatever the clock
	// says, so the one being revoked falls before it.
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
		agent, channel string
		grant          AgentGrant
	}
	channels := map[string]string{}
	for _, o := range a.list {
		channels[o.Fingerprint] = o.Channel
	}
	// Every agent the account keeps, not only this device's: the stamp
	// voids them all.
	var keep []fresh
	for _, old := range keepGrants {
		if old.Agent == fingerprint {
			continue
		}
		g := signAgentGrant(s.id, old.Agent, nb)
		a.grants[old.Agent] = g
		keep = append(keep, fresh{old.Agent, channels[old.Agent], g})
	}
	s.saveAgentSetting(agentEpochsKey, a.epochs)
	s.saveAgentSetting(agentGrantsKey, a.grants)
	s.saveAgentSetting(agentListKey, a.list)
	s.agentMu.Unlock()

	// The stamp goes out first: it is the part that holds on its own.
	s.announceProfileAll()
	if gone.Guild == "" {
		gone.Guild, gone.Channel = s.findPairingDM(fingerprint)
	}
	var err error
	if gone.Guild == "" {
		err = errors.New("app: this device does not hold its pairing chat")
	} else {
		s.sealAgentPairing(gone.Guild, fingerprint)
		s.deleteAgentJoinLines(gone.Channel)
		_, err = s.SendMessage(gone.Channel, AgentControlPrefix+"revoke", "", "")
		// Hidden, not dropped: an agent that is off reads the revoke line
		// from this device's history when it comes back, and the mailbox
		// alone is not enough. The DM stays sealed, so its code opens nothing.
		s.hideDM(gone.Guild)
	}
	for _, k := range keep {
		ch := k.channel
		if ch == "" {
			_, ch = s.findPairingDM(k.agent)
		}
		if ch != "" {
			_, _ = s.SendMessage(ch, AgentControlPrefix+"grant "+EncodeAgentGrant(k.grant), "", "")
		}
	}
	s.emitGuildUpdate()
	if err != nil {
		return fmt.Errorf("app: the agent is revoked for everyone, but could not be told: %w", err)
	}
	return nil
}

// deleteAgentJoinLines deletes this account's "join" lines from a pairing
// DM: each holds a bearer invite to a guild.
func (s *Service) deleteAgentJoinLines(channel string) {
	msgs, err := s.Messages(channel, 500)
	if err != nil {
		return
	}
	self := s.id.Fingerprint()
	for _, m := range msgs {
		if !m.Deleted && strings.HasPrefix(m.Content, AgentControlPrefix+"join ") &&
			accountFingerprintOf(m.Sender) == self {
			_ = s.DeleteMessage(channel, m.ID)
		}
	}
}

// CancelAgentInvite drops a pairing that was not approved: the DM it made is
// sealed and dropped. So an abandoned setup leaves no empty conversation
// behind, its code stops working on every device of this account, and an
// account that used the code and was turned down is not left in a chat with
// this one. An approved agent's DM is not touched.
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
	s.sealAgentPairing(guildID, "")
	return s.LeaveForGood(guildID)
}
