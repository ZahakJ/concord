package app

import (
	"context"
	"testing"
	"time"
)

// declareBot has owner take bot for a declared bot, as its profile would say.
func declareBot(owner, bot *Service) {
	bot.declaredBot = true
	owner.mu.Lock()
	if owner.declaredBots == nil {
		owner.declaredBots = map[string]bool{}
	}
	owner.declaredBots[bot.Fingerprint()] = true
	owner.mu.Unlock()
}

// A pairing code stops working when its time is up, with no dialog left to
// cancel it: the app was quit, or the tab closed, before Approve. Whoever
// finds the code later (it was pasted at a terminal prompt) gets no chat
// with the owner, and nothing in it can be approved.
func TestAgentPairingCodeExpires(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, bot, stranger := startService(t, ctx), startService(t, ctx), startService(t, ctx)
	declareBot(owner, bot)

	// The control: a fresh code lets its agent in.
	fresh, freshGid, err := owner.NewAgentInvite()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bot.JoinViaInvite(fresh); err != nil {
		t.Fatalf("control: the agent could not join a fresh pairing: %v", err)
	}
	waitMemberCount(t, 60*time.Second, freshGid, 2, owner)

	code, gid, err := owner.NewAgentInvite()
	if err != nil {
		t.Fatal(err)
	}
	backdatePairing(owner, gid, agentPairingTTL+time.Minute)
	if _, err := stranger.JoinViaInvite(code); err == nil {
		t.Fatal("an expired pairing code let an account in")
	}
	if tracked(stranger, gid) {
		t.Fatal("the stranger holds the expired pairing DM")
	}
	if _, _, _, err := owner.PendingAgent(gid); err != errPairingExpired {
		t.Fatalf("PendingAgent on an expired pairing: %v, want errPairingExpired", err)
	}

	// One the agent joined in time and nobody approved cannot be approved late.
	backdatePairing(owner, freshGid, agentPairingTTL+time.Minute)
	if err := owner.ApproveAgent(freshGid, bot.Fingerprint()); err == nil {
		t.Fatal("an expired pairing was approved")
	}
	if got := owner.Agents(); len(got) != 0 {
		t.Fatalf("an agent came of an expired pairing: %+v", got)
	}

	// The sweep drops both chats and leaves them sealed to nobody.
	owner.ExpireAgentPairings()
	for _, g := range []string{gid, freshGid} {
		if tracked(owner, g) {
			t.Errorf("expired pairing DM %s was not dropped", g)
		}
		if to, ok := sealOf(owner, g); !ok || to != "" {
			t.Errorf("expired pairing DM %s is sealed to %q (sealed %v), want nobody", g, to, ok)
		}
	}
}

// A pairing code is good for one account. The second account to use it is
// refused at the door: it does not get into the chat, and it cannot spoil
// the pairing for the agent that got there first.
func TestAgentPairingCodeIsForOneAccount(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, bot, stranger := startService(t, ctx), startService(t, ctx), startService(t, ctx)
	declareBot(owner, bot)

	code, gid, err := owner.NewAgentInvite()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bot.JoinViaInvite(code); err != nil {
		t.Fatalf("agent join: %v", err)
	}
	waitMemberCount(t, 60*time.Second, gid, 2, owner)
	if _, err := stranger.JoinViaInvite(code); err == nil {
		t.Fatal("a second account joined with a pairing code that was already used")
	}
	if n, _ := owner.MemberCount(gid); n != 2 {
		t.Fatalf("the pairing DM holds %d members, want 2", n)
	}
	who, _, ok, err := owner.PendingAgent(gid)
	if err != nil || !ok || who != bot.Fingerprint() {
		t.Fatalf("PendingAgent = %q, %v, %v; want the agent", who, ok, err)
	}
	if err := owner.ApproveAgent(gid, bot.Fingerprint()); err != nil {
		t.Fatalf("approve: %v", err)
	}
}

