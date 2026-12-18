package mirror

import (
	"context"
	"testing"
	"time"
)

// blindNet is the network as Discord answers a bot that lost Read Message
// History in a channel: the request succeeds and carries no message.
type blindNet struct{ *fakeNet }

func (b blindNet) History(context.Context, RoomID, Cursor, int) ([]Event, Cursor, bool, error) {
	return nil, "", true, nil
}
func (b blindNet) Latest(_ context.Context, _ RoomID) (Cursor, error) { return Cursor(mid(5)), nil }

// Review 25, G1. The re-check took "the history came back empty" as
// "every message of the last week was deleted on Discord": 5 of 5 deleted
// before the fix.
func TestReview25EmptyHistoryDeletesTheWeek(t *testing.T) {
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

	// Nothing is deleted on Discord. The bot only loses its right to read
	// the channel's history, and the bridge starts again.
	w.net.ready = make(chan struct{})
	r := at(w.runner(t))
	r.ad = blindNet{w.net}
	start(t, r)
	time.Sleep(300 * time.Millisecond)
	gone := 0
	for i := 1; i <= 5; i++ {
		if s := w.core.find(mid(i)); s != nil && s.deleted {
			gone++
		}
	}
	if gone != 0 {
		t.Fatalf("%d of 5 mirrored messages deleted here, none deleted on Discord", gone)
	}
}

// A listing that misses a message nominates it; only the network's own
// "no such message" deletes it, and one re-check deletes at most
// reconcileDeletes.
type holeyNet struct {
	*fakeNet
	hide map[string]bool
}

func (h holeyNet) History(ctx context.Context, room RoomID, after Cursor, max int) ([]Event, Cursor, bool, error) {
	evs, next, done, err := h.fakeNet.History(ctx, room, after, max)
	out := evs[:0:0]
	for _, e := range evs {
		if !h.hide[e.ID] {
			out = append(out, e)
		}
	}
	return out, next, done, err
}

func TestReview25AbsenceOnlyNominates(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	at := func(r *Runner) *Runner {
		r.now = func() time.Time { return msg(0, "").Sent.Add(time.Hour) }
		return r
	}
	n := reconcileDeletes + 20
	stop := start(t, at(w.runner(t)))
	for i := 1; i <= n+1; i++ {
		w.net.post(msg(i, "m"))
		w.net.live(msg(i, "m"))
	}
	eventually(t, "all", func() bool { return w.cursor(t) == mid(n+1) })
	_ = stop()
	// Message 1 is missing from the listing but still on Discord; 2..n+1
	// are deleted on Discord.
	hide := map[string]bool{mid(1): true}
	for i := 2; i <= n+1; i++ {
		w.net.remove(tRemote, mid(i))
	}
	w.net.post(msg(n+2, "keeps the listing from being empty"))
	w.net.ready = make(chan struct{})
	r := at(w.runner(t))
	r.ad = holeyNet{w.net, hide}
	start(t, r)
	eventually(t, "the re-check", func() bool { return w.cursor(t) == mid(n+2) })
	// The re-check deletes one message at a time after the cursor has
	// moved, so wait for the cap, then give it room to overshoot.
	deleted := func() int {
		gone := 0
		for i := 2; i <= n+1; i++ {
			if w.core.find(mid(i)).deleted {
				gone++
			}
		}
		return gone
	}
	eventually(t, "the capped deletes", func() bool { return deleted() >= reconcileDeletes })
	time.Sleep(200 * time.Millisecond)
	if s := w.core.find(mid(1)); s.deleted {
		t.Fatal("a message missing only from the listing was deleted")
	}
	if gone := deleted(); gone != reconcileDeletes {
		t.Fatalf("%d deleted in one re-check, want the cap %d", gone, reconcileDeletes)
	}
}
