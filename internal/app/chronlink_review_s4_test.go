package app

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
)

// The security review of slice 4 (the register and People): one test per
// finding, numbered as the review numbers them.

// legacyPiece is hand evidence on a v1 consent with no pid, signed by as for
// author, as every link made before 0.69.22 rests on.
func legacyPiece(t *testing.T, s *Service, as *identity.Identity, author int, at int64) linkEvidence {
	t.Helper()
	m, _, _ := s.linkChronicle("g1")
	a := m.Authors[author]
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	ev := linkEvidence{Kind: evHand, ID: hex.EncodeToString(id), At: at, Confirmed: at, ConfirmedBy: "owner", Basis: basisWord}
	ev.Accept = as.Sign(claimSigningBytes("g1", a.Name, portraitHash(a.Avatar), id, as.PublicKey(), "", at))
	return ev
}

// 1. A link resting on an invite nobody has confirmed (a stolen invite link,
// say) is not confirmed by its holder's re-consent: the member's client does
// not offer or sign it, and the owner's device folds nothing into it.
func TestReviewS4StolenInvitePlusReconsentStaysUnconfirmed(t *testing.T) {
	c := custodyCast(t)
	m, _, _ := c.o.linkChronicle("g1")
	a := m.Authors[1]
	iid := make([]byte, 16)
	_, _ = rand.Read(iid)
	now := time.Now().Unix()
	inv := linkEvidence{Kind: evInvite, IID: hex.EncodeToString(iid), At: now}
	inv.Accept = c.mallory.Sign(acceptSigningBytes("g1", "1000", "333", "grace", a.Name, portraitHash(a.Avatar), iid, c.mallory.PublicKey()))
	raw := c.hostile(t, func(n *linkTable) {
		n.DiscordServer = "1000"
		n.Links = append(n.Links, linkEntry{Author: 1, Discord: "grace", DiscordID: "333", Key: c.mallory.PublicKey(), Evidence: []linkEvidence{inv}})
	})
	mal := linkSvc(t, c.mallory, c.owner, c.archive, c.owner, c.alice, c.bob, c.mallory)
	for _, s := range []*Service{c.o, mal} {
		if !s.ingestLinkTable("g1", raw) {
			t.Fatal("the edition was not taken")
		}
	}
	l, ok := mal.guildLinkView("g1").Links[1]
	if !ok || !l.Unconfirmed {
		t.Fatalf("the cast is not an unconfirmed invite link: %+v", l)
	}
	if lv := mal.linkViewFor("g1", m, mal.guildLinkView("g1"), l); lv.Unbound {
		t.Fatal("an unconfirmed link is offered Let everyone check this link")
	}
	if err := mal.ChronicleLinkReconsent("g1", 1); err == nil {
		t.Fatal("the holder of an unconfirmed invite signed a re-consent")
	}
	// A re-consent signed by hand all the same reaches the owner as an
	// ordinary request, and nothing folds it in.
	craw, cl := forgeClaim(t, c, c.mallory, 1)
	if !c.o.ingestLinkClaim("g1", craw) {
		t.Fatal("the owner did not store the request")
	}
	if c.o.isReconsent(c.o.guildLinkView("g1"), cl) {
		t.Fatal("a request on an unconfirmed link reads as a re-consent")
	}
	c.o.foldReconsents("g1")
	time.Sleep(50 * time.Millisecond)
	if l := c.o.guildLinkView("g1").Links[1]; !l.Unconfirmed || len(l.Living) != 1 {
		t.Fatalf("the link was confirmed: %+v", l)
	}
	q, _ := c.o.ChronicleLinkQueue("g1")
	if len(q) != 1 || q[0].Member != c.mallory.Fingerprint() {
		t.Fatalf("the request is not the owner's to answer: %+v", q)
	}
}

