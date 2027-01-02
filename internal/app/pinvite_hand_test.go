package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ZahakJ/concord/internal/identity"
)

// Links the owner hands out himself (PERSONAL-INVITES 13): minting from
// People, the four digits the person reads back, and roles on confirmation.

// handJoin mints ada a link from People, has carol redeem and accept it,
// and returns the invite id and the block carol was given.
func handJoin(t *testing.T, c *pinvCast) (string, *personalBlock) {
	t.Helper()
	lines, err := c.o.InvitesMintFor("g1", []int{0})
	if err != nil {
		t.Fatalf("mint from People: %v", err)
	}
	b, refusal := c.join(seedOf(t, lines[0].URL), c.carol, "carol-peer")
	if refusal != "" {
		t.Fatalf("join: %s", refusal)
	}
	c.admit(c.carol)
	if e := c.accept(c.carol, b); e != "" {
		t.Fatalf("accept: %s", e)
	}
	return lines[0].IID, b
}

func TestPinvHandMintFromPeople(t *testing.T) {
	c := newPinvCast(t)
	pv, err := c.o.ChroniclePeople("g1")
	if err != nil {
		t.Fatal(err)
	}
	inv := map[int]bool{}
	for _, r := range pv.Names {
		inv[r.Author] = r.Invitable
	}
	if _, listed := inv[2]; !inv[0] || !inv[1] || listed || pv.Bots != 1 {
		t.Fatalf("invitable = %v; want ada and grace, and the bot linus left out", inv)
	}
	lines, err := c.o.InvitesMintFor("g1", []int{0})
	if err != nil || len(lines) != 1 || !strings.Contains(lines[0].URL, "CP1") || lines[0].Name != "Ada" {
		t.Fatalf("mint ada: %v %+v", err, lines)
	}
	if r := c.row(t, lines[0].IID); r.Delivery != pinvDeliveryHand {
		t.Fatalf("delivery = %q, want hand", r.Delivery)
	}
	if _, err := c.o.InvitesMintFor("g1", []int{0}); err == nil {
		t.Fatal("a second link for a person with one out was minted; that is a re-issue")
	}
	if _, err := c.o.InvitesMintFor("g1", []int{2}); err == nil {
		t.Fatal("a bot was minted a link")
	}
	all, err := c.o.InvitesMintAll("g1")
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Lines) != 1 || all.Lines[0].Author != 1 || all.Out != 1 {
		t.Fatalf("invite all = %+v; want grace minted and ada's link left alone", all)
	}
	pv, _ = c.o.ChroniclePeople("g1")
	for _, r := range pv.Names[:2] {
		if r.Invite == nil || r.Invite.Status != "minted" || r.Invite.Delivery != pinvDeliveryHand {
			t.Fatalf("%s: invite = %+v", r.Name, r.Invite)
		}
	}
	// New link: the old one dies, the new one is still the owner's to hand out.
	nl, err := c.o.InvitesNewLink("g1", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if c.row(t, lines[0].IID).State != pinvRevoked || c.row(t, nl.IID).Delivery != pinvDeliveryHand {
		t.Fatal("New link did not cancel the old link, or the new one is not handed out by the owner")
	}
	// The expiry goes to the page as a moment too, for it to write in the
	// reader's own time zone like the sheet's line (not the UTC date).
	for _, l := range []InviteHandLine{lines[0], all.Lines[0], nl} {
		if l.ExpiresAt != c.row(t, l.IID).ExpiresAt || l.ExpiresAt == 0 {
			t.Fatalf("%s: expiresAt %d, the invite's %d", l.Name, l.ExpiresAt, c.row(t, l.IID).ExpiresAt)
		}
	}
	// Not the owner: refused.
	if _, err := c.a.InvitesMintFor("g1", []int{1}); err == nil {
		t.Fatal("a member minted a personal link")
	}
}

