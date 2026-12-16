package app

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// The reader-side bot rule (linkbots.go, MIGRATION-DISCORD 2.15). Each case
// is tried on a reader that is not the owner as well as on the owner, since
// the point of the rule is that no honest reader leans on the bot's own
// machine to keep it out.

// markBot folds a bot mark into s's view of the guild, as a governance op
// would.
func markBot(s *Service, guildID, fpr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.govState[guildID]
	if st.Bots == nil {
		st.Bots = map[string]bool{}
	}
	if st.owner == "" {
		st.owner = s.effectiveOwnerLocked(guildID)
	}
	st.Bots[fpr] = true
	s.govState[guildID] = st
	if s.govGen == nil {
		s.govGen = map[string]uint64{}
	}
	s.govGen[guildID]++
}

func TestLinkBotKeyClaimNotStored(t *testing.T) {
	c := newLinkCast(t)
	res, err := c.b.ChronicleLinkClaim("g1", c.chronID(), 0, "")
	if err != nil {
		t.Fatal(err)
	}
	raw := claimRaw(t, c.b, res.ClaimID)
	for _, s := range []*Service{c.o, c.a} {
		markBot(s, "g1", c.bob.Fingerprint())
		if s.ingestLinkClaim("g1", raw) {
			t.Fatal("a bot's claim was stored")
		}
	}
	// The bot's own client refuses to sign one.
	markBot(c.b, "g1", c.bob.Fingerprint())
	if _, err := c.b.ChronicleLinkClaim("g1", c.chronID(), 1, ""); err != errLinkBotKey {
		t.Fatalf("a bot signed a claim: %v", err)
	}
}

