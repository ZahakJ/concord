package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
)

// The archive-link records (chronlink.go): every rule that decides who may be
// shown as whom, each with the case that tries to break it.

func fixedID(t testing.TB, b byte) *identity.Identity {
	t.Helper()
	id, err := identity.FromSeed(bytes.Repeat([]byte{b}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// linkSvc is a store-backed Service for guild g1, owned by owner, that seats
// exactly members (by account key), with the archive raw attached.
func linkSvc(t *testing.T, self, owner *identity.Identity, archive []byte, members ...*identity.Identity) *Service {
	t.Helper()
	s := chronicleTestService(t, self, owner)
	seat(s, members...)
	if archive != nil {
		if !s.ingestChronicle("g1", archive) {
			t.Fatal("the archive did not ingest")
		}
	}
	return s
}

// seat replaces who the guild seats, for as long as the test runs.
func seat(s *Service, members ...*identity.Identity) {
	ms := &memberSet{fprs: map[string]bool{}, keys: map[string][]byte{}, at: time.Now().Add(time.Hour)}
	for _, m := range members {
		f := m.Fingerprint()
		ms.fprs[f] = true
		ms.list = append(ms.list, f)
		ms.keys[f] = m.PublicKey()
	}
	s.memberSetMu.Lock()
	if s.memberSets == nil {
		s.memberSets = map[string]*memberSet{}
	}
	s.memberSets["g1"] = ms
	s.memberSetMu.Unlock()
	s.bumpLinkVersion()
}

type linkCast struct {
	owner, alice, bob, mallory *identity.Identity
	archive                    []byte
	o, a, b                    *Service // the owner's, Alice's and Bob's clients
}

func newLinkCast(t *testing.T) *linkCast {
	t.Helper()
	c := &linkCast{owner: mustID(t), alice: mustID(t), bob: mustID(t), mallory: mustID(t)}
	builder := chronicleTestService(t, c.owner, c.owner)
	c.archive, _ = sampleChronicle(t, builder, "g1")
	all := []*identity.Identity{c.owner, c.alice, c.bob, c.mallory}
	c.o = linkSvc(t, c.owner, c.owner, c.archive, all...)
	c.a = linkSvc(t, c.alice, c.owner, c.archive, all...)
	c.b = linkSvc(t, c.bob, c.owner, c.archive, all...)
	return c
}

func (c *linkCast) chronID() string { return chronicleIDOf(c.archive) }

// claimRaw is the raw record of a claim held by s.
func claimRaw(t *testing.T, s *Service, id string) []byte {
	t.Helper()
	rows, err := s.store.LinkClaims("g1")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.ClaimID == id {
			return r.Raw
		}
	}
	t.Fatalf("claim %s not held", id)
	return nil
}

// holder is the fingerprint of the account whose claim with this id the
// owner's client holds (the first, if several keys hold one id), or "".
func (c *linkCast) holder(id string) string {
	rows, _ := c.o.store.LinkClaims("g1")
	for _, r := range rows {
		if r.ClaimID == id {
			return r.KeyFpr
		}
	}
	return ""
}

func tableRaw(t *testing.T, s *Service) []byte {
	t.Helper()
	row, ok, err := s.store.LinkTable("g1")
	if err != nil || !ok {
		t.Fatalf("no link table held: %v", err)
	}
	return row.Raw
}

func unlinkRaws(t *testing.T, s *Service) [][]byte {
	t.Helper()
	rows, err := s.store.LinkUnlinks("g1")
	if err != nil {
		t.Fatal(err)
	}
	var out [][]byte
	for _, r := range rows {
		out = append(out, r.Raw)
	}
	return out
}

// claimFor makes a claim on s and carries it to the owner.
func (c *linkCast) claim(t *testing.T, s *Service, author int, discord string) LinkClaimResult {
	t.Helper()
	res, err := s.ChronicleLinkClaim("g1", c.chronID(), author, discord)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if s != c.o && !c.o.ingestLinkClaim("g1", claimRaw(t, s, res.ClaimID)) {
		t.Fatal("the owner refused an honest claim")
	}
	return res
}

func linkedTo(s *Service, author int) string {
	v := s.guildLinkView("g1")
	return v.Links[author].KeyFpr
}

// ---- golden vectors ----

func TestChronLinkGoldenVectors(t *testing.T) {
	key := fixedID(t, 7)
	claimID := bytes.Repeat([]byte{0xab}, 16)
	ph := portraitHash("")
	sum := func(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

	cs := claimSigningBytes("guild-1", "Malikovnikov's Rule", ph, claimID, key.PublicKey(), "malik", 1797163200)
	if !bytes.HasPrefix(cs, []byte{0, 0, 0, 29}) || !bytes.Contains(cs, []byte(linkClaimDomain)) {
		t.Fatalf("claim string does not start with its length-prefixed domain: %x", cs[:8])
	}
	checkGolden(t, "claim string", sum(cs), goldenClaim)
	checkGolden(t, "code", linkCode("guild-1", claimID, key.PublicKey()), goldenCode)
	checkGolden(t, "unlink string", sum(unlinkSigningBytes("guild-1", "", key.PublicKey(), evHand, claimID)), goldenUnlink)

	tbl := linkTable{V: 1, Guild: "guild-1", Chronicle: strings.Repeat("c", 64), Seq: 3,
		Signer: key.Fingerprint(), SignerKey: key.PublicKey(), Links: []linkEntry{}}
	raw, err := encodeLinkTable(tbl, key.Sign)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "table", sum(raw), goldenTable)
	if _, err := decodeLinkTable(raw); err != nil {
		t.Fatalf("golden table does not verify: %v", err)
	}
	// The code is 20 base32 letters in four groups of five.
	code := linkCode("guild-1", claimID, key.PublicKey())
	if len(code) != 23 || strings.Trim(code, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567-") != "" {
		t.Fatalf("code %q is not four groups of base32", code)
	}
}

// The frozen values. A change here is a change to the wire format.
const (
	goldenClaim  = "f02c49dc6aac17eebe10f08e0a15d1e8c205134fa09a12d9017c9983b2a343b9"
	goldenCode   = "7RFXO-24J73-CRHKW-ULZON"
	goldenUnlink = "3288e5a757c34a991e54f4f13de14cba5c0092f89363f99f5a362121bb53ac1a"
	goldenTable  = "01ff280bb107e3e7388ffcbce691e8f7318d62668c32860fed8df7d0b967c5c7"
)

func checkGolden(t *testing.T, name, got, want string) {
	t.Helper()
	if want == "" {
		t.Errorf("golden %s = %q", name, got)
		return
	}
	if got != want {
		t.Fatalf("%s changed: %s, want %s", name, got, want)
	}
}

// ---- the table ----

func TestChronLinkTableRawBytesAndSignature(t *testing.T) {
	owner := fixedID(t, 3)
	tbl := linkTable{V: 1, Guild: "g1", Chronicle: strings.Repeat("a", 64), Seq: 1,
		Signer: owner.Fingerprint(), SignerKey: owner.PublicKey(), Links: []linkEntry{}}
	raw, err := encodeLinkTable(tbl, owner.Sign)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeLinkTable(raw); err != nil {
		t.Fatalf("a table its owner signed does not verify: %v", err)
	}

	// A newer build's field is under the signature and still verifies here.
	type future struct {
		linkTable
		Later string `json:"later"`
	}
	body, _ := json.Marshal(future{tbl, "from a later build"})
	sig := owner.Sign(lpString([]byte(linkTableDomain), body))
	newer := append(append(append([]byte{}, body[:len(body)-1]...), `,"sig":"`...), []byte(b64(sig)+`"}`)...)
	if _, err := decodeLinkTable(newer); err != nil {
		t.Fatalf("a table with a field this build does not know failed: %v", err)
	}
	// A stub that decodes and re-encodes drops the field and breaks the
	// signature: which is why every path carries the bytes.
	var view linkTable
	body2, sig2, _ := splitLinkTable(newer)
	_ = json.Unmarshal(body2, &view)
	reenc, _ := json.Marshal(view)
	stub := append(append(append([]byte{}, reenc[:len(reenc)-1]...), `,"sig":"`...), []byte(b64(sig2)+`"}`)...)
	if _, err := decodeLinkTable(stub); err == nil {
		t.Fatal("a re-encoded table verified; the signature does not cover the bytes")
	}
	// Tampering anywhere fails.
	for _, mut := range []func([]byte) []byte{
		func(b []byte) []byte { return bytes.Replace(b, []byte(`"seq":1`), []byte(`"seq":9`), 1) },
		func(b []byte) []byte { return append(b, ' ') },
		func(b []byte) []byte { return bytes.Replace(b, []byte(`"links":[]`), []byte(`"links":[ ]`), 1) },
		func(b []byte) []byte { return b[:len(b)-3] },
	} {
		if _, err := decodeLinkTable(mut(append([]byte{}, raw...))); err == nil {
			t.Fatal("a tampered table verified")
		}
	}
}

func b64(b []byte) string {
	out, _ := json.Marshal(b)
	return strings.Trim(string(out), `"`)
}

func TestChronLinkTableIngestAuthority(t *testing.T) {
	c := newLinkCast(t)
	// The owner links himself.
	r := c.claim(t, c.o, 0, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(r.ClaimID), r.ClaimID, basisSelf, "", ""); err != nil {
		t.Fatalf("self confirm: %v", err)
	}
	good := tableRaw(t, c.o)
	if !c.a.ingestLinkTable("g1", good) {
		t.Fatal("Alice refused the owner's table")
	}
	if linkedTo(c.a, 0) != c.owner.Fingerprint() {
		t.Fatal("Alice does not see the owner's self-link")
	}

	// WRONG SIGNER: a member signs a table naming himself as linked.
	forged := linkTable{V: 1, Guild: "g1", Chronicle: c.chronID(), Seq: 99,
		Signer: c.mallory.Fingerprint(), SignerKey: c.mallory.PublicKey(), Links: []linkEntry{}}
	fraw, _ := encodeLinkTable(forged, c.mallory.Sign)
	if c.a.ingestLinkTable("g1", fraw) {
		t.Fatal("a table signed by a member was stored")
	}
	// A non-owner cannot confirm through the RPC either.
	if err := c.a.ChronicleLinkConfirm("g1", c.holder(r.ClaimID), r.ClaimID, basisWord, "", ""); err == nil {
		t.Fatal("a non-owner confirmed a claim")
	}
	if err := c.a.ChronicleLinkDecline("g1", c.holder(r.ClaimID), r.ClaimID); err == nil {
		t.Fatal("a non-owner declined a claim")
	}
	if err := c.a.ChronicleLinkRemove("g1", 0); err == nil {
		t.Fatal("a non-owner unlinked")
	}

	// LOWER SEQ never replaces a higher.
	if err := c.o.ChronicleLinkRemove("g1", 0); err != nil {
		t.Fatal(err)
	}
	newer := tableRaw(t, c.o)
	if !c.a.ingestLinkTable("g1", newer) {
		t.Fatal("Alice refused the next edition")
	}
	if c.a.ingestLinkTable("g1", good) {
		t.Fatal("an older edition replaced a newer one")
	}
	if linkedTo(c.a, 0) != "" {
		t.Fatal("the owner's unlink did not hold")
	}

	// DETHRONED OWNER: after a transfer, the founder's tables are refused, and
	// the one held from him stops counting.
	st := newGuildState()
	st.owner = c.alice.Fingerprint()
	c.a.mu.Lock()
	c.a.govState["g1"] = st
	c.a.mu.Unlock()
	c.a.bumpLinkVersion()
	old := linkTable{V: 1, Guild: "g1", Chronicle: c.chronID(), Seq: 1000,
		Signer: c.owner.Fingerprint(), SignerKey: c.owner.PublicKey(), Links: []linkEntry{}}
	oraw, _ := encodeLinkTable(old, c.owner.Sign)
	if c.a.ingestLinkTable("g1", oraw) {
		t.Fatal("a dethroned owner's table was stored")
	}
	if v := c.a.guildLinkView("g1"); v.HasTable {
		t.Fatal("a former owner's table still counts")
	}
}

func TestChronLinkTableEntriesDroppedAlone(t *testing.T) {
	c := newLinkCast(t)
	ra := c.claim(t, c.a, 0, "ada")
	rb := c.claim(t, c.b, 1, "grace")
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(ra.ClaimID), ra.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(rb.ClaimID), rb.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	t0, _ := decodeLinkTable(tableRaw(t, c.o))
	if len(t0.Links) != 2 {
		t.Fatalf("want 2 entries, have %d", len(t0.Links))
	}
	sign := func(tb linkTable) []byte {
		tb.Seq += 10
		raw, err := encodeLinkTable(tb, c.owner.Sign)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}

	// RE-POINTING A CONSENT: the owner moves Bob's acceptance to another
	// author. The name and portrait under Bob's signature are Grace's; the
	// entry is dropped, and Alice's stands.
	moved := t0
	moved.Links = append([]linkEntry(nil), t0.Links...)
	moved.Links[1].Author = 2
	if !c.a.ingestLinkTable("g1", sign(moved)) {
		t.Fatal("ingest")
	}
	if linkedTo(c.a, 2) != "" || linkedTo(c.a, 1) != "" {
		t.Fatal("a consent moved to another author was honoured")
	}
	if linkedTo(c.a, 0) != c.alice.Fingerprint() {
		t.Fatal("one bad entry took a good one down with it")
	}

	// A LINK AGAINST THE MEMBER'S WILL: an entry for Mallory with Bob's
	// signature.
	stolen := t0
	stolen.Seq = 30
	stolen.Links = append([]linkEntry(nil), t0.Links...)
	stolen.Links[1].Key = c.mallory.PublicKey()
	if !c.a.ingestLinkTable("g1", sign(stolen)) {
		t.Fatal("ingest")
	}
	if linkedTo(c.a, 1) != "" {
		t.Fatal("an entry whose consent is another key's was honoured")
	}

	// TWO ENTRIES FOR ONE AUTHOR: both shown unlinked, no latest-wins.
	dup := t0
	dup.Seq = 50
	// Moving Bob's consent onto author 0 is impossible without Bob, so the
	// duplicate is Alice's own entry twice.
	dup.Links = append(append([]linkEntry(nil), t0.Links...), t0.Links[0])
	if !c.a.ingestLinkTable("g1", sign(dup)) {
		t.Fatal("ingest")
	}
	v := c.a.guildLinkView("g1")
	if _, ok := v.Links[0]; ok || !v.Conflicts[0] {
		t.Fatal("two entries for one author were not shown unlinked")
	}
	if linkedTo(c.a, 1) != c.bob.Fingerprint() {
		t.Fatal("a conflict on one persona took another down")
	}

	// TWO ENTRIES FOR ONE DISCORD ID: both unlinked.
	did := t0
	did.Seq = 70
	did.Links = append([]linkEntry(nil), t0.Links...)
	did.Links[0].DiscordID = "1234"
	did.Links[1].DiscordID = "1234"
	if !c.a.ingestLinkTable("g1", sign(did)) {
		t.Fatal("ingest")
	}
	v = c.a.guildLinkView("g1")
	if len(v.Links) != 0 || !v.Conflicts[0] || !v.Conflicts[1] {
		t.Fatalf("two entries for one Discord id were not both unlinked: %v", v.Links)
	}

	// CAPS: five pieces of evidence, seventeen roles, an author out of range.
	capped := t0
	capped.Seq = 90
	capped.Links = append([]linkEntry(nil), t0.Links...)
	e0 := capped.Links[0]
	for len(e0.Evidence) < 5 {
		e0.Evidence = append(e0.Evidence, e0.Evidence[0])
	}
	capped.Links[0] = e0
	e1 := capped.Links[1]
	for i := 0; i < 17; i++ {
		e1.Roles = append(e1.Roles, linkRole{Name: "r"})
	}
	capped.Links[1] = e1
	capped.Links = append(capped.Links, linkEntry{Author: 99, Key: c.alice.PublicKey(), Evidence: t0.Links[0].Evidence})
	if !c.a.ingestLinkTable("g1", sign(capped)) {
		t.Fatal("ingest")
	}
	if v := c.a.guildLinkView("g1"); len(v.Links) != 0 {
		t.Fatal("an entry over the evidence, role or author caps was honoured")
	}
	// Too many declined ids is a table refused whole.
	over := t0
	over.Seq = 200
	for i := 0; i < maxLinkDeclined+1; i++ {
		over.Declined = append(over.Declined, linkDecline{Member: c.alice.Fingerprint(), ID: strings.Repeat("0", 31) + string("0123456789abcdef"[i%16]), At: 1})
	}
	if c.a.ingestLinkTable("g1", sign(over)) {
		t.Fatal("a table over the declined cap was stored")
	}
}

// ---- claims ----

func TestChronLinkClaimChecks(t *testing.T) {
	c := newLinkCast(t)
	// A non-member's claim: Mallory is not seated in Bob's view.
	seat(c.b, c.owner, c.alice, c.bob)
	rm, err := c.a.ChronicleLinkClaim("g1", c.chronID(), 1, "")
	if err != nil {
		t.Fatal(err)
	}
	mallorySvc := linkSvc(t, c.mallory, c.owner, c.archive, c.owner, c.alice, c.bob, c.mallory)
	rmal, err := mallorySvc.ChronicleLinkClaim("g1", c.chronID(), 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if c.b.ingestLinkClaim("g1", claimRaw(t, mallorySvc, rmal.ClaimID)) {
		t.Fatal("a non-member's claim was stored")
	}
	// A banned member's.
	st := newGuildState()
	st.Banned[c.alice.Fingerprint()] = true
	c.b.mu.Lock()
	c.b.govState["g1"] = st
	c.b.mu.Unlock()
	if c.b.ingestLinkClaim("g1", claimRaw(t, c.a, rm.ClaimID)) {
		t.Fatal("a banned member's claim was stored")
	}
	c.b.mu.Lock()
	c.b.govState["g1"] = newGuildState()
	c.b.mu.Unlock()
	if !c.b.ingestLinkClaim("g1", claimRaw(t, c.a, rm.ClaimID)) {
		t.Fatal("an honest claim was refused")
	}

	raw := claimRaw(t, c.a, rm.ClaimID)
	var cl linkClaim
	_ = json.Unmarshal(raw, &cl)
	// REPLAY INTO ANOTHER GUILD: the guild is under the signature.
	other := cl
	other.Guild = "g2"
	oraw, _ := json.Marshal(other)
	if _, err := decodeLinkClaim(oraw); err == nil {
		t.Fatal("a claim replayed into another guild verified")
	}
	// ANOTHER KEY'S SIGNATURE: Mallory puts his key on Alice's signature.
	swapped := cl
	swapped.Key = c.mallory.PublicKey()
	sraw, _ := json.Marshal(swapped)
	if _, err := decodeLinkClaim(sraw); err == nil {
		t.Fatal("a claim carrying another key's signature verified")
	}
	// FORGED: Mallory signs with his own key a claim naming Alice's key.
	forged := cl
	forged.ID = strings.Repeat("e", 32)
	forged.Sig = c.mallory.Sign(forged.signingBytes())
	fraw, _ := json.Marshal(forged)
	if c.o.ingestLinkClaim("g1", fraw) {
		t.Fatal("a forged claim was stored")
	}
	// A claim whose signed name differs from the archive's author at its index.
	renamed := cl
	renamed.Name = "someone else"
	renamed.ID = strings.Repeat("d", 32)
	renamed.Sig = c.alice.Sign(renamed.signingBytes())
	rraw, _ := json.Marshal(renamed)
	if _, err := decodeLinkClaim(rraw); err != nil {
		t.Fatalf("test bug: %v", err)
	}
	if c.o.ingestLinkClaim("g1", rraw) {
		t.Fatal("a claim whose name is not the archive's was stored")
	}
	// The hint pointing at another author with the right name is refused too.
	hinted := cl
	hinted.Author = 2
	hraw, _ := json.Marshal(hinted)
	if c.o.ingestLinkClaim("g1", hraw) {
		t.Fatal("a claim whose index hint points elsewhere was stored")
	}

	// THE FIFTH PENDING CLAIM of one account is refused; the first four stand.
	for i := 0; i < 3; i++ {
		if _, err := c.a.ChronicleLinkClaim("g1", c.chronID(), []int{0, 2, 0}[i], ""); err != nil && i < 2 {
			t.Fatalf("claim %d: %v", i, err)
		}
	}
	// Alice now holds 3 (authors 1, 0, 2); a fourth on the same author is a
	// duplicate, so make the fourth with a raw record.
	extra := cl
	extra.ID = strings.Repeat("1", 32)
	extra.Sig = c.alice.Sign(extra.signingBytes())
	xraw, _ := json.Marshal(extra)
	if !c.a.ingestLinkClaim("g1", xraw) {
		t.Fatal("the fourth claim was refused")
	}
	fifth := cl
	fifth.ID = strings.Repeat("2", 32)
	fifth.Sig = c.alice.Sign(fifth.signingBytes())
	f5, _ := json.Marshal(fifth)
	if c.a.ingestLinkClaim("g1", f5) {
		t.Fatal("a fifth pending claim was stored")
	}
}

// ---- withdrawal ----

func TestChronLinkWithdrawIsFinal(t *testing.T) {
	c := newLinkCast(t)
	r := c.claim(t, c.a, 0, "ada")

	// Withdrawing a pending claim: the owner, holding the unlink, drops it and
	// cannot confirm it.
	if err := c.a.ChronicleLinkWithdraw("g1", r.ClaimID); err != nil {
		t.Fatal(err)
	}
	for _, u := range unlinkRaws(t, c.a) {
		if !c.o.ingestLinkUnlink("g1", u) {
			t.Fatal("the owner refused Alice's unlink")
		}
	}
	if q, _ := c.o.ChronicleLinkQueue("g1"); len(q) != 0 {
		t.Fatalf("a withdrawn claim is still in the queue: %+v", q)
	}
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(r.ClaimID), r.ClaimID, basisWord, "", ""); err == nil {
		t.Fatal("a withdrawn claim was confirmed")
	}
	// REPLAY: the withdrawn claim arriving again is refused.
	if c.o.ingestLinkClaim("g1", claimRaw2(t, c.a, r.ClaimID)) {
		t.Fatal("a withdrawn claim came back")
	}

	// WITHDRAW, THEN RECLAIM: a new claim with a new id is fine.
	r2 := c.claim(t, c.a, 0, "ada")
	if r2.ClaimID == r.ClaimID {
		t.Fatal("a new claim reused the old id")
	}
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(r2.ClaimID), r2.ClaimID, basisWord, "", ""); err != nil {
		t.Fatalf("confirming the new claim: %v", err)
	}
	published := tableRaw(t, c.o)
	if !c.b.ingestLinkTable("g1", published) || linkedTo(c.b, 0) != c.alice.Fingerprint() {
		t.Fatal("Bob does not see Alice's link")
	}

	// LEAVING A PUBLISHED LINK: dead for everybody holding the unlink,
	// whatever a later table says.
	if err := c.a.ChronicleLinkWithdraw("g1", r2.ClaimID); err != nil {
		t.Fatal(err)
	}
	if linkedTo(c.a, 0) != "" {
		t.Fatal("Alice still sees her own link after leaving it")
	}
	for _, u := range unlinkRaws(t, c.a) {
		c.b.ingestLinkUnlink("g1", u)
		c.o.ingestLinkUnlink("g1", u)
	}
	if linkedTo(c.b, 0) != "" || linkedTo(c.o, 0) != "" {
		t.Fatal("an unlinked link is still drawn")
	}
	// A dishonest owner re-publishes the same evidence in a later edition.
	t0, _ := decodeLinkTable(published)
	t0.Seq = 500
	again, _ := encodeLinkTable(t0, c.owner.Sign)
	if !c.b.ingestLinkTable("g1", again) {
		t.Fatal("ingest")
	}
	if linkedTo(c.b, 0) != "" {
		t.Fatal("a later edition revived withdrawn evidence")
	}
	// The honest owner's client does not re-publish it either.
	if err := c.o.ChronicleLinkDecline("g1", c.alice.Fingerprint(), strings.Repeat("9", 32)); err == nil {
		t.Fatal("declined a claim that is not pending")
	}
	if err := c.o.ChronicleLinkRemove("g1", 0); err == nil {
		t.Fatal("the owner's client still carried a withdrawn entry")
	}

	// A MEMBER WHO JOINS AFTERWARDS gets the unlink in sync and never draws
	// the link, even when the owner's dropped entry is re-added.
	dana := mustID(t)
	d := linkSvc(t, dana, c.owner, c.archive, c.owner, c.alice, c.bob, dana)
	tb, cl, ul, lk := c.b.linkRecordsForSync("g1")
	d.applySyncedLinks("g1", tb, cl, ul, lk)
	d.applySyncedLinks("g1", again, nil, nil, nil)
	if linkedTo(d, 0) != "" {
		t.Fatal("a member who joined later honoured withdrawn evidence")
	}
}

// claimRaw2 rebuilds a claim from the claimant's own log after its row was
// spent everywhere.
func claimRaw2(t *testing.T, s *Service, id string) []byte {
	t.Helper()
	rows, _ := s.store.OwnLinkClaims("g1")
	for _, r := range rows {
		if c, err := decodeLinkClaim(r); err == nil && c.ID == id {
			return r
		}
	}
	t.Fatalf("claim %s not in the claimant's log", id)
	return nil
}

func TestChronLinkUnlinkOnlyItsOwnKey(t *testing.T) {
	c := newLinkCast(t)
	r := c.claim(t, c.a, 0, "")
	// Mallory signs an unlink naming Alice's claim id with his own key.
	u := linkUnlink{V: 1, Guild: "g1", Key: c.mallory.PublicKey(), Kind: evHand, Evidence: r.ClaimID}
	u.Sig = c.mallory.Sign(u.signingBytes())
	raw, _ := json.Marshal(u)
	if !c.o.ingestLinkUnlink("g1", raw) {
		t.Fatal("Mallory's own unlink should store (it names his key)")
	}
	if q, _ := c.o.ChronicleLinkQueue("g1"); len(q) != 1 {
		t.Fatal("an unlink by another key took Alice's claim out")
	}
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(r.ClaimID), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatalf("Alice's claim cannot be confirmed: %v", err)
	}
	if linkedTo(c.o, 0) != c.alice.Fingerprint() {
		t.Fatal("an unlink by another key killed Alice's evidence")
	}
	// Alice's key on Mallory's signature is refused.
	u.Key = c.alice.PublicKey()
	raw, _ = json.Marshal(u)
	if c.o.ingestLinkUnlink("g1", raw) {
		t.Fatal("an unlink signed by another key was stored")
	}
	// A hand unlink naming a Discord id is malformed.
	h := linkUnlink{V: 1, Guild: "g1", DiscordID: "123", Key: c.alice.PublicKey(), Kind: evHand, Evidence: r.ClaimID}
	h.Sig = c.alice.Sign(h.signingBytes())
	raw, _ = json.Marshal(h)
	if c.o.ingestLinkUnlink("g1", raw) {
		t.Fatal("a hand unlink with a Discord id was stored")
	}
	// Per-account cap: 16, and an account at it can claim no more.
	for i := 0; i < 20; i++ {
		x := linkUnlink{V: 1, Guild: "g1", Key: c.bob.PublicKey(), Kind: evHand, Evidence: hex.EncodeToString(bytes.Repeat([]byte{byte(i)}, 16))}
		x.Sig = c.bob.Sign(x.signingBytes())
		xr, _ := json.Marshal(x)
		c.o.ingestLinkUnlink("g1", xr)
	}
	if n := c.o.store.CountLinkUnlinks("g1", c.bob.Fingerprint()); n != maxLinkUnlinksPerAccount {
		t.Fatalf("Bob holds %d unlinks, want the cap of %d", n, maxLinkUnlinksPerAccount)
	}
	rb, err := c.b.ChronicleLinkClaim("g1", c.chronID(), 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if c.o.ingestLinkClaim("g1", claimRaw(t, c.b, rb.ClaimID)) {
		t.Fatal("an account at its unlink cap made a claim")
	}
	// An unlink from an account the guild never seated is not stored.
	stranger := mustID(t)
	sx := linkUnlink{V: 1, Guild: "g1", Key: stranger.PublicKey(), Kind: evHand, Evidence: strings.Repeat("a", 32)}
	sx.Sig = stranger.Sign(sx.signingBytes())
	sr, _ := json.Marshal(sx)
	if c.o.ingestLinkUnlink("g1", sr) {
		t.Fatal("an unlink from a stranger was stored")
	}
}

// ---- confirming ----

func TestChronLinkConfirmRefusals(t *testing.T) {
	c := newLinkCast(t)
	ra := c.claim(t, c.a, 1, "grace")
	rb := c.claim(t, c.b, 1, "grace")

	// Another pending claim on the persona: a conflict, refused.
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(ra.ClaimID), ra.ClaimID, basisWord, "", ""); err == nil {
		t.Fatal("confirmed while another claim on the persona was pending")
	}
	// A pasted post carrying the other claim's code.
	paste := "hi! CONCORD-LINK " + rb.Code
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(ra.ClaimID), ra.ClaimID, basisPost, paste, "https://discord.com/channels/1/2/3"); err == nil {
		t.Fatal("confirmed from a post carrying another claim's code")
	}
	// No code at all.
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(ra.ClaimID), ra.ClaimID, basisPost, "it's me", "https://discord.com/channels/1/2/3"); err == nil {
		t.Fatal("confirmed from a post carrying no code")
	}
	declined := c.holder(rb.ClaimID)
	if err := c.o.ChronicleLinkDecline("g1", declined, rb.ClaimID); err != nil {
		t.Fatal(err)
	}
	// The decline is in the name's History, and in no other name's.
	if h, _ := c.o.ChronicleNameHistory("g1", 1); !hasDecline(h, declined) {
		t.Fatalf("History has no decline: %+v", h)
	}
	if h, _ := c.o.ChronicleNameHistory("g1", 0); len(h) != 0 {
		t.Fatalf("ada's History has grace's decline: %+v", h)
	}
	// With an author map, a link from another server is refused.
	amap := authorMap{Chronicle: c.chronID(), DiscordServer: "555", Authors: []authorMapEntry{
		{Index: 0, Key: "id:100", Name: "ada"}, {Index: 1, Key: "id:200", Name: "grace"}, {Index: 2, Key: "id:300", Name: "linus"}}}
	mraw, _ := json.Marshal(amap)
	if err := c.o.store.SaveLinkAuthorMap("g1", mraw); err != nil {
		t.Fatal(err)
	}
	paste = "CONCORD-LINK " + strings.ToLower(ra.Code)
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(ra.ClaimID), ra.ClaimID, basisPost, paste, "https://discord.com/channels/999/2/3"); err == nil {
		t.Fatal("confirmed from a message link in another server")
	}
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(ra.ClaimID), ra.ClaimID, basisPost, paste, "https://evil.example/channels/555/2/3"); err == nil {
		t.Fatal("confirmed from a link that is not Discord's")
	}
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(ra.ClaimID), ra.ClaimID, basisSelf, "", ""); err == nil {
		t.Fatal("confirmed a member's claim as the owner's own")
	}
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(ra.ClaimID), ra.ClaimID, basisPost, paste, "https://discord.com/channels/555/2/3"); err != nil {
		t.Fatalf("an honest post confirm: %v", err)
	}
	v := c.o.guildLinkView("g1")
	l := v.Links[1]
	if l.KeyFpr != c.alice.Fingerprint() || l.Evidence.Basis != basisPost || l.Evidence.Post != "555/2/3" || l.Entry.DiscordID != "200" {
		t.Fatalf("the link recorded %+v", l)
	}
	// Bob's declined claim says so on Bob's card once he has the table: the
	// name went to someone else (MIGRATION-DISCORD 2.18).
	c.b.ingestLinkTable("g1", tableRaw(t, c.o))
	mine, _ := c.b.ChronicleLinkMine("g1")
	if len(mine) != 1 || mine[0].State != "other" {
		t.Fatalf("Bob's card: %+v", mine)
	}
	// A second claim on a linked persona by another key is refused at confirm.
	rb2 := c.claim(t, c.b, 1, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(rb2.ClaimID), rb2.ClaimID, basisWord, "", ""); err == nil {
		t.Fatal("confirmed a second key on a linked persona")
	}
	// Same Discord account (per the map) on another persona, another key.
	amap.Authors[2].Key = "id:200"
	mraw, _ = json.Marshal(amap)
	_ = c.o.store.SaveLinkAuthorMap("g1", mraw)
	rb3 := c.claim(t, c.b, 2, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(rb3.ClaimID), rb3.ClaimID, basisWord, "", ""); err == nil {
		t.Fatal("confirmed another key on a Discord account already linked")
	}
}