// Only a pairing can make an agent. A direct message the account founded
// some other way, with a bot in it, is not one, whatever asks.
func TestApproveAgentNeedsAPairing(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, bot := startService(t, ctx), startService(t, ctx)
	declareBot(owner, bot)

	code, gid, err := owner.newDMInvite()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bot.JoinViaInvite(code); err != nil {
		t.Fatalf("bot join: %v", err)
	}
	waitMemberCount(t, 60*time.Second, gid, 2, owner)
	if err := owner.ApproveAgent(gid, bot.Fingerprint()); err == nil {
		t.Fatal("a bot in an ordinary direct message was approved as an agent")
	}
	if got := owner.Agents(); len(got) != 0 {
		t.Fatalf("Agents = %+v, want none", got)
	}
}

// A pairing is closed on every other device of the account from the moment
// it is made, and a seal put on one device reaches the others that are
// connected without waiting for them to reconnect: the live frame reaches
// only a device that is already in the DM.
func TestAgentSealReachesConnectedDevices(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := testRendezvous(t, ctx)
	desk := startServiceOn(t, ctx, t.TempDir(), boot)
	bot := startServiceOn(t, ctx, t.TempDir(), boot)
	declareBot(desk, bot)
	hub, err := desk.CreateGuild("hub")
	if err != nil {
		t.Fatal(err)
	}
	phone, invites := linkDevice(t, ctx, desk, boot)
	for _, ic := range invites {
		_, _ = phone.JoinViaInvite(ic)
	}
	waitUntil(t, 90*time.Second, func() bool { return tracked(phone, hub.ID) },
		"the phone never took the guild: the two devices are not talking")

	// A seal on a DM the phone does not hold: no frame can carry it there.
	desk.sealAgentPairing("0123456789abcdef0123456789abcdef", "")
	waitUntil(t, 45*time.Second, func() bool {
		to, ok := sealOf(phone, "0123456789abcdef0123456789abcdef")
		return ok && to == ""
	}, "a seal never reached the connected device")

	// A new pairing: the phone holds it closed before anyone is approved.
	code, gid, err := desk.NewAgentInvite()
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 45*time.Second, func() bool {
		to, ok := sealOf(phone, gid)
		return ok && to != ""
	}, "the phone never learned the pairing was open elsewhere")
	if !phone.pairingClosedTo(gid, bot.Fingerprint()) {
		t.Fatal("another device of the account would admit to a pairing it did not start")
	}
	if desk.pairingClosedTo(gid, bot.Fingerprint()) {
		t.Fatal("the device that started the pairing refuses its first account")
	}

	// Approved on the desk: the phone's seal narrows to the agent. A desk
	// that has just gained a second device holds newcomers until it has
	// synced once or a minute has passed (door.go), so the join is retried.
	var joinErr error
	waitUntil(t, 120*time.Second, func() bool {
		_, joinErr = bot.JoinViaInvite(code)
		return joinErr == nil
	}, "the agent never got into the pairing")
	// Not a member count: the phone's leaf may be in the DM as well.
	waitUntil(t, 60*time.Second, func() bool {
		who, _, ok, _ := desk.PendingAgent(gid)
		return ok && who == bot.Fingerprint()
	}, "the desk never saw the agent in the pairing")
	if err := desk.ApproveAgent(gid, bot.Fingerprint()); err != nil {
		t.Fatalf("approve: %v", err)
	}
	waitUntil(t, 45*time.Second, func() bool {
		to, _ := sealOf(phone, gid)
		return to == bot.Fingerprint()
	}, "the phone never learned who the pairing was sealed to")
	if phone.pairingClosedTo(gid, bot.Fingerprint()) || !phone.pairingClosedTo(gid, "someone-else") {
		t.Fatal("the phone's seal does not admit the agent and only the agent")
	}
}

