package app

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/mbxseal"
)

// Blind offers, step 1 of docs/MIGRATION-DISCORD.md 2.19: the record, its
// commitment and its seal.

func mbxKeysOf(t *testing.T, id *identity.Identity) *mbxseal.Keys {
	t.Helper()
	k, err := mbxseal.DeriveKeys(id.Seed())
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// The commitment, byte for byte: any build that makes or checks one must
// get this value.
func TestOfferToGoldenVector(t *testing.T) {
	pid := "00112233445566778899aabbccddeeff"
	o := bytes.Repeat([]byte{0x5a}, 16)
	key := bytes.Repeat([]byte{0xa5}, 32)
	got := offerTo("guild-1", pid, o, key)
	// Built by hand from the definition, four-byte big-endian lengths.
	var b []byte
	for _, p := range [][]byte{[]byte("concord-persona-offer/v1"), []byte("guild-1"), pidBytes(pid), o, key} {
		b = append(b, byte(len(p)>>24), byte(len(p)>>16), byte(len(p)>>8), byte(len(p)))
		b = append(b, p...)
	}
	sum := sha256.Sum256(b)
	if got != hex.EncodeToString(sum[:]) {
		t.Fatalf("offerTo %s does not follow the definition", got)
	}
	const want = "d90df47df91e406aab191a00ccfd2f2ccfd7db823b5212a558d26460f8d1567c"
	if got != want {
		t.Fatalf("offerTo = %s, want %s", got, want)
	}
}

// A seal made for one account opens on every device of that account and on
// no other account's, and only as version 2.
func TestOfferSealOpensOnlyForAddressee(t *testing.T) {
	alice, bob := mustID(t), mustID(t)
	ka, kb := mbxKeysOf(t, alice), mbxKeysOf(t, bob)
	pid := "00112233445566778899aabbccddeeff"
	o := make([]byte, 16)
	_, _ = rand.Read(o)
	seal, err := sealOffer(ka.Public(), o)
	if err != nil {
		t.Fatal(err)
	}
	id := offerIDOf(o)
	off := custodyOffer{To: offerTo("g1", pid, id, alice.PublicKey()), Seal: seal, At: time.Now().Unix(), Via: offerViaMember}
	if _, ok := parseOffer(off.raw()); !ok {
		t.Fatal("a well-made offer does not parse")
	}
	// Alice's other device derives the same keys from the seed.
	if got, ok := openOffer(mbxKeysOf(t, alice), "g1", pid, alice.PublicKey(), off); !ok || !bytes.Equal(got, o) {
		t.Fatal("the addressee's device did not open its offer")
	}
	if _, ok := openOffer(kb, "g1", pid, bob.PublicKey(), off); ok {
		t.Fatal("another account opened the offer")
	}
	// Bob holding Alice's seal still cannot claim it names him.
	if _, ok := openOffer(ka, "g1", pid, bob.PublicKey(), off); ok {
		t.Fatal("an opened seal satisfied the commitment for the wrong key")
	}
	if _, ok := openOffer(ka, "g2", pid, alice.PublicKey(), off); ok {
		t.Fatal("an offer opened for another guild")
	}
	// A classical seal is never an offer, even made to the length.
	v1, _ := mbxseal.SealV1(ka.Public().X25519, o)
	bad := off
	bad.Seal = base64.StdEncoding.EncodeToString(v1)
	if _, ok := parseOffer(bad.raw()); ok {
		t.Fatal("a classical seal parsed as an offer")
	}
	pad := append(append([]byte{0x02}, v1...), make([]byte, offerSealSize)...)[:offerSealSize]
	bad.Seal = base64.StdEncoding.EncodeToString(pad)
	if _, ok := openOffer(ka, "g1", pid, alice.PublicKey(), bad); ok {
		t.Fatal("a classical seal opened as an offer")
	}
	if !offerSatisfied("g1", pid, id, alice.PublicKey(), off) || offerSatisfied("g1", pid, id, bob.PublicKey(), off) || offerSatisfied("g1", pid, o, alice.PublicKey(), off) ||
		offerSatisfied("g1", pid, make([]byte, 16), alice.PublicKey(), off) {
		t.Fatal("offerSatisfied is wrong")
	}
}

// offerEntry is a register entry carrying an offer to key, made at at.
func offerEntry(t *testing.T, guild, pid string, to *identity.Identity, at int64) (custodyEntry, []byte) {
	t.Helper()
	o := make([]byte, 16)
	_, _ = rand.Read(o)
	seal, err := sealOffer(mbxKeysOf(t, to).Public(), o)
	if err != nil {
		t.Fatal(err)
	}
	off := custodyOffer{To: offerTo(guild, pid, offerIDOf(o), to.PublicKey()), Seal: seal, At: at, Via: offerViaMember}
	return custodyEntry{Pid: pid, Base: baseOpen, Offer: off.raw()}, offerIDOf(o)
}

func setCustody(t *testing.T, tb *linkTable, entries ...custodyEntry) {
	t.Helper()
	if entries == nil {
		entries = []custodyEntry{}
	}
	raw, err := json.Marshal(linkCustody{Mode: custodyAsk, Entries: entries})
	if err != nil {
		t.Fatal(err)
	}
	tb.Custody = raw
}

// An offer is in force for 90 days and closes the name to everyone while it
// is; past that the name is what its base says.
func TestOfferPast90DaysNotInForce(t *testing.T) {
	c := custodyCast(t)
	v := c.a.guildLinkView("g1")
	now := time.Now().Unix()
	fresh, _ := offerEntry(t, "g1", v.pid(0), c.alice, now-89*24*3600)
	old, _ := offerEntry(t, "g1", v.pid(1), c.alice, now-91*24*3600)
	ahead, _ := offerEntry(t, "g1", v.pid(2), c.alice, now+2*24*3600)
	raw := c.hostile(t, func(tb *linkTable) { setCustody(t, tb, fresh, old, ahead) })
	if !c.a.ingestLinkTable("g1", raw) {
		t.Fatal("the edition with offers did not ingest")
	}
	if !heldOn(c.a, 0) {
		t.Fatal("an offer in force does not close its name")
	}
	if heldOn(c.a, 1) {
		t.Fatal("an offer past 90 days still closes its name")
	}
	if heldOn(c.a, 2) {
		t.Fatal("an offer dated two days ahead is in force")
	}
}

// A malformed offer voids its entry: the name reads as held.
func TestOfferMalformedHoldsTheName(t *testing.T) {
	c := custodyCast(t)
	v := c.a.guildLinkView("g1")
	e, _ := offerEntry(t, "g1", v.pid(2), c.alice, time.Now().Unix())
	var off custodyOffer
	_ = json.Unmarshal(e.Offer, &off)
	off.Via = "carrier pigeon"
	e.Offer = off.raw()
	raw := c.hostile(t, func(tb *linkTable) { setCustody(t, tb, e) })
	c.a.ingestLinkTable("g1", raw)
	nv := c.a.guildLinkView("g1")
	if b, _, _, _ := nv.Reg.state(nv.pid(2)); b != baseHeld {
		t.Fatalf("a malformed offer left the name %s", b)
	}
}

// Sixty-four offers, the most in force at once, fit the room the table keeps
// beside its ids; a sixty-fifth puts the register over its caps.
func TestOfferTableSizeAt64(t *testing.T) {
	c := custodyCast(t)
	var entries []custodyEntry
	for i := 0; i < maxCustodyOffers; i++ {
		pid := make([]byte, 16)
		_, _ = rand.Read(pid)
		e, _ := offerEntry(t, "g1", hex.EncodeToString(pid), c.alice, time.Now().Unix())
		entries = append(entries, e)
	}
	empty := c.hostile(t, func(tb *linkTable) { setCustody(t, tb) })
	full := c.hostile(t, func(tb *linkTable) { setCustody(t, tb, entries...) })
	cost := len(full) - len(empty)
	t.Logf("64 offers take %d bytes (%d KiB) of the table", cost, cost/1024)
	if cost > linkTableReserve-16<<10 {
		t.Fatalf("64 offers take %d bytes, leaving less than 16 KiB of the %d reserved for links", cost, linkTableReserve)
	}
	if !c.a.ingestLinkTable("g1", full) {
		t.Fatal("a table with 64 offers did not ingest")
	}
	if c.a.guildLinkView("g1").Reg.Bad {
		t.Fatal("64 offers put the register over its caps")
	}
	extra, _ := offerEntry(t, "g1", c.a.guildLinkView("g1").pid(2), c.alice, time.Now().Unix())
	over := c.hostile(t, func(tb *linkTable) { setCustody(t, tb, append(entries, extra)...) })
	// On another client: the two editions share a seq.
	if !c.b.ingestLinkTable("g1", over) {
		t.Fatal("the edition with 65 offers did not ingest")
	}
	if !c.b.guildLinkView("g1").Reg.Bad {
		t.Fatal("65 offers did not put the register over its caps")
	}
}

// ---- steps 2 and 3: the member's device, and the owner's fold ----

// offerCast is the register cast with the owner having offered grace (1)
// to Bob and linus (2) to Alice, in an edition every client holds, the
// offer ids made as the owner's device makes them.
type offerCast struct {
	*linkCast
	oAlice, oBob []byte // the offer ids, public once accepted
	sAlice, sBob []byte // the secrets the seals hold
}

func newOfferCast(t *testing.T) *offerCast {
	t.Helper()
	c := custodyCast(t)
	c.a.mbxKeys, c.b.mbxKeys, c.o.mbxKeys = mbxKeysOf(t, c.alice), mbxKeysOf(t, c.bob), mbxKeysOf(t, c.owner)
	v := c.o.guildLinkView("g1")
	at := time.Now().Unix()
	k := c.o.personaKey("g1")
	mk := func(author int, to *identity.Identity) (custodyEntry, []byte) {
		pid := v.pid(author)
		sec := offerKeySecret(k, pid, to.PublicKey(), at)
		seal, err := sealOffer(mbxKeysOf(t, to).Public(), sec)
		if err != nil {
			t.Fatal(err)
		}
		off := custodyOffer{To: offerTo("g1", pid, offerIDOf(sec), to.PublicKey()), Seal: seal, At: at, Via: offerViaMember}
		return custodyEntry{Pid: pid, Base: baseOpen, Offer: off.raw()}, sec
	}
	eb, sb := mk(1, c.bob)
	ea, sa := mk(2, c.alice)
	raw := c.hostile(t, func(tb *linkTable) { setCustody(t, tb, eb, ea) })
	for name, s := range map[string]*Service{"owner": c.o, "Alice": c.a, "Bob": c.b} {
		if !s.ingestLinkTable("g1", raw) {
			t.Fatalf("%s's client did not take the edition with offers", name)
		}
	}
	// The owner's keys reach his members, as his profile carries them.
	pinAdvert(t, c.a, c.owner)
	pinAdvert(t, c.b, c.owner)
	return &offerCast{linkCast: c, oAlice: offerIDOf(sa), oBob: offerIDOf(sb), sAlice: sa, sBob: sb}
}

func offerClaim(t *testing.T, c *linkCast, as *identity.Identity, author int, pid string, o []byte) ([]byte, linkClaim) {
	t.Helper()
	m, _, _ := c.o.linkChronicle("g1")
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	a := m.Authors[author]
	ph := portraitHash(a.Avatar)
	cl := linkClaim{V: linkVersion, Guild: "g1", ID: hex.EncodeToString(id), Key: as.PublicKey(), Name: a.Name,
		Portrait: hex.EncodeToString(ph[:]), Chronicle: c.chronID(), Author: author, At: time.Now().Unix(),
		Pid: pid, Discord: pidMarker(pid), Offer: hex.EncodeToString(o)}
	cl.Sig2 = as.Sign(consentSigningBytes("g1", pidBytes(pid), cl.Name, ph, id, cl.Key, cl.At, o))
	cl.Sig = as.Sign(cl.signingBytes())
	raw, _ := json.Marshal(cl)
	return raw, cl
}

// No key but the addressee's satisfies an offer: each member's device finds
// only its own; another member cannot accept it, ask for the name, or
// forge a consent that cites it.
func TestOfferOnlyAddresseeSatisfies(t *testing.T) {
	c := newOfferCast(t)
	ma, _ := c.a.ChronicleMyOffers("g1")
	mb, _ := c.b.ChronicleMyOffers("g1")
	if len(ma) != 1 || ma[0].Author != 2 || ma[0].Name != "linus" || len(mb) != 1 || mb[0].Author != 1 {
		t.Fatalf("offers found: Alice %+v, Bob %+v", ma, mb)
	}
	pid2 := c.o.guildLinkView("g1").pid(2)
	if _, err := c.b.ChronicleOfferAccept("g1", pid2); !errors.Is(err, errNoOffer) {
		t.Fatalf("Bob accepted Alice's offer: %v", err)
	}
	if _, err := c.b.ChronicleLinkClaim("g1", c.chronID(), 2, ""); !errors.Is(err, errClaimHeld) {
		t.Fatalf("Bob asked for an offered name: %v", err)
	}
	// Even holding o, Bob's key does not open the commitment.
	raw, _ := offerClaim(t, c.linkCast, c.bob, 2, pid2, c.oAlice)
	if c.o.ingestLinkClaim("g1", raw) || c.a.ingestLinkClaim("g1", raw) {
		t.Fatal("a consent citing another account's offer was stored")
	}
	// Nor does an offer id for another name.
	raw, _ = offerClaim(t, c.linkCast, c.alice, 1, c.o.guildLinkView("g1").pid(1), c.oAlice)
	if c.o.ingestLinkClaim("g1", raw) {
		t.Fatal("a consent citing an offer of another name was stored")
	}
	// A consent whose offer id is stripped no longer verifies.
	_, cl := offerClaim(t, c.linkCast, c.alice, 2, pid2, c.oAlice)
	cl.Offer = ""
	strip, _ := json.Marshal(cl)
	if _, err := decodeLinkClaim(strip); err == nil {
		t.Fatal("a consent with its offer id stripped still verifies")
	}
}

// Before acceptance the table does not let anyone with the member list find
// the addressee: the commitment matches no member for any offer id that can
// be made from what is public, and no other account's keys open the seal.
func TestOfferTableHidesAddressee(t *testing.T) {
	c := newOfferCast(t)
	v := c.b.guildLinkView("g1")
	pid := v.pid(2)
	off, _ := v.Reg.offer(pid)
	guesses := [][]byte{make([]byte, 16), pidBytes(pid), []byte(off.To)[:16], offerIDOf(offerKeySecret(c.b.personaKey("g1"), pid, c.alice.PublicKey(), off.At))}
	for _, m := range []*identity.Identity{c.owner, c.alice, c.bob, c.mallory} {
		for _, g := range guesses {
			if offerTo("g1", pid, g, m.PublicKey()) == off.To {
				t.Fatal("the commitment was matched from public data")
			}
		}
	}
	for _, s := range []*Service{c.o, c.b} {
		if _, ok := openOffer(s.mbxKeys, "g1", pid, s.id.PublicKey(), off); ok {
			t.Fatal("another account opened Alice's offer")
		}
	}
	if _, err := c.b.mbxKeys.OpenV2(off.sealBytes()); err == nil {
		t.Fatal("Bob's keys open Alice's seal")
	}
}

// The link exists only once an edition carries it: Accept stores a consent
// every client holds, and the owner's device then publishes the link by
// itself, spending the offer in the same edition, with no role given.
func TestOfferAcceptFoldsIntoNextEdition(t *testing.T) {
	c := newOfferCast(t)
	pid2 := c.o.guildLinkView("g1").pid(2)
	roles := len(opsOf(c.o, "role_assign"))
	seqBefore := c.o.guildLinkView("g1").Table.Seq
	res, err := c.a.ChronicleOfferAccept("g1", pid2)
	if err != nil {
		t.Fatal(err)
	}
	raw := claimRaw(t, c.a, res.ClaimID)
	if !c.b.ingestLinkClaim("g1", raw) {
		t.Fatal("Bob's client did not store Alice's acceptance")
	}
	if _, linked := c.b.guildLinkView("g1").Links[2]; linked {
		t.Fatal("a link was drawn from the acceptance alone")
	}
	if ma, _ := c.a.ChronicleMyOffers("g1"); len(ma) != 1 || !ma[0].Accepted {
		t.Fatalf("Alice's sheet does not say she accepted: %+v", ma)
	}
	c.o.ingestLinkClaim("g1", raw)
	eventually(t, "the owner's fold", func() bool { return c.o.guildLinkView("g1").Table.Seq > seqBefore })
	v := c.o.guildLinkView("g1")
	l, ok := v.Links[2]
	if !ok || l.KeyFpr != c.alice.Fingerprint() || l.Evidence.Offer != hex.EncodeToString(c.oAlice) || l.Evidence.Basis != basisWord {
		t.Fatalf("the fold made no link from the offer: %+v", l)
	}
	if _, still := v.Reg.offer(pid2); still {
		t.Fatal("the offer was not spent in the edition that made the link")
	}
	if _, other := v.Reg.offer(v.pid(1)); !other {
		t.Fatal("the fold took Bob's offer too")
	}
	c.spread(t)
	if l, ok := c.b.guildLinkView("g1").Links[2]; !ok || l.KeyFpr != c.alice.Fingerprint() {
		t.Fatal("Bob's client does not draw the link the edition carries")
	}
	if ma, _ := c.a.ChronicleMyOffers("g1"); len(ma) != 0 {
		t.Fatalf("the offer still shows after the link: %+v", ma)
	}
	if n := len(opsOf(c.o, "role_assign")); n != roles {
		t.Fatalf("a link from an offer gave %d roles", n-roles)
	}
	if adds := opsOf(c.o, "link_add"); len(adds) == 0 || adds[len(adds)-1].RoleID != pid2 {
		t.Fatalf("no link_add line for the fold: %+v", adds)
	}
	// A piece that says it came from an offer the consent did not cite is
	// dropped by every client.
	forged := c.hostile(t, func(tb *linkTable) {
		for i := range tb.Links {
			if tb.Links[i].Author == 2 {
				tb.Links[i].Evidence[0].Offer = hex.EncodeToString(make([]byte, 16))
			}
		}
	})
	c.b.ingestLinkTable("g1", forged)
	if _, ok := c.b.guildLinkView("g1").Links[2]; ok {
		t.Fatal("a link whose offer id the consent does not sign was drawn")
	}
}

// A consent for another offer is not folded: an acceptance of an offer the
// owner has since replaced makes nothing.
func TestOfferConsentForAnotherOfferNotFolded(t *testing.T) {
	c := newOfferCast(t)
	pid2 := c.o.guildLinkView("g1").pid(2)
	res, err := c.a.ChronicleOfferAccept("g1", pid2)
	if err != nil {
		t.Fatal(err)
	}
	raw := claimRaw(t, c.a, res.ClaimID)
	at := time.Now().Unix() + 5
	s2 := offerKeySecret(c.o.personaKey("g1"), pid2, c.alice.PublicKey(), at)
	seal, _ := sealOffer(mbxKeysOf(t, c.alice).Public(), s2)
	off := custodyOffer{To: offerTo("g1", pid2, offerIDOf(s2), c.alice.PublicKey()), Seal: seal, At: at, Via: offerViaMember}
	next := c.hostile(t, func(tb *linkTable) { setCustody(t, tb, custodyEntry{Pid: pid2, Base: baseOpen, Offer: off.raw()}) })
	c.o.ingestLinkTable("g1", next)
	seq := c.o.guildLinkView("g1").Table.Seq
	if c.o.ingestLinkClaim("g1", raw) {
		t.Fatal("the owner stored a consent for an offer no longer in force")
	}
	c.o.foldOffers("g1")
	if v := c.o.guildLinkView("g1"); v.Table.Seq != seq || len(v.Links) != 0 {
		t.Fatal("a consent for another offer was folded")
	}
}

// No thanks: the owner's device takes the offer out; a decline is unreadable
// to every other device and unforgeable without the offer id.
func TestOfferDecline(t *testing.T) {
	c := newOfferCast(t)
	v0 := c.o.guildLinkView("g1")
	pid2 := v0.pid(2)
	off, _ := v0.Reg.offer(pid2)
	offBob, _ := v0.Reg.offer(v0.pid(1))
	ops := len(opsOf(c.o, opPersonaOffer))
	ownerKeys := mbxKeysOf(t, c.owner).Public()
	forge := func(sec []byte, to string) []byte {
		body, _ := json.Marshal(offerDeclineBody{To: to, MAC: hex.EncodeToString(offerDeclineMAC(sec, "g1", to))})
		env, _ := mbxseal.Seal(ownerKeys, body)
		raw, _ := json.Marshal(offerDecline{V: offerDeclineVersion, Guild: "g1", Env: env})
		return raw
	}
	for name, raw := range map[string][]byte{
		"random secret": forge(make([]byte, 16), off.To),
		"Bob's own":     forge(c.sBob, off.To),
		// The offer id is public once Alice accepts: it must not make a decline.
		"the public offer id": forge(c.oAlice, off.To),
		"to of no offer":      forge(c.sAlice, hex.EncodeToString(make([]byte, 32))),
		"Alice's for Bob":     forge(c.sAlice, offBob.To),
	} {
		if c.o.ingestOfferDecline("g1", raw) {
			t.Fatalf("the owner took a forged decline (%s)", name)
		}
	}
	if err := c.a.ChronicleOfferDecline("g1", pid2); err != nil {
		t.Fatal(err)
	}
	if ma, _ := c.a.ChronicleMyOffers("g1"); len(ma) != 0 {
		t.Fatal("the offer still shows on Alice's device after No thanks")
	}
	real := forge(c.sAlice, off.To)
	if c.b.ingestOfferDecline("g1", real) {
		t.Fatal("Bob's device took a decline it cannot check")
	}
	// What Alice's device sends is sealed: it names neither the offer nor her.
	sent := c.a.sealDecline("g1", off.To, "00")
	if sent == nil || bytes.Contains(sent, []byte(off.To)) {
		t.Fatal("the decline's record is not sealed to the owner")
	}
	seq := c.o.guildLinkView("g1").Table.Seq
	if !c.o.ingestOfferDecline("g1", real) {
		t.Fatal("the owner's device refused Alice's decline")
	}
	eventually(t, "the offer taken out", func() bool { return c.o.guildLinkView("g1").Table.Seq > seq })
	v := c.o.guildLinkView("g1")
	if _, still := v.Reg.offer(pid2); still || heldOn(c.o, 2) {
		t.Fatal("the declined offer is still in the register")
	}
	if _, other := v.Reg.offer(v.pid(1)); !other {
		t.Fatal("Bob's offer went with Alice's decline")
	}
	eventually(t, "the persona_offer line", func() bool { return len(opsOf(c.o, opPersonaOffer)) == ops+1 })
	if c.o.offerEnds("g1")[pid2].How != offerEndDeclined {
		t.Fatal("the owner's sheet does not know the offer was declined")
	}
	if bytes.Contains(real, []byte(c.alice.Fingerprint())) || bytes.Contains(real, c.alice.PublicKey()) {
		t.Fatal("the decline names the member")
	}
}

// Review 5-1: once Alice accepts, her offer id is public; a decline made
// with it is refused, and a real decline arriving after her acceptance
// leaves the link standing.
func TestOfferDeclineAfterAcceptKeepsTheLink(t *testing.T) {
	c := newOfferCast(t)
	v := c.o.guildLinkView("g1")
	pid2 := v.pid(2)
	off, _ := v.Reg.offer(pid2)
	res, err := c.a.ChronicleOfferAccept("g1", pid2)
	if err != nil {
		t.Fatal(err)
	}
	seq := v.Table.Seq
	c.o.ingestLinkClaim("g1", claimRaw(t, c.a, res.ClaimID))
	body, _ := json.Marshal(offerDeclineBody{To: off.To, MAC: hex.EncodeToString(offerDeclineMAC(c.sAlice, "g1", off.To))})
	env, _ := mbxseal.Seal(mbxKeysOf(t, c.owner).Public(), body)
	raw, _ := json.Marshal(offerDecline{V: offerDeclineVersion, Guild: "g1", Env: env})
	c.o.ingestOfferDecline("g1", raw)
	eventually(t, "the fold", func() bool { return c.o.guildLinkView("g1").Table.Seq > seq })
	time.Sleep(200 * time.Millisecond)
	if l, ok := c.o.guildLinkView("g1").Links[2]; !ok || l.KeyFpr != c.alice.Fingerprint() {
		t.Fatal("a decline after the acceptance undid the link")
	}
}

// Review 5-5: an offer this owner's account did not make (a former owner's,
// carried in the register) is never folded by his device.
func TestOfferNotMadeByThisOwnerIsNotFolded(t *testing.T) {
	c := newOfferCast(t)
	pid2 := c.o.guildLinkView("g1").pid(2)
	other := make([]byte, 32)
	_, _ = rand.Read(other)
	at := time.Now().Unix()
	sec := offerKeySecret(other, pid2, c.alice.PublicKey(), at)
	seal, _ := sealOffer(mbxKeysOf(t, c.alice).Public(), sec)
	off := custodyOffer{To: offerTo("g1", pid2, offerIDOf(sec), c.alice.PublicKey()), Seal: seal, At: at, Via: offerViaMember}
	raw := c.hostile(t, func(tb *linkTable) { setCustody(t, tb, custodyEntry{Pid: pid2, Base: baseOpen, Offer: off.raw()}) })
	for _, s := range []*Service{c.o, c.a} {
		s.ingestLinkTable("g1", raw)
	}
	res, err := c.a.ChronicleOfferAccept("g1", pid2)
	if err != nil {
		t.Fatal(err)
	}
	seq := c.o.guildLinkView("g1").Table.Seq
	c.o.ingestLinkClaim("g1", claimRaw(t, c.a, res.ClaimID))
	c.o.foldOffers("g1")
	if v := c.o.guildLinkView("g1"); v.Table.Seq != seq || len(v.Links) != 0 {
		t.Fatal("the owner's device folded an offer his account did not make")
	}
}

// validOfferJSON is a well-made offer on pid to a stranger, as raw JSON,
// for tests that need an offer in force and do not open it.
func validOfferJSON(t *testing.T, pid string) string {
	t.Helper()
	e, _ := offerEntry(t, "g1", pid, mustID(t), time.Now().Unix())
	return string(e.Offer)
}
