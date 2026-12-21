package app

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/chanseal"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/store"
)

// Slice 2 of BOT-ACCESS.md (§10): audience keys, on every lane, with the
// adversarial cases.

// setBotAccessRaw signs a record from the owner's node, as SetBotAccess does,
// without the issuing switch (slice 4 adds the call).
func setBotAccessRaw(t *testing.T, owner *Service, guildID string, r BotAccessRec) {
	t.Helper()
	text := r.normalize().encode()
	if _, ok := parseBotAccess(text); !ok {
		t.Fatalf("record not canonical: %s", text)
	}
	if err := owner.issueBotAccess(guildID, text); err != nil {
		t.Fatal(err)
	}
}

// gatedTrio is restrictedTrio for the bot rule: the bot is marked, the rule
// denies bots, and the bot is granted one channel (granted) and not the
// guild's first (ch).
func gatedTrio(t *testing.T, ctx context.Context) (owner, member, bot *Service, guildID, ch, granted string) {
	t.Helper()
	withChanAccess(t)
	svcs, guildID, ch := guildOf(t, ctx, 3)
	owner, member, bot = svcs[0], svcs[1], svcs[2]
	g, err := owner.CreateChannel(guildID, "bot-room", "text", "")
	if err != nil {
		t.Fatal(err)
	}
	granted = g.ID
	for _, s := range svcs {
		waitUntil(t, 10*time.Second, func() bool { return s.channelIn(guildID, granted) }, "a node never saw the channel")
	}
	bF := bot.id.Fingerprint()
	if err := owner.MarkBot(guildID, bF, true); err != nil {
		t.Fatal(err)
	}
	// A second bot, approved ahead of its admission and granted nothing, so
	// that the granted channel is sealed too (some marked bot may not read
	// it) and has an audience of its own: the people and the first bot.
	if err := owner.MarkBot(guildID, identityFprForTest(t), true); err != nil {
		t.Fatal(err)
	}
	setBotAccessRaw(t, owner, guildID, denyBots(grantChans(bF, granted)))
	for _, s := range svcs {
		waitUntil(t, 10*time.Second, func() bool { return s.channelGateOnly(guildID, ch) && s.channelGateOnly(guildID, granted) }, "a node never folded the bot rule")
	}
	waitAllowedAgree(t, svcs, guildID, ch)
	waitAllowedAgree(t, svcs, guildID, granted)
	return owner, member, bot, guildID, ch, granted
}

