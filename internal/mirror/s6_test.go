package mirror

import (
	"slices"
	"strconv"
	"testing"
	"time"
)

// S6 (docs/DISCORD-BRIDGE.md 13): reactions, pins, threads, forums, and the
// re-check of 4.5 with "Re-check this channel".

// mirrored starts a runner whose clock is an hour after message 0, posts
// messages 1..n live, and waits until all are sent.
func mirrored(t *testing.T, w *world, n int) (stop func() error, r *Runner) {
	t.Helper()
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	r = w.runner(t)
	r.now = func() time.Time { return msg(0, "").Sent.Add(time.Hour) }
	stop = start(t, r)
	for i := 1; i <= n; i++ {
		w.net.post(msg(i, "said "+mid(i)))
		w.net.live(msg(i, "said "+mid(i)))
	}
	eventually(t, "the messages", func() bool { return w.cursor(t) == mid(n) })
	return stop, r
}

// target is the Concord id a remote message was sent as.
func (w *world) target(r *Runner, n int) string {
	id, _ := w.core.OnceMessageID(tChannel, r.SendID(tRemote, mid(n), 0))
	return id
}

func TestTallyDebounce(t *testing.T) {
	w := newWorld(t)
	_, r := mirrored(t, w, 1)
	r.tallyWait = 300 * time.Millisecond
	// A storm: forty reactions in a moment.
	for i := 1; i <= 40; i++ {
		w.net.setState(mid(1), MsgState{Counts: map[string]int{"👍": i}})
		w.net.live(Event{Kind: KindReact, Room: tRemote, ID: mid(1)})
	}
	eventually(t, "the last count", func() bool {
		tl, _ := w.core.lastTally(w.target(r, 1))
		return tl.Counts["👍"] == 40
	})
	_, n := w.core.lastTally(w.target(r, 1))
	w.net.mu.Lock()
	reads := w.net.reads
	w.net.mu.Unlock()
	// The first is read at once, the rest after the wait: two reads, two
	// tallies at most, never forty.
	if n > 2 || reads > 2 {
		t.Fatalf("%d tallies from %d reads for one storm, want at most 2", n, reads)
	}
	// The same counts again send nothing.
	time.Sleep(350 * time.Millisecond)
	w.net.live(Event{Kind: KindReact, Room: tRemote, ID: mid(1)})
	time.Sleep(100 * time.Millisecond)
	if _, m := w.core.lastTally(w.target(r, 1)); m != n {
		t.Fatalf("an unchanged count was sent again (%d, then %d)", n, m)
	}
}

func TestTallyNotForUnmirroredMessage(t *testing.T) {
	w := newWorld(t)
	mirrored(t, w, 1)
	w.net.setState(mid(77), MsgState{Counts: map[string]int{"👍": 3}})
	w.net.live(Event{Kind: KindReact, Room: tRemote, ID: mid(77)})
	time.Sleep(80 * time.Millisecond)
	w.core.mu.Lock()
	defer w.core.mu.Unlock()
	if len(w.core.tallies) != 0 {
		t.Fatalf("a tally for a message never mirrored: %+v", w.core.tallies)
	}
}

func TestPinFollowsDiscord(t *testing.T) {
	w := newWorld(t)
	_, r := mirrored(t, w, 2)
	w.net.mu.Lock()
	w.net.pins = map[RoomID][]string{tRemote: {mid(2)}}
	w.net.mu.Unlock()
	w.net.setState(mid(2), MsgState{Pinned: true})
	w.net.live(Event{Kind: KindPins, Room: tRemote})
	eventually(t, "the pin", func() bool { tl, _ := w.core.lastTally(w.target(r, 2)); return tl.Pin })
	// Unpinned on Discord: unpinned here.
	w.net.mu.Lock()
	w.net.pins = map[RoomID][]string{}
	w.net.mu.Unlock()
	w.net.setState(mid(2), MsgState{})
	w.net.live(Event{Kind: KindPins, Room: tRemote})
	eventually(t, "the unpin", func() bool { tl, n := w.core.lastTally(w.target(r, 2)); return n == 2 && !tl.Pin })
	if _, n := w.core.lastTally(w.target(r, 1)); n != 0 {
		t.Fatal("a message whose pin did not change had its state sent")
	}
}

