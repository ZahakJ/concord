package app

import (
	"strings"
	"testing"
	"time"
)

// Regression tests from the first security review of channel access. Each
// started as a repro that passed while the hole was open.

// C2: a junior with Mute Members only, who outranks a retired admin, seals
// her with an empty list. Only the owner or a Manage Guild holder who outranks
// the target may seal, so the seal is ignored and the channel stays as the
// admin restricted it.
func TestReviewJuniorSealCannotOpenChannel(t *testing.T) {
	w := newWorld(t, 5)
	owner, admin, junior := w.ids[0], w.ids[1], w.ids[2]
	adminF, juniorF, outsider := w.fps[1], w.fps[2], w.fps[3]
	only := ChanACL{View: AccessRule{Mode: accessOnly, AllowRoles: []string{"r_staff"}}, Send: AccessRule{Mode: accessOpen}}
	ops := baseRoles(w)
	ops = append(ops, upsertRole(owner, 1, "r_helper", "Helper", PermMuteMembers, 2))
	ops = append(ops,
		assignRole(owner, 2, adminF, "r_admin", true),
		assignRole(owner, 2, juniorF, "r_helper", true),
	)
	acc := accessOp(admin, 3, testGuild, "staff", only)
	ops = append(ops, acc)
	ops = append(ops, assignRole(owner, 10, adminF, "r_admin", false), sealOp(owner, 11, testGuild, adminF, []govOp{acc}))
	if r := strictIn(owner, ops); !r.st.ChannelRestricted("staff") || r.st.CanSee("staff", outsider) {
		t.Fatal("setup: staff should be restricted")
	}
	ops = append(ops, signOp(junior, govOp{Seq: 11, Type: "seal", Target: adminF, Color: guildBinding(testGuild)}))
	r := strictIn(owner, ops)
	if !r.st.ChannelRestricted("staff") || r.st.CanSee("staff", outsider) || r.st.CanSee("staff", juniorF) {
		t.Fatal("a junior's empty seal opened the channel")
	}
}

// C2, fail closed: even a valid sealer's empty seal that voids the only
// record restricting a channel leaves it owner-only, never open.
func TestReviewVoidedRestrictionFailsClosed(t *testing.T) {
	w := newWorld(t, 4)
	owner, admin := w.ids[0], w.ids[1]
	adminF, member := w.fps[1], w.fps[2]
	only := ChanACL{View: AccessRule{Mode: accessOnly, AllowRoles: []string{"r_staff"}}, Send: AccessRule{Mode: accessOpen}}
	ops := baseRoles(w)
	ops = append(ops, assignRole(owner, 2, adminF, "r_admin", true), accessOp(admin, 3, testGuild, "staff", only))
	ops = append(ops, assignRole(owner, 10, adminF, "r_admin", false), sealOp(owner, 11, testGuild, adminF, nil))
	r := strictIn(owner, ops)
	if !r.st.ChannelRestricted("staff") || r.st.CanSee("staff", member) {
		t.Fatal("a voided restriction left the channel open")
	}
	if !r.st.CanSee("staff", w.fps[0]) {
		t.Fatal("owner-only fallback shut out the owner")
	}
	// The owner sets it again and that record stands.
	ops = append(ops, accessOp(owner, 12, testGuild, "staff", ChanACL{View: AccessRule{Mode: accessOpen}, Send: AccessRule{Mode: accessOpen}}))
	if r := strictIn(owner, ops); r.st.ChannelRestricted("staff") {
		t.Fatal("a later valid record did not replace the fail-closed one")
	}
}

