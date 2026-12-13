package app

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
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

// P1, N4: a grant naming an access change this node has not folded holds
// back sealing its channel, but never under a key this node minted itself,
// only once per minter, and only until the wait runs out: after that the
// same minter's fresh fake heads block nothing.
func TestReviewUnknownHeadHoldsBack(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Turned down before the nodes start, so the setup runs under it too.
	prevWait := headWait.set(int64(2 * time.Second))
	prevSend := headWaitSend.set(int64(200 * time.Millisecond))
	t.Cleanup(func() { headWait.set(prevWait); headWaitSend.set(prevSend) })
	owner, member, _, guildID, ch := restrictedTrio(t, ctx)
	fake := func(i int) []byte {
		_, raw := mintFor(t, member, guildID, ch, "", time.Now().Unix(), fmt.Sprintf("%064x", i))
		return raw
	}
	// The owner's own key: sending is never held back. The owner must hold
	// one, and a plain channelSeal does not promise that: it takes the
	// member's key when one is already there (the member seals for the
	// channel too, a delivery receipt for instance, and when the setup is
	// slow its grant reaches the owner first). The fake grant's id then
	// sorts below it half the time, and the owner rightly waits on a key
	// that is not its own.
	if mode, _, err := owner.channelSealAs(guildID, ch, true); err != nil || mode != sealWith {
		t.Fatalf("setup: %v", err)
	}
	if id, _ := owner.acceptGrant(guildID, fake(1), member.id.Fingerprint()); id == (chanseal.ID{}) {
		t.Fatal("setup: grant refused")
	}
	if mode, _, err := owner.channelSeal(guildID, ch); err != nil || mode != sealWith {
		t.Fatalf("a head held back sending under the node's own key: %v\n%s", err, sealState(owner, guildID, ch))
	}
	// Without a key of its own, the node waits for the op, then refuses.
	owner.forgetChannelSecrets(ch)
	if _, _, err := owner.channelSeal(guildID, ch); err != errCatchingUp {
		t.Fatalf("sealed with an unfolded head pending: %v", err)
	}
	if owner.headsClear(guildID, ch) {
		t.Fatal("heads reported clear")
	}
	if !owner.headsClear(guildID, "some-other-channel") {
		t.Fatal("a head for one channel held back another")
	}
	time.Sleep(2200 * time.Millisecond)
	if mode, _, err := owner.channelSeal(guildID, ch); err != nil || mode != sealWith {
		t.Fatalf("a forged head blocked the channel past the wait: %v", err)
	}
	// The same minter's new fake heads are not waited for again.
	for i := 2; i < 5; i++ {
		owner.forgetChannelSecrets(ch)
		owner.acceptGrant(guildID, fake(i), member.id.Fingerprint())
		if _, _, err := owner.channelSeal(guildID, ch); err != nil {
			t.Fatalf("round %d: a renewed fake head blocked sealing: %v", i, err)
		}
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

// Q1, N5: an exclusion the owner did not sign by name (here an "only…" rule
// that does not list the member) hides the channel and drops its keys, but
// deletes no history. Only a named, owner-signed exclusion deletes.
func TestExclusionByOmissionKeepsHistory(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, _, guildID, ch := restrictedTrio(t, ctx)
	if _, err := owner.SendMessage(ch, "said before", "", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return holds(t, member, ch, "said before") }, "member never got the message")
	mf := member.id.Fingerprint()
	only := ChanACL{View: AccessRule{Mode: accessOnly, AllowPeople: []string{owner.id.Fingerprint()}}, Send: AccessRule{Mode: accessOpen}}
	if err := owner.SetChannelAccess(guildID, ch, only); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, func() bool { return !member.canSeeChannel(guildID, ch, mf) }, "member never saw the change")
	waitUntil(t, 10*time.Second, func() bool {
		member.chanKeys.mu.Lock()
		defer member.chanKeys.mu.Unlock()
		return len(member.chanKeysLocked().keys[ch]) == 0
	}, "the excluded member kept the channel's keys")
	if !holds(t, member, ch, "said before") {
		t.Fatal("an exclusion by omission deleted history")
	}
	if member.explicitExclusion(guildID, ch, mf) {
		t.Fatal("an omission read as a named exclusion")
	}
}