const tThread = RoomID("1300000000000000500")

func TestThreadOpenedOnFirstMessage(t *testing.T) {
	w := newWorld(t)
	_, r := mirrored(t, w, 1)
	w.net.mu.Lock()
	w.net.threads = []Thread{{ID: tThread, Parent: tRemote, Name: "Exam questions"}}
	w.net.mu.Unlock()
	// Made on Discord: nothing yet.
	w.net.live(Event{Kind: KindThread, Room: tThread, Parent: tRemote})
	time.Sleep(60 * time.Millisecond)
	w.core.mu.Lock()
	n := len(w.core.opened)
	w.core.mu.Unlock()
	if n != 0 {
		t.Fatal("a thread was opened before anything was said in it")
	}
	// Its first message opens it, under the room, and lands in it.
	in := msg(501, "first in the thread")
	in.Room, in.Parent = tThread, tRemote
	w.net.post(in)
	w.net.live(in)
	second := msg(502, "second")
	second.Room, second.Parent = tThread, tRemote
	w.net.post(second)
	w.net.live(second)
	eventually(t, "both in the thread", func() bool {
		a, b := w.core.find(mid(501)), w.core.find(mid(502))
		return a != nil && b != nil
	})
	ch := r.threadChannel(tChannel, tThread)
	w.core.mu.Lock()
	o := w.core.opened[ch]
	opened := len(w.core.opened)
	w.core.mu.Unlock()
	if opened != 1 || o.n != 1 || o.parent != tChannel || o.title != "Exam questions" {
		t.Fatalf("opened %d threads; this one %+v", opened, o)
	}
	if s := w.core.find(mid(501)); s.channel != ch {
		t.Fatalf("the thread's message went to %s, not the thread %s", s.channel, ch)
	}
	// The same remote thread is the same thread here on every start.
	if again := w.runner(t).threadChannel(tChannel, tThread); again != ch {
		t.Fatal("a thread's id here is not derived")
	}
	// A thread's cursor is its own; the room's did not move.
	if w.cursor(t) != mid(1) {
		t.Fatalf("the room's cursor moved to %s", w.cursor(t))
	}
}

func TestThreadFoundAfterDowntime(t *testing.T) {
	w := newWorld(t)
	stop, _ := mirrored(t, w, 1)
	_ = stop()
	// While the bridge was off a thread was made and written in.
	w.net.mu.Lock()
	w.net.threads = []Thread{{ID: tThread, Parent: tRemote, Name: "While away"}}
	w.net.mu.Unlock()
	in := msg(501, "said while away")
	in.Room = tThread
	w.net.post(in)
	w.net.ready = make(chan struct{})
	r := w.runner(t)
	r.now = func() time.Time { return msg(0, "").Sent.Add(time.Hour) }
	start(t, r)
	eventually(t, "the thread's message", func() bool { return w.core.find(mid(501)) != nil })
}

func TestForumPostCarriesTags(t *testing.T) {
	w := newWorld(t)
	_, r := mirrored(t, w, 1)
	w.net.mu.Lock()
	w.net.threads = []Thread{{ID: tThread, Parent: tRemote, Name: "Crash on start", Tags: []string{"Bug", "Windows"}}}
	w.net.mu.Unlock()
	post := msg(500, "It crashes.") // a forum post's first message has the post's id
	post.Room, post.Parent = tThread, tRemote
	w.net.post(post)
	w.net.live(post)
	eventually(t, "the post", func() bool { return w.core.find(mid(500)) != nil })
	w.core.mu.Lock()
	o := w.core.opened[r.threadChannel(tChannel, tThread)]
	w.core.mu.Unlock()
	if o.title != "Crash on start" || !slices.Equal(o.tags, []string{"Bug", "Windows"}) {
		t.Fatalf("opened %+v", o)
	}
}