// C1: a demoted admin, sealed by a senior, injects a bogus seal (of the owner,
// or of anyone) at a high Seq. Seals are accepted monotonically, so a good
// seal is never disabled by a later one and the backdated op stays void.
func TestReviewBogusSealCannotDisableGoodSeal(t *testing.T) {
	w := newWorld(t, 5)
	owner, senior, ex := w.ids[0], w.ids[1], w.ids[2]
	seniorF, exF := w.fps[1], w.fps[2]
	only := ChanACL{View: AccessRule{Mode: accessOnly, AllowRoles: []string{"r_staff"}}, Send: AccessRule{Mode: accessOpen}}
	ops := []govOp{
		upsertRole(owner, 1, "r_senior", "Senior", PermManageGuild|PermManageRoles|PermManageMembers, 40),
		upsertRole(owner, 1, "r_admin", "Admin", PermManageGuild|PermManageRoles|PermManageMembers, 30),
		upsertRole(owner, 1, "r_staff", "Staff", 0, 5),
		assignRole(owner, 2, seniorF, "r_senior", true),
		assignRole(owner, 2, exF, "r_admin", true),
		accessOp(owner, 3, testGuild, "staff", only),
	}
	ops = append(ops, assignRole(senior, 10, exF, "r_admin", false), sealOp(senior, 11, testGuild, exF, nil))
	backdated := signOp(ex, govOp{Seq: 5, Type: "channel_access", ChannelID: "staff", Color: guildBinding(testGuild),
		Name: ChanACL{View: AccessRule{Mode: accessOnly, AllowRoles: []string{"r_staff"}, AllowPeople: []string{exF}}, Send: AccessRule{Mode: accessOpen}}.normalize().encode()})
	base := append(append([]govOp(nil), ops...), backdated)
	if strictIn(owner, base).st.CanSee("staff", exF) {
		t.Fatal("setup: the seal should void the backdated op")
	}
	for name, bogus := range map[string]govOp{
		"of the owner":        sealOp(ex, 1000, testGuild, w.fps[0], nil),
		"of the senior":       sealOp(ex, 1000, testGuild, seniorF, nil),
		"backdated, of staff": sealOp(ex, 4, testGuild, w.fps[3], nil),
		// A backdated ban on the senior: bans need rank in the strict fold.
		"ban on the senior": signOp(ex, govOp{Seq: 4, Type: "ban", Target: seniorF}),
	} {
		if strictIn(owner, append(append([]govOp(nil), base...), bogus)).st.CanSee("staff", exF) {
			t.Fatalf("a bogus seal %s let the ex-admin back in", name)
		}
	}
}

// C3: a flood of seals is bounded. A member who never held seal authority is
// not considered at all, and a sealer's flood is capped and budgeted.
func TestReviewSealFloodBounded(t *testing.T) {
	w := newWorld(t, 3)
	owner, admin := w.ids[0], w.ids[1]
	only := ChanACL{View: AccessRule{Mode: accessOnly, AllowRoles: []string{"r_staff"}}, Send: AccessRule{Mode: accessOpen}}
	ops := append(baseRoles(w), assignRole(owner, 2, w.fps[1], "r_admin", true), accessOp(owner, 3, testGuild, "staff", only))
	list := strings.TrimSuffix(strings.Repeat(strings.Repeat("a", 32)+",", 2000), ",")
	for _, signer := range []int{1, 2} { // an admin, then a plain member
		all := append([]govOp(nil), ops...)
		for i := 0; i < 2000; i++ {
			all = append(all, signOp(w.ids[signer], govOp{Seq: uint64(100 + i), Type: "seal", Target: w.fps[3-signer], Name: list, Color: guildBinding(testGuild)}))
		}
		t0 := time.Now()
		r := replayStrict(testGuild, owner.PublicKey(), all, func(govOp) bool { return true })
		t.Logf("signer %d: %v", signer, time.Since(t0))
		// The bound is the fold's work budget (strictWorkBudget); the clock
		// only catches a regression, with room for -race and a loaded box.
		limit := 2 * time.Second
		if raceEnabled {
			limit = 30 * time.Second
		}
		if d := time.Since(t0); d > limit {
			t.Fatalf("2000 seals by signer %d took %v", signer, d)
		}
		if !r.st.ChannelRestricted("staff") {
			t.Fatal("the flood opened the channel")
		}
	}
	_ = admin
}

// P2: an op of the demoted account positioned before its demotion but first
// seen after it is what a backdater sends; the seal leaves it out.
func TestReviewSealOmitsOpsSeenAfterReduction(t *testing.T) {
	w := newWorld(t, 4)
	owner, ex := w.ids[0], w.ids[1]
	exF := w.fps[1]
	real := botOp(ex, 3, testGuild, w.fps[2], true)
	late := botOp(ex, 4, testGuild, w.fps[3], true) // backdated, arrives late
	ops := append(baseRoles(w), assignRole(owner, 2, exF, "r_admin", true), real,
		assignRole(owner, 10, exF, "r_admin", false), late)
	r := strictIn(owner, ops)
	seen := map[string]uint64{real.hash(): 0, ops[len(ops)-2].hash(): 5, late.hash(): 9}
	list := r.sealListFor(exF, func(h string) uint64 { return seen[h] })
	if !strings.Contains(list, sealHash(real)) {
		t.Fatal("the seal left out an op seen before the reduction")
	}
	if strings.Contains(list, sealHash(late)) {
		t.Fatal("the seal listed an op seen only after the reduction")
	}
}