// 2. Declined-list flooding: an account with its share of fresh declines is
// refused without another; the owner's device queues few strays per account
// and never past the room kept for the owner's own acts; the owner's
// Decline, Pick and Hold work on a full list.
func TestReviewS4DeclinedListCannotBeFlooded(t *testing.T) {
	old := strayDelay.get()
	strayDelay.set(0)
	t.Cleanup(func() { strayDelay.set(old) })
	c := custodyCast(t)
	if err := c.o.ChronicleCustodyHold("g1", []int{1}); err != nil {
		t.Fatal(err)
	}
	// Eight strays from Mallory, one at a time: each declined.
	for i := 0; i < maxLinkDeclinesPerAccount; i++ {
		raw, cl := forgeClaim(t, c, c.mallory, 1)
		c.o.ingestLinkClaim("g1", raw)
		eventually(t, "the decline", func() bool { return c.o.guildLinkView("g1").Declined[c.mallory.Fingerprint()+"|"+cl.ID] })
	}
	before, _ := decodeLinkTable(tableRaw(t, c.o))
	raw, cl := forgeClaim(t, c, c.mallory, 1)
	if c.o.ingestLinkClaim("g1", raw) {
		t.Fatal("stored")
	}
	time.Sleep(100 * time.Millisecond)
	after, _ := decodeLinkTable(tableRaw(t, c.o))
	if after.Seq != before.Seq || c.o.guildLinkView("g1").Declined[c.mallory.Fingerprint()+"|"+cl.ID] {
		t.Fatal("an account past its share of declines got another")
	}
	// The queue holds at most a few per account.
	d := linkDecline{Member: c.bob.Fingerprint()}
	c.o.custody.mu.Lock()
	c.o.custody.busy["g1"] = true // nothing flushes while the queue is looked at
	c.o.custody.mu.Unlock()
	for i := 0; i < 10; i++ {
		raw, _ := forgeClaim(t, c, c.bob, 1)
		c.o.ingestLinkClaim("g1", raw)
	}
	c.o.custody.mu.Lock()
	queued := 0
	for _, q := range c.o.custody.strays["g1"] {
		if q.Member == d.Member {
			queued++
		}
	}
	delete(c.o.custody.strays, "g1")
	c.o.custody.busy["g1"] = false
	c.o.custody.mu.Unlock()
	if queued > maxStraysPerAccount {
		t.Fatalf("%d strays queued for one account", queued)
	}
	// Strays never take the room kept for the owner.
	now := time.Now().Unix()
	full := c.hostile(t, func(n *linkTable) {
		n.Declined = nil
		for i := 0; i < maxLinkDeclined-declineReserve; i++ {
			n.Declined = append(n.Declined, linkDecline{Member: c.mallory.Fingerprint(), ID: fmt.Sprintf("%032x", i+1), At: now - 100})
		}
	})
	if !c.o.ingestLinkTable("g1", full) {
		t.Fatal("not taken")
	}
	batch := map[string]linkDecline{}
	for i := 0; i < 3; i++ {
		dd := linkDecline{Member: c.alice.Fingerprint(), ID: fmt.Sprintf("%032x", 900+i), At: now}
		batch[dd.key()] = dd
	}
	if err := c.o.declineStrays("g1", batch); !errors.Is(err, errNoEdition) {
		t.Fatalf("strays took the owner's room: %v", err)
	}
	// The owner's own Decline works on a list full to the brim.
	brim := c.hostile(t, func(n *linkTable) {
		for i := len(n.Declined); i < maxLinkDeclined; i++ {
			n.Declined = append(n.Declined, linkDecline{Member: c.mallory.Fingerprint(), ID: fmt.Sprintf("%032x", 5000+i), At: now - 50})
		}
	})
	if !c.o.ingestLinkTable("g1", brim) {
		t.Fatal("not taken")
	}
	r := c.claim(t, c.a, 2, "")
	r2 := c.claim(t, c.b, 2, "")
	if err := c.o.ChronicleLinkPick("g1", c.alice.Fingerprint(), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatalf("a pick on a full list: %v", err)
	}
	if !c.o.guildLinkView("g1").Declined[c.bob.Fingerprint()+"|"+r2.ClaimID] {
		t.Fatal("the other asker was not declined")
	}
	if err := c.o.ChronicleCustodyHold("g1", []int{0}); err != nil {
		t.Fatalf("a hold on a full list: %v", err)
	}
}