func TestPinvHandCodeConfirm(t *testing.T) {
	c := newPinvCast(t)
	iid, b := handJoin(t, c)
	if b.Confirm != pinvConfirmOwner {
		t.Fatalf("block confirm = %q; the joiner must be told the owner checks the code", b.Confirm)
	}
	member := c.carol.Fingerprint()
	wrong := fmt.Sprintf("%04d", (atoi(b.SAS)+1)%10000)
	if err := c.o.InvitesConfirmCode("g1", iid, member, wrong); !errors.Is(err, errPinvCodeWrong) {
		t.Fatalf("wrong code: %v", err)
	}
	if r := c.row(t, iid); r.Confirm != pinvUnconfirmed || r.CodeTries != 1 {
		t.Fatalf("after a wrong code: confirm %q tries %d", r.Confirm, r.CodeTries)
	}
	if err := c.o.InvitesConfirmCode("g1", iid, c.dave.Fingerprint(), b.SAS); err == nil {
		t.Fatal("the code confirmed a redemption by another account than the page showed")
	}
	if err := c.o.InvitesConfirmCode("g1", iid, member, b.SAS[:2]+" "+b.SAS[2:]); err != nil {
		t.Fatalf("right code: %v", err)
	}
	r := c.row(t, iid)
	if r.Confirm != pinvConfirmed || r.ConfirmedBy != "owner" {
		t.Fatalf("after the right code: %q by %q", r.Confirm, r.ConfirmedBy)
	}
	c.spread(t)
	if l, ok := c.a.guildLinkView("g1").Links[0]; !ok || l.Evidence.ConfirmedBy != "owner" {
		t.Fatalf("members do not see the link confirmed by hand: %+v", l)
	}
	// A member cannot check codes.
	if err := c.a.InvitesConfirmCode("g1", iid, member, b.SAS); err == nil {
		t.Fatal("a member confirmed a code")
	}
}

