package app

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
)

// botFrame is a bot's profile announce as it arrives: through JSON, the way
// a frame does, carrying whatever grant the bot presents.
func botFrame(t *testing.T, bot *identity.Identity, g *AgentGrant) guildMeta {
	t.Helper()
	m := profileFrame(Profile{Name: "Scout", UpdatedAt: 1, Bot: true}, bot.Fingerprint())
	m.Agent = g
	return overWire(t, m)
}

func overWire(t *testing.T, m guildMeta) guildMeta {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var got guildMeta
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// ownerFrame is an owner's profile announce carrying a stamp.
func ownerFrame(t *testing.T, owner *identity.Identity, e *AgentEpoch) guildMeta {
	t.Helper()
	m := profileFrame(Profile{Name: "Owner", UpdatedAt: 1}, owner.Fingerprint())
	m.AgentEpoch = e
	return overWire(t, m)
}

// A grant counts when the bot it names presents it, and names its owner.
func TestAgentGrantShowsOwner(t *testing.T) {
	owner, bot := mustID(t), mustID(t)
	viewer := recordService(t, mustID(t))
	g := signAgentGrant(owner, bot.Fingerprint(), 1000)
	viewer.applyProfileMeta("g", bot.Fingerprint(), botFrame(t, bot, &g))
	if got := viewer.AgentOwner(bot.Fingerprint()); got != owner.Fingerprint() {
		t.Fatalf("AgentOwner = %q, want the owner %q", got, owner.Fingerprint())
	}
	// A later announce without the grant (an older build, a linked device)
	// clears nothing.
	viewer.applyProfileMeta("g", bot.Fingerprint(), botFrame(t, bot, nil))
	if viewer.AgentOwner(bot.Fingerprint()) == "" {
		t.Fatal("an announce without a grant cleared the one held")
	}
}

// Nobody gets the label by any road but the owner's signature, presented by
// the bot itself.
func TestAgentGrantRefused(t *testing.T) {
	owner, bot, other := mustID(t), mustID(t), mustID(t)
	good := signAgentGrant(owner, bot.Fingerprint(), 1000)

	forged := good // signed by someone who is not the owner it names
	forged.Sig = other.Sign(agentSigned(agentGrantDomain, forged.Owner, forged.At, forged.Agent))
	moved := good // the owner's real signature, for another account
	moved.Agent = other.Fingerprint()
	redated := good
	redated.At = 9999
	self := signAgentGrant(bot, bot.Fingerprint(), 1000)

	cases := []struct {
		name  string
		actor *identity.Identity
		frame func() guildMeta
	}{
		{"forged signature", bot, func() guildMeta { return botFrame(t, bot, &forged) }},
		{"signature moved to another account", other, func() guildMeta { return botFrame(t, other, &moved) }},
		{"stamp changed after signing", bot, func() guildMeta { return botFrame(t, bot, &redated) }},
		{"its own owner", bot, func() guildMeta { return botFrame(t, bot, &self) }},
		{"presented by someone else", other, func() guildMeta { return botFrame(t, other, &good) }},
		{"presented by an account that is not a bot", bot, func() guildMeta {
			m := botFrame(t, bot, &good)
			m.Bot = false
			return m
		}},
	}
	for _, c := range cases {
		viewer := recordService(t, mustID(t))
		viewer.applyProfileMeta("g", c.actor.Fingerprint(), c.frame())
		for _, who := range []*identity.Identity{bot, other} {
			if got := viewer.AgentOwner(who.Fingerprint()); got != "" {
				t.Errorf("%s: %s shown as an agent of %q", c.name, who.Fingerprint(), got)
			}
		}
	}
}

// A stamp voids the grants signed before it, and only its owner's.
func TestAgentEpochRevokes(t *testing.T) {
	owner, bot, kept, stranger := mustID(t), mustID(t), mustID(t), mustID(t)
	viewer := recordService(t, mustID(t))
	old := signAgentGrant(owner, bot.Fingerprint(), 1000)
	viewer.applyProfileMeta("g", bot.Fingerprint(), botFrame(t, bot, &old))

	// Someone else cannot revoke for the owner: not with their own stamp,
	// and not by passing the owner's along under their own name.
	theirs := signAgentEpoch(stranger, 5000)
	viewer.applyProfileMeta("g", stranger.Fingerprint(), ownerFrame(t, stranger, &theirs))
	if viewer.AgentOwner(bot.Fingerprint()) == "" {
		t.Fatal("a stranger's stamp voided the owner's grant")
	}
	forged := signAgentEpoch(owner, 5000)
	forged.Sig = stranger.Sign(agentSigned(agentEpochDomain, forged.Owner, forged.NotBefore, ""))
	viewer.applyProfileMeta("g", owner.Fingerprint(), ownerFrame(t, owner, &forged))
	if viewer.AgentOwner(bot.Fingerprint()) == "" {
		t.Fatal("a forged stamp voided the grant")
	}

	stamp := signAgentEpoch(owner, 2000)
	viewer.applyProfileMeta("g", owner.Fingerprint(), ownerFrame(t, owner, &stamp))
	if got := viewer.AgentOwner(bot.Fingerprint()); got != "" {
		t.Fatalf("revoked agent still shown as %q's", got)
	}
	// The revoked agent presenting its old grant again changes nothing.
	viewer.applyProfileMeta("g", bot.Fingerprint(), botFrame(t, bot, &old))
	if viewer.AgentOwner(bot.Fingerprint()) != "" {
		t.Fatal("a voided grant counted again when presented again")
	}
	// An agent the owner keeps presents a grant signed at the stamp.
	fresh := signAgentGrant(owner, kept.Fingerprint(), 2000)
	viewer.applyProfileMeta("g", kept.Fingerprint(), botFrame(t, kept, &fresh))
	if viewer.AgentOwner(kept.Fingerprint()) != owner.Fingerprint() {
		t.Fatal("a grant signed at the stamp was refused")
	}
	// An older stamp arriving late does not roll the newer one back, and an
	// announce without one does not clear it.
	early := signAgentEpoch(owner, 500)
	viewer.applyProfileMeta("g", owner.Fingerprint(), ownerFrame(t, owner, &early))
	viewer.applyProfileMeta("g", owner.Fingerprint(), ownerFrame(t, owner, nil))
	if viewer.AgentOwner(bot.Fingerprint()) != "" {
		t.Fatal("an older or absent stamp undid a revocation")
	}
}

// What was learned is still known after a restart.
func TestAgentLinksSurviveRestart(t *testing.T) {
	owner, bot, gone := mustID(t), mustID(t), mustID(t)
	viewer := recordService(t, mustID(t))
	g := signAgentGrant(owner, bot.Fingerprint(), 3000)
	old := signAgentGrant(owner, gone.Fingerprint(), 1000)
	stamp := signAgentEpoch(owner, 2000)
	viewer.applyProfileMeta("g", gone.Fingerprint(), botFrame(t, gone, &old))
	viewer.applyProfileMeta("g", bot.Fingerprint(), botFrame(t, bot, &g))
	viewer.applyProfileMeta("g", owner.Fingerprint(), ownerFrame(t, owner, &stamp))

	again := &Service{store: viewer.store, id: viewer.id, profiles: map[string]Profile{}}
	if again.AgentOwner(bot.Fingerprint()) != owner.Fingerprint() {
		t.Fatal("a grant was forgotten over a restart")
	}
	if again.AgentOwner(gone.Fingerprint()) != "" {
		t.Fatal("a revocation was forgotten over a restart")
	}
}

// The agent's side: it presents the grant its owner sent, and only that.
func TestSetAgentGrant(t *testing.T) {
	owner, botID := mustID(t), mustID(t)
	bot := recordService(t, botID)
	text := EncodeAgentGrant(signAgentGrant(owner, botID.Fingerprint(), 1000))

	if err := bot.SetAgentGrant(text, owner.Fingerprint()); err == nil {
		t.Fatal("an account that is not a bot took an agent grant")
	}
	bot.declaredBot = true
	for name, bad := range map[string]string{
		"for another account": EncodeAgentGrant(signAgentGrant(owner, mustID(t).Fingerprint(), 1000)),
		"not a grant":         "aGVsbG8",
		"empty":               "",
		// REVIEW-1849 F7: valid, for this agent, but not by its owner.
		"by another account": EncodeAgentGrant(signAgentGrant(mustID(t), botID.Fingerprint(), 1000)),
	} {
		if err := bot.SetAgentGrant(bad, owner.Fingerprint()); err == nil {
			t.Errorf("SetAgentGrant accepted a grant that is %s", name)
		}
	}
	if g, _ := bot.ownAgentLink(); g != nil {
		t.Fatal("a refused grant is presented")
	}
	if err := bot.SetAgentGrant(text, ""); err == nil {
		t.Fatal("a grant was taken with no owner to check it against")
	}
	if err := bot.SetAgentGrant(text, owner.Fingerprint()); err != nil {
		t.Fatal(err)
	}
	g, _ := bot.ownAgentLink()
	if g == nil || !g.valid() || identity.FingerprintOf(g.Owner) != owner.Fingerprint() {
		t.Fatalf("the grant is not presented: %+v", g)
	}
	// It is kept across a restart, and gone once cleared.
	again := &Service{store: bot.store, id: botID, profiles: map[string]Profile{}, declaredBot: true}
	if g, _ := again.ownAgentLink(); g == nil {
		t.Fatal("the grant was forgotten over a restart")
	}
	again.ClearAgentGrant()
	if g, _ := again.ownAgentLink(); g != nil {
		t.Fatal("a cleared grant is still presented")
	}
}

// The two new fields are optional on the wire: a frame without them is byte
// for byte what an older build sends, and a frame with them still reads as a
// profile there.
func TestAgentFieldsAreOptionalOnTheWire(t *testing.T) {
	bot := mustID(t)
	plain, _ := json.Marshal(profileFrame(Profile{Name: "Scout", Bot: true}, bot.Fingerprint()))
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(plain, &fields); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"agent", "agentEpoch", "agentEpochs"} {
		if _, ok := fields[k]; ok {
			t.Errorf("a profile frame with no %s still carries the field", k)
		}
	}
}