func TestChronLinkSelfLeavesProfileUntouched(t *testing.T) {
	c := newLinkCast(t)
	beforeProfile, _ := json.Marshal(c.o.selfStoredProfile())
	beforeRec, _, _ := c.o.store.ProfileRecord(c.owner.Fingerprint())
	r := c.claim(t, c.o, 1, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(r.ClaimID), r.ClaimID, basisWord, "", ""); err == nil {
		t.Fatal("the owner's own claim was confirmed on his word, not as his own")
	}
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(r.ClaimID), r.ClaimID, basisSelf, "", ""); err != nil {
		t.Fatal(err)
	}
	if linkedTo(c.o, 1) != c.owner.Fingerprint() {
		t.Fatal("not linked")
	}
	afterProfile, _ := json.Marshal(c.o.selfStoredProfile())
	afterRec, _, _ := c.o.store.ProfileRecord(c.owner.Fingerprint())
	if !bytes.Equal(beforeProfile, afterProfile) || !bytes.Equal(beforeRec, afterRec) {
		t.Fatal("linking himself changed the owner's profile")
	}
	// The self basis on another key's entry is dropped by every reader.
	t0, _ := decodeLinkTable(tableRaw(t, c.o))
	ra := c.claim(t, c.a, 2, "")
	cl, _ := decodeLinkClaim(claimRaw(t, c.a, ra.ClaimID))
	t0.Seq = 40
	t0.Links = append(t0.Links, linkEntry{Author: 2, Key: c.alice.PublicKey(), Evidence: []linkEvidence{{
		Kind: evHand, ID: cl.ID, Accept: cl.Sig, Confirmed: 1, ConfirmedBy: "owner", Basis: basisSelf}}})
	raw, _ := encodeLinkTable(t0, c.owner.Sign)
	if !c.b.ingestLinkTable("g1", raw) {
		t.Fatal("ingest")
	}
	if linkedTo(c.b, 2) != "" {
		t.Fatal("a member's entry labelled as the owner's own was honoured")
	}
	if linkedTo(c.b, 1) != c.owner.Fingerprint() {
		t.Fatal("the owner's own link was lost")
	}
}