// An agent that pairs again keeps its owner's name. On another device of the
// account the re-pair arrives as the old DM closed and a new one sealed to
// the agent. When the close comes first the name may drop, and it comes back
// with the new seal. It used to stay off for good.
func TestAgentRepairKeepsOwnerName(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, bot := startService(t, ctx), startService(t, ctx)
	old, _ := pairAndApprove(t, owner, bot)
	hub, err := owner.CreateGuild("hub")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := owner.InviteCode(hub.ID)
	if _, err := bot.JoinViaInvite(code); err != nil {
		t.Fatalf("agent join: %v", err)
	}
	waitMemberCount(t, 60*time.Second, hub.ID, 2, owner)
	me, agent := owner.id.Fingerprint(), bot.Fingerprint()
	waitUntil(t, 60*time.Second, func() bool { return botOwnerIn(owner, hub.ID, agent) == me },
		"the agent was never marked ours at admission")

	// The new pairing DM, made on "the other device": this one holds it as a
	// DM of the account's and has not heard its seal yet.
	_, repaired, err := owner.newDMInvite()
	if err != nil {
		t.Fatal(err)
	}

	// Out of order: the old DM's close, then the new DM's seal.
	owner.learnAgentSeal(old, me, "")
	owner.learnAgentSeal(repaired, me, agent)
	waitUntil(t, 30*time.Second, func() bool { return botOwnerIn(owner, hub.ID, agent) == me },
		"a re-pair heard out of order left the agent without its owner's name")

	// A revoke after that still takes the name off.
	owner.learnAgentSeal(repaired, me, "")
	waitUntil(t, 30*time.Second, func() bool { return botOwnerIn(owner, hub.ID, agent) == "" },
		"a revoke after the re-pair left the agent marked ours")
}

// The same re-pair heard in one hello, in whatever order a map gives, for a
// new DM this device does not hold yet: the name never comes off.
func TestAgentRepairInOneHelloKeepsOwnerName(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, bot := startService(t, ctx), startService(t, ctx)
	old, _ := pairAndApprove(t, owner, bot)
	hub, err := owner.CreateGuild("hub")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := owner.InviteCode(hub.ID)
	if _, err := bot.JoinViaInvite(code); err != nil {
		t.Fatalf("agent join: %v", err)
	}
	waitMemberCount(t, 60*time.Second, hub.ID, 2, owner)
	me, agent := owner.id.Fingerprint(), bot.Fingerprint()
	waitUntil(t, 60*time.Second, func() bool { return botOwnerIn(owner, hub.ID, agent) == me },
		"the agent was never marked ours at admission")

	owner.takeAgentSeals(map[string]string{old: "", "fedcba9876543210fedcba9876543210": agent})
	if got := botOwnerIn(owner, hub.ID, agent); got != me {
		t.Fatalf("a re-pair heard in one hello took the owner's name off the agent (owner %q)", got)
	}
}

// The seal's steps, pending included: it only ever narrows.
func TestAgentPendingSealOnlyNarrows(t *testing.T) {
	s := &Service{}
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	a := s.agentsLocked()
	step := func(g, to string, want bool) {
		t.Helper()
		if got := s.takeSealLocked(a, g, to); got != want {
			t.Fatalf("seal %s -> %q taken = %v, want %v (now %q)", g, to, got, want, a.sealed[g])
		}
	}
	step("a", agentSealPending, true)
	step("a", agentSealPending, false)
	step("a", "agent1", true)          // approved
	step("a", agentSealPending, false) // a late pending frame reopens nothing
	step("a", "agent2", false)
	step("a", "", true) // revoked
	step("a", agentSealPending, false)
	step("a", "agent1", false)
	step("b", agentSealPending, true)
	step("b", "", true) // cancelled
	step("b", "agent1", false)
	if a.sealedTo(agentSealPending) || a.sealedTo("") {
		t.Fatal("pending or nobody counts as an agent")
	}
}
