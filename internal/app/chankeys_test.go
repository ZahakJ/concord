package app

import (
	"context"
	"encoding/json"
	"math/rand"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/chanseal"
)

// grantFor finds the grant a node holds for a key id.
func grantFor(s *Service, channelID string, id chanseal.ID) *chanseal.Grant {
	s.chanKeys.mu.Lock()
	defer s.chanKeys.mu.Unlock()
	if gr := s.chanKeysLocked().grants[channelID][id]; gr != nil {
		return gr.g
	}
	return nil
}

func waitAllowedAgree(t *testing.T, svcs []*Service, guildID, ch string) {
	t.Helper()
	waitUntil(t, 20*time.Second, func() bool {
		var first []string
		for i, s := range svcs {
			a, _, err := s.allowedNow(guildID, ch)
			if err != nil {
				return false
			}
			if i == 0 {
				first = a
			} else if !equalSorted(a, first) {
				return false
			}
		}
		return true
	}, "nodes never agreed on the allowed set")
}

// The sender rule, as a property: through random ACL, bot-mark and role
// changes, every key any node seals with has recipients equal to that node's
// allowed set at that moment, and a minter inside it. An excluded node's
// channelSeal says it may not post.
func TestSenderRuleProperty(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, ch := guildOf(t, ctx, 4)
	owner := svcs[0]
	staff, _ := owner.UpsertRole(guildID, "", "Staff", "#0f0", 0, 5)
	rng := rand.New(rand.NewSource(4))
	fps := make([]string, len(svcs))
	for i, s := range svcs {
		fps[i] = s.id.Fingerprint()
	}
	mints := 0
	for step := 0; step < 14; step++ {
		target := fps[1+rng.Intn(len(fps)-1)]
		switch rng.Intn(4) {
		case 0:
			_ = owner.MarkBot(guildID, target, rng.Intn(2) == 0)
		case 1:
			_ = owner.AssignRole(guildID, target, staff, rng.Intn(2) == 0)
		case 2:
			_ = owner.SetChannelAccess(guildID, ch, ChanACL{View: AccessRule{Mode: accessDeny, Bots: true}, Send: AccessRule{Mode: accessOpen}})
		case 3:
			_ = owner.SetChannelAccess(guildID, ch, ChanACL{View: AccessRule{Mode: accessOnly, AllowRoles: []string{staff}}, Send: AccessRule{Mode: accessOpen}})
		}
		waitAllowedAgree(t, svcs, guildID, ch)
		for i, s := range svcs {
			mode, k, err := s.channelSeal(guildID, ch)
			if err != nil {
				t.Fatalf("step %d node %d: %v", step, i, err)
			}
			allowed, _, _ := s.allowedNow(guildID, ch)
			self := fps[i]
			switch mode {
			case sealOpen:
				if s.channelRestricted(guildID, ch) {
					t.Fatalf("step %d node %d: open on a restricted channel", step, i)
				}
			case sealDenied:
				if containsSorted(allowed, self) {
					t.Fatalf("step %d node %d: denied though allowed", step, i)
				}
			case sealWith:
				g := grantFor(s, ch, chanseal.IDOf(k))
				if g == nil {
					t.Fatalf("step %d node %d: sealed with a key it holds no grant for", step, i)
				}
				if !equalSorted(g.Recipients, allowed) {
					t.Fatalf("step %d node %d: recipients %v, allowed %v", step, i, g.Recipients, allowed)
				}
				if !containsSorted(allowed, fingerprintOfKey(g.Minter)) {
					t.Fatalf("step %d node %d: minter outside the allowed set", step, i)
				}
				if fingerprintOfKey(g.Minter) == self {
					mints++
				}
				// Excluded nodes cannot unwrap it.
				for j, o := range svcs {
					if !containsSorted(allowed, fps[j]) {
						if _, err := g.Unwrap(fps[j], o.id.PrivateKey()); err == nil {
							t.Fatalf("step %d: excluded node %d unwrapped the key", step, j)
						}
					}
				}
			}
		}
	}
	if mints == 0 {
		t.Fatal("no node ever minted; the property ran on open channels only")
	}
	t.Logf("%d mints over 14 steps", mints)
}

