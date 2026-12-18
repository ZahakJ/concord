package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/mbxseal"
	"github.com/ZahakJ/concord/internal/store"
)

// Post-quantum mailbox: envelope version 2 between updated devices, pins,
// and the downgrade gate. See mailbox.go and internal/mbxseal.

func startClassicalService(t *testing.T, ctx context.Context) *Service {
	t.Helper()
	svc, err := Start(ctx, Config{
		DataDir: t.TempDir(), Passphrase: "test-pass", DisableMDNS: true,
		mailboxClassicalOnly: true,
	})
	if err != nil {
		t.Fatalf("Start service: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

// pqPair is a and b in one guild, each with the other's device pinned.
func pqPair(t *testing.T, ctx context.Context) (a, b *Service, groupID []byte, channel string) {
	t.Helper()
	a, b = startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b)
	waitFor(t, 60*time.Second, func() bool {
		return a.mbxPinned(b.Fingerprint(), mailboxKeyOf(b.myCredential)) &&
			b.mbxPinned(a.Fingerprint(), mailboxKeyOf(a.myCredential))
	}, "the two devices never pinned each other's hybrid mailbox key")
	a.mu.RLock()
	groupID = a.guilds[g.ID].GroupID
	a.mu.RUnlock()
	return a, b, groupID, g.Channels[0].ID
}

// mailboxCT builds what a deposit carries: an MLS ciphertext of a chat message
// from s, at the group's current epoch.
func mailboxCT(t *testing.T, ctx context.Context, s *Service, groupID []byte, channel, text string) (domain.Message, []byte) {
	t.Helper()
	m, err := domain.NewMessage(channel, s.PublicKey(), text)
	if err != nil {
		t.Fatal(err)
	}
	m.Sig = s.signMessage(m)
	raw, _ := json.Marshal(m)
	ct, err := s.mls.Encrypt(ctx, groupID, raw)
	if err != nil {
		t.Fatal(err)
	}
	return m, ct
}

func mbxDelivered(s *Service, id string) bool {
	_, ok, _ := s.store.MessageByID(id)
	return ok
}

func refusedCount(t *testing.T, s *Service) int {
	t.Helper()
	r, err := s.MailboxRefused()
	if err != nil {
		t.Fatal(err)
	}
	return len(r)
}

func TestMailboxPQ(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, groupID, ch := pqPair(t, ctx)

	t.Run("updated devices seal version 2 and it opens", func(t *testing.T) {
		m, ct := mailboxCT(t, ctx, a, groupID, ch, "hybrid")
		env, v, ok := a.mbxSealFor(b.myCredential, a.mbxPayloadFor(groupID, ct))
		if !ok || v != 2 || env[0] != 0x02 {
			t.Fatalf("a sealed version %d to a pinned device", v)
		}
		b.receiveMailboxEnvelope(env)
		if !mbxDelivered(b, m.ID) {
			t.Fatal("version 2 envelope not delivered")
		}
	})

	t.Run("a stripped classical envelope from a pinned device is delivered and recorded", func(t *testing.T) {
		m, ct := mailboxCT(t, ctx, a, groupID, ch, "downgraded")
		plain, _ := json.Marshal(mbxPayload{GroupID: groupID, CT: ct}) // no advert: what a downgrade looks like
		env, err := mbxseal.SealV1(b.mbxKeys.Public().X25519, plain)
		if err != nil {
			t.Fatal(err)
		}
		before := refusedCount(t, b)
		b.receiveMailboxEnvelope(env)
		if !mbxDelivered(b, m.ID) {
			t.Fatal("classical envelope from a pinned device was not delivered (G1 M2)")
		}
		r, _ := b.MailboxRefused()
		if len(r) != before+1 {
			t.Fatal("the classical envelope was not recorded", len(r), before)
		}
		last := r[len(r)-1]
		if !last.Delivered || last.Account != a.Fingerprint() || last.MessageID != m.ID || last.ChannelID != ch ||
			len(last.Plaintext) != 0 || len(last.Envelope) != 0 {
			t.Fatalf("wrong record %+v", last)
		}
		if b.MailboxHeldCount() != 0 {
			t.Fatal("a delivered record counts as held")
		}
	})

	t.Run("a classical envelope carrying the sender's own advert is accepted", func(t *testing.T) {
		// An updated sender that has not yet learned our key seals version 1
		// and says so by carrying its advert inside.
		m, ct := mailboxCT(t, ctx, a, groupID, ch, "not yet learned")
		plain, _ := json.Marshal(mbxPayload{GroupID: groupID, CT: ct, Q: a.mbxAdvert})
		env, _ := mbxseal.SealV1(b.mbxKeys.Public().X25519, plain)
		before := refusedCount(t, b)
		b.receiveMailboxEnvelope(env)
		if !mbxDelivered(b, m.ID) || refusedCount(t, b) != before {
			t.Fatal("version 1 with the sender's advert was refused or recorded")
		}
		// L4: the sender has not learned our key; we announce our profile
		// to the group once (rate-limited) so it does.
		if b.mbxNudgedAt(groupID).IsZero() {
			t.Fatal("no profile nudge after a classical envelope carrying an advert")
		}
	})

	t.Run("another account's advert does not excuse a downgrade", func(t *testing.T) {
		m, ct := mailboxCT(t, ctx, a, groupID, ch, "borrowed advert")
		plain, _ := json.Marshal(mbxPayload{GroupID: groupID, CT: ct, Q: b.mbxAdvert})
		env, _ := mbxseal.SealV1(b.mbxKeys.Public().X25519, plain)
		before := refusedCount(t, b)
		b.receiveMailboxEnvelope(env)
		r, _ := b.MailboxRefused()
		if !mbxDelivered(b, m.ID) || len(r) != before+1 || !r[len(r)-1].Delivered {
			t.Fatal("a classical envelope with someone else's advert was not delivered and recorded")
		}
	})

	t.Run("a classical ciphertext is still recorded through the retry stash", func(t *testing.T) {
		m, ct := mailboxCT(t, ctx, a, groupID, ch, "stashed")
		plain, _ := json.Marshal(mbxPayload{GroupID: groupID, CT: ct})
		env, _ := mbxseal.SealV1(b.mbxKeys.Public().X25519, plain)
		before := refusedCount(t, b)
		b.stashCiphertextVia(groupID, ct, &mbxLane{version: 1, env: env})
		b.retryPendingCiphertexts(groupID)
		if !mbxDelivered(b, m.ID) || refusedCount(t, b) != before+1 {
			t.Fatal("a classical mailbox ciphertext lost its record through the retry stash")
		}
	})

	t.Run("an advert signed by another account cannot touch a's pin", func(t *testing.T) {
		mallory, _ := identity.Generate()
		adv, err := mbxseal.SignAdvert(mallory.PrivateKey(), mailboxKeyOf(a.myCredential), b.mbxKeys.Public())
		if err != nil {
			t.Fatal(err)
		}
		// Presented as a's own profile: the account does not match, ignored.
		b.learnMailboxAdverts(a.Fingerprint(), [][]byte{adv})
		pub, v, ok := b.mbxTargetFor(a.myCredential)
		if !ok || v != 2 || !bytes.Equal(pub.KEM, a.mbxKeys.Public().KEM) {
			t.Fatal("a's pin moved")
		}
	})

	t.Run("a full pin bound evicts devices in no roster", func(t *testing.T) {
		// L3: 16 stale devices of a's account fill the bound; a new
		// device's advert evicts the ones in no group roster.
		advertFor := func(dev []byte) *mbxseal.Advert {
			raw, err := mbxseal.SignAdvert(a.id.PrivateKey(), dev, a.mbxKeys.Public())
			if err != nil {
				t.Fatal(err)
			}
			adv, err := mbxseal.ParseAdvert(raw)
			if err != nil {
				t.Fatal(err)
			}
			return adv
		}
		for i := 0; len(b.pinsOf(a.Fingerprint())) < 16; i++ {
			dev := bytes.Repeat([]byte{byte(i + 1)}, 32)
			b.pinMailboxAdvert(a.Fingerprint(), advertFor(dev))
		}
		fresh := bytes.Repeat([]byte{0xEE}, 32)
		b.pinMailboxAdvert(a.Fingerprint(), advertFor(fresh))
		if !b.mbxPinned(a.Fingerprint(), fresh) {
			t.Fatal("a full bound of stale pins kept a new device out")
		}
		if !b.mbxPinned(a.Fingerprint(), mailboxKeyOf(a.myCredential)) {
			t.Fatal("eviction dropped a device that is in a roster")
		}
		if n := len(b.pinsOf(a.Fingerprint())); n != 2 {
			t.Fatalf("%d pins after eviction, want 2", n)
		}
	})
}

// An old peer (never advertised) gets version 1 from us, and its version 1
// envelopes are accepted, until require_pq is on.
func TestMailboxClassicalPeer(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	old, b := startClassicalService(t, ctx), startService(t, ctx)
	g := guildWith(t, old, b)
	old.mu.RLock()
	groupID := old.guilds[g.ID].GroupID
	old.mu.RUnlock()
	ch := g.Channels[0].ID
	waitFor(t, 30*time.Second, func() bool {
		_, ok := b.mailboxPubFor(old.Fingerprint())
		return ok
	}, "b never learned the old peer's classical key")
	time.Sleep(2 * time.Second) // profiles settle; the old peer must still be unpinned
	if b.mbxPinned(old.Fingerprint(), mailboxKeyOf(old.myCredential)) {
		t.Fatal("a peer that never advertised is pinned")
	}
	if _, v, ok := b.mbxSealFor(old.myCredential, []byte("x")); !ok || v != 1 {
		t.Fatalf("to a classical-only peer b sealed version %d", v)
	}

	m, ct := mailboxCT(t, ctx, old, groupID, ch, "from an old build")
	env, v, ok := old.mbxSealFor(b.myCredential, old.mbxPayloadFor(groupID, ct))
	if !ok || v != 1 {
		t.Fatalf("the classical-only peer sealed version %d", v)
	}
	b.receiveMailboxEnvelope(env)
	if !mbxDelivered(b, m.ID) {
		t.Fatal("version 1 from a peer that never advertised was refused")
	}

	if err := b.SetMailboxRequirePQ(true); err != nil {
		t.Fatal(err)
	}
	m2, ct2 := mailboxCT(t, ctx, old, groupID, ch, "after require_pq")
	env2, _, _ := old.mbxSealFor(b.myCredential, old.mbxPayloadFor(groupID, ct2))
	b.receiveMailboxEnvelope(env2)
	if mbxDelivered(b, m2.ID) || refusedCount(t, b) != 1 || b.MailboxHeldCount() != 1 {
		t.Fatal("require_pq did not refuse (and keep) a classical envelope")
	}
	held, _ := b.MailboxRefused()
	if held[0].Delivered || held[0].MessageID != m2.ID {
		t.Fatalf("wrong held row %+v", held[0])
	}
	// M1: the owner can see it and let it in.
	if err := b.ReleaseMailboxRefused(held[0].ID); err != nil {
		t.Fatal(err)
	}
	if !mbxDelivered(b, m2.ID) || refusedCount(t, b) != 0 {
		t.Fatal("releasing a held message did not deliver it")
	}

	// A third one, discarded.
	m3, ct3 := mailboxCT(t, ctx, old, groupID, ch, "discard me")
	env3, _, _ := old.mbxSealFor(b.myCredential, old.mbxPayloadFor(groupID, ct3))
	b.receiveMailboxEnvelope(env3)
	held, _ = b.MailboxRefused()
	if len(held) != 1 {
		t.Fatal("not held")
	}
	if err := b.DiscardMailboxRefused(held[0].ID); err != nil {
		t.Fatal(err)
	}
	if mbxDelivered(b, m3.ID) || refusedCount(t, b) != 0 {
		t.Fatal("discard delivered or kept the message")
	}

	// L2: if the held copy cannot be kept, the message is delivered, not lost.
	b.store.InjectFault(func(op string) error {
		if op == store.OpKeepRefused {
			return errors.New("disk full")
		}
		return nil
	})
	m4, ct4 := mailboxCT(t, ctx, old, groupID, ch, "cannot keep")
	env4, _, _ := old.mbxSealFor(b.myCredential, old.mbxPayloadFor(groupID, ct4))
	b.receiveMailboxEnvelope(env4)
	b.store.InjectFault(nil)
	if !mbxDelivered(b, m4.ID) {
		t.Fatal("a message whose held copy failed to save was lost")
	}
}

// A pin survives a restart: it lives in the store, so a downgrade right
// after a restart is refused like any other.
func TestMailboxPinSurvivesRestart(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bDir := t.TempDir()
	a := startService(t, ctx)
	b := startServiceWithBootstrap(t, ctx, bDir, nil)
	guildWith(t, a, b)
	aDev := mailboxKeyOf(a.myCredential)
	waitFor(t, 60*time.Second, func() bool { return b.mbxPinned(a.Fingerprint(), aDev) }, "b never pinned a")
	_ = b.Close()
	b2 := startServiceWithBootstrap(t, ctx, bDir, nil)
	if !b2.mbxPinned(a.Fingerprint(), aDev) {
		t.Fatal("pin lost across a restart")
	}
	if _, v, ok := b2.mbxSealFor(a.myCredential, []byte("x")); !ok || v != 2 {
		t.Fatalf("after a restart b sealed version %d to a pinned device", v)
	}

	// L7: a pin row whose advert does not match its account, device or keys
	// is not loaded.
	bogus := bytes.Repeat([]byte{7}, 32)
	if _, err := b2.store.PinMailboxDevice(bogus, "SOMEONE-ELSE", []byte("k"), b2.mbxPin(a.Fingerprint(), aDev).Raw); err != nil {
		t.Fatal(err)
	}
	_ = b2.Close()
	b3 := startServiceWithBootstrap(t, ctx, bDir, nil)
	if b3.mbxPinned("SOMEONE-ELSE", bogus) || b3.mbxPinned("SOMEONE-ELSE", aDev) {
		t.Fatal("an inconsistent pin row was loaded")
	}
	if !b3.mbxPinned(a.Fingerprint(), aDev) {
		t.Fatal("the good pin was lost")
	}
}

// Our own profile carries adverts; a peer's stored copy of it does not. The
// sync digest must not tell them apart, or sync resends the profile forever
// (and each resend wiped the now-playing line: richpresence_test caught it).
func TestProfileDigestIgnoresAdverts(t *testing.T) {
	p := Profile{Name: "a", MailboxPub: []byte("x")}
	q := p
	q.MailboxPQ = [][]byte{[]byte("advert")}
	if digestProfile(p) != digestProfile(q) {
		t.Fatal("adverts change the profile digest")
	}
}