func TestBotAccessLanes(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, bot, guildID, ch, granted := gatedTrio(t, ctx)
	bF, mF := bot.id.Fingerprint(), member.id.Fingerprint()

	// The two predicates stay apart: the gate seals, it does not restrict.
	if owner.channelRestricted(guildID, ch) || !owner.channelSealed(guildID, ch) {
		t.Fatal("the gated channel reads as restricted, or not sealed")
	}
	// Both channels are sealed: ch for the people, granted for the people
	// and the bot. Two audiences, two keys.
	k1, a1 := owner.sealScope(guildID, ch)
	k2, a2 := owner.sealScope(guildID, granted)
	if k1 != scopeAudience || k2 != scopeAudience || a1 == a2 {
		t.Fatalf("scopes %v %s / %v %s", k1, a1, k2, a2)
	}

	// Messages: the member reads both, the bot only the granted one.
	const secret, public = "people only", "for the bot too"
	if _, err := owner.SendMessage(ch, secret, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.SendMessage(granted, public, "", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return holds(t, member, ch, secret) && holds(t, member, granted, public) }, "the member missed a message")
	waitUntil(t, 20*time.Second, func() bool { return holds(t, bot, granted, public) }, "the bot never got the granted channel's message")
	time.Sleep(500 * time.Millisecond)
	if holds(t, bot, ch, secret) || bot.sealedWaiting.len() != 0 {
		t.Fatal("the bot stored or stashed the ungranted channel's message")
	}
	if ms, _ := member.store.Messages(ch, 10); len(ms) == 0 || ms[0].Unprotected {
		t.Fatal("a sealed message was marked unprotected")
	}
	// The bot holds the key of its audience and never the people's.
	if _, ok := bot.chanKeyCount(a1); ok {
		t.Fatal("the bot holds the people's audience key")
	}
	if _, ok := bot.chanKeyCount(a2); !ok {
		t.Fatal("the bot does not hold its own audience's key")
	}

	// Side lanes: typing and voice signalling.
	out, ok := owner.sealSide(ch, []byte{typingStart})
	if !ok || !chanseal.IsAudience(out) || bytesContains(out, []byte(ch)) {
		t.Fatal("a gated channel's side payload went out unsealed, or naming its channel")
	}
	if pt, ok := member.openSide(ch, out); !ok || len(pt) != 1 {
		t.Fatal("the member could not open the side payload")
	}
	if _, ok := bot.openSide(ch, out); ok {
		t.Fatal("the bot opened a gated side payload")
	}
	if _, ok := bot.sealSide(ch, []byte{typingStart}); ok {
		t.Fatal("the bot's node would signal in a channel it may not read")
	}
	if bot.sideTopicWanted(guildID, ch) || !bot.sideTopicWanted(guildID, granted) {
		t.Fatal("wrong side-topic subscription for the bot")
	}
	if owner.callMember(ch, bF) || !owner.callMember(granted, bF) || !owner.callMember(ch, mF) {
		t.Fatal("voice: wrong call membership")
	}

	// Receipts.
	sealed, ok := owner.sealMetaFor(guildID, guildMeta{Type: "read_receipt", ChannelID: ch, Since: 1, At: 2})
	if !ok || sealed.Type != "sealed" || bytesContains(sealed.Sealed, []byte(ch)) {
		t.Fatal("receipt not sealed, or naming its channel")
	}
	if inner, ok := member.openSealedMeta(guildID, sealed.Sealed); !ok || inner.ChannelID != ch {
		t.Fatal("the member could not open the receipt")
	}
	if _, ok := bot.openSealedMeta(guildID, sealed.Sealed); ok {
		t.Fatal("the bot opened a gated receipt")
	}

	// Files, mailbox, panels: the filters every lane asks.
	if bot.mayDepositFor(true, guildID, ch, nil) && owner.mayDepositFor(owner.channelSealed(guildID, ch), guildID, ch, bot.id.PublicKey()) {
		t.Fatal("a mailbox deposit for the gated channel would go to the bot")
	}
	if owner.inBlobScope(bF, store.BlobScope{Channels: []string{ch}}) {
		t.Fatal("a file of the gated channel is in the bot's scope")
	}
	if !owner.inBlobScope(bF, store.BlobScope{Channels: []string{granted}}) {
		t.Fatal("a file of the granted channel is out of the bot's scope")
	}
	for _, pc := range owner.panelSyncChannels(owner.guildClone(guildID), bF) {
		if pc.id == ch {
			t.Fatal("panel sync would serve the gated channel to the bot")
		}
	}

	// Sync: the bot asks and gets nothing of ch; the member gets ch's rows
	// under a key wrapped to it alone.
	_ = bot.syncGuildFromPeerOnce(guildID, owner.host.PeerID())
	if holds(t, bot, ch, secret) {
		t.Fatal("sync served the gated channel to the bot")
	}
	if err := member.store.PurgeChannel(ch); err != nil {
		t.Fatal(err)
	}
	// One catch-up runs per guild and peer at a time: under load the
	// member's own background catch-up can be the one in flight, and this
	// call then returns without having asked. Ask until the rows are in.
	deadline := time.Now().Add(30 * time.Second)
	for {
		mustSync(t, member, guildID, owner)
		if holds(t, member, ch, secret) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the member did not get the gated channel back through sync")
		}
		time.Sleep(200 * time.Millisecond)
	}
	// The one-answer key is not kept by either side.
	if n, _ := member.chanKeyCount(a1); n > 1 {
		t.Fatalf("the member stored %d keys for its audience; the sync key was kept", n)
	}
}

// chanKeyCount is how many keys this node holds under a scope.
func (s *Service) chanKeyCount(scope string) (int, bool) {
	s.chanKeys.mu.Lock()
	defer s.chanKeys.mu.Unlock()
	n := len(s.chanKeysLocked().keys[scope])
	return n, n > 0
}

func (s *Service) guildClone(guildID string) domain.Guild {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.guilds[guildID].Clone()
}

