package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/libp2p/go-libp2p/core/peer"
)

// An agent is a bot with an owner: an account that declares itself a bot,
// paired to a person in a DM that person founded (the pairing DM), where the
// person's app steers it with control lines (cmd/concord/agent.go).
//
// Whose bot it is shows the one way any bot shows: the guild owner's signed
// bot_mark (chanaccess.go). A mark whose Name is the signer's own fingerprint
// says "my bot", and every client draws "Bot · <owner>". So the name appears
// in guilds the agent's owner owns. Elsewhere the agent is a plain bot, as a
// guild owner may call a bot their own and nobody else's. A DM has no bot
// marks: there the agent is what it declares, like any other bot.
//
// Nothing here lets an agent act for its owner, and nothing of the owner's
// keys reaches it: the pairing code is an ordinary DM invite.

const (
	agentListKey    = "agent.list"    // settings: the agents this device paired
	agentSealedKey  = "agent.sealed"  // settings: pairing DMs closed for good, guild -> agent
	agentPendingKey = "agent.pending" // settings: pairings this device started, guild -> when

	// agentSealPending is the seal a pairing DM carries from the moment it is
	// made until it is approved or cancelled. It is no fingerprint, so a
	// device that holds only the seal admits nobody: the one device that
	// started the pairing admits, and only while the pairing is open
	// (pairingClosedTo).
	agentSealPending = "?"

	// AgentControlPrefix starts a control line: what an owner's app sends its
	// agent over their pairing DM (docs/BOTS.md).
	AgentControlPrefix = "!agent "

	// maxOwnedAgents bounds one owner's list, and maxAgentChannels the
	// channels noted for one agent. Both are far above any real use.
	maxOwnedAgents   = 32
	maxAgentChannels = 256
)

// agentPairingTTL is how long a pairing code works. A dialog that was closed
// cancels its pairing at once; this is for the one that never got to: the app
// was quit, the tab was closed, the device lost power. A var for tests.
var agentPairingTTL = 15 * time.Minute

var errPairingExpired = errors.New("app: this pairing code has expired; close this and start again")

// OwnedAgent is one agent this device paired: where its pairing DM is, and
// this device's copy of where it was told to answer. The copy is for display.
// What the agent does is what its own policy says (cmd/concord/agent.go).
type OwnedAgent struct {
	Fingerprint string `json:"fingerprint"`
	Guild       string `json:"guild"`   // the pairing DM
	Channel     string `json:"channel"` // its one channel: where control lines go
	Since       int64  `json:"since"`   // unix milliseconds
	// Channels: channel id -> "off", "owner", "anyone" or "all", as the owner chose.
	Channels map[string]string `json:"channels,omitempty"`
	// Default is what it does in a channel not named: "anyone" (it answers
	// @mentions like any member) or "off" (a pairing from before agents
	// answered by default, whose owner had chosen channels). It is settled
	// the way the agent settles its own (agentDefault).
	Default string `json:"default,omitempty"`
}

// AgentDefaultOn is what an agent does in a channel its owner has not chosen
// about: answer whoever @mentions it, as a person would.
const AgentDefaultOn = "anyone"

// agentControlScan is how much of the pairing DM is read for allow and deny
// lines: all of it (0), as the agent reads it, so both reach the same answer
// however long the owner has been talking to it there.
const agentControlScan = 0

// IsAgentChannelLine reports whether text is an allow or deny control line:
// the owner choosing about a channel.
func IsAgentChannelLine(text string) bool {
	return strings.HasPrefix(text, AgentControlPrefix+"allow ") || strings.HasPrefix(text, AgentControlPrefix+"deny ")
}

// agentDefault settles Default for a pairing recorded before there was one.
// It reads as the agent does (cmd/concord/agent.go, migratePolicy): an owner
// who never chose about a channel gets an agent that answers by default; one
// who did keeps every choice, and the channels they did not name stay off.
// A channel still on, or any allow or deny line in the pairing DM, counts as
// having chosen. ok is false when the DM could not be read.
func (s *Service) agentDefault(o OwnedAgent) (def string, ok bool) {
	if o.Default != "" {
		return o.Default, true
	}
	if len(o.Channels) > 0 {
		return "off", true
	}
	msgs, err := s.Messages(o.Channel, agentControlScan)
	if err != nil {
		return "", false
	}
	for _, m := range msgs {
		if IsAgentChannelLine(m.Content) && accountFingerprintOf(m.Sender) == s.id.Fingerprint() {
			return "off", true
		}
	}
	return AgentDefaultOn, true
}