func TestPinvHandThreeWrongCodesClose(t *testing.T) {
	c := newPinvCast(t)
	iid, b := handJoin(t, c)
	wrong := fmt.Sprintf("%04d", (atoi(b.SAS)+5000)%10000)
	for i := 0; i < pinvCodeTries; i++ {
		if err := c.o.InvitesConfirmCode("g1", iid, c.carol.Fingerprint(), wrong); !errors.Is(err, errPinvCodeWrong) {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	if err := c.o.InvitesConfirmCode("g1", iid, c.carol.Fingerprint(), b.SAS); !errors.Is(err, errPinvCodeClosed) {
		t.Fatalf("after three wrong codes the right one still worked: %v", err)
	}
	if c.row(t, iid).Confirm != pinvUnconfirmed {
		t.Fatal("confirmed after the box closed")
	}
}

// The Discord path's files cannot confirm a link the owner handed out: the
// key hash a confirm event carries is public.
func TestPinvHandFilesCannotConfirmOrSeeTheCode(t *testing.T) {
	c := newPinvCast(t)
	iid, _ := handJoin(t, c)
	key := pinvKeyHash(c.carol.PublicKey())
	if _, err := c.event(InviteEvent{Event: "confirm", IID: iid, DiscordUser: "100", Key: key}); err == nil {
		t.Fatal("an events-file confirm confirmed a hand link")
	}
	if c.row(t, iid).Confirm == pinvConfirmed {
		t.Fatal("confirmed by a file")
	}
	ev, err := c.o.InvitesRedeemedSince("g1")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ev {
		if e.IID == iid {
			t.Fatal("the code of a hand link went out to the watch file")
		}
	}
	lines, _ := c.o.InvitesMintFor("g1", []int{1})
	if _, err := c.event(InviteEvent{Event: "sent", IID: lines[0].IID, DiscordUser: "101"}); err == nil {
		t.Fatal("a sent event rewrote a hand link's delivery")
	}
}

// ---- roles ----

const (
	roleColour = "r_00000000000000c1"
	roleTA     = "r_00000000000000c2"
	roleRoom   = "r_00000000000000c3"
	roleMod    = "r_00000000000000c4"
	roleHigh   = "r_00000000000000c5"
)

// newRolesCast is newPinvCast over an archive whose messages carry roles:
// ada's newest says colour, TA, mod, room and high; the guild has those
// roles, mod with a permission, room opening a private channel, high a
// powerless label ranked above mod.
func newRolesCast(t *testing.T) (*pinvCast, *rolesLog) {
	t.Helper()
	lc := &linkCast{owner: mustID(t), alice: mustID(t), bob: mustID(t), mallory: mustID(t)}
	builder := chronicleTestService(t, lc.owner, lc.owner)
	channels := []chronicleChannel{{ID: "src-general", Name: "general", Type: "text"}}
	authors := []chronicleAuthor{{Name: "ada"}, {Name: "grace", Avatar: "data:image/png;base64," + strings.Repeat("A", 200)}, {Name: "linus"}}
	var msgs []chronicleMessage
	for i := 0; i < 60; i++ {
		m := chronicleMessage{ID: fmt.Sprintf("m%04d", i), Author: i % 3, Nano: int64(1_300_000_000_000_000_000 + i*1_000_000_000), Content: "hello"}
		if m.Author == 0 {
			m.Roles = []string{roleColour}
			if i > 50 {
				m.Roles = []string{roleHigh, roleMod, roleRoom, roleTA, roleColour}
			}
		}
		msgs = append(msgs, m)
	}
	raw, chunks, err := builder.buildChronicle("g1", "the old forum", "2009", channels, authors, map[string][]chronicleMessage{"src-general": msgs}, 10, 4096)
	if err != nil {
		t.Fatal(err)
	}
	lc.archive = raw
	all := []*identity.Identity{lc.owner, lc.alice, lc.bob, lc.mallory}
	lc.o = linkSvc(t, lc.owner, lc.owner, raw, all...)
	lc.a = linkSvc(t, lc.alice, lc.owner, raw, all...)
	lc.b = linkSvc(t, lc.bob, lc.owner, raw, all...)
	for id, ct := range chunks {
		if err := lc.o.store.SaveChronicleChunk(id, ct, true); err != nil {
			t.Fatal(err)
		}
	}
	c := &pinvCast{linkCast: lc, carol: mustID(t), dave: mustID(t)}
	c.o.pinv.hostID = testHostID(t)
	c.o.pinv.kick = func(_, fpr string) error { c.kicked = append(c.kicked, fpr); return nil }
	if err := c.o.store.SaveLinkAuthorMap("g1", testAuthorMap(c.chronID())); err != nil {
		t.Fatal(err)
	}
	// Real role ops, signed by the owner. The room role is a label here; the
	// rule that a role naming a channel's access is a power is tried on its
	// own (TestPinvRoleIsCosmetic).
	for _, r := range []Role{
		{ID: roleColour, Name: "Teal", Color: "#11aa99", Position: 1},
		{ID: roleTA, Name: "Chem TA", Color: "#3fa77a", Position: 2},
		{ID: roleRoom, Name: "Insiders", Perms: PermSyncHost, Position: 3},
		{ID: roleMod, Name: "Moderator", Perms: PermManageMessages, Position: 4},
		{ID: roleHigh, Name: "Old guard", Position: 5},
	} {
		if _, err := c.o.UpsertRole("g1", r.ID, r.Name, r.Color, r.Perms, r.Position); err != nil {
			t.Fatalf("role %s: %v", r.Name, err)
		}
	}
	lg := &rolesLog{}
	c.o.pinv.assign = func(g, fpr, role string, add bool) error {
		lg.mu.Lock()
		defer lg.mu.Unlock()
		if lg.fail != "" && role == lg.fail {
			return errors.New("refused")
		}
		lg.ops = append(lg.ops, fmt.Sprintf("%v %s %s", add, fpr[:8], role))
		return c.o.AssignRole(g, fpr, role, add)
	}
	return c, lg
}

type rolesLog struct {
	mu   sync.Mutex
	ops  []string
	fail string
}

func (l *rolesLog) list() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.ops)
}

