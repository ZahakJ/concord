package app

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/ZahakJ/concord/internal/identity"
)

func strictIn(owner *identity.Identity, ops []govOp) strictResult {
	return replayStrict(testGuild, owner.PublicKey(), ops, govOp.verifySig)
}

func sealOp(id *identity.Identity, seq uint64, guild string, target string, listed []govOp) govOp {
	hs := ""
	for i, o := range listed {
		if i > 0 {
			hs += ","
		}
		hs += sealHash(o)
	}
	return signOp(id, govOp{Seq: seq, Type: "seal", Target: target, Name: hs, Color: guildBinding(guild)})
}

// accessSummary is everything channel access reads from a state.
func accessSummary(st GuildState, roster, channels []string) string {
	out := fmt.Sprintf("owner=%s bots=%v", st.owner, st.Bots)
	for _, ch := range channels {
		out += fmt.Sprintf(" %s:%v/%v", ch, st.AllowedSet(ch, roster), sendSet(st, ch, roster))
	}
	return out
}

func sendSet(st GuildState, ch string, roster []string) []string {
	var out []string
	for _, f := range roster {
		if st.CanSend(ch, f) {
			out = append(out, f)
		}
	}
	return out
}

type world struct {
	ids []*identity.Identity
	fps []string
}

func newWorld(t *testing.T, n int) world {
	w := world{}
	for i := 0; i < n; i++ {
		id := mustID(t)
		w.ids = append(w.ids, id)
		w.fps = append(w.fps, identity.FingerprintOf(id.PublicKey()))
	}
	return w
}

// randomOps builds a log of role, membership, bot and access ops by random
// signers. Seq values are drawn from [lo, hi).
func randomOps(rng *rand.Rand, w world, lo, hi int, n int, signers []*identity.Identity) []govOp {
	var ops []govOp
	for i := 0; i < n; i++ {
		signer := signers[rng.Intn(len(signers))]
		seq := uint64(lo + rng.Intn(hi-lo))
		target := w.fps[1+rng.Intn(len(w.fps)-1)]
		switch rng.Intn(6) {
		case 0, 1:
			ops = append(ops, assignRole(signer, seq, target, []string{"r_admin", "r_mod", "r_staff"}[rng.Intn(3)], rng.Intn(3) > 0))
		case 2:
			ops = append(ops, botOp(signer, seq, testGuild, target, rng.Intn(2) == 0))
		case 3:
			r := AccessRule{Mode: []string{accessDeny, accessOnly}[rng.Intn(2)], Bots: rng.Intn(2) == 0}
			if r.Mode == accessOnly {
				r.AllowRoles = []string{"r_staff"}
			} else if rng.Intn(2) == 0 {
				r.DenyPeople = []string{target}
			}
			send := AccessRule{Mode: accessOpen}
			if rng.Intn(3) == 0 {
				send = AccessRule{Mode: accessDeny, DenyRoles: []string{"r_staff"}}
			}
			ops = append(ops, accessOp(signer, seq, testGuild, []string{"c1", "c2"}[rng.Intn(2)], ChanACL{View: r, Send: send}))
		case 4:
			ops = append(ops, banOp(signer, seq, []string{"ban", "unban", "remove_member", "readmit"}[rng.Intn(4)], target))
		case 5:
			ops = append(ops, upsertRole(signer, seq, "r_staff", "Staff", 0, 1+rng.Intn(3)))
		}
	}
	return ops
}

func baseRoles(w world) []govOp {
	o := w.ids[0]
	return []govOp{
		upsertRole(o, 1, "r_admin", "Admin", PermManageGuild|PermManageRoles|PermManageMembers, 30),
		upsertRole(o, 1, "r_mod", "Mod", PermManageMembers|PermManageRoles, 20),
		upsertRole(o, 1, "r_staff", "Staff", 0, 5),
	}
}

