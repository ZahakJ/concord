package app

import (
	"context"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
)

func boundBan(id *identity.Identity, seq uint64, typ, target, guild string) govOp {
	return signOp(id, govOp{Seq: seq, Type: typ, Target: target, Color: guildBinding(guild)})
}

// P6: a membership op signed for another guild does nothing here; one bound to
// this guild applies; an unbound one applies (an older build's), unless its
// signer already bound one here at a lower Seq.
func TestMembershipOpsGuildBound(t *testing.T) {
	w := newWorld(t, 4)
	owner, mod := w.ids[0], w.ids[1]
	setup := append(baseRoles(w), assignRole(owner, 2, w.fps[1], "r_mod", true))
	for _, typ := range []string{"ban", "remove_member"} {
		lifted := boundBan(mod, 5, typ, w.fps[2], "another-guild")
		if st := replayIn(owner, append(setup, lifted)); st.Removed[w.fps[2]] {
			t.Errorf("%s bound to another guild applied", typ)
		}
		if st := replayIn(owner, append(setup, boundBan(mod, 5, typ, w.fps[2], testGuild))); !st.Removed[w.fps[2]] {
			t.Errorf("%s bound to this guild did not apply", typ)
		}
		if st := replayIn(owner, append(setup, banOp(mod, 5, typ, w.fps[2]))); !st.Removed[w.fps[2]] {
			t.Errorf("an older build's unbound %s did not apply", typ)
		}
		// mod has bound one here at Seq 5; an unbound one at Seq 6 was not
		// signed by an older build, so it is a lift.
		ops := append(setup, boundBan(mod, 5, typ, w.fps[3], testGuild), banOp(mod, 6, typ, w.fps[2]))
		if st := replayIn(owner, ops); st.Removed[w.fps[2]] || !st.Removed[w.fps[3]] {
			t.Errorf("unbound %s after a bound one: removed %v", typ, st.Removed)
		}
		// ...but one from before (Seq 4) is its real history.
		ops = append(setup, banOp(mod, 4, typ, w.fps[2]), boundBan(mod, 5, typ, w.fps[3], testGuild))
		if st := replayIn(owner, ops); !st.Removed[w.fps[2]] {
			t.Errorf("unbound %s from before the upgrade was refused", typ)
		}
	}
	lifted := signOp(mod, govOp{Seq: 5, Type: "role_assign", Target: w.fps[2], RoleID: "r_staff", Add: true, Color: guildBinding("another-guild")})
	if st := replayIn(owner, append(setup, lifted)); len(st.MemberRoles[w.fps[2]]) != 0 {
		t.Error("role_assign bound to another guild applied")
	}
	// The strict fold refuses the same lift.
	if r := strictIn(owner, append(setup, boundBan(mod, 5, "ban", w.fps[2], "another-guild"))); r.st.Banned[w.fps[2]] {
		t.Error("the strict fold applied a ban bound to another guild")
	}
}

// Issued ops carry the binding, and a node folds them.
func TestIssuedMembershipOpsBound(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, _ := guildOf(t, ctx, 3)
	owner, member := svcs[0], svcs[1]
	if err := owner.KickMember(guildID, svcs[2].id.Fingerprint(), ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, func() bool {
		member.mu.RLock()
		defer member.mu.RUnlock()
		for _, o := range member.govOps[guildID] {
			if o.Type == "remove_member" {
				return o.Color == guildBinding(guildID)
			}
		}
		return false
	}, "member never folded a bound kick")
}