// §3.6: an unsealed message in a channel only the gate seals, from an account
// that may read it, is taken and marked; in a restricted channel it is still
// dropped; from the bot, where it may not read, it is dropped.
func TestBotAccessTolerantReceiver(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, bot, guildID, ch, _ := gatedTrio(t, ctx)
	m := signedMsg(owner, ch, "from an older build")
	raw, _ := json.Marshal(m)
	publishRaw(t, owner, guildID, ch, raw)
	waitUntil(t, 20*time.Second, func() bool { return holds(t, member, ch, "from an older build") }, "the unsealed message was lost")
	got, _, _ := member.store.MessageByID(m.ID)
	if !got.Unprotected {
		t.Fatal("the unsealed message was not marked")
	}
	// The bot posting in the clear where it may not read: dropped.
	bm := signedMsg(bot, ch, "bot where it may not post")
	braw, _ := json.Marshal(bm)
	publishRaw(t, bot, guildID, ch, braw)
	time.Sleep(time.Second)
	if holds(t, member, ch, "bot where it may not post") {
		t.Fatal("an unsealed post by a bot that may not read the channel was taken")
	}
	// A restricted channel keeps the strict rule.
	if err := owner.SetChannelAccess(guildID, ch, ChanACL{View: AccessRule{Mode: accessDeny, Bots: true}, Send: AccessRule{Mode: accessOpen}}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, func() bool { return member.channelRestricted(guildID, ch) }, "the restriction never arrived")
	m2 := signedMsg(owner, ch, "unsealed into a restricted channel")
	raw2, _ := json.Marshal(m2)
	publishRaw(t, owner, guildID, ch, raw2)
	time.Sleep(time.Second)
	if holds(t, member, ch, "unsealed into a restricted channel") {
		t.Fatal("a restricted channel took an unsealed message")
	}
}

// Adversarial: a grant that names the bot in an audience it is not in is never
// used to send; a minter outside the audience is refused; a frame whose inner
// channel is not in its audience is dropped; a flood of audience grants stays
// inside the caps.
func TestBotAccessAdversarialKeys(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, bot, guildID, ch, granted := gatedTrio(t, ctx)
	_, people := owner.sealScope(guildID, ch)
	_, botAud := owner.sealScope(guildID, granted)
	ms := member.guildMemberSet(guildID)
	var everyone []chanseal.Recipient
	for _, f := range ms.list {
		everyone = append(everyone, chanseal.Recipient{Fingerprint: f, AccountKey: ms.keys[f]})
	}
	mint := func(by *Service, aud string, rs []chanseal.Recipient) (chanseal.Key, []byte) {
		k, _ := chanseal.NewKey()
		g, err := chanseal.MintAudience(k, guildID, aud, rs, by.id.PrivateKey(), time.Now().Unix(), "")
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(g)
		return k, raw
	}

	// 1. The member wraps the people's audience key to the bot as well.
	k, raw := mint(member, people, everyone)
	if _, ok := owner.acceptGrant(guildID, raw, member.id.Fingerprint()); !ok {
		t.Fatal("setup: the member's grant was not stored")
	}
	if _, ok := bot.acceptGrant(guildID, raw, member.id.Fingerprint()); !ok {
		t.Fatal("setup: the bot did not take its wrap")
	}
	for i := 0; i < 3; i++ {
		frame, sealed, err := owner.sealPayload(guildID, ch, []byte(`{}`), false)
		if err != nil || !sealed {
			t.Fatal(err)
		}
		if _, id, _, _ := chanseal.PeekScope(frame); id == chanseal.IDOf(k) {
			t.Fatal("an honest sender sealed under a key wrapped to the bot")
		}
	}

	// 2. The bot mints for the people's audience: refused by every honest
	// node, never stored.
	_, braw := mint(bot, people, everyone)
	if _, ok := owner.acceptGrant(guildID, braw, bot.id.Fingerprint()); ok {
		t.Fatal("a grant minted by a bot outside the audience was stored")
	}

	// 3. A frame for ch sealed under the bot's audience key: the bot can open
	// it, so every honest receiver drops it.
	bk, ok := member.currentKey(botAud)
	if !ok {
		_, _, _ = member.sealPayload(guildID, granted, []byte(`{}`), false)
		bk, ok = member.currentKey(botAud)
	}
	if !ok {
		t.Fatal("setup: the member holds no key for the bot's audience")
	}
	bid := chanseal.IDOf(bk)
	waitUntil(t, 10*time.Second, func() bool { _, ok := owner.keyForFrame(guildID, botAud, bid); return ok }, "the owner never got the member's key")
	msg := signedMsg(member, ch, "leaked into the bot's audience")
	mraw, _ := json.Marshal(msg)
	frame, err := chanseal.SealAudience(bk, guildID, botAud, ch, mraw)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, v := owner.openSealed(guildID, frame, nil); v != frameDrop {
		t.Fatal("a frame whose channel is not in its audience was taken")
	}
	// The same frame naming the right channel is taken.
	ok2, _ := chanseal.SealAudience(bk, guildID, botAud, granted, []byte("x"))
	if c, _, v := owner.openSealed(guildID, ok2, nil); v != frameOpened || c != granted {
		t.Fatal("a proper frame of the bot's audience was refused")
	}

	// 4. A flood: 3,000 audience grants from one member stay inside the
	// rate limit and the per-guild cap.
	prev := grantBurst.set(100000)
	t.Cleanup(func() { grantBurst.set(prev) })
	for i := 0; i < 3000; i++ {
		_, r := mint(member, audienceID(guildID, []string{fmt.Sprint(i)}), everyone[:1])
		_ = r
	}
	for i := 0; i < maxGrantsPerGuild+200; i++ {
		_, r := mint(member, people, everyone)
		owner.acceptGrant(guildID, r, member.id.Fingerprint())
	}
	owner.chanKeys.mu.Lock()
	gn, kn := owner.chanKeysLocked().guildTotalsLocked(guildID)
	owner.chanKeys.mu.Unlock()
	if gn > maxGrantsPerGuild || kn > maxKeysPerGuild {
		t.Fatalf("a flood took the guild to %d grants and %d keys", gn, kn)
	}
	// The owner still sends, under a key of its own choosing.
	if _, err := owner.SendMessage(ch, "after the flood", "", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return holds(t, member, ch, "after the flood") }, "a flood locked the channel")
}

