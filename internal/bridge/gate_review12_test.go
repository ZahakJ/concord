package bridge

import (
	"context"
	"testing"
)

// Review 12, H1 (fixed: these fail if it comes back). The exit check in Dispatch compares session counts to catch
// a session that started behind the gate while a call was running. The
// lock-free refusal answers a count of 0, so in a process whose first session
// starts that way, a call that entered before it (count 0) passes the check.
func TestReview12HoldMasksASessionStartedBehindTheGate(t *testing.T) {
	b0 := slotBridge(t)
	slotID, u := newSecret()
	if err := b0.EnrolDeviceSecret(slotID, clone(u), ""); err != nil {
		t.Fatal(err)
	}
	b0.Close()
	b := New(context.Background()) // a new process: no session yet
	t.Cleanup(b.Close)
	_ = b.SetForeground(false)

	shut, before := b.gateShutsAt("Guilds") // a call enters: no session, gate open
	if shut || before != 0 {
		t.Fatalf("entry: shut=%v starts=%d", shut, before)
	}
	// The fingerprint opens a session in the background: the gate closes on it.
	if err := b.UseDeviceSecret(slotID, clone(u)); err != nil {
		t.Fatal(err)
	}
	if !b.gated.Load() {
		t.Fatal("the session did not start gated")
	}
	shutNow, now := b.gateShutsAt("Guilds")
	if !(shutNow && now != before) {
		t.Fatalf("without a hold the exit check must refuse: shut=%v starts=%d", shutNow, now)
	}
	b.HoldGate() // screen-off, engage still queued
	shutNow, now = b.gateShutsAt("Guilds")
	if shutNow && now != before {
		return
	}
	t.Errorf("H1: under a hold the exit check sees shut=%v starts=%d (entry %d): Dispatch returns the call's result", shutNow, now, before)
}

// Review 12, H2. The other face of the same shortcut: on a session already
// open, a call that ran to completion while the hold went up is answered
// app-locked, where a gate closing on the same session keeps the answer.
func TestReview12HoldDiscardsACompletedCallsAnswer(t *testing.T) {
	b := slotBridge(t)
	_, before := b.gateShutsAt("SendMessage")
	b.HoldGate()
	shutNow, now := b.gateShutsAt("SendMessage")
	if !(shutNow && now != before) {
		return
	}
	t.Errorf("H2: entry starts=%d, exit shut=%v starts=%d: the answer is replaced by app-locked", before, shutNow, now)
}

// Review 12, H3. While the hold is up and the gate not yet shut, a call's
// methods pass whether or not this node is in a call.
func TestReview12CallMethodsPassUnderAHoldOutsideACall(t *testing.T) {
	b := slotBridge(t)
	b.HoldGate()
	if shut, _ := b.gateShutsAt("Guilds"); !shut {
		t.Fatal("Guilds passed a hold")
	}
	if shut, _ := b.gateShutsAt("RelaySignal"); shut {
		return
	}
	t.Error("H3: RelaySignal passes under a hold with no call in progress")
}

// Review 12, H4 (the stale preference). App Lock is off but the phone's
// stored copy said on: the hold goes up, SessionState reports the gate shut,
// and when EngageAppLock lets go nothing tells the page.
func TestReview12AReleasedHoldTellsNobody(t *testing.T) {
	b := slotBridge(t) // no fingerprint slot: App Lock does not apply
	events := 0
	b.OnAppLock = func(bool) { events++ }
	b.HoldGate()
	st := b.SessionState()
	if !st.Gated {
		t.Fatal("SessionState does not report the hold")
	}
	if b.EngageAppLock() {
		t.Fatal("App Lock applied")
	}
	if b.Gated() {
		t.Fatal("hold not released")
	}
	if events != 0 {
		return
	}
	t.Error("H4: SessionState said gated under the hold; the release sent no applock event")
}
