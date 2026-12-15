package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/chanseal"
	"github.com/ZahakJ/concord/internal/identity"
)

// Review A1. A guild whose owner never signed a bot_access record behaves as
// it did before the feature, and a member cannot use the tolerant handling of
// audience grants (§3.6) to fill its tables: a grant for an audience this
// node's fold does not have is kept only if it hands this account a key,
// only if it is no larger than a grant of this guild can be, and only a few
// at a time.
func TestAudienceGrantsInGuildWithNoRule(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withChanAccess(t)
	svcs, guildID, ch := guildOf(t, ctx, 3)
	owner, member, bot := svcs[0], svcs[1], svcs[2]
	if err := owner.MarkBot(guildID, bot.id.Fingerprint(), true); err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		waitUntil(t, 10*time.Second, func() bool { return s.IsMarkedBot(guildID, bot.id.Fingerprint()) }, "a node never saw the mark")
	}

	// Nothing of the rule is in force: the channel is open, sends are not
	// sealed, the marked bot reads, and its copy carries no mark.
	for _, s := range svcs {
		if k, _ := s.sealScope(guildID, ch); k != scopeOpen || s.channelGateOnly(guildID, ch) || s.botRuleOn(guildID) {
			t.Fatal("a guild with no record is sealed")
		}
		if r, v, p := s.ChannelAccessFlags(guildID, ch); r || !v || !p {
			t.Fatal("a guild with no record limits a channel")
		}
	}
	if out, sealed, err := owner.sealPayload(guildID, ch, []byte(`{}`), false); err != nil || sealed || string(out) != `{}` {
		t.Fatalf("a send in a guild with no record was sealed: %v %v", sealed, err)
	}
	m, err := owner.SendMessage(ch, "as ever", "", "")
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return holds(t, bot, ch, "as ever") && holds(t, member, ch, "as ever") }, "a marked bot did not read with no record")
	if got, _, _ := bot.store.MessageByID(m.ID); got.Unprotected {
		t.Fatal("a message in a guild with no record was marked unprotected")
	}

	ms := owner.guildMemberSet(guildID)
	var everyone []chanseal.Recipient
	for _, f := range ms.list {
		everyone = append(everyone, chanseal.Recipient{Fingerprint: f, AccountKey: ms.keys[f]})
	}
	mint := func(aud string, rs []chanseal.Recipient) (chanseal.Key, []byte) {
		k, _ := chanseal.NewKey()
		g, err := chanseal.MintAudience(k, guildID, aud, rs, member.id.PrivateKey(), time.Now().Unix(), "")
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(g)
		return k, raw
	}
	held := func() int {
		owner.chanKeys.mu.Lock()
		defer owner.chanKeys.mu.Unlock()
		n := 0
		for sc, m := range owner.chanKeysLocked().grants {
			if isAudienceID(sc) {
				n += len(m)
			}
		}
		return n
	}
	mF := member.id.Fingerprint()
	prev := grantBurst.set(100000)
	t.Cleanup(func() { grantBurst.set(prev) })

	// A grant that hands this account nothing is not kept.
	var others []chanseal.Recipient
	for _, r := range everyone {
		if r.Fingerprint != owner.id.Fingerprint() {
			others = append(others, r)
		}
	}
	_, raw := mint(audienceID(guildID, []string{"x"}), others)
	owner.acceptGrant(guildID, raw, mF)
	if held() != 0 {
		t.Fatal("a grant of an unknown audience that names this account nowhere was stored")
	}

	// A grant far larger than the guild is not kept.
	big := append([]chanseal.Recipient(nil), everyone...)
	for i := 0; i < 2*len(everyone)+audienceGrantSlack; i++ {
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		big = append(big, chanseal.Recipient{Fingerprint: identity.FingerprintOf(pub), AccountKey: pub})
	}
	_, raw = mint(audienceID(guildID, []string{"y"}), big)
	owner.acceptGrant(guildID, raw, mF)
	if held() != 0 {
		t.Fatal("a grant with more recipients than the guild could have was stored")
	}

	// A flood of well-formed ones stays at the cap, in memory and on disk.
	var last chanseal.Key
	var lastAud string
	for i := 0; i < 5*maxStrayAudienceGrants; i++ {
		lastAud = audienceID(guildID, []string{fmt.Sprint(i)})
		last, raw = mint(lastAud, everyone)
		owner.acceptGrant(guildID, raw, mF)
	}
	if n := held(); n > maxStrayAudienceGrants {
		t.Fatalf("a member made a guild with no rule hold %d audience grants", n)
	}
	rows, err := owner.store.ChannelGrants()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) > maxStrayAudienceGrants {
		t.Fatalf("%d audience grants on disk", len(rows))
	}

	// The tolerance itself is intact: the newest is held, and a frame under
	// it for a channel all of its recipients may read opens.
	frame, err := chanseal.SealAudience(last, guildID, lastAud, ch, []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if c, _, v := owner.openSealed(guildID, frame, nil); v != frameOpened || c != ch {
		t.Fatal("a frame under a key taken ahead of the rule did not open")
	}
}

// Review A2. A grant is published once. A member that missed it (offline when
// the key was minted) asks for it by key id as soon as a frame under it waits,
// and reads the frame then, not a minute later when a catch-up brings the row
// as history. A bot outside the audience that asks is sent nothing.
func TestMissedAudienceGrantIsFetched(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, bot, guildID, ch, _ := gatedTrio(t, ctx)
	if _, err := owner.SendMessage(ch, "one", "", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return holds(t, member, ch, "one") }, "the first message never arrived")
	_, aud := owner.sealScope(guildID, ch)
	k, ok := owner.currentKey(aud)
	if !ok {
		t.Fatal("setup: the owner sends under no key")
	}
	id := chanseal.IDOf(k)
	ask := []keyAsk{{Scope: aud, ID: fmt.Sprintf("%x", id[:])}}

	// The bot is not a recipient: asking gets it nothing.
	var forBot syncPayload
	owner.serveAskedGrants(guildID, bot.id.Fingerprint(), ask, &forBot)
	if len(forBot.Grants) != 0 {
		t.Fatal("a bot outside the audience was sent the audience's grant")
	}
	var forMember syncPayload
	owner.serveAskedGrants(guildID, member.id.Fingerprint(), ask, &forMember)
	if len(forMember.Grants[aud]) != 1 {
		t.Fatal("a recipient that asked was not sent the grant")
	}

	// Past the catch-up that follows a connect, so nothing but the ask can
	// bring the key.
	time.Sleep(3 * time.Second)
	member.forgetChannelSecrets(aud)
	if _, err := owner.SendMessage(ch, "two", "", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return holds(t, member, ch, "two") }, "a member that missed the grant did not fetch it")
	if _, ok := member.keyForFrame(guildID, aud, id); !ok {
		t.Fatal("the message arrived, but not under the live key")
	}
	if got, _, _ := member.store.MessageByID(lastID(t, member, ch, "two")); got.Unprotected {
		t.Fatal("a sealed message was marked unprotected")
	}
}

func lastID(t *testing.T, s *Service, ch, body string) string {
	t.Helper()
	msgs, err := s.store.Messages(ch, 500)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if m.Content == body {
			return m.ID
		}
	}
	return ""
}
