package app

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/identity"
)

const testGuild = "guild-test"

func signOp(id *identity.Identity, o govOp) govOp {
	o.Signer = id.PublicKey()
	if o.Time == 0 {
		o.Time = int64(o.Seq)
	}
	o.Sig = id.Sign(o.signingBytes())
	return o
}

func accessOp(id *identity.Identity, seq uint64, guild, channel string, a ChanACL) govOp {
	return signOp(id, govOp{Seq: seq, Type: "channel_access", ChannelID: channel,
		Name: a.normalize().encode(), Color: guildBinding(guild)})
}

func botOp(id *identity.Identity, seq uint64, guild, target string, add bool) govOp {
	return signOp(id, govOp{Seq: seq, Type: "bot_mark", Target: target, Add: add, Color: guildBinding(guild)})
}

func replayIn(owner *identity.Identity, ops []govOp) GuildState {
	st, _ := replayGuildOpsIn(testGuild, owner.PublicKey(), ops, false, govOp.verifySig)
	return st
}

func denyRule(bots bool, roles, people []string) AccessRule {
	return AccessRule{Mode: accessDeny, Bots: bots, DenyRoles: roles, DenyPeople: people}
}

func open2() AccessRule { return AccessRule{Mode: accessOpen} }

// refCanSee is the rule as the design states it, numbered, written separately
// from the code under test so the exhaustive test compares two readings.
func refCanSee(st GuildState, r AccessRule, fpr string) bool {
	if r.Mode == accessOpen { // 1
		return true
	}
	if fpr == st.owner { // 2
		return true
	}
	if st.Banned[fpr] || st.Removed[fpr] { // 3
		return false
	}
	for _, p := range r.DenyPeople { // 4
		if p == fpr {
			return false
		}
	}
	for _, p := range r.AllowPeople { // 5
		if p == fpr {
			return true
		}
	}
	if st.Bots[fpr] && r.Bots { // 6
		return false
	}
	holds := func(rid string) bool {
		if _, live := st.Roles[rid]; !live {
			return false
		}
		for _, h := range st.MemberRoles[fpr] {
			if h == rid {
				return true
			}
		}
		return false
	}
	for _, rid := range r.DenyRoles { // 7
		if holds(rid) {
			return false
		}
	}
	if r.Mode == accessOnly { // 8
		for _, rid := range r.AllowRoles {
			if holds(rid) {
				return true
			}
		}
		return false
	}
	return true
}

func subsets(xs []string) [][]string {
	var out [][]string
	for m := 0; m < 1<<len(xs); m++ {
		var s []string
		for i, x := range xs {
			if m&(1<<i) != 0 {
				s = append(s, x)
			}
		}
		out = append(out, s)
	}
	return out
}

// Every rule over a small universe, against every state the account can be in,
// for both rights.
func TestCanSeeExhaustive(t *testing.T) {
	const owner, acct = "OWNER", "ACCT"
	roles := []string{"r1", "r2", "rGone"} // rGone is referenced but deleted
	n := 0
	for _, mode := range []string{accessDeny, accessOnly} {
		for _, bots := range []bool{false, true} {
			for _, dr := range subsets(roles) {
				for _, ar := range subsets(roles) {
					if mode == accessDeny && len(ar) > 0 {
						continue
					}
					for _, dp := range subsets([]string{acct, owner}) {
						for _, ap := range subsets([]string{acct}) {
							rule := AccessRule{Mode: mode, Bots: bots, DenyRoles: dr, AllowRoles: ar, DenyPeople: dp, AllowPeople: ap}
							if !rule.valid() {
								continue
							}
							for state := 0; state < 1<<6; state++ {
								st := newGuildState()
								st.owner = owner
								st.Roles["r1"] = Role{ID: "r1"}
								st.Roles["r2"] = Role{ID: "r2"}
								if state&1 != 0 {
									st.Banned[acct] = true
								}
								if state&2 != 0 {
									st.Removed[acct] = true
								}
								if state&4 != 0 {
									st.Bots[acct] = true
								}
								for i, rid := range roles {
									if state&(8<<i) != 0 {
										st.MemberRoles[acct] = append(st.MemberRoles[acct], rid)
									}
								}
								// The view right.
								st.ChanAccess["c"] = ChanACL{View: rule, Send: open2()}
								for _, who := range []string{acct, owner} {
									if got, want := st.CanSee("c", who), refCanSee(st, rule, who); got != want {
										t.Fatalf("view %+v state %06b who %s: got %v want %v", rule, state, who, got, want)
									}
								}
								// The send right: same rule, only for those who may view.
								st.ChanAccess["c"] = ChanACL{View: open2(), Send: rule}
								if got, want := st.CanSend("c", acct), refCanSee(st, rule, acct); got != want {
									t.Fatalf("send %+v state %06b: got %v want %v", rule, state, got, want)
								}
								if !st.CanSee("c", acct) {
									t.Fatal("a send rule changed who may view")
								}
								n++
							}
						}
					}
				}
			}
		}
	}
	if n < 1000 {
		t.Fatalf("only %d cases ran", n)
	}
}

