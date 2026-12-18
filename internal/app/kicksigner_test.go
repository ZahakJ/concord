package app

import (
	"context"
	"testing"
	"time"
)

// forgeAs signs an op as m and hands it to to's live ingest, numbered after
// everything to holds: a removed member's client refuses to issue, so the
// attack is a hand-signed op relayed by anyone.
func forgeAs(m, to *Service, gid string, o govOp) bool {
	o.Seq = to.nextGovSeq(gid)
	o.Signer = m.id.PublicKey()
	o.Time = time.Now().UnixNano()
	o.Sig = m.id.Sign(o.signingBytes())
	return to.ingestGovOp(gid, o, true)
}

// A kick signed by a moderator without manage-roles leaves the member's roles
// in the log, and a kicked holder of manage-members could then readmit
// themselves. The owner's device signs the removals the kicker could not, so
// the self-readmit that follows has no authority behind it.
func TestOwnerStripsRolesAKickLeft(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, gid, _ := guildOf(t, ctx, 3)
	owner, mod, x := svcs[0], svcs[1], svcs[2]
	modFpr, xFpr := mod.id.Fingerprint(), x.id.Fingerprint()

	doorman, err := owner.UpsertRole(gid, "", "Doorman", "#5865f2", PermManageMembers, 5)
	if err != nil {
		t.Fatal(err)
	}
	warden, err := owner.UpsertRole(gid, "", "Warden", "#e91e63", PermManageMembers|PermMuteMembers, 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.AssignRole(gid, modFpr, doorman, true); err != nil {
		t.Fatal(err)
	}
	if err := owner.AssignRole(gid, xFpr, warden, true); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool {
		return mod.hasPerm(gid, PermManageMembers) && len(mod.MemberRoleIDs(gid, xFpr)) == 1
	}, "the roles never reached the moderator")

	if err := mod.KickMember(gid, xFpr, "out"); err != nil {
		t.Fatalf("KickMember: %v", err)
	}
	waitUntil(t, 30*time.Second, func() bool {
		return owner.isRemoved(gid, xFpr) && len(owner.MemberRoleIDs(gid, xFpr)) == 0
	}, "the owner's device never stripped the kicked member's role")

	// The removals are the owner's signature, not the kicker's.
	var strips int
	owner.mu.RLock()
	for _, o := range owner.govOps[gid] {
		if o.Type == "role_assign" && !o.Add && o.Target == xFpr {
			if o.signerFpr() != owner.id.Fingerprint() {
				owner.mu.RUnlock()
				t.Fatalf("a removal was signed by %s, not the owner", o.signerFpr())
			}
			strips++
		}
	}
	owner.mu.RUnlock()
	if strips == 0 {
		t.Fatal("no removal in the log")
	}

	// And the kicked member's readmit of themselves changes nothing.
	forgeAs(x, owner, gid, govOp{Type: "readmit", Target: xFpr})
	if !owner.isRemoved(gid, xFpr) {
		t.Fatal("the kicked member readmitted themselves")
	}
	// It reaches the moderator's fold the same way.
	waitUntil(t, 30*time.Second, func() bool { return len(mod.MemberRoleIDs(gid, xFpr)) == 0 },
		"the owner's removals never reached the moderator")
}

