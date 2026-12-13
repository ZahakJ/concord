package app

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// A bot administers channels by exactly the rules a person does: the guild's
// Manage Channels for channels and categories, the owner alone for channel
// access. Refused on its own device without them, and, when a modified
// client sends the frame or op anyway, refused by every other member at
// ingest. Taking the role away or handing ownership back closes it at once.
func TestBotChannelAdminFollowsGuildRules(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner := startService(t, ctx)
	member := startService(t, ctx)
	bot, err := Start(ctx, Config{DataDir: t.TempDir(), Passphrase: "test-pass", DisableMDNS: true, Bot: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bot.Close() })

	g, err := owner.CreateGuild("Workshop")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := owner.InviteCode(g.ID)
	for _, s := range []*Service{member, bot} {
		if _, err := s.JoinViaInvite(code); err != nil {
			t.Fatalf("JoinViaInvite: %v", err)
		}
	}
	waitMembers(t, 60*time.Second, 3, owner, member, bot)
	botFpr := bot.id.Fingerprint()
	general := g.Channels[0].ID
	cat, err := owner.CreateCategory(g.ID, "Rooms")
	if err != nil {
		t.Fatal(err)
	}
	hasCat := func(s *Service, id, name string) bool {
		cs, _ := s.Categories(g.ID)
		for _, c := range cs {
			if c.ID == id && (name == "" || c.Name == name) {
				return true
			}
		}
		return false
	}
	waitUntil(t, 30*time.Second, func() bool { return hasCat(member, cat.ID, "") && hasCat(bot, cat.ID, "") }, "the owner's category never arrived")
	hasChan := func(s *Service, id string) bool { return s.channelByID(g.ID, id).ID == id }
	groupID := func() []byte {
		bot.mu.RLock()
		defer bot.mu.RUnlock()
		return bot.guilds[g.ID].GroupID
	}()

	// settle waits until the member has a nickname the bot sent after its
	// forged frames on the same lane, then a moment more.
	probe := 0
	settle := func() {
		t.Helper()
		probe++
		nick := "probe-" + string(rune('a'+probe))
		if err := bot.SetNickname(g.ID, nick); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, 30*time.Second, func() bool { return member.NickOf(g.ID, botFpr) == nick }, "the bot's frames never reached the member")
		time.Sleep(2 * time.Second)
	}
	// forgeMeta is what a modified client does: publish the frame without
	// asking its own device.
	forgeMeta := func(m guildMeta) { bot.publishMeta(groupID, m) }
	// forgeOp signs and publishes a governance op without the local check.
	forgeOp := func(o govOp) []byte {
		o.Seq = bot.nextGovSeq(g.ID)
		o.Signer = bot.id.PublicKey()
		o.Time = time.Now().UnixNano()
		o.Sig = bot.id.Sign(o.signingBytes())
		raw, _ := json.Marshal(o)
		bot.publishMeta(groupID, guildMeta{Type: "gov_op", GovOp: raw})
		return o.Sig
	}
	holdsOp := func(s *Service, sig []byte) bool {
		s.mu.RLock()
		defer s.mu.RUnlock()
		for _, o := range s.govOps[g.ID] {
			if bytes.Equal(o.Sig, sig) {
				return true
			}
		}
		return false
	}
	restricted := func(s *Service, ch string) bool { return s.ChannelAccess(g.ID, ch, nil).Restricted }
	closed := ChanACL{View: AccessRule{Mode: accessDeny, DenyPeople: []string{member.id.Fingerprint()}}, Send: AccessRule{Mode: accessOpen}}

	refusedLocally := func(when string) {
		t.Helper()
		if _, err := bot.CreateChannel(g.ID, "bot-room", "", ""); err == nil {
			t.Fatalf("%s: the bot created a channel", when)
		}
		if _, err := bot.CreateCategory(g.ID, "Bot rooms"); err == nil {
			t.Fatalf("%s: the bot created a category", when)
		}
		if err := bot.RenameChannel(g.ID, general, "renamed"); err == nil {
			t.Fatalf("%s: the bot renamed a channel", when)
		}
		if err := bot.RenameCategory(g.ID, cat.ID, "Renamed"); err == nil {
			t.Fatalf("%s: the bot renamed a category", when)
		}
		if err := bot.DeleteChannel(g.ID, general); err == nil {
			t.Fatalf("%s: the bot deleted a channel", when)
		}
		if err := bot.DeleteCategory(g.ID, cat.ID); err == nil {
			t.Fatalf("%s: the bot deleted a category", when)
		}
		if err := bot.SetChannelAccess(g.ID, general, closed); err == nil {
			t.Fatalf("%s: the bot set a channel's access", when)
		}
	}
	refusedAtIngest := func(when string) {
		t.Helper()
		forged := domain.Channel{ID: domain.NewID(), GuildID: g.ID, Name: "forged"}
		forgedCat := domain.Category{ID: domain.NewID(), GuildID: g.ID, Name: "Forged"}
		forgeMeta(guildMeta{Type: "channel_added", Channel: forged})
		forgeMeta(guildMeta{Type: "category_added", Category: forgedCat})
		forgeMeta(guildMeta{Type: "channel_renamed", ChannelID: general, Name: "pwned"})
		forgeMeta(guildMeta{Type: "category_renamed", Category: domain.Category{ID: cat.ID, GuildID: g.ID, Name: "Pwned"}})
		forgeMeta(guildMeta{Type: "channel_removed", Channel: domain.Channel{ID: general}})
		forgeMeta(guildMeta{Type: "category_removed", Category: domain.Category{ID: cat.ID}})
		sig := forgeOp(govOp{Type: "channel_access", ChannelID: general, Name: closed.normalize().encode(),
			Color: guildBinding(g.ID), Seconds: 1 << 20})
		settle()
		waitUntil(t, 30*time.Second, func() bool { return holdsOp(member, sig) }, "the forged access op never reached the member")
		switch {
		case hasChan(member, forged.ID):
			t.Fatalf("%s: the member took a forged channel", when)
		case hasCat(member, forgedCat.ID, ""):
			t.Fatalf("%s: the member took a forged category", when)
		case !hasChan(member, general):
			t.Fatalf("%s: the member removed general on a forged frame", when)
		case member.channelByID(g.ID, general).Name == "pwned":
			t.Fatalf("%s: the member renamed general on a forged frame", when)
		case !hasCat(member, cat.ID, "Rooms"):
			t.Fatalf("%s: the member changed or removed the category on a forged frame", when)
		case restricted(member, general):
			t.Fatalf("%s: the member took a forged access record", when)
		}
	}

	// 1. No role: refused here and at the member.
	refusedLocally("without the role")
	refusedAtIngest("without the role")

	// 2. With Manage Channels: everything but access, which is the owner's.
	role, err := owner.UpsertRole(g.ID, "", "Channel keeper", "#3366cc", PermManageChannels, 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.AssignRole(g.ID, botFpr, role, true); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool {
		return bot.HasPermission(g.ID, PermManageChannels) && member.memberHasPerm(g.ID, botFpr, PermManageChannels)
	}, "the role never reached the bot and the member")
	ch, err := bot.CreateChannel(g.ID, "bot-room", "", cat.ID)
	if err != nil {
		t.Fatalf("with the role, CreateChannel: %v", err)
	}
	waitUntil(t, 30*time.Second, func() bool { return hasChan(member, ch.ID) }, "the bot's channel never reached the member")
	if err := bot.RenameChannel(g.ID, ch.ID, "bot-den"); err != nil {
		t.Fatalf("RenameChannel: %v", err)
	}
	waitUntil(t, 30*time.Second, func() bool { return member.channelByID(g.ID, ch.ID).Name == "bot-den" }, "the rename never reached the member")
	bc, err := bot.CreateCategory(g.ID, "Bot rooms")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	if err := bot.RenameCategory(g.ID, bc.ID, "Bot den"); err != nil {
		t.Fatalf("RenameCategory: %v", err)
	}
	waitUntil(t, 30*time.Second, func() bool { return hasCat(member, bc.ID, "Bot den") }, "the bot's category never reached the member")
	if err := bot.SetChannelAccess(g.ID, ch.ID, closed); err == nil {
		t.Fatal("Manage Channels let the bot set a channel's access, which is the owner's alone")
	}
	if err := bot.DeleteChannel(g.ID, ch.ID); err != nil {
		t.Fatalf("DeleteChannel: %v", err)
	}
	if err := bot.DeleteCategory(g.ID, bc.ID); err != nil {
		t.Fatalf("DeleteCategory: %v", err)
	}
	waitUntil(t, 30*time.Second, func() bool { return !hasChan(member, ch.ID) && !hasCat(member, bc.ID, "") }, "the deletions never reached the member")

	// 3. The role taken away: refused at once, here and at the member.
	if err := owner.AssignRole(g.ID, botFpr, role, false); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool {
		return !bot.HasPermission(g.ID, PermManageChannels) && !member.memberHasPerm(g.ID, botFpr, PermManageChannels)
	}, "the removal never reached the bot and the member")
	refusedLocally("after the role was removed")
	refusedAtIngest("after the role was removed")

	// 4. Ownership: the owner may set access, and loses it with the guild.
	if err := owner.TransferOwnership(g.ID, botFpr); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool {
		return bot.effectiveOwner(g.ID) == botFpr && member.effectiveOwner(g.ID) == botFpr
	}, "the transfer never reached the bot and the member")
	if err := bot.SetChannelAccess(g.ID, general, closed); err != nil {
		t.Fatalf("as owner, SetChannelAccess: %v", err)
	}
	waitUntil(t, 30*time.Second, func() bool { return restricted(member, general) }, "the owner bot's access record never reached the member")
	if err := bot.SetChannelAccess(g.ID, general, ChanACL{View: AccessRule{Mode: accessOpen}, Send: AccessRule{Mode: accessOpen}}); err != nil {
		t.Fatalf("reopening: %v", err)
	}
	waitUntil(t, 30*time.Second, func() bool { return !restricted(member, general) }, "reopening never reached the member")
	if err := bot.TransferOwnership(g.ID, owner.id.Fingerprint()); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool {
		return bot.effectiveOwner(g.ID) == owner.id.Fingerprint() && member.effectiveOwner(g.ID) == owner.id.Fingerprint()
	}, "the transfer back never reached the bot and the member")
	refusedLocally("after handing ownership back")
	refusedAtIngest("after handing ownership back")
}
