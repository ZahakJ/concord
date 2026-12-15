package app

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
)

// Slice 1 of BOT-ACCESS.md (§10): the record, the gate, signed thread
// parentage, the cut at a handover, held and disputed states.

func botAccessOp(id *identity.Identity, seq uint64, guild string, ver int64, r BotAccessRec) govOp {
	return signOp(id, govOp{Seq: seq, Type: "bot_access", Name: r.normalize().encode(),
		Color: guildBinding(guild), Seconds: ver})
}

func denyBots(grants ...BotGrant) BotAccessRec { return BotAccessRec{Deny: true, Bots: grants} }

func grantChans(bot string, chans ...string) BotGrant {
	g := BotGrant{Bot: bot}
	for _, c := range chans {
		g.Channels = append(g.Channels, ChanGrant{ID: c})
	}
	return g
}

func TestParseBotAccessCanonical(t *testing.T) {
	good := []BotAccessRec{
		{Deny: false},
		{Deny: true},
		denyBots(BotGrant{Bot: "a", All: true}),
		denyBots(grantChans("a", "c1", "c2"), BotGrant{Bot: "b", Channels: []ChanGrant{{ID: "c1", From: 99}}}),
	}
	for _, r := range good {
		if _, ok := parseBotAccess(r.encode()); !ok {
			t.Errorf("refused canonical %s", r.encode())
		}
	}
	long := strings.Repeat("x", maxAccessIDLen+1)
	bad := []string{
		``, `{}`, `null`, `{"deny":true,"bots":[]}`, // empty list has one spelling: omitted
		`{"deny":false,"bots":[{"bot":"a","all":true}]}`,                       // grants under allow-by-default
		`{"deny":true,"bots":[{"bot":"a"}]}`,                                   // neither all nor a list
		`{"deny":true,"bots":[{"bot":"a","all":true,"ch":[{"id":"c"}]}]}`,      // both
		`{"deny":true,"bots":[{"bot":"b","all":true},{"bot":"a","all":true}]}`, // unsorted
		`{"deny":true,"bots":[{"bot":"a","all":true},{"bot":"a","all":true}]}`, // repeated
		`{"deny":true,"bots":[{"bot":"a","ch":[{"id":"c2"},{"id":"c1"}]}]}`,    // unsorted channels
		`{"deny":true,"bots":[{"bot":"a","ch":[{"id":"c","from":-1}]}]}`,       // negative time
		`{"deny":true,"bots":[{"bot":"a","ch":[{"id":"c","from":0}]}]}`,        // zero spelled out
		`{"deny":true,"bots":[{"bot":"` + long + `","all":true}]}`,
		`{"deny":true,"bots":[{"bot":"a","all":true,"x":1}]}`, // unknown field
		`{"deny":true} `, `{"deny":true}{"deny":true}`,
		`{"bots":[{"bot":"a","all":true}],"deny":true}`, // field order
	}
	for _, s := range bad {
		if _, ok := parseBotAccess(s); ok {
			t.Errorf("accepted non-canonical %q", s)
		}
	}
	// Caps: 64 bots, 256 channels a bot, 48 KB.
	var many BotAccessRec
	many.Deny = true
	for i := 0; i <= maxBotAccessBots; i++ {
		many.Bots = append(many.Bots, BotGrant{Bot: strings.Repeat("b", 2) + string(rune('A'+i/26)) + string(rune('a'+i%26)), All: true})
	}
	if _, ok := parseBotAccess(many.normalize().encode()); ok {
		t.Error("accepted 65 bots")
	}
	var chans []string
	for i := 0; i <= maxBotAccessChannels; i++ {
		chans = append(chans, domain.NewID())
	}
	if _, ok := parseBotAccess(denyBots(grantChans("a", chans...)).normalize().encode()); ok {
		t.Error("accepted 257 channels for one bot")
	}
	if _, ok := parseBotAccess(denyBots(grantChans("a", chans[:maxBotAccessChannels]...)).normalize().encode()); !ok {
		t.Error("refused 256 channels for one bot")
	}
	// normalize: any order, repeats and empty lines fold to the canonical form.
	n := BotAccessRec{Deny: true, Bots: []BotGrant{
		grantChans("b", "c2", "c1", "c2"), {Bot: "a", All: true}, {Bot: "z"}, {Bot: ""},
	}}.normalize()
	if _, ok := parseBotAccess(n.encode()); !ok || len(n.Bots) != 2 || n.Bots[0].Bot != "a" {
		t.Fatalf("normalize gave %s", n.encode())
	}
}

