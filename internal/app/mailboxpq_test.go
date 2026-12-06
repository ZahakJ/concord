package app

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/mbxseal"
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

	t.Run("a stripped classical envelope from a pinned device is refused and kept", func(t *testing.T) {
		m, ct := mailboxCT(t, ctx, a, groupID, ch, "downgraded")
		plain, _ := json.Marshal(mbxPayload{GroupID: groupID, CT: ct}) // no advert: what a downgrade looks like
		env, err := mbxseal.SealV1(b.mbxKeys.Public().X25519, plain)
		if err != nil {
			t.Fatal(err)
		}
		before := refusedCount(t, b)
		b.receiveMailboxEnvelope(env)
		if mbxDelivered(b, m.ID) {
			t.Fatal("classical envelope from a pinned device was delivered")
		}
		r, _ := b.MailboxRefused()
		if len(r) != before+1 || !bytes.Equal(r[len(r)-1].Envelope, env) || r[len(r)-1].Account != a.Fingerprint() {
			t.Fatal("refused envelope not kept", len(r), before)
		}
		var kept domain.Message
		if json.Unmarshal(r[len(r)-1].Plaintext, &kept) != nil || kept.ID != m.ID {
			t.Fatal("refused envelope kept without its message")
		}
	})

	t.Run("a classical envelope carrying the sender's own advert is accepted", func(t *testing.T) {
		// An updated sender that has not yet learned our key seals version 1
		// and says so by carrying its advert inside.
		m, ct := mailboxCT(t, ctx, a, groupID, ch, "not yet learned")
		plain, _ := json.Marshal(mbxPayload{GroupID: groupID, CT: ct, Q: a.mbxAdvert})
		env, _ := mbxseal.SealV1(b.mbxKeys.Public().X25519, plain)
		b.receiveMailboxEnvelope(env)
		if !mbxDelivered(b, m.ID) {
			t.Fatal("version 1 with the sender's advert was refused")
		}
	})

	t.Run("another account's advert does not excuse a downgrade", func(t *testing.T) {
		m, ct := mailboxCT(t, ctx, a, groupID, ch, "borrowed advert")
		plain, _ := json.Marshal(mbxPayload{GroupID: groupID, CT: ct, Q: b.mbxAdvert})
		env, _ := mbxseal.SealV1(b.mbxKeys.Public().X25519, plain)
		before := refusedCount(t, b)
		b.receiveMailboxEnvelope(env)
		if mbxDelivered(b, m.ID) || refusedCount(t, b) != before+1 {
			t.Fatal("a classical envelope with someone else's advert was not refused and kept")
		}
	})

	t.Run("a refused classical ciphertext stays refused through the retry stash", func(t *testing.T) {
		m, ct := mailboxCT(t, ctx, a, groupID, ch, "stashed")
		plain, _ := json.Marshal(mbxPayload{GroupID: groupID, CT: ct})
		env, _ := mbxseal.SealV1(b.mbxKeys.Public().X25519, plain)
		before := refusedCount(t, b)
		b.stashCiphertextVia(groupID, ct, &mbxLane{version: 1, env: env})
		b.retryPendingCiphertexts(groupID)
		if mbxDelivered(b, m.ID) || refusedCount(t, b) != before+1 {
			t.Fatal("a classical mailbox ciphertext slipped through the retry stash")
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
}

// An old peer (never advertised) gets version 1 from us, and its version 1
// envelopes are accepted, until require_pq is on.
func TestMailboxClassicalPeer(t *testing.T) {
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
	if mbxDelivered(b, m2.ID) || refusedCount(t, b) != 1 {
		t.Fatal("require_pq did not refuse (and keep) a classical envelope")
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
