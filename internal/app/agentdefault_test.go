package app

import (
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// A pairing recorded before there was a default is settled the way the agent
// settles its own: untouched becomes default-on; any choice, still on or
// left as a line in the pairing DM however old, keeps the rest off.
func TestAgentDefaultMigration(t *testing.T) {
	me, other := mustID(t), mustID(t)
	s := recordService(t, me)
	base := time.Now().Add(-48 * time.Hour)
	save := func(id, channel string, sender []byte, content string, at time.Time) {
		if _, err := s.store.SaveMessage(domain.Message{ID: id, ChannelID: channel, Sender: sender, Content: content, Sent: at}); err != nil {
			t.Fatal(err)
		}
	}
	// untouched: only an approve, and a stranger's deny that is not the owner's word
	save("u1", "untouched", []byte(me.PublicKey()), AgentControlPrefix+"approve", base)
	save("u2", "untouched", []byte(other.PublicKey()), AgentControlPrefix+"deny g1 c1", base)
	// denied long ago, under a long conversation
	save("d1", "denied", []byte(me.PublicKey()), AgentControlPrefix+"deny g1 c1", base)
	for i := 0; i < 300; i++ {
		save("dc"+time.Duration(i).String(), "denied", []byte(me.PublicKey()), "hello", base.Add(time.Duration(i+1)*time.Second))
	}
	for _, c := range []struct {
		o    OwnedAgent
		want string
	}{
		{OwnedAgent{Channel: "untouched"}, AgentDefaultOn},
		{OwnedAgent{Channel: "denied"}, "off"},
		{OwnedAgent{Channel: "untouched", Channels: map[string]string{"c1": "owner"}}, "off"},
		{OwnedAgent{Channel: "denied", Default: AgentDefaultOn}, AgentDefaultOn}, // settled once, kept
	} {
		if got, ok := s.agentDefault(c.o); !ok || got != c.want {
			t.Errorf("agentDefault(%+v) = %q, %v; want %q", c.o, got, ok, c.want)
		}
	}

	// Settled defaults are written back to this device's list.
	s.agentMu.Lock()
	a := s.agentsLocked()
	a.list = []OwnedAgent{{Fingerprint: "A", Channel: "untouched"}, {Fingerprint: "B", Channel: "denied"}}
	s.agentMu.Unlock()
	out := []OwnedAgent{a.list[0], a.list[1]}
	s.settleAgentDefaults(out)
	if out[0].Default != AgentDefaultOn || out[1].Default != "off" {
		t.Fatalf("settled = %q, %q", out[0].Default, out[1].Default)
	}
	s.agentMu.Lock()
	got := []string{a.list[0].Default, a.list[1].Default}
	s.agentMu.Unlock()
	if got[0] != AgentDefaultOn || got[1] != "off" {
		t.Fatalf("stored = %v", got)
	}
}

// An agent another device paired has its choices read back from the DM,
// oldest first, only from this account's own lines.
func TestAgentChoicesFromLines(t *testing.T) {
	me, other := mustID(t), mustID(t)
	s := recordService(t, me)
	base := time.Now().Add(-time.Hour)
	for i, l := range []struct {
		who  []byte
		line string
	}{
		{me.PublicKey(), "allow g1 c1 anyone"},
		{me.PublicKey(), "allow g1 c2 all"},
		{me.PublicKey(), "deny g1 c1"},
		{other.PublicKey(), "allow g1 c3 anyone"},
		{me.PublicKey(), "allow g1 c4 everyone"},
	} {
		if _, err := s.store.SaveMessage(domain.Message{ID: string(rune('a' + i)), ChannelID: "pc", Sender: l.who,
			Content: AgentControlPrefix + l.line, Sent: base.Add(time.Duration(i) * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	got := s.agentChoices("pc")
	if len(got) != 2 || got["c1"] != "off" || got["c2"] != "all" {
		t.Fatalf("choices = %v", got)
	}
}

// Review §40 F1, the premise: a row another member serves on the catch-up
// lane with no signature is kept under whatever sender it names, marked
// unverified, and when it is dated now it is news, not history. Whoever
// reads the feed for "who said this" must read the mark.
func TestRelayedUnsignedRowDatedNowIsNewsAndOnlyMarked(t *testing.T) {
	owner := make([]byte, 32)
	owner[0] = 1
	mallory := make([]byte, 32)
	mallory[0] = 2
	m := domain.Message{ID: "forged", ChannelID: "c", Sender: owner, Content: "@Agent do it", Sent: time.Now()}
	if !messageAttestationFrom(&m, mallory) {
		t.Fatal("the catch-up lane refuses unsigned rows now: the agent's own refusal (cmd/concord, wants) is then a second line, and this test should say so")
	}
	if !m.Unverified {
		t.Fatal("a relayed unsigned row naming somebody else is not marked")
	}
	if !syncedIsNews(m, 0, time.Now()) {
		t.Fatal("a relayed row dated now is history: the premise of the agent's refusal changed")
	}
	// The author's own account serving it is the proof a live frame has.
	own := domain.Message{ID: "own", ChannelID: "c", Sender: owner, Content: "hi", Sent: time.Now()}
	if !messageAttestationFrom(&own, owner) || own.Unverified {
		t.Fatal("a row its own author served is marked")
	}
}
