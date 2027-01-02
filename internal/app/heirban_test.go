package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/store"
)

// heirRig is a device of a guild whose founder may name an heir, with a third
// member, everyone in the guild's member set.
type heirRig struct {
	s                       *Service
	gid                     string
	founder, heir, other    *identity.Identity
	founderF, heirF, otherF string
	base                    uint64
}

func newHeirRig(t *testing.T) *heirRig {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := startServiceDir(t, ctx, t.TempDir())
	g, err := s.CreateGuild("succession")
	if err != nil {
		t.Fatal(err)
	}
	r := &heirRig{s: s, gid: g.ID, founder: s.id, heir: mustID(t), other: mustID(t)}
	r.founderF = s.id.Fingerprint()
	r.heirF = identity.FingerprintOf(r.heir.PublicKey())
	r.otherF = identity.FingerprintOf(r.other.PublicKey())
	fprs := map[string]bool{r.founderF: true, r.heirF: true, r.otherF: true}
	s.memberSetMu.Lock()
	s.memberSets[g.ID] = &memberSet{fprs: fprs, list: []string{r.founderF, r.heirF, r.otherF}, at: time.Now().Add(time.Hour)}
	s.memberSetMu.Unlock()
	r.base = s.nextGovSeq(g.ID)
	return r
}

// hold puts ops in the log as if they had always been there.
func (r *heirRig) hold(ops ...govOp) {
	r.s.mu.Lock()
	for _, o := range ops {
		r.s.recordGovOpLocked(r.gid, o)
		if r.s.govHashes[r.gid] == nil {
			r.s.govHashes[r.gid] = map[string]bool{}
		}
		r.s.govHashes[r.gid][o.hash()] = true
		raw, _ := json.Marshal(o)
		_ = r.s.store.SaveGuildOp(r.gid, o.hash(), raw)
	}
	r.s.rebuildGovStateLocked(r.gid)
	r.s.mu.Unlock()
}

func (r *heirRig) pins() []store.OwnerPin {
	r.s.mu.RLock()
	defer r.s.mu.RUnlock()
	return append([]store.OwnerPin(nil), r.s.ownerPins[r.gid]...)
}

func timedOp(id *identity.Identity, seq uint64, at int64, typ, target string) govOp {
	o := govOp{Seq: seq, Signer: id.PublicKey(), Type: typ, Target: target, Time: at}
	o.Sig = id.Sign(o.signingBytes())
	return o
}

// TestClaimPinRefusesEarlierOps: after the heir's claim is folded and
// pinned on a device, the founder it dethroned signs an owner-authority op
// dated before the claim. The fold alone would void the claim (the ban veto,
// the revocation, the earlier transfer), so the device must refuse it at
// ingest, by the live path and by sync alike, and say so.
func TestClaimPinRefusesEarlierOps(t *testing.T) {
	attacks := []struct {
		name string
		op   func(r *heirRig) govOp
	}{
		{"ban of the heir", func(r *heirRig) govOp { return banOp(r.founder, r.base+1, "ban", r.heirF) }},
		// Same Seq as the claim, earlier Time: the tie-break is the signer's.
		{"ban tied on Seq", func(r *heirRig) govOp { return timedOp(r.founder, r.base+2, 0, "ban", r.heirF) }},
		{"set_heir revoked", func(r *heirRig) govOp { return setHeirOp(r.founder, r.base+1, "") }},
		{"transfer_owner", func(r *heirRig) govOp { return banOp(r.founder, r.base+1, "transfer_owner", r.otherF) }},
	}
	for _, a := range attacks {
		for _, live := range []bool{true, false} {
			r := newHeirRig(t)
			r.hold(setHeirOp(r.founder, r.base, r.heirF), claimHeirOp(r.heir, r.base+2))
			r.s.markGovCaughtUp(r.gid)
			if r.s.effectiveOwner(r.gid) != r.heirF || len(r.pins()) == 0 {
				t.Fatalf("%s live=%v: the claim did not move the guild or was not pinned", a.name, live)
			}
			if n := r.s.ingestGovOps(r.gid, []govOp{a.op(r)}, live); n != 0 {
				t.Errorf("%s live=%v: the backdated op was taken", a.name, live)
			}
			if got := r.s.effectiveOwner(r.gid); got != r.heirF {
				t.Errorf("%s live=%v: owner now %q, want the heir", a.name, live, got)
			}
			if r.s.isBanned(r.gid, r.heirF) {
				t.Errorf("%s live=%v: the heir is banned", a.name, live)
			}
			if r.s.OwnerConflict(r.gid) == 0 {
				t.Errorf("%s live=%v: no ownership conflict raised", a.name, live)
			}
		}
	}
}

