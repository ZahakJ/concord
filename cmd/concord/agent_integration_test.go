package main

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/domain"
)

// TestAgentEndToEnd runs the whole of it between real peers: an owner pairs
// an agent and approves it; a friend in the owner's guild sees whose it is
// (the owner's bot_mark), asks it something and is answered, only once the
// owner allowed that channel; the owner revokes it, and the friend sees the
// owner's name come off the mark and the agent leave.
func TestAgentEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := func(name string, bot bool) *app.Service {
		svc, err := app.Start(ctx, app.Config{DataDir: t.TempDir(), Passphrase: "test-pass", DisableMDNS: true, Bot: bot})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		t.Cleanup(func() { _ = svc.Close() })
		if err := svc.SetDisplayName(name); err != nil {
			t.Fatal(err)
		}
		return svc
	}
	eventually := func(what string, timeout time.Duration, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(timeout); !ok(); time.Sleep(100 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	owner, friend, agentSvc := start("Owner", false), start("Friend", false), start("Scout", true)
	scout := agentSvc.Fingerprint()

	var mu sync.Mutex
	var heard []domain.Message
	friend.OnMessage(func(m domain.Message) {
		mu.Lock()
		heard = append(heard, m)
		mu.Unlock()
	})

	g, err := owner.CreateGuild("Tavern")
	if err != nil {
		t.Fatal(err)
	}
	general := g.Channels[0]
	invite, err := owner.InviteCode(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := friend.JoinViaInvite(invite); err != nil {
		t.Fatalf("friend join: %v", err)
	}

	// Pairing: the owner's app makes a code, the agent's machine uses it.
	code, pairing, err := owner.NewAgentInvite()
	if err != nil {
		t.Fatal(err)
	}
	c, err := pairWith(agentSvc, code, agentConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if c.Owner != owner.Fingerprint() {
		t.Fatalf("the agent took %q for its owner, want %q", c.Owner, owner.Fingerprint())
	}
	home := privateTestDir(t)
	rt := &echoRuntime{}
	a := newAgent(agentSvc, home, c, rt)
	done := make(chan error, 1)
	go func() { done <- a.run(ctx) }()
	policy := func() agentConfig {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.cfg
	}

	// A person cannot be approved as an agent, whoever asks.
	if err := owner.ApproveAgent(pairing, friend.Fingerprint()); err == nil {
		t.Fatal("an account outside the pairing was approved")
	}
	eventually("the owner to see the agent waiting", 60*time.Second, func() bool {
		fpr, declaresBot, ok, _ := owner.PendingAgent(pairing)
		return ok && declaresBot && fpr == scout
	})
	if err := owner.ApproveAgent(pairing, scout); err != nil {
		t.Fatal(err)
	}
	if !owner.VerifiedFingerprints()[scout] || len(owner.Agents()) != 1 {
		t.Fatal("approving did not verify the agent and list it")
	}
	eventually("the agent to take its approval", 90*time.Second, func() bool { return policy().Granted })

	// The code is spent: nobody else gets into the DM where the agent takes
	// its owner's orders.
	if _, err := friend.JoinViaInvite(code); err == nil {
		t.Fatal("the pairing code let a third account into an approved agent's DM")
	}
	if n, _ := owner.MemberCount(pairing); n != 2 {
		t.Fatalf("the pairing DM has %d members, want the owner and the agent", n)
	}

	// Into the guild, where the friend can see whose bot it is.
	if err := owner.AgentJoin(scout, g.ID); err != nil {
		t.Fatal(err)
	}
	eventually("the agent to join the guild", 90*time.Second, func() bool {
		n, _ := owner.MemberCount(g.ID)
		return n == 3
	})
	eventually("the friend to see whose bot it is", 90*time.Second, func() bool {
		return friend.IsMarkedBot(g.ID, scout) && friend.BotOwner(g.ID, scout) == owner.Fingerprint()
	})

	// A member of the guild, it answers like any member: no channel needs
	// turning on.
	var reply domain.Message
	eventually("the friend to be answered", 90*time.Second, func() bool {
		asked, err := friend.SendMessage(general.ID, "@Scout what is 2+2", "", "")
		if err != nil {
			t.Fatal(err)
		}
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			mu.Lock()
			for _, m := range heard {
				if m.ReplyTo == asked.ID && agentSvc.AccountFingerprintOf(m.Sender) == scout {
					reply = m
				}
			}
			mu.Unlock()
			if reply.ID != "" {
				return true
			}
		}
		return false
	})
	if reply.Content != "re: @​Scout what is 2+2" {
		t.Fatalf("reply = %q", reply.Content)
	}

	// Its owner turns the channel off: from then on it is silent there.
	if err := owner.SetAgentChannel(scout, general.ID, "off"); err != nil {
		t.Fatal(err)
	}
	eventually("the agent to take the channel off", 90*time.Second, func() bool {
		return policy().Channels[policyKey(g.ID, general.ID)] == "off"
	})
	eventually("the agent to hear a mention it may not answer", 90*time.Second, func() bool {
		if _, err := friend.SendMessage(general.ID, "@Scout after you were turned off", "", ""); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		msgs, _ := agentSvc.Messages(general.ID, 50)
		for _, m := range msgs {
			if m.Content == "@Scout after you were turned off" {
				return true
			}
		}
		return false
	})
	time.Sleep(2 * time.Second)
	if rt.saw("@Scout after you were turned off") {
		t.Fatal("the agent answered in a channel its owner turned off")
	}
	for _, m := range rt.asked {
		if strings.Contains(m, app.AgentControlPrefix) {
			t.Fatalf("the runtime was shown a control line: %q", m)
		}
	}

	// Revoke: one call. The agent stops, the tag comes off, it leaves.
	if err := owner.RevokeAgent(scout); err != nil {
		t.Fatal(err)
	}
	if owner.BotOwner(g.ID, scout) != "" || !owner.IsMarkedBot(g.ID, scout) || len(owner.Agents()) != 0 {
		t.Fatal("the owner's own app still lists a revoked agent, or unmarked it as a bot")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the agent stopped with %v", err)
		}
	case <-time.After(90 * time.Second):
		t.Fatal("the agent kept running after it was revoked")
	}
	eventually("the friend to see the owner's name come off it", 90*time.Second, func() bool {
		return friend.BotOwner(g.ID, scout) == "" && friend.IsMarkedBot(g.ID, scout)
	})
	eventually("the agent to leave the guild", 90*time.Second, func() bool {
		n, _ := owner.MemberCount(g.ID)
		return n == 2
	})
	if saved, _, err := loadAgentConfig(home); err != nil || !saved.Revoked || saved.Granted {
		t.Fatalf("saved config after revoke = %+v, %v", saved, err)
	}
}
