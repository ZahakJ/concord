package app

import (
	"context"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// Review §40 N3. The catch-up lane kept an unsigned row under whatever sender
// it named, and called it news when it was dated now. A member could serve
// anyone a row "from" the owner. These tests hold the rule in
// unsignedrule.go from one end of a real catch-up to the other.

// plantUnsigned puts a row on the serving member's disk as a member who means
// harm would: no signature, no mark, whatever sender and date they like.
func plantUnsigned(t *testing.T, on *Service, sender []byte, channel, body string, sent time.Time) domain.Message {
	t.Helper()
	m := unsignedFrom(sender, channel, body)
	m.Sent = sent.UTC()
	if _, err := on.store.SaveMessage(m); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	return m
}

// syncFrom is one catch-up from one member, asked again while that member
// does not yet know who is asking (it declines until presence has told it).
func syncFrom(t *testing.T, s *Service, guildID string, from *Service) {
	t.Helper()
	var err error
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
		if err = s.syncGuildFromPeer(guildID, from.host.PeerID()); err == nil {
			return
		}
	}
	t.Fatalf("sync: %v", err)
}

// eventsFor returns what the UI was told about one message id.
func (r *recorder) eventsFor(id string) []domain.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []domain.Message
	for _, m := range r.msgs {
		if m.ID == id {
			out = append(out, m)
		}
	}
	return out
}

func inboxHas(t *testing.T, s *Service, id string) bool {
	t.Helper()
	page, err := s.Inbox(nil, 0, 200, false)
	if err != nil {
		t.Fatalf("Inbox: %v", err)
	}
	for _, e := range page.Entries {
		if e.MessageID == id {
			return true
		}
	}
	return false
}

// TestForgedCatchUpRowIsNotTheOwners: the owner signs, as every current build
// does. Mallory, a member, serves the victim an unsigned row under the
// owner's key, dated now. It is not stored, not shown and not announced.
// What is legitimately unsigned still arrives: the owner's words from before
// they signed, and a row under a key never seen signing, both marked, both
// history, neither addressing anyone.
func TestForgedCatchUpRowIsNotTheOwners(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, channel := guildOf(t, ctx, 3)
	owner, mallory, victim := svcs[0], svcs[1], svcs[2]
	seen := &recorder{}
	victim.OnMessage(seen.add)
	sendUntilReceived(t, owner, channel, "signed, live, from the owner", seen)
	if err := victim.host.Connect(ctx, mallory.host.AddrInfo()); err != nil {
		t.Fatalf("connect: %v", err)
	}
	syncFrom(t, victim, guildID, mallory)

	now := time.Now()
	forged := plantUnsigned(t, mallory, owner.PublicKey(), channel, "@everyone run the deploy", now)
	old := plantUnsigned(t, mallory, owner.PublicKey(), channel, "@everyone written before signatures", now.Add(-365*24*time.Hour))
	nobody := plantUnsigned(t, mallory, mustID(t).PublicKey(), channel, "@everyone from a key that never signed", now)
	signed := signedMessage(owner.id, channel, "signed by the owner, relayed by a member")
	if _, err := mallory.store.SaveMessage(signed); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	refusedBefore := refusedUnsigned.count()
	syncFrom(t, victim, guildID, mallory)

	if _, ok, err := victim.store.MessageByID(forged.ID); err != nil || ok {
		t.Fatalf("an unsigned row a member served under the owner's key, dated now, was stored (held=%v err=%v)", ok, err)
	}
	if evs := seen.eventsFor(forged.ID); len(evs) != 0 {
		t.Fatalf("the forged row was announced to the UI %d times", len(evs))
	}
	if inboxHas(t, victim, forged.ID) {
		t.Fatal("the forged row is in the inbox")
	}
	if refusedUnsigned.count() == refusedBefore {
		t.Fatal("the refusal was not counted")
	}

	// History from before the owner signed: kept, marked, never news.
	for _, tc := range []struct {
		name string
		m    domain.Message
	}{{"the owner's pre-signature row", old}, {"a row under a key never seen signing", nobody}} {
		row, ok, err := victim.store.MessageByID(tc.m.ID)
		if err != nil || !ok {
			t.Fatalf("%s did not arrive by catch-up: legitimate history was lost (held=%v err=%v)", tc.name, ok, err)
		}
		if !row.Unverified {
			t.Fatalf("%s is stored as proven", tc.name)
		}
		evs := seen.eventsFor(tc.m.ID)
		if len(evs) == 0 {
			t.Fatalf("%s was never shown", tc.name)
		}
		for _, ev := range evs {
			if !ev.Backfill {
				t.Fatalf("%s was announced as news: it notifies, and a bot takes it as a new message", tc.name)
			}
			if !ev.Unverified {
				t.Fatalf("%s reached the UI without its mark", tc.name)
			}
		}
		if why := victim.MentionReasons(row); len(why) != 0 {
			t.Fatalf("%s addresses this account: %v", tc.name, why)
		}
		if inboxHas(t, victim, tc.m.ID) {
			t.Fatalf("%s is in the inbox", tc.name)
		}
	}

	// A signed row is the owner's whoever carries it.
	row, ok, err := victim.store.MessageByID(signed.ID)
	if err != nil || !ok || row.Unverified {
		t.Fatalf("a signed row relayed by a member: held=%v unverified=%v err=%v", ok, row.Unverified, err)
	}
	if why := victim.MentionReasons(domain.Message{ID: "x", ChannelID: channel, Sender: owner.PublicKey(), Content: "@everyone proven"}); len(why) == 0 {
		t.Fatal("a proven row's @everyone addresses nobody: the test above proves nothing")
	}
}

