package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// The notices for keys off a contact's chain are bounded per 1:1: a peer that
// can put keys into a conversation cannot fill it, or this device's settings,
// with lines.
func TestStrangerNoticesAreCappedPerDM(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	noted := map[string]int64{}
	n := 0
	for i := 0; i < 50; i++ {
		if admitStranger(noted, "dm-1", fmt.Sprintf("key-%d", i), now) {
			n++
		}
	}
	if n != strangerNoticesPerDM {
		t.Fatalf("%d notices in one DM, want the cap %d", n, strangerNoticesPerDM)
	}
	if !admitStranger(noted, "dm-2", "key-0", now) {
		t.Fatal("another DM's first notice was refused")
	}
	if admitStranger(noted, "dm-2", "key-0", now) {
		t.Fatal("the same key in the same DM was noted twice")
	}
	if len(noted) > strangerNoticesPerDM+1 {
		t.Fatalf("%d entries kept, want at most %d", len(noted), strangerNoticesPerDM+1)
	}
}

// The cap is a count per window of time, not of keys still present: a peer
// that adds a key, drops it and adds another gets no more lines than one that
// adds them all at once. Once the window has passed, keys that left are
// forgotten and a new one is told about again.
func TestStrangerNoticeCapHoldsAcrossChurnUntilTheWindowPasses(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	noted := map[string]int64{}
	n := 0
	for i := 0; i < 50; i++ {
		at := now.Add(time.Duration(i) * time.Minute)
		key := fmt.Sprintf("churn-%d", i)
		pruneStrangers(noted, "dm-1", map[string]bool{key: true}, at)
		if admitStranger(noted, "dm-1", key, at) {
			n++
		}
	}
	if n != strangerNoticesPerDM {
		t.Fatalf("%d notices from churning keys, want the cap %d", n, strangerNoticesPerDM)
	}

	later := now.Add(strangerNoticeWindow + time.Hour)
	if !pruneStrangers(noted, "dm-1", map[string]bool{"stays": true}, later) {
		t.Fatal("pruning keys that left a window ago reported no change")
	}
	if !admitStranger(noted, "dm-1", "stays", later) {
		t.Fatal("a new key was refused after the window passed")
	}
	// A key still present is never told about twice, however old its notice.
	much := later.Add(10 * strangerNoticeWindow)
	pruneStrangers(noted, "dm-1", map[string]bool{"stays": true}, much)
	if admitStranger(noted, "dm-1", "stays", much) {
		t.Fatal("a key still in the DM was told about again")
	}
}

// The earlier stored form (a list of "dm|key") still reads: those keys are
// known, so they are not told about again, and they do not count against the
// window.
func TestStrangerNotesReadTheOldList(t *testing.T) {
	noted := decodeStrangerNotes(`["dm-1|old"]`)
	now := time.Unix(1_800_000_000, 0)
	if admitStranger(noted, "dm-1", "old", now) {
		t.Fatal("a key from the old list was told about again")
	}
	for i := 0; i < strangerNoticesPerDM; i++ {
		if !admitStranger(noted, "dm-1", fmt.Sprintf("k%d", i), now) {
			t.Fatalf("notice %d refused: the old entry counted against the window", i)
		}
	}
	if got := decodeStrangerNotes(`{"dm-1|a":5}`); got["dm-1|a"] != 5 {
		t.Fatalf("new form did not round-trip: %v", got)
	}
	if got := decodeStrangerNotes(`garbage`); len(got) != 0 {
		t.Fatalf("garbage decoded to %v", got)
	}
}

// The send side holds the same gates the receivers do for every posted kind,
// so a row nobody else will keep is never shown on the sender's own device:
// a "system" or "call-missed" row from a member without the right, into an
// announcement channel, is refused and not stored; and under slow mode a
// second row of a kind inside the interval is refused the same way.
func TestSendSideGatesMatchReceiveForEveryPostedKind(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner := startService(t, ctx)
	member := startService(t, ctx)
	g := guildWith(t, owner, member)
	ch := g.Channels[0].ID
	member.mu.Lock()
	member.guilds[g.ID].Channels[0].Type = "announcement"
	member.mu.Unlock()

	stored := func(m domain.Message) bool {
		_, ok, _ := member.store.MessageByID(m.ID)
		return ok
	}
	for _, kind := range []string{"system", "call-missed", "invite"} {
		m, err := member.send(ch, "row of "+kind, kind, "")
		if err == nil {
			t.Errorf("a %q row from a member without the right was sent into an announcement channel", kind)
		}
		if m.ID != "" && stored(m) {
			t.Errorf("a %q row the receivers drop was kept on the sender", kind)
		}
	}
	if _, err := owner.send(ch, "owner notice", "system", ""); err != nil {
		t.Fatalf("the owner's own system row was refused: %v", err)
	}

	member.mu.Lock()
	member.guilds[g.ID].Channels[0].Type = ""
	st := member.govState[g.ID]
	if st.SlowMode == nil {
		st.SlowMode = map[string]int64{}
	}
	st.SlowMode[ch] = 60
	member.govState[g.ID] = st
	member.mu.Unlock()
	if _, err := member.send(ch, "first", "", ""); err != nil {
		t.Fatalf("the first message under slow mode: %v", err)
	}
	// (The member's own join notice has already used the "system" slot.)
	if _, err := member.send(ch, "missed:abc", "call-missed", ""); err != nil {
		t.Fatalf("a first call-missed row was refused: each kind is paced on its own: %v", err)
	}
	if m, err := member.send(ch, "missed:abd", "call-missed", ""); err == nil || (m.ID != "" && stored(m)) {
		t.Error("a second call-missed row inside the interval was sent")
	}
	if m, err := member.send(ch, "joined again", "system", ""); err == nil || (m.ID != "" && stored(m)) {
		t.Error("a second system row inside the interval was sent")
	}
}

// A reminder the gates refuse for good is marked as announced, not retried
// on every tick for the whole window.
func TestEventReminderRefusedByAGateIsNotRetried(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner := startService(t, ctx)
	member := startService(t, ctx)
	g := guildWith(t, owner, member)
	ch := g.Channels[0]
	member.mu.Lock()
	member.guilds[g.ID].Channels[0].Type = "announcement"
	member.mu.Unlock()
	ev := domain.Event{ID: domain.NewID(), GuildID: g.ID, Title: "Standup", LocationChannelID: ch.ID,
		StartUnix: time.Now().Add(time.Minute).Unix()}
	member.announceEventStart(ev)
	if done, err := member.store.EventAnnounced(ev.ID); err != nil || !done {
		t.Fatalf("a reminder refused by the announcement gate was left to retry (done=%v err=%v)", done, err)
	}
}