// The sentences the settings screen will make, as cases.
func TestCanSeePrecedence(t *testing.T) {
	st := newGuildState()
	st.owner = "O"
	st.Roles["staff"] = Role{ID: "staff"}
	st.Roles["bots"] = Role{ID: "bots"}
	st.MemberRoles["A"] = []string{"staff"}
	st.MemberRoles["B"] = []string{"staff", "bots"}
	st.Bots["BOT"] = true
	st.MemberRoles["BOT"] = []string{"staff"}
	st.Banned["X"] = true
	cases := []struct {
		name string
		r    AccessRule
		who  string
		want bool
	}{
		{"owner in even when denied by name", denyRule(true, nil, []string{"O"}), "O", true},
		{"banned out even when allowed by name", AccessRule{Mode: accessOnly, AllowPeople: []string{"X"}}, "X", false},
		{"person deny beats role allow", AccessRule{Mode: accessOnly, AllowRoles: []string{"staff"}, DenyPeople: []string{"A"}}, "A", false},
		{"person allow beats role deny", AccessRule{Mode: accessDeny, DenyRoles: []string{"staff"}, AllowPeople: []string{"A"}}, "A", true},
		{"person allow beats bot deny", AccessRule{Mode: accessDeny, Bots: true, AllowPeople: []string{"BOT"}}, "BOT", true},
		{"role deny beats role allow", AccessRule{Mode: accessOnly, AllowRoles: []string{"staff"}, DenyRoles: []string{"bots"}}, "B", false},
		{"bot not let in by everyone", denyRule(true, nil, nil), "BOT", false},
		{"bot not let in by an allowed role", AccessRule{Mode: accessOnly, Bots: true, AllowRoles: []string{"staff"}}, "BOT", false},
		{"bot let in when bots are not denied", AccessRule{Mode: accessOnly, AllowRoles: []string{"staff"}}, "BOT", true},
		{"unmarked member in", denyRule(true, nil, nil), "A", true},
		{"only: no role, out", AccessRule{Mode: accessOnly, AllowRoles: []string{"staff"}}, "C", false},
		{"deleted role matches nobody", AccessRule{Mode: accessOnly, AllowRoles: []string{"gone"}}, "A", false},
		{"empty fingerprint never in", denyRule(false, nil, nil), "", false},
	}
	for _, c := range cases {
		st.ChanAccess["c"] = ChanACL{View: c.r, Send: open2()}
		if got := st.CanSee("c", c.who); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}

// A listener role denied send: reads, cannot post. Denied view: cannot post
// either, whatever the send rule says.
func TestCanSendListener(t *testing.T) {
	st := newGuildState()
	st.owner = "O"
	st.Roles["listener"] = Role{ID: "listener"}
	st.MemberRoles["L"] = []string{"listener"}
	st.ChanAccess["general"] = ChanACL{View: open2(), Send: denyRule(false, []string{"listener"}, nil)}
	if !st.CanSee("general", "L") || st.CanSend("general", "L") {
		t.Fatal("listener should read and not post")
	}
	if !st.CanSend("general", "M") || !st.CanSend("general", "O") {
		t.Fatal("others should post")
	}
	if st.ChannelRestricted("general") {
		t.Fatal("a send-only rule must not seal the channel")
	}
	st.ChanAccess["general"] = ChanACL{View: denyRule(false, nil, []string{"M"}), Send: open2()}
	if st.CanSend("general", "M") {
		t.Fatal("an account that may not view may not send")
	}
}

// A record is accepted only in its one canonical spelling, and refused in
// replay (not just in the UI) otherwise.
func TestParseChanACLCanonical(t *testing.T) {
	good := ChanACL{View: denyRule(true, []string{"b", "a"}, nil), Send: open2()}.normalize().encode()
	if _, ok := parseChanACL(good); !ok {
		t.Fatalf("canonical record refused: %s", good)
	}
	many := make([]string, maxAccessRoles+1)
	for i := range many {
		many[i] = fmt.Sprintf("r%03d", i)
	}
	people := make([]string, maxAccessPeople+1)
	for i := range people {
		people[i] = fmt.Sprintf("p%04d", i)
	}
	bad := []string{
		``,
		`{}`,
		`{"v":{"m":"deny","b":true},"s":{"m":"open"},"x":1}`,             // unknown field
		`{"v":{"m":"deny","b":true,"zz":1},"s":{"m":"open"}}`,            // unknown nested field
		`{"v":{"m":"deny","dr":["b","a"]},"s":{"m":"open"}}`,             // unsorted
		`{"v":{"m":"deny","dr":["a","a"]},"s":{"m":"open"}}`,             // repeated
		`{"v":{"m":"deny","dr":[""]},"s":{"m":"open"}}`,                  // empty id
		`{"v":{"m":"open","b":true},"s":{"m":"open"}}`,                   // open with a rule
		`{"v":{"m":"deny","ar":["a"]},"s":{"m":"open"}}`,                 // allowRoles outside only
		`{"v":{"m":"maybe"},"s":{"m":"open"}}`,                           // unknown mode
		`{"v":{"m":"deny","b":true},"s":{"m":"open"}} `,                  // trailing space
		`{"s":{"m":"open"},"v":{"m":"deny","b":true}}`,                   // field order
		`{"v":{"m":"deny","b":true},"s":{"m":"open"}}{"v":{"m":"open"}}`, // two values
		ChanACL{View: AccessRule{Mode: accessDeny, DenyRoles: many}, Send: open2()}.encode(),
		ChanACL{View: AccessRule{Mode: accessDeny, DenyPeople: people}, Send: open2()}.encode(),
		`{"v":{"m":"deny","dp":["` + strings.Repeat("x", maxAccessIDLen+1) + `"]},"s":{"m":"open"}}`,
	}
	for _, b := range bad {
		if _, ok := parseChanACL(b); ok {
			t.Errorf("refusal expected: %.80s", b)
		}
	}
}

func TestChanAccessFoldAuthority(t *testing.T) {
	owner, admin, chmod, mod, member := mustID(t), mustID(t), mustID(t), mustID(t), mustID(t)
	fp := func(id *identity.Identity) string { return identity.FingerprintOf(id.PublicKey()) }
	deny := ChanACL{View: denyRule(true, nil, nil), Send: open2()}
	base := []govOp{
		upsertRole(owner, 1, "r_admin", "Admin", PermManageGuild, 30),
		upsertRole(owner, 2, "r_chan", "Chan", PermManageChannels|PermManageRoles, 20),
		upsertRole(owner, 3, "r_mod", "Mod", PermManageMembers, 10),
		assignRole(owner, 4, fp(admin), "r_admin", true),
		assignRole(owner, 5, fp(chmod), "r_chan", true),
		assignRole(owner, 6, fp(mod), "r_mod", true),
	}
	cases := []struct {
		name  string
		op    govOp
		check func(GuildState) bool
	}{
		{"owner restricts", accessOp(owner, 10, testGuild, "c", deny), func(st GuildState) bool { return st.ChannelRestricted("c") }},
		{"manage guild cannot", accessOp(admin, 10, testGuild, "c", deny), func(st GuildState) bool { return !st.ChannelRestricted("c") }},
		{"manage channels cannot", accessOp(chmod, 10, testGuild, "c", deny), func(st GuildState) bool { return !st.ChannelRestricted("c") }},
		{"plain member cannot", accessOp(member, 10, testGuild, "c", deny), func(st GuildState) bool { return !st.ChannelRestricted("c") }},
		{"other guild's op refused", accessOp(owner, 10, "guild-other", "c", deny), func(st GuildState) bool { return !st.ChannelRestricted("c") }},
		{"unbound op refused", signOp(owner, govOp{Seq: 10, Type: "channel_access", ChannelID: "c", Name: deny.encode()}), func(st GuildState) bool { return !st.ChannelRestricted("c") }},
		{"owner marks a bot", botOp(owner, 10, testGuild, fp(member), true), func(st GuildState) bool { return st.IsBot(fp(member)) }},
		{"moderator cannot mark", botOp(mod, 10, testGuild, fp(member), true), func(st GuildState) bool { return !st.IsBot(fp(member)) }},
		{"manage guild alone cannot mark", botOp(admin, 10, testGuild, fp(member), true), func(st GuildState) bool { return !st.IsBot(fp(member)) }},
		{"member cannot mark", botOp(member, 10, testGuild, fp(mod), true), func(st GuildState) bool { return !st.IsBot(fp(mod)) }},
		{"cross-guild mark refused", botOp(owner, 10, "guild-other", fp(member), true), func(st GuildState) bool { return !st.IsBot(fp(member)) }},
	}
	for _, c := range cases {
		st := replayIn(owner, append(append([]govOp(nil), base...), c.op))
		if !c.check(st) {
			t.Errorf("%s: wrong state", c.name)
		}
	}
	// A guild-less fold (the older entry points) refuses both new ops: it cannot
	// check the binding, so it fails closed.
	st := replayGuildOps(owner.PublicKey(), append(base, accessOp(owner, 10, testGuild, "c", deny), botOp(owner, 11, testGuild, fp(member), true)))
	if st.ChannelRestricted("c") || st.IsBot(fp(member)) {
		t.Fatal("guild-less replay applied a guild-bound op")
	}
}

// Last writer wins per channel; opening deletes the record; an unmark from the
// other guild cannot let a denied bot in (the cross-guild replay the binding
// exists to stop).
func TestChanAccessFoldSequence(t *testing.T) {
	owner, bot := mustID(t), mustID(t)
	botFpr := identity.FingerprintOf(bot.PublicKey())
	deny := ChanACL{View: denyRule(true, nil, nil), Send: open2()}
	ops := []govOp{
		botOp(owner, 1, testGuild, botFpr, true),
		accessOp(owner, 2, testGuild, "c", deny),
		botOp(owner, 3, "guild-other", botFpr, false), // lifted from another guild
	}
	st := replayIn(owner, ops)
	if st.CanSee("c", botFpr) {
		t.Fatal("cross-guild unmark let the bot in")
	}
	ops = append(ops, accessOp(owner, 4, testGuild, "c", ChanACL{View: open2(), Send: open2()}))
	st = replayIn(owner, ops)
	if st.ChannelRestricted("c") || len(st.ChanAccess) != 0 {
		t.Fatal("opening the channel left a record")
	}
	ops = append(ops, accessOp(owner, 5, testGuild, "c", deny), botOp(owner, 6, testGuild, botFpr, false))
	st = replayIn(owner, ops)
	if !st.CanSee("c", botFpr) {
		t.Fatal("unmarked bot should be let in")
	}
}

// Arrival order never changes the folded access state.
func TestChanAccessFoldPermutation(t *testing.T) {
	ids := []*identity.Identity{mustID(t), mustID(t), mustID(t), mustID(t)}
	owner := ids[0]
	fps := make([]string, len(ids))
	for i, id := range ids {
		fps[i] = identity.FingerprintOf(id.PublicKey())
	}
	rng := rand.New(rand.NewSource(1))
	for trial := 0; trial < 60; trial++ {
		var ops []govOp
		ops = append(ops, upsertRole(owner, 1, "r_a", "A", PermManageGuild|PermManageMembers|PermManageRoles, 10))
		ops = append(ops, upsertRole(owner, 1, "r_b", "B", 0, 5))
		for i := 0; i < 25; i++ {
			signer := ids[rng.Intn(len(ids))]
			seq := uint64(2 + rng.Intn(20))
			switch rng.Intn(4) {
			case 0:
				ops = append(ops, assignRole(signer, seq, fps[rng.Intn(len(fps))], []string{"r_a", "r_b"}[rng.Intn(2)], rng.Intn(3) > 0))
			case 1:
				ops = append(ops, botOp(signer, seq, testGuild, fps[rng.Intn(len(fps))], rng.Intn(2) == 0))
			case 2:
				r := AccessRule{Mode: []string{accessDeny, accessOnly}[rng.Intn(2)], Bots: rng.Intn(2) == 0}
				if rng.Intn(2) == 0 {
					r.DenyRoles = []string{"r_b"}
				}
				if r.Mode == accessOnly {
					r.AllowRoles = []string{"r_a"}
				}
				ops = append(ops, accessOp(signer, seq, testGuild, []string{"c1", "c2"}[rng.Intn(2)], ChanACL{View: r, Send: open2()}))
			case 3:
				ops = append(ops, banOp(signer, seq, []string{"ban", "unban", "remove_member", "readmit"}[rng.Intn(4)], fps[1+rng.Intn(len(fps)-1)]))
			}
		}
		want := replayIn(owner, ops)
		for p := 0; p < 5; p++ {
			shuf := append([]govOp(nil), ops...)
			rng.Shuffle(len(shuf), func(i, j int) { shuf[i], shuf[j] = shuf[j], shuf[i] })
			got := replayIn(owner, shuf)
			for _, ch := range []string{"c1", "c2"} {
				if fmt.Sprint(got.AllowedSet(ch, fps)) != fmt.Sprint(want.AllowedSet(ch, fps)) {
					t.Fatalf("trial %d: allowed set of %s depends on arrival order", trial, ch)
				}
			}
			if fmt.Sprint(got.Bots) != fmt.Sprint(want.Bots) {
				t.Fatalf("trial %d: bot marks depend on arrival order", trial)
			}
		}
	}
}

// The per-send cost that is not crypto: the allowed set of a 2,000-member
// guild, and comparing it with a grant's recipients.
func BenchmarkAllowedSet2000(b *testing.B) {
	st := newGuildState()
	st.owner = "owner"
	st.Roles["r"] = Role{ID: "r"}
	roster := make([]string, 2000)
	for i := range roster {
		roster[i] = fmt.Sprintf("FPR%05d", i)
		if i%10 == 0 {
			st.Bots[roster[i]] = true
		}
		if i%3 == 0 {
			st.MemberRoles[roster[i]] = []string{"r"}
		}
	}
	st.ChanAccess["c"] = ChanACL{View: AccessRule{Mode: accessDeny, Bots: true, DenyRoles: []string{"r"}}, Send: AccessRule{Mode: accessOpen}}
	grant := st.AllowedSet("c", roster)
	b.ReportAllocs()
	for b.Loop() {
		a := st.AllowedSet("c", roster)
		if !equalSorted(a, grant) {
			b.Fatal("changed")
		}
	}
}
