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
