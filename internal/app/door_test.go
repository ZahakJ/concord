package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
)

// doorOp is a door op as signer would issue it in guild g.
func doorOp(signer *identity.Identity, g, door string, seq uint64) govOp {
	o := govOp{Seq: seq, Signer: signer.PublicKey(), Type: "door", Name: door, Color: guildBinding(g), Time: int64(seq)}
	o.Sig = signer.Sign(o.signingBytes())
	return o
}

// roleOp gives a role perms and assigns it to target, as the owner would.
func roleOps(owner *identity.Identity, g, target string, perms Permission, seq uint64) []govOp {
	up := govOp{Seq: seq, Signer: owner.PublicKey(), Type: "role_upsert", RoleID: "mods", Name: "Mods", Perms: uint32(perms), Position: 1, Time: int64(seq)}
	up.Sig = owner.Sign(up.signingBytes())
	as := govOp{Seq: seq + 1, Signer: owner.PublicKey(), Type: "role_assign", RoleID: "mods", Target: target, Add: true, Color: guildBinding(g), Time: int64(seq + 1)}
	as.Sig = owner.Sign(as.signingBytes())
	return []govOp{up, as}
}

// everywhere ingests ops on every client of the cast.
func (c *pinvCast) everywhere(t *testing.T, ops ...govOp) {
	t.Helper()
	for _, s := range []*Service{c.o, c.a, c.b} {
		for _, o := range ops {
			s.ingestGovOp("g1", o, true)
		}
	}
}

func TestDoorFoldIsTheOwnersAndBound(t *testing.T) {
	owner, mod := mustID(t), mustID(t)
	fold := func(ops ...govOp) string {
		st, _ := replayGuildOpsIn("g1", owner.PublicKey(), ops, false, govOp.verifySig)
		return st.Door
	}
	if got := fold(doorOp(owner, "g1", doorInvited, 1)); got != doorInvited {
		t.Fatalf("the owner's door op folded to %q", got)
	}
	if got := fold(doorOp(owner, "g1", doorInvited, 1), doorOp(owner, "g1", "", 2)); got != "" {
		t.Fatalf("the owner opening the door again folded to %q", got)
	}
	// A moderator holding every permission still does not set the door.
	ops := append(roleOps(owner, "g1", mod.Fingerprint(), permAll, 1), doorOp(mod, "g1", doorInvited, 3))
	if got := fold(ops...); got != "" {
		t.Fatalf("a moderator set the door: %q", got)
	}
	// The owner's op for another of his guilds, or for none, does nothing here.
	if got := fold(doorOp(owner, "g2", doorInvited, 1)); got != "" {
		t.Fatalf("a door op bound to another guild applied: %q", got)
	}
	o := govOp{Seq: 1, Signer: owner.PublicKey(), Type: "door", Name: doorInvited, Time: 1}
	o.Sig = owner.Sign(o.signingBytes())
	if got := fold(o); got != "" {
		t.Fatalf("an unbound door op applied: %q", got)
	}
	if got := fold(doorOp(owner, "g1", "ajar", 1)); got != "" {
		t.Fatalf("an unknown door value applied: %q", got)
	}
}

// The rule on the host and on the owner's other devices: under an invited
// door a plain join by an unseated account is refused, a seated account
// (join, heal, probe or a second device: the seat is by account) and the
// owner pass, and a personal redemption goes on to be verified on the host
// and is sent to the host elsewhere.
func TestDoorAdmitsOnlySeatedAndPersonal(t *testing.T) {
	c := newPinvCast(t)
	carol := c.carol.Fingerprint()
	c.mint(t, "100") // the host holds a registry
	for _, s := range []*Service{c.o, c.a} {
		if r := s.doorAdmits("g1", carol, false); r != "" {
			t.Fatalf("an open door refused a plain join: %q", r)
		}
	}
	c.everywhere(t, doorOp(c.owner, "g1", doorInvited, 1))

	if r := c.o.doorAdmits("g1", carol, false); r != doorRefusal {
		t.Fatalf("the host let an unseated account in by a plain join: %q", r)
	}
	if r := c.a.doorAdmits("g1", carol, false); r != doorRefusal {
		t.Fatalf("another device let an unseated account in by a plain join: %q", r)
	}
	for _, who := range []*identity.Identity{c.alice, c.owner} {
		if r := c.o.doorAdmits("g1", who.Fingerprint(), false); r != "" {
			t.Fatalf("the door refused a seated account: %q", r)
		}
	}
	if r := c.o.doorAdmits("g1", carol, true); r != "" {
		t.Fatalf("the host refused a personal redemption before verifying it: %q", r)
	}
	if r := c.a.doorAdmits("g1", carol, true); r != doorNotHost {
		t.Fatalf("a device without the registry answered a personal redemption with %q", r)
	}
}