// The table of §3.3, case by case.
func TestBotGateRules(t *testing.T) {
	w := newWorld(t, 5)
	owner := w.ids[0]
	ownerF, person, bot, bot2 := w.fps[0], w.fps[1], w.fps[2], w.fps[3]
	marks := []govOp{botOp(owner, 1, testGuild, bot, true), botOp(owner, 1, testGuild, bot2, true)}
	with := func(ops ...govOp) GuildState { return replayIn(owner, append(append([]govOp(nil), marks...), ops...)) }

	// Rule 3: no record, everyone passes, nothing is sealed.
	st := with()
	for _, f := range w.fps {
		if !st.CanSee("c1", f) {
			t.Fatalf("rule 3: %s cannot read with no record", f)
		}
	}
	if st.SealedIn("c1", "") {
		t.Fatal("rule 3: sealed with no record")
	}
	// Rule 5: allow by default.
	st = with(botAccessOp(owner, 5, testGuild, 1, BotAccessRec{Deny: false}))
	if !st.CanSee("c1", bot) || st.SealedIn("c1", "") {
		t.Fatal("rule 5: allow-by-default kept a bot out")
	}
	// Rule 6: deny, with grants.
	st = with(botAccessOp(owner, 5, testGuild, 1, denyBots(grantChans(bot, "c1"), BotGrant{Bot: bot2, All: true})))
	cases := []struct {
		ch, f string
		want  bool
	}{
		{"c1", person, true},   // rule 1
		{"c2", person, true},   // rule 1
		{"c2", ownerF, true},   // rule 2
		{"c1", bot, true},      // granted
		{"c2", bot, false},     // not granted
		{"c1", bot2, true},     // every channel
		{"c9", bot2, true},     // every channel, including one made later
		{"c2", w.fps[4], true}, // an unmarked account is a person
	}
	for _, c := range cases {
		if got := st.CanSee(c.ch, c.f); got != c.want {
			t.Errorf("CanSee(%s, %s) = %v, want %v", c.ch, c.f[:6], got, c.want)
		}
		if got := st.CanSend(c.ch, c.f); got != c.want {
			t.Errorf("CanSend(%s, %s) = %v, want %v", c.ch, c.f[:6], got, c.want)
		}
	}
	if !st.SealedIn("c2", "") || st.SealedIn("c1", "") {
		t.Fatal("sealing: c2 keeps bot out and must be sealed; c1 lets every bot in")
	}
	if st.RestrictedIn("c2", "") {
		t.Fatal("the gate made a channel restricted: the two predicates must stay apart")
	}
	// A bot with no line reads nothing, and the owner's own mark changes
	// nothing for the owner.
	st = with(botOp(owner, 4, testGuild, ownerF, true), botAccessOp(owner, 5, testGuild, 1, denyBots()))
	if st.CanSee("c1", bot) || !st.CanSee("c1", ownerF) {
		t.Fatal("deny with no grants")
	}
	// A held mark counts as a mark (rule 1): after a handover the bot stays a
	// bot and, the record being held, reads nothing (rule 4).
	st = with(botAccessOp(owner, 5, testGuild, 1, denyBots(BotGrant{Bot: bot, All: true})), transferOp(owner, 6, person))
	if !st.IsBot(bot) || st.CanSee("c1", bot) || !st.SealedIn("c1", "") {
		t.Fatal("rule 4: a held record let a bot in, or a held mark stopped counting")
	}
	if !st.CanSee("c1", w.fps[4]) {
		t.Fatal("a held bot record kept a person out")
	}
}

