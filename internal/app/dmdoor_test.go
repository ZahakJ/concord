package app

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A link DM's code dialled at the owner's other device: that device holds no
// record of the link, and used to admit whoever came. Now it refuses, before
// and after the code is redeemed at the device that made it.
func TestDMDoorSiblingRefusesDirectDialer(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := testRendezvous(t, ctx)
	desk, phone, _, _ := linkedPair(t, ctx, t.TempDir(), t.TempDir(), boot)
	first := startServiceOn(t, ctx, t.TempDir(), boot)
	second := startServiceOn(t, ctx, t.TempDir(), boot)

	code, gid, err := desk.newDMInvite()
	if err != nil {
		t.Fatal(err)
	}
	// The phone takes the DM as the account's own device does.
	if err := joinPast(t, phone, code); err != nil {
		t.Fatalf("phone joins its own account's DM: %v", err)
	}
	waitUntil(t, 30*time.Second, func() bool { return tracked(phone, gid) }, "the phone never held the DM")

	// A code naming the phone, as a modified client would build it.
	atPhone, err := phone.InviteCode(gid)
	if err != nil {
		t.Fatal(err)
	}
	if err := joinPast(t, second, atPhone); err == nil || !strings.Contains(err.Error(), linkDMUsedRefusal) {
		t.Fatalf("stranger at the sibling device before the claim: err = %v, want %q", err, linkDMUsedRefusal)
	}

	// The honest redemption, at the device that made the link.
	if err := joinPast(t, first, code); err != nil {
		t.Fatalf("first redeemer: %v", err)
	}
	waitSeated(t, desk, gid, first)

	// After the claim the sibling still refuses a third account, and the
	// seated one passes there.
	if err := joinPast(t, second, atPhone); err == nil {
		t.Fatal("stranger at the sibling device after the claim was admitted")
	}
	if r, _ := phone.dmDoorRefusal(gid, first.Fingerprint()); r != "" {
		t.Fatalf("the seated account is refused at the sibling: %q", r)
	}
}

// joinPast redeems code, retrying while the inviter is still catching up on
// a join just before (that refusal is not the one under test).
func joinPast(t *testing.T, s *Service, code string) error {
	t.Helper()
	var err error
	// The door holds a newcomer until the owner's device has synced once, at
	// most doorHoldMax after it started; on a slow machine that sync can take
	// the whole of it, so wait out the hold, not a guess shorter than it.
	for end := time.Now().Add(doorHoldMax + 15*time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if _, err = s.JoinViaInvite(code); err == nil || !strings.Contains(err.Error(), "catching up") {
			return err
		}
	}
	t.Logf("still catching up after the hold: %v", err)
	return err
}

// waitSeated waits until s's tree seats every one of whom.
func waitSeated(t *testing.T, s *Service, gid string, whom ...*Service) {
	t.Helper()
	waitUntil(t, 60*time.Second, func() bool {
		for _, w := range whom {
			if !s.guildHasMember(gid, w.Fingerprint()) {
				return false
			}
		}
		return true
	}, "not every account was seated")
}

// resetDoor puts a device back to the state a build before the door left: no
// door version, and the given DM without its link record or open mark.
func resetDoor(s *Service, gid string) {
	s.dmInviteMu.Lock()
	delete(s.linkDMs, gid)
	delete(s.openDMs, gid)
	s.dmDoor, s.dmDoorTries, s.dmDoorLeft = 0, 0, nil
	s.dmInviteMu.Unlock()
}