// A revoked personal link cannot enter: the redemption is refused, and the
// plain join the same code would carry is refused by the door.
func TestDoorRevokedPersonalLinkCannotEnter(t *testing.T) {
	c := newPinvCast(t)
	seed, iid := c.mint(t, "100")
	c.everywhere(t, doorOp(c.owner, "g1", doorInvited, 1))
	if _, err := c.o.InvitesRevoke("g1", iid, false); err != nil {
		t.Fatal(err)
	}
	if _, refusal := c.join(seed, c.carol, "p-carol"); refusal == "" {
		t.Fatal("a revoked personal invite was redeemed")
	}
	if r := c.o.doorAdmits("g1", c.carol.Fingerprint(), false); r != doorRefusal {
		t.Fatalf("the revoked invitee came in by a plain join: %q", r)
	}
}

// The door cannot be shut while another account may admit members, and the
// refusal names who and which role; taking the bit out of the roles is what
// clears it. Granting it again while the door is shut is "open in effect" on
// every client, the owner's included.
func TestDoorPreconditionAndOpenInEffect(t *testing.T) {
	c := newPinvCast(t)
	orig, _ := devicePeerID(c.owner.PublicKey())
	c.o.noteOwnDoorCap(orig.String(), doorVersion)
	c.everywhere(t, roleOps(c.owner, "g1", c.alice.Fingerprint(), PermManageMembers|PermManageMessages, 1)...)
	v, err := c.o.GuildDoor("g1")
	if err != nil {
		t.Fatal(err)
	}
	if !v.CanSet || len(v.Holders) != 1 || len(v.Roles) != 1 || v.Roles[0].Name != "Mods" {
		t.Fatalf("the owner's view of the door: %+v", v)
	}
	err = doorPrecondition(v)
	if err == nil || !strings.Contains(err.Error(), "Mods") {
		t.Fatalf("the door could be shut with a moderator able to admit: %v", err)
	}
	if v, _ := c.a.GuildDoor("g1"); v.CanSet {
		t.Fatal("a member's client offers to set the door")
	}

	// What DoorTakeAdmitFromRoles issues: the role without the bit.
	strip := govOp{Seq: 3, Signer: c.owner.PublicKey(), Type: "role_upsert", RoleID: "mods", Name: "Mods", Perms: uint32(PermManageMessages), Position: 1, Time: 3}
	strip.Sig = c.owner.Sign(strip.signingBytes())
	c.everywhere(t, strip)
	v, _ = c.o.GuildDoor("g1")
	if err := doorPrecondition(v); err != nil {
		t.Fatalf("the door could not be shut once only the owner admits: %v", err)
	}
	c.everywhere(t, doorOp(c.owner, "g1", doorInvited, 4))
	for _, s := range []*Service{c.o, c.a, c.b} {
		if v, _ := s.GuildDoor("g1"); v.Door != doorInvited || v.OpenInEffect {
			t.Fatalf("after shutting the door: %+v", v)
		}
	}

	grant := govOp{Seq: 5, Signer: c.owner.PublicKey(), Type: "role_upsert", RoleID: "mods", Name: "Mods", Perms: uint32(PermManageMembers), Position: 1, Time: 5}
	grant.Sig = c.owner.Sign(grant.signingBytes())
	c.everywhere(t, grant)
	for _, s := range []*Service{c.o, c.a, c.b} {
		if v, _ := s.GuildDoor("g1"); !v.OpenInEffect {
			t.Fatalf("a grant under a shut door is not open in effect on every client: %+v", v)
		}
		if _, open := s.DoorSummary("g1"); !open {
			t.Fatal("the guild list does not show the door open in effect")
		}
	}
}