// agentChoices reads an agent's channel choices back from its pairing DM:
// for an agent another device of the account paired, of which this device
// holds no record. Lines are applied oldest first, as the agent applies them.
func (s *Service) agentChoices(channel string) map[string]string {
	out := map[string]string{}
	msgs, err := s.Messages(channel, agentControlScan)
	if err != nil {
		return out
	}
	sort.SliceStable(msgs, func(i, j int) bool { return msgs[i].Sent.Before(msgs[j].Sent) })
	for _, m := range msgs {
		if m.Kind != "" || m.Deleted || m.Expired || m.Edited || m.Unverified || !IsAgentChannelLine(m.Content) ||
			accountFingerprintOf(m.Sender) != s.id.Fingerprint() {
			continue
		}
		f := strings.Fields(m.Content)
		switch {
		case len(f) == 5 && f[1] == "allow" && (f[4] == "owner" || f[4] == "anyone" || f[4] == "all"):
			out[f[3]] = f[4]
		case len(f) == 4 && f[1] == "deny":
			out[f[3]] = "off"
		}
	}
	return out
}

// agentState is everything the Service keeps about agents. It has its own
// lock (agentMu), and is loaded from the settings table on first use, so a
// Service built without Start, as tests do, works the same.
type agentState struct {
	loaded bool
	list   []OwnedAgent // what this device paired
	// sealed: pairing DMs this account closed, by guild id, to the one agent
	// each may still admit ("" for none). Kept for good: a seal only ever
	// narrows, to "" when its agent is revoked, and every device of the
	// account holds it. That is also how every device of the account knows
	// its agents: a DM sealed to an agent that is still in it. A pairing not
	// yet approved is sealed agentSealPending.
	sealed map[string]string
	// pending: the pairings this device started that are neither approved nor
	// cancelled, by guild id, to when each was started (unix milliseconds).
	// Kept on this device only.
	pending map[string]int64
}

// sealedTo reports whether any pairing DM is still sealed to agent.
func (a *agentState) sealedTo(agent string) bool {
	if agent == "" || agent == agentSealPending {
		return false
	}
	for _, to := range a.sealed {
		if to == agent {
			return true
		}
	}
	return false
}

