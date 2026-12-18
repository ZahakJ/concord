package app

import (
	"context"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/crypto/mls"
	"github.com/ZahakJ/concord/internal/domain"
)

// The post-quantum welcome, through the app: guild joins, direct messages,
// and a build from before it in the same guild. The engine's own tests
// (internal/crypto/mls/pq_test.go) hold the rules; these show the app's join
// paths carry the sealed welcome end to end. docs/POST-QUANTUM.md.

func startOlderMLSService(t *testing.T, ctx context.Context) *Service {
	t.Helper()
	svc, err := Start(ctx, Config{
		DataDir: t.TempDir(), Passphrase: "test-pass", DisableMDNS: true,
		mlsClassicalOnly: true,
	})
	if err != nil {
		t.Fatalf("Start service: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func guildPQ(t *testing.T, s *Service, guildID string) mls.PQState {
	t.Helper()
	st, err := s.GuildPostQuantum(guildID)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// talk has from post in ch and waits for every one of to to hold it.
func talk(t *testing.T, ch, text string, from *Service, to ...*Service) {
	t.Helper()
	var m domain.Message
	waitFor(t, 60*time.Second, func() bool {
		if m.ID == "" {
			sent, err := from.SendMessage(ch, text, "", "")
			if err != nil {
				return false
			}
			m = sent
		}
		for _, r := range to {
			if _, ok, _ := r.store.MessageByID(m.ID); !ok {
				return false
			}
		}
		return true
	}, "a message did not reach every member: "+text)
}

func TestGuildJoinIsPostQuantumSealed(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, c := startService(t, ctx), startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b, c)
	ch := g.Channels[0].ID
	talk(t, ch, "from the owner", a, b, c)
	talk(t, ch, "from the last to join", c, a, b)
	for i, s := range []*Service{a, b, c} {
		if st := guildPQ(t, s, g.ID); !st.Protected {
			t.Errorf("member %d: the guild is %+v", i, st)
		}
	}
}

func TestDirectMessageIsPostQuantumSealed(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b := startService(t, ctx), startService(t, ctx)
	guildWith(t, a, b)
	dm, err := a.StartDM(b.Fingerprint())
	if err != nil {
		t.Fatalf("StartDM: %v", err)
	}
	ch := dm.Channels[0].ID
	waitFor(t, 60*time.Second, func() bool {
		g, ok := b.channelGuild(ch)
		return ok && g == dm.ID && b.guildHasMember(dm.ID, a.Fingerprint())
	}, "b never joined the DM")
	talk(t, ch, "from b", b, a)
	talk(t, ch, "from a", a, b)
	for i, s := range []*Service{a, b} {
		if st := guildPQ(t, s, dm.ID); !st.Protected {
			t.Errorf("side %d: the conversation is %+v", i, st)
		}
	}
}

// A build from before the sealed welcome, as owner and as joiner, beside
// builds that seal: everyone joins, everyone talks, and nobody calls the
// guild protected.
func TestOlderBuildAndSealingBuildsShareAGuild(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	t.Run("older owner", func(t *testing.T) {
		old, b, c := startOlderMLSService(t, ctx), startService(t, ctx), startService(t, ctx)
		g := guildWith(t, old, b, c)
		ch := g.Channels[0].ID
		talk(t, ch, "from the older owner", old, b, c)
		talk(t, ch, "from a sealing member", c, old, b)
		for _, s := range []*Service{b, c} {
			if st := guildPQ(t, s, g.ID); st.Protected {
				t.Errorf("a guild with an older owner is called protected")
			}
		}
	})
	t.Run("older joiner", func(t *testing.T) {
		a, old, c := startService(t, ctx), startOlderMLSService(t, ctx), startService(t, ctx)
		// The older build joins first, so the later join has a member that
		// could not follow a sealed commit.
		g := guildWith(t, a, old)
		code, err := a.InviteCode(g.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.JoinViaInvite(code); err != nil {
			t.Fatalf("JoinViaInvite: %v", err)
		}
		waitMemberCount(t, 60*time.Second, g.ID, 3, a, old, c)
		ch := g.Channels[0].ID
		talk(t, ch, "from the sealing owner", a, old, c)
		talk(t, ch, "from the older member", old, a, c)
		talk(t, ch, "from the sealing joiner", c, a, old)
		for _, s := range []*Service{a, c} {
			if st := guildPQ(t, s, g.ID); st.Protected {
				t.Errorf("a guild with an older member is called protected")
			}
		}
	})
}
