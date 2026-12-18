package bridge

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// shortGrace runs a test against a grace measured in milliseconds. The real one
// is ten seconds, and three of those per test is a minute of nothing.
func shortGrace(t *testing.T, d time.Duration) {
	t.Helper()
	prev := voiceOwnerGrace
	voiceOwnerGrace = d
	t.Cleanup(func() { voiceOwnerGrace = prev })
}

// shortBeat does the same for the heartbeat deadline and its last grace.
func shortBeat(t *testing.T, d time.Duration) {
	t.Helper()
	prev, prevConfirm := voiceBeatTimeout, voiceBeatConfirm
	voiceBeatTimeout, voiceBeatConfirm = d, d/2
	t.Cleanup(func() { voiceBeatTimeout, voiceBeatConfirm = prev, prevConfirm })
}

func owns(b *Bridge, channelID string) bool {
	v := b.voice()
	v.mu.Lock()
	defer v.mu.Unlock()
	_, ok := v.rooms[channelID]
	return ok
}

// The bug this exists to close: a browser tab closed mid-call left the node
// announcing "I am in this call" every three seconds for the life of the
// process, so everyone else held a media connection to a client that was not
// there. The stream that ended is the proof, and after a grace the call ends
// with it.
func TestAClosedClientEndsTheCallItStarted(t *testing.T) {
	shortGrace(t, 20*time.Millisecond)
	b := &Bridge{}
	b.noteVoiceOwner("study-hall", "tab-1")
	if !owns(b, "study-hall") {
		t.Fatal("the call was not recorded against the client that asked for it")
	}
	b.DropClient("tab-1")
	if !owns(b, "study-hall") {
		t.Fatal("the call ended the instant the stream dropped, with no grace at all")
	}
	time.Sleep(120 * time.Millisecond)
	if owns(b, "study-hall") {
		t.Error("the tab has been gone for six graces and the node still holds its call")
	}
}

// An EventSource redials on its own, and a laptop that sleeps for a moment
// looks exactly like a closed tab for a second or two. Neither is a hang-up.
func TestAReconnectingStreamKeepsItsCall(t *testing.T) {
	shortGrace(t, 80*time.Millisecond)
	b := &Bridge{}
	b.noteVoiceOwner("study-hall", "tab-1")
	b.DropClient("tab-1")
	time.Sleep(20 * time.Millisecond)
	b.AttachClient("tab-1") // the stream came back inside the grace
	time.Sleep(200 * time.Millisecond)
	if !owns(b, "study-hall") {
		t.Error("a stream that redialed inside the grace was hung up on anyway")
	}
}

// Leaving properly must take the ownership record with it, or a later drop of
// that same client id would try to leave a room nobody is in.
func TestLeavingForgetsTheOwner(t *testing.T) {
	b := &Bridge{}
	b.noteVoiceOwner("study-hall", "tab-1")
	b.forgetVoiceOwner("study-hall")
	if owns(b, "study-hall") {
		t.Error("a room left cleanly is still recorded as held by its client")
	}
}

// Every caller that worked before this existed must keep working. A shell that
// calls JoinVoice through the Go API names no client, owns nothing, and is
// never hung up on — which is what keeps the Android core alive across an
// Activity the OS destroyed while the call's foreground service runs on.
func TestAnAnonymousCallerIsNeverHungUpOn(t *testing.T) {
	shortGrace(t, 20*time.Millisecond)
	b := &Bridge{}
	b.noteVoiceOwner("study-hall", "")
	b.DropClient("")
	b.DropClient("tab-1")
	time.Sleep(120 * time.Millisecond)
	if owns(b, "study-hall") {
		t.Error("an unowned room was recorded as owned")
	}
}

// A second call from the same client while a grace is armed means that client
// is demonstrably alive; the pending hang-up is stale and must be called off.
func TestANewCallDisarmsAPendingHangUp(t *testing.T) {
	shortGrace(t, 80*time.Millisecond)
	b := &Bridge{}
	b.noteVoiceOwner("study-hall", "tab-1")
	b.DropClient("tab-1")
	time.Sleep(20 * time.Millisecond)
	b.noteVoiceOwner("back-room", "tab-1")
	time.Sleep(200 * time.Millisecond)
	if !owns(b, "study-hall") || !owns(b, "back-room") {
		t.Error("a client that just made a call was hung up on by a stale timer")
	}
}

