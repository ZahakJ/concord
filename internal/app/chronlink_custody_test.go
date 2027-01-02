package app

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/store"
)

// The register and People (docs/MIGRATION-DISCORD.md 2.18, slice 4 of the
// design's 11.2).

// custodyCast is the link cast with the owner's author map located, so that
// every author (ada 0, grace 1, linus 2) has a pid, spread to every client.
func custodyCast(t *testing.T) *linkCast {
	t.Helper()
	c := newLinkCast(t)
	saveMap(t, c.o, authorMap{Chronicle: c.chronID(), DiscordServer: "1000", Authors: []authorMapEntry{
		{Index: 0, Key: "id:111", Name: "ada", Messages: 170}, {Index: 1, Key: "id:333", Name: "grace", Messages: 165}, {Index: 2, Key: "id:222", Name: "linus", Messages: 165}}})
	c.o.ensureLinkIDs("g1")
	c.spread(t)
	return c
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// forgeClaim is a claim as a build that does not know the register signs
// it: every check of its own skipped, the pid bound as 0.69.22 binds it.
func forgeClaim(t *testing.T, c *linkCast, as *identity.Identity, author int) ([]byte, linkClaim) {
	t.Helper()
	m, _, _ := c.o.linkChronicle("g1")
	v := c.o.guildLinkView("g1")
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	a := m.Authors[author]
	ph := portraitHash(a.Avatar)
	cl := linkClaim{V: linkVersion, Guild: "g1", ID: hex.EncodeToString(id), Key: as.PublicKey(), Name: a.Name,
		Portrait: hex.EncodeToString(ph[:]), Chronicle: c.chronID(), Author: author, At: time.Now().Unix()}
	if pid := v.pid(author); pid != "" {
		cl.Pid, cl.Discord = pid, pidMarker(pid)
		cl.Sig2 = as.Sign(consentSigningBytes("g1", pidBytes(pid), cl.Name, ph, id, cl.Key, cl.At, nil))
	}
	cl.Sig = as.Sign(cl.signingBytes())
	raw, _ := json.Marshal(cl)
	return raw, cl
}

func heldOn(s *Service, author int) bool {
	v := s.guildLinkView("g1")
	return v.Reg.closed(v.pid(author))
}

func opsOf(s *Service, typ string) []govOp {
	var out []govOp
	for _, o := range s.appliedLinkOps("g1") {
		if o.Type == typ {
			out = append(out, o)
		}
	}
	return out
}

// A consent on a held name is not stored, on any client that knows the
// register; the member's own client refuses to sign one, and the card has
// nothing to press.
func TestCustodyConsentOnHeldNameNotStored(t *testing.T) {
	c := custodyCast(t)
	if err := c.o.ChronicleCustodyHold("g1", []int{1}); err != nil {
		t.Fatal(err)
	}
	c.spread(t)
	if !heldOn(c.a, 1) || heldOn(c.a, 2) {
		t.Fatal("Alice's client does not read grace as held and linus as open")
	}
	if _, err := c.a.ChronicleLinkClaim("g1", c.chronID(), 1, ""); !errors.Is(err, errClaimHeld) {
		t.Fatalf("Alice's client signed a request on a held name: %v", err)
	}
	raw, _ := forgeClaim(t, c, c.alice, 1)
	for name, s := range map[string]*Service{"owner": c.o, "Bob": c.b} {
		if s.ingestLinkClaim("g1", raw) {
			t.Fatalf("%s's client stored a consent on a held name", name)
		}
	}
	if err := c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), "00000000000000000000000000000000", basisWord, "", ""); err == nil {
		t.Fatal("confirmed a request that is not there")
	}
	au, _ := c.a.ChronicleAuthors("g1", "", 10)
	for _, x := range au {
		if (x.Index == 1) != x.Closed {
			t.Fatalf("Closed for %s is %v", x.Name, x.Closed)
		}
	}
	// Linus stays open.
	c.claim(t, c.b, 2, "")
	// The owner's own consent is no request: he may take a held name.
	if _, err := c.o.ChronicleLinkClaim("g1", c.chronID(), 1, ""); err != nil {
		t.Fatalf("the owner could not claim a name he holds: %v", err)
	}
	if hs := opsOf(c.o, opPersonaHold); len(hs) != 1 || hs[0].Name != "grace" || hs[0].RoleID != c.o.guildLinkView("g1").pid(1) {
		t.Fatalf("hold lines: %+v", hs)
	}
}

