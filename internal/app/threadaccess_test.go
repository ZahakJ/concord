package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
)

func bindOp(id *identity.Identity, seq uint64, guild, thread, parent string) govOp {
	return signOp(id, govOp{Seq: seq, Type: "thread_bind", ChannelID: thread, Target: parent, Color: guildBinding(guild)})
}

// Stage 7, after the third review (T1, T2): a thread is read by who may read
// every parent it has: the record's, the one its id was made under, and the
// owner's bindings. Nobody but the owner binds, and only the owner unbinds.
func TestThreadAccessIntersection(t *testing.T) {
	w := newWorld(t, 5)
	owner := w.ids[0]
	a, b, x := w.fps[1], w.fps[2], w.fps[3] // a in R only, b in R and R2, x in R2 only
	r := ChanACL{View: AccessRule{Mode: accessOnly, AllowPeople: []string{a, b}}, Send: AccessRule{Mode: accessOpen}}
	r2 := ChanACL{View: AccessRule{Mode: accessOnly, AllowPeople: []string{b, x}}, Send: AccessRule{Mode: accessOpen}}
	base := []govOp{accessOp(owner, 1, testGuild, "R", r), accessOp(owner, 2, testGuild, "R2", r2)}
	with := func(ops ...govOp) GuildState { return replayIn(owner, append(append([]govOp(nil), base...), ops...)) }

	// By record alone: the thread follows R.
	st := with()
	if !st.RestrictedIn("T", "R") || !st.CanSeeIn("T", "R", a) || st.CanSeeIn("T", "R", x) {
		t.Fatal("a thread did not follow its record's parent")
	}
	// A thread made under R stays R's whatever its record says, even a record
	// naming no parent at all.
	dt := domain.NewThreadID("R")
	for _, rec := range []string{"", "general", "R2"} {
		st = with()
		if !st.RestrictedIn(dt, rec) || !st.CanSeeIn(dt, rec, a) && rec != "R2" || st.CanSeeIn(dt, rec, x) {
			t.Fatalf("record %q moved a thread made under R", rec)
		}
	}
	if st.RestrictedIn(domain.NewThreadID("general"), "") {
		t.Fatal("a thread of an open channel read as restricted")
	}
	// The owner's binding holds an older thread to R under a forged record.
	st = with(bindOp(owner, 3, testGuild, "T", "R"))
	for _, rec := range []string{"", "open"} {
		if !st.RestrictedIn("T", rec) || st.CanSeeIn("T", rec, x) || !st.CanSeeIn("T", rec, a) {
			t.Fatalf("a forged record %q opened a bound thread", rec)
		}
	}
	// Anyone else's binding does nothing, backdated or not: not a reader of
	// the thread (x), not a reader of both (b), and not one hiding a thread
	// of an open channel (review T2).
	for _, seq := range []uint64{0, 9} {
		for _, op := range []govOp{bindOp(w.ids[3], seq, testGuild, "T", "R2"), bindOp(w.ids[2], seq, testGuild, "T", "R2"), bindOp(w.ids[1], seq, testGuild, "G", "R")} {
			st = with(op)
			if len(st.ThreadBinds) != 0 || !st.CanSeeIn("T", "R", a) || !st.CanSeeIn("G", "general", x) {
				t.Fatalf("a member's binding (Seq %d) counted", seq)
			}
		}
	}
	// T1: a member naming R as a thread no longer blocks the owner binding a
	// thread to R.
	st = with(bindOp(w.ids[4], 0, testGuild, "R", "general"), bindOp(owner, 10, testGuild, "T", "R"))
	if !st.boundTo("T", "R") || st.CanSeeIn("T", "general", w.fps[4]) {
		t.Fatal("a member's binding of R blocked the owner's binding to R")
	}
	// The owner's binding is refused for a channel with its own record, for
	// a parent that is itself a thread (bound or made under one), for a
	// thread that is already some binding's parent, and to itself.
	st = with(bindOp(owner, 3, testGuild, "R", "R2"))
	if st.boundTo("R", "R2") {
		t.Fatal("bound a channel that has its own record")
	}
	st = with(bindOp(owner, 3, testGuild, "T", "R"), bindOp(owner, 4, testGuild, "T2", "T"), bindOp(owner, 5, testGuild, "T3", dt), bindOp(owner, 6, testGuild, "T4", "T4"))
	if st.boundTo("T2", "T") || st.boundTo("T3", dt) || st.boundTo("T4", "T4") {
		t.Fatal("bound a thread to a thread")
	}
	st = with(bindOp(owner, 3, testGuild, "T", "R"), bindOp(owner, 4, testGuild, "R", "R2"))
	if st.boundTo("R", "R2") {
		t.Fatal("chained a binding")
	}
	// Bounded per thread, and refused bindings take no slot.
	ops := []govOp{}
	for i := 0; i < 8; i++ {
		ops = append(ops, bindOp(w.ids[1], uint64(10+i), testGuild, "T5", string(rune('a'+i))))
	}
	for i := 0; i < maxThreadBinds+3; i++ {
		ops = append(ops, bindOp(owner, uint64(30+i), testGuild, "T5", string(rune('a'+i))))
	}
	if st = with(ops...); len(st.ThreadBinds["T5"]) != maxThreadBinds {
		t.Fatalf("a thread took %d bindings, want %d", len(st.ThreadBinds["T5"]), maxThreadBinds)
	}
	// The owner unbinds; nobody else can.
	unbind := func(id *identity.Identity, seq uint64) govOp {
		return signOp(id, govOp{Seq: seq, Type: "thread_unbind", ChannelID: "G", Target: "R", Color: guildBinding(testGuild)})
	}
	st = with(bindOp(owner, 3, testGuild, "G", "R"), unbind(w.ids[1], 4))
	if !st.boundTo("G", "R") {
		t.Fatal("a member unbound a thread")
	}
	st = with(bindOp(owner, 3, testGuild, "G", "R"), unbind(owner, 4))
	if st.boundTo("G", "R") || !st.CanSeeIn("G", "general", x) {
		t.Fatal("the owner's unbind did not undo the binding")
	}
	// Bound to another guild: refused.
	if st = with(bindOp(owner, 3, "elsewhere", "T", "R")); len(st.ThreadBinds["T"]) != 0 {
		t.Fatal("a binding for another guild counted")
	}
}