// agentsLocked returns the state, loading it once. Call with agentMu held.
func (s *Service) agentsLocked() *agentState {
	a := &s.agents
	if a.loaded {
		return a
	}
	a.loaded = true
	a.sealed = map[string]string{}
	a.pending = map[string]int64{}
	if s.store == nil {
		return a
	}
	read := func(key string, into any) {
		if raw, err := s.store.GetSetting(key); err == nil && raw != "" {
			_ = json.Unmarshal([]byte(raw), into)
		}
	}
	read(agentListKey, &a.list)
	read(agentSealedKey, &a.sealed)
	read(agentPendingKey, &a.pending)
	if a.sealed == nil {
		a.sealed = map[string]string{}
	}
	if a.pending == nil {
		a.pending = map[string]int64{}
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

// ── The owner's side ────────────────────────────────────────────────────

// NewAgentInvite starts a pairing: a fresh DM this account founds, and the
// one-time code that lets an agent into it. The code is an ordinary DM
// invite. It carries nothing of this account's keys.
//
// The code is good for one account, on this device, for agentPairingTTL. The
// DM is sealed from the start (agentSealPending), so no other device of the
// account admits anyone to it, and this one stops when the first account has
// joined or the time is up (pairingClosedTo). That holds when no dialog is
// left to cancel the pairing.
func (s *Service) NewAgentInvite() (code, guildID string, err error) {
	s.ExpireAgentPairings()
	code, guildID, err = s.newDMInvite()
	if err != nil {
		return "", "", err
	}
	s.agentMu.Lock()
	a := s.agentsLocked()
	a.pending[guildID] = time.Now().UnixMilli()
	s.saveAgentSetting(agentPendingKey, a.pending)
	s.agentMu.Unlock()
	s.sealAgentPairing(guildID, agentSealPending)
	return code, guildID, nil
}

// openPairing reports whether guildID is a pairing this device started that
// is still open: errPairingExpired once its time is up, and another error
// for a DM that is no pairing of this device's.
func (s *Service) openPairing(guildID string) error {
	s.agentMu.Lock()
	at, ok := s.agentsLocked().pending[guildID]
	s.agentMu.Unlock()
	if !ok {
		return errors.New("app: not a pairing this device started")
	}
	if agentPairingExpired(at) {
		return errPairingExpired
	}
	return nil
}

func agentPairingExpired(startedMs int64) bool {
	return time.Since(time.UnixMilli(startedMs)) > agentPairingTTL
}

// forgetPairing takes a pairing off the open ones: approved or cancelled.
func (s *Service) forgetPairing(guildID string) {
	s.agentMu.Lock()
	a := s.agentsLocked()
	if _, ok := a.pending[guildID]; ok {
		delete(a.pending, guildID)
		s.saveAgentSetting(agentPendingKey, a.pending)
	}
	s.agentMu.Unlock()
}

// ExpireAgentPairings cancels the pairings this device started whose time is
// up: each is sealed to nobody and dropped, as closing its dialog would have.
// The door is already shut to them (pairingClosedTo); this takes the empty
// chats away.
func (s *Service) ExpireAgentPairings() {
	s.agentMu.Lock()
	var gone []string
	for g, at := range s.agentsLocked().pending {
		if agentPairingExpired(at) {
			gone = append(gone, g)
		}
	}
	s.agentMu.Unlock()
	for _, g := range gone {
		if err := s.CancelAgentInvite(g); err != nil {
			s.sealAgentPairing(g, "") // the DM is gone or not ours; the seal still closes it
			s.forgetPairing(g)
		}
	}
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
	if err := s.openPairing(guildID); err != nil {
		return "", false, false, err
	}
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
// agent: it is marked verified (the owner compared its fingerprint), told it
// is approved, and marked as this account's bot in every guild this account
// owns that it is in. Only an account that says it is a bot can be an agent,
// so a person's account can never be labelled as one.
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
	oldGuild := ""
	if idx < 0 {
		a.list = append(a.list, OwnedAgent{Fingerprint: fingerprint, Guild: guildID, Channel: channel, Since: now,
			Default: AgentDefaultOn})
	} else {
		// Paired again: its orders go to the new DM from now on, and it starts
		// over as a new pairing does (pairWith clears the agent's own).
		oldGuild = a.list[idx].Guild
		a.list[idx].Guild, a.list[idx].Channel = guildID, channel
		a.list[idx].Channels, a.list[idx].Default = nil, AgentDefaultOn
	}
	s.saveAgentSetting(agentListKey, a.list)
	s.agentMu.Unlock()
	s.sealAgentPairing(guildID, fingerprint)
	s.forgetPairing(guildID)
	// The old pairing DM is closed to everyone, after the new one is sealed:
	// left sealed to the agent, it would list the agent as ours again after a
	// revoke (which closes only the DM it pairs in now), and go on admitting it.
	if oldGuild != "" && oldGuild != guildID {
		s.sealAgentPairing(oldGuild, "")
	}
	s.markAgentInOwnGuilds(fingerprint, true)
	if _, err := s.SendMessage(channel, AgentControlPrefix+"approve", "", ""); err != nil {
		return fmt.Errorf("app: the agent is approved, but could not be told: %w", err)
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
	if s.takeSealLocked(s.agentsLocked(), guildID, agent) {
		s.saveAgentSetting(agentSealedKey, s.agents.sealed)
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
	// And in a hello to every device of the account that is connected now.
	// The frame reaches only the ones already in the DM: one that is still
	// taking it, or has not been offered it yet, would otherwise hold it with
	// no seal until it next reconnected, and admit whoever held the code.
	if s.host != nil {
		go s.regreetOwnDevices()
	}
}

// takeSealLocked records a seal and reports whether it changed anything. A
// seal only ever narrows: a DM with none is sealed pending, to an agent or to
// nobody; a pending one is sealed to the agent approved in it or to nobody;
// and one sealed to an agent is closed to nobody when that agent is revoked.
// A late or replayed seal can never reopen a DM or point it at another
// account. Call with agentMu held.
func (s *Service) takeSealLocked(a *agentState, guildID, agent string) bool {
	prev, had := a.sealed[guildID]
	switch {
	case !had:
	case prev == agentSealPending && agent != agentSealPending: // approved or cancelled
	case prev != "" && prev != agentSealPending && agent == "": // revoked
	default:
		return false
	}
	a.sealed[guildID] = agent
	return true
}

// sealChange is what taking one seal did to an agent of ours: closed names
// the agent a DM was sealed to until now, opened the one it is sealed to now.
func sealChange(had bool, prev, agent string) (closed, opened string) {
	if had && prev != "" && prev != agentSealPending && agent == "" {
		closed = prev
	}
	if agent != "" && agent != agentSealPending {
		opened = agent
	}
	return closed, opened
}

// learnAgentSeal takes a seal another device of this account put on a DM the
// account founded. Nobody else's seal is kept: it closes no door of ours.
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
	prev, had := a.sealed[guildID]
	closed, opened := "", ""
	if s.takeSealLocked(a, guildID, agent) {
		s.saveAgentSetting(agentSealedKey, s.agents.sealed)
		closed, opened = sealChange(had, prev, agent)
	}
	s.agentMu.Unlock()
	s.unmarkRevokedAgents(closed)
	s.remarkPairedAgents(opened)
	s.emitGuildUpdate() // a revoke on another device takes the agent off the list
}

// unmarkRevokedAgents takes this account's name off the marks of agents
// whose seal was just closed on another device, once nothing here still
// makes them ours. A mark re-signed here at admission before the seal came
// (autoMarkBot) would otherwise outlive the revoke.
//
// An agent that paired again has its old DM closed and a new one sealed to
// it. Any seal still naming it keeps the name, whether or not this device
// holds that DM yet. If the close reaches this device before the new seal
// does, the name drops, the safe way to be wrong, and comes back when the new
// seal arrives (remarkPairedAgents).
func (s *Service) unmarkRevokedAgents(agents ...string) {
	for _, agent := range agents {
		if agent == "" {
			continue
		}
		s.agentMu.Lock()
		sealed := s.agentsLocked().sealedTo(agent)
		s.agentMu.Unlock()
		if sealed {
			continue
		}
		if _, ours := s.ourAgent(agent); ours {
			continue
		}
		s.markAgentInOwnGuilds(agent, false)
	}
}

// remarkPairedAgents puts this account's name back on the marks of agents a
// pairing DM was just sealed to on another device. Only an approval seals a
// DM to an agent, and only this account's own devices are heard, so the seal
// says what ApproveAgent said there. It matters when this device took the
// name off first: the agent paired again, and the old DM's close got here
// before the new DM's seal. A seal closed since (a revoke that overtook it)
// marks nothing.
func (s *Service) remarkPairedAgents(agents ...string) {
	for _, agent := range agents {
		if agent == "" {
			continue
		}
		s.agentMu.Lock()
		sealed := s.agentsLocked().sealedTo(agent)
		s.agentMu.Unlock()
		if sealed {
			s.markAgentInOwnGuilds(agent, true)
		}
	}
}

// Agents lists this account's agents, oldest first: the ones this device
// paired, and the ones another device of the account paired, known by their
// sealed pairing DM, which this device holds with the agent still in it. An
// agent whose seal was closed (revoked, on any device) is not listed.
func (s *Service) Agents() []OwnedAgent {
	s.agentMu.Lock()
	a := s.agentsLocked()
	out := make([]OwnedAgent, 0, len(a.list))
	listed := map[string]bool{}
	for _, o := range a.list {
		if agent, ok := a.sealed[o.Guild]; ok && agent != o.Fingerprint {
			continue // revoked on another device
		}
		c := o
		c.Channels = make(map[string]string, len(o.Channels))
		for k, v := range o.Channels {
			c.Channels[k] = v
		}
		out = append(out, c)
		listed[o.Fingerprint] = true
	}
	others := map[string]string{} // pairing DM -> agent
	for guild, agent := range a.sealed {
		if agent != "" && agent != agentSealPending && !listed[agent] {
			others[guild] = agent
		}
	}
	s.agentMu.Unlock()
	for guild, agent := range others {
		if listed[agent] {
			continue
		}
		ch, in, err := s.pairingDM(guild)
		if err != nil || len(in) != 1 || in[0] != agent {
			continue
		}
		var since int64
		s.mu.RLock()
		if g, ok := s.guilds[guild]; ok && !g.Created.IsZero() {
			since = g.Created.UnixMilli()
		}
		s.mu.RUnlock()
		// Another device paired it: its choices are read back from the DM.
		// Whether it is an older pairing cannot be told from here, so a
		// channel not named is shown as on. Shown on when it is off, the owner
		// may turn off what already is; the other way, they would never know.
		out = append(out, OwnedAgent{Fingerprint: agent, Guild: guild, Channel: ch, Since: since,
			Channels: s.agentChoices(ch), Default: AgentDefaultOn})
		listed[agent] = true
	}
	s.settleAgentDefaults(out)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Since != out[j].Since {
			return out[i].Since < out[j].Since
		}
		return out[i].Fingerprint < out[j].Fingerprint
	})
	return out
}

// settleAgentDefaults fills in Default for this device's pairings recorded
// before there was one, in out and in the stored list.
func (s *Service) settleAgentDefaults(out []OwnedAgent) {
	settled := map[string]string{}
	for i := range out {
		if out[i].Default != "" {
			continue
		}
		def, ok := s.agentDefault(out[i])
		if !ok {
			def = "off" // shown as it acts: the agent answers nowhere until it has decided
		} else {
			settled[out[i].Fingerprint] = def
		}
		out[i].Default = def
	}
	if len(settled) == 0 {
		return
	}
	s.agentMu.Lock()
	a := s.agentsLocked()
	for i := range a.list {
		if def, ok := settled[a.list[i].Fingerprint]; ok && a.list[i].Default == "" {
			a.list[i].Default = def
		}
	}
	s.saveAgentSetting(agentListKey, a.list)
	s.agentMu.Unlock()
}

// ourAgent returns one of this account's agents.
func (s *Service) ourAgent(fingerprint string) (OwnedAgent, bool) {
	if fingerprint == "" {
		return OwnedAgent{}, false
	}
	for _, o := range s.Agents() {
		if o.Fingerprint == fingerprint {
			return o, true
		}
	}
	return OwnedAgent{}, false
}

// markAgentInOwnGuilds marks agent as this account's bot (mine) in every
// guild this account owns that it is a member of, or, when it is no longer
// ours, takes this account's name off those marks and leaves it a bot. An
// owner who unmarked it (said it is not a bot) is not overridden.
func (s *Service) markAgentInOwnGuilds(agent string, mine bool) {
	self := s.id.Fingerprint()
	for _, g := range s.Guilds() {
		if g.Kind != "" || s.effectiveOwner(g.ID) != self || s.accessLegacy(g.ID) {
			continue
		}
		s.mu.RLock()
		st, ok := s.accessStateLocked(g.ID)
		owner, decided, marked := st.BotOwner(agent), st.BotDecided[agent], st.Bots[agent]
		s.mu.RUnlock()
		if !ok || (mine && (owner == self || (decided && !marked))) || (!mine && owner != self) {
			continue
		}
		if !s.isGuildMember(g.ID, agent) {
			continue
		}
		name := ""
		if mine {
			name = self
		}
		_ = s.markBot(g.ID, agent, true, name)
	}
}

// isGuildMember reports whether fpr is in the guild's MLS group.
func (s *Service) isGuildMember(guildID, fpr string) bool {
	creds, err := s.GuildMembers(guildID)
	if err != nil {
		return false
	}
	for _, c := range creds {
		if accountFingerprintOf(c) == fpr {
			return true
		}
	}
	return false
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
	a := s.agentsLocked()
	agent, sealed := a.sealed[guildID]
	started, mine := a.pending[guildID]
	listed := ""
	for _, o := range a.list {
		if o.Guild == guildID {
			listed = o.Fingerprint
		}
	}
	s.agentMu.Unlock()
	switch {
	case sealed && agent != agentSealPending:
		return agent == "" || fingerprint != agent
	case listed != "":
		return fingerprint != listed
	case !sealed && !mine:
		return false // no pairing: an ordinary DM
	case !mine || agentPairingExpired(started):
		// Not approved yet. Another device started it, or its time is up.
		return true
	}
	// An open pairing this device started: the code is good for one account.
	// Whoever joined first may come again (a heal, a second try); nobody
	// else may, so a second holder of the code neither reads the chat nor
	// spoils the pairing.
	_, others, err := s.pairingDM(guildID)
	if err != nil {
		return true
	}
	for _, o := range others {
		if o == fingerprint {
			return false
		}
	}
	return len(others) > 0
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
	s.takeAgentSeals(seals)
}

// takeAgentSeals is adoptAgentSeals once the sender is known to be ours.
func (s *Service) takeAgentSeals(seals map[string]string) {
	s.agentMu.Lock()
	a := s.agentsLocked()
	changed := false
	var closed, opened []string
	for g, agent := range seals {
		if g == "" || len(g) > 128 || len(agent) > 64 {
			continue
		}
		prev, had := a.sealed[g]
		if s.takeSealLocked(a, g, agent) {
			changed = true
			c, o := sealChange(had, prev, agent)
			closed, opened = append(closed, c), append(opened, o)
		}
	}
	if changed {
		s.saveAgentSetting(agentSealedKey, a.sealed)
	}
	s.agentMu.Unlock()
	// Every seal is in before any mark is touched: an agent that paired again
	// arrives as one DM closed and another sealed to it, in no order.
	s.unmarkRevokedAgents(closed...)
	s.remarkPairedAgents(opened...)
}

// agentChannel is where an agent of ours takes its orders: its pairing DM.
func (s *Service) agentChannel(fingerprint string) (guild string) {
	o, _ := s.ourAgent(fingerprint)
	return o.Guild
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
// give. Once a member it answers @mentions there like anyone else, unless
// its owner turns a channel off (SetAgentChannel). A direct message is not a guild: an agent gets
// into a group DM the way a person does, by being added when it is made.
//
// The invite is a bearer code and stays in the pairing DM's history. That
// history reaches only the DM's members, and the seal keeps those to the
// agent and this account; a revoke deletes the join lines as well. A code
// holds no secret, only the guild and an address to ask at, so a hostile
// agent can pass it on: a guild whose door is open admits whoever has it,
// as it does for anyone a member tells. A guild that admits only whom it
// invited should set its door to "invited" (docs/BOTS.md). The agent itself
// cannot come back with it once revoked: a revoke kicks it (RevokeAgent).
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

// SetAgentChannel tells an agent how it answers in one channel. mode is
// "off", "owner" (it answers this account's @mentions and replies only),
// "anyone" (anyone's, the default) or "all" (every message, unprompted). The line names the guild as
// well as the channel, so an allow cannot carry over to a channel of the
// same id elsewhere.
func (s *Service) SetAgentChannel(fingerprint, channelID, mode string) error {
	if mode != "off" && mode != "owner" && mode != "anyone" && mode != "all" {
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
			a.list[i].Channels[channelID] = "off"
		} else if _, had := a.list[i].Channels[channelID]; had || agentChannelsOn(a.list[i].Channels) < maxAgentChannels {
			a.list[i].Channels[channelID] = mode
		}
	}
	s.saveAgentSetting(agentListKey, a.list)
	s.agentMu.Unlock()
	return nil
}

// agentChannelsOn counts the channels a record names that are not off: what
// maxAgentChannels bounds, as the agent itself counts them (an off is never
// refused for room, and must not use up the room of a choice that answers).
func agentChannelsOn(ch map[string]string) int {
	n := 0
	for _, v := range ch {
		if v != "off" {
			n++
		}
	}
	return n
}

// RevokeAgent ends an agent. Any device of the account can. Four things
// happen, and the first does not depend on the agent's cooperation:
//
//   - in every guild this account owns, the agent's mark loses this
//     account's name (it stays marked a bot), so nobody is told it is ours;
//   - its pairing DM is closed to everyone, on every device of the account
//     (the seal narrows to nobody), which takes it off their Agents lists;
//   - the join lines in the pairing DM are deleted, and the agent is told,
//     and a well-behaved one leaves its guilds and will not start again;
//   - this device hides the pairing DM (kept, so an agent that is off reads
//     the revoke line from history when it is back);
//   - it is kicked from every guild where this account may remove members
//     (kickRevokedAgent), so one that ignores the word reads nothing more
//     there, and the kick's record keeps it from rejoining with an invite
//     it still holds.
//
// Every pairing DM sealed to it is closed, not only the one it pairs in
// now: one left sealed to it would list it as ours again.
//
// Where this account may not remove members, an agent that ignores the
// word stays a plain bot until someone who may does. Nor can a revoke touch
// a mark in a guild this account does not own; there the agent never
// carried this account's name.
func (s *Service) RevokeAgent(fingerprint string) error {
	gone, ok := s.ourAgent(fingerprint)
	if !ok {
		return errNotOurAgent
	}
	s.agentMu.Lock()
	a := s.agentsLocked()
	for i, o := range a.list {
		if o.Fingerprint == fingerprint {
			a.list = append(a.list[:i:i], a.list[i+1:]...)
			break
		}
	}
	s.saveAgentSetting(agentListKey, a.list)
	pairings := []string{gone.Guild}
	for g, agent := range a.sealed {
		if agent == fingerprint && g != gone.Guild {
			pairings = append(pairings, g)
		}
	}
	s.agentMu.Unlock()

	// The seals first: they are what tells the account's other devices the
	// agent is no longer ours, before they see the plain marks.
	for _, g := range pairings {
		s.sealAgentPairing(g, "")
	}
	s.markAgentInOwnGuilds(fingerprint, false)
	s.kickRevokedAgent(fingerprint)
	s.deleteAgentJoinLines(gone.Channel)
	_, err := s.SendMessage(gone.Channel, AgentControlPrefix+"revoke", "", "")
	// Hidden, not dropped: an agent that is off reads the revoke line from
	// this device's history when it comes back, and the mailbox alone is not
	// enough. The DM stays sealed, so its code opens nothing.
	s.hideDM(gone.Guild)
	s.emitGuildUpdate()
	if err != nil {
		return fmt.Errorf("app: the agent is revoked, but could not be told: %w", err)
	}
	return nil
}

// kickRevokedAgent removes a revoked agent from every guild it is in where
// this account may remove members. A group DM is not a guild: there it is
// one voice among people who chose it, and a hostile agent there reads only
// what they say in front of it.
func (s *Service) kickRevokedAgent(agent string) {
	for _, g := range s.Guilds() {
		if g.Kind != "" || !s.canManageMembers(g.ID) || !s.isGuildMember(g.ID, agent) {
			continue
		}
		if err := s.KickMember(g.ID, agent, "agent revoked by its owner"); err != nil {
			log.Printf("app: revoke: could not remove the agent from %s: %v", g.ID, err)
		}
	}
}

// deleteAgentJoinLines deletes this account's "join" lines from a pairing
// DM: each holds a bearer invite to a guild.
func (s *Service) deleteAgentJoinLines(channel string) {
	for _, id := range s.agentJoinLines(channel) {
		_ = s.DeleteMessage(channel, id)
	}
}

// agentJoinLines is this account's live "join" lines in a pairing DM, the
// whole history of it: a join line older than any window would keep its
// invite.
func (s *Service) agentJoinLines(channel string) []string {
	msgs, err := s.Messages(channel, 0)
	if err != nil {
		return nil
	}
	self := s.id.Fingerprint()
	var out []string
	for _, m := range msgs {
		if !m.Deleted && strings.HasPrefix(m.Content, AgentControlPrefix+"join ") &&
			accountFingerprintOf(m.Sender) == self {
			out = append(out, m.ID)
		}
	}
	return out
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
	s.forgetPairing(guildID)
	return s.LeaveForGood(guildID)
}