// The door cannot be shut while one of the owner's devices is on a build
// that does not know it; a hello saying it does clears that device.
func TestDoorWaitsForTheOwnersOtherDevices(t *testing.T) {
	c := newPinvCast(t)
	phone := mustID(t)
	cert := c.owner.IssueDeviceCertFor(phone.PublicKey(), "Phone", 1)
	c.o.noteOwnDevice(cert, "Phone", "", true)
	v, _ := c.o.GuildDoor("g1")
	// c.o has no host, so it is not the original device: both count.
	if len(v.OldDevices) != 2 || doorPrecondition(v) == nil {
		t.Fatalf("the owner's devices that never said they know the door: %+v", v.OldDevices)
	}
	orig, _ := devicePeerID(c.owner.PublicKey())
	ph, _ := devicePeerID(phone.PublicKey())
	c.o.noteOwnDoorCap(orig.String(), doorVersion)
	c.o.noteOwnDoorCap(ph.String(), 0) // an older build said hello
	v, _ = c.o.GuildDoor("g1")
	if len(v.OldDevices) != 1 || v.OldDevices[0] != "Phone" {
		t.Fatalf("after the original device knew the door: %+v", v.OldDevices)
	}
	// Shut, and the phone then said hello on an older build: the owner's
	// guild list shows the door open in effect.
	c.o.ingestGovOp("g1", doorOp(c.owner, "g1", doorInvited, 1), true)
	if _, open := c.o.DoorSummary("g1"); !open {
		t.Fatal("an owner's device on an older build does not show the door open in effect")
	}
	c.o.noteOwnDoorCap(ph.String(), doorVersion)
	if _, open := c.o.DoorSummary("g1"); open {
		t.Fatal("the door shows open in effect with every device knowing it")
	}
	v, _ = c.o.GuildDoor("g1")
	if err := doorPrecondition(v); err != nil {
		t.Fatalf("every device knows the door, yet: %v", err)
	}
	// Remembered across a restart of the service.
	c.o.doorCaps = doorCapsState{}
	if v, _ := c.o.GuildDoor("g1"); len(v.OldDevices) != 0 {
		t.Fatalf("the door capabilities were forgotten: %+v", v.OldDevices)
	}
}

// The door through the real admission path: a plain join by an unseated
// account is refused by the owner's device under the door, and by a
// non-owner member on any build, since it may not admit; a probe and a heal
// from a seated account are served; a second device of a seated account is
// admitted.
func TestDoorAtTheAdmissionPath(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := testRendezvous(t, ctx)
	owner := startServiceOn(t, ctx, t.TempDir(), boot)
	bob := startServiceOn(t, ctx, t.TempDir(), boot)
	carol := startServiceOn(t, ctx, t.TempDir(), boot)
	g, err := owner.CreateGuild("door")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := owner.InviteCode(g.ID)
	if _, err := bob.JoinViaInvite(code); err != nil {
		t.Fatalf("bob joins: %v", err)
	}
	waitMemberCount(t, 90*time.Second, g.ID, 2, owner, bob)
	if err := owner.SetGuildDoor(g.ID, doorInvited); err != nil {
		t.Fatalf("shutting the door: %v", err)
	}
	waitUntil(t, 30*time.Second, func() bool { return bob.guildDoor(g.ID) == doorInvited },
		"bob never folded the door")

	ask := func(committer, from *Service, probe, heal bool) inviteResponse {
		t.Helper()
		kp, err := from.mls.KeyPackage(ctx)
		if err != nil {
			t.Fatalf("KeyPackage: %v", err)
		}
		req, _ := json.Marshal(inviteRequest{GuildID: g.ID, KeyPackage: kp, Credential: from.myCredential, Probe: probe, Heal: heal})
		raw, err := committer.handleInviteRequest(ctx, from.host.PeerID(), req)
		if err != nil {
			t.Fatalf("handleInviteRequest: %v", err)
		}
		var resp inviteResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}

	if r := ask(owner, carol, false, false); r.Error != doorRefusal {
		t.Fatalf("the owner's device answered a stranger's plain join with %q, welcome %d bytes", r.Error, len(r.Welcome))
	}
	if r := ask(bob, carol, false, false); !strings.Contains(r.Error, "not authorized") {
		t.Fatalf("a member without the permission answered a stranger's plain join with %q", r.Error)
	}
	if r := ask(owner, bob, true, false); r.Error != "" || !r.Member {
		t.Fatalf("a seated account's probe: error %q member %v", r.Error, r.Member)
	}
	if r := ask(owner, bob, false, true); r.Error != "" || len(r.Welcome) == 0 {
		t.Fatalf("a seated account's heal: error %q welcome %d bytes", r.Error, len(r.Welcome))
	}
	phone, _ := linkDevice(t, ctx, bob, boot)
	if r := ask(owner, phone, false, false); r.Error != "" || len(r.Welcome) == 0 {
		t.Fatalf("a seated account's second device: error %q welcome %d bytes", r.Error, len(r.Welcome))
	}
}
