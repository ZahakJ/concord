package bridge

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// Review 11. Behind the closed gate HasIdentity answers a bare bool; every
// call that reads the account, or could open the session another way, is
// refused with the app-locked code.
func TestReview11GateStillRefusesEverythingButTheBool(t *testing.T) {
	b := slotBridge(t)
	slotID, u := newSecret()
	if err := b.EnrolDeviceSecret(slotID, clone(u), ""); err != nil {
		t.Fatal(err)
	}
	if !b.EngageAppLock() {
		t.Fatal("gate did not close")
	}
	v, err := b.Dispatch("HasIdentity", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := v.(bool); !ok {
		t.Fatalf("HasIdentity answered %T, want a bare bool", v)
	}
	pass, _ := json.Marshal("ada-pass-1")
	for _, c := range []struct {
		m    string
		args []json.RawMessage
	}{
		{"Session", nil}, {"LockedAccount", nil}, {"Identity", nil}, {"Guilds", nil},
		{"AppLock", nil}, {"PageKey", nil}, {"PageValues", nil},
		{"Login", []json.RawMessage{pass}}, // the right passphrase does not open the gate
	} {
		_, err := b.Dispatch(c.m, c.args)
		var coded *CodedError
		if !errors.As(err, &coded) || coded.Code != CodeAppLocked {
			t.Errorf("%s behind the gate: %v; want app-locked", c.m, err)
		}
	}
	if !b.Gated() {
		t.Fatal("the gate opened")
	}
}

// Review 11, G1. EngageAppLock waits for the bridge's lock. On the phone it
// now waits on a worker thread while the main thread carries on, so for as
// long as the lock is held the gate is open and the page is live.
func TestReview11EngageWaitsForTheBridgeLock(t *testing.T) {
	b := slotBridge(t)
	slotID, u := newSecret()
	if err := b.EnrolDeviceSecret(slotID, clone(u), ""); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock() // a core busy under its lock
	done := make(chan bool, 1)
	go func() { done <- b.EngageAppLock() }()
	select {
	case <-done:
		b.mu.Unlock()
		t.Fatal("engage did not wait")
	case <-time.After(300 * time.Millisecond):
	}
	if b.Gated() {
		t.Fatal("gate closed while the lock was held")
	}
	// What the file route and the event stream consult is this atomic alone.
	if !b.GateEventAllowed("applock") || b.Gated() {
		t.Fatal("unexpected")
	}
	b.mu.Unlock()
	if !<-done || !b.Gated() {
		t.Fatal("gate did not close once the lock was free")
	}
}
