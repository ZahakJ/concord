package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
)

// Mirrored authors are archive authors (docs/DISCORD-BRIDGE.md 15): the
// bridge's proposal, the owner's table, how a mirrored row is drawn, mirror
// authors in the claim machinery, live consent, and claims checked by the
// mirror.

const (
	mpGuild   = mgGuild
	mpRoom    = "cccccccccccccccccccccccccccccccc"
	mpChannel = "1101234567890999999" // the Discord channel the archive holds
)

type mirrorCast struct {
	owner, alice, bob, bridge *identity.Identity
	archive                   []byte
	o, a, b                   *Service // the owner's, Alice's, and the bridge's
	pidAlice, pidBob, pidNew  string
}

func pidOf(b byte) string { return strings.Repeat(fmt.Sprintf("%02x", b), 16) }

// newMirrorCast: an archive of three authors (Alice, Bob, and a webhook that
// wrote under Alice's name), a bridge policy naming a mirrored room, and the
// three devices holding both.
func newMirrorCast(t *testing.T) *mirrorCast {
	t.Helper()
	return newMirrorCastMapped(t, "")
}

// newMirrorCastMapped is newMirrorCast with the archive's channel put in
// front of the channel here named mapped.
func newMirrorCastMapped(t *testing.T, mapped string) *mirrorCast {
	t.Helper()
	c := &mirrorCast{owner: mustID(t), alice: mustID(t), bob: mustID(t), bridge: mustID(t),
		pidAlice: pidOf(0xa1), pidBob: pidOf(0xb0), pidNew: pidOf(0xee)}
	builder := mpService(t, c.owner, c.owner)
	channels := []chronicleChannel{{ID: mpChannel, Name: "general", Type: "text", Mapped: mapped}}
	authors := []chronicleAuthor{
		{Name: "Alice", Avatar: "data:image/png;base64," + strings.Repeat("A", 120)},
		{Name: "Bob"},
		{Name: "Alice"},
	}
	var msgs []chronicleMessage
	for i := 0; i < 30; i++ {
		m := chronicleMessage{ID: fmt.Sprintf("13000000000000%05d", i), Author: i % 3,
			Nano: int64(1_700_000_000_000_000_000 + i*1_000_000_000), Content: fmt.Sprintf("message %d", i)}
		if m.Author == 2 {
			m.Bot = true
		}
		msgs = append(msgs, m)
	}
	raw, chunks, err := builder.buildChronicle(mpGuild, "Benzene", "", channels, authors, map[string][]chronicleMessage{mpChannel: msgs}, 10, 4096)
	if err != nil {
		t.Fatal(err)
	}
	c.archive = raw
	all := []*identity.Identity{c.owner, c.alice, c.bob, c.bridge}
	c.o = mpLinkSvc(t, c.owner, c.owner, raw, all...)
	c.a = mpLinkSvc(t, c.alice, c.owner, raw, all...)
	c.b = mpLinkSvc(t, c.bridge, c.owner, raw, all...)
	for id, ct := range chunks { // the bridge holds the pages it samples
		if err := c.b.store.SaveChronicleChunk(id, ct, true); err != nil {
			t.Fatal(err)
		}
	}
	pol := BridgePolicy{
		V: 1, Guild: mpGuild, Seq: 1, Bridge: c.bridge.PublicKey(), Net: "discord",
		Space: mgSpace, SpaceName: "Benzene", State: "on",
		Rooms: []BridgeRoom{{Channel: mpRoom, Remote: mpChannel, Mode: "mirror", Since: 1797120400}},
		Auto:  "ask", Signer: c.owner.Fingerprint(), SignerKey: c.owner.PublicKey(),
	}
	for _, s := range []*Service{c.o, c.a, c.b} {
		s.mu.Lock()
		s.channelToGuild = map[string]string{mpRoom: mpGuild}
		s.mu.Unlock()
		if ok, err := s.ingestBridgePolicy(mpGuild, signPolicy(t, c.owner, pol)); !ok || err != nil {
			t.Fatalf("policy refused: %v", err)
		}
	}
	return c
}

