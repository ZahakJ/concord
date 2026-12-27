package app

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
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
	off := custodyOffer{To: offerTo("g1", pid, o, alice.PublicKey()), Seal: seal, At: time.Now().Unix(), Via: offerViaMember}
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
	if !offerSatisfied("g1", pid, o, alice.PublicKey(), off) || offerSatisfied("g1", pid, o, bob.PublicKey(), off) ||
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
	off := custodyOffer{To: offerTo(guild, pid, o, to.PublicKey()), Seal: seal, At: at, Via: offerViaMember}
	return custodyEntry{Pid: pid, Base: baseOpen, Offer: off.raw()}, o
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