func TestPinvHandRolesOnConfirm(t *testing.T) {
	c, lg := newRolesCast(t)
	iid, b := handJoin(t, c)
	// The card shows the cosmetic roles as text, from the mint.
	if len(b.Roles) != 2 || b.Roles[0].Name != "Chem TA" || b.Roles[1].Name != "Teal" {
		t.Fatalf("block roles = %+v; want the two cosmetic roles, highest first", b.Roles)
	}
	// Nothing before confirmation.
	if err := c.o.InvitesReconcile("g1"); err != nil {
		t.Fatal(err)
	}
	if ops := lg.list(); len(ops) != 0 {
		t.Fatalf("roles given before the link was confirmed: %v", ops)
	}
	fpr := c.carol.Fingerprint()
	if err := c.o.InvitesConfirmCode("g1", iid, fpr, b.SAS); err != nil {
		t.Fatal(err)
	}
	want := []string{"true " + fpr[:8] + " " + roleTA, "true " + fpr[:8] + " " + roleColour}
	if ops := lg.list(); !slices.Equal(ops, want) {
		t.Fatalf("grants = %v, want %v (no permission, no room, nothing ranked above a moderator)", ops, want)
	}
	r := c.row(t, iid)
	if !r.RolesDone || len(r.RolesGranted) != 2 {
		t.Fatalf("row after grant: done %v granted %v", r.RolesDone, r.RolesGranted)
	}
	// Once: a role the owner takes away is not handed back.
	_ = c.o.pinv.assign("g1", fpr, roleColour, false)
	before := len(lg.list())
	_ = c.o.InvitesReconcile("g1")
	if len(lg.list()) != before {
		t.Fatalf("roles given again: %v", lg.list()[before:])
	}
	// People lists the roles with a power as waiting for the owner.
	pv, _ := c.o.ChroniclePeople("g1")
	var waiting []string
	for _, w := range pv.Names[0].Invite.Waiting {
		waiting = append(waiting, w.ID)
	}
	slices.Sort(waiting)
	if !slices.Equal(waiting, []string{roleRoom, roleMod, roleHigh}) {
		t.Fatalf("waiting = %v", waiting)
	}
	// The owner unlinks: what was given and is still held, and still a
	// label, goes.
	if _, err := c.o.InvitesRevoke("g1", iid, false); err != nil {
		t.Fatal(err)
	}
	ops := lg.list()
	if last := ops[len(ops)-1]; last != "false "+fpr[:8]+" "+roleTA {
		t.Fatalf("unlink took back %q, want the TA role", last)
	}
	if !c.row(t, iid).RolesTaken {
		t.Fatal("take-back not recorded")
	}
}

// A role given as a label that has gained a power since stays the owner's
// to decide at unlink, and People marks it.
func TestPinvHandRoleThatGainsPowerIsNotTakenBlindly(t *testing.T) {
	c, lg := newRolesCast(t)
	iid, b := handJoin(t, c)
	fpr := c.carol.Fingerprint()
	if err := c.o.InvitesConfirmCode("g1", iid, fpr, b.SAS); err != nil {
		t.Fatal(err)
	}
	if _, err := c.o.UpsertRole("g1", roleTA, "Chem TA", "#3fa77a", PermMuteMembers, 2); err != nil {
		t.Fatal(err)
	}
	pv, _ := c.o.ChroniclePeople("g1")
	marked := false
	for _, g := range pv.Names[0].Invite.Granted {
		if g.ID == roleTA && g.Power {
			marked = true
		}
	}
	if !marked {
		t.Fatalf("People does not mark the auto-given role that gained a power: %+v", pv.Names[0].Invite.Granted)
	}
	n := len(lg.list())
	if _, err := c.o.InvitesRevoke("g1", iid, false); err != nil {
		t.Fatal(err)
	}
	for _, op := range lg.list()[n:] {
		if strings.HasSuffix(op, roleTA) {
			t.Fatalf("unlink took away a role that has a power now: %v", op)
		}
	}
}