func (c *mirrorCast) chronID() string { return chronicleIDOf(c.archive) }

// personaEverywhere stores the bridge's persona record on every device.
func (c *mirrorCast) personaEverywhere(t *testing.T, pid, name string) {
	t.Helper()
	p := Persona{V: 1, Guild: mpGuild, Net: "discord", Pid: pid, Seq: 1, Name: name,
		Avatar: "data:image/jpeg;base64," + strings.Repeat("B", 80)}
	raw := signPersona(t, c.bridge, p)
	for _, s := range []*Service{c.o, c.a, c.b} {
		if ok, err := s.ingestPersona(mpGuild, raw, time.Now()); !ok || err != nil {
			t.Fatalf("persona refused: %v", err)
		}
	}
}

// propose hands the owner's device the bridge's map, as the meta lane does.
func (c *mirrorCast) propose(t *testing.T, actor string, pm PersonaMap) {
	t.Helper()
	raw, _ := json.Marshal(pm)
	c.o.applyPersonaMapMeta(mpGuild, actor, guildMeta{Type: "persona_map", PersonaMap: raw})
}

func (c *mirrorCast) proposal(seq int64, complete bool) PersonaMap {
	return PersonaMap{V: 1, Guild: mpGuild, Net: "discord", Chronicle: c.chronID(), Seq: seq, Complete: complete,
		Map: []PersonaMapEntry{{Author: 0, Pid: c.pidAlice}, {Author: 1, Pid: c.pidBob}}}
}

// carry hands the owner's table to the other devices.
func (c *mirrorCast) carry(t *testing.T) {
	t.Helper()
	raw := mpTableRaw(t, c.o)
	for _, s := range []*Service{c.a, c.b} {
		if !s.ingestLinkTable(mpGuild, raw) {
			t.Fatal("the owner's table was refused")
		}
	}
}

// row is a mirrored message from persona pid, as Alice's client draws it.
func (c *mirrorCast) row(t *testing.T, s *Service, pid, name string) *MirrorView {
	t.Helper()
	in := MirrorInput{Net: "discord", Mid: fmt.Sprintf("12012345678%08d", time.Now().UnixNano()%1e8), Pid: pid, Name: name,
		T: time.Now().Add(-10 * time.Second).UnixMilli()}
	m := mirrored(t, c.bridge, c.bridge, mpRoom, in)
	s.screenOrigin(mpGuild, &m, true)
	if _, err := s.store.SaveMessage(m); err != nil {
		t.Fatal(err)
	}
	return s.MirrorOf(m)
}

func TestArchiveAuthorSamplesSkipBotRows(t *testing.T) {
	c := newMirrorCast(t)
	chron, n, samples, err := c.b.ArchiveAuthorSamples(mpGuild, 2)
	if err != nil || chron != c.chronID() || n != 3 {
		t.Fatalf("chron %s n %d err %v", chron, n, err)
	}
	if len(samples[0]) != 2 || len(samples[1]) != 2 || len(samples[2]) != 0 {
		t.Fatalf("samples %v: want two each for Alice and Bob, none for the webhook", samples)
	}
	// Newest first: message 27 is Alice's last.
	if samples[0][0].ID != "1300000000000000027" || samples[0][0].Channel != mpChannel {
		t.Fatalf("Alice's newest sample %+v", samples[0][0])
	}
}