// A channel's own record still applies: the gate only narrows.
func TestBotGateNarrowsChannelRecord(t *testing.T) {
	w := newWorld(t, 3)
	owner, bot := w.ids[0], w.fps[1]
	keepBotsOut := ChanACL{View: denyRule(true, nil, nil), Send: open2()}
	nameBot := ChanACL{View: AccessRule{Mode: accessDeny, Bots: true, AllowPeople: []string{bot}}, Send: open2()}
	grant := botAccessOp(owner, 9, testGuild, 1, denyBots(grantChans(bot, "c1", "c2", "c3")))
	st := replayIn(owner, []govOp{botOp(owner, 1, testGuild, bot, true),
		accessOp(owner, 2, testGuild, "c1", keepBotsOut), accessOp(owner, 2, testGuild, "c2", nameBot), grant})
	if st.CanSee("c1", bot) {
		t.Fatal("a channel that keeps bots out let in a bot the table grants")
	}
	if !st.CanSee("c2", bot) || !st.CanSee("c3", bot) {
		t.Fatal("a granted bot named by the channel's record, or in an open channel, was kept out")
	}
	// Naming the bot in a channel's record does not get past the gate.
	st = replayIn(owner, []govOp{botOp(owner, 1, testGuild, bot, true),
		accessOp(owner, 2, testGuild, "c4", nameBot), botAccessOp(owner, 9, testGuild, 1, denyBots())})
	if st.CanSee("c4", bot) {
		t.Fatal("a channel record let in a bot the gate denies")
	}
}

// Only the owner of the day signs the record: a bot's own, a moderator's, a
// former owner's backdated one, one lifted from another guild, an unbound or
// non-canonical one fold to nothing (or, after a handover, to a held record).
func TestBotAccessAuthority(t *testing.T) {
	w := newWorld(t, 5)
	owner, mod, botID, next := w.ids[0], w.ids[1], w.ids[2], w.ids[3]
	bot := w.fps[2]
	base := []govOp{
		upsertRole(owner, 1, "r_mod", "Mod", PermManageMembers|PermManageRoles|PermManageGuild|PermManageChannels, 20),
		assignRole(owner, 2, w.fps[1], "r_mod", true),
		botOp(owner, 3, testGuild, bot, true),
		botAccessOp(owner, 4, testGuild, 1, denyBots()),
	}
	open := denyBots(BotGrant{Bot: bot, All: true})
	cases := []struct {
		name string
		ops  []govOp
	}{
		{"bot's own", []govOp{botAccessOp(botID, 10, testGuild, 2, open)}},
		{"moderator's", []govOp{botAccessOp(mod, 10, testGuild, 2, open)}},
		{"bot allows all", []govOp{botAccessOp(botID, 10, testGuild, 2, BotAccessRec{})}},
		{"other guild", []govOp{botAccessOp(owner, 10, "guild-other", 2, open)}},
		{"unbound", []govOp{signOp(owner, govOp{Seq: 10, Type: "bot_access", Name: open.encode(), Seconds: 2})}},
		{"no version", []govOp{signOp(owner, govOp{Seq: 10, Type: "bot_access", Name: open.encode(), Color: guildBinding(testGuild)})}},
		{"not canonical", []govOp{signOp(owner, govOp{Seq: 10, Type: "bot_access", Name: open.encode() + " ", Color: guildBinding(testGuild), Seconds: 2})}},
		{"bot unmarks itself", []govOp{botOp(botID, 10, testGuild, bot, false)}},
		{"moderator unmarks", []govOp{botOp(mod, 10, testGuild, bot, false)}},
		// The former owner signs after handing over; its op is dated (Seq)
		// inside its own reign, before the transfer.
		{"former owner backdated", []govOp{transferOp(owner, 20, w.fps[3]), botAccessOp(owner, 5, testGuild, 2, open)}},
		{"former owner after", []govOp{transferOp(owner, 20, w.fps[3]), botAccessOp(owner, 21, testGuild, 2, open)}},
	}
	for _, c := range cases {
		st := replayIn(owner, append(append([]govOp(nil), base...), c.ops...))
		if st.CanSee("c1", bot) {
			t.Errorf("%s: the bot was let in", c.name)
		}
	}
	// The new owner signs: that one counts.
	st := replayIn(owner, append(append([]govOp(nil), base...), transferOp(owner, 20, w.fps[3]),
		botOp(next, 21, testGuild, bot, true), botAccessOp(next, 22, testGuild, 2, open)))
	if !st.CanSee("c1", bot) {
		t.Fatal("the new owner's record did not count")
	}
	// A bot_access cannot be lifted from another guild the signer owns.
	st = replayIn(owner, append(append([]govOp(nil), base...), botAccessOp(owner, 30, "guild-other", 9, open)))
	if st.CanSee("c1", bot) || st.BotAccessVer != 1 {
		t.Fatal("a record lifted from another guild counted")
	}
}