// ---- text the owner pastes ----

func TestChronLinkPastedText(t *testing.T) {
	code := "ABCDE-FGHIJ-KLMNO-PQRS2"
	for _, in := range []string{
		"CONCORD-LINK " + code,
		"hey it's me\nconcord-link " + strings.ToLower(code) + " ok",
		"CONCORD-LINK: ABCDEFGHIJKLMNOPQRS2",
	} {
		got := extractLinkCodes(in)
		if len(got) != 1 || got[0] != code {
			t.Fatalf("%q -> %v", in, got)
		}
	}
	if got := extractLinkCodes("ABCDE-FGHIJ-KLMNO-PQRS2"); len(got) != 0 {
		t.Fatal("a bare code without the marker was taken")
	}
	for in, want := range map[string]string{
		"https://discord.com/channels/123/456/789":      "123/456/789",
		"https://ptb.discord.com/channels/123/456/789/": "123/456/789",
		"https://discordapp.com/channels/@me/456/789":   "",
		" https://canary.discord.com/channels/1/2/3 ":   "1/2/3",
	} {
		_, post, err := parseDiscordMessageLink(in)
		if err != nil || post != want {
			t.Fatalf("%q -> %q, %v", in, post, err)
		}
	}
	for _, bad := range []string{"", "http://discord.com/channels/1/2/3", "https://discord.com.evil/channels/1/2/3",
		"https://discord.com/channels/1/2", "https://discord.com/channels/1/2/3?x", "javascript:alert(1)"} {
		if _, _, err := parseDiscordMessageLink(bad); err == nil {
			t.Fatalf("%q was taken as a Discord message link", bad)
		}
	}
	for _, bad := range []string{"Malik", "a\nb", "x‮y", strings.Repeat("a", 65)} {
		if validDiscordName(bad) {
			t.Fatalf("%q passed as a Discord name", bad)
		}
	}
}