func TestPersonaMapTakenOnlyFromTheBridgeByTheOwner(t *testing.T) {
	c := newMirrorCast(t)
	c.propose(t, c.alice.Fingerprint(), c.proposal(1, true))
	if _, ok := c.o.heldPersonaMap(mpGuild); ok {
		t.Fatal("the owner kept a map a member sent")
	}
	// A member's device keeps none even from the bridge.
	raw, _ := json.Marshal(c.proposal(1, true))
	c.a.applyPersonaMapMeta(mpGuild, c.bridge.Fingerprint(), guildMeta{PersonaMap: raw})
	if _, ok := c.a.heldPersonaMap(mpGuild); ok {
		t.Fatal("a member's device kept the bridge's map")
	}
	// A map naming one pid twice is refused whole.
	bad := c.proposal(1, true)
	bad.Map = append(bad.Map, PersonaMapEntry{Author: 2, Pid: c.pidAlice})
	c.propose(t, c.bridge.Fingerprint(), bad)
	if _, ok := c.o.heldPersonaMap(mpGuild); ok {
		t.Fatal("a map naming a pid twice was kept")
	}
	c.propose(t, c.bridge.Fingerprint(), c.proposal(2, true))
	if p, ok := c.o.heldPersonaMap(mpGuild); !ok || p.Seq != 2 {
		t.Fatal("the bridge's map was not kept")
	}
	// An older one does not replace it.
	c.propose(t, c.bridge.Fingerprint(), c.proposal(1, false))
	if p, _ := c.o.heldPersonaMap(mpGuild); p.Seq != 2 {
		t.Fatal("an older map replaced a newer one")
	}
	// Without the bridge hosted here, nothing is applied by itself; the
	// owner's Apply does it.
	if v := c.o.guildLinkView(mpGuild); len(v.Table.Personas) != 0 {
		t.Fatal("a remote bridge's map was applied without the owner")
	}
	if _, err := c.a.MirrorAuthorsApply(mpGuild); err == nil {
		t.Fatal("a member applied the map")
	}
	n, err := c.o.MirrorAuthorsApply(mpGuild)
	if err != nil || n != 2 {
		t.Fatalf("apply: %d changes, %v", n, err)
	}
	if v := c.o.guildLinkView(mpGuild); v.Personas[c.pidAlice] != 0 || v.Personas[c.pidBob] != 1 {
		t.Fatalf("the table maps %v", v.Personas)
	}
	if n, _ := c.o.MirrorAuthorsApply(mpGuild); n != 0 {
		t.Fatalf("applying again changed %d", n)
	}
}

func TestMirroredRowDrawnAsArchiveAuthor(t *testing.T) {
	c := newMirrorCast(t)
	c.personaEverywhere(t, c.pidAlice, "alice on discord")
	c.personaEverywhere(t, c.pidNew, "Newcomer")
	before := c.row(t, c.a, c.pidAlice, "alice on discord")
	if before == nil || before.Author != nil || before.Name != "alice on discord" {
		t.Fatalf("before the table: %+v", before)
	}
	c.propose(t, c.bridge.Fingerprint(), c.proposal(1, true))
	if _, err := c.o.MirrorAuthorsApply(mpGuild); err != nil {
		t.Fatal(err)
	}
	c.carry(t)
	v := c.row(t, c.a, c.pidAlice, "alice on discord")
	if v.Author == nil || *v.Author != 0 || v.Name != "Alice" || v.Remote != "alice on discord" ||
		!strings.HasPrefix(v.Avatar, "data:image/png;base64,AAA") {
		t.Fatalf("drawn %+v, want the archive's Alice with her portrait", v)
	}
	// A persona not in the archive became a mirror author once the map
	// was complete: author 3, its own picture.
	nv := c.row(t, c.a, c.pidNew, "Newcomer")
	if nv.Author == nil || *nv.Author != 3 || nv.Name != "Newcomer" || !strings.HasPrefix(nv.Avatar, "data:image/jpeg") {
		t.Fatalf("the newcomer drawn %+v", nv)
	}
	authors, err := c.a.ChronicleAuthors(mpGuild, "", 50)
	if err != nil || len(authors) != 4 {
		t.Fatalf("authors %d, %v: the mirror author is not listed", len(authors), err)
	}
}