// The cut at a handover: held, not counted, until the new owner signs again;
// while held no bot passes. The re-signed record counts.
func TestBotAccessHandoverHeld(t *testing.T) {
	w := newWorld(t, 4)
	owner, next := w.ids[0], w.ids[1]
	bot := w.fps[2]
	rec := denyBots(grantChans(bot, "c1"))
	base := []govOp{botOp(owner, 1, testGuild, bot, true), botAccessOp(owner, 2, testGuild, 1, rec)}
	st := replayIn(owner, base)
	if !st.CanSee("c1", bot) || st.CanSee("c2", bot) {
		t.Fatal("before the handover")
	}
	st = replayIn(owner, append(append([]govOp(nil), base...), transferOp(owner, 3, w.fps[1])))
	if st.BotAccess != nil || st.HeldBotAccess == nil || st.HeldBotAccess.encode() != rec.normalize().encode() {
		t.Fatal("the record was not held at the handover")
	}
	if st.CanSee("c1", bot) || !st.GatedIn("c1", "") {
		t.Fatal("a held record let a bot in")
	}
	st = replayIn(owner, append(append([]govOp(nil), base...), transferOp(owner, 3, w.fps[1]),
		botOp(next, 4, testGuild, bot, true), botAccessOp(next, 5, testGuild, 2, rec)))
	if st.HeldBotAccess != nil || !st.CanSee("c1", bot) || st.CanSee("c2", bot) {
		t.Fatal("the new owner's re-signed record did not count")
	}
}

// Owner unverified (no anchor) and owner disputed: a record in the log holds
// the bot rule closed; no record leaves it as it was.
func TestBotAccessUnverifiedAndDisputed(t *testing.T) {
	w := newWorld(t, 3)
	owner, bot := w.ids[0], w.fps[1]
	ops := []govOp{botOp(owner, 1, testGuild, bot, true), botAccessOp(owner, 2, testGuild, 1, denyBots(BotGrant{Bot: bot, All: true}))}
	st, _ := replayGuildOpsIn(testGuild, nil, ops, false, govOp.verifySig)
	if st.HeldBotAccess == nil {
		t.Fatal("unverified fold did not hold the bot rule")
	}
	st.Bots = map[string]bool{bot: true} // as if the mark were known some other way
	if st.CanSee("c1", bot) {
		t.Fatal("unverified: a bot passed")
	}
	// Disputed: the record is held.
	st = replayIn(owner, ops)
	st.disputeAccess(ops, govOp.verifySig)
	if st.CanSee("c1", bot) || st.BotAccess != nil {
		t.Fatal("disputed: a bot passed")
	}
	// No record at all: disputed or not, rule 3.
	st = replayIn(owner, ops[:1])
	st.disputeAccess(ops[:1], govOp.verifySig)
	if !st.CanSee("c1", bot) {
		t.Fatal("disputed with no record: the bot lost what it read before")
	}
}