// TestHonestOrdersAroundAClaim: what the refusal must not touch.
func TestHonestOrdersAroundAClaim(t *testing.T) {
	for _, live := range []bool{true, false} {
		// A ban of the heir that really came first: the claim after it is
		// void and nothing is pinned for it.
		r := newHeirRig(t)
		r.hold(setHeirOp(r.founder, r.base, r.heirF))
		r.s.markGovCaughtUp(r.gid)
		if n := r.s.ingestGovOps(r.gid, []govOp{banOp(r.founder, r.base+1, "ban", r.heirF)}, live); n != 1 {
			t.Fatalf("live=%v: the in-order ban was refused", live)
		}
		r.s.ingestGovOps(r.gid, []govOp{claimHeirOp(r.heir, r.base+2)}, live)
		if r.s.effectiveOwner(r.gid) != r.founderF || !r.s.isBanned(r.gid, r.heirF) || len(r.pins()) != 0 {
			t.Fatalf("live=%v: ban before claim: owner %q banned %v pins %d", live, r.s.effectiveOwner(r.gid), r.s.isBanned(r.gid, r.heirF), len(r.pins()))
		}

		// The heir claims later (the owner went quiet): the guild moves, the
		// pin names the founder, and the founder's ops dated after the claim
		// are recorded (they fold without authority, as any member's).
		r = newHeirRig(t)
		r.hold(setHeirOp(r.founder, r.base, r.heirF))
		r.s.markGovCaughtUp(r.gid)
		if n := r.s.ingestGovOps(r.gid, []govOp{claimHeirOp(r.heir, r.base+5)}, live); n != 1 {
			t.Fatalf("live=%v: the claim was refused", live)
		}
		ps := r.pins()
		if r.s.effectiveOwner(r.gid) != r.heirF || len(ps) != 1 || ps[0].Dethroned != r.founderF || ps[0].Signer != r.heirF {
			t.Fatalf("live=%v: claim: owner %q pins %+v", live, r.s.effectiveOwner(r.gid), ps)
		}
		if n := r.s.ingestGovOps(r.gid, []govOp{banOp(r.founder, r.base+6, "ban", r.otherF)}, live); n != 1 {
			t.Fatalf("live=%v: the founder's op dated after the claim was refused", live)
		}
		if r.s.isBanned(r.gid, r.otherF) {
			t.Fatalf("live=%v: the dethroned founder still bans", live)
		}
		// And the new owner rules.
		if n := r.s.ingestGovOps(r.gid, []govOp{banOp(r.heir, r.base+7, "ban", r.otherF)}, live); n != 1 || !r.s.isBanned(r.gid, r.otherF) {
			t.Fatalf("live=%v: the new owner's ban did not hold", live)
		}

		// A normal transfer: pinned with the outgoing owner as the dethroned
		// one, and his ops dated before it that arrive afterwards by sync
		// are refused (a role or ban slipped in under the old reign).
		r = newHeirRig(t)
		r.s.markGovCaughtUp(r.gid)
		if n := r.s.ingestGovOps(r.gid, []govOp{banOp(r.founder, r.base+3, "transfer_owner", r.otherF)}, live); n != 1 {
			t.Fatalf("live=%v: the transfer was refused", live)
		}
		ps = r.pins()
		if r.s.effectiveOwner(r.gid) != r.otherF || len(ps) != 1 || ps[0].Dethroned != r.founderF {
			t.Fatalf("live=%v: transfer: owner %q pins %+v", live, r.s.effectiveOwner(r.gid), ps)
		}
		if n := r.s.ingestGovOps(r.gid, []govOp{banOp(r.founder, r.base+1, "ban", r.heirF)}, false); n != 0 || r.s.isBanned(r.gid, r.heirF) {
			t.Fatalf("live=%v: a backdated ban by the outgoing owner was taken by sync", live)
		}
	}

	// The outgoing owner's own burst, reordered in flight: a ban then the
	// transfer, the transfer arriving first. The ban is his to order.
	r := newHeirRig(t)
	r.s.markGovCaughtUp(r.gid)
	if n := r.s.ingestGovOps(r.gid, []govOp{banOp(r.founder, r.base+1, "transfer_owner", r.otherF)}, true); n != 1 {
		t.Fatal("the transfer was refused")
	}
	if n := r.s.ingestGovOps(r.gid, []govOp{banOp(r.founder, r.base, "ban", r.heirF)}, true); n != 1 || !r.s.isBanned(r.gid, r.heirF) {
		t.Fatal("the outgoing owner's reordered ban was refused")
	}
	if r.s.OwnerConflict(r.gid) != 0 {
		t.Fatal("a reordered burst raised a conflict")
	}
}

