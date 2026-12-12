package app

import (
	"context"
	"strings"
	"testing"
	"time"
)

// D6: a declared bot is marked by the moderator who admits it, and a
// moderator's unmark stands against every later declaration.
func TestDeclaredBotMarkedAtAdmission(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner := startService(t, ctx)
	g, err := owner.CreateGuild("workshop")
	if err != nil {
		t.Fatal(err)
	}
	code, err := owner.InviteCode(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	bot := startService(t, ctx)
	bot.declaredBot = true
	if _, err := bot.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	fpr := bot.id.Fingerprint()
	waitUntil(t, 20*time.Second, func() bool { return owner.IsMarkedBot(g.ID, fpr) }, "the admitted bot was never marked")
	waitUntil(t, 20*time.Second, func() bool { return bot.IsMarkedBot(g.ID, fpr) }, "the bot's node never folded its mark")

	if err := owner.MarkBot(g.ID, fpr, false); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, func() bool { return !owner.IsMarkedBot(g.ID, fpr) }, "unmark did not apply")
	bot.announceProfileForce(g.ID)
	time.Sleep(2 * time.Second)
	if owner.IsMarkedBot(g.ID, fpr) {
		t.Fatal("a bot's declaration overrode a moderator's unmark")
	}
}

// A bot that joined before declarations existed is marked by the owner when
// its profile first says it is one; a member who is not the owner does not
// publish the mark.
func TestDeclaredBotMarkedOnAnnounce(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, _ := guildOf(t, ctx, 3)
	owner, member, bot := svcs[0], svcs[1], svcs[2]
	fpr := bot.id.Fingerprint()
	if owner.IsMarkedBot(guildID, fpr) {
		t.Fatal("marked before it declared anything")
	}
	bot.declaredBot = true
	bot.announceProfileForce(guildID)
	waitUntil(t, 20*time.Second, func() bool { return member.IsMarkedBot(guildID, fpr) }, "the declared bot was never marked")
	ops, _ := owner.GovernanceLog(guildID, 0, 1000)
	marks := 0
	for _, e := range ops {
		if e.Type == "bot_mark" {
			marks++
			if e.Signer != owner.id.Fingerprint() {
				t.Fatalf("bot mark published by %s, not the owner", e.Signer)
			}
		}
	}
	if marks != 1 {
		t.Fatalf("%d bot marks published, want 1", marks)
	}
}

func TestDescribeChanACL(t *testing.T) {
	s := &Service{}
	roles := map[string]string{"r1": "Listeners", "r2": "Staff"}
	cases := []struct {
		acl  ChanACL
		want string
	}{
		{ChanACL{View: AccessRule{Mode: accessDeny, Bots: true}, Send: AccessRule{Mode: accessOpen}}, "everyone except bots"},
		{ChanACL{View: AccessRule{Mode: accessOnly, AllowRoles: []string{"r2"}, Bots: true}, Send: AccessRule{Mode: accessOpen}}, "only Staff, never bots"},
		{ChanACL{View: AccessRule{Mode: accessOpen}, Send: AccessRule{Mode: accessDeny, DenyRoles: []string{"gone", "r1"}}}, "everyone; posting: everyone who can read except a deleted role and Listeners"},
	}
	for _, c := range cases {
		if got := s.describeChanACL("g", c.acl.normalize().encode(), roles); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
	if got := s.describeChanACL("g", "{nonsense", roles); !strings.Contains(got, "unreadable") {
		t.Errorf("garbage described as %q", got)
	}
}

// D7: an allowed member with any device last seen on a build without the
// capability counts once; a fully updated one does not.
func TestOldBuildCount(t *testing.T) {
	s := &Service{}
	s.noteChanSealCap("A", "dev1", true)
	s.noteChanSealCap("A", "dev2", false)
	s.noteChanSealCap("B", "dev1", true)
	s.noteChanSealCap("C", "dev1", false)
	s.noteChanSealCap("C", "dev1", true) // updated since
	if n := s.oldBuildCount([]string{"A", "B", "C", "D"}); n != 1 {
		t.Fatalf("old builds = %d, want 1", n)
	}
}

// The declaration is live-only: it must not move a profile's sync digest, or
// older builds (which drop the field) would resend the profile forever.
func TestBotDeclarationNotDigested(t *testing.T) {
	p := Profile{Name: "Jabir", UpdatedAt: 5}
	q := p
	q.Bot = true
	if digestProfile(p) != digestProfile(q) {
		t.Fatal("the bot declaration changed the profile digest")
	}
	if string(encodeProfileBody(p)) != string(encodeProfileBody(q)) {
		t.Fatal("the bot declaration entered the signed profile record")
	}
}

// C4: one member whose account key cannot take a wrap is left out of the
// allowed set, and minting for everyone else goes on.
func TestUnusableKeyLeftOutOfAllowed(t *testing.T) {
	small := make([]byte, 32) // an order-4 point
	if usableAccountKey(small) {
		t.Fatal("setup: the zero encoding should be unusable")
	}
	ms := &memberSet{list: []string{"A", "B"}, keys: map[string][]byte{"A": small}, unusable: map[string]bool{"A": true}}
	st := newGuildState()
	st.guildID = "g"
	st.ChanAccess["c"] = ChanACL{View: AccessRule{Mode: accessDeny, Bots: true}, Send: AccessRule{Mode: accessOpen}}
	kept := ms.usable(st.AllowedSet("c", ms.list))
	if len(kept) != 1 || kept[0] != "B" {
		t.Fatalf("allowed = %v", kept)
	}
}
