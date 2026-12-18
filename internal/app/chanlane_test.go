package app

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/chanseal"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/store"
)

func holds(t *testing.T, s *Service, ch, body string) bool {
	t.Helper()
	msgs, err := s.store.Messages(ch, 500)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if m.Content == body {
			return true
		}
	}
	return false
}

// restrictedTrio: owner, member, and a member marked as a bot, with bots denied
// the guild's first channel, every node agreeing.
func restrictedTrio(t *testing.T, ctx context.Context) (owner, member, bot *Service, guildID, ch string) {
	t.Helper()
	withChanAccess(t)
	svcs, guildID, ch := guildOf(t, ctx, 3)
	owner, member, bot = svcs[0], svcs[1], svcs[2]
	if err := owner.MarkBot(guildID, bot.id.Fingerprint(), true); err != nil {
		t.Fatal(err)
	}
	if err := owner.SetChannelAccess(guildID, ch, ChanACL{View: AccessRule{Mode: accessDeny, Bots: true}, Send: AccessRule{Mode: accessOpen}}); err != nil {
		t.Fatal(err)
	}
	waitAllowedAgree(t, svcs, guildID, ch)
	for _, s := range svcs {
		waitUntil(t, 10*time.Second, func() bool { return s.channelRestricted(guildID, ch) }, "a node never saw the restriction")
	}
	return owner, member, bot, guildID, ch
}

// publishRaw sends a frame on the channel's topic the way a modified client
// would: whatever payload it likes, MLS-encrypted as an honest one.
func publishRaw(t *testing.T, s *Service, guildID, ch string, payload []byte) {
	t.Helper()
	s.mu.RLock()
	groupID := s.guilds[guildID].GroupID
	s.mu.RUnlock()
	ct, err := s.mls.Encrypt(s.ctx, groupID, payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ps.Publish(s.ctx, domain.TopicID(groupID, ch), ct); err != nil {
		t.Fatal(err)
	}
}

func signedMsg(s *Service, ch, body string) domain.Message {
	m, _ := domain.NewMessage(ch, s.PublicKey(), body)
	m.Name = s.DisplayName()
	m.Sig = s.signMessage(m)
	return m
}

// Adversarial 1 and 7, and the ordinary case. The bot holds every guild key.
// A message to the denied channel reaches the member and not the bot: the bot
// stores nothing, stashes nothing, and a sync answer built for it carries no
// byte of the channel. The member reads the same channel through sync too.
func TestRestrictedChannelExcludesBot(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, bot, guildID, ch := restrictedTrio(t, ctx)

	const secret = "the quarterly numbers are bad"
	if _, err := owner.SendMessage(ch, secret, "", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return holds(t, member, ch, secret) }, "the allowed member never got the message")
	time.Sleep(500 * time.Millisecond)
	if holds(t, bot, ch, secret) {
		t.Fatal("the denied bot stored the message")
	}
	if n := bot.sealedWaiting.len(); n != 0 {
		t.Fatalf("the bot stashed %d sealed frames; an excluded node drops them", n)
	}
	if bot.ChannelAccess(guildID, ch, nil).CanView {
		t.Fatal("bot's own node thinks it may view")
	}

	// A sync answer built for the bot, opened with the bot's own MLS state.
	req, _ := json.Marshal(syncRequest{GuildID: guildID})
	raw, err := owner.handleSyncRequest(ctx, bot.host.PeerID(), req)
	if err != nil {
		t.Fatal(err)
	}
	var resp syncResponse
	_ = json.Unmarshal(raw, &resp)
	bot.mu.RLock()
	groupID := bot.guilds[guildID].GroupID
	bot.mu.RUnlock()
	dec, err := bot.mls.Decrypt(ctx, groupID, resp.Payload)
	if err != nil {
		t.Fatalf("bot could not open the sync payload at all: %v", err)
	}
	if bytes.Contains(dec.Plaintext, []byte(secret)) {
		t.Fatal("the sync payload served to the bot contains the message")
	}
	var p syncPayload
	_ = json.Unmarshal(dec.Plaintext, &p)
	if len(p.Messages[ch]) != 0 || len(p.Sealed[ch]) != 0 || len(p.Grants[ch]) != 0 {
		t.Fatal("the sync payload served to the bot names the restricted channel's rows or keys")
	}

	// The member, served the same way, gets the rows sealed and opens them.
	raw, _ = owner.handleSyncRequest(ctx, member.host.PeerID(), req)
	_ = json.Unmarshal(raw, &resp)
	dec2, err := member.mls.Decrypt(ctx, groupID, resp.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(dec2.Plaintext, []byte(secret)) {
		t.Fatal("restricted rows travelled in the clear inside the payload")
	}
	var p2 syncPayload
	_ = json.Unmarshal(dec2.Plaintext, &p2)
	if len(p2.Sealed[ch]) == 0 || len(p2.Grants[ch]) == 0 {
		t.Fatal("the member's payload lacks the sealed rows or their grant")
	}
	member.openSyncSealed(guildID, &p2, owner.id.Fingerprint())
	found := false
	for _, m := range p2.Messages[ch] {
		found = found || m.Content == secret
	}
	if !found {
		t.Fatal("the member could not open the sealed rows")
	}
	// The bot cannot open them even given the frame.
	p3 := syncPayload{Sealed: p2.Sealed, Grants: p2.Grants}
	bot.openSyncSealed(guildID, &p3, owner.id.Fingerprint())
	if len(p3.Messages[ch]) != 0 {
		t.Fatal("the bot opened sealed sync rows")
	}
	// Blob scope: a blob named only by the restricted channel is not served to
	// the bot.
	if owner.inBlobScope(bot.id.Fingerprint(), store.BlobScope{Channels: []string{ch}}) {
		t.Fatal("owner would serve the bot a blob of the restricted channel")
	}
	if !owner.inBlobScope(member.id.Fingerprint(), store.BlobScope{Channels: []string{ch}}) {
		t.Fatal("owner would not serve the member a blob of the channel")
	}
}

// Adversarial 3 (message half) and 10. The bot posts into the channel two
// ways: an unsealed message (an older build, or a modified client), and a
// frame sealed under a key it made up. A member on the restricted channel
// posts unsealed too. Honest nodes drop all three.
func TestForgedPostsIntoRestrictedChannelDropped(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, bot, guildID, ch := restrictedTrio(t, ctx)

	plain, _ := json.Marshal(signedMsg(bot, ch, "unsealed from the bot"))
	publishRaw(t, bot, guildID, ch, plain)
	k, _ := chanseal.NewKey()
	inner, _ := json.Marshal(signedMsg(bot, ch, "sealed under a key the bot made"))
	frame, _ := chanseal.Seal(k, guildID, ch, inner)
	publishRaw(t, bot, guildID, ch, frame)
	plain2, _ := json.Marshal(signedMsg(member, ch, "unsealed from a member"))
	publishRaw(t, member, guildID, ch, plain2)
	// And a sealed post under the real key, to prove the lane works at all.
	if _, err := member.SendMessage(ch, "sealed from a member", "", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return holds(t, owner, ch, "sealed from a member") }, "the honest sealed post never arrived")
	for _, body := range []string{"unsealed from the bot", "sealed under a key the bot made", "unsealed from a member"} {
		if holds(t, owner, ch, body) {
			t.Fatalf("owner stored %q", body)
		}
	}
	// The bot's own SendMessage refuses.
	if _, err := bot.SendMessage(ch, "hello", "", ""); err == nil {
		t.Fatal("the denied bot's node sent into the channel")
	}
}