// With no seal in the log the strict fold is the normal fold, for access.
func TestStrictFoldNoSealsIsNormal(t *testing.T) {
	w := newWorld(t, 5)
	rng := rand.New(rand.NewSource(2))
	for trial := 0; trial < 80; trial++ {
		ops := append(baseRoles(w), randomOps(rng, w, 2, 40, 40, w.ids)...)
		normal := replayIn(w.ids[0], ops)
		strict := strictIn(w.ids[0], ops)
		if a, b := accessSummary(normal, w.fps, []string{"c1", "c2"}), accessSummary(strict.st, w.fps, []string{"c1", "c2"}); a != b {
			t.Fatalf("trial %d: strict differs with no seal\nnormal %s\nstrict %s", trial, a, b)
		}
	}
}

// The headline attack. A former admin, demoted and sealed, signs a
// channel_access op and a role_assign dated inside his old tenure and serves
// them over sync. The normal fold takes them (the documented hole); the strict
// fold does not, so no key would ever be wrapped to him or his friend.
func TestStrictFoldVoidsBackdatedOps(t *testing.T) {
	w := newWorld(t, 4)
	owner, ex := w.ids[0], w.ids[1]
	exFpr, friendFpr := w.fps[1], w.fps[2]
	only := ChanACL{View: AccessRule{Mode: accessOnly, AllowRoles: []string{"r_staff"}}, Send: AccessRule{Mode: accessOpen}}
	ops := baseRoles(w)
	ops = append(ops,
		assignRole(owner, 2, exFpr, "r_admin", true),
		accessOp(owner, 3, testGuild, "staff", only),
	)
	honest := assignRole(ex, 4, w.fps[3], "r_staff", true) // a real op of his tenure
	ops = append(ops, honest)
	demote := assignRole(owner, 10, exFpr, "r_admin", false)
	ops = append(ops, demote, sealOp(owner, 11, testGuild, exFpr, []govOp{honest}))

	backdated := []govOp{
		signOp(ex, govOp{Seq: 5, Type: "channel_access", ChannelID: "staff", Color: guildBinding(testGuild),
			Name: ChanACL{View: AccessRule{Mode: accessOnly, AllowRoles: []string{"r_staff"}, AllowPeople: []string{exFpr}}, Send: AccessRule{Mode: accessOpen}}.normalize().encode()}),
		assignRole(ex, 6, friendFpr, "r_staff", true),
	}
	all := append(append([]govOp(nil), ops...), backdated...)

	normal := replayIn(owner, all)
	if !normal.CanSee("staff", exFpr) || !normal.CanSee("staff", friendFpr) {
		t.Fatal("precondition: the normal fold should fall for the backdated ops (the hole this closes)")
	}
	strict := strictIn(owner, all)
	if strict.st.CanSee("staff", exFpr) || strict.st.CanSee("staff", friendFpr) {
		t.Fatal("strict fold let the sealed ex-admin or his friend in")
	}
	if !strict.st.CanSee("staff", w.fps[3]) {
		t.Fatal("strict fold voided an op the seal listed")
	}
	if strict.needsSeal[exFpr] {
		t.Fatal("ex-admin still flagged as needing a seal")
	}
}

// The attack on the seal itself: the demoted moderator held manage-members, and
// a ban carries no rank check, so he backdates a ban on the admin who sealed
// him. Applied, it would strip the sealer's roles and void the seal. Presumed
// valid, the seal skips the ban, and stays valid.
func TestStrictFoldBanTheSealer(t *testing.T) {
	w := newWorld(t, 4)
	owner, sealer, ex := w.ids[0], w.ids[1], w.ids[2]
	sealerFpr, exFpr := w.fps[1], w.fps[2]
	deny := ChanACL{View: AccessRule{Mode: accessDeny, DenyPeople: []string{exFpr}}, Send: AccessRule{Mode: accessOpen}}
	ops := baseRoles(w)
	ops = append(ops,
		assignRole(owner, 2, sealerFpr, "r_admin", true),
		assignRole(owner, 2, exFpr, "r_mod", true),
		accessOp(owner, 3, testGuild, "c", deny),
		assignRole(sealer, 10, exFpr, "r_mod", false),
		sealOp(sealer, 11, testGuild, exFpr, nil),
	)
	attack := []govOp{
		banOp(ex, 4, "ban", sealerFpr),
		// With the sealer gone he could also re-open the channel... he lacks
		// manage-guild, so he assigns himself nothing; the ban is the attack.
	}
	strict := strictIn(owner, append(ops, attack...))
	if strict.st.Banned[sealerFpr] {
		t.Fatal("the backdated ban on the sealer survived")
	}
	if strict.st.CanSee("c", exFpr) {
		t.Fatal("ex-moderator can see the channel that denies him")
	}
}

