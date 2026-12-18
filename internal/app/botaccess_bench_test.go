package app

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/chanseal"
)

// The benchmark of §10, slice 2: a guild of 2,000 members with the bot rule
// on, two bots, and two audiences in use (the people; the people and one
// bot). One leave, one join and one rotation each cost a fresh key per
// audience, wrapped to its members: A x N wraps. Run with
//
//	go test -run '^$' -bench 'Audience' ./internal/app

type benchGuild struct {
	st     GuildState
	roster []string
	keys   map[string]ed25519.PublicKey
	chans  []string
}

func newBenchGuild(b *testing.B, n, channels int) benchGuild {
	g := benchGuild{st: newGuildState(), keys: map[string]ed25519.PublicKey{}}
	g.st.owner = "owner"
	for i := 0; i < n; i++ {
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		f := fmt.Sprintf("FPR%05d", i)
		g.roster = append(g.roster, f)
		g.keys[f] = pub
	}
	for i := 0; i < channels; i++ {
		g.chans = append(g.chans, fmt.Sprintf("c%02d", i))
	}
	bot1, bot2 := g.roster[1], g.roster[2]
	g.st.Bots[bot1], g.st.Bots[bot2] = true, true
	g.st.BotAccess = &BotAccessRec{Deny: true, Bots: []BotGrant{grantChans(bot1, g.chans[0], g.chans[1])}}
	return g
}

// rekey is what one membership change costs this node: for every audience
// in use, its member set, and a key wrapped to it.
func (g benchGuild) rekey(b *testing.B, minter ed25519.PrivateKey) (audiences, wraps int) {
	seen := map[string]bool{}
	for _, ch := range g.chans {
		if !g.st.GatedIn(ch, "") {
			continue
		}
		aud := audienceID("g", g.st.audienceBots(ch, ""))
		if seen[aud] {
			continue
		}
		seen[aud] = true
		set := g.st.AllowedSetIn(ch, "", g.roster)
		rs := make([]chanseal.Recipient, len(set))
		for i, f := range set {
			rs[i] = chanseal.Recipient{Fingerprint: f, AccountKey: g.keys[f]}
		}
		k, _ := chanseal.NewKey()
		if _, err := chanseal.MintAudience(k, "g", aud, rs, minter, time.Now().Unix(), ""); err != nil {
			b.Fatal(err)
		}
		wraps += len(rs)
	}
	return len(seen), wraps
}

func BenchmarkAudienceRekey2000(b *testing.B) {
	g := newBenchGuild(b, 2000, 40)
	_, minter, _ := ed25519.GenerateKey(rand.Reader)
	var a, w int
	for b.Loop() {
		a, w = g.rekey(b, minter)
	}
	b.ReportMetric(float64(a), "audiences")
	b.ReportMetric(float64(w), "wraps")
	b.ReportMetric(float64(w*73)/1024, "grantKB")
}

// The same change under option A of §3.2 (a key per channel), for scale.
func BenchmarkPerChannelRekey2000(b *testing.B) {
	g := newBenchGuild(b, 2000, 40)
	_, minter, _ := ed25519.GenerateKey(rand.Reader)
	for b.Loop() {
		for _, ch := range g.chans {
			set := g.st.AllowedSetIn(ch, "", g.roster)
			rs := make([]chanseal.Recipient, len(set))
			for i, f := range set {
				rs[i] = chanseal.Recipient{Fingerprint: f, AccountKey: g.keys[f]}
			}
			k, _ := chanseal.NewKey()
			if _, err := chanseal.MintAt(k, "g", ch, rs, minter, time.Now().Unix(), ""); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// The per-send cost the scope decision adds: which audience a channel is in.
func BenchmarkAudienceScope(b *testing.B) {
	g := newBenchGuild(b, 2000, 40)
	for b.Loop() {
		if !g.st.GatedIn("c05", "") {
			b.Fatal("not gated")
		}
		_ = audienceID("g", g.st.audienceBots("c05", ""))
	}
}

// Opening one's own wrap in an audience grant of 2,000.
func BenchmarkAudienceUnwrap2000(b *testing.B) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	rs := []chanseal.Recipient{{Fingerprint: "FPR00000", AccountKey: pub}}
	for i := 1; i < 2000; i++ {
		p, _, _ := ed25519.GenerateKey(rand.Reader)
		rs = append(rs, chanseal.Recipient{Fingerprint: fmt.Sprintf("FPR%05d", i), AccountKey: p})
	}
	k, _ := chanseal.NewKey()
	_, minter, _ := ed25519.GenerateKey(rand.Reader)
	g, _ := chanseal.MintAudience(k, "g", "aud:x", rs, minter, time.Now().Unix(), "")
	for b.Loop() {
		if _, err := g.Unwrap("FPR00000", priv); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAudienceSeal1KB(b *testing.B) {
	k, _ := chanseal.NewKey()
	msg := make([]byte, 1024)
	for b.Loop() {
		f, _ := chanseal.SealAudience(k, "g", "aud:0123456789abcdef0123456789abcdef", "0123456789abcdef0123456789abcdef", msg)
		if _, _, _, err := chanseal.OpenAudience(k, "g", f); err != nil {
			b.Fatal(err)
		}
	}
}

// One human leave at N = 50, 500 and 2,000 with two audiences in use: the
// time to mint both keys for the members who remain, and the bytes of the
// two grants as they go on the wire.
func BenchmarkAudienceLeave(b *testing.B) {
	for _, n := range []int{50, 500, 2000} {
		b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
			g := newBenchGuild(b, n+1, 10)
			g.roster = g.roster[:n] // the leaver is gone from the roster
			_, minter, _ := ed25519.GenerateKey(rand.Reader)
			var bytes int
			for b.Loop() {
				bytes = 0
				seen := map[string]bool{}
				for _, ch := range g.chans {
					if !g.st.GatedIn(ch, "") {
						continue
					}
					aud := audienceID("g", g.st.audienceBots(ch, ""))
					if seen[aud] {
						continue
					}
					seen[aud] = true
					set := g.st.AllowedSetIn(ch, "", g.roster)
					rs := make([]chanseal.Recipient, len(set))
					for i, f := range set {
						rs[i] = chanseal.Recipient{Fingerprint: f, AccountKey: g.keys[f]}
					}
					k, _ := chanseal.NewKey()
					gr, err := chanseal.MintAudience(k, "g", aud, rs, minter, time.Now().Unix(), "")
					if err != nil {
						b.Fatal(err)
					}
					raw, _ := json.Marshal(gr)
					bytes += len(raw)
				}
			}
			b.ReportMetric(float64(bytes)/1024, "grantKB")
		})
	}
}