// handed, with no entries, refuses every request.
func TestCustodyHandedRefusesEveryRequest(t *testing.T) {
	c := custodyCast(t)
	if err := c.o.ChronicleCustodyMode("g1", custodyHanded); err != nil {
		t.Fatal(err)
	}
	c.spread(t)
	tab, _ := decodeLinkTable(tableRaw(t, c.o))
	if doc := custodyDoc(tab.Custody); doc.Mode != custodyHanded || len(doc.Entries) != 0 {
		t.Fatalf("register %s", tab.Custody)
	}
	for author := 0; author < 3; author++ {
		if _, err := c.b.ChronicleLinkClaim("g1", c.chronID(), author, ""); !errors.Is(err, errClaimHeld) {
			t.Fatalf("author %d: a request under handed: %v", author, err)
		}
		raw, _ := forgeClaim(t, c, c.bob, author)
		if c.a.ingestLinkClaim("g1", raw) || c.o.ingestLinkClaim("g1", raw) {
			t.Fatalf("author %d: a forged request under handed was stored", author)
		}
	}
	if ms := opsOf(c.o, opPersonaMode); len(ms) != 1 || ms[0].Name != custodyHanded {
		t.Fatalf("mode lines: %+v", ms)
	}
	// A name released by hand stays released when the mode goes back and
	// forth.
	if err := c.o.ChronicleCustodyRelease("g1", []int{2}); err != nil {
		t.Fatal(err)
	}
	c.spread(t)
	c.claim(t, c.b, 2, "")
}

// Holding a name does not void its link.
func TestCustodyHoldingDoesNotVoidALink(t *testing.T) {
	c := custodyCast(t)
	confirm(t, c, c.a, 1, "")
	if err := c.o.ChronicleCustodyHold("g1", []int{1}); err != nil {
		t.Fatal(err)
	}
	c.spread(t)
	if linkedTo(c.b, 1) != c.alice.Fingerprint() || !linkDrawnFor(c.b, 1) {
		t.Fatal("holding the name voided Alice's link")
	}
	// And the holder's own new consent (Let everyone check this link) is
	// not a request the register refuses.
	if c.o.custodyClosed("g1", c.o.guildLinkView("g1"), 1, c.o.guildLinkView("g1").pid(1), c.alice.Fingerprint()) {
		t.Fatal("the register closes the name to its own holder")
	}
}

// A request from a build that does not know the register (0.69.22), on a
// held name, is declined by the owner's device in its next edition.
func TestCustodyStrayRequestIsDeclined(t *testing.T) {
	c := custodyCast(t)
	if err := c.o.ChronicleCustodyHold("g1", []int{1}); err != nil {
		t.Fatal(err)
	}
	c.spread(t)
	raw, cl := forgeClaim(t, c, c.alice, 1)
	if c.o.ingestLinkClaim("g1", raw) {
		t.Fatal("the owner's client stored the stray request")
	}
	key := c.alice.Fingerprint() + "|" + cl.ID
	eventually(t, "the decline edition", func() bool {
		return c.o.guildLinkView("g1").Declined[key]
	})
	// Alice's older client spends it from that edition on.
	c.spread(t)
	if !c.a.guildLinkView("g1").Declined[key] {
		t.Fatal("the edition Alice's client holds does not decline her request")
	}
	// A request stored before the hold arrived is declined the same way.
	raw2, cl2 := forgeClaim(t, c, c.bob, 2)
	if !c.o.ingestLinkClaim("g1", raw2) {
		t.Fatal("an open name's request was refused")
	}
	if err := c.o.ChronicleCustodyHold("g1", []int{2}); err != nil {
		t.Fatal(err)
	}
	if !c.o.guildLinkView("g1").Declined[c.bob.Fingerprint()+"|"+cl2.ID] {
		t.Fatal("holding a name did not decline the request waiting on it in the same edition")
	}
}