// Threads: only signed parentage counts. A thread made under a granted
// channel passes; one the owner bound to it passes; a forged record that calls
// a private channel's thread, or the private channel itself, a thread of a
// granted one admits nobody.
func TestBotGateThreadParentage(t *testing.T) {
	w := newWorld(t, 3)
	owner, bot := w.ids[0], w.fps[1]
	granted, private := domain.NewID(), domain.NewID()
	derived := domain.NewThreadID(granted)
	privThread := domain.NewThreadID(private)
	oldThread := domain.NewID() // made before ids named their parent
	base := []govOp{botOp(owner, 1, testGuild, bot, true), botAccessOp(owner, 2, testGuild, 1, denyBots(grantChans(bot, granted)))}
	st := replayIn(owner, base)
	if !st.CanSeeIn(derived, granted, bot) || !st.CanSeeIn(derived, "", bot) {
		t.Fatal("a thread made under a granted channel was closed")
	}
	if st.SealedIn(derived, granted) {
		t.Fatal("a thread every bot may read was sealed")
	}
	for _, c := range []struct{ ch, rec string }{
		{privThread, granted}, // forged: a private channel's thread under a granted one
		{private, granted},    // forged: the private channel itself as a thread
		{oldThread, granted},  // an older thread, not yet bound
		{privThread, ""},
	} {
		if st.CanSeeIn(c.ch, c.rec, bot) {
			t.Errorf("record parent %q let the bot into %s", c.rec, c.ch)
		}
		if !st.SealedIn(c.ch, c.rec) {
			t.Errorf("%s readable by no bot was not sealed", c.ch[:6])
		}
	}
	// The owner's binding opens the older thread.
	st = replayIn(owner, append(append([]govOp(nil), base...), bindOp(owner, 3, testGuild, oldThread, granted)))
	if !st.CanSeeIn(oldThread, granted, bot) {
		t.Fatal("a bound thread of a granted channel stayed closed")
	}
	// A binding by anyone else counts for nothing.
	st = replayIn(owner, append(append([]govOp(nil), base...), bindOp(w.ids[1], 3, testGuild, oldThread, granted)))
	if st.CanSeeIn(oldThread, granted, bot) {
		t.Fatal("a bot's own binding opened a thread")
	}
	// A thread bound to a granted and an ungranted channel stays closed.
	st = replayIn(owner, append(append([]govOp(nil), base...), bindOp(owner, 3, testGuild, oldThread, granted), bindOp(owner, 4, testGuild, oldThread, private)))
	if st.CanSeeIn(oldThread, granted, bot) {
		t.Fatal("a thread with an ungranted parent was opened")
	}
}

// randomBotOps is randomOps with bot_access records and bindings mixed in.
func randomBotOps(rng *rand.Rand, w world, lo, hi, n int, signers []*identity.Identity, chans []string) []govOp {
	ops := randomOps(rng, w, lo, hi, n, signers)
	for i := 0; i < n/2; i++ {
		signer := signers[rng.Intn(len(signers))]
		seq := uint64(lo + rng.Intn(hi-lo))
		switch rng.Intn(3) {
		case 0:
			r := BotAccessRec{Deny: rng.Intn(4) > 0}
			if r.Deny {
				for _, f := range w.fps[1:] {
					switch rng.Intn(4) {
					case 0:
						r.Bots = append(r.Bots, BotGrant{Bot: f, All: true})
					case 1:
						r.Bots = append(r.Bots, grantChans(f, chans[rng.Intn(len(chans))]))
					}
				}
			}
			ops = append(ops, botAccessOp(signer, seq, testGuild, int64(1+rng.Intn(5)), r))
		case 1:
			ops = append(ops, bindOp(signer, seq, testGuild, chans[len(chans)-1], chans[rng.Intn(len(chans)-1)]))
		case 2:
			ops = append(ops, botOp(signer, seq, testGuild, w.fps[1+rng.Intn(len(w.fps)-1)], rng.Intn(3) > 0))
		}
	}
	return ops
}

func withoutType(ops []govOp, typ string) []govOp {
	var out []govOp
	for _, o := range ops {
		if o.Type != typ {
			out = append(out, o)
		}
	}
	return out
}

