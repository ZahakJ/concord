package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
)

// The adversarial double-claim matrix for personal invites, and each rule
// of PERSONAL-INVITES 8.3 end to end: what every client shows after the
// owner's table, the members' unlinks and the events have all arrived.

// everyone reports what the owner's, Alice's and Bob's clients see for an
// author: the linked key's fingerprint, "conflict", or "".
func (c *pinvCast) everyone(t *testing.T, author int) string {
	t.Helper()
	c.spread(t)
	seen := ""
	for i, s := range []*Service{c.o, c.a, c.b} {
		v := s.guildLinkView("g1")
		got := ""
		if v.Conflicts[author] {
			got = "conflict"
		} else if l, ok := v.Links[author]; ok {
			got = l.KeyFpr
		}
		if i > 0 && got != seen {
			t.Fatalf("clients disagree on author %d: %q and %q", author, seen, got)
		}
		seen = got
	}
	return seen
}

// redeemAccept redeems an invite for who and consents.
func (c *pinvCast) redeemAccept(t *testing.T, seed []byte, who *identity.Identity) *personalBlock {
	t.Helper()
	b, r := c.join(seed, who, who.Fingerprint())
	if r != "" {
		t.Fatalf("redeem: %s", r)
	}
	c.admit(c.carol, c.dave)
	if r := c.accept(who, b); r != "" {
		t.Fatalf("accept: %s", r)
	}
	return b
}