func TestLinkBotKeyEntryNotHonoured(t *testing.T) {
	c := newLinkCast(t)
	res := c.claim(t, c.b, 0, "")
	if err := c.o.ChronicleLinkConfirm("g1", c.bob.Fingerprint(), res.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	raw := tableRaw(t, c.o)
	if !c.a.ingestLinkTable("g1", raw) || linkedTo(c.a, 0) != c.bob.Fingerprint() {
		t.Fatal("the honest link was not drawn")
	}
	// Bob turns out to be a bot. Alice's client stops drawing the entry,
	// and still holds and relays the owner's bytes untouched.
	markBot(c.a, "g1", c.bob.Fingerprint())
	if linkedTo(c.a, 0) != "" {
		t.Fatal("a bot key's entry is honoured")
	}
	table, _, _, _ := c.a.linkRecordsForSync("g1")
	if !bytes.Equal(table, raw) {
		t.Fatal("the table is not relayed byte for byte")
	}
	// A fresh reader that learns the table after the mark refuses it the
	// same way, and stores it.
	fresh := linkSvc(t, c.mallory, c.owner, c.archive, c.owner, c.alice, c.bob, c.mallory)
	markBot(fresh, "g1", c.bob.Fingerprint())
	if !fresh.ingestLinkTable("g1", raw) {
		t.Fatal("the owner's table was not stored")
	}
	if linkedTo(fresh, 0) != "" {
		t.Fatal("a bot key's entry is honoured on ingest")
	}
	// The owner's device confirms no claim of a bot.
	res2 := c.claim(t, c.a, 1, "")
	markBot(c.o, "g1", c.alice.Fingerprint())
	if err := c.o.ChronicleLinkConfirm("g1", c.alice.Fingerprint(), res2.ClaimID, basisWord, "", ""); err != errLinkBotKey {
		t.Fatalf("the owner confirmed a bot: %v", err)
	}
}

func TestLinkBridgeKeyNeverLinked(t *testing.T) {
	c := newMirrorCast(t)
	if _, err := c.b.ChronicleLinkClaim(mpGuild, c.chronID(), 1, ""); err != errLinkBridgeKey {
		t.Fatalf("the bridge signed a claim: %v", err)
	}
}

func TestLinkHumanKeyOnBotPersonaRefused(t *testing.T) {
	c := newMirrorCast(t)
	c.propose(t, c.bridge.Fingerprint(), c.proposal(1, true))
	if _, err := c.o.MirrorAuthorsApply(mpGuild); err != nil {
		t.Fatal(err)
	}
	c.carry(t)
	// Bob's Discord account is a human now: Alice links to it.
	c.personaEverywhere(t, c.pidBob, "Bob")
	res, err := c.a.ChronicleLinkClaim(mpGuild, c.chronID(), 1, "")
	if err != nil {
		t.Fatal(err)
	}
	raw := mpClaimRaw(t, c.a, res.ClaimID)
	if !c.o.ingestLinkClaim(mpGuild, raw) {
		t.Fatal("the honest claim was refused")
	}
	if err := c.o.ChronicleLinkConfirm(mpGuild, c.alice.Fingerprint(), res.ClaimID, basisWord, "", ""); err != nil {
		t.Fatal(err)
	}
	c.carry(t)
	if lv := c.a.guildLinkView(mpGuild).Links[1]; lv.KeyFpr != c.alice.Fingerprint() {
		t.Fatal("the honest link was not drawn")
	}
	// The mirror says the persona is a bot: no reader draws a person's key
	// on it any more, and no new claim on it is stored or signed.
	p := Persona{V: 1, Guild: mpGuild, Net: "discord", Pid: c.pidBob, Seq: 2, Name: "Bob", Bot: true}
	braw := signPersona(t, c.bridge, p)
	for _, s := range []*Service{c.o, c.a, c.b} {
		if ok, err := s.ingestPersona(mpGuild, braw, time.Now().Add(time.Hour)); !ok || err != nil {
			t.Fatalf("persona refused: %v", err)
		}
		if _, linked := s.guildLinkView(mpGuild).Links[1]; linked {
			t.Fatal("a human key is drawn on a bot persona")
		}
	}
	if _, err := c.a.ChronicleLinkClaim(mpGuild, c.chronID(), 1, ""); err != errLinkBotPersona {
		t.Fatalf("a claim on a bot persona was signed: %v", err)
	}
	if c.o.ingestLinkClaim(mpGuild, raw) {
		t.Fatal("a claim on a bot persona was stored")
	}
}

func TestLinkBotKeyInviteAcceptanceRefused(t *testing.T) {
	c := newPinvCast(t)
	seed, _ := c.mint(t, "100")
	b, r := c.join(seed, c.carol, "p")
	if r != "" {
		t.Fatal(r)
	}
	c.admit(c.carol)
	markBot(c.o, "g1", c.carol.Fingerprint())
	if r := c.accept(c.carol, b); r == "" || !strings.Contains(r, "bot") {
		t.Fatalf("a bot's acceptance was taken: %q", r)
	}
	if _, ok, _ := c.o.store.LinkTable("g1"); ok {
		t.Fatal("a table was published for a bot's acceptance")
	}
}

func TestLinkHumanInviteOnBotAuthorRefused(t *testing.T) {
	c := newPinvCast(t)
	seed, _ := c.mint(t, "101")
	b, r := c.join(seed, c.carol, "p")
	if r != "" {
		t.Fatal(r)
	}
	c.admit(c.carol)
	// The owner locates the export again, and it says grace was a bot.
	amap := strings.Replace(string(testAuthorMap(c.chronID())), `"Grace","messages":50,"first":1616689600,"bot":false`,
		`"Grace","messages":50,"first":1616689600,"bot":true`, 1)
	if !strings.Contains(amap, `"Grace","messages":50,"first":1616689600,"bot":true`) {
		t.Fatalf("the author map did not change: %s", amap)
	}
	if err := c.o.store.SaveLinkAuthorMap("g1", []byte(amap)); err != nil {
		t.Fatal(err)
	}
	if r := c.accept(c.carol, b); r == "" || !strings.Contains(r, "bot") {
		t.Fatalf("a person was linked to a bot author: %q", r)
	}
}