// 3. Once a bound consent lives, the member's device withdraws every
// pid-less consent of that name and portrait it ever signed, whether or not
// the table still carries it; and the owner's device never drops an
// unbound piece to make room.
func TestReviewS4OldUnboundConsentIsWithdrawnEvenWhenWithheld(t *testing.T) {
	c := newLinkCast(t)
	confirm(t, c, c.a, 1, "grace")
	oldID := c.o.guildLinkView("g1").Links[1].Evidence.ID
	saveMap(t, c.o, authorMap{Chronicle: c.chronID(), DiscordServer: "1000", Authors: []authorMapEntry{
		{Index: 0, Key: "id:111", Name: "ada"}, {Index: 1, Key: "id:333", Name: "grace"}, {Index: 2, Key: "id:222", Name: "linus"}}})
	c.o.ensureLinkIDs("g1")
	c.spread(t)
	if err := c.a.ChronicleLinkReconsent("g1", 1); err != nil {
		t.Fatal(err)
	}
	for _, r := range func() []string {
		rows, _ := c.a.store.LinkClaims("g1")
		var ids []string
		for _, x := range rows {
			ids = append(ids, x.ClaimID)
		}
		return ids
	}() {
		c.o.ingestLinkClaim("g1", claimRaw(t, c.a, r))
	}
	eventually(t, "the fold", func() bool { return pidBound(c.o.guildLinkView("g1").Links[1]) })
	// The owner withholds the old piece from the edition Alice sees.
	withheld := c.hostile(t, func(n *linkTable) {
		for i := range n.Links {
			var keep []linkEvidence
			for _, ev := range n.Links[i].Evidence {
				if ev.ID != oldID {
					keep = append(keep, ev)
				}
			}
			n.Links[i].Evidence = keep
		}
	})
	if !c.a.ingestLinkTable("g1", withheld) {
		t.Fatal("not taken")
	}
	eventually(t, "Alice to withdraw the withheld consent", func() bool {
		return c.a.store.HasLinkUnlink("g1", c.alice.Fingerprint(), evHand, oldID)
	})
	// The fold never drops a piece: an entry of four waits.
	c2 := newLinkCast(t)
	at := time.Now().Unix() - 60
	var pieces []linkEvidence
	for i := 0; i < maxLinkEvidence; i++ {
		pieces = append(pieces, legacyPiece(t, c2.o, c2.alice, 1, at+int64(i)))
	}
	saveMap(t, c2.o, authorMap{Chronicle: c2.chronID(), DiscordServer: "1000", Authors: []authorMapEntry{
		{Index: 0, Key: "id:111", Name: "ada"}, {Index: 1, Key: "id:333", Name: "grace"}, {Index: 2, Key: "id:222", Name: "linus"}}})
	c2.o.ensureLinkIDs("g1")
	four := c2.hostile(t, func(n *linkTable) {
		n.Links = []linkEntry{{Author: 1, Key: c2.alice.PublicKey(), Evidence: pieces}}
	})
	for _, s := range []*Service{c2.o, c2.a} {
		if !s.ingestLinkTable("g1", four) {
			t.Fatal("not taken")
		}
	}
	if err := c2.a.ChronicleLinkReconsent("g1", 1); err != nil {
		t.Fatal(err)
	}
	rows, _ := c2.a.store.LinkClaims("g1")
	c2.o.ingestLinkClaim("g1", rows[0].Raw)
	c2.o.foldReconsents("g1")
	time.Sleep(100 * time.Millisecond)
	if ev := c2.o.guildLinkView("g1").Links[1].Living; len(ev) != maxLinkEvidence || pidBound(c2.o.guildLinkView("g1").Links[1]) {
		t.Fatalf("the fold dropped a piece to make room: %d living", len(ev))
	}
}

