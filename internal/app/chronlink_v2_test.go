package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/store"
)

// Persona ids, consent v2 and the chained table (docs/MIGRATION-DISCORD.md
// 4.2, 4.3, 4.5; slice 2 of 11.2), each with the case that tries to break
// it. The model properties are in chronlink_v2_prop_test.go.

// ---- golden vectors ----

func TestConsentV2GoldenVectors(t *testing.T) {
	key := fixedID(t, 7)
	consentID := bytes.Repeat([]byte{0xab}, 16)
	pid := bytes.Repeat([]byte{0x5a}, 16)
	sum := func(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

	cs := consentSigningBytes("guild-1", pid, "Malikovnikov's Rule", portraitHash(""), consentID, key.PublicKey(), 1797163200, nil)
	if !bytes.HasPrefix(cs, append([]byte{0, 0, 0, byte(len(consentV2Domain))}, consentV2Domain...)) {
		t.Fatalf("consent string does not start with its length-prefixed domain: %x", cs[:8])
	}
	// The offer id is the last field, empty when there is none.
	if !bytes.HasSuffix(cs, []byte{0, 0, 0, 0}) {
		t.Fatal("the absent offer is not an empty last field")
	}
	checkGolden(t, "consent v2 string", sum(cs), goldenConsentV2)

	k := bytes.Repeat([]byte{0x11}, 32)
	r := personaSalt(k, "discord", "1000", "111")
	checkGolden(t, "persona salt", hex.EncodeToString(r), goldenSalt)
	checkGolden(t, "commitment", personaCommit(r, "discord", "1000", "111"), goldenCommit)
	checkGolden(t, "pid", PersonaID(k, "discord", "1000", "111"), goldenPid)

	a := linkTable{V: 1, Guild: "guild-1", Chronicle: strings.Repeat("c", 64), Seq: 3,
		Signer: key.Fingerprint(), SignerKey: key.PublicKey(), Links: []linkEntry{}}
	b := a
	b.IDs = []linkID{{Author: 0, Pid: hex.EncodeToString(pid), C: personaCommit(r, "discord", "1000", "111")}}
	rawA, err := encodeLinkTable(a, key.Sign)
	if err != nil {
		t.Fatal(err)
	}
	rawB, err := encodeLinkTable(b, key.Sign)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "table with ids", sum(rawB), goldenTableIDs)
	fork, err := encodeLinkFork("guild-1", rawB, rawA)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "fork record", sum(fork), goldenFork)
	if _, x, y, err := decodeLinkFork(fork); err != nil || x.Seq != 3 || y.Seq != 3 {
		t.Fatalf("the golden fork does not verify: %v", err)
	}
	// The v1 table without the new fields is byte for byte what it was.
	checkGolden(t, "table", sum(rawA), goldenTable)
}

const (
	goldenConsentV2 = "b20555f88703300b0a5f9ed8e4fb7d8a444ce5bccdb9db68a5714fcf64996340"
	goldenSalt      = "32b47e5c505b58828f5816b23e20ec9b"
	goldenCommit    = "d6bf0c79883f57f796df9057d038a8f459cdabad65a96b212e46ef0f452803fe"
	goldenPid       = "ed11a720f75ee30a9243f25b2e6bb099"
	goldenTableIDs  = "de2e04d233c6a60194ac76fc46274b77fdda72f48d95617ddb3d57b68db80cfe"
	goldenFork      = "842fc57f7f160b7410657f9f4ceae5ba985e68389652205b0c30a7a2284b2660"
)

// ---- a cast with twins ----

// twinCast: an archive of ada and two authors called "Deleted User" with
// the same (no) portrait, which the export knows as three accounts. The
// owner located the export, so his device gives every author an id.
func twinCast(t *testing.T) *linkCast {
	t.Helper()
	return twinCastOf(t, &linkCast{owner: mustID(t), alice: mustID(t), bob: mustID(t), mallory: mustID(t)})
}