// Adversarial 7. A responder the requester does not allow in the channel
// serves rows for it: not applied, and the cursor does not move past them.
func TestSyncFromExcludedResponderRefused(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, _, bot, guildID, ch := restrictedTrio(t, ctx)
	forged := signedMsg(bot, ch, "rows from a responder who is not allowed")
	p := syncPayload{Messages: map[string][]domain.Message{ch: {forged}}, Through: map[string]syncThrough{ch: {Seq: 99}}}
	owner.openSyncSealed(guildID, &p, bot.id.Fingerprint())
	if len(p.Messages[ch]) != 0 {
		t.Fatal("rows from an excluded responder survived")
	}
	if _, ok := p.Through[ch]; ok {
		t.Fatal("the cursor would move past rows that were refused")
	}
}

// Adversarial 8. Exclusion while the channel is in use: the first send after
// the excluding op is ingested uses a fresh key the excluded member does not
// hold.
func TestExclusionRekeysOnNextSend(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, bot, guildID, ch := restrictedTrio(t, ctx)
	if _, err := owner.SendMessage(ch, "before", "", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return holds(t, member, ch, "before") }, "first message never arrived")
	_, kBefore, _ := owner.channelSeal(guildID, ch)
	if _, ok := member.channelKeyByID(guildID, ch, chanseal.IDOf(kBefore)); !ok {
		t.Fatal("the member never held the first key")
	}
	// Exclude the member by name.
	if err := owner.SetChannelAccess(guildID, ch, ChanACL{View: AccessRule{Mode: accessDeny, Bots: true, DenyPeople: []string{member.id.Fingerprint()}}, Send: AccessRule{Mode: accessOpen}}); err != nil {
		t.Fatal(err)
	}
	_, kAfter, _ := owner.channelSeal(guildID, ch)
	if kAfter == kBefore {
		t.Fatal("the first send after the exclusion reused the old key")
	}
	if g := grantFor(owner, ch, chanseal.IDOf(kAfter)); g == nil || containsSorted(g.Recipients, member.id.Fingerprint()) || containsSorted(g.Recipients, bot.id.Fingerprint()) {
		t.Fatal("the new key is wrapped to an excluded account")
	}
	if _, err := owner.SendMessage(ch, "after", "", ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if holds(t, member, ch, "after") {
		t.Fatal("the excluded member read the message sent after its exclusion")
	}
}