// currentKey is the key this node sends with under a scope.
func (s *Service) currentKey(scope string) (chanseal.Key, bool) {
	s.chanKeys.mu.Lock()
	defer s.chanKeys.mu.Unlock()
	c := s.chanKeysLocked()
	id, ok := c.sending[scope]
	if !ok {
		return chanseal.Key{}, false
	}
	k := c.keys[scope][id]
	if k == nil {
		return chanseal.Key{}, false
	}
	return k.key, true
}

// A grant's from-time holds history back: granted from now, the bot gets
// nothing older through sync; granted again with all history, it does.
func TestBotAccessHistoryFrom(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, bot, guildID, ch, granted := gatedTrio(t, ctx)
	bF := bot.id.Fingerprint()
	if _, err := owner.SendMessage(ch, "before the grant", "", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return holds(t, member, ch, "before the grant") }, "member missed it")
	time.Sleep(1100 * time.Millisecond)
	setBotAccessRaw(t, owner, guildID, denyBots(BotGrant{Bot: bF, Channels: []ChanGrant{{ID: ch, From: time.Now().Unix()}, {ID: granted}}}))
	waitUntil(t, 10*time.Second, func() bool { return bot.canSeeChannel(guildID, ch, bF) }, "the bot never folded its grant")
	_ = bot.syncGuildFromPeerOnce(guildID, owner.host.PeerID())
	if holds(t, bot, ch, "before the grant") {
		t.Fatal("sync served the bot a row from before its grant")
	}
	waitAllowedAgree(t, []*Service{owner, member, bot}, guildID, ch)
	if _, err := owner.SendMessage(ch, "after the grant", "", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return holds(t, bot, ch, "after the grant") }, "the bot never got the channel after its grant")
	// All history.
	setBotAccessRaw(t, owner, guildID, denyBots(grantChans(bF, ch, granted)))
	waitUntil(t, 10*time.Second, func() bool {
		return bot.botHistoryFrom(guildID, ch, bF) == 0 && owner.botHistoryFrom(guildID, ch, bF) == 0
	}, "the new grant never folded")
	// The fold shows before the bot has dropped its later-only copy and its
	// marks (refetchEarlierGrants); a sync that lands in between still asks
	// from the old mark. The next one asks again from the start.
	// A sync cut short (EOF on a busy runner) is tried again with the rest.
	waitUntil(t, 30*time.Second, func() bool {
		_ = bot.syncGuildFromPeer(guildID, owner.host.PeerID())
		return holds(t, bot, ch, "before the grant")
	}, "granted with all history, the bot did not get it")
	// Withdrawn: the honest bot drops the channel's rows and keys.
	setBotAccessRaw(t, owner, guildID, denyBots(grantChans(bF, granted)))
	waitUntil(t, 20*time.Second, func() bool { return !holds(t, bot, ch, "before the grant") && !holds(t, bot, ch, "after the grant") }, "the bot kept the withdrawn channel's rows")
	_, people := bot.sealScope(guildID, ch)
	if _, ok := bot.chanKeyCount(people); ok {
		t.Fatal("the bot kept a key of an audience it left")
	}
}

