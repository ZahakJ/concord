package app

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/ZahakJ/concord/internal/identity"
)

// Shared fixtures for the channel-access fold tests: a set of accounts, the
// usual roles, and random logs over them.

// accessSummary is everything channel access reads from a state.
func accessSummary(st GuildState, roster, channels []string) string {
	out := fmt.Sprintf("owner=%s bots=%v", st.owner, st.Bots)
	for _, ch := range channels {
		out += fmt.Sprintf(" %s:%v/%v", ch, st.AllowedSet(ch, roster), sendSet(st, ch, roster))
	}
	return out
}

func sendSet(st GuildState, ch string, roster []string) []string {
	var out []string
	for _, f := range roster {
		if st.CanSend(ch, f) {
			out = append(out, f)
		}
	}
	return out
}

type world struct {
	ids []*identity.Identity
	fps []string
}

func newWorld(t *testing.T, n int) world {
	w := world{}
	for i := 0; i < n; i++ {
		id := mustID(t)
		w.ids = append(w.ids, id)
		w.fps = append(w.fps, identity.FingerprintOf(id.PublicKey()))
	}
	return w
}

// randomOps builds a log of role, membership, bot and access ops by random
// signers. Seq values are drawn from [lo, hi).
func randomOps(rng *rand.Rand, w world, lo, hi int, n int, signers []*identity.Identity) []govOp {
	var ops []govOp
	for i := 0; i < n; i++ {
		signer := signers[rng.Intn(len(signers))]
		seq := uint64(lo + rng.Intn(hi-lo))
		target := w.fps[1+rng.Intn(len(w.fps)-1)]
		switch rng.Intn(6) {
		case 0, 1:
			ops = append(ops, assignRole(signer, seq, target, []string{"r_admin", "r_mod", "r_staff"}[rng.Intn(3)], rng.Intn(3) > 0))
		case 2:
			ops = append(ops, botOp(signer, seq, testGuild, target, rng.Intn(2) == 0))
		case 3:
			r := AccessRule{Mode: []string{accessDeny, accessOnly}[rng.Intn(2)], Bots: rng.Intn(2) == 0}
			if r.Mode == accessOnly {
				r.AllowRoles = []string{"r_staff"}
			} else if rng.Intn(2) == 0 {
				r.DenyPeople = []string{target}
			}
			send := AccessRule{Mode: accessOpen}
			if rng.Intn(3) == 0 {
				send = AccessRule{Mode: accessDeny, DenyRoles: []string{"r_staff"}}
			}
			ops = append(ops, accessOp(signer, seq, testGuild, []string{"c1", "c2"}[rng.Intn(2)], ChanACL{View: r, Send: send}))
		case 4:
			ops = append(ops, banOp(signer, seq, []string{"ban", "unban", "remove_member", "readmit"}[rng.Intn(4)], target))
		case 5:
			ops = append(ops, upsertRole(signer, seq, "r_staff", "Staff", 0, 1+rng.Intn(3)))
		}
	}
	return ops
}

func baseRoles(w world) []govOp {
	o := w.ids[0]
	return []govOp{
		upsertRole(o, 1, "r_admin", "Admin", PermManageGuild|PermManageRoles|PermManageMembers, 30),
		upsertRole(o, 1, "r_mod", "Mod", PermManageMembers|PermManageRoles, 20),
		upsertRole(o, 1, "r_staff", "Staff", 0, 5),
	}
}
