package app

import (
	"context"
	"fmt"
	"sort"
	"testing"
	"time"
)

// withChanAccess turns the issuing flag on for one test.
func withChanAccess(t *testing.T) {
	t.Helper()
	prev := chanAccessEnabled
	chanAccessEnabled = true
	t.Cleanup(func() { chanAccessEnabled = prev })
}

// Three members. The owner marks one as a bot and denies bots a channel; every
// node folds the same allowed set, the preview matches what saving does, and a
// member without the authority is refused locally and by replay.
func TestChannelAccessAcrossNodes(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, ch := guildOf(t, ctx, 3)
	owner, member, bot := svcs[0], svcs[1], svcs[2]
	botFpr := bot.id.Fingerprint()

	deny := ChanACL{View: AccessRule{Mode: accessDeny, Bots: true}, Send: AccessRule{Mode: accessOpen}}
	before := owner.ChannelAccess(guildID, ch, &deny)
	if len(before.Excluded) != 0 {
		t.Fatalf("nobody is marked yet, preview excluded %v", before.Excluded)
	}
	if err := owner.MarkBot(guildID, botFpr, true); err != nil {
		t.Fatal(err)
	}
	preview := owner.ChannelAccess(guildID, ch, &deny)
	if fmt.Sprint(preview.Excluded) != fmt.Sprint([]string{botFpr}) {
		t.Fatalf("preview excluded %v, want the bot", preview.Excluded)
	}
	if err := owner.SetChannelAccess(guildID, ch, deny); err != nil {
		t.Fatal(err)
	}
	saved := owner.ChannelAccess(guildID, ch, nil)
	if fmt.Sprint(saved.Allowed) != fmt.Sprint(preview.Allowed) || !saved.Restricted {
		t.Fatalf("saved %v differs from preview %v", saved.Allowed, preview.Allowed)
	}
	waitUntil(t, 30*time.Second, func() bool {
		for _, s := range svcs {
			v := s.ChannelAccess(guildID, ch, nil)
			if fmt.Sprint(v.Allowed) != fmt.Sprint(saved.Allowed) {
				return false
			}
		}
		return true
	}, "nodes never agreed on the allowed set")
	if bot.ChannelAccess(guildID, ch, nil).CanView {
		t.Fatal("the bot's own node says it may view")
	}
	if !member.ChannelAccess(guildID, ch, nil).CanView {
		t.Fatal("the member's node says it may not view")
	}

	// A member without manage-guild: refused before signing.
	if err := member.SetChannelAccess(guildID, ch, ChanACL{View: AccessRule{Mode: accessOpen}, Send: AccessRule{Mode: accessOpen}}); err == nil {
		t.Fatal("member without manage-guild set channel access")
	}
	// The same op signed anyway, the way a modified client would: replay
	// refuses it on every node.
	forged := govOp{Type: "channel_access", ChannelID: ch, Name: ChanACL{View: AccessRule{Mode: accessOpen}, Send: AccessRule{Mode: accessOpen}}.encode(),
		Color: guildBinding(guildID), Seq: member.nextGovSeq(guildID) + 100}
	forged.Signer, forged.Time = member.id.PublicKey(), time.Now().UnixNano()
	forged.Sig = member.id.Sign(forged.signingBytes())
	for _, s := range svcs {
		s.ingestGovOp(guildID, forged, false)
		if !s.channelRestricted(guildID, ch) {
			t.Fatal("a forged access op opened the channel")
		}
	}
	// The flag gates issuing.
	chanAccessEnabled = false
	if err := owner.SetChannelAccess(guildID, ch, deny); err == nil {
		t.Fatal("issued with the flag off")
	}
}

// A channel's members are who may read it. A member list drawn from the guild
// roster showed a bot as a member of #general after the owner kept bots out;
// ChannelMembers is the same set the channel's key is wrapped to, and the
// header's summary says it in words.
func TestChannelMembersFollowAccess(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, ch := guildOf(t, ctx, 3)
	owner, member, bot := svcs[0], svcs[1], svcs[2]
	botFpr := bot.id.Fingerprint()

	if got := owner.ChannelMembers(guildID, ch); len(got) != 3 {
		t.Fatalf("an open channel has %d members, want the guild's 3", len(got))
	}
	if s := owner.ChannelAccessSummary(guildID, ch); s != "" {
		t.Fatalf("an open channel is summarised as %q", s)
	}
	if err := owner.MarkBot(guildID, botFpr, true); err != nil {
		t.Fatal(err)
	}
	if err := owner.SetChannelAccess(guildID, ch, ChanACL{View: AccessRule{Mode: accessDeny, Bots: true}, Send: AccessRule{Mode: accessOpen}}); err != nil {
		t.Fatal(err)
	}
	want := []string{owner.id.Fingerprint(), member.id.Fingerprint()}
	sort.Strings(want)
	waitUntil(t, 30*time.Second, func() bool {
		for _, s := range []*Service{owner, member} {
			if fmt.Sprint(s.ChannelMembers(guildID, ch)) != fmt.Sprint(want) {
				return false
			}
		}
		return true
	}, "the channel's members never left the bot out")
	for _, s := range []*Service{owner, member} {
		if got, keyed := s.ChannelMembers(guildID, ch), s.ChannelAccess(guildID, ch, nil).Allowed; fmt.Sprint(got) != fmt.Sprint(keyed) {
			t.Fatalf("members %v differ from the key's holders %v", got, keyed)
		}
		if got := s.ChannelAccessSummary(guildID, ch); got != "everyone except bots" {
			t.Fatalf("summary %q, want \"everyone except bots\"", got)
		}
	}
	if !containsStr(owner.guildMemberFingerprints(guildID), botFpr) {
		t.Fatal("the bot left the guild; it should only have left the channel")
	}
}