func TestRecheckFindsOfflineDeleteEditPin(t *testing.T) {
	w := newWorld(t)
	stop, r := mirrored(t, w, 5)
	_ = stop()
	// While the bridge is off: 2 deleted, 3 edited, 4 pinned and reacted to.
	w.net.remove(tRemote, mid(2))
	w.net.edit(tRemote, mid(3), "said better", msg(3, "").Sent.Add(10*time.Minute))
	w.net.mu.Lock()
	w.net.pins = map[RoomID][]string{tRemote: {mid(4)}}
	w.net.mu.Unlock()
	w.net.setState(mid(4), MsgState{Pinned: true, Counts: map[string]int{"🔥": 2}})
	w.net.ready = make(chan struct{})
	r2 := w.runner(t)
	r2.now = r.now
	start(t, r2)
	eventually(t, "the delete, the edit and the pin", func() bool {
		d, e := w.core.find(mid(2)), w.core.find(mid(3))
		tl, _ := w.core.lastTally(w.target(r, 4))
		return d != nil && d.deleted && e != nil && e.content == "said better" && tl.Pin && tl.Counts["🔥"] == 2
	})
	for _, i := range []int{1, 5} {
		if _, n := w.core.lastTally(w.target(r, i)); n != 0 {
			t.Fatalf("%d had a state sent", i)
		}
	}
}

func TestRecheckWindowBounds(t *testing.T) {
	w := newWorld(t)
	stop, _ := mirrored(t, w, 30)
	_ = stop()
	// Ten days on, 5 and 25 are deleted: both older than the week a start
	// reads again.
	ten := func() time.Time { return msg(0, "").Sent.Add(10 * 24 * time.Hour) }
	w.net.remove(tRemote, mid(5))
	w.net.remove(tRemote, mid(25))
	w.net.ready = make(chan struct{})
	r2 := w.runner(t)
	r2.now = ten
	stop = start(t, r2)
	time.Sleep(100 * time.Millisecond)
	if w.core.find(mid(5)).deleted || w.core.find(mid(25)).deleted {
		t.Fatal("a start read further back than its week")
	}
	_ = stop()
	// The owner re-checks from message 20's time: 25 is found, 5 is not.
	w.core.mu.Lock()
	w.core.policy.Rooms[0].Recheck = msg(20, "").Sent.Unix()
	w.core.policy.Rooms[0].RecheckAt = ten().Unix()
	w.core.mu.Unlock()
	w.net.ready = make(chan struct{})
	r3 := w.runner(t)
	r3.now = ten
	stop = start(t, r3)
	eventually(t, "25's delete", func() bool { return w.core.find(mid(25)).deleted })
	time.Sleep(50 * time.Millisecond)
	if w.core.find(mid(5)).deleted {
		t.Fatal("the re-check read before the time the owner chose")
	}
	_ = stop()
	// Done once: a restart with the same request reads nothing again.
	v, ok, _ := w.st.MirrorSecret(secretRecheck + string(tRemote))
	if !ok || string(v) != strconv.FormatInt(ten().Unix(), 10) {
		t.Fatalf("the re-check was not recorded as done: %q", v)
	}
	w.net.mu.Lock()
	before := w.net.history
	w.net.mu.Unlock()
	w.net.ready = make(chan struct{})
	r4 := w.runner(t)
	r4.now = ten
	start(t, r4)
	time.Sleep(100 * time.Millisecond)
	w.net.mu.Lock()
	after := w.net.history
	w.net.mu.Unlock()
	// A start reads the catch-up page; the re-check of the range (eleven
	// pages at most of the fake's size) is not done again.
	if after-before > 3 {
		t.Fatalf("%d pages read after a restart: the re-check ran twice", after-before)
	}

}