// 4. An invite never links a name the register closes, and holding a name
// cancels the invites still out for it.
func TestReviewS4InvitesRespectTheRegister(t *testing.T) {
	c := custodyCast(t)
	seed := make([]byte, 32)
	_, _ = rand.Read(seed)
	k, _ := derivePinvKeys(seed)
	iid := hex.EncodeToString(k.iid[:])
	row := pinvRow{IID: iid, IPK: k.ipk, Guild: "g1", Host: "x", DiscordServer: "1000", DiscordUser: "333", DiscordName: "grace",
		AuthorKey: "id:333", MintedAt: time.Now().Unix(), ExpiresAt: time.Now().Add(time.Hour).Unix(), State: pinvIssued}
	plain, _ := json.Marshal(row)
	if ok, err := c.o.store.AddPInvite(iid, "g1", plain); !ok || err != nil {
		t.Fatal(err)
	}
	// Handed: the invite already out stays out, and may link the name it
	// is for: an invite is the owner handing a name out (re-review N2).
	if err := c.o.ChronicleCustodyMode("g1", custodyHanded); err != nil {
		t.Fatal(err)
	}
	if r, _, _ := c.o.pinvLoad(iid); r.State != pinvIssued {
		t.Fatalf("switching to handed cancelled an invite: %s", r.State)
	}
	redeemed := row
	redeemed.State, redeemed.RedeemedBy, redeemed.Author, redeemed.AuthorName = pinvRedeemed, c.alice.PublicKey(), 1, "grace"
	if err := c.o.publishInviteLink(redeemed); errors.Is(err, errClaimHeld) {
		t.Fatal("an invite was refused on a name handed out")
	}
	// Holding it by hand cancels the invites still out.
	if err := c.o.ChronicleCustodyHold("g1", []int{1}); err != nil {
		t.Fatal(err)
	}
	if r, _, _ := c.o.pinvLoad(iid); r.State != pinvRevoked {
		t.Fatalf("an invite for a held name is still %s", r.State)
	}
	// Retired: no invite links it.
	pid := c.o.guildLinkView("g1").pid(1)
	retired := c.hostile(t, func(n *linkTable) {
		n.Custody = json.RawMessage(`{"mode":"ask","entries":[{"pid":"` + pid + `","base":"retired","kind":"closed"}]}`)
	})
	if !c.o.ingestLinkTable("g1", retired) {
		t.Fatal("not taken")
	}
	if err := c.o.publishInviteLink(redeemed); !errors.Is(err, errClaimHeld) {
		t.Fatalf("an invite linked a retired name: %v", err)
	}
}

// N1. A new owner's device, before any edition of his, declines nothing:
// requests waiting on it are refused or hidden until he acts.
func TestReviewS4NewOwnerDeclinesNothing(t *testing.T) {
	old := strayDelay.get()
	strayDelay.set(0)
	t.Cleanup(func() { strayDelay.set(old) })
	c := custodyCast(t)
	raw, cl := forgeClaim(t, c, c.bob, 2)
	if !c.a.ingestLinkClaim("g1", raw) {
		t.Fatal("Alice's device did not store Bob's request")
	}
	before, _, _ := c.a.store.LinkTable("g1")
	c.a.mu.Lock()
	c.a.guilds["g1"].OwnerID = c.alice.PublicKey()
	c.a.govState = map[string]GuildState{}
	c.a.mu.Unlock()
	c.a.bumpLinkVersion()
	_ = c.a.pendingClaims("g1")
	raw2, _ := forgeClaim(t, c, c.bob, 0)
	if c.a.ingestLinkClaim("g1", raw2) {
		t.Fatal("a request was stored in the stale window")
	}
	time.Sleep(200 * time.Millisecond)
	after, _, _ := c.a.store.LinkTable("g1")
	if after.TableID != before.TableID {
		t.Fatal("the new owner's device published an edition by itself")
	}
	c.a.custody.mu.Lock()
	n := len(c.a.custody.strays["g1"])
	c.a.custody.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d requests queued for decline (Bob's %s among them)", n, cl.ID)
	}
}

// N3. fillIDs with nothing to add costs no portrait hashing.
func BenchmarkFillIDsNothingToAdd(b *testing.B) {
	owner := fixedID(b, 0x0a)
	s := peopleBenchSetup(b, owner, 2000)
	m, _, _ := s.guildChronicle("g1")
	v := s.guildLinkView("g1")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		trial := linkTable{Chronicle: v.Chronicle, IDs: append([]linkID(nil), v.Table.IDs...)}
		s.fillIDs("g1", &trial, m, nil)
	}
}

