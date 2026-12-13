package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	goimage "image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/imgmeta"
)

// Slices 2 and 3 of MIGRATION-DISCORD 2: the current look (2.10) and Use this
// name and picture (2.9).

// lookCast is the link cast with Alice confirmed on author 0 (on the owner's
// word), and the table on every client.
func lookCast(t *testing.T) (*linkCast, string) {
	t.Helper()
	c := newLinkCast(t)
	r := c.claim(t, c.a, 0, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	relayTable(t, c)
	return c, r.ClaimID
}

func relayTable(t *testing.T, c *linkCast) {
	t.Helper()
	tb := tableRaw(t, c.o)
	for _, s := range []*Service{c.a, c.b} {
		s.ingestLinkTable("g1", tb)
	}
}

// relayLooks hands every look record from holds to each of to.
func relayLooks(from *Service, to ...*Service) {
	rows, _ := from.store.LinkLooks("g1")
	for _, r := range rows {
		for _, s := range to {
			s.ingestLinkLook("g1", r.Raw)
		}
	}
}

func signLook(t *testing.T, id *identity.Identity, claimID string, look bool, n uint64) []byte {
	t.Helper()
	l := linkLook{V: 1, Guild: "g1", Key: id.PublicKey(), Kind: evHand, Evidence: claimID, Look: look, N: n}
	l.Sig = id.Sign(l.signingBytes())
	raw, _ := json.Marshal(l)
	return raw
}

// lookOn is whether s draws author's rows with the member's current look.
func lookOn(s *Service, author int) bool {
	m, _, _ := s.guildChronicle("g1")
	lv := s.archiveLinks("g1", m)[author]
	return lv != nil && lv.Look
}

func TestChronLinkLookGolden(t *testing.T) {
	key := fixedID(t, 7)
	claimID := bytes.Repeat([]byte{0xab}, 16)
	b := lookSigningBytes("guild-1", key.PublicKey(), evHand, claimID, true, 3)
	if !bytes.HasPrefix(b, append([]byte{0, 0, 0, byte(len(linkLookDomain))}, linkLookDomain...)) {
		t.Fatalf("look string does not start with its length-prefixed domain")
	}
	// look as one byte, n as eight, each length-prefixed, at the end.
	if !bytes.HasSuffix(b, []byte{0, 0, 0, 1, 1, 0, 0, 0, 8, 0, 0, 0, 0, 0, 0, 0, 3}) {
		t.Fatalf("look and n are not one byte and eight: %x", b[len(b)-17:])
	}
	sum := sha256.Sum256(b)
	checkGolden(t, "look string", hex.EncodeToString(sum[:]), goldenLookString)
}

const goldenLookString = "a420cd7422c43795c895cf1a458c40fbc7332e2f2ef3a9a151dc83e276aacdb1"

// Each of the five rules alone turns the look off.
func TestChronLinkLookRules(t *testing.T) {
	c, claimID := lookCast(t)
	if lookOn(c.b, 0) {
		t.Fatal("the look is on before the member chose it")
	}
	if err := c.a.ChronicleLinkSetLook("g1", 0, true); err != nil {
		t.Fatal(err)
	}
	relayLooks(c.a, c.b, c.o)
	if !lookOn(c.b, 0) || !lookOn(c.o, 0) {
		t.Fatal("the member's choice did not draw her look")
	}

	// Rule 5: the owner's switch, and back.
	if err := c.o.ChronicleLinkLookPolicy("g1", true); err != nil {
		t.Fatal(err)
	}
	relayTable(t, c)
	if lookOn(c.b, 0) {
		t.Fatal("rule 5: the owner's switch did not keep the archive's names")
	}
	if err := c.a.ChronicleLinkSetLook("g1", 0, true); err == nil {
		t.Fatal("rule 5: the member turned it on while the owner has it off")
	}
	if err := c.o.ChronicleLinkLookPolicy("g1", false); err != nil {
		t.Fatal(err)
	}
	relayTable(t, c)
	if !lookOn(c.b, 0) {
		t.Fatal("leaving it to members again lost the member's choice")
	}

	// Rule 4: the account is no longer seated.
	seat(c.b, c.owner, c.bob, c.mallory)
	if lookOn(c.b, 0) {
		t.Fatal("rule 4: a member who left still wears the persona")
	}
	seat(c.b, c.owner, c.alice, c.bob, c.mallory)
	if !lookOn(c.b, 0) {
		t.Fatal("re-seated")
	}

	// Rule 3: the member turns it off; the highest record wins.
	if err := c.a.ChronicleLinkSetLook("g1", 0, false); err != nil {
		t.Fatal(err)
	}
	relayLooks(c.a, c.b)
	if lookOn(c.b, 0) {
		t.Fatal("rule 3: turned off, still drawn")
	}
	if err := c.a.ChronicleLinkSetLook("g1", 0, true); err != nil {
		t.Fatal(err)
	}
	relayLooks(c.a, c.b)
	if !lookOn(c.b, 0) {
		t.Fatal("turned on again")
	}

	// Rule 2: unconfirmed evidence never draws the look.
	v := c.b.guildLinkView("g1")
	l := v.Links[0]
	looks := lookIndex{l.KeyFpr + "|" + evInvite + "|" + l.Evidence.ID: true}
	l.Evidence = linkEvidence{Kind: evInvite, ID: l.Evidence.ID}
	if c.b.lookDrawn("g1", v, l, looks) {
		t.Fatal("rule 2: an unconfirmed invite drew the look")
	}
	l.Evidence.Confirmed = time.Now().Unix()
	if !c.b.lookDrawn("g1", v, l, looks) {
		t.Fatal("the same entry confirmed should draw it (only rule 2 differs)")
	}

	// Rule 1: a conflict on the persona.
	rb := c.claim(t, c.b, 0, "")
	bc, _ := decodeLinkClaim(claimRaw(t, c.b, rb.ClaimID))
	tb, _ := decodeLinkTable(tableRaw(t, c.o))
	tb.Seq += 10
	tb.Links = append(tb.Links, linkEntry{Author: 0, Key: c.bob.PublicKey(), Evidence: []linkEvidence{{
		Kind: evHand, ID: bc.ID, Accept: bc.Sig, At: bc.At, Confirmed: time.Now().Unix(), ConfirmedBy: "owner", Basis: basisWord}}})
	raw, err := encodeLinkTable(tb, c.owner.Sign)
	if err != nil || !c.b.ingestLinkTable("g1", raw) {
		t.Fatal("conflict table", err)
	}
	if lookOn(c.b, 0) {
		t.Fatal("rule 1: a persona in conflict drew a look")
	}
	_ = claimID
}

// The member's own unlink and the owner's unlink both restore the archive's
// name at once.
func TestChronLinkLookEndsWithTheLink(t *testing.T) {
	c, claimID := lookCast(t)
	if err := c.a.ChronicleLinkSetLook("g1", 0, true); err != nil {
		t.Fatal(err)
	}
	relayLooks(c.a, c.b, c.o)
	if err := c.o.ChronicleLinkRemove("g1", 0); err != nil {
		t.Fatal(err)
	}
	relayTable(t, c)
	if lookOn(c.b, 0) {
		t.Fatal("the owner's unlink left the look")
	}

	c2, claim2 := lookCast(t)
	_ = c2.a.ChronicleLinkSetLook("g1", 0, true)
	relayLooks(c2.a, c2.b)
	if err := c2.a.ChronicleLinkWithdraw("g1", claim2); err != nil {
		t.Fatal(err)
	}
	for _, u := range unlinkRaws(t, c2.a) {
		c2.b.ingestLinkUnlink("g1", u)
	}
	if lookOn(c2.b, 0) {
		t.Fatal("the member's own unlink left the look")
	}
	if _, ok := c2.b.store.LinkLook("g1", c2.alice.Fingerprint(), evHand, claim2); ok {
		t.Fatal("a look record for withdrawn evidence was kept")
	}
	_ = claimID
}

// Highest n wins; on equal n, false wins.
func TestChronLinkLookOrdering(t *testing.T) {
	c, claimID := lookCast(t)
	fpr := c.alice.Fingerprint()
	held := func() (uint64, bool) {
		r, _ := c.b.store.LinkLook("g1", fpr, evHand, claimID)
		return r.N, r.Look
	}
	if !c.b.ingestLinkLook("g1", signLook(t, c.alice, claimID, true, 5)) {
		t.Fatal("n=5 true")
	}
	if c.b.ingestLinkLook("g1", signLook(t, c.alice, claimID, false, 3)) {
		t.Fatal("a lower n replaced a higher one")
	}
	if n, look := held(); n != 5 || !look {
		t.Fatalf("held %d %v", n, look)
	}
	if !c.b.ingestLinkLook("g1", signLook(t, c.alice, claimID, false, 5)) {
		t.Fatal("false did not win the tie")
	}
	if c.b.ingestLinkLook("g1", signLook(t, c.alice, claimID, true, 5)) {
		t.Fatal("true won back an equal n")
	}
	if n, look := held(); n != 5 || look {
		t.Fatalf("held %d %v", n, look)
	}
	if !c.b.ingestLinkLook("g1", signLook(t, c.alice, claimID, true, 6)) || !lookOn(c.b, 0) {
		t.Fatal("a higher n did not win")
	}
	// The member's own client counts on from what it holds.
	relayLooks(c.b, c.a)
	if err := c.a.ChronicleLinkSetLook("g1", 0, false); err != nil {
		t.Fatal(err)
	}
	if r, _ := c.a.store.LinkLook("g1", fpr, evHand, claimID); r.N != 7 || r.Look {
		t.Fatalf("the member's client wrote n=%d look=%v", r.N, r.Look)
	}
}

// Nobody but the linked member can put a face on the persona, the owner
// included.
func TestChronLinkLookOnlyTheMember(t *testing.T) {
	c, claimID := lookCast(t)
	// Bob, a member, toggling Alice's look.
	if err := c.b.ChronicleLinkSetLook("g1", 0, true); err == nil {
		t.Fatal("a member set another member's look")
	}
	// The owner, the same.
	if err := c.o.ChronicleLinkSetLook("g1", 0, true); err == nil {
		t.Fatal("the owner set a member's look")
	}
	// A record by another key naming Alice's evidence is not stored.
	if c.b.ingestLinkLook("g1", signLook(t, c.bob, claimID, true, 1)) ||
		c.b.ingestLinkLook("g1", signLook(t, c.owner, claimID, true, 1)) {
		t.Fatal("a look record for evidence its key does not hold was stored")
	}
	// Alice's key with the owner's signature does not verify.
	l := linkLook{V: 1, Guild: "g1", Key: c.alice.PublicKey(), Kind: evHand, Evidence: claimID, Look: true, N: 1}
	l.Sig = c.owner.Sign(l.signingBytes())
	forged, _ := json.Marshal(l)
	if c.b.ingestLinkLook("g1", forged) {
		t.Fatal("a forged look record was stored")
	}
	// Alice's own record for evidence she does not hold.
	if c.b.ingestLinkLook("g1", signLook(t, c.alice, strings.Repeat("ee", 16), true, 1)) {
		t.Fatal("a look record for evidence not in the table was stored")
	}
	// Replayed into another guild.
	other := linkLook{V: 1, Guild: "g2", Key: c.alice.PublicKey(), Kind: evHand, Evidence: claimID, Look: true, N: 1}
	other.Sig = c.alice.Sign(other.signingBytes())
	oraw, _ := json.Marshal(other)
	if c.b.ingestLinkLook("g1", oraw) {
		t.Fatal("another guild's look record was stored")
	}
	if lookOn(c.b, 0) {
		t.Fatal("drawn")
	}
	// The owner cannot force it on: no table value turns it on, and every
	// value but absent keeps the archive's names.
	if !c.b.ingestLinkLook("g1", signLook(t, c.alice, claimID, true, 1)) || !lookOn(c.b, 0) {
		t.Fatal("Alice's own record")
	}
	for _, val := range []string{"current", "on", "members", lookPolicyArchive} {
		tb, _ := decodeLinkTable(tableRaw(t, c.b))
		tb.Seq++
		tb.Look = val
		raw, _ := encodeLinkTable(tb, c.owner.Sign)
		if !c.b.ingestLinkTable("g1", raw) {
			t.Fatal("ingest")
		}
		if lookOn(c.b, 0) {
			t.Fatalf("the table's look %q drew a member's look", val)
		}
	}
	// And with Alice's record off, no policy turns it on.
	c3, claim3 := lookCast(t)
	tb, _ := decodeLinkTable(tableRaw(t, c3.o))
	tb.Seq++
	tb.Look = "current"
	raw, _ := encodeLinkTable(tb, c3.owner.Sign)
	c3.b.ingestLinkTable("g1", raw)
	if lookOn(c3.b, 0) {
		t.Fatal("the owner forced the look on")
	}
	_ = claim3
}

// The archive's name is on the row in every state.
func TestChronLinkLookKeepsTheArchiveName(t *testing.T) {
	c, _ := lookCast(t)
	m, _, _ := c.b.guildChronicle("g1")
	msg := chronicleMessage{ID: "x", Author: 0, Content: "hello"}
	check := func(state string) {
		v := archiveView(m, msg, nil, c.b.archiveLinks("g1", m))
		if v.Author != m.Authors[0].Name {
			t.Fatalf("%s: the row's author is %q, not the archive's %q", state, v.Author, m.Authors[0].Name)
		}
	}
	check("linked")
	_ = c.a.ChronicleLinkSetLook("g1", 0, true)
	relayLooks(c.a, c.b)
	if !lookOn(c.b, 0) {
		t.Fatal("look")
	}
	check("current look")
	seat(c.b, c.owner, c.bob)
	check("member left")
}

// The owner's links and unlinks are in the moderation log; nobody else can
// write those ops.
func TestChronLinkAuditOps(t *testing.T) {
	c, _ := lookCast(t)
	if err := c.o.ChronicleLinkRemove("g1", 0); err != nil {
		t.Fatal(err)
	}
	m, _, _ := c.o.guildChronicle("g1")
	var types []string
	for _, raw := range c.o.govOpsFor("g1") {
		var o govOp
		_ = json.Unmarshal(raw, &o)
		if o.Type == "link_add" || o.Type == "link_remove" {
			if o.Target != c.alice.Fingerprint() || o.Name != m.Authors[0].Name {
				t.Fatalf("%s names %q / %q", o.Type, o.Target, o.Name)
			}
			types = append(types, o.Type)
		}
	}
	if strings.Join(types, ",") != "link_add,link_remove" {
		t.Fatalf("audit ops: %v", types)
	}
	log, err := c.o.GovernanceLog("g1", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, e := range log {
		if (e.Type == "link_add" || e.Type == "link_remove") && e.Name == m.Authors[0].Name {
			seen++
		}
	}
	if seen != 2 {
		t.Fatalf("the moderation log shows %d of the 2 link ops", seen)
	}
	// A member's link_add, and the owner's with no member in it, are kept
	// in the log as refused and change nothing.
	o := govOp{Seq: 1, Signer: c.alice.PublicKey(), Type: "link_add", Target: c.alice.Fingerprint(), Name: "ada", Time: time.Now().UnixNano()}
	o.Sig = c.alice.Sign(o.signingBytes())
	c.o.ingestGovOp("g1", o, false)
	bad := govOp{Seq: 99, Signer: c.owner.PublicKey(), Type: "link_remove", Target: "nobody", Name: "ada", Time: time.Now().UnixNano()}
	bad.Sig = c.owner.Sign(bad.signingBytes())
	c.o.ingestGovOp("g1", bad, false)
	log, _ = c.o.GovernanceLog("g1", 0, 50)
	for _, e := range log {
		if e.Hash == o.hash() || e.Hash == bad.hash() {
			if e.Applied {
				t.Fatalf("a refused link op was applied: %+v", e)
			}
		} else if (e.Type == "link_add" || e.Type == "link_remove") && !e.Applied {
			t.Fatalf("the owner's link op was refused: %+v", e)
		}
	}
}

// Look records travel in sync, after the table.
func TestChronLinkLookTravelsInSync(t *testing.T) {
	c, _ := lookCast(t)
	_ = c.a.ChronicleLinkSetLook("g1", 0, true)
	d := linkSvc(t, mustID(t), c.owner, c.archive, c.owner, c.alice, c.bob, c.mallory)
	tb, cl, ul, lk := c.a.linkRecordsForSync("g1")
	if len(lk) != 1 {
		t.Fatalf("served %d look records", len(lk))
	}
	d.applySyncedLinks("g1", tb, cl, ul, lk)
	if !lookOn(d, 0) {
		t.Fatal("a peer that joined later does not draw the look")
	}
	// The digest lists it, so a requester holding it is not sent it again.
	src := syncSource{}
	src.linkTable, src.linkClaims, src.linkUnlinks, src.linkLooks = d.linkRecordsForSync("g1")
	have := sourceDigest(src)
	if len(have.LinkLooks) != 1 {
		t.Fatalf("digest: %+v", have.LinkLooks)
	}
}

// ---- slice 3: Use this name and picture ----

// pictureCast is lookCast with the owner's export located: a folder holding
// author 0's original portrait, a 600x400 PNG.
func pictureCast(t *testing.T) (*linkCast, string) {
	t.Helper()
	c := newLinkCast(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "media"), 0o755); err != nil {
		t.Fatal(err)
	}
	img := goimage.NewRGBA(goimage.Rect(0, 0, 600, 400))
	for y := 0; y < 400; y++ {
		for x := 0; x < 600; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 90, 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	if err := os.WriteFile(filepath.Join(dir, "media", "ada.png"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	m, chronID, _ := c.o.guildChronicle("g1")
	amap := authorMap{Chronicle: chronID, Dir: dir}
	for i, a := range m.Authors {
		e := authorMapEntry{Index: i, Name: a.Name, Display: a.Name}
		e.Avatar = "media/ada.png" // every author points at a picture
		amap.Authors = append(amap.Authors, e)
	}
	raw, _ := json.Marshal(amap)
	if err := c.o.store.SaveLinkAuthorMap("g1", raw); err != nil {
		t.Fatal(err)
	}
	r := c.claim(t, c.a, 0, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	relayTable(t, c)
	// Alice's client fetches through a channel of the guild; the blob comes
	// from the owner, as it would over the network.
	for _, s := range []*Service{c.a, c.b} {
		s.guilds["g1"].Channels = []domain.Channel{{ID: "ch1", GuildID: "g1", Name: "general"}}
		s.channelToGuild = map[string]string{"ch1": "g1"}
		s.nicks = map[string]map[string]string{}
	}
	tbl, _ := decodeLinkTable(tableRaw(t, c.a))
	for _, e := range tbl.Links {
		if mt := linkPictureRe.FindStringSubmatch(e.Picture); mt != nil {
			ct, ok, _ := c.o.store.GetAttachment(mt[1])
			if !ok {
				t.Fatal("the owner does not hold the picture he attached")
			}
			_ = c.a.store.SaveAttachment(mt[1], ct)
		}
	}
	return c, r.ClaimID
}

func TestChronLinkPictureAttachedOnlyForTheLink(t *testing.T) {
	c, _ := pictureCast(t)
	tbl, _ := decodeLinkTable(tableRaw(t, c.o))
	if len(tbl.Links) != 1 || !linkPictureRe.MatchString(tbl.Links[0].Picture) {
		t.Fatalf("the link has no picture: %+v", tbl.Links)
	}
	// Every author's map entry points at a picture; only the linked one got
	// one, and attaching for existing links touches only links.
	if n, err := c.o.ChronicleLinkAttachPictures("g1"); err != nil || n != 0 {
		t.Fatalf("attach again: %d %v", n, err)
	}
	// A declined claim gets nothing.
	r := c.claim(t, c.b, 1, "")
	if err := c.o.ChronicleLinkDecline("g1", c.bob.Fingerprint(), r.ClaimID); err != nil {
		t.Fatal(err)
	}
	tbl, _ = decodeLinkTable(tableRaw(t, c.o))
	for _, e := range tbl.Links {
		if e.Author != 0 {
			t.Fatalf("an unlinked persona has an entry: %+v", e)
		}
	}
	// A link made before the export was located gets one on request.
	c2 := newLinkCast(t)
	r2 := c2.claim(t, c2.a, 0, "")
	_ = c2.o.ChronicleLinkConfirm("g1", c2.alice.Fingerprint(), r2.ClaimID, basisWord, "", "")
	t2, _ := decodeLinkTable(tableRaw(t, c2.o))
	if t2.Links[0].Picture != "" {
		t.Fatal("a picture without a located export")
	}
	if _, err := c2.o.ChronicleLinkAttachPictures("g1"); err == nil {
		t.Fatal("attach without a located export")
	}
	if _, err := c2.a.ChronicleLinkAttachPictures("g1"); err == nil {
		t.Fatal("a member attached pictures")
	}
}

func TestChronLinkPreviewTakesTheOwnersPicture(t *testing.T) {
	c, _ := pictureCast(t)
	pv, err := c.a.ChronicleLinkLookPreview("g1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if pv.Source != "owner" || !strings.HasPrefix(pv.Picture, "data:image/jpeg;base64,") {
		t.Fatalf("preview: source %q", pv.Source)
	}
	plain, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(pv.Picture, "data:image/jpeg;base64,"))
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(plain))
	if err != nil || cfg.Width != linkPictureSide || cfg.Height != linkPictureSide {
		t.Fatalf("picture %dx%d %v", cfg.Width, cfg.Height, err)
	}
	if len(pv.Picture) > maxAvatarBytes {
		t.Fatal("over the profile picture's limit")
	}
	// Only the linked member may preview it.
	if _, err := c.b.ChronicleLinkLookPreview("g1", 0); err == nil {
		t.Fatal("another member previewed Alice's persona")
	}
}

// What the member's client takes from an attached picture.
func TestChronLinkHostilePicture(t *testing.T) {
	// Oversized.
	if _, err := linkPictureURI(bytes.Repeat([]byte{0xff}, maxAvatarBytes+1)); err == nil {
		t.Fatal("an oversized picture was taken")
	}
	// Not a picture.
	if _, err := linkPictureURI([]byte("<svg onload=alert(1)>")); err == nil {
		t.Fatal("not a picture, taken")
	}
	// A header claiming more than the cap.
	big := goimage.NewGray(goimage.Rect(0, 0, 2000, 1))
	var bb bytes.Buffer
	_ = png.Encode(&bb, big)
	if _, err := linkPictureURI(bb.Bytes()); err == nil {
		t.Fatal("a 2000-pixel picture was taken")
	}
	// Metadata is stripped.
	small := goimage.NewRGBA(goimage.Rect(0, 0, 32, 32))
	var jb bytes.Buffer
	_ = jpeg.Encode(&jb, small, nil)
	j := jb.Bytes()
	exif := append([]byte{0xFF, 0xE1, 0x00, 0x16}, []byte("Exif\x00\x00GPS-SECRET-PLACE")...)
	withMeta := append(append(append([]byte{}, j[:2]...), exif...), j[2:]...)
	uri, err := linkPictureURI(withMeta)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri, "data:image/jpeg;base64,"))
	if bytes.Contains(out, []byte("GPS-SECRET")) || imgmeta.Format(out) != "jpeg" {
		t.Fatal("metadata survived")
	}
	// A token of the wrong shape is no picture.
	for _, tok := range []string{"", "https://example.com/a.png", "concord://attach/v1/zz/x/jpeg/1x1", "concord://file/v1/" + strings.Repeat("a", 64)} {
		if linkPictureRe.MatchString(tok) {
			t.Fatalf("token %q accepted", tok)
		}
	}
}

func TestChronLinkUseLookIsAnOrdinaryProfileChange(t *testing.T) {
	c, _ := pictureCast(t)
	_ = c.a.setOwnNameAvatar(ptr("Alice"), nil)
	_ = c.a.store.SetSetting("bio", "chemistry")
	before := c.a.SelfProfile()
	m, _, _ := c.a.guildChronicle("g1")
	persona := m.Authors[0].Name

	if err := c.a.ChronicleLinkUseLook("g1", 0, "profile", true, pvHash(t, c.a)); err != nil {
		t.Fatal(err)
	}
	after := c.a.SelfProfile()
	if after.Name != persona || !strings.HasPrefix(after.Avatar, "data:image/jpeg") {
		t.Fatalf("applied: %q", after.Name)
	}
	if after.UpdatedAt <= before.UpdatedAt {
		t.Fatal("not stamped as a profile edit")
	}
	// Nothing else changed.
	a, b := before, after
	a.Name, a.Avatar, a.UpdatedAt = "", "", 0
	b.Name, b.Avatar, b.UpdatedAt = "", "", 0
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if !bytes.Equal(ja, jb) {
		t.Fatalf("other fields changed:\n%s\n%s", ja, jb)
	}
	if c.a.NickOf("g1", c.alice.Fingerprint()) != "" {
		t.Fatal("a nickname was set")
	}
	// Unlinking does not undo it.
	if err := c.o.ChronicleLinkRemove("g1", 0); err != nil {
		t.Fatal(err)
	}
	relayTable(t, c)
	if c.a.SelfProfile().Name != persona {
		t.Fatal("the unlink followed into the profile")
	}
	// One Undo.
	if u := c.a.ChronicleLinkLookUndoable(); !u.Available || u.Guild != "g1" || u.Author != 0 {
		t.Fatalf("undo: %+v", u)
	}
	if err := c.a.ChronicleLinkUndoLook(); err != nil {
		t.Fatal(err)
	}
	back := c.a.SelfProfile()
	if back.Name != "Alice" || back.Avatar != before.Avatar {
		t.Fatalf("undo restored %q", back.Name)
	}
	if err := c.a.ChronicleLinkUndoLook(); err == nil {
		t.Fatal("a second Undo")
	}
}

func TestChronLinkUseLookNicknameOnly(t *testing.T) {
	c, _ := pictureCast(t)
	_ = c.a.setOwnNameAvatar(ptr("Alice"), nil)
	before, _ := json.Marshal(c.a.SelfProfile())
	m, _, _ := c.a.guildChronicle("g1")
	if err := c.a.ChronicleLinkUseLook("g1", 0, "guild", false, ""); err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(c.a.SelfProfile())
	if !bytes.Equal(before, after) {
		t.Fatal("a nickname-only apply touched the profile")
	}
	if c.a.NickOf("g1", c.alice.Fingerprint()) != m.Authors[0].Name {
		t.Fatal("the nickname was not set")
	}
	// A later profile edit ends the Undo.
	_ = c.a.setOwnNameAvatar(ptr("Alice B"), nil)
	if c.a.ChronicleLinkLookUndoable().Available {
		t.Fatal("the Undo outlived the next profile edit")
	}
	if err := c.a.ChronicleLinkUndoLook(); err == nil {
		t.Fatal("undo after an edit")
	}
	// Refusals: not linked, nothing chosen, no picture.
	if err := c.b.ChronicleLinkUseLook("g1", 0, "profile", false, ""); err == nil {
		t.Fatal("another member took Alice's persona")
	}
	if err := c.a.ChronicleLinkUseLook("g1", 0, "", false, ""); err == nil {
		t.Fatal("nothing chosen")
	}
	if err := c.a.ChronicleLinkUseLook("g1", 0, "elsewhere", false, ""); err == nil {
		t.Fatal("a bad place")
	}
}

func ptr(s string) *string { return &s }

func FuzzDecodeLinkLook(f *testing.F) {
	id := fixedID(f, 9)
	l := linkLook{V: 1, Guild: "g1", Key: id.PublicKey(), Kind: evHand, Evidence: strings.Repeat("ab", 16), Look: true, N: 1}
	l.Sig = id.Sign(l.signingBytes())
	raw, _ := json.Marshal(l)
	f.Add(raw)
	f.Add([]byte(`{"v":1}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		if got, err := decodeLinkLook(b); err == nil && (got.N == 0 || len(got.Key) != 32) {
			t.Fatalf("decoded an invalid look record: %+v", got)
		}
	})
}

// A WebP original: this build has no WebP decoder (golang.org/x/image is not
// a dependency), so the owner's client attaches no picture. The link is made
// all the same and the member is offered the archive's portrait. Benzene's
// export holds its portraits as PNG (53 of 53), as DiscordChatExporter
// saves them.
func TestChronLinkWebPOriginalFallsBackToTheArchivePortrait(t *testing.T) {
	c := newLinkCast(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "media"), 0o755); err != nil {
		t.Fatal(err)
	}
	// RIFF....WEBP VP8X, a 128x128 canvas by its header: CheckImage takes it.
	webp := []byte("RIFF\x00\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x00\x00\x00\x00\x7f\x00\x00\x7f\x00\x00")
	webp = append(webp, make([]byte, 32)...)
	if err := os.WriteFile(filepath.Join(dir, "media", "grace.webp"), webp, 0o644); err != nil {
		t.Fatal(err)
	}
	m, chronID, _ := c.o.guildChronicle("g1")
	amap := authorMap{Chronicle: chronID, Dir: dir}
	for i, a := range m.Authors {
		amap.Authors = append(amap.Authors, authorMapEntry{Index: i, Name: a.Name, Display: a.Name, Avatar: "media/grace.webp"})
	}
	raw, _ := json.Marshal(amap)
	if err := c.o.store.SaveLinkAuthorMap("g1", raw); err != nil {
		t.Fatal(err)
	}
	if pic := c.o.ownerLinkPicture("g1", &amap, 1); pic != "" {
		t.Fatalf("a picture was made from a WebP this build cannot decode: %q", pic)
	}
	r := c.claim(t, c.a, 1, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), r.ClaimID, basisWord, "", ""); err != nil {
		t.Fatalf("the link failed over its picture: %v", err)
	}
	relayTable(t, c)
	tbl, _ := decodeLinkTable(tableRaw(t, c.a))
	if len(tbl.Links) != 1 || tbl.Links[0].Picture != "" {
		t.Fatalf("entry: %+v", tbl.Links)
	}
	pv, err := c.a.ChronicleLinkLookPreview("g1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if pv.Source != "archive" || pv.Picture == "" {
		t.Fatalf("preview: source %q", pv.Source)
	}
	if n, err := c.o.ChronicleLinkAttachPictures("g1"); err != nil || n != 0 {
		t.Fatalf("attach: %d %v", n, err)
	}
}

// pvHash is the preview's picture hash, as the page sends it back.
func pvHash(t *testing.T, s *Service) string {
	t.Helper()
	pv, err := s.ChronicleLinkLookPreview("g1", 0)
	if err != nil {
		t.Fatal(err)
	}
	return pv.PictureHash
}

// Apply refuses a picture whose hash is not the preview's.
func TestChronLinkUseLookNeedsThePreviewedPicture(t *testing.T) {
	c, _ := pictureCast(t)
	if err := c.a.ChronicleLinkUseLook("g1", 0, "", true, ""); err == nil {
		t.Fatal("Apply took a picture with no preview hash")
	}
	if err := c.a.ChronicleLinkUseLook("g1", 0, "", true, strings.Repeat("0", 64)); err == nil {
		t.Fatal("Apply took a picture with another hash")
	}
	if err := c.a.ChronicleLinkUseLook("g1", 0, "", true, pvHash(t, c.a)); err != nil {
		t.Fatal(err)
	}
}

// Undo restores before it clears, and keeps what it could not restore.
func TestChronLinkUndoKeepsWhatFailed(t *testing.T) {
	c, _ := pictureCast(t)
	_ = c.a.setOwnNameAvatar(ptr("Alice"), nil)
	before := c.a.selfProfileFields().Avatar
	if err := c.a.ChronicleLinkUseLook("g1", 0, "guild", true, pvHash(t, c.a)); err != nil {
		t.Fatal(err)
	}
	// The guild goes away under the nickname: its part cannot be put back.
	g := c.a.guilds["g1"]
	delete(c.a.guilds, "g1")
	if err := c.a.ChronicleLinkUndoLook(); err == nil {
		t.Fatal("a partial Undo reported success")
	}
	if c.a.selfProfileFields().Avatar != before {
		t.Fatal("the picture was not put back")
	}
	if u := c.a.ChronicleLinkLookUndoable(); !u.Available {
		t.Fatal("the Undo for the nickname was lost")
	}
	c.a.guilds["g1"] = g
	if err := c.a.ChronicleLinkUndoLook(); err != nil {
		t.Fatal(err)
	}
	if c.a.NickOf("g1", c.alice.Fingerprint()) != "" || c.a.ChronicleLinkLookUndoable().Available {
		t.Fatal("the rest was not undone")
	}
}

// The member's client reads at most a profile picture's worth of blob.
func TestChronLinkPictureFetchIsCapped(t *testing.T) {
	c, _ := pictureCast(t)
	id := strings.Repeat("ab", 32)
	if err := c.a.store.SaveAttachment(id, make([]byte, maxAvatarBytes+64)); err != nil {
		t.Fatal(err)
	}
	keys := base64.RawURLEncoding.EncodeToString(make([]byte, 56))
	if _, err := c.a.fetchLinkPictureBlob("g1", id, keys); err == nil {
		t.Fatal("an oversized blob was read as a picture")
	}
}

// n past the signed range is refused; the member's counter survives a prune.
func TestChronLinkLookCounter(t *testing.T) {
	c, claimID := lookCast(t)
	if c.b.ingestLinkLook("g1", signLook(t, c.alice, claimID, true, 1<<63)) {
		t.Fatal("n = 2^63 was taken")
	}
	if err := c.a.ChronicleLinkSetLook("g1", 0, true); err != nil {
		t.Fatal(err)
	}
	relayLooks(c.a, c.b)
	if err := c.o.ChronicleLinkRemove("g1", 0); err != nil {
		t.Fatal(err)
	}
	tb := tableRaw(t, c.o)
	c.a.ingestLinkTable("g1", tb) // Bob misses this edition and keeps n=1
	if rows, _ := c.a.store.LinkLooks("g1"); len(rows) != 0 {
		t.Fatalf("a removed link's look was kept: %d", len(rows))
	}
	r := c.claim(t, c.a, 0, "")
	_ = c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), r.ClaimID, basisWord, "", "")
	relayTable(t, c)
	if err := c.a.ChronicleLinkSetLook("g1", 0, false); err != nil {
		t.Fatal(err)
	}
	row, _ := c.a.store.LinkLook("g1", c.alice.Fingerprint(), evHand, r.ClaimID)
	if row.N <= 1 {
		t.Fatalf("the counter restarted after a prune: n=%d", row.N)
	}
}