// The properties of §10, slice 1, over random logs:
//   - CanSee′ implies CanSee: the fold with the bot rule lets no account read
//     a channel the same log without the rule keeps it out of;
//   - an op not signed by the owner of the day never adds a bot to a channel;
//   - a handover never widens.
func TestBotAccessProperties(t *testing.T) {
	w := newWorld(t, 6)
	owner, mod := w.ids[0], w.ids[1]
	a := domain.NewID()
	chans := []string{"c1", "c2", a, domain.NewThreadID(a), domain.NewID()}
	recs := map[string]string{chans[3]: a, chans[4]: "c1"}
	signers := []*identity.Identity{owner, owner, mod, w.ids[2], w.ids[3]}
	rng := rand.New(rand.NewSource(7))
	for iter := 0; iter < 400; iter++ {
		ops := append(baseRoles(w), assignRole(owner, 1, w.fps[1], "r_admin", true))
		ops = append(ops, randomBotOps(rng, w, 2, 40, 12, signers, chans)...)
		with := replayIn(owner, ops)
		without := replayIn(owner, withoutType(ops, "bot_access"))
		for _, ch := range chans {
			for _, f := range w.fps {
				if with.CanSeeIn(ch, recs[ch], f) && !without.CanSeeIn(ch, recs[ch], f) {
					t.Fatalf("iter %d: the bot rule widened %s in %s", iter, f[:6], ch[:6])
				}
				if with.CanSendIn(ch, recs[ch], f) && !without.CanSendIn(ch, recs[ch], f) {
					t.Fatalf("iter %d: the bot rule widened send for %s in %s", iter, f[:6], ch[:6])
				}
			}
		}
		// One more op by someone who is not the owner of the day: a bot
		// gains nothing through the gate.
		extra := randomBotOps(rng, w, 2, 45, 2, signers[2:], chans)
		after := replayIn(owner, append(append([]govOp(nil), ops...), extra...))
		for _, ch := range chans {
			for _, f := range w.fps {
				if after.IsBot(f) && after.botGate(ch, f) && !with.botGate(ch, f) && with.IsBot(f) {
					t.Fatalf("iter %d: an op not by the owner let bot %s through the gate in %s", iter, f[:6], ch[:6])
				}
			}
		}
		// A handover never widens what a bot reads.
		ho := replayIn(owner, append(append([]govOp(nil), ops...), transferOp(owner, 50, w.fps[2])))
		for _, ch := range chans {
			for _, f := range w.fps {
				if (with.IsBot(f) || ho.IsBot(f)) && f != ho.owner && ho.CanSeeIn(ch, recs[ch], f) && !with.CanSeeIn(ch, recs[ch], f) {
					t.Fatalf("iter %d: a handover widened bot %s in %s", iter, f[:6], ch[:6])
				}
			}
		}
	}
}

// The fold is order-independent on the bot rule: any permutation of the
// same log folds to the same gate.
func TestBotAccessFoldPermutation(t *testing.T) {
	w := newWorld(t, 5)
	owner := w.ids[0]
	chans := []string{"c1", "c2", "c3"}
	rng := rand.New(rand.NewSource(11))
	for iter := 0; iter < 50; iter++ {
		ops := randomBotOps(rng, w, 1, 30, 10, []*identity.Identity{owner, w.ids[1]}, chans)
		want := replayIn(owner, ops)
		rng.Shuffle(len(ops), func(i, j int) { ops[i], ops[j] = ops[j], ops[i] })
		got := replayIn(owner, ops)
		for _, ch := range chans {
			for _, f := range w.fps {
				if got.CanSee(ch, f) != want.CanSee(ch, f) {
					t.Fatalf("iter %d: order changed the gate", iter)
				}
			}
		}
	}
}

func TestAudienceIDs(t *testing.T) {
	a, b := audienceID("g", nil), audienceID("g", []string{"x"})
	if a == b || !isAudienceID(a) || !isAudienceID(b) || isAudienceID(domain.NewID()) {
		t.Fatal("audience ids")
	}
	if audienceID("g", nil) == audienceID("h", nil) {
		t.Fatal("two guilds share an audience id")
	}
	if audienceID("g", []string{"x", "y"}) == audienceID("g", []string{"xy"}) {
		t.Fatal("audience ids are not prefix-free")
	}
}