// N4. A merged register too large to name every name closes the rest.
func TestReviewS4MergeOverflowClosesTheRest(t *testing.T) {
	var a, b linkCustody
	a.Mode, b.Mode = custodyAsk, custodyAsk
	for i := 0; i < maxCustodyEntries; i++ {
		a.Entries = append(a.Entries, custodyEntry{Pid: fmt.Sprintf("%032x", i+1), Base: baseOpen})
		b.Entries = append(b.Entries, custodyEntry{Pid: fmt.Sprintf("%032x", i+1+maxCustodyEntries), Base: baseOpen})
	}
	out := mergeCustody(a, b)
	if out.Mode != custodyHanded || len(out.Entries) != maxCustodyEntries {
		t.Fatalf("mode %s, %d entries", out.Mode, len(out.Entries))
	}
	if base, _ := out.baseOf(fmt.Sprintf("%032x", 2*maxCustodyEntries)); base != baseHeld {
		t.Fatalf("a name left out reads %s", base)
	}
}

// A restore of the register that a restart interrupted runs at start.
func TestReviewS4PendingRestoreSurvivesARestart(t *testing.T) {
	c := custodyCast(t)
	if err := c.o.ChronicleCustodyHold("g1", []int{1}); err != nil {
		t.Fatal(err)
	}
	pid := c.o.guildLinkView("g1").pid(1)
	held, _ := decodeLinkTable(tableRaw(t, c.o))
	// The restore was recorded, and the device stopped before it ran.
	pending, _ := json.Marshal(lastCustody{Signer: held.Signer, Seq: held.Seq, Raw: held.Custody})
	if err := c.o.store.SetSetting(custodyRestoreSetting("g1"), string(pending)); err != nil {
		t.Fatal(err)
	}
	older := c.hostile(t, func(n *linkTable) { n.Custody = nil })
	c.o.custody.mu.Lock()
	c.o.custody.jobs = map[string]int{"restore|g1": 1} // no job starts from the ingest
	c.o.custody.mu.Unlock()
	if !c.o.ingestLinkTable("g1", older) {
		t.Fatal("not taken")
	}
	if c.o.guildLinkView("g1").Reg.Has {
		t.Fatal("the register came back before the restart")
	}
	fresh := &Service{store: c.o.store, id: c.owner, guilds: c.o.guilds, govOps: c.o.govOps, govState: c.o.govState, govHashes: c.o.govHashes}
	seat(fresh, c.owner, c.alice, c.bob, c.mallory)
	fresh.resumeCustody()
	if v := fresh.guildLinkView("g1"); !v.Reg.Has || !v.Reg.closed(pid) {
		t.Fatal("the pending restore was lost")
	}
	if raw, _ := fresh.store.GetSetting(custodyRestoreSetting("g1")); raw != "" {
		t.Fatal("the restore is still pending after it ran")
	}
}

