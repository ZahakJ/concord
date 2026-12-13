package app

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
)

func signedStatus(t *testing.T, by *identity.Identity, st BridgeStatus) []byte {
	t.Helper()
	body, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(bridgeStatusRecord{Status: body, By: by.PublicKey(), Sig: by.Sign(append([]byte(bridgeStatusDomain), body...))})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// A bridge status counts only from the bridge the policy in force names,
// only in its closed shape, and only newer than the one held (1.3).
func TestStatusOnlyFromBridge(t *testing.T) {
	w := newMirrorWorld(t)
	now := time.Now()
	st := func(at time.Time) BridgeStatus {
		return BridgeStatus{V: 1, Guild: mgGuild, Instance: "0011223344556677", At: at.Unix(), State: "live",
			Rooms: map[string]BridgeRoomStatus{mgRoom: {State: "live", Last: at.Unix()}}, Need: []string{"intent-content"}}
	}
	// No policy: nobody's status counts.
	if _, err := w.s.ingestBridgeStatus(mgGuild, signedStatus(t, w.bridge, st(now)), now); !errors.Is(err, errStatusNotBridge) {
		t.Fatalf("a status counted with no policy: %v", err)
	}
	w.install(t, 1)
	for _, by := range []*identity.Identity{w.owner, w.member, mustID(t)} {
		if _, err := w.s.ingestBridgeStatus(mgGuild, signedStatus(t, by, st(now)), now); !errors.Is(err, errStatusNotBridge) {
			t.Fatalf("a status from %s counted: %v", by.Fingerprint(), err)
		}
	}
	// A signature that does not cover the body.
	raw := signedStatus(t, w.bridge, st(now))
	var rec bridgeStatusRecord
	_ = json.Unmarshal(raw, &rec)
	rec.Status = json.RawMessage(`{"v":1,"guild":"` + mgGuild + `","instance":"0011223344556677","at":` + jsonInt(now.Unix()) + `,"state":"stopped"}`)
	forged, _ := json.Marshal(rec)
	if _, err := w.s.ingestBridgeStatus(mgGuild, forged, now); !errors.Is(err, errStatusSig) {
		t.Fatalf("a status with someone else's body counted: %v", err)
	}
	// Free text where a code belongs, an unknown state, another guild, a
	// status dated far ahead.
	bad := []BridgeStatus{st(now), st(now), st(now), st(now.Add(time.Hour)), st(now)}
	bad[0].Need = []string{"please paste your token at evil.example"}
	bad[1].State = "fine"
	bad[2].Guild = mgOther
	bad[4].Instance = "not hex"
	for i, b := range bad {
		if ok, err := w.s.ingestBridgeStatus(mgGuild, signedStatus(t, w.bridge, b), now); ok || err == nil {
			t.Fatalf("bad status %d counted", i)
		}
	}
	if ok, err := w.s.ingestBridgeStatus(mgGuild, signedStatus(t, w.bridge, st(now)), now); !ok || err != nil {
		t.Fatalf("the bridge's status was refused: %v", err)
	}
	if got, ok := w.s.BridgeStatusFor(mgGuild); !ok || got.Instance != "0011223344556677" || got.Need[0] != "intent-content" {
		t.Fatalf("held %+v %v", got, ok)
	}
	if _, err := w.s.ingestBridgeStatus(mgGuild, signedStatus(t, w.bridge, st(now.Add(-time.Minute))), now); !errors.Is(err, errStatusStale) {
		t.Fatalf("an older status replaced a newer: %v", err)
	}
	// A restarted device reads it back from the store, checked again.
	w.s.bridgeStatuses = bridgeStatusCache{}
	if got, ok := w.s.BridgeStatusFor(mgGuild); !ok || got.At != now.Unix() {
		t.Fatalf("not read back: %+v %v", got, ok)
	}
	// When the owner names another bridge, the old one's status stops
	// counting, held or new.
	p := w.policy(2)
	p.Bridge = w.member.PublicKey()
	if ok, err := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, p)); !ok || err != nil {
		t.Fatalf("policy: %v", err)
	}
	if _, ok := w.s.BridgeStatusFor(mgGuild); ok {
		t.Fatal("a former bridge's status still counts")
	}
	if _, err := w.s.ingestBridgeStatus(mgGuild, signedStatus(t, w.bridge, st(now.Add(time.Second))), now); !errors.Is(err, errStatusNotBridge) {
		t.Fatalf("a former bridge's new status counted: %v", err)
	}
}

func jsonInt(n int64) string { b, _ := json.Marshal(n); return string(b) }

// Review 21, E3: a bridge whose clock ran ahead once holds its own future
// status; once the clock is right it must still be able to publish.
func TestReview21AStatusFromAFastClockDoesNotSilenceTheBridge(t *testing.T) {
	w := newMirrorWorld(t)
	w.install(t, 1)
	w.s.id = w.bridge // this device is the bridge
	ahead := time.Now().Add(6 * time.Hour)
	st := BridgeStatus{V: 1, Guild: mgGuild, Instance: "0011223344556677", At: ahead.Unix(), State: "live"}
	if ok, err := w.s.ingestBridgeStatus(mgGuild, signedStatus(t, w.bridge, st), ahead); !ok {
		t.Fatalf("setup: %v", err)
	}
	st.Instance, st.At = "8899aabbccddeeff", time.Now().Unix()
	if err := w.s.PublishBridgeStatus(st); err != nil {
		t.Fatalf("the bridge cannot publish after its clock was put right: %v", err)
	}
	if held, _ := w.s.BridgeStatusFor(mgGuild); held.Instance != "8899aabbccddeeff" {
		t.Fatalf("held %+v", held)
	}
	// An ordinary older status is still refused.
	st.Instance, st.At = "0011223344556677", time.Now().Add(-time.Minute).Unix()
	if _, err := w.s.ingestBridgeStatus(mgGuild, signedStatus(t, w.bridge, st), time.Now()); err == nil {
		t.Fatal("an older status replaced a newer one")
	}
}
