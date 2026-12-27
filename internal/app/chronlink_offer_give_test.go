package app

import (
	"crypto/rand"
	"errors"
	"testing"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/mbxseal"
)

// Step 4 of docs/MIGRATION-DISCORD.md 2.19: Give to…, Take back, Move and
// Restore, and Give to… someone not here.

// pinAdvert puts an advert of id's, from a fresh device, among s's pins, as
// a profile announce would.
func pinAdvert(t *testing.T, s *Service, id *identity.Identity) {
	t.Helper()
	dev := make([]byte, 32)
	_, _ = rand.Read(dev)
	raw, err := mbxseal.SignAdvert(id.PrivateKey(), dev, mbxKeysOf(t, id).Public())
	if err != nil {
		t.Fatal(err)
	}
	a, err := mbxseal.ParseAdvert(raw)
	if err != nil {
		t.Fatal(err)
	}
	s.mbxPinMu.Lock()
	if s.mbxPins == nil {
		s.mbxPins = map[string]*mbxseal.Advert{}
	}
	s.mbxPins[pinKey(id.Fingerprint(), dev)] = a
	s.mbxPinMu.Unlock()
}

func giveCast(t *testing.T) *linkCast {
	t.Helper()
	c := custodyCast(t)
	c.a.mbxKeys, c.b.mbxKeys, c.o.mbxKeys = mbxKeysOf(t, c.alice), mbxKeysOf(t, c.bob), mbxKeysOf(t, c.owner)
	return c
}

func ownerOffer(t *testing.T, s *Service, author int) *OwnerOfferView {
	t.Helper()
	all, err := s.ChronicleOwnerOffers("g1")
	if err != nil {
		t.Fatal(err)
	}
	for i := range all {
		if all[i].Author == author {
			return &all[i]
		}
	}
	return nil
}

// Give to… a member whose keys have not reached the owner waits; once an
// advert arrives the offer is placed, the owner's sheet names the member,
// and Take back takes it out.
func TestOfferGiveWaitsForAdvertThenTakeBack(t *testing.T) {
	c := giveCast(t)
	res, err := c.o.ChronicleOfferGive("g1", 2, c.alice.Fingerprint())
	if err != nil || res.State != offerStateWaiting {
		t.Fatalf("give with no advert: %+v %v", res, err)
	}
	if v := c.o.guildLinkView("g1"); len(v.Reg.Offers) != 0 {
		t.Fatal("an offer was placed with no advert to seal to")
	}
	if ov := ownerOffer(t, c.o, 2); ov == nil || ov.State != offerStateWaiting || ov.Member != c.alice.Fingerprint() {
		t.Fatalf("the owner's sheet does not say the offer waits: %+v", ov)
	}
	pinAdvert(t, c.o, c.alice)
	c.o.placeWaitingGives("g1")
	if ov := ownerOffer(t, c.o, 2); ov == nil || ov.State != offerStateOffered || ov.Member != c.alice.Fingerprint() || ov.Expires-ov.Since != maxOfferAge {
		t.Fatalf("the waiting offer was not placed: %+v", ov)
	}
	c.spread(t)
	if ma, _ := c.a.ChronicleMyOffers("g1"); len(ma) != 1 || ma[0].Author != 2 {
		t.Fatalf("Alice does not see her offer: %+v", ma)
	}
	if mb, _ := c.b.ChronicleMyOffers("g1"); len(mb) != 0 {
		t.Fatal("Bob sees Alice's offer")
	}
	if n := len(opsOf(c.o, opPersonaOffer)); n != 1 {
		t.Fatalf("%d persona_offer lines after the offer", n)
	}
	if err := c.o.ChronicleOfferTakeBack("g1", 2); err != nil {
		t.Fatal(err)
	}
	c.spread(t)
	if ma, _ := c.a.ChronicleMyOffers("g1"); len(ma) != 0 || heldOn(c.a, 2) {
		t.Fatal("the offer taken back still stands")
	}
	if n := len(opsOf(c.o, opPersonaOffer)); n != 2 {
		t.Fatalf("%d persona_offer lines after taking back", n)
	}
	// The register and the log agree after a take-back: People shows no
	// note with nothing to do (walkthrough of 0.69.33).
	if pv, _ := c.o.ChroniclePeople("g1"); len(pv.Disagree) != 0 {
		t.Fatalf("People says the register and the log disagree: %+v", pv.Disagree)
	}
	// Refusals.
	pinAdvert(t, c.o, c.bob)
	if _, err := c.o.ChronicleOfferGive("g1", 2, c.owner.Fingerprint()); !errors.Is(err, errOfferSelf) {
		t.Fatalf("give to self: %v", err)
	}
	if _, err := c.o.ChronicleOfferGive("g1", 2, mustID(t).Fingerprint()); !errors.Is(err, errOfferNoMember) {
		t.Fatalf("give to a stranger: %v", err)
	}
	if _, err := c.a.ChronicleOfferGive("g1", 2, c.bob.Fingerprint()); err == nil {
		t.Fatal("a member gave a name")
	}
}