// TestLegacyPinRepair: a device that pinned the claim before this build and
// then took the founder's backdated ban has the founder as owner. On the
// first fold after the upgrade the pin learns whom it dethroned, the ban
// (which cannot have been held when the claim was pinned) leaves the log and
// the store, and the heir owns the guild again; the ban offered again is
// refused. A claim voided by an op dated before the naming is not guessed
// at: the guild raises the conflict and keeps what it has.
func TestLegacyPinRepair(t *testing.T) {
	legacyPin := func(r *heirRig, claim govOp) {
		if err := r.s.store.PinOwnerOp(store.OwnerPin{GuildID: r.gid, Hash: claim.hash(), Signer: r.heirF, Seq: claim.Seq, Time: claim.Time}); err != nil {
			t.Fatal(err)
		}
		r.s.mu.Lock()
		r.s.ownerPins = nil // read again from the store, as after a restart
		r.s.ownerConflicts = nil
		r.s.rebuildGovStateLocked(r.gid)
		r.s.mu.Unlock()
	}

	r := newHeirRig(t)
	claim := claimHeirOp(r.heir, r.base+2)
	ban := banOp(r.founder, r.base+1, "ban", r.heirF)
	r.hold(setHeirOp(r.founder, r.base, r.heirF), ban, claim)
	if r.s.effectiveOwner(r.gid) != r.founderF {
		t.Fatal("setup: the ban should void the claim")
	}
	legacyPin(r, claim)
	if got := r.s.effectiveOwner(r.gid); got != r.heirF {
		t.Fatalf("after repair the owner is %q, want the heir", got)
	}
	if r.s.OwnerConflict(r.gid) == 0 {
		t.Fatal("the repair changed the owner without saying so")
	}
	if r.s.isBanned(r.gid, r.heirF) {
		t.Fatal("the heir is still banned")
	}
	if ps := r.pins(); len(ps) != 1 || ps[0].Dethroned != r.founderF {
		t.Fatalf("pin after repair %+v", ps)
	}
	raws, _ := r.s.store.GuildOps(r.gid)
	for _, b := range raws {
		var o govOp
		if json.Unmarshal(b, &o) == nil && o.hash() == ban.hash() {
			t.Fatal("the ban is still stored")
		}
	}
	if n := r.s.ingestGovOps(r.gid, []govOp{ban}, false); n != 0 {
		t.Fatal("the ban was taken again by sync")
	}
	if ps, _ := r.s.store.OwnerPins(); len(ps) != 1 || ps[0].Dethroned != r.founderF {
		t.Fatalf("stored pin %+v", ps)
	}

	// The ban dated before the naming: set_heir then fails, so nothing
	// between the naming and the claim explains it. Conflict, no guess.
	r = newHeirRig(t)
	claim = claimHeirOp(r.heir, r.base+2)
	r.hold(banOp(r.founder, r.base, "ban", r.heirF), setHeirOp(r.founder, r.base+1, r.heirF), claim)
	legacyPin(r, claim)
	if r.s.effectiveOwner(r.gid) != r.founderF || r.s.OwnerConflict(r.gid) == 0 {
		t.Fatalf("unrepairable: owner %q conflict %d", r.s.effectiveOwner(r.gid), r.s.OwnerConflict(r.gid))
	}
	if ps := r.pins(); len(ps) != 1 || ps[0].Dethroned != r.founderF {
		t.Fatalf("unrepairable pin %+v", ps)
	}
}

