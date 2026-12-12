package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
)

func bindOp(id *identity.Identity, seq uint64, guild, thread, parent string) govOp {
	return signOp(id, govOp{Seq: seq, Type: "thread_bind", ChannelID: thread, Target: parent, Color: guildBinding(guild)})
}

// Stage 7: a thread is read by who may read every parent it has, by record or
// by binding. A binding, honest or not, can only narrow that.
func TestThreadAccessIntersection(t *testing.T) {
	w := newWorld(t, 5)
	owner := w.ids[0]
	a, b, x := w.fps[1], w.fps[2], w.fps[3] // a in R only, b in R and R2, x in R2 only
	r := ChanACL{View: AccessRule{Mode: accessOnly, AllowPeople: []string{a, b}}, Send: AccessRule{Mode: accessOpen}}
	r2 := ChanACL{View: AccessRule{Mode: accessOnly, AllowPeople: []string{b, x}}, Send: AccessRule{Mode: accessOpen}}
	base := []govOp{accessOp(owner, 1, testGuild, "R", r), accessOp(owner, 2, testGuild, "R2", r2)}

	// By record alone: the thread follows R.
	st := replayIn(owner, base)
	if !st.RestrictedIn("T", "R") || !st.CanSeeIn("T", "R", a) || st.CanSeeIn("T", "R", x) {
		t.Fatal("a thread did not follow its record's parent")
	}
	// A forged record re-parenting T onto an open channel cannot open it
	// once T is bound to R.
	st = replayIn(owner, append(base, bindOp(w.ids[1], 3, testGuild, "T", "R")))
	if !st.RestrictedIn("T", "open") || st.CanSeeIn("T", "open", x) || !st.CanSeeIn("T", "open", a) {
		t.Fatal("a forged record opened a bound thread")
	}
	// x, outside R, cannot bind T at all (it cannot read T), backdated or not.
	for _, seq := range []uint64{0, 9} {
		st = replayIn(owner, append(append([]govOp(nil), base...), bindOp(w.ids[3], seq, testGuild, "T", "R2")))
		if st.CanSeeIn("T", "R", x) {
			t.Fatalf("an outsider's binding (Seq %d) let them into the thread", seq)
		}
		if !st.CanSeeIn("T", "R", a) {
			t.Fatalf("an outsider's binding (Seq %d) narrowed the thread", seq)
		}
	}
	// b, in both, binds T to R2 as well: T narrows to R and R2. Nobody gains.
	st = replayIn(owner, append(base, bindOp(w.ids[1], 3, testGuild, "T", "R"), bindOp(w.ids[2], 4, testGuild, "T", "R2")))
	if st.CanSeeIn("T", "R", x) || st.CanSeeIn("T", "R", a) || !st.CanSeeIn("T", "R", b) {
		t.Fatalf("a second binding did not narrow: binds %v", st.ThreadBinds["T"])
	}
	// No chains, no binding a channel to itself, bounded per thread.
	st = replayIn(owner, append(base, bindOp(owner, 3, testGuild, "R", "R2"), bindOp(owner, 4, testGuild, "T2", "R"), bindOp(owner, 5, testGuild, "T2", "T2")))
	if st.boundTo("T2", "R") {
		t.Fatal("bound a thread to a channel that is itself bound")
	}
	ops := append([]govOp(nil), base...)
	for i := 0; i < maxThreadBinds+3; i++ {
		ops = append(ops, bindOp(owner, uint64(10+i), testGuild, "T3", string(rune('a'+i))))
	}
	if st = replayIn(owner, ops); len(st.ThreadBinds["T3"]) > maxThreadBinds {
		t.Fatalf("a thread took %d bindings", len(st.ThreadBinds["T3"]))
	}
	// A binding on a channel that is not a thread (its record names no
	// parent) changes nothing: an open channel cannot be closed this way.
	st = replayIn(owner, append(base, bindOp(w.ids[2], 3, testGuild, "general", "R")))
	if st.RestrictedIn("general", "") || !st.CanSeeIn("general", "", x) {
		t.Fatal("a binding closed a top-level channel")
	}
	// Bound to another guild: refused.
	if st = replayIn(owner, append(base, bindOp(owner, 3, "elsewhere", "T", "R"))); len(st.ThreadBinds["T"]) != 0 {
		t.Fatal("a binding for another guild counted")
	}
}

// Stage 7 end to end: a thread started from a restricted channel is bound to
// it and restricted with it; its opener reaches the allowed members sealed
// and never the excluded bot; so do its replies. Restricting a forum binds
// the posts already under it.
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
	waitUntil(t, 10*time.Second, func() bool {
		owner.mu.RLock()
		defer owner.mu.RUnlock()
		return owner.govState[guildID].boundTo(th.ID, ch)
	}, "the thread was never bound")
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
	owner.mu.RLock()
	bound := owner.govState[guildID].boundTo(post.ID, forum.ID)
	owner.mu.RUnlock()
	if !bound || !owner.channelRestricted(guildID, post.ID) {
		t.Fatal("restricting a forum did not bind and restrict its post")
	}
	if err := owner.SetChannelAccess(guildID, post.ID, ChanACL{View: AccessRule{Mode: accessDeny, Bots: true}, Send: AccessRule{Mode: accessOpen}}); err == nil {
		t.Fatal("a thread took an access record of its own")
	}
}
