package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/store"
)

// Review 17 of the Discord bridge's slice S1: a policy no later edition could
// displace (B1, B2), origins honoured after a room ended or the bridge was
// turned off (B3), former bridges, and the persona cap. The first three were
// repros against 21bd818f.

func (w *mirrorWorld) setOwner(fpr string) {
	st := newGuildState()
	st.owner = fpr
	w.s.mu.Lock()
	w.s.govState[mgGuild] = st
	w.s.mu.Unlock()
}

// asOwner turns the world's device into one of the owner's.
func (w *mirrorWorld) asOwner() {
	w.s.id = w.owner
}

func (w *mirrorWorld) input(state string) BridgePolicyInput {
	return BridgePolicyInput{
		Bridge: w.bridge.Fingerprint(), Net: "discord", Space: mgSpace, SpaceName: "Benzene", State: state,
		Rooms: []BridgeRoom{{Channel: mgRoom, Remote: mgRemote, Mode: "mirror", Since: 1797120400}}, Auto: "ask",
	}
}

// B1. A policy at the top seq is not final: the owner's own next edition
// still takes, at the top seq, by the hash rule.
func TestReview17APolicyAtTheTopSeqIsNotForever(t *testing.T) {
	w := newMirrorWorld(t)
	w.asOwner()
	w.install(t, maxBridgeSeq)
	over := w.policy(maxBridgeSeq + 1)
	if ok, _ := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, over)); ok {
		t.Fatal("an edition past the top seq was taken")
	}
	for i := 0; i < 3; i++ {
		p, _, err := w.s.signBridgePolicy(mgGuild, w.bridge.PublicKey(), w.input("off"))
		if err != nil {
			t.Fatalf("edition %d at the top: %v", i, err)
		}
		cur := w.s.bridgePolicy(mgGuild, "discord")
		if cur == nil || cur.Seq != maxBridgeSeq || cur.State != "off" || cur.Nonce != p.Nonce {
			t.Fatalf("edition %d at the top did not take: %+v", i, cur)
		}
	}
}

// B2. After a transfer the new owner's edition replaces the former owner's,
// whatever its seq, and the bridge the former owner named stops being
// believed.
func TestReview17TheNewOwnersPolicyBeatsTheOldOwnersSeq(t *testing.T) {
	w := newMirrorWorld(t)
	w.install(t, 5)
	theirs := w.policy(900)
	theirs.Bridge = w.member.PublicKey()
	if ok, err := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, theirs)); !ok {
		t.Fatalf("setup: %v", err)
	}
	newOwner := mustID(t)
	w.setOwner(newOwner.Fingerprint())
	mine := w.policy(6)
	mine.Signer, mine.SignerKey = newOwner.Fingerprint(), newOwner.PublicKey()
	mine.State, mine.OffAt = "off", time.Now().Add(-time.Hour).Unix()
	if ok, err := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, newOwner, mine)); !ok {
		t.Fatalf("the new owner's edition 6 was refused against the former owner's 900: %v", err)
	}
	// The former owner's records are refused from now on, whatever the seq.
	again := w.policy(901)
	again.Bridge = w.member.PublicKey()
	if ok, err := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, again)); ok || !errors.Is(err, errBridgePolicyNotOwner) {
		t.Fatalf("the former owner's next edition: ok=%v err=%v", ok, err)
	}
	m := w.receive(t, mirrored(t, w.member, w.member, mgRoom, goodOrigin()))
	if v := w.drawn(t, m.ID); v != nil && !v.Unattributed {
		t.Fatalf("the former owner's bridge is still believed: %+v", v)
	}
	// And the new owner's next edition counts from his own seq, not 900.
	w.s.id = newOwner
	p, _, err := w.s.signBridgePolicy(mgGuild, w.bridge.PublicKey(), w.input("on"))
	if err != nil || p.Seq != 7 {
		t.Fatalf("the new owner's next edition: seq %d, %v; want 7", p.Seq, err)
	}
}