func TestMirrorAuthorsAppendOnlyKeepClaims(t *testing.T) {
	c := newMirrorCast(t)
	c.personaEverywhere(t, c.pidNew, "Newcomer")
	c.propose(t, c.bridge.Fingerprint(), c.proposal(1, true))
	if _, err := c.o.MirrorAuthorsApply(mpGuild); err != nil {
		t.Fatal(err)
	}
	c.carry(t)
	// Alice claims the mirror author (index 3) and the owner confirms.
	res, err := c.a.ChronicleLinkClaim(mpGuild, c.chronID(), 3, "")
	if err != nil {
		t.Fatalf("a claim on a mirror author: %v", err)
	}
	if !c.o.ingestLinkClaim(mpGuild, mpClaimRaw(t, c.a, res.ClaimID)) {
		t.Fatal("the owner refused the claim")
	}
	if err := c.o.ChronicleLinkConfirm(mpGuild, c.alice.Fingerprint(), res.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	// Another persona appears and is appended; the link stands.
	pidLater := pidOf(0x77)
	c.personaEverywhere(t, pidLater, "Later")
	c.propose(t, c.bridge.Fingerprint(), c.proposal(2, true))
	if _, err := c.o.MirrorAuthorsApply(mpGuild); err != nil {
		t.Fatal(err)
	}
	c.carry(t)
	v := c.a.guildLinkView(mpGuild)
	if v.Links[3].KeyFpr != c.alice.Fingerprint() || v.Personas[pidLater] != 4 || v.Personas[c.pidNew] != 3 {
		t.Fatalf("after the append: links %v personas %v", v.Links, v.Personas)
	}
}

// A confirmed link reaches mirrored rows as it reaches archived ones, with
// no record of the member's: the claim carries that consent.
func TestLiveRowLinkedByTheLinkAlone(t *testing.T) {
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
	if !c.o.ingestLinkClaim(mpGuild, mpClaimRaw(t, c.a, res.ClaimID)) {
		t.Fatal("claim refused")
	}
	// Claimed, not confirmed: the live row is the persona's, unlinked.
	if v := c.row(t, c.o, c.pidAlice, "alice on discord"); v.Link != nil {
		t.Fatal("a pending claim linked a live row")
	}
	if err := c.o.ChronicleLinkConfirm(mpGuild, c.alice.Fingerprint(), res.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	if v := c.row(t, c.o, c.pidAlice, "alice on discord"); v.Link == nil || v.Link.Member != c.alice.Fingerprint() || !v.Link.Look {
		t.Fatalf("the owner's view of the live row: %+v", v.Link)
	}
	c.carry(t)
	if v := c.row(t, c.a, c.pidAlice, "alice on discord"); v.Link == nil || !v.Link.Look {
		t.Fatalf("Alice's live row: %+v", v.Link)
	}
	if rows := lookRaws(t, c.a); len(rows) != 0 {
		t.Fatalf("Alice's client signed %d look or live records", len(rows))
	}
	// An older build's live "off" changes nothing.
	live := linkLook{V: 1, Guild: mpGuild, Key: c.alice.PublicKey(), Kind: evHand, Evidence: res.ClaimID, Look: false, N: 3, Live: true}
	live.Sig = c.alice.Sign(live.signingBytes())
	raw, _ := json.Marshal(live)
	c.o.ingestLinkLook(mpGuild, raw)
	if v := c.row(t, c.o, c.pidAlice, "alice on discord"); v.Link == nil {
		t.Fatal("an old live record took the link off")
	}
	// The owner's unlink ends it.
	if err := c.o.ChronicleLinkRemove(mpGuild, 0); err != nil {
		t.Fatal(err)
	}
	if v := c.row(t, c.o, c.pidAlice, "alice on discord"); v.Link != nil {
		t.Fatal("the live link outlived the owner's unlink")
	}
}

func lookRaws(t *testing.T, s *Service) [][]byte {
	t.Helper()
	rows, err := s.store.LinkLooks(mpGuild)
	if err != nil {
		t.Fatal(err)
	}
	var out [][]byte
	for _, r := range rows {
		out = append(out, r.Raw)
	}
	return out
}

// A build that predates live records reads one as a look whose signature
// fails.
func TestLiveRecordIsNoLook(t *testing.T) {
	rec := linkLook{V: linkVersion, Guild: mpGuild, Key: make([]byte, 32), Kind: evHand, Evidence: strings.Repeat("ab", 16), Look: true, N: 1, Live: true}
	if string(rec.signingBytes()) == string(lookSigningBytes(rec.Guild, rec.Key, rec.Kind, evidenceBytes(rec.Kind, rec.Evidence), true, 1)) {
		t.Fatal("a live record signs the look's string")
	}
}

func TestLinkCheckedByTheMirror(t *testing.T) {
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
	text := "here it is " + "CONCORD-LINK " + res.Code
	// Posted from Bob's account: no check.
	if n := c.b.MirrorLinkCodes(mpGuild, LinkCodeInput{Net: "discord", Pid: c.pidBob, Post: post, Text: text}); n != 0 {
		t.Fatal("a code posted from another account was checked")
	}
	// Only the bridge checks.
	if n := c.a.MirrorLinkCodes(mpGuild, LinkCodeInput{Net: "discord", Pid: c.pidAlice, Post: post, Text: text}); n != 0 {
		t.Fatal("a member's device made a check")
	}
	if n := c.b.MirrorLinkCodes(mpGuild, LinkCodeInput{Net: "discord", Pid: c.pidAlice, Post: post, Text: text}); n != 1 {
		t.Fatalf("%d checks for the claimed author's post, want 1", n)
	}
	raw := c.b.sentChecks(mpGuild)[res.ClaimID]
	if len(raw) == 0 {
		t.Fatal("the bridge kept no check to send again")
	}
	// Without a check, bot is refused.
	if err := c.o.ChronicleLinkConfirm(mpGuild, c.alice.Fingerprint(), res.ClaimID, basisBot, "", ""); err == nil {
		t.Fatal("confirmed as checked by the mirror with no check")
	}
	// From anyone but the bridge, the owner keeps nothing.
	c.o.applyLinkCheckMeta(mpGuild, c.bob.Fingerprint(), guildMeta{LinkCheck: raw})
	if c.o.checkFor(mpGuild, res.ClaimID) != nil {
		t.Fatal("the owner kept a check a member sent")
	}
	// A check naming another persona than the table's for that author.
	var forged LinkCheck
	_ = json.Unmarshal(raw, &forged)
	forged.Pid = c.pidBob
	fraw, _ := json.Marshal(forged)
	c.o.applyLinkCheckMeta(mpGuild, c.bridge.Fingerprint(), guildMeta{LinkCheck: fraw})
	if c.o.checkFor(mpGuild, res.ClaimID) != nil {
		t.Fatal("the owner kept a check for another persona")
	}
	c.o.applyLinkCheckMeta(mpGuild, c.bridge.Fingerprint(), guildMeta{LinkCheck: raw})
	q, err := c.o.ChronicleLinkQueue(mpGuild)
	if err != nil || len(q) != 1 || q[0].Checked == nil || q[0].Checked.Post != post {
		t.Fatalf("queue %+v %v", q, err)
	}
	if err := c.o.ChronicleLinkConfirm(mpGuild, c.alice.Fingerprint(), res.ClaimID, basisBot, "", ""); err != nil {
		t.Fatal(err)
	}
	l := c.o.guildLinkView(mpGuild).Links[0]
	if l.KeyFpr != c.alice.Fingerprint() || l.Evidence.Basis != basisBot || l.Evidence.Post != post {
		t.Fatalf("link %+v", l.Evidence)
	}
	// Every member reads it.
	c.carry(t)
	if lv := c.a.guildLinkView(mpGuild).Links[0]; lv.Evidence.Basis != basisBot {
		t.Fatal("Alice's client does not read the bot basis")
	}
}

// A check never confirms itself (MIGRATION-DISCORD 8.2 of the design, 2.14):
// the switch that let it is gone, a value an older build stored for it is
// ignored, and the table moves only on the owner's tap.
func TestLinkCheckNeverConfirmsItself(t *testing.T) {
	c := newMirrorCast(t)
	c.propose(t, c.bridge.Fingerprint(), c.proposal(1, true))
	if _, err := c.o.MirrorAuthorsApply(mpGuild); err != nil {
		t.Fatal(err)
	}
	c.carry(t)
	// What 0.69.20 wrote when the owner turned the switch on.
	if err := c.o.store.SetSetting("chronlink_autocheck/"+mpGuild, "1"); err != nil {
		t.Fatal(err)
	}
	res, err := c.a.ChronicleLinkClaim(mpGuild, c.chronID(), 1, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Service{c.o, c.b} {
		s.ingestLinkClaim(mpGuild, mpClaimRaw(t, c.a, res.ClaimID))
	}
	before, _, _ := c.o.store.LinkTable(mpGuild)
	post := mgSpace + "/" + mpChannel + "/1300000000000099998"
	if n := c.b.MirrorLinkCodes(mpGuild, LinkCodeInput{Net: "discord", Pid: c.pidBob, Post: post, Text: "CONCORD-LINK " + res.Code}); n != 1 {
		t.Fatal("no check")
	}
	c.o.applyLinkCheckMeta(mpGuild, c.bridge.Fingerprint(), guildMeta{LinkCheck: c.b.sentChecks(mpGuild)[res.ClaimID]})
	if c.o.checkFor(mpGuild, res.ClaimID) == nil {
		t.Fatal("the check was not kept as a hint")
	}
	after, _, _ := c.o.store.LinkTable(mpGuild)
	if after.TableID != before.TableID || after.Seq != before.Seq {
		t.Fatalf("a check produced an edition without the owner: seq %d -> %d", before.Seq, after.Seq)
	}
	if _, linked := c.o.guildLinkView(mpGuild).Links[1]; linked {
		t.Fatal("a check linked by itself")
	}
	// The owner's one tap.
	if err := c.o.ChronicleLinkConfirm(mpGuild, c.alice.Fingerprint(), res.ClaimID, basisBot, "", ""); err != nil {
		t.Fatal(err)
	}
	if l := c.o.guildLinkView(mpGuild).Links[1]; l.KeyFpr != c.alice.Fingerprint() || l.Evidence.Basis != basisBot {
		t.Fatalf("the owner's confirm did not link: %+v", l)
	}
}

// A bridge the owner replaced decides nothing afterwards: the map and the
// check it sent while in force stand for nothing once the policy names
// another bridge, and its high sequence does not shut the new bridge out.
func TestFormerBridgeMapAndCheckDoNotStand(t *testing.T) {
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
	post := mgSpace + "/" + mpChannel + "/1300000000000099997"
	if n := c.b.MirrorLinkCodes(mpGuild, LinkCodeInput{Net: "discord", Pid: c.pidAlice, Post: post, Text: "CONCORD-LINK " + res.Code}); n != 1 {
		t.Fatal("no check")
	}
	check := c.b.sentChecks(mpGuild)[res.ClaimID]
	c.o.applyLinkCheckMeta(mpGuild, c.bridge.Fingerprint(), guildMeta{LinkCheck: check})
	if c.o.checkFor(mpGuild, res.ClaimID) == nil {
		t.Fatal("the check of the bridge in force was not kept")
	}
	// The old bridge's last word: another map, at the highest sequence.
	last := c.proposal(maxBridgeSeq, true)
	last.Map = []PersonaMapEntry{{Author: 0, Pid: c.pidAlice}, {Author: 1, Pid: c.pidNew}}
	c.propose(t, c.bridge.Fingerprint(), last)
	if p, ok := c.o.heldPersonaMap(mpGuild); !ok || p.Seq != maxBridgeSeq {
		t.Fatal("the map of the bridge in force was not kept")
	}

	// The owner names another bridge, and it runs here.
	next := mustID(t)
	pol := BridgePolicy{
		V: 1, Guild: mpGuild, Seq: 2, Bridge: next.PublicKey(), Net: "discord",
		Space: mgSpace, SpaceName: "Benzene", State: "on",
		Rooms: []BridgeRoom{{Channel: mpRoom, Remote: mpChannel, Mode: "mirror", Since: 1797120400}},
		Auto:  "ask", Signer: c.owner.Fingerprint(), SignerKey: c.owner.PublicKey(),
	}
	if ok, err := c.o.ingestBridgePolicy(mpGuild, signPolicy(t, c.owner, pol)); !ok || err != nil {
		t.Fatalf("policy refused: %v", err)
	}
	c.o.SetHostedBridge(mpGuild, next.Fingerprint())

	if _, ok := c.o.heldPersonaMap(mpGuild); ok {
		t.Fatal("the former bridge's map still stands")
	}
	if n, err := c.o.adoptMirrorAuthors(mpGuild, true); err != nil || n != 0 {
		t.Fatalf("the former bridge's map was adopted: %d changes, %v", n, err)
	}
	if v := c.o.guildLinkView(mpGuild); v.Personas[c.pidAlice] != 0 || v.Personas[c.pidBob] != 1 {
		t.Fatalf("the table changed: %v", v.Personas)
	}
	if c.o.checkFor(mpGuild, res.ClaimID) != nil {
		t.Fatal("the former bridge's check still stands")
	}
	if err := c.o.ChronicleLinkConfirm(mpGuild, c.alice.Fingerprint(), res.ClaimID, basisBot, "", ""); err == nil {
		t.Fatal("confirmed on a former bridge's check")
	}
	if _, linked := c.o.guildLinkView(mpGuild).Links[0]; linked {
		t.Fatal("a former bridge's check linked")
	}
	// The former bridge, still a member, sends again: nothing is kept.
	c.propose(t, c.bridge.Fingerprint(), last)
	c.o.applyLinkCheckMeta(mpGuild, c.bridge.Fingerprint(), guildMeta{LinkCheck: check})
	if _, ok := c.o.heldPersonaMap(mpGuild); ok {
		t.Fatal("a former bridge's map was kept")
	}
	if c.o.checkFor(mpGuild, res.ClaimID) != nil {
		t.Fatal("a former bridge's check was kept")
	}
	// The new bridge's first map, at a low sequence, is taken.
	c.propose(t, next.Fingerprint(), c.proposal(1, true))
	if p, ok := c.o.heldPersonaMap(mpGuild); !ok || p.Seq != 1 {
		t.Fatal("the new bridge's map was shut out by the former bridge's sequence")
	}
}

// The link helpers of chronlink_test.go are for guild "g1", which is no
// entity id a bridge policy can name; these are the same for mpGuild.

func mpService(t *testing.T, id, owner *identity.Identity) *Service {
	t.Helper()
	s := chronicleTestService(t, id, owner)
	s.guilds = map[string]*domain.Guild{mpGuild: {ID: mpGuild, OwnerID: owner.PublicKey()}}
	return s
}

func mpLinkSvc(t *testing.T, self, owner *identity.Identity, archive []byte, members ...*identity.Identity) *Service {
	t.Helper()
	s := mpService(t, self, owner)
	ms := &memberSet{fprs: map[string]bool{}, keys: map[string][]byte{}, at: time.Now().Add(time.Hour)}
	for _, m := range members {
		f := m.Fingerprint()
		ms.fprs[f] = true
		ms.list = append(ms.list, f)
		ms.keys[f] = m.PublicKey()
	}
	s.memberSets = map[string]*memberSet{mpGuild: ms}
	if !s.ingestChronicle(mpGuild, archive) {
		t.Fatal("the archive did not ingest")
	}
	return s
}

func mpTableRaw(t *testing.T, s *Service) []byte {
	t.Helper()
	row, ok, err := s.store.LinkTable(mpGuild)
	if err != nil || !ok {
		t.Fatalf("no link table held: %v", err)
	}
	return row.Raw
}

func mpClaimRaw(t *testing.T, s *Service, id string) []byte {
	t.Helper()
	rows, err := s.store.LinkClaims(mpGuild)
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