// 5. The register and the log are compared from the data's arrival, kept
// across a restart, and on every kind of entry.
func TestReviewS4RegisterCheckFromArrival(t *testing.T) {
	old := custodyLogGrace.get()
	custodyLogGrace.set(150 * time.Millisecond)
	t.Cleanup(func() { custodyLogGrace.set(old) })
	c := custodyCast(t)
	pid2 := c.o.guildLinkView("g1").pid(2)
	silent := c.hostile(t, func(n *linkTable) {
		doc := custodyDoc(n.Custody)
		_ = doc.set(pid2, baseHeld, "", 1)
		n.Custody = doc.raw()
	})
	if !c.b.ingestLinkTable("g1", silent) || !c.o.ingestLinkTable("g1", silent) {
		t.Fatal("not taken")
	}
	eventually(t, "the first-seen time to be kept", func() bool {
		v, _ := c.b.store.GetSetting(regCheckSetting("g1"))
		return v != "" && v != "{}"
	})
	time.Sleep(200 * time.Millisecond)
	// A fresh process on the same store reports it on its first call.
	fresh := &Service{store: c.b.store, id: c.bob, guilds: c.b.guilds, govOps: c.b.govOps, govState: c.b.govState, govHashes: c.b.govHashes}
	seat(fresh, c.owner, c.alice, c.bob, c.mallory)
	if d, _ := fresh.ChronicleRegisterCheck("g1"); len(d) != 1 || d[0].Author != 2 {
		t.Fatalf("after a restart: %+v", d)
	}
	custodyLogGrace.set(0)
	pid0, pid1 := c.o.guildLinkView("g1").pid(0), c.o.guildLinkView("g1").pid(1)
	odd := c.hostile(t, func(n *linkTable) {
		n.Custody = json.RawMessage(`{"mode":"ask","entries":[` +
			`{"pid":"` + pid0 + `","base":"retired","kind":"closed"},` +
			`{"pid":"` + pid1 + `","base":"open","offer":` + validOfferJSON(t, pid1) + `},` +
			`{"pid":"` + fmt.Sprintf("%032x", 77) + `","base":"held"}]}`)
	})
	if !c.b.ingestLinkTable("g1", odd) || !c.o.ingestLinkTable("g1", odd) {
		t.Fatal("not taken")
	}
	d, _ := c.b.ChronicleRegisterCheck("g1")
	got := map[string]bool{}
	for _, x := range d {
		got[fmt.Sprintf("%d/%s", x.Author, x.Register)] = true
	}
	for _, want := range []string{"0/retired", "1/offered", "-3/held"} {
		if !got[want] {
			t.Fatalf("missing %s in %+v", want, d)
		}
	}
	var many []string
	for i := 0; i <= maxCustodyEntries; i++ {
		many = append(many, fmt.Sprintf(`{"pid":"%032x","base":"held"}`, i+1000))
	}
	bad := c.hostile(t, func(n *linkTable) {
		n.Custody = json.RawMessage(`{"mode":"ask","entries":[` + joinComma(many) + `]}`)
	})
	if !c.b.ingestLinkTable("g1", bad) {
		t.Fatal("not taken")
	}
	if d, _ := c.b.ChronicleRegisterCheck("g1"); len(d) == 0 || d[0].Author != -2 {
		t.Fatalf("a register over its count is not flagged: %+v", d)
	}
}

func joinComma(xs []string) string {
	out := ""
	for i, x := range xs {
		if i > 0 {
			out += ","
		}
		out += x
	}
	return out
}

// 6. Ids never take the room kept for links: on a history of 2,500
// authors, links, holds and a ban's hold all still publish.
func TestReviewS4SizeReserveKeepsActsPossible(t *testing.T) {
	owner := fixedID(t, 0x0a)
	s := peopleBenchSetup(t, owner, 2500, map[int]string{2499: "Deleted User"})
	v0 := s.guildLinkView("g1")
	// The reserve holds 64 offers too (chronlink_offer.go).
	if n := len(v0.Pids); n >= 2500 || n < 1500 {
		t.Fatalf("%d ids: the reserve was not kept, or too much was", n)
	}
	// 11: the deleted account, last of all, got its id first.
	if s.guildLinkView("g1").pid(2499) == "" {
		t.Fatal("a deleted account was left without an id while others got one")
	}
	var hold []int
	for i := 0; len(hold) < 400 && i < 2500; i += 5 {
		if v0.pid(i) != "" {
			hold = append(hold, i)
		}
	}
	if err := s.ChronicleCustodyHold("g1", hold); err != nil {
		t.Fatalf("a hold of 400 names: %v", err)
	}
	victim := fixedID(t, 0x20)
	if err := s.issueGovOp("g1", govOp{Type: "ban", Target: victim.Fingerprint()}); err != nil {
		t.Fatal(err)
	}
	s.custodyAfterBan("g1")
	v := s.guildLinkView("g1")
	if l, ok := v.Links[0]; ok && l.KeyFpr == victim.Fingerprint() {
		t.Fatal("the ban's edition was refused")
	}
	if row, _, _ := s.store.LinkTable("g1"); len(row.Raw) > maxLinkTableBytes {
		t.Fatal("over the cap")
	}
}