// A duplicate entry reads as held, as does a malformed one, and a register
// that cannot be read holds every name without costing the table its links.
func TestCustodyDuplicateEntryReadsAsHeld(t *testing.T) {
	c := custodyCast(t)
	confirm(t, c, c.a, 0, "")
	c.spread(t)
	pid1, pid2 := c.o.guildLinkView("g1").pid(1), c.o.guildLinkView("g1").pid(2)
	dup := c.hostile(t, func(n *linkTable) {
		n.Custody = json.RawMessage(`{"mode":"ask","entries":[{"pid":"` + pid1 + `","base":"open"},{"pid":"` + pid1 + `","base":"open"},{"pid":"` + pid2 + `","base":"open","kind":"friend"}]}`)
	})
	if !c.b.ingestLinkTable("g1", dup) {
		t.Fatal("Bob's client refused a table with a duplicate register entry")
	}
	if !heldOn(c.b, 1) || !heldOn(c.b, 2) || heldOn(c.b, 0) {
		t.Fatal("a duplicate or malformed entry did not read as held")
	}
	if _, err := c.b.ChronicleLinkClaim("g1", c.chronID(), 1, ""); !errors.Is(err, errClaimHeld) {
		t.Fatalf("a request on a duplicated name: %v", err)
	}
	// The owner's edit keeps them held rather than opening them.
	if !c.o.ingestLinkTable("g1", dup) {
		t.Fatal("the owner's client refused his own edition")
	}
	doc := custodyDoc(c.o.guildLinkView("g1").Table.Custody)
	if b, _ := doc.baseOf(pid1); b != baseHeld {
		t.Fatalf("editing the register opened a voided name: %s", b)
	}
	bad := c.hostile(t, func(n *linkTable) { n.Custody = json.RawMessage(`5`) })
	if !c.b.ingestLinkTable("g1", bad) {
		t.Fatal("an unreadable register cost the table")
	}
	if !heldOn(c.b, 0) || !heldOn(c.b, 2) || linkedTo(c.b, 0) != c.alice.Fingerprint() {
		t.Fatal("an unreadable register did not hold every name, or dropped a link")
	}
}

// A ban's edition drops the banned account's entry and holds its name.
func TestCustodyBanDropsTheEntryAndHolds(t *testing.T) {
	c := custodyCast(t)
	confirm(t, c, c.a, 1, "")
	if err := c.o.issueGovOp("g1", govOp{Type: "ban", Target: c.alice.Fingerprint()}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the ban's edition", func() bool {
		v := c.o.guildLinkView("g1")
		_, linked := v.Links[1]
		return !linked && v.Reg.closed(v.pid(1))
	})
	tab, _ := decodeLinkTable(tableRaw(t, c.o))
	for _, e := range tab.Links {
		if bytes.Equal(e.Key, c.alice.PublicKey()) {
			t.Fatal("the ban's edition still carries the banned account's entry")
		}
	}
	eventually(t, "the log lines", func() bool {
		return len(opsOf(c.o, "link_remove")) == 1 && len(opsOf(c.o, opPersonaHold)) == 1
	})
}