// B3. In an ended room an origin is honoured only when dated at or before the
// room's end; under a policy that is off, only at or before it was turned
// off. Past rows stay mirrored.
func TestReview17AnEndedRoomOrOffPolicyHonoursOnlyThePast(t *testing.T) {
	now := time.Now()
	cut := now.Add(-time.Hour).Unix()

	check := func(t *testing.T, w *mirrorWorld, what string) {
		t.Helper()
		past := goodOrigin()
		past.T = now.Add(-2 * time.Hour).UnixMilli()
		m := w.receive(t, mirrored(t, w.bridge, w.bridge, mgRoom, past))
		if v := w.drawn(t, m.ID); v == nil || v.Unattributed || v.Name != past.Name {
			t.Fatalf("%s: a row dated before the end is not mirrored: %+v", what, v)
		}
		fresh := goodOrigin()
		fresh.Mid = "1201234567890123999"
		m = w.receive(t, mirrored(t, w.bridge, w.bridge, mgRoom, fresh))
		if v := w.drawn(t, m.ID); v == nil || !v.Unattributed {
			t.Fatalf("%s: a row dated after the end is drawn as %+v, want the bridge's own, marked", what, v)
		}
	}

	t.Run("ended room", func(t *testing.T) {
		w := newMirrorWorld(t)
		p := w.policy(1)
		p.Rooms[0].Mode, p.Rooms[0].Until = "ended", cut
		if ok, err := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, p)); !ok {
			t.Fatalf("setup: %v", err)
		}
		check(t, w, "ended room")
	})
	t.Run("policy off", func(t *testing.T) {
		w := newMirrorWorld(t)
		p := w.policy(1)
		p.State, p.OffAt = "off", cut
		if ok, err := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, p)); !ok {
			t.Fatalf("setup: %v", err)
		}
		check(t, w, "policy off")
	})
	t.Run("off needs its time, and only off has one", func(t *testing.T) {
		w := newMirrorWorld(t)
		p := w.policy(1)
		p.State = "off"
		if ok, _ := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, p)); ok {
			t.Fatal("a policy off with no offAt was taken")
		}
		p.State, p.OffAt = "on", cut
		if ok, _ := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, p)); ok {
			t.Fatal("a policy on with an offAt was taken")
		}
	})
	t.Run("the owner's client stamps the time it was turned off", func(t *testing.T) {
		w := newMirrorWorld(t)
		w.asOwner()
		p, _, err := w.s.signBridgePolicy(mgGuild, w.bridge.PublicKey(), w.input("off"))
		if err != nil || p.OffAt < now.Unix()-5 {
			t.Fatalf("off: offAt %d, %v", p.OffAt, err)
		}
		q, _, err := w.s.signBridgePolicy(mgGuild, w.bridge.PublicKey(), w.input("off"))
		if err != nil || q.OffAt != p.OffAt {
			t.Fatalf("a second edition while off moved the time: %d -> %d, %v", p.OffAt, q.OffAt, err)
		}
	})
}

// Deviation 3. Naming another bridge keeps the old one's past rows mirrored:
// the edition lists it as a former bridge, believed up to when it was
// replaced, and its personas still draw.
func TestReview17AFormerBridgesPastRowsStayMirrored(t *testing.T) {
	w := newMirrorWorld(t)
	w.asOwner()
	if _, _, err := w.s.signBridgePolicy(mgGuild, w.bridge.PublicKey(), w.input("on")); err != nil {
		t.Fatal(err)
	}
	old := goodOrigin()
	old.T = time.Now().Add(-time.Hour).UnixMilli()
	if ok, err := w.s.ingestPersona(mgGuild, signPersona(t, w.bridge, Persona{V: 1, Guild: mgGuild, Net: "discord", Pid: old.Pid, Seq: 1, Name: "Malik"}), time.Now()); !ok {
		t.Fatalf("persona: %v", err)
	}
	before := w.receive(t, mirrored(t, w.bridge, w.bridge, mgRoom, old))

	second := mustID(t)
	in := w.input("on")
	p, _, err := w.s.signBridgePolicy(mgGuild, second.PublicKey(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Former) != 1 || string(p.Former[0].Key) != string(w.bridge.PublicKey()) {
		t.Fatalf("former bridges: %+v", p.Former)
	}
	if v := w.drawn(t, before.ID); v == nil || v.Unattributed || v.Name != "Malik" {
		t.Fatalf("the former bridge's past row: %+v", v)
	}
	after := goodOrigin()
	after.Mid, after.T = "1201234567890124000", time.Now().Add(2*time.Second).UnixMilli()
	m := w.receive(t, mirrored(t, w.bridge, w.bridge, mgRoom, after))
	if v := w.drawn(t, m.ID); v == nil || !v.Unattributed {
		t.Fatalf("the former bridge's row dated after it was replaced: %+v", v)
	}
	// Named again, it leaves the list.
	p, _, err = w.s.signBridgePolicy(mgGuild, w.bridge.PublicKey(), in)
	if err != nil || len(p.Former) != 1 || string(p.Former[0].Key) != string(second.PublicKey()) {
		t.Fatalf("named again: %+v, %v", p.Former, err)
	}
	// The list is bounded and has no duplicates, nor the bridge itself.
	bad := w.policy(50)
	bad.Former = []FormerBridge{{Key: w.bridge.PublicKey(), Until: 5}}
	if ok, _ := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, bad)); ok {
		t.Fatal("the bridge in force listed as former was taken")
	}
	bad.Former = []FormerBridge{{Key: second.PublicKey(), Until: 5}, {Key: second.PublicKey(), Until: 6}}
	if ok, _ := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, bad)); ok {
		t.Fatal("a former bridge listed twice was taken")
	}
	bad.Former = nil
	for i := 0; i <= maxFormerBridges; i++ {
		bad.Former = append(bad.Former, FormerBridge{Key: mustID(t).PublicKey(), Until: 5})
	}
	if ok, _ := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, bad)); ok {
		t.Fatal("too many former bridges were taken")
	}
}