// The carry-over at upgrade. An unredeemed link DM from before records
// existed is recognised on the device that founded it and admits one account;
// a one-to-one already in use admits nobody new; a group DM keeps admitting
// whoever holds its code; a sibling device recognises no old link DM.
func TestDMDoorMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping networked integration test in -short mode")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := testRendezvous(t, ctx)
	desk, phone, _, _ := linkedPair(t, ctx, t.TempDir(), t.TempDir(), boot)
	a := startServiceOn(t, ctx, t.TempDir(), boot)
	b := startServiceOn(t, ctx, t.TempDir(), boot)
	c := startServiceOn(t, ctx, t.TempDir(), boot)

	// An old, unredeemed link DM, held by both devices.
	oldCode, oldID, err := desk.newDMInvite()
	if err != nil {
		t.Fatal(err)
	}
	// The door's hold for a freshly started device with a sibling (door.go
	// ownerDeviceBehind) is not under test here.
	desk.noteGovSynced(oldID)
	if err := joinPast(t, phone, oldCode); err != nil {
		t.Fatalf("phone joins: %v", err)
	}
	// A one-to-one already used by a.
	usedCode, usedID, err := desk.newDMInvite()
	if err != nil {
		t.Fatal(err)
	}
	// The door's hold for a freshly started device with a sibling (door.go
	// ownerDeviceBehind) is not under test here.
	desk.noteGovSynced(usedID)
	if err := joinPast(t, a, usedCode); err != nil {
		t.Fatalf("a joins the used DM: %v", err)
	}
	waitSeated(t, desk, usedID, a)
	// A group DM shared with a code before the upgrade: a and b are in.
	groupCode, groupID, err := desk.newDMInvite()
	if err != nil {
		t.Fatal(err)
	}
	// The door's hold for a freshly started device with a sibling (door.go
	// ownerDeviceBehind) is not under test here.
	desk.noteGovSynced(groupID)
	desk.openLinkDM(groupID)
	for _, s := range []*Service{a, b} {
		if err := joinPast(t, s, groupCode); err != nil {
			t.Fatalf("group DM join: %v", err)
		}
	}
	waitSeated(t, desk, groupID, a, b)

	for _, gid := range []string{oldID, usedID, groupID} {
		resetDoor(desk, gid)
		resetDoor(phone, gid)
	}
	desk.migrateDMDoor()
	phone.migrateDMDoor()

	desk.dmInviteMu.Lock()
	claim, oldLink := desk.linkDMs[oldID]
	_, usedLink := desk.linkDMs[usedID]
	groupOpen := desk.openDMs[groupID]
	door := desk.dmDoor
	desk.dmInviteMu.Unlock()
	if !oldLink || claim != "" {
		t.Fatalf("old link DM on the founding device: record %v claim %q, want an unclaimed record", oldLink, claim)
	}
	if usedLink {
		t.Fatal("a used one-to-one was recorded as a link DM")
	}
	if !groupOpen {
		t.Fatal("a group DM shared before the upgrade was not kept open")
	}
	if door != dmDoorVersion {
		t.Fatalf("door version %d, want %d", door, dmDoorVersion)
	}
	phone.dmInviteMu.Lock()
	_, phoneOld := phone.linkDMs[oldID]
	phone.dmInviteMu.Unlock()
	if phoneOld {
		t.Fatal("the sibling device recorded the old link DM as its own")
	}

	// What each door now says to c, a newcomer.
	if r, _ := phone.dmDoorRefusal(oldID, c.Fingerprint()); r == "" {
		t.Fatal("the sibling admits a newcomer to the old link DM")
	}
	if r, _ := desk.dmDoorRefusal(usedID, c.Fingerprint()); r == "" {
		t.Fatal("the used one-to-one admits a newcomer")
	}
	if r, _ := desk.dmDoorRefusal(groupID, c.Fingerprint()); r != "" {
		t.Fatalf("the shared group DM refuses a newcomer: %q", r)
	}
	if err := joinPast(t, c, oldCode); err != nil {
		t.Fatalf("the old link DM's code at its founder: %v", err)
	}
	waitSeated(t, desk, oldID, c)
	if r, _ := desk.dmDoorRefusal(oldID, b.Fingerprint()); r == "" {
		t.Fatal("the old link DM admits a second account")
	}

	// The migration runs once: a later restart does not re-derive anything.
	resetDoor(desk, groupID)
	desk.dmInviteMu.Lock()
	desk.dmDoor = dmDoorVersion
	desk.dmInviteMu.Unlock()
	desk.migrateDMDoor()
	desk.dmInviteMu.Lock()
	again := desk.openDMs[groupID]
	desk.dmInviteMu.Unlock()
	if again {
		t.Fatal("the migration ran a second time")
	}
}