// A call moved to a second window is that window's: the first one, which the
// call was taken from, closing afterwards must not end it.
func TestTheWindowACallWasTakenFromClosingLeavesItAlone(t *testing.T) {
	shortGrace(t, 20*time.Millisecond)
	b := &Bridge{}
	b.noteVoiceOwner("study-hall", "tab-1")
	b.noteVoiceOwner("study-hall", "tab-2") // "Take it here"
	b.DropClient("tab-1")
	time.Sleep(120 * time.Millisecond)
	if got := b.seatHolder("study-hall"); got != "tab-2" {
		t.Fatalf("the window the call was taken from closed and the seat is %q", got)
	}
	// …and when the window holding it goes, the room does end.
	b.DropClient("tab-2")
	time.Sleep(120 * time.Millisecond)
	if owns(b, "study-hall") {
		t.Error("the window holding the call has gone and the node still holds it")
	}
}

// A page that no longer holds the call — it was moved to another window — may
// still say goodbye (End call, or its pagehide). That must not pull the node
// out of the call under the page that does hold it.
func TestALeaveFromAPageWithoutTheSeatIsIgnored(t *testing.T) {
	b := &Bridge{}
	b.noteVoiceOwner("study-hall", "tab-2")
	if err := b.LeaveVoiceFrom("study-hall", "unload", "tab-1"); err != nil {
		t.Fatal(err)
	}
	if got := b.seatHolder("study-hall"); got != "tab-2" {
		t.Fatalf("a page without the seat took the call away: seat is %q", got)
	}
}

// A second window of the same node must not join a call the first window is
// in: the far side has one connection for the node, and the two windows took
// it from each other. A window that has closed holds nothing.
func TestASecondWindowIsToldTheCallIsElsewhere(t *testing.T) {
	b := &Bridge{}
	b.AttachClient("window-a")
	b.AttachClient("window-b")
	b.noteVoiceOwner("lounge", "window-a")
	if got := b.VoiceHeldElsewhere("window-b"); got != "lounge" {
		t.Fatalf("window B was not told the call is in window A: %q", got)
	}
	if got := b.VoiceHeldElsewhere("window-a"); got != "" {
		t.Fatalf("window A was told its own call is elsewhere: %q", got)
	}
	b.DropClient("window-a")
	if got := b.VoiceHeldElsewhere("window-b"); got != "" {
		t.Fatalf("a closed window still holds the call: %q", got)
	}
}

// The ghost: a frozen page can keep its /events stream open while nothing
// behind it runs. The stream never ends, so only the
// page's silence can tell. It stops beating, and the node gives its call up.
func TestAFrozenPageWithItsStreamOpenLosesTheCall(t *testing.T) {
	shortBeat(t, 40*time.Millisecond)
	b := &Bridge{}
	lostc := make(chan []string, 8)
	b.OnVoiceSeat = func(v VoiceSeats) {
		if len(v.Lost) > 0 {
			lostc <- v.Lost
		}
	}
	b.AttachClient("frozen")
	b.noteVoiceOwner("dm", "frozen")
	time.Sleep(200 * time.Millisecond)
	if owns(b, "dm") {
		t.Fatal("a page that has not beaten for five deadlines still holds the call")
	}
	select {
	case lost := <-lostc:
		if len(lost) != 1 || lost[0] != "dm" {
			t.Errorf("the other pages were told the wrong call was lost: %v", lost)
		}
	default:
		t.Error("the other pages were not told the call was lost, not left")
	}
}

// A core that hangs (stopped, or the machine busy) does not run its timers or
// answer the page, and when it wakes the deadline is already past. The page's
// beats were queued behind it and land at once: a beat inside the last grace
// keeps the call, which is the page's — it was the core that went quiet.
func TestABeatLandingAsAHungCoreWakesKeepsTheCall(t *testing.T) {
	shortBeat(t, 60*time.Millisecond) // a 30 ms last grace
	b := &Bridge{}
	b.AttachClient("tab")
	b.noteVoiceOwner("dm", "tab")
	time.Sleep(70 * time.Millisecond) // past the deadline, inside the grace
	b.VoiceBeat("tab", -1)
	time.Sleep(50 * time.Millisecond)
	if !owns(b, "dm") {
		t.Fatal("a beat inside the last grace did not save the call")
	}
	time.Sleep(200 * time.Millisecond)
	if owns(b, "dm") {
		t.Error("after one late beat the page went silent for good and still holds the call")
	}
}