// Stage 7 end to end: a thread started from a restricted channel is made
// under it and restricted with it; its opener reaches the allowed members sealed
// and never the excluded bot; so do its replies. Restricting a forum
// restricts the posts already under it.
func TestThreadOfRestrictedChannel(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, bot, guildID, ch := restrictedTrio(t, ctx)
	th, err := member.CreateThread(guildID, ch, "plans", "opening words", nil)
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return holds(t, owner, th.ID, "opening words") }, "the owner never got the sealed opener")
	for _, s := range []*Service{owner, member, bot} {
		if !s.channelRestricted(guildID, th.ID) {
			t.Fatal("a node holds the thread as open")
		}
	}
	if !domain.ThreadOf(th.ID, ch) {
		t.Fatal("the thread's id does not name its channel")
	}
	// A forged record naming no parent does not open it.
	owner.mu.RLock()
	if st := owner.govState[guildID]; !st.RestrictedIn(th.ID, "") {
		t.Fatal("the thread reads open without its record")
	}
	owner.mu.RUnlock()
	if _, err := owner.SendMessage(th.ID, "a reply", "", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return holds(t, member, th.ID, "a reply") }, "the member never got the reply")
	time.Sleep(time.Second)
	if bot.canSeeChannel(guildID, th.ID, bot.id.Fingerprint()) || holds(t, bot, th.ID, "opening words") || holds(t, bot, th.ID, "a reply") {
		t.Fatal("the excluded bot reads the thread")
	}

	// What goes to the whole guild names the thread but not what its opener
	// says.
	m := signedMsg(member, th.ID, "a secret opener")
	meta, err := member.threadAnnouncement(guildID, th, &m, true)
	if err != nil {
		t.Fatal(err)
	}
	wire, _ := json.Marshal(meta)
	if meta.Opener != nil || len(meta.OpenerSealed) == 0 || len(meta.Grant) == 0 || bytesContains(wire, []byte("a secret opener")) {
		t.Fatal("a restricted thread's announcement carries its opener in the clear")
	}

	// A forum with a post already in it, then restricted.
	forum, err := owner.CreateChannel(guildID, "board", "forum", "")
	if err != nil {
		t.Fatal(err)
	}
	post, err := owner.CreateThread(guildID, forum.ID, "older post", "hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.SetChannelAccess(guildID, forum.ID, ChanACL{View: AccessRule{Mode: accessDeny, Bots: true}, Send: AccessRule{Mode: accessOpen}}); err != nil {
		t.Fatal(err)
	}
	if !owner.channelRestricted(guildID, post.ID) {
		t.Fatal("restricting a forum did not restrict its post")
	}
	if err := owner.SetChannelAccess(guildID, post.ID, ChanACL{View: AccessRule{Mode: accessDeny, Bots: true}, Send: AccessRule{Mode: accessOpen}}); err == nil {
		t.Fatal("a thread took an access record of its own")
	}
}
