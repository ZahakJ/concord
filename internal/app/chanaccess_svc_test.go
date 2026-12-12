package app

import (
	"context"
	"fmt"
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
