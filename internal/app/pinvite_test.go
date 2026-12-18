package app

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/store"
	lcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

// Personal invites (pinvite*.go): who may redeem, who may consent, and that
// a dead invite stays dead. Each rule is tried by the case that would break
// it. The archive is sampleChronicle's: ada (0), grace (1), linus (2), and
// the owner's author map gives them Discord ids 100, 101 and 102.

type pinvCast struct {
	*linkCast
	carol, dave *identity.Identity // not seated until "admitted"
	kicked      []string
	kickMu      sync.Mutex
}

func testHostID(t testing.TB) peer.ID {
	t.Helper()
	k, _, err := lcrypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func testAuthorMap(chronID string) []byte {
	raw, _ := json.Marshal(authorMap{Chronicle: chronID, DiscordServer: "900", Authors: []authorMapEntry{
		{Index: 0, Key: "id:100", Name: "ada", Display: "Ada", Messages: 120, First: 1616689559},
		{Index: 1, Key: "id:101", Name: "grace", Display: "Grace", Messages: 50, First: 1616689600},
		{Index: 2, Key: "id:102", Name: "linus", Display: "Linus", Messages: 3, First: 1616689700, Bot: true},
	}})
	return raw
}

func newPinvCast(t *testing.T) *pinvCast {
	t.Helper()
	c := &pinvCast{linkCast: newLinkCast(t), carol: mustID(t), dave: mustID(t)}
	c.o.pinv.hostID = testHostID(t)
	c.o.pinv.kick = func(_, fpr string) error {
		c.kickMu.Lock()
		c.kicked = append(c.kicked, fpr)
		c.kickMu.Unlock()
		return nil
	}
	if err := c.o.store.SaveLinkAuthorMap("g1", testAuthorMap(c.chronID())); err != nil {
		t.Fatal(err)
	}
	return c
}

// admit seats extra accounts on every client, as an MLS admission would.
func (c *pinvCast) admit(extra ...*identity.Identity) {
	all := append([]*identity.Identity{c.owner, c.alice, c.bob, c.mallory}, extra...)
	for _, s := range []*Service{c.o, c.a, c.b} {
		seat(s, all...)
	}
}

// mint mints for a Discord user and returns the invite's seed and id.
func (c *pinvCast) mint(t *testing.T, user string) ([]byte, string) {
	t.Helper()
	lines, err := c.o.InvitesMint("g1", []InviteMintSpec{{DiscordUser: user}}, 0, "")
	if err != nil {
		t.Fatalf("mint %s: %v", user, err)
	}
	return seedOf(t, lines[0].URL), lines[0].IID
}

func seedOf(t *testing.T, link string) []byte {
	t.Helper()
	pc, err := decodePersonalCode(PersonalCodeIn(link))
	if err != nil {
		t.Fatalf("the outbox URL holds no code: %v", err)
	}
	return pc.Seed
}

func (c *pinvCast) req(seed []byte, who *identity.Identity, mode string) inviteRequest {
	k, _ := derivePinvKeys(seed)
	iid := hex.EncodeToString(k.iid[:])
	proof := ed25519.Sign(k.isk, redeemSigningBytes("g1", k.iid[:], []byte(c.o.pinvHost()), who.PublicKey(), mode))
	return inviteRequest{GuildID: "g1", Credential: who.PublicKey(), Personal: &personalRequest{IID: iid, Mode: mode, Proof: proof, Device: "desktop"}}
}

// join runs a joining redemption on the host, as handleInviteRequest does
// once the ordinary gates have passed.
func (c *pinvCast) join(seed []byte, who *identity.Identity, from string) (*personalBlock, string) {
	req := c.req(seed, who, pinvModeJoin)
	if r := personalShape(&req); r != "" {
		return nil, r
	}
	b, release, refusal := c.o.personalJoin(req, from)
	if refusal != "" {
		return nil, refusal
	}
	release()
	return b, ""
}

func acceptFor(who *identity.Identity, b *personalBlock, name string) []byte {
	ph, _ := hex.DecodeString(b.Portrait)
	var p [32]byte
	copy(p[:], ph)
	iid, _ := hex.DecodeString(b.IID)
	return who.Sign(acceptSigningBytes("g1", b.DiscordServer, b.DiscordUser, b.DiscordName, name, p, iid, who.PublicKey()))
}

func (c *pinvCast) accept(who *identity.Identity, b *personalBlock) string {
	r := c.o.handlePersonalAccept("g1", inviteRequest{GuildID: "g1", Credential: who.PublicKey(),
		Personal: &personalRequest{IID: b.IID, Accept: acceptFor(who, b, b.Name)}}, true)
	return r.Error
}

func (c *pinvCast) row(t *testing.T, iid string) pinvRow {
	t.Helper()
	r, _, ok := c.o.pinvLoad(iid)
	if !ok {
		t.Fatalf("no row %s", iid)
	}
	return r
}

// spread carries the owner's table and unlinks to Alice's and Bob's clients.
func (c *pinvCast) spread(t *testing.T) {
	t.Helper()
	if row, ok, _ := c.o.store.LinkTable("g1"); ok {
		c.a.ingestLinkTable("g1", row.Raw)
		c.b.ingestLinkTable("g1", row.Raw)
	}
	for _, u := range unlinkRaws(t, c.o) {
		c.a.ingestLinkUnlink("g1", u)
		c.b.ingestLinkUnlink("g1", u)
	}
}

func (c *pinvCast) event(ev InviteEvent) (string, error) { return c.o.ApplyInviteEvent(ev) }

// ---- codes, keys, signed strings ----

func TestPinvGoldenVectors(t *testing.T) {
	seed := bytes.Repeat([]byte{9}, 32)
	k, err := derivePinvKeys(seed)
	if err != nil {
		t.Fatal(err)
	}
	acct := fixedID(t, 7).PublicKey()
	host := []byte("host-peer")
	sum := func(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
	var p [32]byte
	copy(p[:], bytes.Repeat([]byte{1}, 32))
	got := map[string]string{
		"ipk":    hex.EncodeToString(k.ipk),
		"iid":    hex.EncodeToString(k.iid[:]),
		"redeem": sum(redeemSigningBytes("g1", k.iid[:], host, acct, "join")),
		"accept": sum(acceptSigningBytes("g1", "900", "100", "Ada", "ada", p, k.iid[:], acct)),
		"sas":    pinvSAS(k.ipk, acct),
		"keyh":   pinvKeyHash(acct),
	}
	want := map[string]string{
		"ipk":    pinvGolden["ipk"],
		"iid":    pinvGolden["iid"],
		"redeem": pinvGolden["redeem"],
		"accept": pinvGolden["accept"],
		"sas":    pinvGolden["sas"],
		"keyh":   pinvGolden["keyh"],
	}
	for name, g := range got {
		if g != want[name] {
			t.Errorf("%s = %s, want %s", name, g, want[name])
		}
	}
	// The accept string lower-cases the Discord name: what the member signs
	// does not depend on how the owner's map spells it.
	if !bytes.Equal(acceptSigningBytes("g1", "900", "100", "ADA", "ada", p, k.iid[:], acct), acceptSigningBytes("g1", "900", "100", "ada", "ada", p, k.iid[:], acct)) {
		t.Fatal("the Discord name is signed as typed")
	}
}

// pinvGolden: ipk, iid and sas were also computed independently (HKDF and
// Ed25519 from another implementation) when these were pinned.
var pinvGolden = map[string]string{
	"ipk":    "6af55f48b605cb2ff65d21d2bf101951b71662a59a72f51f77c42c5a7d57be67",
	"iid":    "ad245fdd92b4c1d4b62240eee67ccdd7",
	"redeem": "3bf9755b49bbdf37627ce53ddbbdb8c23f61b0c7f0d9c54947173f6f85a15d8b",
	"accept": "44650fe4d5b365fdb966590d8a04846a638b1baccef14126378843752ff97d6e",
	"sas":    "6413",
	"keyh":   "fe812c12f3ab4ce6",
}

func TestPinvCodeRoundTripAndLinks(t *testing.T) {
	host := testHostID(t)
	ic := inviteCode{GuildID: strings.Repeat("ab", 32), GuildName: "Benzene", OwnerID: host.String(),
		OwnerAddr: []string{"/ip4/192.0.2.7/udp/4001/quic-v1"}, Bootstrap: []string{"/dns4/rv.example/tcp/4001/p2p/" + host.String()}}
	seed := bytes.Repeat([]byte{3}, 32)
	code := encodePersonalCode(personalCode{Invite: ic, Seed: seed, Expires: 1799999999})
	if !strings.HasPrefix(code, "CP1") || len(code) > 400 {
		t.Fatalf("code %q (%d chars)", code, len(code))
	}
	pc, err := decodePersonalCode(code)
	if err != nil || pc.Invite.GuildID != ic.GuildID || pc.Invite.GuildName != "Benzene" || pc.Invite.OwnerID != ic.OwnerID ||
		!bytes.Equal(pc.Seed, seed) || pc.Expires != 1799999999 {
		t.Fatalf("round trip: %+v %v", pc, err)
	}
	// The code carries no name, no Discord id and no author.
	if strings.Contains(string(pinvRaw(t, code[3:])), "ada") {
		t.Fatal("the code names the persona")
	}
	for _, spelled := range []string{
		code,
		"  " + code + "\n",
		"https://zahakj.github.io/concord/j#c=" + code,
		"concord://join?c=" + code,
	} {
		if PersonalCodeIn(spelled) != code {
			t.Errorf("not found in %q", spelled)
		}
	}
	for _, bad := range []string{"", "CI1abc", "https://x/j?c=" + code, "concord://open?c=" + code, "https://x/j#c=CI1abc"} {
		if PersonalCodeIn(bad) != "" {
			t.Errorf("found a code in %q", bad)
		}
	}
	// Truncated, extended or re-versioned codes are refused.
	raw := pinvRaw(t, code[3:])
	for _, b := range [][]byte{raw[:len(raw)-1], append(append([]byte{}, raw...), 0), append([]byte{2}, raw[1:]...)} {
		if _, err := decodePersonalCode("CP1" + pinvB64(b)); err == nil {
			t.Error("a malformed code decoded")
		}
	}
}

// ---- the registry ----

func TestPinvRegistryHoldsNoSeed(t *testing.T) {
	c := newPinvCast(t)
	seed, iid := c.mint(t, "100")
	r := c.row(t, iid)
	plain, _ := json.Marshal(r)
	if bytes.Contains(plain, seed) || strings.Contains(string(plain), hex.EncodeToString(seed)) ||
		strings.Contains(string(plain), pinvB64(seed)) {
		t.Fatal("the registry row holds the invite's seed")
	}
	k, _ := derivePinvKeys(seed)
	if !bytes.Equal(r.IPK, k.ipk) || r.IID != hex.EncodeToString(k.iid[:]) {
		t.Fatal("the registry row does not hold the invite's public key and id")
	}
	// At rest the row is sealed: neither the Discord id nor the key is in
	// the database bytes.
	sealed := c.o.store.PInviteRawForTest(iid)
	if len(sealed) == 0 || bytes.Contains(sealed, []byte(`"discordUser"`)) || bytes.Contains(sealed, k.ipk) {
		t.Fatal("the registry row is not sealed")
	}
	// The bot is not invited, and an unknown Discord id has no author.
	if _, err := c.o.InvitesMint("g1", []InviteMintSpec{{DiscordUser: "102"}}, 0, ""); err == nil {
		t.Fatal("a bot was minted an invite")
	}
	if _, err := c.o.InvitesMint("g1", []InviteMintSpec{{DiscordUser: "999"}}, 0, ""); err == nil {
		t.Fatal("an invite was minted for nobody in the archive")
	}
	// One live invite per person: a second is a re-issue.
	if _, err := c.o.InvitesMint("g1", []InviteMintSpec{{DiscordUser: "100"}}, 0, ""); err == nil {
		t.Fatal("a second live invite was minted for one person")
	}
	// Lifetimes outside an hour to 90 days are refused.
	if _, err := c.o.InvitesMint("g1", []InviteMintSpec{{DiscordUser: "101"}}, 91*24*time.Hour, ""); err == nil {
		t.Fatal("a 91-day invite was minted")
	}
	// Only the owner mints.
	if _, err := c.a.InvitesMint("g1", []InviteMintSpec{{DiscordUser: "101"}}, 0, ""); err == nil {
		t.Fatal("a member minted an invite")
	}
}

func TestPinvBadProofDoesNotSpendAndLooksUnknown(t *testing.T) {
	c := newPinvCast(t)
	seed, iid := c.mint(t, "100")
	// A proof made with another seed for this invite's id.
	req := c.req(bytes.Repeat([]byte{1}, 32), c.carol, pinvModeJoin)
	req.Personal.IID = iid
	_, _, badProof := c.o.personalJoin(req, "peerA")
	// An id nobody minted.
	unknown := c.req(bytes.Repeat([]byte{2}, 32), c.carol, pinvModeJoin)
	_, _, unknownID := c.o.personalJoin(unknown, "peerB")
	if badProof != pinvRefuseInvalid || unknownID != badProof {
		t.Fatalf("bad proof %q, unknown id %q: they must be the same answer", badProof, unknownID)
	}
	if r := c.row(t, iid); r.State != pinvIssued || r.RedeemedBy != nil {
		t.Fatal("a bad proof spent the invite")
	}
	// A proof for another account key does not redeem for this one.
	stolen := c.req(seed, c.carol, pinvModeJoin)
	stolen.Credential = c.dave.PublicKey()
	if _, _, r := c.o.personalJoin(stolen, "peerC"); r != pinvRefuseInvalid {
		t.Fatalf("a proof for Carol's key redeemed for Dave's: %q", r)
	}
	// A proof for another host does not redeem here.
	k, _ := derivePinvKeys(seed)
	other := c.req(seed, c.carol, pinvModeJoin)
	other.Personal.Proof = ed25519.Sign(k.isk, redeemSigningBytes("g1", k.iid[:], []byte(testHostID(t)), c.carol.PublicKey(), pinvModeJoin))
	if _, _, r := c.o.personalJoin(other, "peerD"); r != pinvRefuseInvalid {
		t.Fatalf("a proof bound to another host redeemed here: %q", r)
	}
	// Nor in another mode than the one it signed.
	mode := c.req(seed, c.carol, pinvModeJoin)
	mode.Personal.Mode = pinvModeBind
	if _, _, r := c.o.personalJoin(mode, "peerE"); r != pinvRefuseInvalid {
		t.Fatalf("a join proof redeemed as a bind: %q", r)
	}
	if _, r := c.join(seed, c.carol, "peerF"); r != "" {
		t.Fatalf("the right proof after all those: %q", r)
	}
}

func TestPinvFloodOfBadProofsDoesNotDelayAValidOne(t *testing.T) {
	c := newPinvCast(t)
	seed, iid := c.mint(t, "100")
	for i := 0; i < 200; i++ {
		req := c.req(bytes.Repeat([]byte{byte(i)}, 32), c.dave, pinvModeJoin)
		req.Personal.IID = iid
		if _, _, r := c.o.personalJoin(req, fmt.Sprintf("flood%d", i%20)); r == "" {
			t.Fatal("a bad proof redeemed")
		}
	}
	// The flooding peers are throttled; nobody else is, and the invite's own
	// budget never refuses a valid proof.
	req := c.req(bytes.Repeat([]byte{1}, 32), c.dave, pinvModeJoin)
	req.Personal.IID = iid
	if _, _, r := c.o.personalJoin(req, "flood0"); r != pinvRefuseBusy {
		t.Fatalf("a flooding peer was not throttled: %q", r)
	}
	start := time.Now()
	if _, r := c.join(seed, c.carol, "carol-peer"); r != "" {
		t.Fatalf("a valid proof was refused after a flood: %q", r)
	}
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Fatalf("a valid proof took %v after a flood", d)
	}
}

func TestPinvRacingRedeemersExactlyOneWins(t *testing.T) {
	c := newPinvCast(t)
	rounds := 1000
	if testing.Short() {
		rounds = 200
	}
	for i := 0; i < rounds; i++ {
		seed, iid := c.mintFresh(t, i)
		var wins atomic.Int32
		var winner atomic.Value
		var wg sync.WaitGroup
		for _, who := range []*identity.Identity{c.carol, c.dave} {
			wg.Add(1)
			go func(who *identity.Identity) {
				defer wg.Done()
				if _, r := c.join(seed, who, who.Fingerprint()); r == "" {
					wins.Add(1)
					winner.Store(who.Fingerprint())
				} else if r != pinvRefuseUsed {
					t.Errorf("round %d: the loser was told %q", i, r)
				}
			}(who)
		}
		wg.Wait()
		if wins.Load() != 1 {
			t.Fatalf("round %d: %d winners", i, wins.Load())
		}
		if r := c.row(t, iid); identity.FingerprintOf(r.RedeemedBy) != winner.Load().(string) {
			t.Fatalf("round %d: the row names another redeemer than the one admitted", i)
		}
	}
}

// mintFresh mints a throwaway invite without the one-per-person rule, for
// the race rounds: the registry row is what is raced, not the person.
func (c *pinvCast) mintFresh(t *testing.T, i int) ([]byte, string) {
	t.Helper()
	seed := make([]byte, 32)
	_, _ = rand.Read(seed)
	k, _ := derivePinvKeys(seed)
	iid := hex.EncodeToString(k.iid[:])
	row := pinvRow{IID: iid, IPK: k.ipk, Guild: "g1", Host: c.o.pinvHost().String(), DiscordServer: "900",
		DiscordUser: "100", DiscordName: "ada", AuthorKey: "id:100", MintedAt: time.Now().Unix(),
		ExpiresAt: time.Now().Add(time.Hour).Unix(), State: pinvIssued}
	plain, _ := json.Marshal(row)
	if ok, err := c.o.store.AddPInvite(iid, "g1", plain); !ok || err != nil {
		t.Fatalf("round %d: %v", i, err)
	}
	return seed, iid
}

// Two processes on one profile do not share the lock; the registry's
// compare-and-swap still lets exactly one of them spend an invite.
func TestPinvRacingRedeemersAcrossProcesses(t *testing.T) {
	c := newPinvCast(t)
	dbPath := filepath.Join(t.TempDir(), "shared.db")
	open := func() *Service {
		st, err := store.Open(dbPath, bytes.Repeat([]byte{5}, 32))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		s := linkSvc(t, c.owner, c.owner, nil)
		s.store = st
		s.ingestChronicle("g1", c.archive)
		if _, _, ok := s.guildChronicle("g1"); !ok {
			t.Fatal("archive")
		}
		_ = st.SaveLinkAuthorMap("g1", testAuthorMap(c.chronID()))
		s.pinv.hostID = c.o.pinv.hostID
		seat(s, c.owner, c.alice, c.bob)
		return s
	}
	p1, p2 := open(), open()
	rounds := 200
	for i := 0; i < rounds; i++ {
		saved := c.o
		c.o = p1
		seed, _ := c.mintFresh(t, i)
		c.o = saved
		var wins atomic.Int32
		var wg sync.WaitGroup
		for j, pr := range []struct {
			s   *Service
			who *identity.Identity
		}{{p1, c.carol}, {p2, c.dave}} {
			wg.Add(1)
			go func(j int, s *Service, who *identity.Identity) {
				defer wg.Done()
				req := c.req(seed, who, pinvModeJoin)
				if _, release, r := s.personalJoin(req, fmt.Sprint(j)); r == "" {
					release()
					wins.Add(1)
				}
			}(j, pr.s, pr.who)
		}
		wg.Wait()
		if wins.Load() != 1 {
			t.Fatalf("round %d: %d processes spent one invite", i, wins.Load())
		}
	}
}

func TestPinvSameKeyRetryKeepsWhatTheFirstRecorded(t *testing.T) {
	c := newPinvCast(t)
	seed, iid := c.mint(t, "100")
	b1, r := c.join(seed, c.carol, "p")
	if r != "" {
		t.Fatal(r)
	}
	if row := c.row(t, iid); row.SeatedBefore {
		t.Fatal("a first join recorded the account as already seated")
	}
	// The Welcome was lost and Carol's device asks again; by now the invite
	// has seated her. The retry is served, and does not turn her into a
	// member from before the invite.
	c.admit(c.carol)
	b2, r := c.join(seed, c.carol, "p")
	if r != "" {
		t.Fatalf("a retry by the same key: %q", r)
	}
	if b1.SAS != b2.SAS || b1.Author != b2.Author {
		t.Fatal("a retry was told something else")
	}
	if row := c.row(t, iid); row.SeatedBefore || row.State != pinvRedeemed {
		t.Fatalf("after the retry: %+v", row)
	}
	// Another key is told it was used, and the owner is told it was contested.
	if _, r := c.join(seed, c.dave, "q"); r != pinvRefuseUsed {
		t.Fatalf("a second key: %q", r)
	}
	if row := c.row(t, iid); row.Contested != 1 {
		t.Fatal("a second key's attempt was not flagged")
	}
}

func TestPinvBindOnAMemberSetsSeatedBefore(t *testing.T) {
	c := newPinvCast(t)
	seed, iid := c.mint(t, "100")
	// Alice is already a member and binds the persona to her account.
	resp := c.o.handlePersonalBind("g1", c.req(seed, c.alice, pinvModeBind), "alice-peer", true)
	if resp.Error != "" || resp.Personal == nil || resp.Personal.Mode != pinvModeBind || len(resp.Welcome) != 0 {
		t.Fatalf("bind: %+v", resp)
	}
	if row := c.row(t, iid); !row.SeatedBefore || row.Mode != pinvModeBind {
		t.Fatalf("bind row: %+v", row)
	}
	// A bind from an account the guild does not seat admits nothing and
	// spends nothing.
	seed2, iid2 := c.mint(t, "101")
	if resp := c.o.handlePersonalBind("g1", c.req(seed2, c.carol, pinvModeBind), "carol-peer", true); resp.Error != pinvRefuseNotMember {
		t.Fatalf("a bind by a stranger: %+v", resp)
	}
	if row := c.row(t, iid2); row.State != pinvIssued {
		t.Fatal("a refused bind spent the invite")
	}
}

func TestPinvExpiryIsTheHostsClock(t *testing.T) {
	c := newPinvCast(t)
	seed, iid := c.mint(t, "100")
	// The host's row expired, whatever the code says.
	if _, err := c.o.pinvUpdate(iid, func(r *pinvRow) error { r.ExpiresAt = time.Now().Add(-time.Second).Unix(); return nil }); err != nil {
		t.Fatal(err)
	}
	if _, r := c.join(seed, c.carol, "p"); r != pinvRefuseExpired {
		t.Fatalf("an expired invite: %q", r)
	}
	// And the other way: the code's own date has passed (a joiner whose clock
	// is wrong, or an edited code), but the host's has not.
	seed2, _ := c.mint(t, "101")
	if _, r := c.join(seed2, c.carol, "p"); r != "" {
		t.Fatalf("the host's clock says valid: %q", r)
	}
}

func TestPinvNoAcceptanceNoEntryAndAcceptanceChecks(t *testing.T) {
	c := newPinvCast(t)
	seed, iid := c.mint(t, "100")
	b, r := c.join(seed, c.carol, "p")
	if r != "" {
		t.Fatal(r)
	}
	c.admit(c.carol)
	// Joined without history: nothing is linked.
	if _, ok, _ := c.o.store.LinkTable("g1"); ok {
		t.Fatal("a table was published without an acceptance")
	}
	// An acceptance naming another author's name is refused.
	other := c.o.handlePersonalAccept("g1", inviteRequest{GuildID: "g1", Credential: c.carol.PublicKey(),
		Personal: &personalRequest{IID: iid, Accept: acceptFor(c.carol, b, "grace")}}, true)
	if other.Error == "" {
		t.Fatal("an acceptance signed over another author's name was taken")
	}
	// An acceptance by a key other than the redeemer's is refused.
	if r := c.accept(c.dave, b); r == "" {
		t.Fatal("a key that did not redeem consented")
	}
	if r := c.accept(c.carol, b); r != "" {
		t.Fatalf("the redeemer's own consent: %q", r)
	}
	c.spread(t)
	for name, s := range map[string]*Service{"owner": c.o, "alice": c.a, "bob": c.b} {
		v := s.guildLinkView("g1")
		l, ok := v.Links[0]
		if !ok || l.KeyFpr != c.carol.Fingerprint() || !l.Unconfirmed || l.Evidence.Kind != evInvite {
			t.Fatalf("%s sees %+v", name, l)
		}
	}
	// The same consent again is idempotent.
	if r := c.accept(c.carol, b); r != "" {
		t.Fatalf("the same consent twice: %q", r)
	}
}

func TestPinvEveryDisallowedEventIsRefused(t *testing.T) {
	c := newPinvCast(t)
	_, minted := c.mint(t, "100")
	seed, redeemed := c.mint(t, "101")
	b, _ := c.join(seed, c.carol, "p")
	c.admit(c.carol)
	if r := c.accept(c.carol, b); r != "" {
		t.Fatal(r)
	}
	carolKey := pinvKeyHash(c.carol.PublicKey())
	refused := []InviteEvent{
		{Event: "confirm", IID: minted, DiscordUser: "100", Key: carolKey},     // not redeemed
		{Event: "dispute", IID: minted, DiscordUser: "100", Key: carolKey},     // not redeemed
		{Event: "sent", IID: redeemed, DiscordUser: "101"},                     // already redeemed
		{Event: "failed", IID: redeemed, DiscordUser: "101"},                   // already redeemed
		{Event: "decline", IID: redeemed, DiscordUser: "101"},                  // already redeemed
		{Event: "confirm", IID: redeemed, DiscordUser: "100", Key: carolKey},   // another Discord account
		{Event: "confirm", IID: redeemed, DiscordUser: "101", Key: "00000000"}, // another key
		{Event: "dispute", IID: redeemed, DiscordUser: "101", Key: pinvKeyHash(c.dave.PublicKey())},
		{Event: "promote", IID: redeemed, DiscordUser: "101"},
		{Event: "sent", IID: strings.Repeat("0", 32), DiscordUser: "100"},
	}
	for _, ev := range refused {
		if _, err := c.event(ev); err == nil {
			t.Errorf("%+v was applied", ev)
		}
	}
	if row := c.row(t, redeemed); row.Confirm != pinvUnconfirmed || row.Unlinked != 0 {
		t.Fatalf("a refused event changed the row: %+v", row)
	}
	// The allowed ones, once each.
	if _, err := c.event(InviteEvent{Event: "sent", IID: minted, DiscordUser: "100"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.event(InviteEvent{Event: "sent", IID: minted, DiscordUser: "100"}); err == nil {
		t.Fatal("sent twice")
	}
	if _, err := c.event(InviteEvent{Event: "failed", IID: minted, DiscordUser: "100"}); err == nil {
		t.Fatal("a sent invite failed to send")
	}
	if _, err := c.event(InviteEvent{Event: "confirm", IID: redeemed, DiscordUser: "101", Key: carolKey}); err != nil {
		t.Fatal(err)
	}
	// Twice is "already done", and finishes the table if it was not (M2).
	if out, err := c.event(InviteEvent{Event: "confirm", IID: redeemed, DiscordUser: "101", Key: carolKey}); err != nil || out != "already confirmed" {
		t.Fatalf("confirmed twice: %q %v", out, err)
	}
	if l := c.o.guildLinkView("g1").Links[1]; l.Unconfirmed || l.Evidence.ConfirmedBy != "discord" {
		t.Fatalf("That's me did not confirm the link: %+v", l)
	}
	// Not me after That's me unlinks and does not remove (R2).
	if out, err := c.event(InviteEvent{Event: "dispute", IID: redeemed, DiscordUser: "101", Key: carolKey}); err != nil || strings.Contains(out, "removed") {
		t.Fatalf("Not me after That's me: %q %v", out, err)
	}
	if len(c.kicked) != 0 {
		t.Fatal("Not me after That's me removed the member")
	}
	if _, ok := c.o.guildLinkView("g1").Links[1]; ok {
		t.Fatal("Not me left the link")
	}
	if out, err := c.event(InviteEvent{Event: "dispute", IID: redeemed, DiscordUser: "101", Key: carolKey}); err != nil || !strings.HasPrefix(out, "already disputed") || len(c.kicked) != 0 {
		t.Fatalf("disputed twice: %q %v (removals %d)", out, err, len(c.kicked))
	}
	if _, err := c.event(InviteEvent{Event: "confirm", IID: redeemed, DiscordUser: "101", Key: carolKey}); err == nil {
		t.Fatal("a disputed link was confirmed")
	}
}

func TestPinvDeadRowsSurvivePurge(t *testing.T) {
	c := newPinvCast(t)
	_, revoked := c.mint(t, "100")
	if _, err := c.o.InvitesRevoke("g1", revoked, false); err != nil {
		t.Fatal(err)
	}
	seed, redeemed := c.mint(t, "101")
	if _, r := c.join(seed, c.carol, "p"); r != "" {
		t.Fatal(r)
	}
	gone := c.mintPast(t)
	// Long past every expiry.
	for _, iid := range []string{revoked, redeemed, gone} {
		if _, err := c.o.pinvUpdate(iid, func(r *pinvRow) error { r.ExpiresAt = 1; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	c.o.purgeInvites("g1")
	if _, _, ok := c.o.pinvLoad(revoked); !ok {
		t.Fatal("a revoked row was purged")
	}
	if _, _, ok := c.o.pinvLoad(redeemed); !ok {
		t.Fatal("a redeemed row was purged")
	}
	if _, _, ok := c.o.pinvLoad(gone); ok {
		t.Fatal("an expired, never redeemed row was kept")
	}
	// The revoked invite still refuses.
	if _, r := c.join(seed, c.dave, "q"); r != pinvRefuseUsed {
		t.Fatalf("after purge, the redeemed invite by another key: %q", r)
	}
}

func (c *pinvCast) mintPast(t *testing.T) string {
	_, iid := c.mintFresh(t, 0)
	return iid
}

func TestPinvRestoredRegistryRedeemsNothingIssued(t *testing.T) {
	c := newPinvCast(t)
	seedOut, out := c.mint(t, "100")
	seedUsed, used := c.mint(t, "101")
	if _, r := c.join(seedUsed, c.carol, "p"); r != "" {
		t.Fatal(r)
	}
	rows, err := c.o.ExportInviteRegistry("g1")
	if err != nil {
		t.Fatal(err)
	}
	// A fresh install of the owner's account, on the same host id even: the
	// worst case, where proofs made for the old host still verify.
	fresh := linkSvc(t, c.owner, c.owner, c.archive, c.owner, c.alice, c.bob, c.mallory, c.carol)
	fresh.pinv.hostID = c.o.pinv.hostID
	_ = fresh.store.SaveLinkAuthorMap("g1", testAuthorMap(c.chronID()))
	dead, err := fresh.ImportInviteRegistry("g1", rows)
	if err != nil || dead != 1 {
		t.Fatalf("import: %d dead, %v", dead, err)
	}
	saved := c.o
	c.o = fresh
	defer func() { c.o = saved }()
	if _, r := c.join(seedOut, c.dave, "p"); r != pinvRefuseCancelled {
		t.Fatalf("an invite issued before the restore: %q", r)
	}
	if _, r := c.join(seedUsed, c.dave, "p"); r != pinvRefuseUsed {
		t.Fatalf("a redeemed invite after the restore, by another key: %q", r)
	}
	st, _ := fresh.InvitesStatus("g1")
	for _, s := range st {
		if s.IID == out && s.Status != "dead" {
			t.Fatalf("the restored outstanding invite is %q", s.Status)
		}
		if s.IID == used && s.Status != "joined" {
			t.Fatalf("the restored redeemed invite is %q", s.Status)
		}
	}
	// A row that is not this guild's, or whose id is not its key's, is refused.
	var r pinvRow
	_ = json.Unmarshal(rows[0], &r)
	r.IID = strings.Repeat("1", 32)
	bad, _ := json.Marshal(r)
	if _, err := fresh.ImportInviteRegistry("g1", [][]byte{bad}); err == nil {
		t.Fatal("a row whose id is not its key's was imported")
	}
}

func pinvRaw(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func pinvB64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