// ---- sync carries every record, raw ----

func TestChronLinkRecordsTravelInSync(t *testing.T) {
	c := newLinkCast(t)
	r := c.claim(t, c.a, 0, "ada")
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(r.ClaimID), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	rb, _ := c.b.ChronicleLinkClaim("g1", c.chronID(), 1, "")
	_ = rb
	// The third peer was offline throughout and hears it all from Bob.
	chen := mustID(t)
	x := linkSvc(t, chen, c.owner, c.archive, c.owner, c.alice, c.bob, chen)
	c.b.applySyncedLinks("g1", tableRaw(t, c.o), nil, nil, nil)
	src := syncSource{}
	src.linkTable, src.linkClaims, src.linkUnlinks, src.linkLooks = c.b.linkRecordsForSync("g1")
	if !bytes.Equal(src.linkTable, tableRaw(t, c.o)) {
		t.Fatal("the table is not served as the bytes the owner signed")
	}
	x.applySyncedLinks("g1", src.linkTable, src.linkClaims, src.linkUnlinks, src.linkLooks)
	if linkedTo(x, 0) != c.alice.Fingerprint() {
		t.Fatal("the offline peer does not see the link")
	}
	links, _ := x.ChronicleLinks("g1")
	if len(links) != 1 || links[0].Basis != basisWord || !links[0].Seated {
		t.Fatalf("links: %+v", links)
	}
	// Pending claims are not shown to anyone but the claimant and the owner.
	if mine, _ := x.ChronicleLinkMine("g1"); len(mine) != 0 {
		t.Fatalf("Chen is shown someone else's claim: %+v", mine)
	}
	if _, err := x.ChronicleLinkQueue("g1"); err == nil {
		t.Fatal("a member read the owner's queue")
	}
	// The digest inventory makes a second round send nothing new.
	d := sourceDigest(func() syncSource {
		s := syncSource{}
		s.linkTable, s.linkClaims, s.linkUnlinks, s.linkLooks = x.linkRecordsForSync("g1")
		return s
	}())
	if d.LinkTable != digestRaw(src.linkTable) {
		t.Fatal("the requester's digest does not name the table it holds")
	}
}