// The owner's own kick revokes first: the role removals and the heir
// revocation sit before the remove_member in the order, so there is no place
// after the kick where the member is out and still holds anything to sign
// with. Their readmit of themselves and their claim both fold to nothing.
func TestKickRevokesBeforeItKicks(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, gid, _ := guildOf(t, ctx, 2)
	owner, x := svcs[0], svcs[1]
	xFpr := x.id.Fingerprint()

	warden, err := owner.UpsertRole(gid, "", "Warden", "#e91e63", PermManageMembers|PermManageRoles, 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.AssignRole(gid, xFpr, warden, true); err != nil {
		t.Fatal(err)
	}
	if err := owner.SetHeir(gid, xFpr); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return x.GuildHeir(gid) == xFpr && x.hasPerm(gid, PermManageMembers) },
		"the role and the designation never reached the member")

	if err := owner.KickMember(gid, xFpr, ""); err != nil {
		t.Fatalf("KickMember: %v", err)
	}
	owner.mu.RLock()
	ordered := canonicalOps(owner.govOps[gid])
	owner.mu.RUnlock()
	kickAt, stripAt, heirAt := -1, -1, -1
	for i, o := range ordered {
		switch {
		case o.Type == "remove_member" && o.Target == xFpr:
			kickAt = i
		case o.Type == "role_assign" && !o.Add && o.Target == xFpr:
			stripAt = i
		case o.Type == "set_heir" && o.Target == "":
			heirAt = i
		}
	}
	if kickAt < 0 || stripAt < 0 || heirAt < 0 {
		t.Fatalf("missing ops: kick %d strip %d heir %d", kickAt, stripAt, heirAt)
	}
	if stripAt > kickAt || heirAt > kickAt {
		t.Fatalf("revocations after the kick: kick %d strip %d heir %d", kickAt, stripAt, heirAt)
	}
	if owner.GuildHeir(gid) != "" || len(owner.MemberRoleIDs(gid, xFpr)) != 0 {
		t.Fatal("the kicked member kept the designation or a role")
	}

	// The claim is checked in the fold, not only at ingest, which drops it
	// because the member has left the group: replay the log with it added.
	claim := govOp{Type: "claim_heir", Seq: owner.nextGovSeq(gid), Signer: x.id.PublicKey(), Time: time.Now().UnixNano()}
	claim.Sig = x.id.Sign(claim.signingBytes())
	owner.mu.RLock()
	withClaim := append(append([]govOp(nil), owner.govOps[gid]...), claim)
	anchor := owner.foldAnchorLocked(owner.guilds[gid])
	owner.mu.RUnlock()
	st, verdicts := replayGuildOpsIn(gid, anchor, withClaim, true, govOp.verifySig)
	if verdicts[claim.hash()].Applied || st.Owner() != owner.id.Fingerprint() {
		t.Fatal("the kicked heir's claim folded")
	}
	forgeAs(x, owner, gid, govOp{Type: "readmit", Target: xFpr})
	forgeAs(x, owner, gid, govOp{Type: "role_assign", Target: xFpr, RoleID: warden, Add: true})
	if !owner.isRemoved(gid, xFpr) {
		t.Fatal("the kicked member readmitted themselves")
	}
	if owner.effectiveOwner(gid) != owner.id.Fingerprint() {
		t.Fatal("the kicked heir took the guild")
	}
	if len(owner.MemberRoleIDs(gid, xFpr)) != 0 {
		t.Fatal("the kicked member gave themselves their role back")
	}
}

// A moderator cannot revoke the heir; the owner's device does, when it takes
// in their kick of the heir.
func TestOwnerRevokesAKickedHeir(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, gid, _ := guildOf(t, ctx, 3)
	owner, mod, x := svcs[0], svcs[1], svcs[2]
	modFpr, xFpr := mod.id.Fingerprint(), x.id.Fingerprint()

	doorman, err := owner.UpsertRole(gid, "", "Doorman", "#5865f2", PermManageMembers, 5)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.AssignRole(gid, modFpr, doorman, true); err != nil {
		t.Fatal(err)
	}
	if err := owner.SetHeir(gid, xFpr); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return mod.hasPerm(gid, PermManageMembers) && mod.GuildHeir(gid) == xFpr },
		"the role and the designation never reached the moderator")
	if err := mod.KickMember(gid, xFpr, ""); err != nil {
		t.Fatalf("KickMember: %v", err)
	}
	waitUntil(t, 30*time.Second, func() bool { return owner.isRemoved(gid, xFpr) && owner.GuildHeir(gid) == "" },
		"the owner's device never revoked the kicked heir")
	waitUntil(t, 30*time.Second, func() bool { return mod.GuildHeir(gid) == "" },
		"the revocation never reached the moderator")
}

// The fold has no rank check, so a patched client can kick a senior member.
// The owner's device must not then strip the senior with its own signature.
func TestOwnerDoesNotStripForAJuniorsKick(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, gid, _ := guildOf(t, ctx, 3)
	owner, junior, admin := svcs[0], svcs[1], svcs[2]
	jFpr, aFpr := junior.id.Fingerprint(), admin.id.Fingerprint()
	low, _ := owner.UpsertRole(gid, "", "Doorman", "#5865f2", PermManageMembers, 3)
	high, _ := owner.UpsertRole(gid, "", "Admin", "#e91e63", PermManageMembers|PermManageRoles, 6)
	if err := owner.AssignRole(gid, jFpr, low, true); err != nil {
		t.Fatal(err)
	}
	if err := owner.AssignRole(gid, aFpr, high, true); err != nil {
		t.Fatal(err)
	}
	forgeAs(junior, owner, gid, govOp{Type: "remove_member", Target: aFpr, Color: guildBinding(gid)})
	if !owner.isRemoved(gid, aFpr) {
		t.Fatal("the forged kick did not fold; the test proves nothing")
	}
	time.Sleep(3 * time.Second)
	if len(owner.MemberRoleIDs(gid, aFpr)) != 1 {
		t.Fatal("the owner's device stripped a senior member on a junior's kick")
	}
}
