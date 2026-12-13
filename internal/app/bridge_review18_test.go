package app

import (
	"errors"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/store"
)

// Review 18 of the Discord bridge's slice S1: an old edition returning with
// its owner (C1), the top seq's bounded search (C2), and a former bridge that
// dates its own rows (C3). The first and third were repros against de9d8087.

// C1. A -> B -> A: an edition of A's below the highest this device saw from
// A is refused, even though B's record, which any of A's replaces, is held.
func TestReview18AnOldEditionDoesNotReturnWithItsOwner(t *testing.T) {
	w := newMirrorWorld(t)
	hostile := w.member
	old := w.policy(5)
	old.Bridge = hostile.PublicKey()
	oldRaw := signPolicy(t, w.owner, old)
	if ok, err := w.s.ingestBridgePolicy(mgGuild, oldRaw); !ok {
		t.Fatalf("setup 5: %v", err)
	}
	w.install(t, 6)
	b := mustID(t)
	w.setOwner(b.Fingerprint())
	theirs := w.policy(1)
	theirs.Signer, theirs.SignerKey = b.Fingerprint(), b.PublicKey()
	if ok, err := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, b, theirs)); !ok {
		t.Fatalf("setup B: %v", err)
	}
	w.setOwner(w.owner.Fingerprint())
	if ok, err := w.s.ingestBridgePolicy(mgGuild, oldRaw); ok || !errors.Is(err, errBridgePolicyStale) {
		t.Fatalf("A's edition 5 after this device saw his 6: ok=%v err=%v", ok, err)
	}
	m := w.receive(t, mirrored(t, hostile, hostile, mgRoom, goodOrigin()))
	if v := w.drawn(t, m.ID); v != nil && !v.Unattributed {
		t.Fatalf("the bridge A named away is believed again: %+v", v)
	}
	// A's own next edition, signed now, takes: 7, past every one of his seen.
	w.asOwner()
	p, _, err := w.s.signBridgePolicy(mgGuild, w.bridge.PublicKey(), w.input("on"))
	if err != nil || p.Seq != 7 {
		t.Fatalf("A's next edition: seq %d, %v; want 7", p.Seq, err)
	}
}

// B2's numbering: the next edition counts past the held record of our own
// even when the seq table has no note of it.
func TestReview18NumberingCountsTheHeldOwnRecord(t *testing.T) {
	w := newMirrorWorld(t)
	w.asOwner()
	w.install(t, 40)
	if err := w.s.store.DeleteGuild(mgGuild); err != nil { // clears the notes and the record
		t.Fatal(err)
	}
	if _, err := w.s.store.ReplaceBridgePolicy(store.BridgePolicyRow{GuildID: mgGuild, Net: "discord", Seq: 40, Raw: signPolicy(t, w.owner, w.policy(40))}, nil); err != nil {
		t.Fatal(err)
	}
	w.s.bridgePolicies.drop(mgGuild)
	p, _, err := w.s.signBridgePolicy(mgGuild, w.bridge.PublicKey(), w.input("paused"))
	if err != nil || p.Seq != 41 {
		t.Fatalf("next edition: seq %d, %v; want 41", p.Seq, err)
	}
}

// C2. At the top seq the search for a winning hash is bounded: some editions
// take, and once the tries run out the call fails and the policy in force is
// left as it was, never replaced by a loser. Expect about eleven editions;
// two is the floor that holds with overwhelming odds.
func TestReview18TheTopSeqIsBounded(t *testing.T) {
	if testing.Short() {
		t.Skip("several seconds of signing")
	}
	w := newMirrorWorld(t)
	w.asOwner()
	w.install(t, maxBridgeSeq)
	states := []string{"off", "on", "paused"}
	for i := 0; i < 200; i++ {
		before := w.s.bridgePolicy(mgGuild, "discord")
		_, _, err := w.s.signBridgePolicy(mgGuild, w.bridge.PublicKey(), w.input(states[i%3]))
		if err == nil {
			continue
		}
		if i < 2 {
			t.Fatalf("only %d editions took at the top seq: %v", i, err)
		}
		after := w.s.bridgePolicy(mgGuild, "discord")
		if after.Nonce != before.Nonce || after.State != before.State {
			t.Fatalf("a failed edition changed the policy in force: %+v -> %+v", before, after)
		}
		t.Logf("%d editions took at the top seq before the search ran out", i)
		return
	}
	t.Log("200 editions took at the top seq")
}

// C3. A replaced bridge the owner chose to forget is believed for nothing,
// and one removed from the guild is believed for nothing even when its
// back-dated row comes by history sync from a member who serves it.
func TestReview18AFormerBridgeCannotWriteThePast(t *testing.T) {
	setup := func(t *testing.T, forget bool) *mirrorWorld {
		w := newMirrorWorld(t)
		w.asOwner()
		if _, _, err := w.s.signBridgePolicy(mgGuild, w.bridge.PublicKey(), w.input("on")); err != nil {
			t.Fatal(err)
		}
		second := mustID(t)
		in := w.input("on")
		in.Bridge = second.Fingerprint()
		if forget {
			in.Forget = []string{w.bridge.Fingerprint()}
		}
		p, _, err := w.s.signBridgePolicy(mgGuild, second.PublicKey(), in)
		if err != nil {
			t.Fatal(err)
		}
		if forget != (len(p.Former) == 0) {
			t.Fatalf("forget=%v, former bridges: %+v", forget, p.Former)
		}
		return w
	}
	backdated := func() MirrorInput {
		in := goodOrigin()
		in.Name, in.T = "The Owner On Discord", time.Now().Add(-time.Hour).UnixMilli()
		return in
	}

	t.Run("kept as former, it is believed for what it dates before", func(t *testing.T) {
		w := setup(t, false)
		m := w.receive(t, mirrored(t, w.bridge, w.bridge, mgRoom, backdated()))
		if v := w.drawn(t, m.ID); v == nil || v.Unattributed {
			t.Fatalf("a former bridge's back-dated row: %+v (the design keeps it; forget or removal is the remedy)", v)
		}
	})
	t.Run("forgotten", func(t *testing.T) {
		w := setup(t, true)
		m := w.receive(t, mirrored(t, w.bridge, w.bridge, mgRoom, backdated()))
		if v := w.drawn(t, m.ID); v != nil && !v.Unattributed {
			t.Fatalf("a forgotten bridge's back-dated row is drawn as %+v", v)
		}
	})
	t.Run("removed, by history sync", func(t *testing.T) {
		w := setup(t, false)
		st := newGuildState()
		st.owner = w.owner.Fingerprint()
		st.Removed[w.bridge.Fingerprint()] = true
		w.s.mu.Lock()
		w.s.govState[mgGuild] = st
		w.s.mu.Unlock()
		m := mirrored(t, w.bridge, w.bridge, mgRoom, backdated())
		// The sync lane, as applySync runs it: attestation, the origin
		// screen, the batch upsert, the origin added.
		if !messageAttestationFrom(&m, w.member.PublicKey()) {
			t.Fatal("the row's signature did not verify")
		}
		w.s.screenOrigin(mgGuild, &m, false)
		if len(m.Origin) == 0 {
			t.Fatal("setup: the sync lane dropped a verifying origin")
		}
		if _, err := w.s.store.UpsertSyncedMessagesWith([]domain.Message{m}, w.member.Fingerprint(), store.SyncRules{}); err != nil {
			t.Fatal(err)
		}
		if v := w.drawn(t, m.ID); v != nil && !v.Unattributed {
			t.Fatalf("a removed bridge's back-dated row, by sync, is drawn as %+v", v)
		}
	})
}
