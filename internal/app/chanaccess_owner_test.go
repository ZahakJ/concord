package app

import (
	"testing"
)

// The access ops count only when the current owner signed them. These replace
// the seal tests: what seals tried to stop (an ex-admin backdating an access
// change) cannot happen when only the owner's key can make one.

var ownerOnlyStaff = ChanACL{View: AccessRule{Mode: accessOnly, AllowRoles: []string{"r_staff"}}, Send: AccessRule{Mode: accessOpen}}

// An admin with Manage Guild, live or backdated, changes nothing; nor does
// a moderator's bot mark. The owner's own ops apply.
func TestAccessOpsOwnerOnly(t *testing.T) {
	w := newWorld(t, 4)
	owner, admin := w.ids[0], w.ids[1]
	adminF, other := w.fps[1], w.fps[2]
	ops := append(baseRoles(w), assignRole(owner, 2, adminF, "r_admin", true), accessOp(owner, 3, testGuild, "staff", ownerOnlyStaff))
	letMeIn := ChanACL{View: AccessRule{Mode: accessOnly, AllowRoles: []string{"r_staff"}, AllowPeople: []string{adminF}}, Send: AccessRule{Mode: accessOpen}}
	for name, extra := range map[string][]govOp{
		"live":      {accessOp(admin, 20, testGuild, "staff", letMeIn)},
		"backdated": {accessOp(admin, 1, testGuild, "staff", letMeIn)},
		"after demotion, backdated": {
			assignRole(owner, 10, adminF, "r_admin", false),
			accessOp(admin, 2, testGuild, "staff", letMeIn),
		},
	} {
		st := replayIn(owner, append(append([]govOp(nil), ops...), extra...))
		if st.CanSee("staff", adminF) {
			t.Errorf("%s: an admin's channel_access let them in", name)
		}
	}
	st := replayIn(owner, append(append([]govOp(nil), ops...), botOp(admin, 20, testGuild, other, true)))
	if st.IsBot(other) || st.BotDecided[other] {
		t.Error("a moderator's bot_mark counted")
	}
	st = replayIn(owner, append(append([]govOp(nil), ops...), botOp(owner, 20, testGuild, other, true)))
	if !st.IsBot(other) {
		t.Error("the owner's bot_mark did not count")
	}
}

// The owner is the current one: after a transfer the new owner's access ops
// count and the old owner's later ones do not.
func TestAccessOpsFollowTransfer(t *testing.T) {
	w := newWorld(t, 3)
	alice, bob := w.ids[0], w.ids[1]
	m := w.fps[2]
	deny := ChanACL{View: AccessRule{Mode: accessDeny, DenyPeople: []string{m}}, Send: AccessRule{Mode: accessOpen}}
	transfer := signOp(alice, govOp{Seq: 5, Type: "transfer_owner", Target: w.fps[1]})
	st := replayIn(alice, []govOp{transfer, accessOp(alice, 6, testGuild, "c", deny)})
	if st.ChannelRestricted("c") {
		t.Error("the former owner's channel_access counted after the transfer")
	}
	st = replayIn(alice, []govOp{transfer, accessOp(bob, 6, testGuild, "c", deny)})
	if !st.ChannelRestricted("c") || st.CanSee("c", m) {
		t.Error("the new owner's channel_access did not count")
	}
}

// Second review N1, N2: nothing an ex-admin signs, however many demotions
// came before and whoever retired whom, opens a channel to them.
func TestSecReview2ExAdminCannotOpen(t *testing.T) {
	w := newWorld(t, 30)
	owner, ex := w.ids[0], w.ids[1]
	exF := w.fps[1]
	ops := append(baseRoles(w), assignRole(owner, 2, exF, "r_admin", true), accessOp(owner, 3, testGuild, "staff", ownerOnlyStaff))
	seq := uint64(10)
	for i := 2; i < 18; i++ {
		ops = append(ops, assignRole(owner, seq, w.fps[i], "r_mod", true), assignRole(owner, seq+1, w.fps[i], "r_mod", false))
		seq += 2
	}
	ops = append(ops, assignRole(owner, seq, exF, "r_admin", false))
	grab := ChanACL{View: AccessRule{Mode: accessOnly, AllowRoles: []string{"r_staff"}, AllowPeople: []string{exF}}, Send: AccessRule{Mode: accessOpen}}
	for _, o := range []govOp{accessOp(ex, 5, testGuild, "staff", grab), accessOp(ex, seq+5, testGuild, "staff", grab)} {
		if st := replayIn(owner, append(append([]govOp(nil), ops...), o)); st.CanSee("staff", exF) {
			t.Fatalf("an ex-admin's channel_access (Seq %d) let them in", o.Seq)
		}
	}
}

// Second review N5: a former moderator's junk channel_access on an open
// channel leaves it open for everyone (no fail-closed, so nothing to purge).
func TestSecReview2JunkAccessLeavesChannelOpen(t *testing.T) {
	w := newWorld(t, 4)
	owner, ex := w.ids[0], w.ids[1]
	exF, other := w.fps[1], w.fps[2]
	ops := append(baseRoles(w), upsertRole(owner, 1, "r_helper", "Helper", PermMuteMembers, 2),
		assignRole(owner, 2, exF, "r_helper", true), accessOp(owner, 3, testGuild, "staff", ownerOnlyStaff),
		assignRole(owner, 10, exF, "r_helper", false))
	for _, junk := range []govOp{
		signOp(ex, govOp{Seq: 5, Type: "channel_access", ChannelID: "general", Name: "not even a record"}),
		signOp(ex, govOp{Seq: 5, Type: "channel_access", ChannelID: "general", Name: "not even a record", Color: guildBinding(testGuild)}),
		accessOp(ex, 5, testGuild, "general", ChanACL{View: AccessRule{Mode: accessOnly}, Send: AccessRule{Mode: accessOpen}}),
	} {
		st := replayIn(owner, append(append([]govOp(nil), ops...), junk))
		if st.ChannelRestricted("general") || !st.CanSee("general", other) {
			t.Fatal("a non-owner's channel_access closed an open channel")
		}
	}
}