// An approved agent's pairing DM admits that agent and nobody else: the code
// that made it holds no secret, and goes on naming the DM.
func TestAgentPairingCloses(t *testing.T) {
	owner := recordService(t, mustID(t))
	bot, other := mustID(t), mustID(t)
	if owner.pairingClosedTo("pair", other.Fingerprint()) {
		t.Fatal("a DM that is nobody's pairing was closed")
	}
	owner.agentMu.Lock()
	a := owner.agentsLocked()
	a.list = append(a.list, OwnedAgent{Fingerprint: bot.Fingerprint(), Guild: "pair", Channel: "pairc"})
	owner.agentMu.Unlock()
	for fpr, closed := range map[string]bool{
		other.Fingerprint(): true, "": true,
		bot.Fingerprint(): false, owner.id.Fingerprint(): false, // the agent's and the owner's own devices
	} {
		if got := owner.pairingClosedTo("pair", fpr); got != closed {
			t.Errorf("pairingClosedTo(%q) = %v, want %v", fpr, got, closed)
		}
	}
	if owner.pairingClosedTo("elsewhere", other.Fingerprint()) {
		t.Fatal("a guild that is not the pairing was closed")
	}
}

// An agent is not sent into a direct message, whatever the caller asks.
func TestAgentJoinRefusesDirectMessages(t *testing.T) {
	owner := recordService(t, mustID(t))
	owner.guilds = map[string]*domain.Guild{"dm1": {ID: "dm1", Kind: "dm"}}
	err := owner.AgentJoin(mustID(t).Fingerprint(), "dm1")
	if err == nil || !strings.Contains(err.Error(), "direct message") {
		t.Fatalf("AgentJoin into a DM = %v", err)
	}
}
