package app

import (
	"context"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// Third review O1: a former owner's ops dated inside their own reign decide
// nothing once they have handed the guild on. The records of that reign are
// held: closed to all but the new owner until the new owner signs them again.
func TestReview3ExOwnerBackdatesAccess(t *testing.T) {
	w := newWorld(t, 3)
	alice, bob := w.ids[0], w.ids[1]
	aF, bF, cF := w.fps[0], w.fps[1], w.fps[2]
	staffOnly := ChanACL{View: AccessRule{Mode: accessOnly, AllowPeople: []string{bF}}, Send: AccessRule{Mode: accessOpen}}
	grab := ChanACL{View: AccessRule{Mode: accessOnly, AllowPeople: []string{aF, bF}}, Send: AccessRule{Mode: accessOpen}}
	ops := []govOp{
		accessOp(alice, 3, testGuild, "staff", staffOnly),
		botOp(alice, 3, testGuild, cF, true),
		signOp(alice, govOp{Seq: 5, Type: "transfer_owner", Target: bF}),
		accessOp(alice, 4, testGuild, "staff", grab), // the backdated grab
	}
	st := replayIn(alice, ops)
	if st.CanSee("staff", aF) || !st.CanSee("staff", bF) || st.CanSee("staff", cF) {
		t.Fatal("a held record is not closed to all but the owner")
	}
	if !st.ChannelRestricted("staff") || !st.held("staff") || len(st.ChanAccess) != 0 {
		t.Fatal("the earlier reign's record still counts")
	}
	// The mark is held: still a bot, but not a decision, and not a ground
	// for deleting anything (explicitExclusion reads st.Bots).
	if !st.IsBot(cF) || st.BotDecided[cF] || st.Bots[cF] {
		t.Fatal("the earlier reign's bot mark is not held")
	}
	// The new owner signs it again: it counts, the grab does not.
	st = replayIn(alice, append(ops, accessOp(bob, 7, testGuild, "staff", staffOnly), botOp(bob, 8, testGuild, cF, true)))
	if st.held("staff") || st.CanSee("staff", aF) || !st.CanSee("staff", bF) || !st.Bots[cF] || len(st.HeldBots) != 0 {
		t.Fatal("the re-signed record did not replace the held one")
	}
	// Opening it in the new reign opens it.
	open := ChanACL{View: AccessRule{Mode: accessOpen}, Send: AccessRule{Mode: accessOpen}}
	if st = replayIn(alice, append(ops, accessOp(bob, 7, testGuild, "staff", open))); st.ChannelRestricted("staff") || !st.CanSee("staff", cF) {
		t.Fatal("the new owner could not open a held channel")
	}
	// A transfer back is a cut too: bob's records are held under alice.
	st = replayIn(alice, append(ops, accessOp(bob, 7, testGuild, "staff", staffOnly), signOp(bob, govOp{Seq: 9, Type: "transfer_owner", Target: aF})))
	if !st.held("staff") || st.CanSee("staff", bF) || !st.CanSee("staff", aF) {
		t.Fatal("a second handover did not hold the reign before it")
	}
	if len(st.handovers) != 2 {
		t.Fatalf("handovers %d, want 2", len(st.handovers))
	}
}

// Third review L1: a guild whose owner its group id does not pin honours no
// access op. L2: while the owner is unverified, a channel any access op
// names reads closed, never open.
func TestReview3LegacyAndUnverified(t *testing.T) {
	w := newWorld(t, 3)
	alice := w.ids[0]
	m := w.fps[1]
	deny := ChanACL{View: AccessRule{Mode: accessDeny, DenyPeople: []string{m}}, Send: AccessRule{Mode: accessOpen}}
	open := ChanACL{View: AccessRule{Mode: accessOpen}, Send: AccessRule{Mode: accessOpen}}
	ops := []govOp{accessOp(alice, 1, testGuild, "c", deny), botOp(alice, 2, testGuild, m, true), accessOp(w.ids[2], 3, testGuild, "d", open)}
	st, _ := replayGuildFold(testGuild, false, alice.PublicKey(), ops, false, govOp.verifySig)
	if st.ChannelRestricted("c") || st.IsBot(m) || !st.CanSee("c", m) {
		t.Fatal("a legacy guild honoured an access op")
	}
	st, _ = replayGuildFold(testGuild, true, nil, ops, false, govOp.verifySig)
	for _, c := range []string{"c", "d"} {
		if !st.ChannelRestricted(c) || st.CanSee(c, m) || st.CanSee(c, w.fps[0]) {
			t.Fatalf("channel %s reads open while the owner is unverified", c)
		}
	}
	if st.ChannelRestricted("e") {
		t.Fatal("a channel no op names was closed")
	}
	if accessFoldable(&domain.Guild{GroupID: make([]byte, domain.LegacyGroupIDLen)}) {
		t.Fatal("a legacy group id counted as founder-pinned")
	}
}

// Third review O2 end to end: once a device has folded a handover, a
// backdated handover by the same signer is refused by every path, sync
// included, and the guild says so. The pin outlives a restart of the fold.
func TestReview3BackdatedTransferRefused(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, bot, guildID, ch := restrictedTrio(t, ctx)
	mF, bF := member.id.Fingerprint(), bot.id.Fingerprint()
	if err := owner.TransferOwnership(guildID, mF); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, func() bool { return member.effectiveOwner(guildID) == mF }, "the member never became owner")
	// The new owner signs the old reign's record again by itself.
	waitUntil(t, 20*time.Second, func() bool {
		member.mu.RLock()
		defer member.mu.RUnlock()
		st := member.govState[guildID]
		return !st.held(ch) && st.ChannelRestricted(ch) && len(st.HeldBots) == 0 && st.Bots[bF]
	}, "the new owner never re-signed the held record and mark")
	waitUntil(t, 10*time.Second, func() bool {
		return owner.channelRestricted(guildID, ch) && owner.canSeeChannel(guildID, ch, owner.id.Fingerprint())
	}, "the former owner never saw the re-signed record")

	// Caught up: the handover each holds is pinned now (review F1).
	member.markGovCaughtUp(guildID)
	bot.markGovCaughtUp(guildID)
	var pin govOp
	owner.mu.RLock()
	for _, o := range owner.govOps[guildID] {
		if o.Type == "transfer_owner" {
			pin = o
		}
	}
	owner.mu.RUnlock()
	back := govOp{Seq: pin.Seq - 1, Type: "transfer_owner", Target: bF, Time: pin.Time - 1}
	back.Signer = owner.id.PublicKey()
	back.Sig = owner.id.Sign(back.signingBytes())
	heir := govOp{Seq: pin.Seq - 1, Type: "set_heir", Target: bF, Time: pin.Time - 2}
	heir.Signer = owner.id.PublicKey()
	heir.Sig = owner.id.Sign(heir.signingBytes())
	for _, s := range []*Service{member, bot} {
		if n := s.ingestGovOps(guildID, []govOp{back, heir}, false); n != 0 {
			t.Fatalf("a backdated handover was taken by sync (%d ops)", n)
		}
		if s.effectiveOwner(guildID) != mF {
			t.Fatal("the backdated handover moved the guild")
		}
		if s.OwnerConflict(guildID) == 0 {
			t.Fatal("the refusal was not recorded")
		}
		// Review F2: the same refused ops again, as the next sync brings
		// them, raise nothing more.
		s.mu.RLock()
		before := s.ownerConflictN
		s.mu.RUnlock()
		s.ingestGovOps(guildID, []govOp{back, heir}, false)
		s.mu.RLock()
		after := s.ownerConflictN
		s.mu.RUnlock()
		if after != before {
			t.Fatal("a refusal already reported was reported again")
		}
	}
	// Review G1: the refusal holds access closed on that device, to everyone,
	// until the user resolves it.
	if !member.accessDisputed(guildID) || member.canSeeChannel(guildID, ch, mF) || !member.channelRestricted(guildID, ch) {
		t.Fatal("a refused rewrite left access followed")
	}
	if err := member.SetChannelAccess(guildID, ch, ChanACL{View: AccessRule{Mode: accessOpen}, Send: AccessRule{Mode: accessOpen}}); err == nil {
		t.Fatal("access changed while disputed")
	}
	if err := bot.ResolveOwnerConflict(guildID, false); err != nil {
		t.Fatal(err)
	}
	bot.mu.RLock()
	dropped := len(bot.ownerPins[guildID]) == 0 && !bot.govCaughtUp[guildID]
	bot.mu.RUnlock()
	if !dropped || bot.OwnerConflict(guildID) != 0 {
		t.Fatal("asking again did not drop the pins")
	}
	pins, err := member.store.OwnerPins()
	if err != nil || len(pins) == 0 {
		t.Fatalf("no pin stored (%v)", err)
	}
	// From the store, as after a restart.
	member.mu.Lock()
	member.ownerPins = nil
	refused := member.rewritesPinLocked(guildID, back)
	member.mu.Unlock()
	if !refused {
		t.Fatal("the stored pin did not refuse the backdated handover")
	}
	if err := member.ResolveOwnerConflict(guildID, true); err != nil {
		t.Fatal(err)
	}
	if member.accessDisputed(guildID) || !member.canSeeChannel(guildID, ch, mF) || member.OwnerConflict(guildID) != 0 {
		t.Fatal("keeping the known owner did not restore access")
	}
}