func twinCastOf(t *testing.T, c *linkCast) *linkCast {
	t.Helper()
	builder := chronicleTestService(t, c.owner, c.owner)
	authors := []chronicleAuthor{{Name: "ada"}, {Name: "Deleted User"}, {Name: "Deleted User"}}
	var msgs []chronicleMessage
	for i := 0; i < 9; i++ {
		msgs = append(msgs, chronicleMessage{ID: "t" + string(rune('a'+i)), Author: i % 3, Nano: 1_300_000_000_000_000_000 + int64(i)*1_000_000_000, Content: "hello"})
	}
	raw, _, err := builder.buildChronicle("g1", "the old forum", "", []chronicleChannel{{ID: "src-general", Name: "general", Type: "text"}},
		authors, map[string][]chronicleMessage{"src-general": msgs}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	c.archive = raw
	all := []*identity.Identity{c.owner, c.alice, c.bob, c.mallory}
	c.o = linkSvc(t, c.owner, c.owner, raw, all...)
	c.a = linkSvc(t, c.alice, c.owner, raw, all...)
	c.b = linkSvc(t, c.bob, c.owner, raw, all...)
	saveMap(t, c.o, authorMap{Chronicle: c.chronID(), DiscordServer: "1000", Authors: []authorMapEntry{
		{Index: 0, Key: "id:111", Name: "ada"}, {Index: 1, Key: "id:444", Name: "Deleted User"}, {Index: 2, Key: "id:555", Name: "Deleted User"}}})
	c.o.ensureLinkIDs("g1")
	// Deleted accounts are held by default (the register); these twins are
	// about consent, so the owner opens them.
	// (by the register directly: since 0.69.33 Release leaves a deleted
	// account held, as an owner on an older build could not be stopped).
	if err := c.o.custodySetBase("g1", []int{1, 2}, baseOpen); err != nil {
		t.Fatal(err)
	}
	c.spread(t)
	return c
}

// spread hands the owner's table to Alice's and Bob's clients.
func (c *linkCast) spread(t *testing.T) {
	t.Helper()
	raw := tableRaw(t, c.o)
	for _, s := range []*Service{c.a, c.b} {
		s.ingestLinkTable("g1", raw)
		if row, _, _ := s.store.LinkTable("g1"); !bytes.Equal(row.Raw, raw) {
			t.Fatal("a member's client does not hold the owner's table")
		}
	}
}

// hostile signs, with the owner's key, the held table changed by edit, at
// the next seq. It is what a modified owner client could publish.
func (c *linkCast) hostile(t *testing.T, edit func(*linkTable)) []byte {
	t.Helper()
	cur, err := decodeLinkTable(tableRaw(t, c.o))
	if err != nil {
		t.Fatal(err)
	}
	next := cur
	next.Seq++
	next.Prev = linkTableIDOf(tableRaw(t, c.o))
	next.Links = append([]linkEntry(nil), cur.Links...)
	next.IDs = append([]linkID(nil), cur.IDs...)
	edit(&next)
	raw, err := encodeLinkTable(next, c.owner.Sign)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestEveryAuthorGetsAnIDAndCommitment(t *testing.T) {
	c := twinCast(t)
	v := c.a.guildLinkView("g1")
	if len(v.Pids) != 3 || v.Pids[1] == v.Pids[2] {
		t.Fatalf("pids %v: want three, the twins apart", v.Pids)
	}
	for _, x := range v.Table.IDs {
		if !hex64Re.MatchString(x.C) {
			t.Fatalf("author %d has no commitment", x.Author)
		}
	}
	// Any device of the owner's account makes the same ids.
	other := linkSvc(t, c.owner, c.owner, c.archive, c.owner)
	if !bytes.Equal(other.personaKey("g1"), c.o.personaKey("g1")) || bytes.Equal(c.a.personaKey("g1"), c.o.personaKey("g1")) {
		t.Fatal("the persona key is not the account's")
	}
}

// Finding (a) of MIGRATION-DISCORD 3.3: two authors of one name and portrait
// are two consents, and an entry moved between them is dropped, with its v2
// signature, without it, and with what was signed rewritten.
func TestTwinsAreTwoConsents(t *testing.T) {
	c := twinCast(t)
	r := c.claim(t, c.a, 1, "")
	p := c.o.pendingClaims("g1")
	if len(p) != 1 || p[0].Claim.Pid == "" || p[0].Claim.Pid != c.a.guildLinkView("g1").Pids[1] || len(p[0].Claim.Sig2) != 64 {
		t.Fatalf("the claim is not a v2 consent on the first twin's pid: %+v", p)
	}
	if err := c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	c.spread(t)
	if linkedTo(c.b, 1) != c.alice.Fingerprint() {
		t.Fatal("the honest link does not draw")
	}
	moves := map[string]func(*linkEvidence){
		"as signed":          func(*linkEvidence) {},
		"v2 stripped":        func(ev *linkEvidence) { ev.Accept2 = nil },
		"all v2 stripped":    func(ev *linkEvidence) { ev.Accept2, ev.Name, ev.Portrait = nil, "", "" },
		"made a v2 consent":  func(ev *linkEvidence) { ev.Kind, ev.Accept, ev.DiscordTyped = evConsent, nil, "" },
		"name rewritten":     func(ev *linkEvidence) { ev.Name = "ada" },
		"marker made legacy": func(ev *linkEvidence) { ev.DiscordTyped = "" },
	}
	for name, mutate := range moves {
		raw := c.hostile(t, func(n *linkTable) {
			e := n.Links[0]
			e.Author = 2
			e.Evidence = append([]linkEvidence(nil), e.Evidence...)
			mutate(&e.Evidence[0])
			n.Links = []linkEntry{e}
		})
		b := linkSvc(t, c.bob, c.owner, c.archive, c.owner, c.alice, c.bob)
		b.ingestLinkTable("g1", tableRaw(t, c.o))
		if !b.ingestLinkTable("g1", raw) {
			t.Fatalf("%s: the edition was not taken (it changes no binding)", name)
		}
		if l, ok := b.guildLinkView("g1").Links[2]; ok {
			t.Fatalf("%s: the consent moved to the other twin: %+v", name, l)
		}
	}
	// And the swap of the twins' ids, which would move the consent with the
	// pid, is not taken at all.
	swap := c.hostile(t, func(n *linkTable) {
		for i := range n.IDs {
			switch n.IDs[i].Author {
			case 1:
				n.IDs[i].Author = 2
			case 2:
				n.IDs[i].Author = 1
			}
		}
	})
	if c.b.ingestLinkTable("g1", swap) {
		t.Fatal("an edition that swaps the twins' pids was taken")
	}
	if linkedTo(c.b, 1) != c.alice.Fingerprint() || linkedTo(c.b, 2) != "" {
		t.Fatal("the swap moved the link")
	}
}

// The same for two mirror authors of one name: their pids are the bridge's.
func TestMirrorTwinsAreTwoConsents(t *testing.T) {
	c := twinCast(t)
	if err := c.o.publishNextTable("g1", func(n *linkTable, _ chronicleManifest) error {
		n.MirrorAuthors = []mirrorAuthor{{Pid: pidOf(0xa1), Name: "Twin"}, {Pid: pidOf(0xa2), Name: "Twin"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	c.spread(t)
	r := c.claim(t, c.a, 3, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	c.spread(t)
	if linkedTo(c.b, 3) != c.alice.Fingerprint() {
		t.Fatal("the mirror author's link does not draw")
	}
	moved := c.hostile(t, func(n *linkTable) { n.Links[0].Author = 4 })
	if !c.b.ingestLinkTable("g1", moved) {
		t.Fatal("the edition was not taken")
	}
	if linkedTo(c.b, 4) != "" || linkedTo(c.b, 3) != "" {
		t.Fatal("the consent moved to the other mirror twin")
	}
	// Re-pointing the slots is refused.
	swap := c.hostile(t, func(n *linkTable) {
		n.MirrorAuthors = []mirrorAuthor{{Pid: pidOf(0xa2), Name: "Twin"}, {Pid: pidOf(0xa1), Name: "Twin"}}
	})
	if c.b.ingestLinkTable("g1", swap) {
		t.Fatal("an edition that swaps the mirror slots was taken")
	}
}

func TestAnEditionThatChangesACommitmentIsIgnored(t *testing.T) {
	c := twinCast(t)
	held := tableRaw(t, c.b)
	for name, edit := range map[string]func(*linkTable){
		"changed": func(n *linkTable) { n.IDs[0].C = strings.Repeat("0", 64) },
		"dropped": func(n *linkTable) { n.IDs[0].C = "" },
		"pid moved": func(n *linkTable) {
			n.IDs[0].Author = 7 // out of the archive; then the slot is empty
			n.IDs = append(n.IDs, linkID{Author: 0, Pid: pidOf(0x77), C: n.IDs[0].C})
		},
	} {
		raw := c.hostile(t, edit)
		if c.b.ingestLinkTable("g1", raw) {
			t.Fatalf("%s: an edition that changes a commitment was taken", name)
		}
		if !bytes.Equal(tableRaw(t, c.b), held) {
			t.Fatalf("%s: the held table changed", name)
		}
	}
	// A later honest edition is taken: nothing was poisoned.
	if err := c.o.publishNextTable("g1", func(*linkTable, chronicleManifest) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if !c.b.ingestLinkTable("g1", tableRaw(t, c.o)) {
		t.Fatal("an honest edition after the refused ones was refused")
	}
	// Dropping the ids altogether is taken (an older build of the owner's
	// does so), and pid-bound links simply stop drawing there.
	if !c.b.ingestLinkTable("g1", c.hostile(t, func(n *linkTable) { n.IDs = nil })) {
		t.Fatal("an edition without ids was refused")
	}
}

// Two editions at one seq: only what both hold is drawn, the pair is kept,
// served by sync and sent on the meta lane, and a third client that gets
// only the record draws the same.
func TestForkDrawsOnlyWhatBothHold(t *testing.T) {
	c := twinCast(t)
	ra := c.claim(t, c.a, 1, "")
	rb := c.claim(t, c.b, 0, "")
	for _, r := range []struct{ who, id string }{{c.alice.Fingerprint(), ra.ClaimID}, {c.bob.Fingerprint(), rb.ClaimID}} {
		if err := c.o.ChronicleLinkConfirm("g1", r.who, r.id, basisWord, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	c.spread(t)
	// Edition A: both links. Edition B, same seq: Bob's only.
	a := c.hostile(t, func(*linkTable) {})
	b := c.hostile(t, func(n *linkTable) {
		var keep []linkEntry
		for _, e := range n.Links {
			if e.Author == 0 {
				keep = append(keep, e)
			}
		}
		n.Links = keep
	})
	if !c.a.ingestLinkTable("g1", a) {
		t.Fatal("edition A refused")
	}
	c.a.ingestLinkTable("g1", b)
	v := c.a.guildLinkView("g1")
	if !v.Fork || len(v.Links) != 1 || v.Links[0].KeyFpr != c.bob.Fingerprint() {
		t.Fatalf("fork %v, links %v: want only Bob's", v.Fork, v.Links)
	}
	if f, _ := c.a.ChronicleLinkFork("g1"); !f.Forked || !f.Standing {
		t.Fatalf("the fork is not reported: %+v", f)
	}
	// Gossiped: the record is served in a sync payload and is a meta type.
	rec := c.a.linkForkForSync("g1")
	if len(rec) == 0 {
		t.Fatal("the fork record is not served")
	}
	third := linkSvc(t, c.mallory, c.owner, c.archive, c.owner, c.alice, c.bob, c.mallory)
	third.applyLinkMeta("g1", guildMeta{Type: "link_fork", LinkRecord: rec})
	if v := third.guildLinkView("g1"); !v.Fork || len(v.Links) != 1 || v.Links[0].KeyFpr != c.bob.Fingerprint() {
		t.Fatalf("a client given only the record draws %v", v.Links)
	}
	// The order a client sees the editions in does not matter.
	rev := linkSvc(t, c.bob, c.owner, c.archive, c.owner, c.alice, c.bob)
	rev.ingestLinkTable("g1", b)
	rev.ingestLinkTable("g1", a)
	if v := rev.guildLinkView("g1"); len(v.Links) != 1 || v.Links[0].KeyFpr != c.bob.Fingerprint() {
		t.Fatalf("reversed order draws %v", v.Links)
	}
	// A later edition settles it.
	if err := c.o.publishNextTable("g1", func(n *linkTable, _ chronicleManifest) error { n.Seq += 5; return nil }); err != nil {
		t.Fatal(err)
	}
	c.a.ingestLinkTable("g1", tableRaw(t, c.o))
	if v := c.a.guildLinkView("g1"); v.Fork || len(v.Links) != 2 {
		t.Fatalf("after a later edition: fork %v, %d links", v.Fork, len(v.Links))
	}
	// A record that is not two editions of one seq is refused.
	bad, _ := json.Marshal(linkFork{V: 1, Guild: "g1", A: a, B: a})
	if third.ingestLinkFork("g1", bad) {
		t.Fatal("a fork of one edition with itself was taken")
	}
}

// v2Only builds a table whose one entry rests on a v2 consent alone, for
// Alice on the first twin; it is written to testdata for the run against a
// 0.69.21 build (scripts/compat-0.69.21.sh).
func v2Only(t *testing.T, c *linkCast) []byte {
	t.Helper()
	v := c.o.guildLinkView("g1")
	pid := v.Pids[1]
	id := bytes.Repeat([]byte{0x42}, 16)
	at := time.Now().Unix()
	ph := portraitHash("")
	ev := linkEvidence{Kind: evConsent, ID: hex.EncodeToString(id), At: at, Confirmed: at, ConfirmedBy: "owner", Basis: basisWord,
		Name: "Deleted User", Portrait: hex.EncodeToString(ph[:]),
		Accept2: c.alice.Sign(consentSigningBytes("g1", pidBytes(pid), "Deleted User", ph, id, c.alice.PublicKey(), at, nil))}
	return c.hostile(t, func(n *linkTable) {
		n.Links = []linkEntry{{Author: 1, Key: c.alice.PublicKey(), Evidence: []linkEvidence{ev}}}
	})
}

func TestV2OnlyEntryIsDrawnHere(t *testing.T) {
	c := twinCast(t)
	raw := v2Only(t, c)
	if !c.b.ingestLinkTable("g1", raw) {
		t.Fatal("refused")
	}
	if linkedTo(c.b, 1) != c.alice.Fingerprint() {
		t.Fatal("an entry with only v2 evidence is not drawn by this build")
	}
	if !linkDrawnFor(c.b, 1) {
		t.Fatal("the v2 link is valid but not drawn")
	}
	// Alice can leave it: the v2 consent is withdrawn by its claim id.
	if !c.a.ingestLinkTable("g1", raw) {
		t.Fatal("Alice's client refused the table")
	}
	if err := c.a.ChronicleLinkWithdraw("g1", strings.Repeat("42", 16)); err != nil {
		t.Fatal(err)
	}
	if linkedTo(c.a, 1) != "" {
		t.Fatal("a withdrawn v2 consent still links")
	}
}

func linkDrawnFor(s *Service, author int) bool {
	v := s.guildLinkView("g1")
	l, ok := v.Links[author]
	return ok && s.linkDrawn("g1", v, l)
}

// TestWriteCompatRecords writes, into the directory CONCORD_WRITE_COMPAT
// names, the records the run against a 0.69.21 build reads
// (scripts/compat-0.69.21.sh): the archive, a table with every new field,
// one whose entry rests on a v2 consent alone, a v2 claim and a fork
// record. The cast's keys are fixedID 0x0a to 0x0d.
func TestWriteCompatRecords(t *testing.T) {
	dir := os.Getenv("CONCORD_WRITE_COMPAT")
	if dir == "" {
		t.Skip("set CONCORD_WRITE_COMPAT to a directory to write the records")
	}
	c := twinCastOf(t, &linkCast{owner: fixedID(t, 0x0a), alice: fixedID(t, 0x0b), bob: fixedID(t, 0x0c), mallory: fixedID(t, 0x0d)})
	claim := c.claim(t, c.a, 2, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), claim.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	c.spread(t)
	pending := c.claim(t, c.b, 1, "")
	v2 := v2Only(t, c)
	other := c.hostile(t, func(n *linkTable) { n.Links = nil })
	fork, err := encodeLinkFork("g1", v2, other)
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{
		"archive.json": c.archive, "table-new-fields.json": tableRaw(t, c.o), "table-v2-only.json": v2,
		"claim-v2.json": claimRaw(t, c.b, pending.ClaimID), "fork.json": fork,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A v1 link made before ids existed keeps drawing once the table has ids:
// nothing is re-signed by members.
func TestLegacyV1LinkKeepsDrawing(t *testing.T) {
	c := newLinkCast(t)
	confirm(t, c, c.a, 1, "grace")
	tab, _ := decodeLinkTable(tableRaw(t, c.o))
	if len(tab.IDs) != 0 || markerPid(tab.Links[0].Evidence[0].DiscordTyped) != "" {
		t.Fatal("the cast is not a legacy link")
	}
	saveMap(t, c.o, authorMap{Chronicle: c.chronID(), DiscordServer: "1000", Authors: []authorMapEntry{
		{Index: 0, Key: "id:111", Name: "ada"}, {Index: 1, Key: "id:333", Name: "grace"}, {Index: 2, Key: "id:222", Name: "linus"}}})
	c.o.ensureLinkIDs("g1")
	tab, _ = decodeLinkTable(tableRaw(t, c.o))
	if len(tab.IDs) != 3 {
		t.Fatalf("ids not added: %+v", tab.IDs)
	}
	if !c.b.ingestLinkTable("g1", tableRaw(t, c.o)) || linkedTo(c.b, 1) != c.alice.Fingerprint() {
		t.Fatal("the v1 link stopped drawing when the table gained ids")
	}
	// Legacy evidence may not borrow the pid-bound rules: a name of its own
	// on it kills it.
	raw := c.hostile(t, func(n *linkTable) { n.Links[0].Evidence[0].Name = "grace" })
	c.b.ingestLinkTable("g1", raw)
	if linkedTo(c.b, 1) != "" {
		t.Fatal("legacy evidence with a signed name of its own was honoured")
	}
}

// A re-import that renames an author keeps its link: the pid follows the
// Discord account, and the consent bound to it verifies under the name the
// member signed.
func TestReimportRenameKeepsLink(t *testing.T) {
	c := carryCast(t)
	c.o.ensureLinkIDs("g1")
	if !c.a.ingestLinkTable("g1", tableRaw(t, c.o)) {
		t.Fatal("Alice's client refused the table with ids")
	}
	confirm(t, c, c.a, 1, "")
	before, _ := decodeLinkTable(tableRaw(t, c.o))
	pid := before.pidIndex(3)[1]
	if pid == "" || markerPid(before.Links[0].Evidence[0].DiscordTyped) != pid {
		t.Fatal("the link is not bound to grace's pid")
	}
	raw := reimport(t, c, []chronicleAuthor{
		{Name: "Grace Hopper", Avatar: graceAvatar},
		{Name: "linus"},
		{Name: "ada"},
	}, []string{"333", "222", "111"}, "1000")
	got, err := c.o.carryLinksNow("g1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Carried != 1 {
		t.Fatalf("carried %+v", got)
	}
	after, _ := decodeLinkTable(tableRaw(t, c.o))
	if after.pidIndex(3)[0] != pid {
		t.Fatalf("grace's pid did not follow her account: %v", after.pidIndex(3))
	}
	for _, x := range before.IDs {
		for _, y := range after.IDs {
			if x.Pid == y.Pid && x.C != y.C {
				t.Fatal("a commitment changed across the re-import")
			}
		}
	}
	if !c.a.ingestChronicle("g1", raw) || !c.a.ingestLinkTable("g1", tableRaw(t, c.o)) {
		t.Fatal("Alice's client refused the new archive or table")
	}
	if linkedTo(c.a, 0) != c.alice.Fingerprint() {
		t.Fatal("the renamed author lost its link")
	}
}

// The bridge's map of archive authors waits for Apply even when the bridge
// runs here; new mirror authors do not.
func TestHostedMapWaitsForApply(t *testing.T) {
	c := newMirrorCast(t)
	c.o.SetHostedBridge(mpGuild, c.bridge.Fingerprint())
	c.propose(t, c.bridge.Fingerprint(), c.proposal(1, true))
	if n, err := c.o.adoptMirrorAuthors(mpGuild, false); err != nil || n != 0 {
		t.Fatalf("the automatic adoption took the map: %d, %v", n, err)
	}
	if v := c.o.guildLinkView(mpGuild); len(v.Personas) != 0 {
		t.Fatalf("the map was adopted without Apply: %v", v.Personas)
	}
	mv, err := c.o.MirrorAuthors(mpGuild)
	if err != nil || !mv.Hosted || mv.Pending != 2 {
		t.Fatalf("pending %+v, %v", mv, err)
	}
	// Apply names what it would do: two matches, each with its archive name.
	if len(mv.Changes) != 2 {
		t.Fatalf("changes %+v", mv.Changes)
	}
	for _, ch := range mv.Changes {
		if ch.Kind != "match" || ch.Author == "" {
			t.Fatalf("a change without its name: %+v", ch)
		}
	}
	if n, err := c.o.MirrorAuthorsApply(mpGuild); err != nil || n != 2 {
		t.Fatalf("Apply: %d, %v", n, err)
	}
	if v := c.o.guildLinkView(mpGuild); v.Personas[c.pidAlice] != 0 || v.Personas[c.pidBob] != 1 {
		t.Fatalf("after Apply: %v", v.Personas)
	}
	// Once applied, the bridge cannot move a match.
	moved := c.proposal(2, true)
	moved.Map = []PersonaMapEntry{{Author: 1, Pid: c.pidAlice}, {Author: 0, Pid: c.pidBob}}
	c.propose(t, c.bridge.Fingerprint(), moved)
	if _, err := c.o.MirrorAuthorsApply(mpGuild); err == nil {
		t.Fatal("an Apply that moves a match was published")
	}
	if v := c.o.guildLinkView(mpGuild); v.Personas[c.pidAlice] != 0 {
		t.Fatal("a match moved")
	}
}

// Review fix 1: a member's client signs no consent without a pid for a
// persona another could pass for, whether the table gives no ids or gives
// two authors one.
func TestNoUnboundConsentOnATwin(t *testing.T) {
	c := &linkCast{owner: mustID(t), alice: mustID(t), bob: mustID(t), mallory: mustID(t)}
	c = twinCastOf(t, c)
	noIDs := c.hostile(t, func(n *linkTable) { n.IDs = nil })
	if !c.a.ingestLinkTable("g1", noIDs) {
		t.Fatal("refused")
	}
	// A deleted account with no pid is held on every client (slice 4
	// review, 11), and refused as deleted (0.69.33); any refusal keeps the
	// unbound consent from being made.
	if _, err := c.a.ChronicleLinkClaim("g1", c.chronID(), 1, ""); !errors.Is(err, errClaimTwinNoID) && !errors.Is(err, errClaimHeld) && !errors.Is(err, errClaimDeleted) {
		t.Fatalf("a twin claimed without ids: %v", err)
	}
	if _, err := c.a.ChronicleLinkClaim("g1", c.chronID(), 0, ""); err != nil {
		t.Fatalf("an author with no twin cannot be claimed without ids: %v", err)
	}
	// Both twins given one pid, on a fresh client that never saw the ids.
	d := linkSvc(t, c.bob, c.owner, c.archive, c.owner, c.alice, c.bob)
	shared := c.hostile(t, func(n *linkTable) {
		var one linkID
		for _, x := range n.IDs {
			if x.Author == 1 {
				one = x
			}
		}
		for i := range n.IDs {
			if n.IDs[i].Author == 2 {
				n.IDs[i].Pid, n.IDs[i].C = one.Pid, one.C
			}
		}
	})
	if !d.ingestLinkTable("g1", shared) {
		t.Fatal("refused on a fresh client")
	}
	// Sharing a pid leaves the twins none, so the deleted-account rule
	// holds them as well (slice 4 review, 11); either refusal will do.
	if _, err := d.ChronicleLinkClaim("g1", c.chronID(), 1, ""); !errors.Is(err, errClaimSharedID) && !errors.Is(err, errClaimHeld) && !errors.Is(err, errClaimDeleted) {
		t.Fatalf("an author with a shared pid claimed: %v", err)
	}
}

// Review fix 2: the first-seen rule follows the signer, and a refused
// edition is reported, not only logged.
func TestBindingsFollowTheSignerAndRefusalsShow(t *testing.T) {
	c := twinCast(t)
	raw := c.hostile(t, func(n *linkTable) { n.IDs[0].C = strings.Repeat("0", 64) })
	if c.b.ingestLinkTable("g1", raw) {
		t.Fatal("taken")
	}
	f, _ := c.b.ChronicleLinkFork("g1")
	if f.Refused == nil || f.Refused.Count != 1 || f.Refused.Reason != store.BoundCommitDiff {
		t.Fatalf("the refusal is not reported: %+v", f.Refused)
	}
	// Another signer's bindings are its own.
	tab, _ := decodeLinkTable(tableRaw(t, c.b))
	b, _ := c.b.boundOf("g1", tab)
	b.Signer = c.mallory.Fingerprint()
	for i := range b.Commits {
		b.Commits[i].C = strings.Repeat("1", 64)
	}
	row, _, _ := c.b.store.LinkTable("g1")
	ok, reason, err := c.b.store.ReplaceLinkTableBound(row, row.TableID, b)
	if err != nil || !ok || reason != "" {
		t.Fatalf("another signer was held to this one's commitments: %v %q %v", ok, reason, err)
	}
}

// Review fix 7: no bindings are recorded for an archive the guild does not
// hold.
func TestNoBindingsForAnArchiveNotHeld(t *testing.T) {
	c := twinCast(t)
	tab, _ := decodeLinkTable(tableRaw(t, c.o))
	tab.Chronicle = strings.Repeat("d", 64)
	b, _ := c.b.boundOf("g1", tab)
	if b.Chronicle != "" || len(b.Commits) == 0 {
		t.Fatalf("bound %+v: want commitments checked, no archive", b)
	}
}

// Review fix 5: when the owner's own device holds a fork of its own
// editions, it publishes the next one.
func TestOwnForkSettlesItself(t *testing.T) {
	c := twinCast(t)
	a := c.hostile(t, func(*linkTable) {})
	b := c.hostile(t, func(n *linkTable) { n.Links = nil; n.Look = "x" })
	fa, _ := decodeLinkTable(a)
	if !c.o.ingestLinkTable("g1", a) {
		t.Fatal("refused")
	}
	c.o.ingestLinkTable("g1", b)
	deadline := time.Now().Add(10 * time.Second)
	for {
		row, _, _ := c.o.store.LinkTable("g1")
		if row.Seq > fa.Seq {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the owner's device did not settle its own fork")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if v := c.o.guildLinkView("g1"); v.Fork {
		t.Fatal("the fork still stands after the next edition")
	}
}
