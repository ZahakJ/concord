package app

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
)

// ownBotOp is the guild owner's mark saying a bot is theirs: Name is the
// signer's own fingerprint.
func ownBotOp(id *identity.Identity, seq uint64, guild, target, name string) govOp {
	return signOp(id, govOp{Seq: seq, Type: "bot_mark", Target: target, Add: true, Name: name, Color: guildBinding(guild)})
}

// Whose bot it is rides the owner's bot_mark, and only ever names the signer.
func TestBotMarkNamesItsOwner(t *testing.T) {
	owner, bot, other := mustID(t), mustID(t), mustID(t)
	o, b := owner.Fingerprint(), bot.Fingerprint()
	cases := []struct {
		name     string
		ops      []govOp
		bot      bool
		botOwner string
	}{
		{"plain mark", []govOp{botOp(owner, 1, testGuild, b, true)}, true, ""},
		{"the owner's own bot", []govOp{ownBotOp(owner, 1, testGuild, b, o)}, true, o},
		// A Name that is not the signer is a plain mark, as an older build
		// reads it: the Bots set is the same on every build.
		{"somebody else named", []govOp{ownBotOp(owner, 1, testGuild, b, other.Fingerprint())}, true, ""},
		{"a non-owner names itself", []govOp{ownBotOp(other, 1, testGuild, b, other.Fingerprint())}, false, ""},
		{"a later plain mark drops the name", []govOp{ownBotOp(owner, 1, testGuild, b, o), botOp(owner, 2, testGuild, b, true)}, true, ""},
		{"an unmark drops the name", []govOp{ownBotOp(owner, 1, testGuild, b, o), botOp(owner, 2, testGuild, b, false)}, false, ""},
		{"an unmark with a name is an unmark", []govOp{ownBotOp(owner, 1, testGuild, b, o),
			signOp(owner, govOp{Seq: 2, Type: "bot_mark", Target: b, Name: o, Color: guildBinding(testGuild)})}, false, ""},
		{"another guild's mark", []govOp{ownBotOp(owner, 1, "guild-other", b, o)}, false, ""},
	}
	for _, c := range cases {
		st := replayIn(owner, c.ops)
		if st.IsBot(b) != c.bot || st.BotOwner(b) != c.botOwner {
			t.Errorf("%s: bot = %v, owner = %q; want %v, %q", c.name, st.IsBot(b), st.BotOwner(b), c.bot, c.botOwner)
		}
	}
}

// A new owner's reign starts with no names: the old owner said the bot was
// theirs, not the new owner's (cutReign).
func TestBotOwnerEndsWithTheReign(t *testing.T) {
	w := newWorld(t, 3)
	alice, bob := w.ids[0], w.ids[1]
	b := w.fps[2]
	st := replayIn(alice, []govOp{
		ownBotOp(alice, 1, testGuild, b, w.fps[0]),
		signOp(alice, govOp{Seq: 2, Type: "transfer_owner", Target: w.fps[1]}),
	})
	if st.BotOwner(b) != "" {
		t.Fatalf("the former owner's name outlived the handover: %q", st.BotOwner(b))
	}
	st = replayIn(alice, []govOp{
		ownBotOp(alice, 1, testGuild, b, w.fps[0]),
		signOp(alice, govOp{Seq: 2, Type: "transfer_owner", Target: w.fps[1]}),
		ownBotOp(bob, 3, testGuild, b, w.fps[1]),
	})
	if st.BotOwner(b) != w.fps[1] {
		t.Fatalf("the new owner's own mark did not name them: %q", st.BotOwner(b))
	}
}

// The service signs a name only for itself.
func TestMarkBotNamesOnlyItself(t *testing.T) {
	s := recordService(t, mustID(t))
	if err := s.markBot("g", mustID(t).Fingerprint(), true, mustID(t).Fingerprint()); err == nil {
		t.Fatal("markBot signed somebody else's name")
	}
	if err := s.markBot("g", mustID(t).Fingerprint(), false, s.id.Fingerprint()); err == nil {
		t.Fatal("markBot signed a name on an unmark")
	}
}

// The name rides an existing field, so an older build relays the op byte for
// byte and its signature holds (govOp: a new field would be stripped).
func TestBotMarkOwnerSurvivesTheWire(t *testing.T) {
	owner, bot := mustID(t), mustID(t)
	op := ownBotOp(owner, 1, testGuild, bot.Fingerprint(), owner.Fingerprint())
	raw, _ := json.Marshal(op)
	var back govOp
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !back.verifySig() || back.Name != owner.Fingerprint() {
		t.Fatal("a bot_mark with a name did not survive a re-marshal")
	}
}

// A seal only ever narrows: to an agent, then to nobody. A late or replayed
// seal can neither reopen a DM nor point it at another account.
func TestAgentSealOnlyNarrows(t *testing.T) {
	s := recordService(t, mustID(t))
	a, b := mustID(t).Fingerprint(), mustID(t).Fingerprint()
	steps := []struct {
		agent string
		want  string
	}{
		{a, a},   // sealed to the approved agent
		{b, a},   // never redirected
		{"", ""}, // revoked: closed to everyone
		{a, ""},  // never reopened
	}
	for i, st := range steps {
		s.agentMu.Lock()
		s.takeSealLocked(s.agentsLocked(), "pair", st.agent)
		got := s.agents.sealed["pair"]
		s.agentMu.Unlock()
		if got != st.want {
			t.Fatalf("step %d: sealed to %q, want %q", i, got, st.want)
		}
	}
}

// The old agent fields are gone from the profile frame: one way to say what a
// bot is, the owner's mark.
func TestProfileFrameCarriesNoAgentFields(t *testing.T) {
	bot := mustID(t)
	plain, _ := json.Marshal(profileFrame(Profile{Name: "Scout", Bot: true}, bot.Fingerprint()))
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(plain, &fields); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"agent", "agentEpoch", "agentEpochs"} {
		if _, ok := fields[k]; ok {
			t.Errorf("a profile frame carries %s", k)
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