// Two members ask for one name; linking one declines the other, in one
// edition; History shows both acts.
func TestCustodyLinkOneDeclinesTheOther(t *testing.T) {
	c := custodyCast(t)
	ra := c.claim(t, c.a, 1, "")
	rb := c.claim(t, c.b, 1, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), ra.ClaimID, basisWord, "", ""); err == nil {
		t.Fatal("a plain confirm linked one of two askers")
	}
	before, _ := decodeLinkTable(tableRaw(t, c.o))
	if err := c.o.ChronicleLinkPick("g1", c.alice.Fingerprint(), ra.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	after, _ := decodeLinkTable(tableRaw(t, c.o))
	if after.Seq != before.Seq+1 {
		t.Fatalf("two editions, not one: %d then %d", before.Seq, after.Seq)
	}
	if linkedTo(c.o, 1) != c.alice.Fingerprint() || !c.o.guildLinkView("g1").Declined[c.bob.Fingerprint()+"|"+rb.ClaimID] {
		t.Fatal("the edition does not link Alice and decline Bob")
	}
	c.spread(t)
	mine, _ := c.b.ChronicleLinkMine("g1")
	if len(mine) != 1 || mine[0].State != "other" {
		t.Fatalf("Bob's view of his request: %+v", mine)
	}
	// History has the link, and Bob's request declined by it: a decline is
	// written to the name's History (the walkthrough's item 15).
	h, _ := c.o.ChronicleNameHistory("g1", 1)
	logged := withoutDeclines(h)
	if len(logged) != 1 || logged[0].Type != "link_add" || logged[0].Target != c.alice.Fingerprint() {
		t.Fatalf("History: %+v", h)
	}
	if len(h) != 2 || !hasDecline(h, c.bob.Fingerprint()) {
		t.Fatalf("History has no decline for Bob: %+v", h)
	}
	if err := c.o.ChronicleCustodyHold("g1", []int{1}); err != nil {
		t.Fatal(err)
	}
	if err := c.o.ChronicleLinkRemove("g1", 1); err != nil {
		t.Fatal(err)
	}
	h, _ = c.o.ChronicleNameHistory("g1", 1)
	h = withoutDeclines(h)
	if len(h) != 3 || h[1].Type != opPersonaHold || h[2].Type != "link_remove" {
		t.Fatalf("History after hold and unlink: %+v", h)
	}
	if h2, _ := c.o.ChronicleNameHistory("g1", 2); len(h2) != 0 {
		t.Fatalf("linus has grace's history: %+v", h2)
	}
}

func withoutDeclines(h []NameHistoryLine) []NameHistoryLine {
	var out []NameHistoryLine
	for _, l := range h {
		if l.Type != "link_decline" {
			out = append(out, l)
		}
	}
	return out
}

func hasDecline(h []NameHistoryLine, member string) bool {
	for _, l := range h {
		if l.Type == "link_decline" && l.Target == member && l.SignerName != "" {
			return true
		}
	}
	return false
}

// Every client compares the register with the log: an edition that holds a
// name with no log line is reported, and the owner's own acts are not.
func TestCustodyRegisterAndLogComparison(t *testing.T) {
	old := custodyLogGrace.get()
	custodyLogGrace.set(0)
	t.Cleanup(func() { custodyLogGrace.set(old) })
	c := custodyCast(t)
	if err := c.o.ChronicleCustodyHold("g1", []int{1}); err != nil {
		t.Fatal(err)
	}
	if err := c.o.ChronicleCustodyMode("g1", custodyHanded); err != nil {
		t.Fatal(err)
	}
	if err := c.o.ChronicleCustodyRelease("g1", []int{2}); err != nil {
		t.Fatal(err)
	}
	if d, _ := c.o.ChronicleRegisterCheck("g1"); len(d) != 0 {
		t.Fatalf("the owner's own acts disagree with his log: %+v", d)
	}
	pid0 := c.o.guildLinkView("g1").pid(0)
	silent := c.hostile(t, func(n *linkTable) {
		doc := custodyDoc(n.Custody)
		_ = doc.set(pid0, baseOpen, "", 1)
		doc.Mode = custodyAsk
		n.Custody = doc.raw()
	})
	if !c.o.ingestLinkTable("g1", silent) {
		t.Fatal("the edition was not taken")
	}
	d, _ := c.o.ChronicleRegisterCheck("g1")
	if len(d) != 2 || d[0].Author != -1 || d[1].Author != 0 || d[1].Register != baseOpen || d[1].Log != "" {
		t.Fatalf("disagreements: %+v", d)
	}
	pv, err := c.o.ChroniclePeople("g1")
	if err != nil || len(pv.Disagree) != 2 {
		t.Fatalf("People does not say so: %+v %v", pv.Disagree, err)
	}
}