// Adversarial 9. Two allowed nodes mint for the same set at once. Both grants
// are valid, every allowed node ends up holding both keys, and all of them
// choose the same one (the lowest id) to send with.
func TestConcurrentMintsConverge(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, ch := guildOf(t, ctx, 3)
	owner, a, bot := svcs[0], svcs[1], svcs[2]
	_ = owner.MarkBot(guildID, bot.id.Fingerprint(), true)
	_ = owner.SetChannelAccess(guildID, ch, ChanACL{View: AccessRule{Mode: accessDeny, Bots: true}, Send: AccessRule{Mode: accessOpen}})
	waitAllowedAgree(t, svcs, guildID, ch)
	allowed, keysO, _ := owner.allowedNow(guildID, ch)
	_, keysA, _ := a.allowedNow(guildID, ch)
	k1, err1 := owner.mintChannelKey(guildID, ch, allowed, keysO)
	k2, err2 := a.mintChannelKey(guildID, ch, allowed, keysA)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	for _, s := range []*Service{owner, a} {
		waitUntil(t, 20*time.Second, func() bool {
			_, ok1 := s.channelKeyByID(guildID, ch, chanseal.IDOf(k1))
			_, ok2 := s.channelKeyByID(guildID, ch, chanseal.IDOf(k2))
			return ok1 && ok2
		}, "an allowed node never learned both keys")
	}
	_, c1, _ := owner.channelSeal(guildID, ch)
	_, c2, _ := a.channelSeal(guildID, ch)
	if c1 != c2 {
		t.Fatal("the two nodes chose different keys to send with")
	}
	lo := chanseal.IDOf(k1)
	if id2 := chanseal.IDOf(k2); string(id2[:]) < string(lo[:]) {
		lo = id2
	}
	if chanseal.IDOf(c1) != lo {
		t.Fatal("the chosen key is not the lowest id")
	}
	// The bot holds neither.
	for _, k := range []chanseal.Key{k1, k2} {
		if _, ok := bot.channelKeyByID(guildID, ch, chanseal.IDOf(k)); ok {
			t.Fatal("the denied bot holds a channel key")
		}
	}
}

// Adversarial 3 (the grant half). The excluded bot publishes a grant for a key
// it knows, wrapped to the right set and to itself; an allowed member
// publishes one whose recipients include the bot. Honest nodes refuse the
// first outright and never send under either.
func TestForgedGrantsNeverUsed(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	withChanAccess(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, guildID, ch := guildOf(t, ctx, 3)
	owner, member, bot := svcs[0], svcs[1], svcs[2]
	botFpr := bot.id.Fingerprint()
	_ = owner.MarkBot(guildID, botFpr, true)
	_ = owner.SetChannelAccess(guildID, ch, ChanACL{View: AccessRule{Mode: accessDeny, Bots: true}, Send: AccessRule{Mode: accessOpen}})
	waitAllowedAgree(t, svcs, guildID, ch)
	allowed, keys, _ := owner.allowedNow(guildID, ch)

	withBot := func(minter *Service) (chanseal.Key, []byte) {
		set := append([]string{botFpr}, allowed...)
		var rs []chanseal.Recipient
		for _, f := range set {
			pk := keys[f]
			if f == botFpr {
				pk = bot.id.PublicKey()
			}
			rs = append(rs, chanseal.Recipient{Fingerprint: f, AccountKey: pk})
		}
		k, _ := chanseal.NewKey()
		g, err := chanseal.Mint(k, guildID, ch, rs, minter.id.PrivateKey(), time.Now().Unix())
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(g)
		return k, raw
	}
	kBot, rawBot := withBot(bot)
	kMem, rawMem := withBot(member)
	if _, ok := owner.acceptGrant(guildID, rawBot, botFpr); ok {
		t.Fatal("owner learned a key from the excluded bot's grant")
	}
	if owner.channelGrantsFor(ch) != nil && grantFor(owner, ch, chanseal.IDOf(kBot)) != nil {
		t.Fatal("owner stored the excluded bot's grant")
	}
	// The member's grant is from an allowed minter: stored, its key learned,
	// and still never chosen, because its recipients are not the allowed set.
	owner.acceptGrant(guildID, rawMem, member.id.Fingerprint())
	mode, k, err := owner.channelSeal(guildID, ch)
	if err != nil || mode != sealWith {
		t.Fatalf("channelSeal: %v %v", mode, err)
	}
	if k == kBot || k == kMem {
		t.Fatal("owner sends under a key the bot holds")
	}
}