// A live page keeps its call for as long as it beats, however long that is.
func TestABeatingPageKeepsItsCall(t *testing.T) {
	shortBeat(t, 60*time.Millisecond)
	b := &Bridge{}
	b.AttachClient("tab")
	b.noteVoiceOwner("dm", "tab")
	for i := 0; i < 8; i++ {
		time.Sleep(20 * time.Millisecond)
		if held := b.VoiceBeat("tab", -1); len(held) != 1 || held[0] != "dm" {
			t.Fatalf("beat %d: the page was told it holds %v", i, held)
		}
	}
	if !owns(b, "dm") {
		t.Error("a page beating every third of the deadline lost its call")
	}
	// A page whose call was taken hears it from its next beat.
	b.noteVoiceOwner("dm", "other")
	if held := b.VoiceBeat("tab", -1); len(held) != 0 {
		t.Errorf("a page whose call moved was told it still holds %v", held)
	}
}

// The desktop window takes its events over the native runtime and has no
// stream: it is never held to a deadline it may not be able to keep while
// minimised, and is the one window its node has.
func TestAPageWithoutAStreamIsNotHeldToTheBeat(t *testing.T) {
	shortBeat(t, 20*time.Millisecond)
	b := &Bridge{}
	b.noteVoiceOwner("dm", "desktop")
	time.Sleep(120 * time.Millisecond)
	if !owns(b, "dm") {
		t.Error("the desktop window lost its call for not beating")
	}
}

// Two pages answering the same ring at once: one gets the call, the other is
// refused rather than starting a second mesh on the same node. Asked to take
// it, it does, and the first is no longer the holder.
func TestASecondLivePageIsRefusedUnlessItTakesTheCall(t *testing.T) {
	b := &Bridge{}
	b.AttachClient("tab-1")
	b.AttachClient("tab-2")
	b.noteVoiceOwner("dm", "tab-1")
	err := b.claimSeat("dm", "tab-2", false, true)
	var coded *CodedError
	if !errors.As(err, &coded) || coded.Code != CodeHeldElsewhere {
		t.Fatalf("a second live page was let into a call the first holds: %v", err)
	}
	if err := b.claimSeat("dm", "tab-2", true, true); err != nil {
		t.Fatalf("taking the call here was refused: %v", err)
	}
	// A holder whose page has gone holds nothing anyone can use.
	b.DropClient("tab-1")
	if err := b.claimSeat("dm", "tab-3", false, true); err != nil {
		t.Errorf("a closed page's seat was defended: %v", err)
	}
}

// "Take it here" on a card that was stale — the call it offered has ended —
// must not place a new call. A take is only for a call that is up: held by a
// page and the node in the room.
func TestATakeOfACallThatIsNotUpIsRefused(t *testing.T) {
	b := &Bridge{}
	for _, c := range []struct {
		holder string
		joined bool
	}{{"", true}, {"tab-1", false}, {"", false}} {
		if c.holder != "" {
			b.noteVoiceOwner("dm", c.holder)
		} else {
			b.forgetVoiceOwner("dm")
		}
		var coded *CodedError
		if err := b.claimSeat("dm", "tab-2", true, c.joined); !errors.As(err, &coded) || coded.Code != CodeCallGone {
			t.Errorf("held by %q, node in the room %v: a take was let through: %v", c.holder, c.joined, err)
		}
	}
	// End to end: nobody is in the room, and the take joins nothing.
	sb := slotBridge(t)
	g, err := sb.CreateGuild("study")
	if err != nil || len(g.Channels) == 0 {
		t.Fatalf("guild: %v %+v", err, g)
	}
	err = sb.JoinVoiceFor(g.Channels[0].ID, "tab-2", true)
	var coded *CodedError
	if !errors.As(err, &coded) || coded.Code != CodeCallGone {
		t.Fatalf("a stale take answered %v", err)
	}
	if rooms := sb.svc.VoiceRoomIDs(); len(rooms) != 0 {
		t.Errorf("a stale take placed a call: the node is in %v", rooms)
	}
}

// A take and the old page's goodbye at the same moment: the leave must wait
// for the take to settle, then see the seat has moved and leave nothing.
func TestALeaveRacingATakeWaitsForIt(t *testing.T) {
	b := &Bridge{}
	b.noteVoiceOwner("dm", "tab-1")
	v := b.voice()
	v.claim.Lock() // tab-2's take, half done
	done := make(chan struct{})
	go func() {
		_ = b.LeaveVoiceFrom("dm", "unload", "tab-1")
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)
	b.noteVoiceOwner("dm", "tab-2") // the take writes its seat…
	v.claim.Unlock()                // …and is done
	<-done
	if got := b.seatHolder("dm"); got != "tab-2" {
		t.Fatalf("the old page's goodbye took the call from the page that took it: seat %q", got)
	}
}

