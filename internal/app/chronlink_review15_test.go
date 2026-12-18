package app

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/store"
)

// The fixes for review 15 (Q1 to Q5), checked from the side of the behaviour
// they promise rather than of the hole they close.

// signClaim is a claim by id on author, signed by key, made at at.
func signClaim(t *testing.T, c *linkCast, id *identity.Identity, claimID string, author int, at int64) []byte {
	t.Helper()
	m, _, _ := c.o.guildChronicle("g1")
	a := m.Authors[author]
	ph := portraitHash(a.Avatar)
	cl := linkClaim{V: 1, Guild: "g1", ID: claimID, Key: id.PublicKey(), Name: a.Name,
		Portrait: hex.EncodeToString(ph[:]), Chronicle: c.chronID(), Author: author, At: at}
	cl.Sig = id.Sign(cl.signingBytes())
	raw, err := json.Marshal(cl)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func signUnlink(t *testing.T, id *identity.Identity, claimID string) []byte {
	t.Helper()
	u := linkUnlink{V: 1, Guild: "g1", Key: id.PublicKey(), Kind: evHand, Evidence: claimID}
	u.Sig = id.Sign(u.signingBytes())
	raw, _ := json.Marshal(u)
	return raw
}

// Q1: two keys may hold claims with one id. Neither can spend the other's,
// and the owner confirms the one he names, by member and id.
func TestChronLinkClaimIDsAreKeyed(t *testing.T) {
	c := newLinkCast(t)
	res, err := c.a.ChronicleLinkClaim("g1", c.chronID(), 0, "")
	if err != nil {
		t.Fatal(err)
	}
	alices := claimRaw(t, c.a, res.ClaimID)
	squat := signClaim(t, c, c.mallory, res.ClaimID, 2, time.Now().Unix())

	if !c.o.ingestLinkClaim("g1", squat) || !c.o.ingestLinkClaim("g1", alices) {
		t.Fatal("both claims must be stored, each under its own key")
	}
	if q, _ := c.o.ChronicleLinkQueue("g1"); len(q) != 2 {
		t.Fatalf("queue holds %d claims, want 2", len(q))
	}
	// Mallory withdraws his: Alice's is untouched.
	if !c.o.ingestLinkUnlink("g1", signUnlink(t, c.mallory, res.ClaimID)) {
		t.Fatal("Mallory's unlink was refused")
	}
	q, _ := c.o.ChronicleLinkQueue("g1")
	if len(q) != 1 || q[0].Member != c.alice.Fingerprint() {
		t.Fatalf("after Mallory's withdrawal the queue is %+v, want Alice's claim alone", q)
	}
	// Naming the wrong member refuses; the right one links Alice.
	if err := c.o.ChronicleLinkConfirm("g1", c.mallory.Fingerprint(), res.ClaimID, basisWord, "", ""); err == nil {
		t.Fatal("confirmed Mallory's withdrawn claim")
	}
	if err := c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), res.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	if linkedTo(c.o, 0) != c.alice.Fingerprint() {
		t.Fatal("Alice is not linked")
	}
}