// 9. A ban whose edition never came is swept when a table that still links
// the banned account arrives on the owner's device.
func TestReviewS4BanIsSweptLater(t *testing.T) {
	c := custodyCast(t)
	if err := c.o.issueGovOp("g1", govOp{Type: "ban", Target: c.alice.Fingerprint()}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	piece := legacyPiece(t, c.o, c.alice, 2, time.Now().Unix()-10)
	raw := c.hostile(t, func(n *linkTable) {
		n.Links = append(n.Links, linkEntry{Author: 2, Key: c.alice.PublicKey(), Evidence: []linkEvidence{piece}})
	})
	c.o.ingestLinkTable("g1", raw)
	eventually(t, "the sweep", func() bool {
		v := c.o.guildLinkView("g1")
		for _, e := range v.Table.Links {
			if e.Author == 2 {
				return false
			}
		}
		return v.Reg.closed(v.pid(2))
	})
}

// 10. Under a standing fork a name is closed if either edition closes it,
// and the edition that settles the fork keeps the stricter register.
func TestReviewS4ForkKeepsTheStricterRegister(t *testing.T) {
	c := custodyCast(t)
	pid1 := c.o.guildLinkView("g1").pid(1)
	a := c.hostile(t, func(n *linkTable) {
		doc := custodyDoc(n.Custody)
		_ = doc.set(pid1, baseHeld, "", 1)
		n.Custody = doc.raw()
	})
	b := c.hostile(t, func(n *linkTable) { n.Look = "fork" })
	for _, raw := range [][]byte{a, b} {
		c.b.ingestLinkTable("g1", raw)
	}
	v := c.b.guildLinkView("g1")
	if !v.Fork || !v.Reg.closed(pid1) {
		t.Fatalf("under the fork the held name is open (fork %v)", v.Fork)
	}
	for _, raw := range [][]byte{b, a} {
		c.o.ingestLinkTable("g1", raw)
	}
	if err := c.o.ChronicleLinkSettle("g1"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the settled register", func() bool {
		v := c.o.guildLinkView("g1")
		return !v.Fork && v.Reg.closed(pid1)
	})
}

// 11. A deleted account the table gives no pid reads closed on every client.
func TestReviewS4DeletedNameWithoutPidIsClosed(t *testing.T) {
	c := twinCast(t)
	noIDs := c.hostile(t, func(n *linkTable) { n.IDs = nil; n.Custody = nil })
	if !c.a.ingestLinkTable("g1", noIDs) {
		t.Fatal("not taken")
	}
	closed, _ := c.a.ChronicleClosedNames("g1")
	if len(closed) != 2 || closed[0] != 1 || closed[1] != 2 {
		t.Fatalf("closed: %v", closed)
	}
}

// 12. A folded re-consent keeps the owner's confirmation date and names the
// claim his post was for.
func TestReviewS4FoldKeepsTheOriginalConfirmation(t *testing.T) {
	c := newLinkCast(t)
	confirm(t, c, c.a, 1, "grace")
	orig := c.o.guildLinkView("g1").Links[1].Evidence
	saveMap(t, c.o, authorMap{Chronicle: c.chronID(), DiscordServer: "1000", Authors: []authorMapEntry{
		{Index: 0, Key: "id:111", Name: "ada"}, {Index: 1, Key: "id:333", Name: "grace"}, {Index: 2, Key: "id:222", Name: "linus"}}})
	c.o.ensureLinkIDs("g1")
	c.spread(t)
	if err := c.a.ChronicleLinkReconsent("g1", 1); err != nil {
		t.Fatal(err)
	}
	rows, _ := c.a.store.LinkClaims("g1")
	c.o.ingestLinkClaim("g1", rows[0].Raw)
	eventually(t, "the fold", func() bool { return pidBound(c.o.guildLinkView("g1").Links[1]) })
	for _, ev := range c.o.guildLinkView("g1").Links[1].Living {
		if markerPid(ev.DiscordTyped) != "" && (ev.Of != orig.ID || ev.Confirmed != orig.Confirmed) {
			t.Fatalf("the folded piece: of %q confirmed %d, want %q %d", ev.Of, ev.Confirmed, orig.ID, orig.Confirmed)
		}
	}
}