// Bots and deleted accounts are held by default, with a log line each.
func TestCustodyDefaultsHoldBotsAndDeletedAccounts(t *testing.T) {
	c := twinCast(t) // ada, and two "Deleted User" the cast opened by hand
	v := c.o.guildLinkView("g1")
	if v.Reg.closed(v.pid(1)) || v.Reg.closed(v.pid(2)) {
		t.Fatal("the cast's released twins are held")
	}
	if hs := opsOf(c.o, opPersonaHold); len(hs) != 2 {
		t.Fatalf("the deleted accounts were held without a line each: %+v", hs)
	}
	saveMap(t, c.o, authorMap{Chronicle: c.chronID(), DiscordServer: "1000", Authors: []authorMapEntry{
		{Index: 0, Key: "id:111", Name: "ada", Bot: true}, {Index: 1, Key: "id:444", Name: "Deleted User"}, {Index: 2, Key: "id:555", Name: "Deleted User"}}})
	c.o.ensureCustody("g1")
	v = c.o.guildLinkView("g1")
	if b, k, _ := v.Reg.base(v.pid(0)); b != baseHeld || k != custodyKindBot {
		t.Fatalf("a bot is %s/%s", b, k)
	}
	pv, err := c.o.ChroniclePeople("g1")
	// The bot is held, and People leaves it out (0.69.33).
	if err != nil || len(pv.Names) != 2 || pv.Bots != 1 || pv.Names[0].Author != 1 || !pv.Names[0].Twin {
		t.Fatalf("People: %+v %v", pv.Names, err)
	}
	// The member's People and Find my name read ChronicleAuthors: the bot
	// is marked there, from the register every member holds (0.69.43).
	au, err := c.o.ChronicleAuthors("g1", "", 10)
	if err != nil || len(au) != 3 {
		t.Fatalf("authors: %+v %v", au, err)
	}
	for _, a := range au {
		if a.Bot != (a.Index == 0) {
			t.Fatalf("author %d (%s) bot=%v", a.Index, a.Name, a.Bot)
		}
	}
}

// A link made with no pid is bound by its member's re-consent: the owner's
// device folds it in by itself, the member's device then withdraws the
// unbound consent, and the link draws throughout.
func TestCustodyReconsentBindsAnOldLink(t *testing.T) {
	c := newLinkCast(t)
	confirm(t, c, c.a, 1, "grace")
	saveMap(t, c.o, authorMap{Chronicle: c.chronID(), DiscordServer: "1000", Authors: []authorMapEntry{
		{Index: 0, Key: "id:111", Name: "ada"}, {Index: 1, Key: "id:333", Name: "grace"}, {Index: 2, Key: "id:222", Name: "linus"}}})
	c.o.ensureLinkIDs("g1")
	c.spread(t)
	l := c.a.guildLinkView("g1").Links[1]
	lv := c.a.linkViewFor("g1", chronicleManifest{}, c.a.guildLinkView("g1"), l)
	if !lv.Unbound {
		t.Fatal("an old link is not offered its re-consent")
	}
	if err := c.a.ChronicleLinkReconsent("g1", 1); err != nil {
		t.Fatal(err)
	}
	var reraw []byte
	for _, r := range func() []string {
		rows, _ := c.a.store.LinkClaims("g1")
		var ids []string
		for _, x := range rows {
			ids = append(ids, x.ClaimID)
		}
		return ids
	}() {
		reraw = claimRaw(t, c.a, r)
	}
	if !c.o.ingestLinkClaim("g1", reraw) {
		t.Fatal("the owner refused the re-consent")
	}
	if q, _ := c.o.ChronicleLinkQueue("g1"); len(q) != 0 {
		t.Fatalf("a re-consent is in the owner's queue: %+v", q)
	}
	eventually(t, "the owner's device to fold the re-consent", func() bool {
		return pidBound(c.o.guildLinkView("g1").Links[1])
	})
	c.spread(t)
	eventually(t, "Alice's device to withdraw the unbound consent", func() bool {
		for _, ev := range c.a.guildLinkView("g1").Links[1].Living {
			if markerPid(ev.DiscordTyped) == "" {
				return false
			}
		}
		return true
	})
	for _, u := range unlinkRaws(t, c.a) {
		c.b.ingestLinkUnlink("g1", u)
	}
	if linkedTo(c.b, 1) != c.alice.Fingerprint() || !pidBound(c.b.guildLinkView("g1").Links[1]) {
		t.Fatal("the link stopped drawing, or rests on no bound consent")
	}
	mine, _ := c.a.ChronicleLinkMine("g1")
	if len(mine) != 1 || mine[0].State != "linked" {
		t.Fatalf("Alice's list: %+v", mine)
	}
}

