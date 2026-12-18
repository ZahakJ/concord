package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
)

func r30op(signer *identity.Identity, o govOp) govOp {
	o.Signer = signer.PublicKey()
	o.Time = int64(o.Seq)
	o.Sig = signer.Sign(o.signingBytes())
	return o
}

// D1. A change of owner opens the door: its precondition was checked against
// the old owner's devices, never the new owner's.
func TestDoorOpensOnAChangeOfOwner(t *testing.T) {
	owner, next, heir := mustID(t), mustID(t), mustID(t)
	fold := func(ops ...govOp) GuildState {
		st, _ := replayGuildOpsIn("g1", owner.PublicKey(), ops, false, govOp.verifySig)
		return st
	}
	st := fold(doorOp(owner, "g1", doorInvited, 1),
		r30op(owner, govOp{Seq: 2, Type: "transfer_owner", Target: next.Fingerprint()}))
	if st.owner != next.Fingerprint() || st.Door != "" {
		t.Fatalf("after a handover: owner %q door %q", st.owner, st.Door)
	}
	st = fold(doorOp(owner, "g1", doorInvited, 1),
		r30op(owner, govOp{Seq: 2, Type: "set_heir", Target: heir.Fingerprint()}),
		r30op(heir, govOp{Seq: 3, Type: "claim_heir"}))
	if st.owner != heir.Fingerprint() || st.Door != "" {
		t.Fatalf("after an heir's claim: owner %q door %q", st.owner, st.Door)
	}
	// The new owner shuts it again, and the old owner's later op does not.
	st = fold(doorOp(owner, "g1", doorInvited, 1),
		r30op(owner, govOp{Seq: 2, Type: "transfer_owner", Target: next.Fingerprint()}),
		doorOp(owner, "g1", doorInvited, 3), doorOp(next, "g1", doorInvited, 4))
	if st.Door != doorInvited {
		t.Fatalf("the new owner could not shut the door: %q", st.Door)
	}
}

// D2. An owner's device that has not caught up since it started may not
// know the door was shut on another of the owner's devices: it holds joins
// from unseated accounts at an open door until a sync has been applied, for
// at most doorHoldMax. Seated accounts do not wait; an owner with one device
// never waits.
func TestDoorOwnerDeviceHoldsUntilCaughtUp(t *testing.T) {
	c := newPinvCast(t)
	c.o.started = time.Now()
	carol := c.carol.Fingerprint()
	if r := c.o.doorAdmits("g1", carol, false); r != "" {
		t.Fatalf("an owner with one device held a join: %q", r)
	}
	phone := mustID(t)
	c.o.noteOwnDevice(c.owner.IssueDeviceCertFor(phone.PublicKey(), "Phone", 1), "Phone", "", true)
	if r := c.o.doorAdmits("g1", carol, false); r != doorCatchingUp {
		t.Fatalf("an owner's device behind on the log answered a stranger with %q", r)
	}
	if r := c.o.doorAdmits("g1", c.alice.Fingerprint(), false); r != "" {
		t.Fatalf("a seated account was held: %q", r)
	}
	if r := c.a.doorAdmits("g1", carol, false); r != "" {
		t.Fatalf("a member's device held a join (it may not admit anyway): %q", r)
	}
	c.o.ingestGovOp("g1", doorOp(c.owner, "g1", doorInvited, 1), true)
	c.o.noteGovSynced("g1")
	if r := c.o.doorAdmits("g1", carol, false); r != doorRefusal {
		t.Fatalf("after catching up: %q", r)
	}
}