// A move is one edition: the link leaves its holder and the name is offered
// to the new account together. Take back then Restore returns the earlier
// link, and the new account accepting instead makes its own link.
func TestOfferMoveOneEditionTakeBackRestore(t *testing.T) {
	c := giveCast(t)
	r := c.claim(t, c.b, 2, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.bob.Fingerprint(), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	pinAdvert(t, c.o, c.alice)
	if err := c.o.ChronicleOfferMove("g1", 2, mustID(t).Fingerprint()); !errors.Is(err, errOfferNoMember) {
		t.Fatalf("moved to a stranger: %v", err)
	}
	if err := c.o.ChronicleOfferMove("g1", 2, c.alice.Fingerprint()); err != nil {
		t.Fatal(err)
	}
	v := c.o.guildLinkView("g1")
	if _, linked := v.Links[2]; linked {
		t.Fatal("the move left the old link")
	}
	if ov := ownerOffer(t, c.o, 2); ov == nil || ov.State != offerStateOffered || ov.Member != c.alice.Fingerprint() {
		t.Fatalf("the move did not offer the name to Alice: %+v", ov)
	}
	if rm := opsOf(c.o, "link_remove"); len(rm) != 1 {
		t.Fatalf("link_remove lines: %d", len(rm))
	}
	if err := c.o.ChronicleOfferRestore("g1", 2); err == nil {
		t.Fatal("restored over a standing offer")
	}
	if err := c.o.ChronicleOfferTakeBack("g1", 2); err != nil {
		t.Fatal(err)
	}
	if ov := ownerOffer(t, c.o, 2); ov == nil || !ov.Restorable {
		t.Fatalf("the sheet does not offer Restore: %+v", ov)
	}
	if err := c.o.ChronicleOfferRestore("g1", 2); err != nil {
		t.Fatal(err)
	}
	c.spread(t)
	if l, ok := c.a.guildLinkView("g1").Links[2]; !ok || l.KeyFpr != c.bob.Fingerprint() {
		t.Fatal("restore did not return the earlier link")
	}
	if err := c.o.ChronicleOfferRestore("g1", 2); err == nil {
		t.Fatal("restored twice")
	}
}

// One edition: count the seqs a move takes.
func TestOfferMoveIsOneEdition(t *testing.T) {
	c := giveCast(t)
	r := c.claim(t, c.b, 2, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.bob.Fingerprint(), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	pinAdvert(t, c.o, c.alice)
	before := c.o.guildLinkView("g1").Table.Seq
	if err := c.o.ChronicleOfferMove("g1", 2, c.alice.Fingerprint()); err != nil {
		t.Fatal(err)
	}
	after := c.o.guildLinkView("g1")
	if after.Table.Seq != before+1 {
		t.Fatalf("a move took %d editions", after.Table.Seq-before)
	}
	if _, linked := after.Links[2]; linked {
		t.Fatal("the edition kept the old link")
	}
	if _, ok := after.Reg.offer(after.pid(2)); !ok {
		t.Fatal("the edition carries no offer")
	}
	// Alice accepts: her link, and Bob's gone for good from this name.
	c.spread(t)
	res, err := c.a.ChronicleOfferAccept("g1", after.pid(2))
	if err != nil {
		t.Fatal(err)
	}
	c.o.ingestLinkClaim("g1", claimRaw(t, c.a, res.ClaimID))
	eventually(t, "the fold", func() bool { l, ok := c.o.guildLinkView("g1").Links[2]; return ok && l.KeyFpr == c.alice.Fingerprint() })
}

// Give to… someone not here: the name is held, the invite confers no role
// (confirmed or not), and a forwarded link carries no name without the
// four digits read back to the owner.
func TestOfferInviteNoRoleAndDigits(t *testing.T) {
	c, lg := newRolesCast(t)
	line, err := c.o.ChronicleOfferInvite("g1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if r := c.row(t, line.IID); !r.NoRoles || len(r.Roles) != 0 || r.Delivery != pinvDeliveryHand {
		t.Fatalf("the invite row: noRoles %v roles %v delivery %q", r.NoRoles, r.Roles, r.Delivery)
	}
	c.spread(t)
	if _, err := c.a.ChronicleLinkClaim("g1", c.chronID(), 0, ""); !errors.Is(err, errClaimHeld) {
		t.Fatalf("another member could ask for a name given by invite: %v", err)
	}
	b, refusal := c.join(seedOf(t, line.URL), c.carol, "carol-peer")
	if refusal != "" {
		t.Fatalf("join: %s", refusal)
	}
	if len(b.Roles) != 0 {
		t.Fatalf("the joiner's card promises roles: %+v", b.Roles)
	}
	c.admit(c.carol)
	if e := c.accept(c.carol, b); e != "" {
		t.Fatalf("accept: %s", e)
	}
	_ = c.o.InvitesReconcile("g1")
	c.spread(t)
	if l, ok := c.a.guildLinkView("g1").Links[0]; ok && !l.Unconfirmed {
		t.Fatal("the name was drawn before the digits were read back")
	}
	if err := c.o.InvitesConfirmCode("g1", line.IID, c.carol.Fingerprint(), b.SAS); err != nil {
		t.Fatal(err)
	}
	_ = c.o.InvitesReconcile("g1")
	if ops := lg.list(); len(ops) != 0 {
		t.Fatalf("a link given by invite gave roles: %v", ops)
	}
	pv, _ := c.o.ChroniclePeople("g1")
	if inv := pv.Names[0].Invite; inv == nil || len(inv.Waiting) != 0 || len(inv.Granted) != 0 {
		t.Fatalf("People lists roles for a link given by invite: %+v", inv)
	}
	c.spread(t)
	if l, ok := c.a.guildLinkView("g1").Links[0]; !ok || l.KeyFpr != c.carol.Fingerprint() || l.Unconfirmed {
		t.Fatal("the confirmed link is not drawn")
	}
	// A re-issue stays without roles.
	nl, err := c.o.InvitesNewLink("g1", 0, true)
	if err == nil && !c.row(t, nl.IID).NoRoles {
		t.Fatal("a re-issued link given by invite brought roles back")
	}
}

// Review 5-10 and 5-7: a second Give on a name with an offer out is refused,
// and once the new account holds a moved name, the earlier link cannot be
// put back over it.
func TestOfferGiveExclusiveAndRestoreAfterAccept(t *testing.T) {
	c := giveCast(t)
	pinAdvert(t, c.o, c.alice)
	pinAdvert(t, c.o, c.bob)
	if _, err := c.o.ChronicleOfferGive("g1", 1, c.alice.Fingerprint()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.o.ChronicleOfferGive("g1", 1, c.bob.Fingerprint()); !errors.Is(err, errOfferOut) {
		t.Fatalf("a second offer replaced the first: %v", err)
	}
	r := c.claim(t, c.b, 2, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.bob.Fingerprint(), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := c.o.ChronicleOfferMove("g1", 2, c.alice.Fingerprint()); err != nil {
		t.Fatal(err)
	}
	c.spread(t)
	pid2 := c.o.guildLinkView("g1").pid(2)
	res, err := c.a.ChronicleOfferAccept("g1", pid2)
	if err != nil {
		t.Fatal(err)
	}
	c.o.ingestLinkClaim("g1", claimRaw(t, c.a, res.ClaimID))
	eventually(t, "the fold", func() bool { l, ok := c.o.guildLinkView("g1").Links[2]; return ok && l.KeyFpr == c.alice.Fingerprint() })
	if err := c.o.ChronicleLinkRemove("g1", 2); err != nil {
		t.Fatal(err)
	}
	if err := c.o.ChronicleOfferRestore("g1", 2); err == nil {
		t.Fatal("the earlier holder was put back after the name went to someone else")
	}
}