// Third review L4: a grant's unfolded head for R holds back R's threads too.
// L5: a minter distrusted for an expired head is waited for again later.
func TestReview3HeadsHoldThreads(t *testing.T) {
	w := newWorld(t, 2)
	owner := w.ids[0]
	r := ChanACL{View: AccessRule{Mode: accessOnly, AllowPeople: []string{w.fps[1]}}, Send: AccessRule{Mode: accessOpen}}
	st := replayIn(owner, []govOp{accessOp(owner, 1, testGuild, "R", r)})
	s := &Service{
		govState:        map[string]GuildState{testGuild: st},
		guilds:          map[string]*domain.Guild{testGuild: {ID: testGuild}},
		ownerUnverified: map[string]bool{},
		govHashes:       map[string]map[string]bool{},
	}
	th := domain.NewThreadID("R")
	s.noteHead(testGuild, "R", "minter", "unfolded")
	if s.headsClear(testGuild, th) {
		t.Fatal("a pending head for R did not hold back R's thread")
	}
	if !s.headsClear(testGuild, "other") {
		t.Fatal("a pending head for R held back another channel")
	}
	s.mu.Lock()
	p := s.headsPending[testGuild]["minter"]
	p.until = time.Now().Add(-time.Second)
	s.headsPending[testGuild]["minter"] = p
	s.mu.Unlock()
	if !s.headsClear(testGuild, th) {
		t.Fatal("an expired head still held back")
	}
	s.noteHead(testGuild, "R", "minter", "again")
	if len(s.headsPending[testGuild]) != 0 {
		t.Fatal("a distrusted minter was waited for")
	}
	s.headsDistrust[testGuild]["minter"] = time.Now().Add(-time.Second)
	s.noteHead(testGuild, "R", "minter", "again")
	if len(s.headsPending[testGuild]) != 1 {
		t.Fatal("distrust never decayed")
	}
}

// Re-delivering ops already held, as every full-log sync does, is not a
// rewrite and raises no conflict.
func TestReview3ResyncNoConflict(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, _, guildID, _ := restrictedTrio(t, ctx)
	if err := owner.TransferOwnership(guildID, member.id.Fingerprint()); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, func() bool { return member.effectiveOwner(guildID) == member.id.Fingerprint() }, "the member never became owner")
	owner.mu.RLock()
	ops := append([]govOp(nil), owner.govOps[guildID]...)
	owner.mu.RUnlock()
	member.ingestGovOps(guildID, ops, false)
	if member.OwnerConflict(guildID) != 0 {
		t.Fatal("a resync of held ops raised a conflict")
	}
}
