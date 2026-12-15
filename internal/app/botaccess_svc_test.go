package app

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Slice 4 of BOT-ACCESS.md (§10): the calls, the suggested record, the build
// counts, and opt-in (the owner's decision: no build signs deny by default).

// A new guild signs nothing, and a guild with a bot and no record reads as
// today: every bot reads every open channel, nothing is sealed.
func TestBotAccessOptIn(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	withChanAccess(t)
	t.Setenv("CONCORD_BOT_ACCESS", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, general := guildOf(t, ctx, 2)
	owner, bot := svcs[0], svcs[1]
	owner.mu.RLock()
	for _, o := range owner.govOps[guildID] {
		if o.Type == "bot_access" {
			owner.mu.RUnlock()
			t.Fatal("a new guild signed a bot rule")
		}
	}
	owner.mu.RUnlock()
	bF := bot.id.Fingerprint()
	if err := owner.MarkBot(guildID, bF, true); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, func() bool { return bot.IsMarkedBot(guildID, bF) }, "mark never folded")
	v := owner.BotAccess(guildID)
	if v.On || v.Record != nil || owner.channelSealed(guildID, general) || !owner.canSeeChannel(guildID, general, bF) {
		t.Fatal("a marked bot with no record lost something")
	}
	if len(v.Bots) != 1 || v.Bots[0].Reads != "every open channel" || !v.Bots[0].InGuild {
		t.Fatalf("bots %+v", v.Bots)
	}
	if _, err := bot.SendMessage(general, "the bot was here", "", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return holds(t, owner, general, "the bot was here") }, "owner missed the bot's post")
	v = owner.BotAccess(guildID)
	if v.Suggested == nil || len(v.Suggested.Bots) != 1 || v.Suggested.Bots[0].Bot != bF ||
		len(v.Suggested.Bots[0].Channels) != 1 || v.Suggested.Bots[0].Channels[0].ID != general || v.Suggested.Bots[0].Channels[0].From != 0 {
		t.Fatalf("suggested %+v", v.Suggested)
	}
	// The suggestion, signed, keeps the bot where it works.
	if err := owner.SetBotAccess(guildID, *v.Suggested, v.Version, false); err != nil {
		t.Fatal(err)
	}
	other, err := owner.CreateChannel(guildID, "staff", "text", "")
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, func() bool { return bot.channelIn(guildID, other.ID) && bot.botRuleOn(guildID) }, "rule never folded")
	if !owner.canSeeChannel(guildID, general, bF) || owner.canSeeChannel(guildID, other.ID, bF) {
		t.Fatal("the suggested record did not keep the bot where it posts, or let it in elsewhere")
	}
	cv := owner.ChannelAccess(guildID, other.ID, nil)
	if !cv.Sealed || cv.Restricted || len(cv.BotReaders) != 1 || cv.BotReaders[0].CanRead || cv.BotReaders[0].Reason != "denied" {
		t.Fatalf("channel view %+v", cv)
	}
	if gv := owner.ChannelAccess(guildID, general, nil); gv.BotReaders[0].Reason != "granted" || !gv.BotReaders[0].CanRead {
		t.Fatalf("general view %+v", gv.BotReaders)
	}
}

func TestSetBotAccessGuards(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, general := guildOf(t, ctx, 2)
	owner, member := svcs[0], svcs[1]
	mF := member.id.Fingerprint()
	t.Setenv("CONCORD_BOT_ACCESS", "")
	if err := owner.SetBotAccess(guildID, denyBots(), 0, false); err == nil {
		t.Fatal("signed with issuing off")
	}
	if owner.BotAccess(guildID).CanEdit {
		t.Fatal("the screen offers Save with issuing off")
	}
	t.Setenv("CONCORD_BOT_ACCESS", "1")
	if err := member.SetBotAccess(guildID, denyBots(), 0, false); err == nil {
		t.Fatal("a member who is not the owner signed the rule")
	}
	if err := owner.SetBotAccess(guildID, denyBots(), 7, false); err == nil {
		t.Fatal("signed over a version it did not read")
	}
	// The member was last seen on a build that cannot read audience keys.
	owner.noteChanSealCap(mF, "dev", chanSealChannels)
	err := owner.SetBotAccess(guildID, denyBots(), 0, false)
	if err == nil || !strings.Contains(err.Error(), "1 members") {
		t.Fatalf("old builds not counted: %v", err)
	}
	if v := owner.BotAccess(guildID); len(v.OldBuilds) != 1 || v.OldBuilds[0] != mF {
		t.Fatalf("old builds %v", v.OldBuilds)
	}
	bot := identityFprForTest(t)
	before := time.Now().Unix()
	rec := denyBots(BotGrant{Bot: bot, Channels: []ChanGrant{{ID: general, From: -1}}})
	if err := owner.SetBotAccess(guildID, rec, 0, true); err != nil {
		t.Fatalf("override refused: %v", err)
	}
	v := owner.BotAccess(guildID)
	if v.Version != 1 || v.Record == nil || len(v.Record.Bots) != 1 || v.Record.Bots[0].Channels[0].From < before {
		t.Fatalf("record %+v", v.Record)
	}
	if err := owner.SetBotAccess(guildID, denyBots(), 0, true); err == nil {
		t.Fatal("signed over a version it did not read, the second time")
	}
	if err := owner.SetBotAccess(guildID, BotAccessRec{}, 1, false); err != nil {
		t.Fatal(err)
	}
	if v := owner.BotAccess(guildID); v.On || v.Version != 2 {
		t.Fatalf("turned off: %+v", v)
	}
}
