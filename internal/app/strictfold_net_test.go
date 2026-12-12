package app

import (
	"context"
	"testing"
	"time"
)

func hasSealOf(s *Service, guildID, target string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, o := range s.govOps[guildID] {
		if o.Type == "seal" && o.Target == target {
			return true
		}
	}
	return false
}

// Adversarial test 4. The owner gives an admin manage-guild, restricts a
// channel to Staff, then demotes the admin; the owner's node seals him as it
// publishes the demotion. The ex-admin then signs a channel_access op and a
// role_assign dated inside his old tenure and serves them over the sync path,
// to an established member and to one that joins afterwards. Neither lets him
// or his friend in.
func TestSealedExAdminCannotBackdateIn(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, ch := guildOf(t, ctx, 4)
	owner, ex, friend, member := svcs[0], svcs[1], svcs[2], svcs[3]
	exFpr, friendFpr, memberFpr := ex.id.Fingerprint(), friend.id.Fingerprint(), member.id.Fingerprint()

	admin, err := owner.UpsertRole(guildID, "", "Admin", "#fff", PermManageGuild|PermManageRoles, 30)
	if err != nil {
		t.Fatal(err)
	}
	staff, err := owner.UpsertRole(guildID, "", "Staff", "#0f0", 0, 5)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.AssignRole(guildID, exFpr, admin, true); err != nil {
		t.Fatal(err)
	}
	if err := owner.AssignRole(guildID, memberFpr, staff, true); err != nil {
		t.Fatal(err)
	}
	only := ChanACL{View: AccessRule{Mode: accessOnly, AllowRoles: []string{staff}}, Send: AccessRule{Mode: accessOpen}}
	if err := owner.SetChannelAccess(guildID, ch, only); err != nil {
		t.Fatal(err)
	}
	// The admin's tenure: one real op he signs while he holds the role.
	waitUntil(t, 20*time.Second, func() bool { return ex.hasPerm(guildID, PermManageGuild) }, "admin never saw his role")
	tenureSeq := owner.nextGovSeq(guildID) - 1 // the access op's Seq: he held the role then
	if err := owner.AssignRole(guildID, exFpr, admin, false); err != nil {
		t.Fatal(err)
	}
	if !hasSealOf(owner, guildID, exFpr) {
		t.Fatal("the owner's node did not seal the admin it demoted")
	}

	// The ex-admin's modified client: two ops dated inside his tenure.
	letIn := ChanACL{View: AccessRule{Mode: accessOnly, AllowRoles: []string{staff}, AllowPeople: []string{exFpr}}, Send: AccessRule{Mode: accessOpen}}.normalize()
	back1 := signOp(ex.id, govOp{Seq: tenureSeq, Type: "channel_access", ChannelID: ch, Name: letIn.encode(), Color: guildBinding(guildID)})
	back2 := signOp(ex.id, govOp{Seq: tenureSeq, Type: "role_assign", RoleID: staff, Target: friendFpr, Add: true})
	back1.Time, back2.Time = time.Now().UnixNano(), time.Now().UnixNano()+1
	back1.Sig, back2.Sig = ex.id.Sign(back1.signingBytes()), ex.id.Sign(back2.signingBytes())

	// Served over sync (live=false) to the established member.
	waitUntil(t, 20*time.Second, func() bool { return hasSealOf(member, guildID, exFpr) }, "the seal never reached the member")
	for _, s := range []*Service{member, owner} {
		s.ingestGovOps(guildID, []govOp{back1, back2}, false)
		for _, who := range []string{exFpr, friendFpr} {
			if s.canSeeChannel(guildID, ch, who) {
				t.Fatalf("established node lets %s in after backdating", who)
			}
		}
	}
	if !member.canSeeChannel(guildID, ch, memberFpr) {
		t.Fatal("staff member lost access")
	}

	// A member who joins now receives the whole log, attack included, from an
	// established node.
	code, err := owner.InviteCode(guildID)
	if err != nil {
		t.Fatal(err)
	}
	fresh := startService(t, ctx)
	if _, err := fresh.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	mustSync(t, fresh, guildID, owner)
	waitUntil(t, 30*time.Second, func() bool { return hasSealOf(fresh, guildID, exFpr) }, "fresh node never got the seal")
	fresh.mu.RLock()
	held := 0
	for _, o := range fresh.govOps[guildID] {
		if o.hash() == back1.hash() || o.hash() == back2.hash() {
			held++
		}
	}
	fresh.mu.RUnlock()
	if held != 2 {
		t.Fatalf("fresh node holds %d of the 2 backdated ops; the test did not deliver the attack", held)
	}
	for _, who := range []string{exFpr, friendFpr} {
		if fresh.canSeeChannel(guildID, ch, who) {
			t.Fatalf("freshly joined node lets %s in after backdating", who)
		}
	}
	// The attack is real: the normal fold, which roles and bans still use, takes
	// both ops. Only the strict fold stands between him and the channel key.
	if norm := fresh.GovState(guildID); !norm.CanSee(ch, exFpr) || !norm.CanSee(ch, friendFpr) {
		for _, o := range canonicalOps(fresh.govOps[guildID]) {
			t.Logf("seq=%d t=%d type=%s signer=%.4s target=%.4s", o.Seq, o.Time, o.Type, o.signerFpr(), o.Target)
		}
		t.Fatal("the backdated ops did not fool the normal fold; the test proves nothing")
	}
}

// A reduction made by a node that does not seal (an older build, simulated by
// ingesting the owner's op without going through issueGovOp) is sealed by
// another node with authority after its delay.
func TestUnsealedReductionGetsSealed(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	withChanAccess(t)
	prevO, prevD, prevJ := sealDelayOwner, sealDelayOther, sealJitter
	sealDelayOwner, sealDelayOther, sealJitter = 200*time.Millisecond, 300*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { sealDelayOwner, sealDelayOther, sealJitter = prevO, prevD, prevJ })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, ch := guildOf(t, ctx, 3)
	owner, admin, mod := svcs[0], svcs[1], svcs[2]
	modFpr := mod.id.Fingerprint()
	top, _ := owner.UpsertRole(guildID, "", "Admin", "#fff", PermManageGuild|PermManageRoles|PermManageMembers, 30)
	low, _ := owner.UpsertRole(guildID, "", "Mod", "#ccc", PermManageMembers, 10)
	_ = owner.AssignRole(guildID, admin.id.Fingerprint(), top, true)
	_ = owner.AssignRole(guildID, modFpr, low, true)
	_ = owner.SetChannelAccess(guildID, ch, ChanACL{View: AccessRule{Mode: accessDeny, Bots: true}, Send: AccessRule{Mode: accessOpen}})
	waitUntil(t, 20*time.Second, func() bool { return admin.hasPerm(guildID, PermManageRoles) }, "admin never got the role")

	// The "old build" demotion: signed by the owner, delivered without a seal.
	old := signOp(owner.id, govOp{Seq: owner.nextGovSeq(guildID), Type: "role_assign", RoleID: low, Target: modFpr, Add: false})
	old.Time = time.Now().UnixNano()
	old.Sig = owner.id.Sign(old.signingBytes())
	admin.ingestGovOp(guildID, old, true)
	waitUntil(t, 10*time.Second, func() bool { return hasSealOf(admin, guildID, modFpr) }, "nobody sealed the demoted moderator")
}
