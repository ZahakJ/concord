package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// botOwnerIn is whose bot fpr is in a guild, by the fold on s.
func botOwnerIn(s *Service, guildID, fpr string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.accessStateLocked(guildID)
	if !ok {
		return ""
	}
	return st.BotOwner(fpr)
}

// REVIEW-0028 F1: an agent approved twice (it paired again without leaving
// the first pairing DM) is gone for good after one revoke. The first DM was
// closed when it re-paired, and the revoke closes every DM sealed to it, so
// neither lists it as ours again nor admits it.
func TestAgentRevokeAfterRepairSticks(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, bot := startService(t, ctx), startService(t, ctx)
	old, _ := pairAndApprove(t, owner, bot)
	repaired, _ := pairAndApprove(t, owner, bot) // the old DM still holds it
	if n, _ := owner.MemberCount(old); n != 2 {
		t.Fatalf("control: the agent left its old pairing DM (%d members)", n)
	}
	owner.agentMu.Lock()
	oldSeal, had := owner.agentsLocked().sealed[old]
	owner.agentMu.Unlock()
	if !had || oldSeal != "" {
		t.Fatalf("the old pairing DM was not closed when the agent re-paired: sealed=%v to %q", had, oldSeal)
	}
	if got := owner.Agents(); len(got) != 1 || got[0].Guild != repaired {
		t.Fatalf("Agents after the re-pair = %+v", got)
	}

	// The hole: a list that lost its entry (another device, or the revoke)
	// with the old DM still sealed to the agent. Put the old seal back the
	// way a build without the re-pair close left it, and revoke.
	owner.agentMu.Lock()
	owner.agentsLocked().sealed[old] = bot.Fingerprint()
	owner.agentMu.Unlock()
	if err := owner.RevokeAgent(bot.Fingerprint()); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if got := owner.Agents(); len(got) != 0 {
		t.Fatalf("a revoked agent that paired twice is still listed: %+v", got)
	}
	for _, g := range []string{old, repaired} {
		if !owner.pairingClosedTo(g, bot.Fingerprint()) {
			t.Errorf("pairing DM %s still admits the revoked agent", g)
		}
	}
}

// REVIEW-0028 F2 + F3: a revoked agent that ignores the word is kicked from
// a guild this account may remove members from, and the kick keeps it out:
// the invite it was sent no longer lets it back in.
func TestAgentRevokeKicksAndKeepsOut(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, bot := startService(t, ctx), startService(t, ctx)
	pairAndApprove(t, owner, bot)
	hub, err := owner.CreateGuild("hub")
	if err != nil {
		t.Fatal(err)
	}
	code, err := owner.InviteCode(hub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bot.JoinViaInvite(code); err != nil {
		t.Fatalf("agent join: %v", err)
	}
	waitMemberCount(t, 60*time.Second, hub.ID, 2, owner)

	if err := owner.RevokeAgent(bot.Fingerprint()); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	waitMemberCount(t, 60*time.Second, hub.ID, 1, owner)
	if !owner.isRemoved(hub.ID, bot.Fingerprint()) {
		t.Fatal("the kick left no record")
	}
	_ = bot.LeaveForGood(hub.ID)
	if _, err := bot.JoinViaInvite(code); err == nil {
		t.Fatal("the revoked agent came back with the invite it held")
	}
	if n, _ := owner.MemberCount(hub.ID); n != 1 {
		t.Fatalf("hub holds %d after the refused rejoin", n)
	}
}

// REVIEW-0028 F4: a revoke heard late from another device of the account
// takes this device's name off the agent's marks, so a mark re-signed here
// at admission before the seal came does not outlive the revoke.
func TestAgentLateSealUnmarks(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, bot := startService(t, ctx), startService(t, ctx)
	gid, _ := pairAndApprove(t, owner, bot)
	hub, err := owner.CreateGuild("hub")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := owner.InviteCode(hub.ID)
	if _, err := bot.JoinViaInvite(code); err != nil {
		t.Fatalf("agent join: %v", err)
	}
	waitMemberCount(t, 60*time.Second, hub.ID, 2, owner)
	me := owner.id.Fingerprint()
	waitUntil(t, 60*time.Second, func() bool { return botOwnerIn(owner, hub.ID, bot.Fingerprint()) == me },
		"the agent was never marked ours at admission")

	// Another device revoked; its seal reaches this one only now.
	owner.learnAgentSeal(gid, me, "")
	waitUntil(t, 30*time.Second, func() bool { return botOwnerIn(owner, hub.ID, bot.Fingerprint()) == "" },
		"a late revoke seal left the agent marked ours")
	owner.mu.RLock()
	st, _ := owner.accessStateLocked(hub.ID)
	still := st.Bots[bot.Fingerprint()]
	owner.mu.RUnlock()
	if !still {
		t.Fatal("the agent is no longer marked a bot at all")
	}
}

// REVIEW-0028 F6: a revoke finds every join line in the pairing DM, not
// only those among the newest 500 messages.
func TestAgentJoinLinesFoundInLongHistory(t *testing.T) {
	me := mustID(t)
	s := recordService(t, me)
	other := mustID(t)
	base := time.Now().Add(-time.Hour)
	save := func(id string, sender []byte, content string, at time.Time) {
		if _, err := s.store.SaveMessage(domain.Message{ID: id, ChannelID: "pairc", Sender: sender, Content: content, Sent: at}); err != nil {
			t.Fatal(err)
		}
	}
	save("join-old", []byte(me.PublicKey()), AgentControlPrefix+"join CODE1", base)
	save("join-theirs", []byte(other.PublicKey()), AgentControlPrefix+"join CODE2", base.Add(time.Millisecond))
	for i := 0; i < 600; i++ {
		save(fmt.Sprintf("chat-%d", i), []byte(me.PublicKey()), "hello", base.Add(time.Duration(i+2)*time.Second))
	}
	save("join-new", []byte(me.PublicKey()), AgentControlPrefix+"join CODE3", base.Add(time.Hour))
	got := map[string]bool{}
	for _, id := range s.agentJoinLines("pairc") {
		got[id] = true
	}
	if len(got) != 2 || !got["join-old"] || !got["join-new"] {
		t.Fatalf("join lines found = %v, want join-old and join-new", got)
	}
}