// A seal from someone who does not outrank its target is not effective, and
// voids nothing.
func TestStrictFoldInvalidSealIgnored(t *testing.T) {
	w := newWorld(t, 4)
	owner, low, high := w.ids[0], w.ids[1], w.ids[2]
	ops := baseRoles(w)
	ops = append(ops,
		assignRole(owner, 2, w.fps[1], "r_mod", true),
		assignRole(owner, 2, w.fps[2], "r_admin", true),
		botOp(high, 5, testGuild, w.fps[3], true), // high's real op
		accessOp(owner, 6, testGuild, "c", ChanACL{View: AccessRule{Mode: accessDeny, Bots: true}, Send: AccessRule{Mode: accessOpen}}),
		sealOp(low, 7, testGuild, w.fps[2], nil), // low seals high: invalid
	)
	strict := strictIn(owner, ops)
	if !strict.st.IsBot(w.fps[3]) {
		t.Fatal("an invalid seal voided the outranking member's op")
	}
	// A seal bound to another guild is ignored too.
	ops[len(ops)-1] = sealOp(owner, 7, "guild-other", w.fps[2], nil)
	if !strictIn(owner, ops).st.IsBot(w.fps[3]) {
		t.Fatal("a cross-guild seal took effect")
	}
}

// Property: for random logs and a random demoted-and-sealed signer, any number
// of backdated ops that signer adds never let anyone read a channel, never
// open one, and never change the bot marks or the owner.
func TestStrictFoldBackdatingNeverChangesAccess(t *testing.T) {
	w := newWorld(t, 6)
	rng := rand.New(rand.NewSource(3))
	channels := []string{"c1", "c2"}
	bites := 0
	defer func() {
		if bites < 20 {
			t.Errorf("only %d of 120 attacks would have worked on the normal fold; the property is too weak", bites)
		}
		t.Logf("%d of 120 backdating attacks change the normal fold; none change the strict fold", bites)
	}()
	for trial := 0; trial < 120; trial++ {
		owner := w.ids[0]
		exIdx := 1 + rng.Intn(len(w.ids)-1)
		ex, exFpr := w.ids[exIdx], w.fps[exIdx]
		ops := baseRoles(w)
		ops = append(ops, assignRole(owner, 2, exFpr, []string{"r_admin", "r_mod"}[rng.Intn(2)], true))
		ops = append(ops, randomOps(rng, w, 3, 40, 30, w.ids)...)
		// Demotion: remove both roles, or ban.
		if rng.Intn(2) == 0 {
			ops = append(ops, assignRole(owner, 50, exFpr, "r_admin", false), assignRole(owner, 50, exFpr, "r_mod", false))
		} else {
			ops = append(ops, banOp(owner, 50, "ban", exFpr))
		}
		// The sealer lists what it holds of ex's.
		pre := strictIn(owner, ops)
		ops = append(ops, signOp(owner, govOp{Seq: 51, Type: "seal", Target: exFpr, Name: pre.sealListFor(exFpr), Color: guildBinding(testGuild)}))
		// Honest ops after the seal, by everyone but ex.
		var others []*identity.Identity
		for i, id := range w.ids {
			if i != exIdx {
				others = append(others, id)
			}
		}
		ops = append(ops, randomOps(rng, w, 52, 70, 10, others)...)
		want := accessSummary(strictIn(owner, ops).st, w.fps, channels)

		attack := randomOps(rng, w, 2, 52, 1+rng.Intn(15), []*identity.Identity{ex})
		attacked := append(append([]govOp(nil), ops...), attack...)
		if accessSummary(replayIn(owner, attacked), w.fps, channels) != accessSummary(replayIn(owner, ops), w.fps, channels) {
			bites++ // the normal fold falls for this one
		}
		// The claim is confidentiality: nothing the sealed signer backdates
		// lets anyone read a channel they could not. A voided access change
		// may still close a channel (fail closed, owner-only until reset);
		// that is the one thing such an attack can do, and it opens nothing.
		gotSt := strictIn(owner, attacked).st
		wantSt := strictIn(owner, ops).st
		for _, ch := range channels {
			for _, f := range w.fps {
				if gotSt.CanSee(ch, f) && !wantSt.CanSee(ch, f) {
					t.Fatalf("trial %d: backdated ops let %.6s read %s\nwant %s\ngot  %s", trial, f, ch, want, accessSummary(gotSt, w.fps, channels))
				}
			}
			if !gotSt.ChannelRestricted(ch) && wantSt.ChannelRestricted(ch) {
				t.Fatalf("trial %d: backdated ops opened %s", trial, ch)
			}
		}
		if fmt.Sprint(gotSt.Bots) != fmt.Sprint(wantSt.Bots) || gotSt.owner != wantSt.owner {
			t.Fatalf("trial %d: backdated ops changed bots or owner", trial)
		}
	}
}