// The batch link takes what the mirror checked and nothing else.
func TestCustodyBatchTakesNoUncheckedRequest(t *testing.T) {
	c := custodyCast(t)
	c.claim(t, c.a, 1, "")
	if n, err := c.o.ChronicleLinkCheckedBatch("g1"); err != nil || n != 0 {
		t.Fatalf("the batch linked an unchecked request: %d %v", n, err)
	}
	if pv, _ := c.o.ChroniclePeople("g1"); pv.Checked != 0 || len(pv.Names[1].Asks) != 1 {
		t.Fatalf("People: %+v", pv)
	}
}

// The batch link takes every request the mirror checked, in one edition, as
// the owner's act, with the line each link writes.
func TestCustodyBatchLinksWhatTheMirrorChecked(t *testing.T) {
	c := newMirrorCast(t)
	c.personaEverywhere(t, c.pidAlice, "alice on discord")
	c.propose(t, c.bridge.Fingerprint(), c.proposal(1, true))
	if _, err := c.o.MirrorAuthorsApply(mpGuild); err != nil {
		t.Fatal(err)
	}
	c.carry(t)
	res, err := c.a.ChronicleLinkClaim(mpGuild, c.chronID(), 0, "alice")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Service{c.o, c.b} {
		if !s.ingestLinkClaim(mpGuild, mpClaimRaw(t, c.a, res.ClaimID)) {
			t.Fatal("claim refused")
		}
	}
	post := mgSpace + "/" + mpChannel + "/1300000000000099999"
	if n := c.b.MirrorLinkCodes(mpGuild, LinkCodeInput{Net: "discord", Pid: c.pidAlice, Post: post, Text: "CONCORD-LINK " + res.Code}); n != 1 {
		t.Fatal("no check")
	}
	c.o.applyLinkCheckMeta(mpGuild, c.bridge.Fingerprint(), guildMeta{LinkCheck: c.b.sentChecks(mpGuild)[res.ClaimID]})
	pv, err := c.o.ChroniclePeople(mpGuild)
	if err != nil || pv.Checked != 1 {
		t.Fatalf("People counts %d checked: %v", pv.Checked, err)
	}
	n, err := c.o.ChronicleLinkCheckedBatch(mpGuild)
	if err != nil || n != 1 {
		t.Fatalf("batch: %d %v", n, err)
	}
	l := c.o.guildLinkView(mpGuild).Links[0]
	if l.KeyFpr != c.alice.Fingerprint() || l.Evidence.Basis != basisBot || l.Evidence.Post != post {
		t.Fatalf("link %+v", l.Evidence)
	}
	adds := 0
	for _, o := range c.o.appliedLinkOps(mpGuild) {
		if o.Type == "link_add" {
			adds++
		}
	}
	if adds != 1 {
		t.Fatalf("%d link_add lines", adds)
	}
}