// 13a. A retired or offered name is closed to the owner too.
func TestReviewS4RetiredAndOfferedAreClosedToTheOwner(t *testing.T) {
	c := custodyCast(t)
	v := c.o.guildLinkView("g1")
	pid1, pid2 := v.pid(1), v.pid(2)
	raw := c.hostile(t, func(n *linkTable) {
		n.Custody = json.RawMessage(`{"mode":"ask","entries":[{"pid":"` + pid1 + `","base":"retired","kind":"memorial"},{"pid":"` + pid2 + `","base":"open","offer":` + validOfferJSON(t, pid2) + `}]}`)
	})
	if !c.o.ingestLinkTable("g1", raw) {
		t.Fatal("not taken")
	}
	for _, a := range []int{1, 2} {
		if _, err := c.o.ChronicleLinkClaim("g1", c.chronID(), a, ""); !errors.Is(err, errClaimHeld) {
			t.Fatalf("the owner claimed name %d: %v", a, err)
		}
	}
}

// 13b. A register line in the moderation log reads as the name its pid has,
// whatever name the line carries.
func TestReviewS4LogLineNamesComeFromThePid(t *testing.T) {
	c := custodyCast(t)
	pid := c.o.guildLinkView("g1").pid(1)
	if err := c.o.issueGovOp("g1", govOp{Type: opPersonaHold, RoleID: pid, Name: "linus"}); err != nil {
		t.Fatal(err)
	}
	entries, _ := c.o.GovernanceLog("g1", 0, 10)
	if len(entries) == 0 || entries[0].Type != opPersonaHold || entries[0].Name != "grace" {
		t.Fatalf("the line reads %+v", entries[0])
	}
}

// 13c. An edition of the owner's own account from a build before the
// register comes without it; his current device puts it back.
func TestReviewS4DroppedRegisterIsPutBack(t *testing.T) {
	c := custodyCast(t)
	if err := c.o.ChronicleCustodyHold("g1", []int{1}); err != nil {
		t.Fatal(err)
	}
	pid := c.o.guildLinkView("g1").pid(1)
	older := c.hostile(t, func(n *linkTable) { n.Custody = nil })
	if !c.o.ingestLinkTable("g1", older) {
		t.Fatal("not taken")
	}
	eventually(t, "the register put back", func() bool {
		v := c.o.guildLinkView("g1")
		return v.Reg.Has && v.Reg.closed(pid)
	})
	if pv, _ := c.o.ChroniclePeople("g1"); pv.Restored == 0 {
		t.Fatal("People does not say so")
	}
}

// 13d. While the guild's owner has changed and the new one has published no
// table, every name reads closed.
func TestReviewS4NewOwnerWithoutTableReadsClosed(t *testing.T) {
	c := custodyCast(t)
	c.b.mu.Lock()
	c.b.guilds["g1"].OwnerID = c.alice.PublicKey()
	c.b.govState = map[string]GuildState{}
	c.b.mu.Unlock()
	c.b.bumpLinkVersion()
	closed, _ := c.b.ChronicleClosedNames("g1")
	if len(closed) != 3 {
		t.Fatalf("names open without the present owner's table: %v", closed)
	}
	if v := c.b.guildLinkView("g1"); v.HasTable || !v.StaleOwner {
		t.Fatal("the former owner's table is not read as stale")
	}
	raw, _ := forgeClaim(t, c, c.bob, 2)
	if c.b.ingestLinkClaim("g1", raw) {
		t.Fatal("a request was stored while no present owner's table exists")
	}
}

// 7. The register's view of the log, on a log of 5,000 lines: cold (every
// signature through the service's cache, one fold) and warm (kept per
// governance generation).
func BenchmarkAppliedLinkOps5000(b *testing.B) {
	owner := fixedID(b, 0x0a)
	s := peopleBenchSetup(b, owner, 700)
	for i := 0; i < 5000; i++ {
		if err := s.issueGovOp("g1", govOp{Type: opPersonaHold, RoleID: fmt.Sprintf("%032x", i+1), Name: "n"}); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("cold", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			s.custody.mu.Lock()
			s.custody.ops = nil
			s.custody.mu.Unlock()
			if len(s.appliedLinkOps("g1")) < 5000 {
				b.Fatal("lines missing")
			}
		}
	})
	b.Run("warm", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_ = s.appliedLinkOps("g1")
		}
	})
}
