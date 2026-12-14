package mirror

import (
	"slices"
	"testing"
	"time"
)

// The tests of S5 (docs/DISCORD-BRIDGE.md 13): a mirror that continues
// where the guild's archive ends, and a pause that loses nothing.

func TestContinueFromArchiveNoGapNoOverlap(t *testing.T) {
	w := newWorld(t)
	// The server as Discord holds it: the 100 messages the archive has,
	// then 500 written since the export.
	for i := 1; i <= 600; i++ {
		w.net.post(msg(i, "m"))
	}
	// The owner's device read the archive's last page and signed its last
	// id into the policy; the bridge has no cursor of its own yet.
	w.core.policy.Rooms[0].From = mid(100)
	w.net.onPage = func(n int) {
		if n == 3 {
			// Discord delivers one live mid catch-up, and a new one.
			go func() {
				w.net.live(msg(350, "m"))
				w.net.post(msg(601, "new"))
				w.net.live(msg(601, "new"))
			}()
		}
	}
	start(t, w.runner(t))
	eventually(t, "the catch-up", func() bool { return w.cursor(t) == mid(601) })
	if got := w.core.mids(); !slices.Equal(got, span(101, 601)) {
		t.Fatalf("got %d messages, want 101..601 once each in order (first %v)", len(got), got[:min(len(got), 3)])
	}
}

func TestArchiveStartReadOnlyOnce(t *testing.T) {
	// Once the bridge has its own cursor, an edition of the policy with an
	// older start moves nothing back: the bridge's cursor rules.
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(5)); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 6; i++ {
		w.net.post(msg(i, "m"))
	}
	w.core.policy.Rooms[0].From = mid(1)
	start(t, w.runner(t))
	eventually(t, "6", func() bool { return w.cursor(t) == mid(6) })
	time.Sleep(30 * time.Millisecond)
	if got := w.core.mids(); !slices.Equal(got, want(6)) {
		t.Fatalf("got %v, want only 6", got)
	}
}

func TestPauseResumeLosesNothing(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	r := w.runner(t)
	r.tick = 10 * time.Millisecond
	start(t, r)
	for i := 1; i <= 3; i++ {
		w.net.post(msg(i, "before"))
		w.net.live(msg(i, "before"))
	}
	eventually(t, "1..3", func() bool { return w.cursor(t) == mid(3) })

	setState := func(s string) {
		w.core.mu.Lock()
		w.core.policy.State = s
		w.core.mu.Unlock()
	}
	setState("paused")
	eventually(t, "the pause", r.paused)
	// While paused: some arrive live, some only on Discord (the gateway
	// dropped them).
	for i := 4; i <= 60; i++ {
		w.net.post(msg(i, "while paused"))
		if i%3 != 0 {
			w.net.live(msg(i, "while paused"))
		}
	}
	time.Sleep(50 * time.Millisecond)
	if got := w.core.mids(); !slices.Equal(got, span(1, 3)) {
		t.Fatalf("sent while paused: %d messages", len(got))
	}
	last := 60
	setState("on")
	eventually(t, "the catch-up after resume", func() bool { return w.cursor(t) == mid(last) })
	w.net.post(msg(last+1, "after"))
	w.net.live(msg(last+1, "after"))
	eventually(t, "the next live one", func() bool { return w.cursor(t) == mid(last+1) })
	if got := w.core.mids(); !slices.Equal(got, span(1, last+1)) {
		t.Fatalf("got %d messages, want 1..%d once each in order", len(got), last+1)
	}
}

// edit changes a message on the network, as an edit made while nobody
// was listening.
func (f *fakeNet) edit(room RoomID, id, text string, at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, e := range f.msgs[room] {
		if e.ID == id {
			f.msgs[room][i].Text, f.msgs[room][i].Edited = text, at
		}
	}
}

func TestRoomNamedWithoutArchiveStartsAtItsMoment(t *testing.T) {
	w := newWorld(t)
	for i := 1; i <= 60; i++ {
		w.net.post(msg(i, "m"))
	}
	// Named at the moment message 50 was written, the bridge first started
	// later: everything from 50 on arrives, nothing before (an import
	// beside it stops at the same id, app.TestReimportBesideMirrorNoDuplicates).
	w.core.policy.Rooms[0].Since = msg(50, "").Sent.Unix()
	start(t, w.runner(t))
	eventually(t, "60", func() bool { return w.cursor(t) == mid(60) })
	if got := w.core.mids(); !slices.Equal(got, span(50, 60)) {
		t.Fatalf("got %v, want 50..60", got)
	}
}