// D3. The original device cannot be unlinked; the owner may say it is gone,
// and the statement is withdrawn the moment it greets on an old build.
func TestDoorOriginalDeviceDeclaredGone(t *testing.T) {
	c := newPinvCast(t)
	v, _ := c.o.GuildDoor("g1")
	if !v.OriginalOld || doorPrecondition(v) == nil {
		t.Fatalf("an original device never heard from: %+v", v)
	}
	if err := c.o.DoorOriginalGone(); err != nil {
		t.Fatal(err)
	}
	v, _ = c.o.GuildDoor("g1")
	if v.OriginalOld || doorPrecondition(v) != nil {
		t.Fatalf("after saying the original device is gone: %+v", v)
	}
	c.o.doorCaps = doorCapsState{}
	if v, _ := c.o.GuildDoor("g1"); v.OriginalOld {
		t.Fatal("the statement was forgotten across a restart")
	}
	orig, _ := devicePeerID(c.owner.PublicKey())
	c.o.noteOwnDoorCap(orig.String(), 0)
	v, _ = c.o.GuildDoor("g1")
	if !v.OriginalOld || doorPrecondition(v) == nil {
		t.Fatalf("the original device greeted on an old build, yet: %+v", v)
	}
	c.o.doorCaps = doorCapsState{}
	if v, _ := c.o.GuildDoor("g1"); !v.OriginalOld {
		t.Fatal("the withdrawal was forgotten across a restart")
	}
}

// Only a guild has a door: not a DM, which would stop its creator adding
// anyone.
func TestDoorRefusedForADM(t *testing.T) {
	c := newPinvCast(t)
	c.o.mu.Lock()
	c.o.guilds["d1"] = &domain.Guild{ID: "d1", Kind: "dm", OwnerID: c.owner.PublicKey()}
	c.o.mu.Unlock()
	if err := c.o.SetGuildDoor("d1", doorInvited); err == nil || !strings.Contains(err.Error(), "only a guild") {
		t.Fatalf("a DM's door: %v", err)
	}
}

// Taking the permission out of roles carries on past one that fails, and
// says which.
func TestDoorTakeAdmitCarriesOn(t *testing.T) {
	c := newPinvCast(t)
	var done []string
	prev := doorRoleEdit
	doorRoleEdit = func(_ *Service, _ string, r Role, _ Permission) error {
		if r.Name == "Alpha" {
			return errors.New("refused")
		}
		done = append(done, r.Name)
		return nil
	}
	t.Cleanup(func() { doorRoleEdit = prev })
	mk := func(id, name string, seq uint64) govOp {
		return r30op(c.owner, govOp{Seq: seq, Type: "role_upsert", RoleID: id, Name: name, Perms: uint32(PermManageMembers), Position: 1})
	}
	c.everywhere(t, mk("a", "Alpha", 1), mk("b", "Beta", 2))
	err := c.o.DoorTakeAdmitFromRoles("g1")
	if err == nil || !strings.Contains(err.Error(), "Alpha") || len(done) != 1 || done[0] != "Beta" {
		t.Fatalf("err %v, done %v: want Beta done and Alpha reported", err, done)
	}
}

// The hold on an owner's device behind on the log is for an open door only,
// and it ends: a lone owner, with no peer online to sync from, admits at
// an open door at once when it has no other device, and after doorHoldMax
// when another of its devices is off for good. A shut door is never held.
func TestDoorHoldEndsAndIsForAnOpenDoorOnly(t *testing.T) {
	c := newPinvCast(t)
	c.o.started = time.Now()
	carol := c.carol.Fingerprint()
	if r := c.o.doorAdmits("g1", carol, false); r != "" {
		t.Fatalf("a lone owner with an open door held a join: %q", r)
	}
	phone := mustID(t)
	c.o.noteOwnDevice(c.owner.IssueDeviceCertFor(phone.PublicKey(), "Phone", 1), "Phone", "", true)
	if r := c.o.doorAdmits("g1", carol, false); r != doorCatchingUp {
		t.Fatalf("just started, behind, open door: %q", r)
	}
	c.o.started = time.Now().Add(-doorHoldMax - time.Second)
	if r := c.o.doorAdmits("g1", carol, false); r != "" {
		t.Fatalf("an owner whose other device never came back still holds joins: %q", r)
	}
	c.o.started = time.Now()
	c.o.ingestGovOp("g1", doorOp(c.owner, "g1", doorInvited, 1), true)
	if r := c.o.doorAdmits("g1", carol, false); r != doorRefusal {
		t.Fatalf("a shut door, behind: %q", r)
	}
}
