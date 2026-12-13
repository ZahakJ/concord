package app

import (
	"context"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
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

// F6: a stamp counts whoever passes it on, for an owner whose grant we hold;
// a passed-on stamp for an owner we know nothing of is not kept.
func TestAgentStampRelayed(t *testing.T) {
	owner, bot, relayer, nobody := mustID(t), mustID(t), mustID(t), mustID(t)
	viewer := recordService(t, mustID(t))
	g := signAgentGrant(owner, bot.Fingerprint(), 1000)
	viewer.applyProfileMeta("g", bot.Fingerprint(), botFrame(t, bot, &g))

	stamp, stray := signAgentEpoch(owner, 2000), signAgentEpoch(nobody, 2000)
	m := ownerFrame(t, relayer, nil)
	m.AgentEpochs = []AgentEpoch{stray, stamp}
	viewer.applyProfileMeta("g", relayer.Fingerprint(), overWire(t, m))
	if viewer.AgentOwner(bot.Fingerprint()) != "" {
		t.Fatal("a relayed stamp did not void the grant")
	}
	viewer.agentMu.Lock()
	_, kept := viewer.agentsLocked().epochs[nobody.Fingerprint()]
	viewer.agentMu.Unlock()
	if kept {
		t.Fatal("a relayed stamp of an owner we hold no grant from was kept")
	}
	// And the viewer passes it on in turn.
	if r := viewer.relayedAgentEpochs(); len(r) != 1 || identity.FingerprintOf(r[0].Owner) != owner.Fingerprint() {
		t.Fatalf("relayed = %+v", r)
	}
}

// F5: another device of the account revokes an agent it did not pair (the
// grant is the account's), and a revoke re-grants every agent the account
// keeps, not only this device's.
func TestAgentRevokeFromAnyDevice(t *testing.T) {
	me := mustID(t)
	dev := recordService(t, me)
	paired, kept, gone := mustID(t), mustID(t), mustID(t)
	g1 := signAgentGrant(me, paired.Fingerprint(), 1000)
	g2 := signAgentGrant(me, kept.Fingerprint(), 1000)
	old := signAgentGrant(me, gone.Fingerprint(), 500)
	stamp := signAgentEpoch(me, 900) // another device already revoked "gone"
	dev.applyProfileMeta("g", paired.Fingerprint(), botFrame(t, paired, &g1))
	dev.applyProfileMeta("g", kept.Fingerprint(), botFrame(t, kept, &g2))
	dev.applyProfileMeta("g", gone.Fingerprint(), botFrame(t, gone, &old))
	dev.applyProfileMeta("g", me.Fingerprint(), ownerFrame(t, me, &stamp))

	if err := dev.RevokeAgent(mustID(t).Fingerprint()); err != errNotOurAgent {
		t.Fatalf("revoking a stranger = %v", err)
	}
	if err := dev.RevokeAgent(gone.Fingerprint()); err != errNotOurAgent {
		t.Fatalf("revoking an already-voided agent = %v", err)
	}
	// No pairing DM on this device: the stamp still goes out, and says so.
	_ = dev.RevokeAgent(paired.Fingerprint())
	if dev.AgentOwner(paired.Fingerprint()) != "" {
		t.Fatal("the agent another device paired was not revoked")
	}
	dev.agentMu.Lock()
	a := dev.agentsLocked()
	fresh, ok := a.grants[kept.Fingerprint()]
	nb := a.epochs[me.Fingerprint()].NotBefore
	_, regranted := a.grants[gone.Fingerprint()]
	dev.agentMu.Unlock()
	if !ok || fresh.At < nb || !fresh.valid() {
		t.Fatal("an agent the account keeps was not given a fresh grant")
	}
	if regranted && a.grants[gone.Fingerprint()].At >= nb {
		t.Fatal("an agent revoked earlier was re-granted")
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
	// And that device can revoke it (F5): it finds the pairing DM itself.
	if err := owner.RevokeAgent(bot.Fingerprint()); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := stranger.JoinViaInvite(code); err == nil {
		t.Fatal("a stranger joined a revoked agent's pairing DM with its old code")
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