// ---- decoders under hostile input ----

func FuzzDecodeLinkTable(f *testing.F) {
	owner := fixedID(f, 3)
	raw, _ := encodeLinkTable(linkTable{V: 1, Guild: "g1", Chronicle: strings.Repeat("a", 64), Seq: 1,
		Signer: owner.Fingerprint(), SignerKey: owner.PublicKey()}, owner.Sign)
	f.Add(raw)
	f.Add([]byte(`{"sig":"x"}`))
	f.Add([]byte(`,"sig":""}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		if tb, err := decodeLinkTable(b); err == nil {
			_ = entryShapeOK(linkEntry{}, 3)
			_ = tb.Look
		}
	})
}

func FuzzDecodeLinkClaim(f *testing.F) {
	f.Add([]byte(`{"v":1,"guild":"g","id":"00000000000000000000000000000000"}`))
	f.Fuzz(func(t *testing.T, b []byte) { _, _ = decodeLinkClaim(b) })
}

func FuzzDecodeLinkUnlink(f *testing.F) {
	f.Add([]byte(`{"v":1,"guild":"g","kind":"hand","evidence":"00000000000000000000000000000000"}`))
	f.Fuzz(func(t *testing.T, b []byte) { _, _ = decodeLinkUnlink(b) })
}

func FuzzExtractLinkCodes(f *testing.F) {
	f.Add("CONCORD-LINK ABCDE-FGHIJ-KLMNO-PQRS2")
	f.Fuzz(func(t *testing.T, s string) {
		for _, c := range extractLinkCodes(s) {
			if len(c) != 23 {
				t.Fatalf("code %q", c)
			}
		}
	})
}

// The owner's self link rests on his word alone, so he gets one old name:
// once linked, the core refuses him a claim on another, and a claim he made
// on another before linking cannot be confirmed as his own.
func TestChronLinkOwnerOneSelfLink(t *testing.T) {
	c := newLinkCast(t)
	early := c.claim(t, c.o, 1, "")
	r := c.claim(t, c.o, 0, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(r.ClaimID), r.ClaimID, basisSelf, "", ""); err != nil {
		t.Fatalf("self confirm: %v", err)
	}
	if _, err := c.o.ChronicleLinkClaim("g1", c.chronID(), 1, ""); err == nil {
		t.Fatal("the owner claimed a second old name after linking one")
	}
	if err := c.o.ChronicleLinkConfirm("g1", c.holder(early.ClaimID), early.ClaimID, basisSelf, "", ""); err == nil {
		t.Fatal("the owner confirmed a second self link")
	}
	if linkedTo(c.o, 1) != "" {
		t.Fatal("author 1 is linked")
	}
}