// A backdated kick of the bot, by a moderator, changes nothing the gate seals:
// sealing is read from owner-signed ops alone.
func TestBotAccessBackdatedKickDoesNotUnseal(t *testing.T) {
	w := newWorld(t, 4)
	owner, mod, bot := w.ids[0], w.ids[1], w.fps[2]
	ops := []govOp{
		upsertRole(owner, 1, "r_mod", "Mod", PermManageMembers, 20),
		assignRole(owner, 2, w.fps[1], "r_mod", true),
		botOp(owner, 3, testGuild, bot, true),
		botAccessOp(owner, 4, testGuild, 1, denyBots()),
	}
	st := replayIn(owner, ops)
	if !st.GatedIn("c1", "") {
		t.Fatal("setup")
	}
	for _, typ := range []string{"remove_member", "ban"} {
		st = replayIn(owner, append(append([]govOp(nil), ops...), banOp(mod, 1, typ, bot)))
		if !st.GatedIn("c1", "") || st.CanSee("c1", bot) {
			t.Fatalf("a backdated %s unsealed the guild", typ)
		}
	}
}

// The predicate classification (§3.4): every caller of channelRestricted and
// channelSealed is listed, with whether it wants the channel's own record
// ("restricted": a feature that refuses a channel with a limited readership,
// or the strict rule of §7.7) or everything that seals ("sealed").
func TestSealPredicateCallersClassified(t *testing.T) {
	want := map[string]string{
		"chanaccess_svc.go:ChannelMembers":    "sealed",
		"chankeys.go:acceptGrant":             "restricted", // a channel grant is only for a restricted channel
		"chronimport.go:buildImportStructure": "restricted",
		"chronimport.go:pristineChannel":      "restricted",
		"guild.go:SetChannelLinks":            "restricted", // plus botReadsOnly for the gate
		"guild.go:createThreadWith":           "sealed",
		"guild.go:receiveGuildMeta":           "restricted", // an unsealed receipt is taken in a gate-only channel (§3.6)
		"guild.go:deliverMessageAs":           "restricted", // likewise a message, marked
		"mailbox.go:depositForOfflineIn":      "sealed",
		"panelsync.go:panelSyncChannels":      "sealed",
		"panelsync.go:openPanelCells":         "sealed",
		"panelsync.go:applySyncedCells":       "sealed",
		"voicepeek.go:peekableRoom":           "restricted",
		"sync.go:handleSyncRequest":           "sealed",
		"chanlane.go:sealSyncPayload":         "sealed",
		"chanlane.go:openSyncSealed":          "sealed",
		"chanlane.go:openSide":                "restricted", // a plain side signal is taken where only the gate seals
		"chanlane.go:sideTopicWanted":         "sealed",
		"chanlane.go:sealMetaFor":             "sealed",
		"chanlane.go:enforceExclusions":       "sealed",
		"audience.go:channelSealed":           "n/a",
		"audience.go:channelGateOnly":         "n/a",
		"chanaccess_svc.go:channelRestricted": "n/a",
	}
	got := sealPredicateCallers(t)
	for site, pred := range got {
		w, ok := want[site]
		if !ok {
			t.Errorf("%s calls %s and is not classified: does it want the channel's own record, or everything that seals? (botaccess_lane_test.go)", site, pred)
			continue
		}
		if w != "n/a" && w != pred {
			t.Errorf("%s calls %s; classified %s", site, pred, w)
		}
	}
	for site, w := range want {
		if _, ok := got[site]; !ok && w != "n/a" {
			t.Errorf("%s is classified but calls neither predicate: drop the line", site)
		}
	}
	if len(got) < 15 {
		t.Fatalf("found only %d callers; the scan is broken", len(got))
	}
}

// sealPredicateCallers maps "file:func" to the predicate it calls, for every
// non-test file of this package.
func sealPredicateCallers(t *testing.T) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	files, _ := filepath.Glob("*.go")
	out := map[string]string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range af.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				switch sel.Sel.Name {
				case "channelRestricted":
					out[f+":"+fn.Name.Name] = "restricted"
				case "channelSealed", "channelGateOnly":
					if out[f+":"+fn.Name.Name] == "" {
						out[f+":"+fn.Name.Name] = "sealed"
					}
				}
				return true
			})
		}
	}
	return out
}

func identityFprForTest(t *testing.T) string {
	return identity.FingerprintOf(mustID(t).PublicKey())
}