func TestReconcileAfterDowntime(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	at := func(r *Runner) *Runner {
		r.now = func() time.Time { return msg(0, "").Sent.Add(time.Hour) }
		return r
	}
	stop := start(t, at(w.runner(t)))
	for i := 1; i <= 5; i++ {
		w.net.post(msg(i, "said "+mid(i)))
		w.net.live(msg(i, "said "+mid(i)))
	}
	eventually(t, "1..5", func() bool { return w.cursor(t) == mid(5) })
	_ = stop()

	// While the bridge is off: 2 is deleted, 3 edited, 6 written.
	w.net.remove(tRemote, mid(2))
	w.net.edit(tRemote, mid(3), "said better", msg(3, "").Sent.Add(10*time.Minute))
	w.net.post(msg(6, "new"))
	w.net.ready = make(chan struct{})
	start(t, at(w.runner(t)))
	eventually(t, "6", func() bool { return w.cursor(t) == mid(6) })
	eventually(t, "the delete and the edit", func() bool {
		d, e := w.core.find(mid(2)), w.core.find(mid(3))
		return d != nil && d.deleted && e != nil && e.content == "said better"
	})
	for _, i := range []int{1, 4, 5} {
		if s := w.core.find(mid(i)); s.deleted || len(s.edits) != 0 {
			t.Fatalf("%d was touched: %+v", i, s)
		}
	}
	if got := w.core.mids(); !slices.Equal(got, span(1, 6)) {
		t.Fatalf("sent %v, want 1..6 once each", got)
	}
}

func TestReconcileStaysInsideItsWindow(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	stop := start(t, w.runner(t))
	w.net.post(msg(1, "old"))
	w.net.live(msg(1, "old"))
	eventually(t, "1", func() bool { return w.cursor(t) == mid(1) })
	_ = stop()
	// Eight days later: its delete is older than the window and not seen.
	w.net.remove(tRemote, mid(1))
	w.net.ready = make(chan struct{})
	r := w.runner(t)
	r.now = func() time.Time { return msg(1, "").Sent.Add(8 * 24 * time.Hour) }
	start(t, r)
	time.Sleep(80 * time.Millisecond)
	if s := w.core.find(mid(1)); s.deleted {
		t.Fatal("a delete outside the window was applied; the window is not what the doc says")
	}
}

func TestNewDiscordChannelsReported(t *testing.T) {
	w := newWorld(t)
	w.core.policy.Skip = []string{"1300000000000000903"}
	w.net.rooms = []Room{
		{ID: tRemote, Name: "general", Kind: "text"},
		{ID: "1300000000000000901", Name: "exam-prep", Kind: "text"},
		{ID: "1300000000000000902", Name: "staff", Kind: "text", Private: true},
		{ID: "1300000000000000903", Name: "declined", Kind: "text"},
		{ID: "1300000000000000904", Name: "Voice", Kind: ""},
		{ID: "1300000000000000905", Name: "help", Kind: "forum", Tags: []string{"Bug", " Bug", "Idea\u202e"}},
		{ID: "1300000000000000906", Name: "news‮", Kind: "announcement"},
	}
	start(t, w.runner(t))
	eventually(t, "the status", func() bool {
		w.core.mu.Lock()
		defer w.core.mu.Unlock()
		return w.core.status != nil
	})
	w.core.mu.Lock()
	got := w.core.status.New
	w.core.mu.Unlock()
	// A forum is offered since S6, with its tags cleaned.
	if len(got) != 4 || got[0].Name != "exam-prep" || got[1].Remote != "1300000000000000902" || !got[1].Private ||
		got[2].Kind != "forum" || !slices.Equal(got[2].Tags, []string{"Bug", "Idea"}) ||
		got[3].Kind != "announcement" || got[3].Name != "news" {
		t.Fatalf("new rooms: %+v", got)
	}
}
