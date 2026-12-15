package app

import (
	"context"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// REVIEW-1849 F1: a sealed pairing DM stays closed after the agent is
// revoked (it leaves the list) and after a restart; it admits the agent and
// this account, nobody else. A cancelled pairing is sealed to nobody.
func TestAgentSealOutlivesRevoke(t *testing.T) {
	owner := recordService(t, mustID(t))
	bot, stranger := mustID(t), mustID(t)
	owner.agentMu.Lock()
	a := owner.agentsLocked()
	a.list = append(a.list, OwnedAgent{Fingerprint: bot.Fingerprint(), Guild: "pair", Channel: "pairc"})
	owner.agentMu.Unlock()
	owner.sealAgentPairing("pair", bot.Fingerprint())
	owner.sealAgentPairing("cancelled", "")

	// What RevokeAgent does to the list.
	owner.agentMu.Lock()
	owner.agentsLocked().list = nil
	owner.agentMu.Unlock()

	again := &Service{store: owner.store, id: owner.id, profiles: map[string]Profile{}}
	for _, s := range []*Service{owner, again} {
		for _, c := range []struct {
			guild, fpr string
			closed     bool
		}{
			{"pair", stranger.Fingerprint(), true},
			{"pair", "", true},
			{"pair", bot.Fingerprint(), false},
			{"pair", owner.id.Fingerprint(), false},
			{"cancelled", stranger.Fingerprint(), true},
			{"cancelled", bot.Fingerprint(), true},
			{"cancelled", owner.id.Fingerprint(), false},
			{"elsewhere", stranger.Fingerprint(), false},
		} {
			if got := s.pairingClosedTo(c.guild, c.fpr); got != c.closed {
				t.Errorf("pairingClosedTo(%s, %.8s) = %v, want %v", c.guild, c.fpr, got, c.closed)
			}
		}
	}
	// A later seal does not move it to another account.
	owner.sealAgentPairing("pair", stranger.Fingerprint())
	if !owner.pairingClosedTo("pair", stranger.Fingerprint()) {
		t.Fatal("a second seal reopened the DM to another account")
	}
}

// A linked device takes a seal from its own account, on a DM the account
// founded, and from nobody else.
func TestAgentSealLearnedFromOwnDevicesOnly(t *testing.T) {
	me := mustID(t)
	dev := recordService(t, me)
	other := mustID(t)
	bot, stranger := mustID(t), mustID(t)
	dev.guilds = map[string]*domain.Guild{
		"mine":   {ID: "mine", Kind: "dm", OwnerID: []byte(me.PublicKey())},
		"theirs": {ID: "theirs", Kind: "dm", OwnerID: []byte(other.PublicKey())},
		"guild":  {ID: "guild", OwnerID: []byte(me.PublicKey())},
	}
	dev.learnAgentSeal("mine", other.Fingerprint(), bot.Fingerprint())
	dev.learnAgentSeal("theirs", me.Fingerprint(), bot.Fingerprint())
	dev.learnAgentSeal("guild", me.Fingerprint(), bot.Fingerprint())
	for _, g := range []string{"mine", "theirs", "guild"} {
		if dev.pairingClosedTo(g, stranger.Fingerprint()) {
			t.Errorf("%s was sealed by a seal that is not ours to take", g)
		}
	}
	dev.learnAgentSeal("mine", me.Fingerprint(), bot.Fingerprint())
	if !dev.pairingClosedTo("mine", stranger.Fingerprint()) || dev.pairingClosedTo("mine", bot.Fingerprint()) {
		t.Fatal("our own device's seal was not taken")
	}
}

// F5: a revoke on another device of the account closes the seal, and that
// takes the agent off this device's list too, though this device paired it.
func TestAgentRevokedOnAnotherDevice(t *testing.T) {
	me := mustID(t)
	dev := recordService(t, me)
	bot, kept := mustID(t), mustID(t)
	dev.guilds = map[string]*domain.Guild{
		"pair":  {ID: "pair", Kind: "dm", OwnerID: []byte(me.PublicKey())},
		"pair2": {ID: "pair2", Kind: "dm", OwnerID: []byte(me.PublicKey())},
	}
	dev.agentMu.Lock()
	a := dev.agentsLocked()
	a.list = append(a.list,
		OwnedAgent{Fingerprint: bot.Fingerprint(), Guild: "pair", Channel: "pairc", Since: 1},
		OwnedAgent{Fingerprint: kept.Fingerprint(), Guild: "pair2", Channel: "pair2c", Since: 2})
	dev.agentMu.Unlock()
	dev.sealAgentPairing("pair", bot.Fingerprint())
	dev.sealAgentPairing("pair2", kept.Fingerprint())
	if got := dev.Agents(); len(got) != 2 {
		t.Fatalf("Agents = %+v, want both", got)
	}
	// Another device of ours revoked bot: its agent_seal says nobody.
	dev.learnAgentSeal("pair", me.Fingerprint(), "")
	got := dev.Agents()
	if len(got) != 1 || got[0].Fingerprint != kept.Fingerprint() {
		t.Fatalf("Agents after a revoke elsewhere = %+v, want only the kept one", got)
	}
	if _, ours := dev.ourAgent(bot.Fingerprint()); ours {
		t.Fatal("a revoked agent is still ours")
	}
	if err := dev.RevokeAgent(bot.Fingerprint()); err != errNotOurAgent {
		t.Fatalf("revoking it again = %v", err)
	}
	if !dev.pairingClosedTo("pair", bot.Fingerprint()) {
		t.Fatal("a revoked agent's pairing DM still admits it")
	}
}

// F1 + F2 over a real network: a pairing code opens nothing once the agent
// is revoked, or once the pairing is cancelled.
func TestAgentPairingCodeDeadAfterRevokeAndCancel(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, bot, stranger := startService(t, ctx), startService(t, ctx), startService(t, ctx)
	bot.declaredBot = true

	// The control: an open pairing code does let a stranger in, so the
	// refusals below are the seal's and not a network that never connected.
	open, _, err := owner.NewAgentInvite()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stranger.JoinViaInvite(open); err != nil {
		t.Fatalf("control: a stranger could not join an open pairing: %v", err)
	}

	// Approved, then revoked.
	code, gid, err := owner.NewAgentInvite()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bot.JoinViaInvite(code); err != nil {
		t.Fatalf("agent join: %v", err)
	}
	waitMemberCount(t, 60*time.Second, gid, 2, owner)
	owner.mu.Lock()
	if owner.declaredBots == nil {
		owner.declaredBots = map[string]bool{}
	}
	owner.declaredBots[bot.Fingerprint()] = true
	owner.mu.Unlock()
	if err := owner.ApproveAgent(gid, bot.Fingerprint()); err != nil {
		t.Fatalf("approve: %v", err)
	}
	// A device of the account that never paired the agent (its list is
	// empty) keeps the DM closed by the seal alone.
	owner.agentMu.Lock()
	owner.agentsLocked().list = nil
	owner.agentMu.Unlock()
	if _, err := stranger.JoinViaInvite(code); err == nil {
		t.Fatal("a stranger joined an approved agent's sealed pairing DM")
	}
	// It knows the agent by the seal (F5).
	if got := owner.Agents(); len(got) != 1 || got[0].Fingerprint != bot.Fingerprint() || got[0].Guild != gid {
		t.Fatalf("Agents from the seal = %+v", got)
	}
	// And that device can revoke it: it finds the pairing DM itself.
	if err := owner.RevokeAgent(bot.Fingerprint()); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := stranger.JoinViaInvite(code); err == nil {
		t.Fatal("a stranger joined a revoked agent's pairing DM with its old code")
	}
	if got := owner.Agents(); len(got) != 0 {
		t.Fatalf("a revoked agent is still listed: %+v", got)
	}
	// Kept for the agent to read its revoke from history, out of sight.
	owner.mu.RLock()
	hidden := owner.hiddenDMs[gid]
	owner.mu.RUnlock()
	if !tracked(owner, gid) || !hidden {
		t.Fatal("the revoked agent's pairing DM is not kept hidden")
	}

	// Joined, turned down, cancelled.
	code2, gid2, err := owner.NewAgentInvite()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bot.JoinViaInvite(code2); err != nil {
		t.Fatalf("agent join: %v", err)
	}
	waitMemberCount(t, 60*time.Second, gid2, 2, owner)
	if err := owner.CancelAgentInvite(gid2); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if tracked(owner, gid2) {
		t.Fatal("a cancelled pairing DM is still tracked (only hidden)")
	}
	if _, err := stranger.JoinViaInvite(code2); err == nil {
		t.Fatal("a stranger joined with a cancelled pairing code")
	}
}

func tracked(s *Service, guildID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.guilds[guildID]
	return ok
}
