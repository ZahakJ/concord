package app

import (
	"context"
	"strings"
	"testing"
	"time"
)

// pairAndApprove pairs bot as owner's agent over the network and approves it.
// It returns the pairing DM and its channel.
func pairAndApprove(t *testing.T, owner, bot *Service) (gid, channel string) {
	t.Helper()
	bot.declaredBot = true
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
	channel, _, err = owner.pairingDM(gid)
	if err != nil {
		t.Fatal(err)
	}
	return gid, channel
}

// REVIEW-fc2 F1/F2 (probe P2): a device of the owner's account that was not
// there when the agent was approved takes the pairing DM later. It holds the
// seal all the same (own-device hello), so a stranger with a code it minted
// is refused, and never reads the DM's join lines.
func TestAgentSealReachesALinkedDevice(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := testRendezvous(t, ctx)
	desk := startServiceOn(t, ctx, t.TempDir(), boot)
	bot := startServiceOn(t, ctx, t.TempDir(), boot)
	stranger := startServiceOn(t, ctx, t.TempDir(), boot)

	gid, _ := pairAndApprove(t, desk, bot)
	// A cancelled pairing too: no agent in it, so only the seal can close it.
	_, cancelled, err := desk.NewAgentInvite()
	if err != nil {
		t.Fatal(err)
	}
	open, err := desk.CreateGuild("open")
	if err != nil {
		t.Fatal(err)
	}

	// The phone is linked after all that: it heard no live seal frame.
	phone, invites := linkDevice(t, ctx, desk, boot)
	if err := desk.CancelAgentInvite(cancelled); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	for _, ic := range invites {
		_, _ = phone.JoinViaInvite(ic)
	}
	waitUntil(t, 90*time.Second, func() bool {
		return tracked(phone, gid) && tracked(phone, open.ID)
	}, "the phone never took the pairing DM and the open guild")
	// Tracked is not caught up: the join's catch-up from the desk runs after
	// it, and until it is applied the phone, an owner's device with another
	// device, holds a newcomer at the open door (door.go, review 30 D2). The
	// control is about the seal, not that hold, so it waits for the catch-up.
	waitUntil(t, 60*time.Second, func() bool {
		phone.doorCaps.mu.Lock()
		defer phone.doorCaps.mu.Unlock()
		return phone.doorCaps.synced[open.ID]
	}, "the phone never caught up with the open guild")

	// Control: a stranger can join through the phone at all.
	ctl, err := phone.InviteCode(open.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stranger.JoinViaInvite(ctl); err != nil {
		t.Fatalf("control: a stranger could not join through the phone: %v", err)
	}

	// The seal reaches the phone in the hello, not in a live frame.
	waitUntil(t, 60*time.Second, func() bool {
		phone.agentMu.Lock()
		defer phone.agentMu.Unlock()
		_, ok := phone.agentsLocked().sealed[gid]
		return ok
	}, "the phone never learned the seal")
	code, err := phone.InviteCode(gid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stranger.JoinViaInvite(code); err == nil {
		t.Fatal("a stranger joined an approved agent's pairing DM through the owner's other device")
	}
	if tracked(stranger, gid) {
		t.Fatal("the stranger holds the pairing DM")
	}

	// The cancelled pairing: the phone may hold it from before the cancel,
	// or not at all; either way it is sealed there.
	waitUntil(t, 60*time.Second, func() bool {
		phone.agentMu.Lock()
		defer phone.agentMu.Unlock()
		agent, ok := phone.agentsLocked().sealed[cancelled]
		return ok && agent == ""
	}, "the phone never learned the cancel seal")
	if tracked(phone, cancelled) {
		if c2, err := phone.InviteCode(cancelled); err == nil {
			if _, err := stranger.JoinViaInvite(c2); err == nil {
				t.Fatal("a stranger joined a cancelled pairing through the owner's other device")
			}
		}
	}
}

// REVIEW-fc2 N1 (probe P1): a group DM holding the owner's own agent is not a
// pairing DM. Others can still be added to it.
func TestGroupDMWithOwnAgentAdmitsPeople(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, bot, friend, late := startService(t, ctx), startService(t, ctx), startService(t, ctx), startService(t, ctx)
	pairAndApprove(t, owner, bot)

	hub, err := owner.CreateGuild("hub")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := owner.InviteCode(hub.ID)
	for _, s := range []*Service{bot, friend, late} {
		if _, err := s.JoinViaInvite(code); err != nil {
			t.Fatalf("join: %v", err)
		}
	}
	waitMemberCount(t, 60*time.Second, hub.ID, 4, owner)
	for _, s := range []*Service{friend, late} {
		if err := owner.VerifyFingerprint(s.Fingerprint()); err != nil {
			t.Fatalf("verify: %v", err)
		}
	}
	dm, err := owner.CreateGroupDM([]string{bot.Fingerprint(), friend.Fingerprint()})
	if err != nil {
		t.Fatalf("CreateGroupDM: %v", err)
	}
	waitMemberCount(t, 60*time.Second, dm.ID, 3, owner)
	if err := owner.AddMember(dm.ID, late.Fingerprint()); err != nil {
		t.Fatalf("AddMember: %v", err)
	}
	waitUntil(t, 60*time.Second, func() bool {
		n, _ := late.MemberCount(dm.ID)
		return n == 4
	}, "a person added to a group DM with the owner's agent in it never got in")
}

// REVIEW-fc2 N2 (probe P3): an agent whose machine was off when it was
// revoked reads the revoke line when it is back: the owner keeps the pairing
// DM (hidden) and serves it from history.
func TestAgentRevokeReachesAnAgentThatWasOff(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner := startService(t, ctx)
	botDir := t.TempDir()
	bot := startServiceInDir(t, ctx, botDir)
	gid, channel := pairAndApprove(t, owner, bot)

	_ = bot.Close()
	if err := owner.RevokeAgent(bot.Fingerprint()); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if !tracked(owner, gid) {
		t.Fatal("the owner dropped the pairing DM: an agent that was off can never read its revoke")
	}

	back := startServiceInDir(t, ctx, botDir)
	if err := back.host.Connect(ctx, owner.host.AddrInfo()); err != nil {
		t.Fatalf("reconnect: %v", err)
	}
	back.syncFromPeer(owner.host.PeerID())
	waitUntil(t, 60*time.Second, func() bool {
		msgs, _ := back.Messages(channel, 0)
		for _, m := range msgs {
			if strings.TrimSpace(m.Content) == AgentControlPrefix+"revoke" {
				return true
			}
		}
		return false
	}, "the agent never received the revoke line after it came back")
}