// Deviation 5. A replaced bridge's personas do not hold the new bridge under
// the cap: the new one's records displace the oldest of another key's.
func TestReview17FormerPersonasDoNotFillTheCap(t *testing.T) {
	w := newMirrorWorld(t)
	w.asOwner()
	if _, _, err := w.s.signBridgePolicy(mgGuild, w.bridge.PublicKey(), w.input("on")); err != nil {
		t.Fatal(err)
	}
	pid := func(i int) string { return strings.Repeat("0", 28) + hex4(i) }
	// The bridge's records, each one signed and stored as ingestPersona
	// stores it, seeded in one transaction (8192 commits take minutes under
	// -race). The first goes through ingestPersona itself.
	first := signPersona(t, w.bridge, Persona{V: 1, Guild: mgGuild, Net: "discord", Pid: pid(0), Seq: 1, Name: "Somebody"})
	if ok, err := w.s.ingestPersona(mgGuild, first, time.Now()); !ok {
		t.Fatalf("persona 0: %v", err)
	}
	rows := make([]store.BridgePersonaRow, 0, maxPersonas-1)
	for i := 1; i < maxPersonas; i++ {
		raw := signPersona(t, w.bridge, Persona{V: 1, Guild: mgGuild, Net: "discord", Pid: pid(i), Seq: 1, Name: "Somebody"})
		rows = append(rows, store.BridgePersonaRow{GuildID: mgGuild, Net: "discord", PID: pid(i), Seq: 1,
			Signer: w.bridge.PublicKey(), Raw: raw, DG: digestRaw(raw), At: time.Now().Unix()})
	}
	if err := w.s.store.SeedBridgePersonasForTest(rows); err != nil {
		t.Fatal(err)
	}
	if n, _ := w.s.store.CountBridgePersonas(mgGuild); n != maxPersonas {
		t.Fatalf("seeded %d personas, want %d", n, maxPersonas)
	}
	second := mustID(t)
	if _, _, err := w.s.signBridgePolicy(mgGuild, second.PublicKey(), w.input("on")); err != nil {
		t.Fatal(err)
	}
	// The former bridge makes no room for itself.
	raw := signPersona(t, w.bridge, Persona{V: 1, Guild: mgGuild, Net: "discord", Pid: strings.Repeat("e", 32), Seq: 1, Name: "Late"})
	if ok, err := w.s.ingestPersona(mgGuild, raw, time.Now()); ok || !errors.Is(err, errPersonaCap) {
		t.Fatalf("a former bridge's new persona at the cap: ok=%v err=%v", ok, err)
	}
	raw = signPersona(t, second, Persona{V: 1, Guild: mgGuild, Net: "discord", Pid: strings.Repeat("f", 32), Seq: 1, Name: "New"})
	if ok, err := w.s.ingestPersona(mgGuild, raw, time.Now()); !ok {
		t.Fatalf("the new bridge could not add a persona with the former one's at the cap: %v", err)
	}
	if n, _ := w.s.store.CountBridgePersonas(mgGuild); n != maxPersonas {
		t.Fatalf("held %d personas, want %d", n, maxPersonas)
	}
	// And a former bridge never replaces a record the bridge in force signed.
	raw = signPersona(t, w.bridge, Persona{V: 1, Guild: mgGuild, Net: "discord", Pid: strings.Repeat("f", 32), Seq: 9, Name: "Hijack"})
	if ok, _ := w.s.ingestPersona(mgGuild, raw, time.Now()); ok {
		t.Fatal("a former bridge replaced the new bridge's persona")
	}
}

func hex4(i int) string {
	const d = "0123456789abcdef"
	return string([]byte{d[i>>12&15], d[i>>8&15], d[i>>4&15], d[i&15]})
}
