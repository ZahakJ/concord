package app

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/chanseal"
)

// mintFor mints a grant to the channel's allowed set as minter, with the
// account key of `blind` swapped for an unrelated one (so its wrap cannot be
// opened), a creation time, and a governance head.
func mintFor(t *testing.T, minter *Service, guildID, ch string, blind string, created int64, head string) (chanseal.Key, []byte) {
	t.Helper()
	allowed, keys, err := minter.allowedNow(guildID, ch)
	if err != nil {
		t.Fatal(err)
	}
	var rs []chanseal.Recipient
	for _, f := range allowed {
		pk := keys[f]
		if f == blind {
			pk, _, _ = ed25519.GenerateKey(nil)
		}
		rs = append(rs, chanseal.Recipient{Fingerprint: f, AccountKey: pk})
	}
	k, _ := chanseal.NewKey()
	g, err := chanseal.MintAt(k, guildID, ch, rs, minter.id.PrivateKey(), created, head)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(g)
	return k, raw
}

// C5: a minter wraps garbage for one allowed member. That member complains,
// and every honest node, the member included, stops sending under the key.
func TestReviewBlindedMemberComplains(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, _, guildID, ch := restrictedTrio(t, ctx)
	ownerF := owner.id.Fingerprint()
	k, raw := mintFor(t, member, guildID, ch, ownerF, time.Now().Unix(), "")
	id := chanseal.IDOf(k)
	// The minter holds the grant and its key, as it would after minting.
	if _, ok := member.acceptGrant(guildID, raw, member.id.Fingerprint()); !ok {
		t.Fatal("setup: the minter should hold its own key")
	}
	if _, ok := owner.acceptGrant(guildID, raw, member.id.Fingerprint()); ok {
		t.Fatal("the owner opened a wrap made for another key")
	}
	waitUntil(t, 20*time.Second, func() bool {
		member.chanKeys.mu.Lock()
		defer member.chanKeys.mu.Unlock()
		return member.chanKeysLocked().tainted[ch][id]
	}, "the member never heard the owner's complaint")
	allowed, _, _ := member.allowedNow(guildID, ch)
	if got, ok := member.pickChannelKey(guildID, ch, allowed, false); ok && chanseal.IDOf(got) == id {
		t.Fatal("the member still sends under the key the owner cannot open")
	}
}

// C6 and P3: grants for a channel that is unknown or open are refused, and so
// are grants from the future or from before the keep window.
func TestReviewGrantScope(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, _, guildID, ch := restrictedTrio(t, ctx)
	mf := member.id.Fingerprint()
	now := time.Now()
	for name, created := range map[string]int64{
		"from the future":        now.Add(2 * time.Hour).Unix(),
		"from before the window": now.Add(-chanKeyKeep - time.Hour).Unix(),
	} {
		_, raw := mintFor(t, member, guildID, ch, "", created, "")
		if id, _ := owner.acceptGrant(guildID, raw, mf); id != (chanseal.ID{}) {
			t.Errorf("a grant %s was stored", name)
		}
	}
	// An unknown channel id: rewrite the channel and re-mint.
	allowed, keys, _ := member.allowedNow(guildID, ch)
	var rs []chanseal.Recipient
	for _, f := range allowed {
		rs = append(rs, chanseal.Recipient{Fingerprint: f, AccountKey: keys[f]})
	}
	k, _ := chanseal.NewKey()
	g, _ := chanseal.Mint(k, guildID, "no-such-channel", rs, member.id.PrivateKey(), now.Unix())
	raw, _ := json.Marshal(g)
	if id, _ := owner.acceptGrant(guildID, raw, mf); id != (chanseal.ID{}) {
		t.Error("a grant for an unknown channel was stored")
	}
	// An open channel of the guild.
	open, err := owner.CreateChannel(guildID, "open", "text", "")
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, func() bool { _, ok := member.channelGuild(open.ID); return ok }, "member never saw the channel")
	g, _ = chanseal.Mint(k, guildID, open.ID, rs, member.id.PrivateKey(), now.Unix())
	raw, _ = json.Marshal(g)
	if id, _ := owner.acceptGrant(guildID, raw, mf); id != (chanseal.ID{}) {
		t.Error("a grant for an open channel was stored")
	}
}

// P1: a grant whose minter had folded governance this node has not holds
// back sealing (and serving) until the op arrives or the wait expires.
func TestReviewUnknownHeadHoldsBack(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, _, guildID, ch := restrictedTrio(t, ctx)
	prevWait, prevSend := headWait, headWaitSend
	headWait, headWaitSend = 2*time.Second, 200*time.Millisecond
	t.Cleanup(func() { headWait, headWaitSend = prevWait, prevSend })
	_, raw := mintFor(t, member, guildID, ch, "", time.Now().Unix(), "ff00ff00ff00ff00ff00ff00ff00ff00ff00ff00ff00ff00ff00ff00ff00ff00")
	if id, _ := owner.acceptGrant(guildID, raw, member.id.Fingerprint()); id == (chanseal.ID{}) {
		t.Fatal("setup: grant refused")
	}
	if _, _, err := owner.channelSeal(guildID, ch); err != errCatchingUp {
		t.Fatalf("sealed with an unfolded head pending: %v", err)
	}
	if owner.headsClear(guildID) {
		t.Fatal("heads reported clear")
	}
	time.Sleep(2200 * time.Millisecond)
	if mode, _, err := owner.channelSeal(guildID, ch); err != nil || mode != sealWith {
		t.Fatalf("a forged head blocked the channel past the wait: %v", err)
	}
}

// C7: a member removed from the guild keeps no channel key or grant of it.
func TestReviewEvictionForgetsChannelSecrets(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, _, guildID, ch := restrictedTrio(t, ctx)
	if _, err := owner.SendMessage(ch, "keyed", "", ""); err != nil {
		t.Fatal(err)
	}
	held := func() int {
		member.chanKeys.mu.Lock()
		defer member.chanKeys.mu.Unlock()
		c := member.chanKeysLocked()
		return len(c.keys[ch]) + len(c.grants[ch])
	}
	waitUntil(t, 20*time.Second, func() bool { return held() > 0 && holds(t, member, ch, "keyed") }, "member never got the key")
	time.Sleep(500 * time.Millisecond) // let any second grant land first
	member.noteEvicted(guildID, evictedKicked)
	if n := held(); n != 0 {
		t.Fatalf("an evicted member kept %d keys and grants", n)
	}
	if rows, _ := member.store.ChannelKeys(); len(rows) != 0 {
		t.Fatalf("an evicted member kept %d stored keys", len(rows))
	}
}