// Q1, the decline: it spends the named key's claim only.
func TestChronLinkDeclineIsKeyed(t *testing.T) {
	c := newLinkCast(t)
	res, err := c.a.ChronicleLinkClaim("g1", c.chronID(), 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if !c.o.ingestLinkClaim("g1", signClaim(t, c, c.mallory, res.ClaimID, 2, time.Now().Unix())) ||
		!c.o.ingestLinkClaim("g1", claimRaw(t, c.a, res.ClaimID)) {
		t.Fatal("claims refused")
	}
	if err := c.o.ChronicleLinkDecline("g1", c.mallory.Fingerprint(), res.ClaimID); err != nil {
		t.Fatal(err)
	}
	q, _ := c.o.ChronicleLinkQueue("g1")
	if len(q) != 1 || q[0].Member != c.alice.Fingerprint() {
		t.Fatalf("declining Mallory's claim touched Alice's: %+v", q)
	}
	tbl, _ := decodeLinkTable(tableRaw(t, c.o))
	if len(tbl.Declined) != 1 || tbl.Declined[0].Member != c.mallory.Fingerprint() || tbl.Declined[0].At <= 0 {
		t.Fatalf("declined entry: %+v", tbl.Declined)
	}
}

// Q3: with the guild's unlink cap full of unlinks that name nothing, a linked
// member's Leave this persona is still stored, by her client and by others,
// and an unlink naming nothing is still refused.
func TestChronLinkFullUnlinkCapStillTakesWithdrawals(t *testing.T) {
	c := newLinkCast(t)
	r := c.claim(t, c.a, 0, "")
	pending := c.claim(t, c.b, 1, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	table := tableRaw(t, c.o)
	for _, s := range []*Service{c.a, c.b, c.o} {
		s.ingestLinkTable("g1", table)
		fillUnlinkTable(t, s, "g1")
	}
	if err := c.a.ChronicleLinkWithdraw("g1", r.ClaimID); err != nil {
		t.Fatalf("Leave this persona failed with the cap full: %v", err)
	}
	if !c.b.ingestLinkUnlink("g1", signUnlink(t, c.alice, r.ClaimID)) {
		t.Fatal("Bob refused Alice's withdrawal of a living link")
	}
	if linkedTo(c.b, 0) != "" {
		t.Fatal("Bob still shows Alice linked")
	}
	// Withdrawing a pending claim held from that key is exempt too.
	if !c.o.ingestLinkUnlink("g1", signUnlink(t, c.bob, pending.ClaimID)) {
		t.Fatal("the owner refused Bob's withdrawal of his pending claim")
	}
	// An unlink naming nothing held is what the cap bounds.
	if c.b.ingestLinkUnlink("g1", signUnlink(t, c.mallory, strings.Repeat("ab", 16))) {
		t.Fatal("an unlink naming nothing was stored past the guild cap")
	}
}

// Q2, as decided: the owner's unlink lasts until he restores it; the member's
// Leave this persona after it is final, whatever edition comes later.
func TestChronLinkLeaveAfterOwnerUnlinkIsFinal(t *testing.T) {
	c := newLinkCast(t)
	r := c.claim(t, c.a, 0, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	first, _ := decodeLinkTable(tableRaw(t, c.o))
	c.a.ingestLinkTable("g1", tableRaw(t, c.o))
	if err := c.o.ChronicleLinkRemove("g1", 0); err != nil {
		t.Fatal(err)
	}
	c.a.ingestLinkTable("g1", tableRaw(t, c.o))
	mine, _ := c.a.ChronicleLinkMine("g1")
	if len(mine) != 1 || mine[0].State != "unlinked" || mine[0].ClaimID != r.ClaimID {
		t.Fatalf("Alice's card: %+v", mine)
	}
	if err := c.a.ChronicleLinkWithdraw("g1", r.ClaimID); err != nil {
		t.Fatalf("Leave after the owner's unlink: %v", err)
	}
	if mine, _ := c.a.ChronicleLinkMine("g1"); len(mine) != 1 || mine[0].State != "withdrawn" {
		t.Fatalf("after leaving: %+v", mine)
	}
	for _, u := range unlinkRaws(t, c.a) {
		c.b.ingestLinkUnlink("g1", u)
	}
	again := first
	again.Seq = 9
	raw, err := encodeLinkTable(again, c.owner.Sign)
	if err != nil {
		t.Fatal(err)
	}
	c.b.ingestLinkTable("g1", raw)
	if linkedTo(c.b, 0) != "" {
		t.Fatal("an edition restoring the evidence linked Alice after she left")
	}
}

// Q4: an edition older than one already seen from the same signer is
// refused, and the owner's next edition beats every one he signed.
func TestChronLinkTableSeqHighWater(t *testing.T) {
	c := newLinkCast(t)
	r := c.claim(t, c.a, 0, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	old := tableRaw(t, c.o)
	if err := c.o.ChronicleLinkRemove("g1", 0); err != nil {
		t.Fatal(err)
	}
	newer, _ := decodeLinkTable(tableRaw(t, c.o))
	c.b.ingestLinkTable("g1", old)
	c.b.ingestLinkTable("g1", tableRaw(t, c.o))
	if c.b.ingestLinkTable("g1", old) {
		t.Fatal("an older edition was taken back")
	}
	if seq, _, ok := c.b.store.LinkTableSeq("g1", c.owner.Fingerprint()); !ok || seq != newer.Seq {
		t.Fatalf("high-water %d, want %d", seq, newer.Seq)
	}
}

// Q5: a claim is good for 90 days from its signed time; a declined claim is
// refused durably, after the entry has left the table's list; and the list
// drops only expired entries.
func TestChronLinkDeclinedStaysDeclined(t *testing.T) {
	c := newLinkCast(t)
	now := time.Now().Unix()
	if c.o.ingestLinkClaim("g1", signClaim(t, c, c.alice, strings.Repeat("01", 16), 0, now-maxLinkClaimAge-60)) {
		t.Fatal("a claim past 90 days was stored")
	}
	if c.o.ingestLinkClaim("g1", signClaim(t, c, c.alice, strings.Repeat("02", 16), 0, now+2*maxLinkClaimSkew)) {
		t.Fatal("a claim dated two days ahead was stored")
	}

	r := c.claim(t, c.a, 0, "")
	raw := claimRaw(t, c.o, r.ClaimID)
	c.b.ingestLinkClaim("g1", raw)
	if err := c.o.ChronicleLinkDecline("g1", c.alice.Fingerprint(), r.ClaimID); err != nil {
		t.Fatal(err)
	}
	declined, _ := decodeLinkTable(tableRaw(t, c.o))
	c.b.ingestLinkTable("g1", tableRaw(t, c.o))
	// A later edition without the entry (as if it had fallen off the list).
	later := declined
	later.Seq++
	later.Declined = nil
	lraw, _ := encodeLinkTable(later, c.owner.Sign)
	if !c.b.ingestLinkTable("g1", lraw) {
		t.Fatal("the later edition was refused")
	}
	if c.b.ingestLinkClaim("g1", raw) {
		t.Fatal("a declined claim came back once its entry left the list")
	}
	if mine, _ := c.a.ChronicleLinkMine("g1"); len(mine) != 1 || mine[0].State != "declined" {
		c.a.ingestLinkTable("g1", tableRaw(t, c.o))
		if mine, _ := c.a.ChronicleLinkMine("g1"); len(mine) != 1 || mine[0].State != "declined" {
			t.Fatalf("Alice's card: %+v", mine)
		}
	}

	// The list: full of fresh entries, the oldest makes room, so the owner's
	// Decline always works (review of slice 4, 2); expired entries are
	// dropped first.
	r2 := c.claim(t, c.a, 1, "")
	full := declined
	full.Seq = 50
	full.Declined = nil
	for i := 0; i < maxLinkDeclined; i++ {
		full.Declined = append(full.Declined, linkDecline{Member: c.bob.Fingerprint(), ID: fmt.Sprintf("%032x", i), At: now})
	}
	fraw, _ := encodeLinkTable(full, c.owner.Sign)
	if !c.o.ingestLinkTable("g1", fraw) {
		t.Fatal("ingest full")
	}
	if err := c.o.ChronicleLinkDecline("g1", c.alice.Fingerprint(), r2.ClaimID); err != nil {
		t.Fatalf("a full list refused the owner's decline: %v", err)
	}
	if tbl, _ := decodeLinkTable(tableRaw(t, c.o)); len(tbl.Declined) != maxLinkDeclined || tbl.Declined[len(tbl.Declined)-1].ID != r2.ClaimID {
		t.Fatalf("the decline did not take the oldest one's place: %d", len(tbl.Declined))
	}
	c.a.ingestLinkTable("g1", tableRaw(t, c.o))
	r2 = c.claim(t, c.a, 1, "")
	full.Declined = full.Declined[:maxLinkDeclined]
	for i := range full.Declined {
		full.Declined[i].At = now - maxLinkClaimAge - 60
	}
	full.Seq = 60
	fraw, _ = encodeLinkTable(full, c.owner.Sign)
	if !c.o.ingestLinkTable("g1", fraw) {
		t.Fatal("ingest expired")
	}
	if err := c.o.ChronicleLinkDecline("g1", c.alice.Fingerprint(), r2.ClaimID); err != nil {
		t.Fatalf("expired entries were not dropped: %v", err)
	}
	if tbl, _ := decodeLinkTable(tableRaw(t, c.o)); len(tbl.Declined) != 1 {
		t.Fatalf("declined list holds %d, want 1", len(tbl.Declined))
	}
}

// Q3, the inventory: past maxDigestLinkUnlinks it is a fixed set of bucket
// digests, and one unlink more changes one bucket.
func TestChronLinkUnlinkInventoryBounded(t *testing.T) {
	var raws []json.RawMessage
	for i := 0; i < 5000; i++ {
		raws = append(raws, json.RawMessage(fmt.Sprintf(`{"n":%d}`, i)))
	}
	each, buckets := digestLinkUnlinks(raws)
	if each != nil || len(buckets) != linkUnlinkBuckets {
		t.Fatalf("inventory: %d digests, %d buckets", len(each), len(buckets))
	}
	more := append(append([]json.RawMessage(nil), raws...), json.RawMessage(`{"n":"new"}`))
	_, b2 := digestLinkUnlinks(more)
	diff := 0
	for i := range buckets {
		if buckets[i] != b2[i] {
			diff++
		}
	}
	if diff != 1 {
		t.Fatalf("one new unlink changed %d buckets", diff)
	}
	if e, b := digestLinkUnlinks(raws[:10]); len(e) != 10 || b != nil {
		t.Fatal("a small inventory is per unlink")
	}
}

// R1: an account with 8 fresh declines can make no new claim, on any client;
// a full list's error tells the owner what works.
func TestChronLinkDeclinesPerAccountCapped(t *testing.T) {
	c := newLinkCast(t)
	now := time.Now().Unix()
	tbl := linkTable{V: 1, Guild: "g1", Chronicle: c.chronID(), Seq: 1,
		Signer: c.owner.Fingerprint(), SignerKey: c.owner.PublicKey(), Links: []linkEntry{}}
	for i := 0; i < maxLinkDeclinesPerAccount; i++ {
		tbl.Declined = append(tbl.Declined, linkDecline{Member: c.mallory.Fingerprint(), ID: fmt.Sprintf("%032x", i+1), At: now})
	}
	raw, _ := encodeLinkTable(tbl, c.owner.Sign)
	if !c.b.ingestLinkTable("g1", raw) {
		t.Fatal("ingest")
	}
	if c.b.ingestLinkClaim("g1", signClaim(t, c, c.mallory, strings.Repeat("cd", 16), 0, now)) {
		t.Fatal("an account declined 8 times made a new claim")
	}
	// Seven fresh and one expired: the expired one does not count.
	tbl.Declined[0].At = now - maxLinkClaimAge - 60
	tbl.Seq = 2
	raw, _ = encodeLinkTable(tbl, c.owner.Sign)
	if !c.b.ingestLinkTable("g1", raw) || !c.b.ingestLinkClaim("g1", signClaim(t, c, c.mallory, strings.Repeat("cd", 16), 0, now)) {
		t.Fatal("an expired decline still counted")
	}

	// The full list: 32 accounts' worth; the error names what works.
	full := linkTable{V: 1, Guild: "g1", Chronicle: c.chronID(), Seq: 1,
		Signer: c.owner.Fingerprint(), SignerKey: c.owner.PublicKey(), Links: []linkEntry{}}
	for i := 0; i < maxLinkDeclined; i++ {
		full.Declined = append(full.Declined, linkDecline{Member: c.bob.Fingerprint(), ID: fmt.Sprintf("%032x", i+1), At: now})
	}
	fraw, _ := encodeLinkTable(full, c.owner.Sign)
	if !c.o.ingestLinkTable("g1", fraw) {
		t.Fatal("ingest full")
	}
	// The owner's Decline is never refused for a full list (review of slice
	// 4, 2): the oldest decline makes room.
	r := c.claim(t, c.a, 0, "")
	if err := c.o.ChronicleLinkDecline("g1", c.alice.Fingerprint(), r.ClaimID); err != nil {
		t.Fatalf("full list: %v", err)
	}
	if tbl, _ := decodeLinkTable(tableRaw(t, c.o)); len(tbl.Declined) != maxLinkDeclined {
		t.Fatalf("declined list holds %d", len(tbl.Declined))
	}
}

// R2: expiry is read from the signed time, never recorded. The claimant is
// told, the owner's queue shows it for a few days, nothing is spent.
func TestChronLinkExpiryIsNeverRecorded(t *testing.T) {
	c := newLinkCast(t)
	now := time.Now().Unix()
	seed := func(s *Service, id string, at int64) []byte {
		raw := signClaim(t, c, c.alice, id, 0, at)
		if ok, err := s.store.SaveLinkClaim(store.LinkClaimRow{ClaimID: id, GuildID: "g1", KeyFpr: c.alice.Fingerprint(), Raw: raw, Created: at}, 4, 256); err != nil || !ok {
			t.Fatalf("seed: %v %v", ok, err)
		}
		return raw
	}
	recent := strings.Repeat("e1", 16)
	raw := seed(c.a, recent, now-maxLinkClaimAge-3600)
	_ = c.a.store.KeepOwnLinkClaim("g1", recent, raw, now)
	seed(c.o, recent, now-maxLinkClaimAge-3600)
	mine, _ := c.a.ChronicleLinkMine("g1")
	if len(mine) != 1 || mine[0].State != "expired" {
		t.Fatalf("Alice's list: %+v", mine)
	}
	q, _ := c.o.ChronicleLinkQueue("g1")
	if len(q) != 1 || !q[0].Expired {
		t.Fatalf("owner's queue: %+v", q)
	}
	if err := c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), recent, basisWord, "", ""); err == nil {
		t.Fatal("an expired claim was confirmed")
	}
	for _, s := range []*Service{c.a, c.o} {
		if why := s.store.LinkSpent("g1", c.alice.Fingerprint(), recent); why != "" {
			t.Fatalf("expiry was recorded: %q", why)
		}
	}
	// Asking again works at once: the stale row does not hold a place.
	if _, err := c.a.ChronicleLinkClaim("g1", c.chronID(), 0, ""); err != nil {
		t.Fatalf("asking again: %v", err)
	}
	// Past the few days shown, the row goes, and nothing is marked.
	old := strings.Repeat("e2", 16)
	seed(c.o, old, now-maxLinkClaimAge-linkExpiredShown-3600)
	if q, _ := c.o.ChronicleLinkQueue("g1"); len(q) != 1 {
		t.Fatalf("queue after the shown days: %+v", q)
	}
	if rows, _ := c.o.store.LinkClaims("g1"); len(rows) != 1 {
		t.Fatalf("rows: %d", len(rows))
	}
	if c.o.store.LinkSpent("g1", c.alice.Fingerprint(), old) != "" {
		t.Fatal("a dropped stale claim was marked")
	}
}

// R3: an account's unlinks, pending claims and living evidence stay within
// 16, so no account ever holds more than 16 unlinks.
func TestChronLinkCommitmentsCapped(t *testing.T) {
	c := newLinkCast(t)
	for i := 0; i < maxLinkUnlinksPerAccount-1; i++ {
		ok, err := c.o.store.SaveLinkUnlink(store.LinkUnlinkRow{GuildID: "g1", KeyFpr: c.alice.Fingerprint(),
			Kind: evHand, Evidence: fmt.Sprintf("%032x", i), Raw: []byte("x")}, maxLinkUnlinksPerAccount, maxLinkUnlinksPerGuild)
		if err != nil || !ok {
			t.Fatal(err)
		}
	}
	now := time.Now().Unix()
	if c.o.ingestLinkClaim("g1", signClaim(t, c, c.alice, strings.Repeat("aa", 16), 0, now)) {
		t.Fatal("15 unlinks and a claim would leave no unlink in reserve")
	}
	c2 := newLinkCast(t)
	for i := 0; i < maxLinkUnlinksPerAccount-3; i++ {
		_, _ = c2.o.store.SaveLinkUnlink(store.LinkUnlinkRow{GuildID: "g1", KeyFpr: c2.alice.Fingerprint(),
			Kind: evHand, Evidence: fmt.Sprintf("%032x", i), Raw: []byte("x")}, maxLinkUnlinksPerAccount, maxLinkUnlinksPerGuild)
	}
	for i := 0; i < 2; i++ {
		if !c2.o.ingestLinkClaim("g1", signClaim(t, c2, c2.alice, fmt.Sprintf("%032x", 100+i), i, now)) {
			t.Fatalf("claim %d with 13 unlinks was refused", i)
		}
	}
	if c2.o.ingestLinkClaim("g1", signClaim(t, c2, c2.alice, fmt.Sprintf("%032x", 200), 2, now)) {
		t.Fatal("13 unlinks and 3 claims reached 16")
	}
}
