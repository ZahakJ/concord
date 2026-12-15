package main

import (
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// answeredIDs is the set of messages the agent replied to.
func (h *agentHarness) answeredIDs() map[string]bool {
	got := map[string]bool{}
	for _, m := range h.replies() {
		got[m.ReplyTo] = true
	}
	return got
}

func (h *agentHarness) defaultMode() string {
	h.a.mu.Lock()
	defer h.a.mu.Unlock()
	return h.a.cfg.Default
}

// A new pairing answers like any member in every channel it is in; its
// owner's word only narrows that.
func TestAgentDefaultOn(t *testing.T) {
	h := startAgent(t, agentConfig{Granted: true, Default: agentDefaultOn})
	on := []string{
		h.say("c1", "ALICE", "@Scout in general"),
		h.say("c3", "OWNER", "@Scout in quiet"),
	}
	quiet := h.say("c2", "ALICE", "no mention here")
	h.settle()
	got := h.answeredIDs()
	for _, id := range on {
		if !got[id] {
			t.Errorf("a default-on agent did not answer %s", id)
		}
	}
	if got[quiet] {
		t.Error("it answered a message that did not address it")
	}

	h.say("pairc", "OWNER", "!agent deny g1 c1")
	h.say("pairc", "OWNER", "!agent allow g1 c3 owner")
	h.settleControl()
	off := h.say("c1", "OWNER", "@Scout after off")
	notOwner := h.say("c3", "ALICE", "@Scout owner-only now")
	still := h.say("c2", "ALICE", "@Scout untouched channel")
	h.settle()
	got = h.answeredIDs()
	if got[off] || got[notOwner] {
		t.Errorf("a channel the owner narrowed was not narrowed: off=%v owner-only=%v", got[off], got[notOwner])
	}
	if !got[still] {
		t.Error("turning one channel off turned off another")
	}
	if c := h.config(); c.Channels["g1/c1"] != "off" || c.Default != agentDefaultOn {
		t.Fatalf("the off was not recorded: %+v", c)
	}
}

// An "off" is never refused for room: the cap bounds what is allowed, not
// what is turned off.
func TestAgentOffIsNeverRefusedForRoom(t *testing.T) {
	full := map[string]string{}
	for i := 0; i < agentChannelMax; i++ {
		full["g9/x"+strings.Repeat("y", i%5)+string(rune('a'+i%26))+string(rune('a'+i/26))] = "anyone"
	}
	h := startAgent(t, agentConfig{Granted: true, Default: agentDefaultOn, Channels: full})
	h.say("pairc", "OWNER", "!agent deny g1 c1")
	h.settleControl()
	if h.channels()["g1/c1"] != "off" {
		t.Fatal("an off was refused because the policy was full")
	}
}

// A pairing from before the default whose owner never chose about any
// channel becomes default-on.
func TestAgentMigrationUntouched(t *testing.T) {
	h := startAgent(t, agentConfig{Granted: true},
		domain.Message{ID: "p1", ChannelID: "pairc", Sender: []byte("OWNER"), Content: "!agent approve", Sent: time.Now().Add(-time.Hour)},
		domain.Message{ID: "p2", ChannelID: "pairc", Sender: []byte("MALLORY"), Content: "!agent deny g1 c1", Sent: time.Now().Add(-time.Hour)})
	h.until("the migration", func() bool { return h.defaultMode() != "" })
	if d := h.defaultMode(); d != agentDefaultOn {
		t.Fatalf("an untouched pairing settled on %q, want %q", d, agentDefaultOn)
	}
	id := h.say("c1", "ALICE", "@Scout hello")
	h.settle()
	if !h.answeredIDs()[id] {
		t.Fatal("a migrated untouched pairing does not answer")
	}
	if h.config().Default != agentDefaultOn {
		t.Fatal("the settled default was not saved")
	}
}

// A pairing whose owner had chosen channels keeps every choice, and the
// channels they did not name stay off.
func TestAgentMigrationKeepsChoices(t *testing.T) {
	h := startAgent(t, agentConfig{Granted: true, Channels: map[string]string{"g1/c1": "owner"}})
	h.until("the migration", func() bool { return h.defaultMode() != "" })
	if d := h.defaultMode(); d != "off" {
		t.Fatalf("a pairing with choices settled on %q, want off", d)
	}
	yes := h.say("c1", "OWNER", "@Scout kept")
	no := []string{h.say("c1", "ALICE", "@Scout not the owner"), h.say("c2", "ALICE", "@Scout never named")}
	h.settle()
	got := h.answeredIDs()
	if !got[yes] {
		t.Error("an owner's choice was lost")
	}
	for _, id := range no {
		if got[id] {
			t.Errorf("answered %s, which the old policy kept off", id)
		}
	}
}

// The old record deleted a channel turned off, so an allow or deny line
// anywhere in the pairing DM, however old, means the owner had chosen: the
// safer reading, off.
func TestAgentMigrationReadsOldLines(t *testing.T) {
	old := time.Now().Add(-48 * time.Hour)
	before := []domain.Message{{ID: "d1", ChannelID: "pairc", Sender: []byte("OWNER"), Content: "!agent deny g1 c1", Sent: old}}
	for i := 0; i < agentControlMax+20; i++ { // buried under more than one read of control lines
		before = append(before, domain.Message{ID: "chat" + string(rune('A'+i%26)) + string(rune('A'+i/26)), ChannelID: "pairc",
			Sender: []byte("OWNER"), Content: "hello", Sent: old.Add(time.Duration(i+1) * time.Second)})
	}
	h := startAgent(t, agentConfig{Granted: true}, before...)
	h.until("the migration", func() bool { return h.defaultMode() != "" })
	if d := h.defaultMode(); d != "off" {
		t.Fatalf("a pairing whose owner had turned a channel off settled on %q", d)
	}
	id := h.say("c1", "ALICE", "@Scout hello")
	h.settle()
	if h.answeredIDs()[id] {
		t.Fatal("it answered in a channel its owner had turned off")
	}
}

// A pairing not yet settled answers nowhere but its pairing chat.
func TestAgentUnsettledAnswersNowhere(t *testing.T) {
	a := &agent{cfg: agentConfig{Owner: "OWNER", Channel: "pairc", Granted: true}}
	if mode, ok := a.cfg.Channels["g1/c1"]; ok || mode != "" {
		t.Fatal("setup")
	}
	// wants needs a service only once the mode allows; an unsettled one never gets there.
	if a.wants(agentEvent{Type: "message", GuildID: "g1", ChannelID: "c1", MessageID: "x", Sender: "ALICE", Content: "@Scout"}) {
		t.Fatal("an unsettled pairing answered")
	}
}

// A reply to one of its messages addresses it as an @mention does, unless
// the reply is a bot's: two agents must not answer each other for ever.
func TestAgentAnswersRepliesToItself(t *testing.T) {
	h := startAgent(t, agentConfig{Granted: true, Default: agentDefaultOn})
	mine := h.say("c2", "SELF", "something the agent said")
	other := h.say("c2", "ALICE", "something alice said")
	yes := h.hear(domain.Message{ChannelID: "c2", Sender: []byte("ALICE"), Content: "a reply", ReplyTo: mine})
	no := []string{
		h.hear(domain.Message{ChannelID: "c2", Sender: []byte("BOB"), Content: "a reply to alice", ReplyTo: other}),
		h.hear(domain.Message{ChannelID: "c2", Sender: []byte("BOTX"), Content: "a bot's reply", ReplyTo: mine}),
		h.hear(domain.Message{ChannelID: "c1", Sender: []byte("ALICE"), Content: "elsewhere", ReplyTo: mine}),
	}
	h.settle()
	got := h.answeredIDs()
	if !got[yes] {
		t.Error("a reply to the agent was not answered")
	}
	for _, id := range no {
		if got[id] {
			t.Errorf("answered %s", id)
		}
	}
}

// "all" answers every message, but only where its owner turned it on, and
// never a bot that did not @mention it.
func TestAgentAllIsOptIn(t *testing.T) {
	h := startAgent(t, agentConfig{Granted: true, Default: agentDefaultOn})
	before := h.say("c2", "ALICE", "plain words")
	h.settle()
	h.say("pairc", "OWNER", "!agent allow g1 c2 all")
	h.settleControl()
	after := h.say("c2", "ALICE", "plain words again")
	bot := h.say("c2", "BOTX", "a bot's plain words")
	elsewhere := h.say("c1", "ALICE", "plain words in general")
	h.settle()
	got := h.answeredIDs()
	if got[before] || got[elsewhere] {
		t.Error("it answered a plain message without \"all\"")
	}
	if !got[after] {
		t.Error("\"all\" did not answer a plain message")
	}
	if got[bot] {
		t.Error("\"all\" answered a bot")
	}
}

// A member other than the owner is answered at most agentSenderCap times in
// agentSenderWindow; the owner is not counted.
func TestAgentSenderCap(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	a := newAgent(nil, "", agentConfig{Owner: "OWNER"}, nil)
	a.now = func() time.Time { return now }
	for i := 0; i < agentSenderCap; i++ {
		if !a.withinCap("ALICE") {
			t.Fatalf("request %d refused", i+1)
		}
	}
	if a.withinCap("ALICE") {
		t.Fatal("a request over the cap was taken")
	}
	if !a.withinCap("BOB") {
		t.Fatal("one member's cap held another back")
	}
	now = now.Add(agentSenderWindow)
	if !a.withinCap("ALICE") {
		t.Fatal("the cap did not let go after its window")
	}

	h := startAgent(t, agentConfig{Granted: true, Default: agentDefaultOn})
	h.a.mu.Lock()
	h.a.recent["ALICE"] = make([]time.Time, agentSenderCap)
	for i := range h.a.recent["ALICE"] {
		h.a.recent["ALICE"][i] = time.Now()
	}
	h.a.recent["OWNER"] = h.a.recent["ALICE"]
	h.a.mu.Unlock()
	capped := h.say("c1", "ALICE", "@Scout one more")
	owner := h.say("c1", "OWNER", "@Scout the owner is never capped")
	h.settle()
	got := h.answeredIDs()
	if got[capped] {
		t.Error("a capped member was answered")
	}
	if !got[owner] {
		t.Error("the owner was capped")
	}
}

// The runtime is told, every time, whether the sender is its owner.
func TestAgentPromptSaysWhoIsOwner(t *testing.T) {
	for sender, want := range map[string]string{"OWNER": "yes", "ALICE": "no", "": "no"} {
		p := agentPrompt("Scout", "OWNER", agentEvent{ChannelID: "c1", Sender: sender, Content: "hi"})
		if !strings.Contains(p, "\nSender is your owner: "+want+"\n") || !strings.Contains(p, "\nChannel id: c1\n") ||
			!strings.Contains(p, "\nSender fingerprint: "+sender+"\n") {
			t.Errorf("prompt for %q:\n%s", sender, p)
		}
	}
	if !strings.Contains(agentSystemPrompt, "not your owner") {
		t.Error("the system text does not say how to treat a non-owner")
	}
}