// TestWriteCompatCustody writes, into the directory CONCORD_WRITE_COMPAT
// names, what the run against a 0.69.22 build reads
// (scripts/compat-0.69.22.sh): the archive, a table with a register and a
// link, a table whose register cannot be read, and the owner's audit lines.
// The cast's keys are fixedID 0x0a to 0x0d.
func TestWriteCompatCustody(t *testing.T) {
	dir := os.Getenv("CONCORD_WRITE_COMPAT")
	if dir == "" {
		t.Skip("set CONCORD_WRITE_COMPAT to a directory to write the records")
	}
	c := &linkCast{owner: fixedID(t, 0x0a), alice: fixedID(t, 0x0b), bob: fixedID(t, 0x0c), mallory: fixedID(t, 0x0d)}
	builder := chronicleTestService(t, c.owner, c.owner)
	c.archive, _ = sampleChronicle(t, builder, "g1")
	all := []*identity.Identity{c.owner, c.alice, c.bob, c.mallory}
	c.o = linkSvc(t, c.owner, c.owner, c.archive, all...)
	c.a = linkSvc(t, c.alice, c.owner, c.archive, all...)
	c.b = linkSvc(t, c.bob, c.owner, c.archive, all...)
	saveMap(t, c.o, authorMap{Chronicle: c.chronID(), DiscordServer: "1000", Authors: []authorMapEntry{
		{Index: 0, Key: "id:111", Name: "ada"}, {Index: 1, Key: "id:333", Name: "grace"}, {Index: 2, Key: "id:222", Name: "linus"}}})
	c.o.ensureLinkIDs("g1")
	c.spread(t)
	confirm(t, c, c.a, 2, "")
	if err := c.o.ChronicleCustodyHold("g1", []int{1, 2}); err != nil {
		t.Fatal(err)
	}
	if err := c.o.ChronicleCustodyMode("g1", custodyHanded); err != nil {
		t.Fatal(err)
	}
	bad := c.hostile(t, func(n *linkTable) {
		n.Custody = json.RawMessage(`{"mode":"later","entries":[{"pid":"zz","base":"x"}],"extra":[1,2]}`)
	})
	var ops [][]byte
	for _, o := range c.o.appliedLinkOps("g1") {
		if o.Type == opPersonaHold || o.Type == opPersonaMode {
			raw, _ := json.Marshal(o)
			ops = append(ops, raw)
		}
	}
	if len(ops) != 3 {
		t.Fatalf("%d audit lines", len(ops))
	}
	for name, b := range map[string][]byte{
		"archive.json": c.archive, "table-custody.json": tableRaw(t, c.o), "table-custody-odd.json": bad,
		"ops-persona.json": []byte("[" + string(bytes.Join(ops, []byte(","))) + "]"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// BenchmarkChroniclePeople4096 is the owner's People page on a history of
// 4,096 names with ids, 64 links and 32 requests.
func BenchmarkChroniclePeople4096(b *testing.B) {
	owner := fixedID(b, 0x0a)
	s := peopleBenchSetup(b, owner, 4096)
	if _, err := s.ChroniclePeople("g1"); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if pv, err := s.ChroniclePeople("g1"); err != nil || len(pv.Names) != 4096 {
			b.Fatalf("%d names: %v", len(pv.Names), err)
		}
	}
}

func peopleBenchSetup(b testing.TB, owner *identity.Identity, n int, rename ...map[int]string) *Service {
	b.Helper()
	st, err := store.Open(filepath.Join(b.TempDir(), "concord.db"), bytes.Repeat([]byte{5}, 32))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	s := &Service{store: st, id: owner, guilds: map[string]*domain.Guild{"g1": {ID: "g1", OwnerID: owner.PublicKey()}},
		govOps: map[string][]govOp{}, govState: map[string]GuildState{}, govHashes: map[string]map[string]bool{}}
	authors := make([]chronicleAuthor, n)
	var msgs []chronicleMessage
	am := authorMap{DiscordServer: "1000"}
	for i := range authors {
		authors[i] = chronicleAuthor{Name: fmt.Sprintf("name %04d", i)}
		if len(rename) > 0 {
			if nm, ok := rename[0][i]; ok {
				authors[i].Name = nm
			}
		}
		msgs = append(msgs, chronicleMessage{ID: fmt.Sprintf("m%05d", i), Author: i, Nano: 1_300_000_000_000_000_000 + int64(i)*1_000_000_000, Content: "hello"})
		am.Authors = append(am.Authors, authorMapEntry{Index: i, Key: fmt.Sprintf("id:%d", 10000+i), Name: authors[i].Name, Messages: int64(i % 97)})
	}
	raw, _, err := s.buildChronicle("g1", "the old guild", "", []chronicleChannel{{ID: "src-general", Name: "general", Type: "text"}},
		authors, map[string][]chronicleMessage{"src-general": msgs}, 0, 0)
	if err != nil {
		b.Fatal(err)
	}
	members := []*identity.Identity{owner}
	for i := 0; i < 96; i++ {
		members = append(members, fixedID(b, byte(0x20+i)))
	}
	seat(s, members...)
	if !s.ingestChronicle("g1", raw) {
		b.Fatal("the archive did not ingest")
	}
	am.Chronicle = chronicleIDOf(raw)
	mr, _ := json.Marshal(am)
	if err := s.store.SaveLinkAuthorMap("g1", mr); err != nil {
		b.Fatal(err)
	}
	if err := s.publishNextTable("g1", func(*linkTable, chronicleManifest) error { return nil }); err != nil {
		b.Fatal(err)
	}
	v := s.guildLinkView("g1")
	for i, m := range members[1:] {
		author := i * 7
		id := make([]byte, 16)
		_, _ = rand.Read(id)
		ph := portraitHash("")
		pid := v.pid(author)
		cl := linkClaim{V: linkVersion, Guild: "g1", ID: hex.EncodeToString(id), Key: m.PublicKey(), Name: authors[author].Name,
			Portrait: hex.EncodeToString(ph[:]), Chronicle: am.Chronicle, Author: author, At: time.Now().Unix(), Pid: pid, Discord: pidMarker(pid)}
		cl.Sig2 = m.Sign(consentSigningBytes("g1", pidBytes(pid), cl.Name, ph, id, cl.Key, cl.At, nil))
		cl.Sig = m.Sign(cl.signingBytes())
		craw, _ := json.Marshal(cl)
		if err := s.storeCheckedClaim("g1", cl, craw); err != nil {
			b.Fatalf("a claim was refused: %v (pids %d, table %v)", err, len(v.Pids), v.HasTable)
		}
		if i < 64 {
			if err := s.ChronicleLinkConfirm("g1", m.Fingerprint(), cl.ID, basisWord, "", ""); err != nil {
				b.Fatal(err)
			}
		}
	}
	return s
}

// A history of 4,096 authors gets as many ids as fit with room left, and the
// owner can still link and hold; asking again publishes nothing new.
func TestCustodyLargeHistoryKeepsRoom(t *testing.T) {
	owner := fixedID(t, 0x0a)
	s := peopleBenchSetup(t, owner, 4096)
	v := s.guildLinkView("g1")
	// The reserve holds 64 offers in force too (chronlink_offer.go), so
	// about 1,800 ids fit.
	if n := len(v.Pids); n < 1500 || n >= 4096 {
		t.Fatalf("%d ids", n)
	}
	if len(v.Links) != 64 {
		t.Fatalf("%d links", len(v.Links))
	}
	row, _, _ := s.store.LinkTable("g1")
	s.ensureLinkIDs("g1")
	if again, _, _ := s.store.LinkTable("g1"); again.Seq != row.Seq {
		t.Fatal("asking for ids again published an edition that adds none")
	}
	if err := s.ChronicleCustodyHold("g1", []int{0, 7, 14}); err != nil {
		t.Fatal(err)
	}
	pv, err := s.ChroniclePeople("g1")
	if err != nil || len(pv.Names) != 4096 || pv.NoIDs == 0 {
		t.Fatalf("People: %d names, %d without ids: %v", len(pv.Names), pv.NoIDs, err)
	}
}