// An unlink that lands before the grant pass grants nothing.
func TestPinvHandNoRolesAfterUnlinkRace(t *testing.T) {
	c, lg := newRolesCast(t)
	iid, b := handJoin(t, c)
	if _, err := c.o.pinvUpdate(iid, func(r *pinvRow) error {
		r.Confirm, r.ConfirmedBy = pinvConfirmed, "owner"
		r.Unlinked, r.UnlinkedBy = 1, "owner"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_ = b
	_ = c.o.reconcileInviteRoles("g1")
	if ops := lg.list(); len(ops) != 0 {
		t.Fatalf("roles given to an unlinked redemption: %v", ops)
	}
}

func TestPinvRoleIsCosmetic(t *testing.T) {
	st := GuildState{
		Roles: map[string]Role{
			"a":   {ID: "a", Position: 1},
			"in":  {ID: "in", Position: 2},
			"out": {ID: "out", Position: 3},
			"mod": {ID: "mod", Perms: PermManageMessages, Position: 4},
			"top": {ID: "top", Position: 5},
		},
		ChanAccess: map[string]ChanACL{"c1": {View: AccessRule{Mode: accessOnly, AllowRoles: []string{"in"}}, Send: AccessRule{Mode: accessOpen}}},
		Held:       map[string]ChanACL{"c2": {View: AccessRule{Mode: accessOpen}, Send: AccessRule{Mode: accessDeny, DenyRoles: []string{"out"}}}},
	}
	for id, want := range map[string]bool{"a": true, "in": false, "out": false, "mod": false, "top": false} {
		if got := roleIsCosmetic(st, st.Roles[id]); got != want {
			t.Errorf("%s: cosmetic %v, want %v", id, got, want)
		}
	}
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

// Review fixes: the owner's plain Unlink takes back what the link was
// given; every Discord-path event is refused on a hand link; a confirmed
// row nobody accepted offers no roles; a CLI re-issue stays a hand link.
func TestPinvHandPlainUnlinkTakesBackRoles(t *testing.T) {
	c, lg := newRolesCast(t)
	iid, b := handJoin(t, c)
	fpr := c.carol.Fingerprint()
	if err := c.o.InvitesConfirmCode("g1", iid, fpr, b.SAS); err != nil {
		t.Fatal(err)
	}
	if err := c.o.ChronicleLinkRemove("g1", 0); err != nil {
		t.Fatal(err)
	}
	if err := c.o.InvitesReconcile("g1"); err != nil {
		t.Fatal(err)
	}
	ops := lg.list()
	if last := ops[len(ops)-1]; !strings.HasPrefix(last, "false ") {
		t.Fatalf("a plain unlink left the roles: %v", ops)
	}
}

func TestPinvHandEveryEventRefused(t *testing.T) {
	c := newPinvCast(t)
	iid, _ := handJoin(t, c)
	key := pinvKeyHash(c.carol.PublicKey())
	for _, ev := range []string{"dispute", "decline", "failed", "confirm", "sent"} {
		if _, err := c.event(InviteEvent{Event: ev, IID: iid, DiscordUser: "100", Key: key}); err == nil {
			t.Fatalf("%s applied to a hand link", ev)
		}
	}
	if r := c.row(t, iid); r.Unlinked > 0 || r.RemoveWanted {
		t.Fatal("an events-file dispute unlinked a hand link")
	}
}

func TestPinvHandUnacceptedOffersNoRoles(t *testing.T) {
	c, lg := newRolesCast(t)
	lines, _ := c.o.InvitesMintFor("g1", []int{1})
	b, refusal := c.join(seedOf(t, lines[0].URL), c.carol, "carol-peer")
	if refusal != "" {
		t.Fatal(refusal)
	}
	c.admit(c.carol)
	if err := c.o.InvitesConfirmCode("g1", lines[0].IID, c.carol.Fingerprint(), b.SAS); err != nil {
		t.Fatal(err)
	}
	pv, _ := c.o.ChroniclePeople("g1")
	for _, r := range pv.Names {
		if r.Invite != nil && len(r.Invite.Waiting) > 0 {
			t.Fatalf("%s offers roles for a row nobody accepted: %+v", r.Name, r.Invite.Waiting)
		}
	}
	if ops := lg.list(); len(ops) != 0 {
		t.Fatalf("roles given without consent: %v", ops)
	}
}

func TestPinvHandCLIReissueStaysHand(t *testing.T) {
	c := newPinvCast(t)
	lines, _ := c.o.InvitesMintFor("g1", []int{0})
	nl, err := c.o.InvitesReissue("g1", "100", false, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if c.row(t, nl.IID).Delivery != pinvDeliveryHand || c.row(t, lines[0].IID).State != pinvRevoked {
		t.Fatal("a CLI re-issue of a hand link is no longer the owner's to check")
	}
}