// needsSeal: a demotion flags the account until an effective seal covers it;
// an edit that keeps the bits and rank does not.
func TestStrictFoldNeedsSeal(t *testing.T) {
	w := newWorld(t, 3)
	owner := w.ids[0]
	ops := baseRoles(w)
	ops = append(ops, assignRole(owner, 2, w.fps[1], "r_mod", true),
		accessOp(owner, 3, testGuild, "c", ChanACL{View: AccessRule{Mode: accessDeny, Bots: true}, Send: AccessRule{Mode: accessOpen}}))
	if r := strictIn(owner, ops); len(r.needsSeal) != 0 {
		t.Fatalf("nobody was demoted, needsSeal=%v", r.needsSeal)
	}
	rename := upsertRole(owner, 4, "r_mod", "Moderator", PermManageMembers|PermManageRoles, 20)
	if r := strictIn(owner, append(ops, rename)); len(r.needsSeal) != 0 {
		t.Fatal("a rename counted as a demotion")
	}
	cases := map[string]govOp{
		"unassign":  assignRole(owner, 4, w.fps[1], "r_mod", false),
		"edit down": upsertRole(owner, 4, "r_mod", "Mod", PermManageMembers, 20),
		"rank down": upsertRole(owner, 4, "r_mod", "Mod", PermManageMembers|PermManageRoles, 2),
		"delete":    signOp(owner, govOp{Seq: 4, Type: "role_delete", RoleID: "r_mod"}),
		"kick":      banOp(owner, 4, "remove_member", w.fps[1]),
		"ban":       banOp(owner, 4, "ban", w.fps[1]),
	}
	for name, red := range cases {
		r := strictIn(owner, append(append([]govOp(nil), ops...), red))
		if !r.needsSeal[w.fps[1]] {
			t.Errorf("%s: not flagged", name)
			continue
		}
		sealed := append(append([]govOp(nil), ops...), red, sealOp(owner, 5, testGuild, w.fps[1], nil))
		if strictIn(owner, sealed).needsSeal[w.fps[1]] {
			t.Errorf("%s: still flagged after the seal", name)
		}
	}
	// Ownership moved: the old owner is flagged, and only the new owner (or
	// someone who outranks the old one, which nobody does) can seal.
	xfer := signOp(owner, govOp{Seq: 4, Type: "transfer_owner", Target: w.fps[2]})
	r := strictIn(owner, append(append([]govOp(nil), ops...), xfer))
	if !r.needsSeal[w.fps[0]] {
		t.Fatal("old owner not flagged after transfer")
	}
	// The new owner may seal the old; so may anyone with authority, since the
	// old owner now holds no rank. Nobody may seal the new owner.
	if !r.st.validSealer(r.st.owner, w.fps[2], w.fps[0]) || r.st.validSealer(r.st.owner, w.fps[1], w.fps[2]) {
		t.Fatal("wrong sealers around a transfer")
	}
}