// N3: a member minting in a loop evicts its own old grants and keys; it never
// locks out a fresh key, nor the key a node sends with. And one minter's new
// grants are rate-limited.
func TestReviewGrantFloodEvicts(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Turned up before the nodes start, so the setup runs under it too.
	prev := grantBurst.set(1 << 20)
	t.Cleanup(func() { grantBurst.set(prev) })
	owner, member, _, guildID, ch := restrictedTrio(t, ctx)
	mf := member.id.Fingerprint()
	_, ownKey, err := owner.channelSeal(guildID, ch)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxKeysPerGuild+8; i++ {
		_, raw := mintFor(t, member, guildID, ch, "", time.Now().Unix(), "")
		owner.acceptGrant(guildID, raw, mf)
	}
	key, raw := mintFor(t, member, guildID, ch, "", time.Now().Unix(), "")
	owner.acceptGrant(guildID, raw, mf)
	if _, has := owner.channelKeyByID(guildID, ch, chanseal.IDOf(key)); !has {
		t.Fatal("after a flood the owner could not take a fresh key")
	}
	if _, has := owner.channelKeyByID(guildID, ch, chanseal.IDOf(ownKey)); !has {
		t.Fatal("the flood evicted the key the owner sends with")
	}
	owner.chanKeys.mu.Lock()
	g, k := owner.chanKeysLocked().guildTotalsLocked(guildID)
	owner.chanKeys.mu.Unlock()
	if g > maxGrantsPerChannel || k > maxGrantsPerChannel+1 {
		t.Fatalf("the flood left %d grants and %d keys", g, k)
	}
	if rows, _ := owner.store.ChannelKeys(); len(rows) > maxGrantsPerChannel+1 {
		t.Fatalf("the store kept %d keys", len(rows))
	}
	// Default rate: a fresh flood from the same minter stops at the burst.
	grantBurst.set(prev)
	owner.chanKeys.mu.Lock()
	owner.chanKeysLocked().grantRate = map[string]*bucket{}
	owner.chanKeys.mu.Unlock()
	stored := 0
	for i := 0; i < int(grantBurst.get())*3; i++ {
		_, raw := mintFor(t, member, guildID, ch, "", time.Now().Unix(), "")
		if id, _ := owner.acceptGrant(guildID, raw, mf); id != (chanseal.ID{}) {
			stored++
		}
	}
	if stored > int(grantBurst.get())+2 {
		t.Fatalf("one minter stored %d grants in a burst of %d", stored, grantBurst.get())
	}
}

// N7: a taint survives a restart (it is stored), and one account's
// complaints are rate-limited.
func TestReviewComplaintsBoundedAndStored(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, member, _, guildID, ch := restrictedTrio(t, ctx)
	mf := member.id.Fingerprint()
	prev := grantBurst.set(1 << 20)
	t.Cleanup(func() { grantBurst.set(prev) })
	var ids []chanseal.ID
	for i := 0; i < complaintBurst*3; i++ {
		k, raw := mintFor(t, member, guildID, ch, "", time.Now().Unix(), "")
		owner.acceptGrant(guildID, raw, mf)
		ids = append(ids, chanseal.IDOf(k))
	}
	for _, id := range ids {
		owner.receiveKeyComplaint(guildID, mf, ch, id[:])
	}
	owner.chanKeys.mu.Lock()
	n := len(owner.chanKeysLocked().tainted[ch])
	owner.chanKeys.mu.Unlock()
	if n == 0 || n > complaintBurst+1 {
		t.Fatalf("%d complaints from one account tainted %d keys (burst %d)", len(ids), n, complaintBurst)
	}
	stored, err := owner.store.ChannelTaints()
	if err != nil || len(stored[ch]) != n {
		t.Fatalf("taints stored: %d of %d (%v)", len(stored[ch]), n, err)
	}
}

// sealState describes the grants a node holds for a channel against its
// allowed set, for a failure to say why a key was or was not chosen.
func sealState(s *Service, guildID, ch string) string {
	allowed, _, err := s.allowedNow(guildID, ch)
	out := fmt.Sprintf("allowed %v (err %v)", allowed, err)
	s.chanKeys.mu.Lock()
	defer s.chanKeys.mu.Unlock()
	c := s.chanKeysLocked()
	for id, gr := range c.grants[ch] {
		out += fmt.Sprintf("\n  grant %x own=%v recipients=%v key=%v tainted=%v", id[:4],
			fingerprintOfKey(gr.g.Minter) == s.id.Fingerprint(), gr.g.Recipients, c.keys[ch][id] != nil, c.tainted[ch][id])
	}
	return out
}