// A seat for a room the node is no longer in — left some way that did not
// come through the page — is dropped, not kept alive by the page's beats.
func TestBeatsDoNotKeepASeatForARoomTheNodeLeft(t *testing.T) {
	b := slotBridge(t)
	g, err := b.CreateGuild("study")
	if err != nil || len(g.Channels) == 0 {
		t.Fatalf("guild: %v %+v", err, g)
	}
	ch := g.Channels[0].ID
	if err := b.JoinVoiceFor(ch, "tab-1", false); err != nil {
		t.Fatal(err)
	}
	if held := b.VoiceBeat("tab-1", -1); len(held) != 1 {
		t.Fatalf("in the call, the beat says it holds %v", held)
	}
	_ = b.svc.LeaveVoiceBecause(ch, "") // behind the seat's back
	if held := b.VoiceBeat("tab-1", -1); len(held) != 0 {
		t.Errorf("the node left the room and the page is told it holds %v", held)
	}
	if seats := b.VoiceSeatsNow().Seats; len(seats) != 0 {
		t.Errorf("seats for rooms the node is not in: %v", seats)
	}
}

// Signing out ends the session the seats belong to; none of them outlives it.
func TestSigningOutClearsTheSeats(t *testing.T) {
	b := slotBridge(t)
	g, err := b.CreateGuild("study")
	if err != nil || len(g.Channels) == 0 {
		t.Fatalf("guild: %v %+v", err, g)
	}
	if err := b.JoinVoiceFor(g.Channels[0].ID, "tab-1", false); err != nil {
		t.Fatal(err)
	}
	b.Logout()
	v := b.voice()
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.rooms)+len(v.silent)+len(v.pending) != 0 {
		t.Errorf("after sign-out: seats %v, %d silence timers, %d hang-up timers", v.rooms, len(v.silent), len(v.pending))
	}
}

// The core itself held up — b.mu taken by something slow for longer than the
// whole deadline — while the page kept beating into the queue. The eviction
// that fired meanwhile judges the page once it has the core, and a beat that
// landed while it waited keeps the call.
func TestABeatThatLandedWhileTheCoreWasHeldUpKeepsTheCall(t *testing.T) {
	shortBeat(t, 60*time.Millisecond) // a 30 ms last grace
	b := &Bridge{}
	b.AttachClient("tab")
	b.noteVoiceOwner("dm", "tab")
	b.mu.Lock() // the core, busy
	time.Sleep(150 * time.Millisecond)
	beat := make(chan []string, 1)
	go func() { beat <- b.VoiceBeat("tab", -1) }()
	time.Sleep(20 * time.Millisecond)
	b.mu.Unlock()
	if held := <-beat; len(held) != 1 || held[0] != "dm" {
		t.Fatalf("the page beat while the core was held up, and lost its call: %v", held)
	}
	if !owns(b, "dm") {
		t.Error("the seat is gone")
	}
}

// A beat is recorded only for a page that holds a call, and never for an id
// longer than any real one: the table of beats cannot be grown from outside.
func TestABeatFromAPageHoldingNothingIsNotRecorded(t *testing.T) {
	b, ch := roomBridge(t, "tab-1")
	b.VoiceBeat("stranger", -1)
	b.VoiceBeat(strings.Repeat("x", maxClientIDLen+1), -1)
	if held := b.VoiceBeat("tab-1", -1); len(held) != 1 || held[0] != ch {
		t.Fatalf("the holder's beat answered %v", held)
	}
	v := b.voice()
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.beat) != 1 {
		t.Fatalf("%d beats recorded, want the holder's alone", len(v.beat))
	}
	if _, ok := v.beat["tab-1"]; !ok {
		t.Fatal("the holder's beat is missing")
	}
}

// An id longer than any real one is refused, not read as "no page": joining
// with it would put the node in a call nobody holds and nothing times out.
func TestAnOverLongClientIDIsRefusedOnJoinAndLeave(t *testing.T) {
	b, ch := roomBridge(t, "tab-1")
	long := strings.Repeat("x", maxClientIDLen+1)
	if err := b.JoinVoiceFor(ch, long, false); !errors.Is(err, errClientIDTooLong) {
		t.Fatalf("join with an over-long id: %v", err)
	}
	if err := b.LeaveVoiceFrom(ch, "", long); !errors.Is(err, errClientIDTooLong) {
		t.Fatalf("leave with an over-long id: %v", err)
	}
	if got := b.seatHolder(ch); got != "tab-1" {
		t.Fatalf("the call is held by %q after the refused calls, want tab-1", got)
	}
}