// D3. A member let in later receives the channel's history over sync, as rows
// sealed under the current key; it is never given an old key.
func TestNewlyAllowedMemberGetsHistory(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, _, bot, guildID, ch := restrictedTrio(t, ctx)
	if _, err := owner.SendMessage(ch, "said while the bot was out", "", ""); err != nil {
		t.Fatal(err)
	}
	_, old, _ := owner.channelSeal(guildID, ch)
	if err := owner.MarkBot(guildID, bot.id.Fingerprint(), false); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, func() bool { return bot.canSeeChannel(guildID, ch, bot.id.Fingerprint()) }, "bot never saw itself unmarked")
	mustSync(t, bot, guildID, owner)
	if !holds(t, bot, ch, "said while the bot was out") {
		t.Fatal("the newly allowed bot did not receive the channel's history")
	}
	if _, ok := bot.channelKeyByID(guildID, ch, chanseal.IDOf(old)); ok {
		t.Fatal("the newly allowed bot was given the old key")
	}
}

// Send right, advisory. A listener role may read and not post: its node
// refuses, the view says so, and a post it makes anyway (sealed under the real
// key, which it holds) is dropped by honest nodes.
func TestListenerCannotPost(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, ch := guildOf(t, ctx, 3)
	owner, listener, other := svcs[0], svcs[1], svcs[2]
	role, _ := owner.UpsertRole(guildID, "", "Listener", "#999", 0, 1)
	_ = owner.AssignRole(guildID, listener.id.Fingerprint(), role, true)
	// View restricted (bots denied, nobody marked) so the lane is sealed, and
	// send denied to the role.
	_ = owner.SetChannelAccess(guildID, ch, ChanACL{
		View: AccessRule{Mode: accessDeny, Bots: true},
		Send: AccessRule{Mode: accessDeny, DenyRoles: []string{role}},
	})
	waitAllowedAgree(t, svcs, guildID, ch)
	waitUntil(t, 10*time.Second, func() bool {
		return !listener.ChannelAccess(guildID, ch, nil).CanSend
	}, "the listener's node never saw the send rule")
	v := listener.ChannelAccess(guildID, ch, nil)
	if !v.CanView || v.CanSend {
		t.Fatalf("listener view: canView=%v canSend=%v", v.CanView, v.CanSend)
	}
	if _, err := listener.SendMessage(ch, "may I?", "", ""); err == nil || !strings.Contains(err.Error(), "read but not post") {
		t.Fatalf("listener's send: %v", err)
	}
	// The modified client: sealed under the real key, published raw.
	mode, k, err := listener.channelSeal(guildID, ch)
	if err != nil || mode != sealWith {
		t.Fatalf("listener cannot seal: %v %v", mode, err)
	}
	inner, _ := json.Marshal(signedMsg(listener, ch, "posted anyway"))
	frame, _ := chanseal.Seal(k, guildID, ch, inner)
	publishRaw(t, listener, guildID, ch, frame)
	if _, err := other.SendMessage(ch, "ordinary post", "", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return holds(t, owner, ch, "ordinary post") }, "ordinary post never arrived")
	time.Sleep(300 * time.Millisecond)
	if holds(t, owner, ch, "posted anyway") {
		t.Fatal("an honest node kept the listener's post")
	}
	// The listener still reads.
	waitUntil(t, 20*time.Second, func() bool { return holds(t, listener, ch, "ordinary post") }, "the listener cannot read")
}

// The mailbox lane: for a restricted channel, a deposit goes to the devices
// of allowed accounts only, so an excluded device gets neither the envelope
// nor the push wake. Judged on the real MLS credentials of the group.
func TestMailboxDepositFilter(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, bot, guildID, ch := restrictedTrio(t, ctx)
	owner.mu.RLock()
	groupID := owner.guilds[guildID].GroupID
	owner.mu.RUnlock()
	creds, err := owner.mls.Members(ctx, groupID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, c := range creds {
		got[accountFingerprintOf(c)] = owner.mayDepositFor(true, guildID, ch, c)
	}
	if got[bot.id.Fingerprint()] || !got[member.id.Fingerprint()] {
		t.Fatalf("deposit filter: %v", got)
	}
	for _, c := range creds {
		if !owner.mayDepositFor(false, guildID, ch, c) {
			t.Fatal("an open channel filtered a deposit")
		}
	}
}