// TestClaimPinHoldsAgainstAnySigner: the same op from someone else who could
// ban at that point in the log, a moderator, voids the claim just as well,
// so what is refused is the outcome, whoever signed it.
func TestClaimPinHoldsAgainstAnySigner(t *testing.T) {
	for _, live := range []bool{true, false} {
		r := newHeirRig(t)
		role := govOp{Seq: r.base, Signer: r.founder.PublicKey(), Type: "role_upsert", RoleID: "mod", Name: "Mod", Perms: uint32(PermManageMembers), Position: 1, Time: int64(r.base)}
		role.Sig = r.founder.Sign(role.signingBytes())
		assign := govOp{Seq: r.base + 1, Signer: r.founder.PublicKey(), Type: "role_assign", RoleID: "mod", Target: r.otherF, Add: true, Time: int64(r.base + 1)}
		assign.Sig = r.founder.Sign(assign.signingBytes())
		r.hold(role, assign, setHeirOp(r.founder, r.base+2, r.heirF), claimHeirOp(r.heir, r.base+4))
		r.s.markGovCaughtUp(r.gid)
		if r.s.effectiveOwner(r.gid) != r.heirF || len(r.pins()) == 0 {
			t.Fatalf("live=%v: setup: the claim did not move the guild or was not pinned", live)
		}
		keep := banOp(r.other, r.base+5, "ban", r.founderF)
		if n := r.s.ingestGovOps(r.gid, []govOp{banOp(r.other, r.base+3, "ban", r.heirF), keep}, live); n != 1 {
			t.Errorf("live=%v: took %d of the moderator's two ops, want only the later one", live, n)
		}
		if got := r.s.effectiveOwner(r.gid); got != r.heirF || r.s.isBanned(r.gid, r.heirF) {
			t.Errorf("live=%v: owner %q, heir banned %v", live, got, r.s.isBanned(r.gid, r.heirF))
		}
		if r.s.OwnerConflict(r.gid) == 0 {
			t.Errorf("live=%v: no ownership conflict raised", live)
		}
	}
}

// TestLateClaimAfterRevocation: the owner named an heir, then revoked the
// naming (or banned the heir). The heir signs a claim dated between the two.
// The fold alone would take it, since the claim sorts first; a caught-up
// device that already holds the revocation refuses it, by either path.
func TestLateClaimAfterRevocation(t *testing.T) {
	for _, revoke := range []string{"set_heir", "ban"} {
		for _, live := range []bool{true, false} {
			r := newHeirRig(t)
			rev := setHeirOp(r.founder, r.base+2, "")
			if revoke == "ban" {
				rev = banOp(r.founder, r.base+2, "ban", r.heirF)
			}
			r.hold(setHeirOp(r.founder, r.base, r.heirF), rev)
			r.s.markGovCaughtUp(r.gid)
			if n := r.s.ingestGovOps(r.gid, []govOp{claimHeirOp(r.heir, r.base+1)}, live); n != 0 {
				t.Errorf("%s live=%v: the late claim was taken", revoke, live)
			}
			if got := r.s.effectiveOwner(r.gid); got != r.founderF {
				t.Errorf("%s live=%v: owner %q, want the founder", revoke, live, got)
			}
		}
	}
	// Not revoked: a claim that undoes nothing is taken.
	r := newHeirRig(t)
	r.hold(setHeirOp(r.founder, r.base, r.heirF))
	r.s.markGovCaughtUp(r.gid)
	if n := r.s.ingestGovOps(r.gid, []govOp{claimHeirOp(r.heir, r.base+1)}, false); n != 1 || r.s.effectiveOwner(r.gid) != r.heirF {
		t.Fatal("an honest claim was refused")
	}
}

// TestOwnershipOpsBoundToTheirGuild: a naming the founder signed for one of
// his guilds does not name the heir in another.
func TestOwnershipOpsBoundToTheirGuild(t *testing.T) {
	r := newHeirRig(t)
	g2, err := r.s.CreateGuild("second")
	if err != nil {
		t.Fatal(err)
	}
	o := govOp{Seq: r.base, Signer: r.founder.PublicKey(), Type: "set_heir", Target: r.heirF, Time: int64(r.base), Color: guildBinding(r.gid)}
	o.Sig = r.founder.Sign(o.signingBytes())
	r.s.mu.Lock()
	r.s.recordGovOpLocked(g2.ID, o)
	r.s.rebuildGovStateLocked(g2.ID)
	r.s.mu.Unlock()
	if r.s.GuildHeir(g2.ID) != "" {
		t.Fatal("a naming bound to another guild named the heir")
	}
	r.hold(o)
	if r.s.GuildHeir(r.gid) != r.heirF {
		t.Fatal("the naming does not hold in its own guild")
	}
	// And the issuing side binds it.
	if err := r.s.SetHeir(r.gid, r.heirF); err != nil {
		t.Skipf("SetHeir: %v", err)
	}
	r.s.mu.RLock()
	ops := r.s.govOps[r.gid]
	last := ops[len(ops)-1]
	r.s.mu.RUnlock()
	if last.Type != "set_heir" || last.Color != guildBinding(r.gid) {
		t.Fatalf("issued set_heir carries %q", last.Color)
	}
}