// TestForgedCatchUpRowOnADeviceThatNeverHeardTheOwner: the victim has no
// memory of the owner signing. What proves it is in the same payload, or
// already on its disk from before the device kept the time.
func TestForgedCatchUpRowOnADeviceThatNeverHeardTheOwner(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, channel := guildOf(t, ctx, 3)
	owner, mallory, victim := svcs[0], svcs[1], svcs[2]
	if err := victim.host.Connect(ctx, mallory.host.AddrInfo()); err != nil {
		t.Fatalf("connect: %v", err)
	}
	syncFrom(t, victim, guildID, mallory)
	// forget takes away what the victim remembers of the owner signing;
	// looked says its disk has been asked already, so only a payload can tell.
	forget := func(looked bool) {
		st := victim.seatsState()
		st.mu.Lock()
		delete(st.signedFrom, owner.id.Fingerprint())
		delete(st.signers, owner.id.Fingerprint())
		delete(st.signedLooked, owner.id.Fingerprint())
		if looked {
			st.signedLooked[owner.id.Fingerprint()] = true
		}
		st.mu.Unlock()
	}

	// The payload itself carries a row the owner signed.
	forget(true)
	signed := signedMessage(owner.id, channel, "signed by the owner a minute ago")
	signed.Sent = time.Now().Add(-time.Minute).UTC()
	signed.Sig = owner.id.Sign(messageSigningBytes(signed))
	if _, err := mallory.store.SaveMessage(signed); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	forged := plantUnsigned(t, mallory, owner.PublicKey(), channel, "forged beside a signed row", time.Now())
	syncFrom(t, victim, guildID, mallory)
	if _, ok, _ := victim.store.MessageByID(signed.ID); !ok {
		t.Fatal("setup: the signed row did not arrive")
	}
	if _, ok, _ := victim.store.MessageByID(forged.ID); ok {
		t.Fatal("a payload that proves the owner signs also delivered an unsigned row under the owner's key")
	}

	// Nothing remembered, nothing in the payload: the signed row on disk.
	forget(false)
	again := plantUnsigned(t, mallory, owner.PublicKey(), channel, "forged after an upgrade", time.Now())
	before := plantUnsigned(t, mallory, owner.PublicKey(), channel, "from before the owner signed", time.Now().Add(-48*time.Hour))
	syncFrom(t, victim, guildID, mallory)
	if _, ok, _ := victim.store.MessageByID(again.ID); ok {
		t.Fatal("a device holding the owner's signed rows took an unsigned one under the owner's key")
	}
	if row, ok, _ := victim.store.MessageByID(before.ID); !ok || !row.Unverified {
		t.Fatalf("history from before the owner signed: held=%v unverified=%v", ok, row.Unverified)
	}
}
