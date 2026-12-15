package app

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Slice 3 of BOT-ACCESS.md (§10): mark before admit for committers that are
// not the owner, the pending request, the bot invite.

// With the rule on, a moderator's client holds a declared bot until the
// owner's mark arrives; the owner sees it waiting; once marked it is admitted
// and the first message a caught-up member sends after it arrives is sealed
// away from it.
func TestBotAdmissionMarkBeforeAdmit(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, general := guildOf(t, ctx, 3)
	owner, mod, member := svcs[0], svcs[1], svcs[2]
	roleID, err := owner.UpsertRole(guildID, "", "Mod", "", PermManageMembers, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.AssignRole(guildID, mod.id.Fingerprint(), roleID, true); err != nil {
		t.Fatal(err)
	}
	setBotAccessRaw(t, owner, guildID, denyBots())
	waitUntil(t, 15*time.Second, func() bool {
		return mod.canManageMembers(guildID) && mod.botRuleOn(guildID) && member.botRuleOn(guildID)
	}, "the moderator never folded its role or the rule")
	code, err := mod.InviteCode(guildID)
	if err != nil {
		t.Fatal(err)
	}
	bot := startService(t, ctx)
	bot.declaredBot = true
	bF := bot.id.Fingerprint()
	if _, err := bot.JoinViaInvite(code); err == nil || !strings.Contains(err.Error(), "approve") {
		t.Fatalf("the moderator admitted a declared bot the owner had not decided on (%v)", err)
	}
	if mod.guildHasMember(guildID, bF) {
		t.Fatal("the bot is in the group")
	}
	waitUntil(t, 10*time.Second, func() bool {
		for _, p := range owner.PendingBots(guildID) {
			if p.Fingerprint == bF {
				return true
			}
		}
		return false
	}, "the owner was never told a bot is asking to join")
	// The owner approves it by marking it, before it is a member.
	if err := owner.MarkBot(guildID, bF, true); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, func() bool { return mod.IsMarkedBot(guildID, bF) && member.IsMarkedBot(guildID, bF) }, "the mark never reached the members")
	if len(owner.PendingBots(guildID)) != 0 {
		t.Fatal("the decided bot is still listed as waiting")
	}
	if _, err := bot.JoinViaInvite(code); err != nil {
		t.Fatalf("the marked bot was not admitted: %v", err)
	}
	waitUntil(t, 20*time.Second, func() bool { return member.guildHasMember(guildID, bF) }, "the member never saw the bot join")
	if _, err := member.SendMessage(general, "first words after the bot", "", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return holds(t, owner, general, "first words after the bot") }, "the owner missed it")
	time.Sleep(time.Second)
	if holds(t, bot, general, "first words after the bot") {
		t.Fatal("the first bot received a message from an updated device")
	}
}

// A bot invite marks whoever redeems it, declared or not, before it is in the
// group; it is spent on use; an unknown token is refused, not served as an
// ordinary invite.
func TestBotInviteMarksRedeemer(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, _ := guildOf(t, ctx, 2)
	owner, member := svcs[0], svcs[1]
	if _, err := member.BotInviteCode(guildID); err == nil {
		t.Fatal("a member who is not the owner made a bot invite")
	}
	code, err := owner.BotInviteCode(guildID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(code, botInvitePrefix) {
		t.Fatalf("bot invite %q", code)
	}
	quiet := startService(t, ctx) // declares nothing
	qF := quiet.id.Fingerprint()
	if _, err := quiet.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	// Marked before the commit that admitted it: the owner's fold has the mark
	// the moment the join returns.
	if !owner.IsMarkedBot(guildID, qF) {
		t.Fatal("the redeemer of a bot invite was admitted unmarked")
	}
	waitUntil(t, 10*time.Second, func() bool { return member.IsMarkedBot(guildID, qF) }, "the member never folded the mark")
	// Spent.
	again := startService(t, ctx)
	if _, err := again.JoinViaInvite(code); err == nil {
		t.Fatal("a bot invite was redeemed twice")
	}
	// A token the owner never issued: refused, not an ordinary join.
	ic, _ := decodeInviteCode(code)
	forged := encodeBotInvite(ic, strings.Repeat("ab", 16))
	if _, err := again.JoinViaInvite(forged); err == nil || owner.guildHasMember(guildID, again.id.Fingerprint()) {
		t.Fatal("an unknown bot token was served as an ordinary invite")
	}
}

func TestBotInviteCodeRoundTrip(t *testing.T) {
	ic := inviteCode{GuildID: "0123456789abcdef0123456789abcdef", GuildName: "g", OwnerID: "12D3KooWEyoppNCUx8Yx66oV9fJnriXwCcXwDDUA2kj6vnc6iDEp"}
	code := encodeBotInvite(ic, strings.Repeat("cd", 16))
	got, err := decodeInviteCode(code)
	if err != nil || got.BotToken != strings.Repeat("cd", 16) || got.GuildID != ic.GuildID {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	if _, err := decodeInviteCode(code + "AA"); err == nil {
		t.Fatal("trailing bytes accepted")
	}
	// An ordinary code carries no token.
	if got, _ := decodeInviteCode(encodeInviteCode(ic)); got.BotToken != "" {
		t.Fatal("an ordinary code read as a bot invite")
	}
}