// 1. One account claiming two personas.
func TestPinvMatrixOneAccountTwoPersonas(t *testing.T) {
	c := newPinvCast(t)
	// Two Discord accounts that are both Carol's (alts): one key, two
	// personas, both linked (rule 5).
	s1, _ := c.mint(t, "100")
	s2, _ := c.mint(t, "101")
	c.redeemAccept(t, s1, c.carol)
	c.redeemAccept(t, s2, c.carol)
	if c.everyone(t, 0) != c.carol.Fingerprint() || c.everyone(t, 1) != c.carol.Fingerprint() {
		t.Fatal("one key on two Discord accounts must link both")
	}

	// One Discord account on two personas: the owner's table puts Discord
	// id 100 on ada and on grace, each entry with a real consent. A Discord
	// account has at most one link, so both personas show unlinked.
	d := newPinvCast(t)
	sa, _ := d.mint(t, "100")
	ba := d.redeemAccept(t, sa, d.carol)
	accGrace := acceptFor(d.carol, &personalBlock{IID: ba.IID, DiscordServer: "900", DiscordUser: "100", DiscordName: "ada",
		Portrait: hexPortrait(d, 1)}, d.authorName(1))
	if err := d.o.publishNextTable("g1", func(tb *linkTable, _ chronicleManifest) error {
		tb.Links = append(tb.Links, linkEntry{Author: 1, Discord: "ada", DiscordID: "100", Key: d.carol.PublicKey(),
			Evidence: []linkEvidence{{Kind: evInvite, ID: ba.IID, IID: ba.IID, Accept: accGrace, At: time.Now().Unix()}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if d.everyone(t, 0) != "conflict" || d.everyone(t, 1) != "conflict" {
		t.Fatal("one Discord account on two personas must leave both unlinked")
	}
}

func hexPortrait(c *pinvCast, author int) string {
	m, _, _ := c.o.guildChronicle("g1")
	ph := portraitHash(m.Authors[author].Avatar)
	return fmt.Sprintf("%x", ph[:])
}

func (c *pinvCast) authorName(author int) string {
	m, _, _ := c.o.guildChronicle("g1")
	return m.Authors[author].Name
}

// 2. Two accounts claiming one persona.
func TestPinvMatrixTwoAccountsOnePersona(t *testing.T) {
	c := newPinvCast(t)
	// A hand link on ada stands first: here the owner's own, linked to
	// himself.
	res := c.claim(t, c.o, 0, "ada")
	if err := c.o.ChronicleLinkConfirm("g1", c.owner.Fingerprint(), res.ClaimID, basisSelf, "", ""); err != nil {
		t.Fatal(err)
	}
	if c.everyone(t, 0) != c.owner.Fingerprint() {
		t.Fatal("the hand link did not stand")
	}
	// Then Carol redeems ada's invite and consents. Two keys, one persona:
	// unlinked until the owner decides (rule 2). No latest wins.
	seed, iid := c.mint(t, "100")
	c.redeemAccept(t, seed, c.carol)
	if got := c.everyone(t, 0); got != "conflict" {
		t.Fatalf("two keys on ada: %q", got)
	}
	st, _ := c.o.InvitesStatus("g1")
	if len(st) == 0 || !st[0].Conflict {
		t.Fatalf("the owner's status does not show the conflict: %+v", st)
	}
	// The owner decides: he unlinks the invite, and the hand link stands.
	if _, err := c.o.InvitesRevoke("g1", iid, false); err != nil {
		t.Fatal(err)
	}
	if c.everyone(t, 0) != c.owner.Fingerprint() {
		t.Fatal("after the owner's unlink of the invite the other link must stand")
	}
	// And the invite is dead: Carol cannot come back on it.
	if _, r := c.join(seed, c.carol, "p"); r != pinvRefuseCancelled {
		t.Fatalf("an unlinked invite redeemed again: %q", r)
	}
}

// 3. A claim racing an invite.
func TestPinvMatrixClaimRacingInvite(t *testing.T) {
	c := newPinvCast(t)
	// Bob claims ada in Concord; before the owner looks, Carol redeems ada's
	// invite and consents.
	claim := c.claim(t, c.b, 0, "ada")
	seed, _ := c.mint(t, "100")
	c.redeemAccept(t, seed, c.carol)
	if c.everyone(t, 0) != c.carol.Fingerprint() {
		t.Fatal("the invite's link did not stand")
	}
	// The owner's Confirm on Bob's claim is refused: the persona has a link.
	if err := c.o.ChronicleLinkConfirm("g1", c.bob.Fingerprint(), claim.ClaimID, basisWord, "", ""); err == nil {
		t.Fatal("a claim was confirmed over an invite's link")
	}

	// Raced for real: the owner confirming a claim while an invite's consent
	// arrives. Whatever the order, never two keys linked and never a silent
	// winner over a link that was there first. Every round starts a cast of
	// its own, two seconds under the race detector unloaded and far more
	// beside the rest of the package: a round count past what finds the race
	// is what pushed the full -race run past its hour.
	rounds := 16
	if testing.Short() {
		rounds = 6
	}
	for i := 0; i < rounds; i++ {
		d := newPinvCast(t)
		cl := d.claim(t, d.b, 0, "ada")
		sd, _ := d.mint(t, "100")
		b, r := d.join(sd, d.carol, "p")
		if r != "" {
			t.Fatal(r)
		}
		d.admit(d.carol)
		var wg sync.WaitGroup
		var confirmErr error
		var acceptErr string
		wg.Add(2)
		go func() {
			defer wg.Done()
			confirmErr = d.o.ChronicleLinkConfirm("g1", d.bob.Fingerprint(), cl.ClaimID, basisWord, "", "")
		}()
		go func() { defer wg.Done(); acceptErr = d.accept(d.carol, b) }()
		wg.Wait()
		got := d.everyone(t, 0)
		switch {
		case confirmErr == nil && acceptErr == "":
			// Both landed: the claim first, then the consent made a conflict.
			if got != "conflict" {
				t.Fatalf("round %d: both landed and %q is linked", i, got)
			}
		case confirmErr != nil && acceptErr == "":
			if got != d.carol.Fingerprint() {
				t.Fatalf("round %d: only the invite landed, %q linked", i, got)
			}
		default:
			t.Fatalf("round %d: confirm %v, accept %q", i, confirmErr, acceptErr)
		}
	}
}

// 4. A re-issued invite racing the old one.
func TestPinvMatrixReissueRacesTheOld(t *testing.T) {
	c := newPinvCast(t)
	// Still out: the re-issue cancels it.
	oldSeed, oldIID := c.mint(t, "100")
	line, err := c.o.InvitesReissue("g1", "100", false, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, r := c.join(oldSeed, c.carol, "p"); r != pinvRefuseCancelled {
		t.Fatalf("the superseded invite: %q", r)
	}
	if c.row(t, oldIID).SupersededBy != line.IID {
		t.Fatal("the old row does not name its successor")
	}
	// Redeemed and linked: the old link stands until the new one is
	// accepted, and then the same edition replaces it (rule 4).
	c.redeemAccept(t, seedOf(t, line.URL), c.carol)
	line2, err := c.o.InvitesReissue("g1", "100", false, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if c.everyone(t, 0) != c.carol.Fingerprint() {
		t.Fatal("the old link went before the new invite was accepted")
	}
	c.redeemAccept(t, seedOf(t, line2.URL), c.dave)
	if c.everyone(t, 0) != c.dave.Fingerprint() {
		t.Fatal("the re-issued invite's link did not replace the superseded one")
	}
	// Unlink and re-issue: the old link goes at once.
	line3, err := c.o.InvitesReissue("g1", "100", true, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if c.everyone(t, 0) != "" {
		t.Fatal("Unlink and re-issue left the old link")
	}
	_ = line3

	// Raced: the old invite redeemed while the owner revokes it (the first
	// half of a re-issue). One of the two wins outright every time.
	for i := 0; i < 300; i++ {
		seed, iid := c.mintFresh(t, i)
		var wg sync.WaitGroup
		var joinRefusal string
		var revErr error
		wg.Add(2)
		go func() { defer wg.Done(); _, joinRefusal = c.join(seed, c.carol, "p") }()
		go func() { defer wg.Done(); _, revErr = c.o.InvitesRevoke("g1", iid, false) }()
		wg.Wait()
		row := c.row(t, iid)
		if revErr != nil {
			t.Fatalf("round %d: revoke: %v", i, revErr)
		}
		switch joinRefusal {
		case "":
			// Redeemed first: the revoke became the owner's unlink.
			if row.State != pinvRedeemed || row.UnlinkedBy != "owner" {
				t.Fatalf("round %d: redeemed then revoked, row %+v", i, row)
			}
		case pinvRefuseCancelled:
			if row.State != pinvRevoked || row.RedeemedBy != nil {
				t.Fatalf("round %d: revoked first, row %+v", i, row)
			}
		default:
			t.Fatalf("round %d: %q", i, joinRefusal)
		}
		if _, r := c.join(seed, c.carol, "p"); r != pinvRefuseCancelled {
			t.Fatalf("round %d: the dead invite answered %q", i, r)
		}
	}
}

// 5. One invite redeemed twice.
func TestPinvMatrixRedeemedTwice(t *testing.T) {
	c := newPinvCast(t)
	seed, iid := c.mint(t, "100")
	c.redeemAccept(t, seed, c.carol)
	if _, r := c.join(seed, c.carol, "p"); r != "" {
		t.Fatalf("the same key again: %q", r)
	}
	if _, r := c.join(seed, c.dave, "q"); r != pinvRefuseUsed {
		t.Fatalf("another key: %q", r)
	}
	// A second consent from the other key is refused too.
	if r := c.o.handlePersonalAccept("g1", inviteRequest{GuildID: "g1", Credential: c.dave.PublicKey(),
		Personal: &personalRequest{IID: iid, Accept: make([]byte, 64)}}, true); r.Error == "" {
		t.Fatal("a key that did not redeem consented")
	}
	if c.everyone(t, 0) != c.carol.Fingerprint() {
		t.Fatal("the link moved")
	}
}

// 6. A forwarded or leaked link.
func TestPinvMatrixLeakedLink(t *testing.T) {
	c := newPinvCast(t)
	seed, iid := c.mint(t, "100")
	// Dave opens Carol's link first and takes the persona.
	c.redeemAccept(t, seed, c.dave)
	if c.everyone(t, 0) != c.dave.Fingerprint() {
		t.Fatal("setup")
	}
	for _, s := range []*Service{c.o, c.a, c.b} {
		if l := s.guildLinkView("g1").Links[0]; !l.Unconfirmed {
			t.Fatal("a thief's link was not marked unconfirmed for everyone")
		}
	}
	// Carol's own attempt is "already used".
	if _, r := c.join(seed, c.carol, "p"); r != pinvRefuseUsed {
		t.Fatalf("the real member was told %q", r)
	}
	// Silence never confirms.
	if l := c.o.guildLinkView("g1").Links[0]; !l.Unconfirmed {
		t.Fatal("the link confirmed itself")
	}
	// Carol presses Not me: the persona goes, and Dave, first seated by this
	// invite and unconfirmed, is put out (R2).
	out, err := c.event(InviteEvent{Event: "dispute", IID: iid, DiscordUser: "100", Key: pinvKeyHash(c.dave.PublicKey())})
	if err != nil || !strings.Contains(out, "removed") {
		t.Fatalf("Not me: %q %v", out, err)
	}
	if len(c.kicked) != 1 || c.kicked[0] != c.dave.Fingerprint() {
		t.Fatalf("kicked %v", c.kicked)
	}
	if c.everyone(t, 0) != "" {
		t.Fatal("Not me left the link")
	}
	if _, r := c.join(seed, c.dave, "q"); r != pinvRefuseCancelled {
		t.Fatalf("the thief came back on the dead invite: %q", r)
	}
	// The owner re-issues; Carol joins and confirms.
	line, err := c.o.InvitesReissue("g1", "100", false, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	c.redeemAccept(t, seedOf(t, line.URL), c.carol)
	if _, err := c.event(InviteEvent{Event: "confirm", IID: line.IID, DiscordUser: "100", Key: pinvKeyHash(c.carol.PublicKey())}); err != nil {
		t.Fatal(err)
	}
	if c.everyone(t, 0) != c.carol.Fingerprint() || c.o.guildLinkView("g1").Links[0].Unconfirmed {
		t.Fatal("the re-issued, confirmed link")
	}

	// Not me on a bind (an account that was a member before the invite)
	// unlinks and never removes.
	d := newPinvCast(t)
	sd, id := d.mint(t, "100")
	resp := d.o.handlePersonalBind("g1", d.req(sd, d.alice, pinvModeBind), "alice", true)
	if resp.Error != "" {
		t.Fatal(resp.Error)
	}
	if r := d.accept(d.alice, resp.Personal); r != "" {
		t.Fatal(r)
	}
	if out, err := d.event(InviteEvent{Event: "dispute", IID: id, DiscordUser: "100", Key: pinvKeyHash(d.alice.PublicKey())}); err != nil || strings.Contains(out, "removed") {
		t.Fatalf("Not me on a bind: %q %v", out, err)
	}
	if len(d.kicked) != 0 || d.everyone(t, 0) != "" {
		t.Fatal("Not me on a bind must unlink and not remove")
	}
}

// 7. An expired or revoked link.
func TestPinvMatrixExpiredOrRevoked(t *testing.T) {
	c := newPinvCast(t)
	seed, iid := c.mint(t, "100")
	if _, err := c.o.InvitesRevoke("g1", "100", false); err != nil {
		t.Fatal(err)
	}
	if _, r := c.join(seed, c.carol, "p"); r != pinvRefuseCancelled {
		t.Fatalf("a revoked invite: %q", r)
	}
	if _, err := c.o.InvitesRevoke("g1", iid, false); err == nil {
		t.Fatal("revoked twice")
	}
	// Declined in Discord: the same as revoked, and said so.
	seed2, iid2 := c.mint(t, "101")
	if _, err := c.event(InviteEvent{Event: "decline", IID: iid2, DiscordUser: "101"}); err != nil {
		t.Fatal(err)
	}
	if _, r := c.join(seed2, c.carol, "p"); r != pinvRefuseCancelled {
		t.Fatalf("a declined invite: %q", r)
	}
	// Revoking a redeemed, linked invite is the owner's unlink; with remove
	// the account goes too.
	c2 := newPinvCast(t)
	s3, iid3 := c2.mint(t, "100")
	c2.redeemAccept(t, s3, c2.carol)
	st, err := c2.o.InvitesRevoke("g1", iid3, true)
	if err != nil || st.Status != "unlinked" || !st.Removed {
		t.Fatalf("revoke a link: %+v %v", st, err)
	}
	if c2.everyone(t, 0) != "" || len(c2.kicked) != 1 {
		t.Fatal("the owner's unlink")
	}
	if _, r := c2.join(s3, c2.carol, "p"); r != pinvRefuseCancelled {
		t.Fatalf("an unlinked invite by its own key: %q", r)
	}
}

// Rule 6: Not me withdraws the invite's evidence and leaves a claim's.
func TestPinvRuleDisputeKeepsHandEvidence(t *testing.T) {
	c := newPinvCast(t)
	// Alice's hand claim on ada, confirmed on her word; then she redeems
	// ada's invite on the same key and consents: one entry, two pieces.
	res := c.claim(t, c.a, 0, "ada")
	if err := c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), res.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	seed, iid := c.mint(t, "100")
	resp := c.o.handlePersonalBind("g1", c.req(seed, c.alice, pinvModeBind), "alice", true)
	if resp.Error != "" {
		t.Fatal(resp.Error)
	}
	if r := c.accept(c.alice, resp.Personal); r != "" {
		t.Fatal(r)
	}
	if l := c.o.guildLinkView("g1").Links[0]; len(l.Living) != 2 || l.Unconfirmed {
		t.Fatalf("one entry, both pieces, confirmed by the hand piece: %+v", l)
	}
	if _, err := c.event(InviteEvent{Event: "dispute", IID: iid, DiscordUser: "100", Key: pinvKeyHash(c.alice.PublicKey())}); err != nil {
		t.Fatal(err)
	}
	if c.everyone(t, 0) != c.alice.Fingerprint() {
		t.Fatal("Not me took the hand evidence with it")
	}
	if l := c.o.guildLinkView("g1").Links[0]; len(l.Living) != 1 || l.Evidence.Kind != evHand {
		t.Fatalf("after Not me: %+v", l)
	}
}

// Rule 7: a member's unlink is permanent, whatever the owner signs later.
func TestPinvRuleMemberUnlinkIsPermanent(t *testing.T) {
	c := newPinvCast(t)
	seed, iid := c.mint(t, "100")
	b, r := c.join(seed, c.alice, "alice")
	if r != "" {
		t.Fatal(r)
	}
	if r := c.accept(c.alice, b); r != "" {
		t.Fatal(r)
	}
	if c.everyone(t, 0) != c.alice.Fingerprint() {
		t.Fatal("setup")
	}
	held, _, _ := c.o.store.LinkTable("g1")
	oldEntry := c.o.guildLinkView("g1").Links[0].Entry
	// Alice leaves the persona on her own client.
	if err := c.a.ChronicleLinkWithdraw("g1", iid); err != nil {
		t.Fatal(err)
	}
	for _, u := range unlinkRaws(t, c.a) {
		c.o.ingestLinkUnlink("g1", u)
	}
	if c.everyone(t, 0) != "" {
		t.Fatal("the member's unlink did not end the link")
	}
	if row := c.row(t, iid); row.UnlinkedBy != "member" {
		t.Fatalf("the owner's registry did not hear the member: %+v", row)
	}
	// The owner publishes the old consent again, in a newer edition.
	if err := c.o.publishNextTable("g1", func(tb *linkTable, _ chronicleManifest) error {
		tb.Links = append(tb.Links, oldEntry)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if row, _, _ := c.o.store.LinkTable("g1"); row.Seq <= held.Seq {
		t.Fatal("setup: no newer edition")
	}
	if c.everyone(t, 0) != "" {
		t.Fatal("a withdrawn consent came back in a later edition")
	}
	// And the invite cannot be redeemed into a new consent either.
	if _, r := c.join(seed, c.alice, "alice"); r != pinvRefuseCancelled {
		t.Fatalf("a withdrawn invite by its own key: %q", r)
	}
	// A member who joins later and gets only the newest table still honours
	// the unlink once the unlink set reaches them.
	late := linkSvc(t, c.mallory, c.owner, c.archive, c.owner, c.alice, c.bob, c.mallory)
	late.ingestLinkTable("g1", tableRaw(t, c.o))
	for _, u := range unlinkRaws(t, c.o) {
		late.ingestLinkUnlink("g1", u)
	}
	if _, ok := late.guildLinkView("g1").Links[0]; ok {
		t.Fatal("a later member honoured a withdrawn consent")
	}
}

// Rule 8 and the unconfirmed mark on the card view: the owner's unlink needs
// nothing from anyone, and an invite's link says what it rests on.
func TestPinvRuleOwnerUnlinkAndTheView(t *testing.T) {
	c := newPinvCast(t)
	seed, iid := c.mint(t, "100")
	c.redeemAccept(t, seed, c.carol)
	c.spread(t)
	views, _ := c.a.ChronicleLinks("g1")
	if len(views) != 1 || views[0].Basis != evInvite || views[0].Kind != evInvite || !views[0].Unconfirmed || views[0].Evidence != iid {
		t.Fatalf("Alice's view of the link: %+v", views)
	}
	if err := c.o.InvitesConfirm("g1", iid); err != nil {
		t.Fatal(err)
	}
	c.spread(t)
	views, _ = c.a.ChronicleLinks("g1")
	if views[0].Unconfirmed || views[0].ConfirmedBy != "owner" {
		t.Fatalf("confirmed by hand: %+v", views[0])
	}
	if _, err := c.o.InvitesRevoke("g1", "100", false); err != nil {
		t.Fatal(err)
	}
	if c.everyone(t, 0) != "" {
		t.Fatal("the owner's unlink")
	}
}

// Leave this persona ends the link, whatever it rests on (Fable review,
// 0.69.19). An entry with a confirmed hand piece and a consented invite
// piece stayed drawn on the second when the card withdrew only the first.
// One call now signs the member's own unlink for every living piece.
func TestPinvLeaveWithdrawsEveryLivingPiece(t *testing.T) {
	c := newPinvCast(t)
	res := c.claim(t, c.a, 0, "ada")
	if err := c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), res.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	seed, iid := c.mint(t, "100")
	resp := c.o.handlePersonalBind("g1", c.req(seed, c.alice, pinvModeBind), "alice", true)
	if resp.Error != "" {
		t.Fatal(resp.Error)
	}
	if r := c.accept(c.alice, resp.Personal); r != "" {
		t.Fatal(r)
	}
	if c.everyone(t, 0) != c.alice.Fingerprint() {
		t.Fatal("setup: not linked")
	}
	if l := c.a.guildLinkView("g1").Links[0]; len(l.Living) != 2 {
		t.Fatalf("setup: two living pieces on Alice's client: %+v", l.Living)
	}
	// Bob cannot leave for her.
	if err := c.b.ChronicleLinkWithdraw("g1", res.ClaimID); err == nil {
		t.Fatal("another member withdrew Alice's evidence")
	}
	// Alice leaves from the piece the card showed: the hand claim.
	if err := c.a.ChronicleLinkWithdraw("g1", res.ClaimID); err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, raw := range unlinkRaws(t, c.a) {
		var u linkUnlink
		if err := json.Unmarshal(raw, &u); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(u.Key, c.alice.PublicKey()) || !identity.Verify(u.Key, u.signingBytes(), u.Sig) {
			t.Fatalf("an unlink not signed by Alice: %+v", u)
		}
		kinds[u.Kind] = u.Evidence
		c.o.ingestLinkUnlink("g1", raw)
	}
	if kinds[evHand] != res.ClaimID || kinds[evInvite] != iid {
		t.Fatalf("both pieces withdrawn by her own unlink: %v", kinds)
	}
	if got := c.everyone(t, 0); got != "" {
		t.Fatalf("the persona is still drawn after Leave: %q", got)
	}
	// Again is a no-op, not an error.
	if err := c.a.ChronicleLinkWithdraw("g1", res.ClaimID); err != nil {
		t.Fatalf("a second leave: %v", err)
	}
}
