package app

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/identity"
)

// Why a name cannot be invited (0.69.33): the core names the reason, the
// card and People say it. Every reason has a case here, through the card's
// question (InvitesWhyNot), People's row, and a refused mint.

// whyNotEverywhere checks the three places a reason shows for one author.
func whyNotEverywhere(t *testing.T, s *Service, author int, want string) {
	t.Helper()
	got, err := s.InvitesWhyNot("g1", author)
	if err != nil || got != want {
		t.Fatalf("InvitesWhyNot(%d) = %q, %v; want %q", author, got, err, want)
	}
	pv, err := s.ChroniclePeople("g1")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range append(pv.Names, pv.BotNames...) {
		if r.Author == author {
			found = true
			if r.InviteWhyNot != want || r.Invitable != (want == "") {
				t.Fatalf("People row %d: why %q invitable %v; want %q", author, r.InviteWhyNot, r.Invitable, want)
			}
		}
	}
	if !found {
		t.Fatalf("People has no row for %d", author)
	}
	_, err = s.InvitesMintFor("g1", []int{author})
	if want == "" {
		if err != nil {
			t.Fatalf("mint %d refused: %v", author, err)
		}
		return
	}
	if !errors.Is(err, errPinvNotHanded) || !strings.Contains(err.Error(), "("+want+")") {
		t.Fatalf("mint %d: %v; want a refusal naming %q", author, err, want)
	}
}

func TestInviteWhyNotEachReason(t *testing.T) {
	ids := []authorMapEntry{{Index: 0, Key: "id:111", Name: "ada"}, {Index: 1, Key: "id:333", Name: "grace"}, {Index: 2, Key: "id:222", Name: "linus"}}
	withMap := func(t *testing.T, edit func(*authorMap)) *linkCast {
		c := custodyCast(t)
		c.o.pinv.hostID = testHostID(t)
		m := authorMap{Chronicle: c.chronID(), DiscordServer: "1000", Authors: append([]authorMapEntry(nil), ids...)}
		edit(&m)
		saveMap(t, c.o, m)
		return c
	}
	t.Run("invitable", func(t *testing.T) {
		c := withMap(t, func(*authorMap) {})
		whyNotEverywhere(t, c.o, 0, "")
	})
	t.Run("noexport", func(t *testing.T) {
		// The owner's case on 0.69.32: an archive imported before the import
		// kept its author map, and the export never located.
		c := withMap(t, func(m *authorMap) { m.Chronicle = "another archive" })
		whyNotEverywhere(t, c.o, 1, inviteWhyNoExport)
		if pv, _ := c.o.ChroniclePeople("g1"); pv.InviteWhyNot != inviteWhyNoExport {
			t.Fatalf("People says %q for the whole archive", pv.InviteWhyNot)
		}
		// Locating the export opens it.
		saveMap(t, c.o, authorMap{Chronicle: c.chronID(), DiscordServer: "1000", Authors: ids})
		whyNotEverywhere(t, c.o, 1, "")
		if pv, _ := c.o.ChroniclePeople("g1"); pv.InviteWhyNot != "" {
			t.Fatalf("People still says %q", pv.InviteWhyNot)
		}
	})
	t.Run("noserver", func(t *testing.T) {
		c := withMap(t, func(m *authorMap) { m.DiscordServer = "" })
		whyNotEverywhere(t, c.o, 1, inviteWhyNoServer)
	})
	t.Run("mirror", func(t *testing.T) {
		c := withMap(t, func(m *authorMap) { m.Authors = m.Authors[:2] })
		whyNotEverywhere(t, c.o, 2, inviteWhyMirror)
		if got, _ := c.o.InvitesWhyNot("g1", 40); got != inviteWhyMirror {
			t.Fatalf("an author past the archive: %q", got)
		}
	})
	t.Run("bot", func(t *testing.T) {
		c := withMap(t, func(m *authorMap) { m.Authors[2].Bot = true })
		whyNotEverywhere(t, c.o, 2, inviteWhyBot)
		if pv, _ := c.o.ChroniclePeople("g1"); pv.Bots != 1 || len(pv.BotNames) != 1 || pv.BotNames[0].Author != 2 {
			t.Fatalf("the bot is not listed apart: %d %+v", pv.Bots, pv.BotNames)
		}
	})
	t.Run("deleted", func(t *testing.T) {
		c := withMap(t, func(m *authorMap) { m.Authors[1].Name, m.Authors[1].Display = "Deleted User", "Deleted User" })
		whyNotEverywhere(t, c.o, 1, inviteWhyDeleted)
	})
	t.Run("noid", func(t *testing.T) {
		c := withMap(t, func(m *authorMap) { m.Authors[1].Key = "name:grace" })
		whyNotEverywhere(t, c.o, 1, inviteWhyNoID)
		if _, err := c.o.InvitesNewLink("g1", 1, false); !strings.Contains(err.Error(), "(noid)") {
			t.Fatalf("New link with no id: %v", err)
		}
	})
	t.Run("linked", func(t *testing.T) {
		c := withMap(t, func(*authorMap) {})
		v := c.o.guildLinkView("g1")
		v.Links = map[int]resolvedLink{1: {}}
		amap, _ := c.o.loadAuthorMap("g1")
		if got := c.o.inviteWhyNot(v, amap, 1); got != inviteWhyLinked {
			t.Fatalf("a linked name: %q", got)
		}
	})
	for _, tc := range []struct {
		name  string
		entry func(t *testing.T, pid string) string
		want  string
	}{
		{"retired", func(*testing.T, string) string { return `"base":"retired","kind":"memorial"` }, inviteWhyRetired},
		{"offered", func(t *testing.T, pid string) string { return `"base":"open","offer":` + validOfferJSON(t, pid) }, inviteWhyOffered},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := withMap(t, func(*authorMap) {})
			pid := c.o.guildLinkView("g1").pid(1)
			raw := c.hostile(t, func(n *linkTable) {
				n.Custody = json.RawMessage(`{"mode":"ask","entries":[{"pid":"` + pid + `",` + tc.entry(t, pid) + `}]}`)
			})
			if !c.o.ingestLinkTable("g1", raw) {
				t.Fatal("not taken")
			}
			whyNotEverywhere(t, c.o, 1, tc.want)
		})
	}
	t.Run("not the owner", func(t *testing.T) {
		c := withMap(t, func(*authorMap) {})
		if _, err := c.a.InvitesWhyNot("g1", 0); err == nil {
			t.Fatal("a member asked the owner's invite question")
		}
	})
}

// benzeneCast is an imported archive in small, shaped like the 0.69.32 report: two people,
// and bots under people's names. Webhook bots post as whoever they relay,
// each from its own id, so "Yusuf" is three ids and "Maya" two, one
// a person and one a bot. The archive's authors are names and portraits
// only; which are bots is in the export's author map.
func benzeneCast(t *testing.T) *linkCast {
	t.Helper()
	c := &linkCast{owner: mustID(t), alice: mustID(t), bob: mustID(t), mallory: mustID(t)}
	builder := chronicleTestService(t, c.owner, c.owner)
	authors := []chronicleAuthor{{Name: "Maya"}, {Name: "Rami"}, {Name: "Yusuf"}, {Name: "Yusuf"}, {Name: "Maya"}, {Name: "Yusuf"}, {Name: "Meme Bot"}}
	var msgs []chronicleMessage
	for i := 0; i < 2*len(authors); i++ {
		msgs = append(msgs, chronicleMessage{ID: "b" + string(rune('a'+i)), Author: i % len(authors), Nano: 1_600_000_000_000_000_000 + int64(i)*1_000_000_000, Content: "hello"})
	}
	raw, chunks, err := builder.buildChronicle("g1", "Benzene", "", []chronicleChannel{{ID: "900000000000000201", Name: "lab", Type: "text"}},
		authors, map[string][]chronicleMessage{"900000000000000201": msgs}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	c.archive = raw
	all := []*identity.Identity{c.owner, c.alice, c.bob, c.mallory}
	c.o = linkSvc(t, c.owner, c.owner, raw, all...)
	if err := c.o.AttachChronicle("g1", raw, chunks); err != nil {
		t.Fatal(err)
	}
	c.o.pinv.hostID = testHostID(t)
	return c
}

func benzeneMap(chronID string) authorMap {
	return authorMap{Chronicle: chronID, DiscordServer: "900000000000000200", Authors: []authorMapEntry{
		{Index: 0, Key: "id:900000000000000101", Name: "Maya"},
		{Index: 1, Key: "id:900000000000000102", Name: "Rami"},
		{Index: 2, Key: "id:900000000000000103", Name: "Yusuf", Bot: true},
		{Index: 3, Key: "id:900000000000000104", Name: "Yusuf", Bot: true},
		{Index: 4, Key: "id:900000000000000105", Name: "Maya", Bot: true},
		{Index: 5, Key: "id:900000000000000106", Name: "Yusuf", Bot: true},
		{Index: 6, Key: "id:900000000000000107", Name: "Meme Bot", Bot: true},
	}}
}

// People lists each person once and no bot: the duplicates the owner saw
// were webhook bots under people's names.
func TestPeopleOneRowPerPersonNoBots(t *testing.T) {
	c := benzeneCast(t)
	// Before the export is located nothing says which names are bots; People
	// says invites wait for it, and Rami's card says why.
	pv, err := c.o.ChroniclePeople("g1")
	if err != nil || pv.InviteWhyNot != inviteWhyNoExport {
		t.Fatalf("People without the map: %q %v", pv.InviteWhyNot, err)
	}
	if got, _ := c.o.InvitesWhyNot("g1", 1); got != inviteWhyNoExport {
		t.Fatalf("Rami without the map: %q", got)
	}
	saveMap(t, c.o, benzeneMap(c.chronID()))
	c.o.ensureLinkIDs("g1")
	pv, err = c.o.ChroniclePeople("g1")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, r := range pv.Names {
		seen[r.Name]++
		if r.Bot {
			t.Fatalf("a bot in People: %+v", r)
		}
	}
	if len(pv.Names) != 2 || seen["Maya"] != 1 || seen["Rami"] != 1 || pv.Bots != 5 {
		t.Fatalf("People = %v, bots left out %d; want Maya and Rami once each, 5 bots out", seen, pv.Bots)
	}
	if pv.InviteWhyNot != "" {
		t.Fatalf("People still says %q", pv.InviteWhyNot)
	}
	whyNotEverywhere(t, c.o, 1, "")
}

// Discord's deleted account (walkthrough of 0.69.33): nobody can claim it,
// a batch release leaves it held, and every card reads it closed.
func TestDeletedAccountStaysClosed(t *testing.T) {
	c := twinCast(t) // ada, and two "Deleted User" the cast opened by hand
	// Held again, as the register keeps a deleted account by default.
	if err := c.o.ChronicleCustodyHold("g1", []int{1, 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.o.ChronicleLinkClaim("g1", c.chronID(), 1, ""); !errors.Is(err, errClaimDeleted) {
		t.Fatalf("the owner claimed a deleted account: %v", err)
	}
	c.spread(t)
	if _, err := c.a.ChronicleLinkClaim("g1", c.chronID(), 2, "someone"); !errors.Is(err, errClaimDeleted) {
		t.Fatalf("a member asked for a deleted account: %v", err)
	}
	if _, err := c.o.ChronicleOfferGive("g1", 1, c.alice.Fingerprint()); !errors.Is(err, errClaimDeleted) {
		t.Fatalf("a deleted account was given to a member: %v", err)
	}
	closed, err := c.o.ChronicleClosedNames("g1")
	if err != nil || !slices.Contains(closed, 1) || !slices.Contains(closed, 2) || slices.Contains(closed, 0) {
		t.Fatalf("closed names = %v %v; want both deleted accounts, not ada", closed, err)
	}
	if err := c.o.ChronicleCustodyHold("g1", []int{0, 1}); err != nil {
		t.Fatal(err)
	}
	for _, pick := range [][]int{{1}, {0, 1}} {
		if err := c.o.ChronicleCustodyRelease("g1", pick); !errors.Is(err, errReleaseDeleted) {
			t.Fatalf("release of %v with a deleted account: %v", pick, err)
		}
	}
	v := c.o.guildLinkView("g1")
	if b, _, _ := v.Reg.base(v.pid(1)); b != baseHeld {
		t.Fatalf("the deleted account was opened: %s", b)
	}
	if b, _, _ := v.Reg.base(v.pid(0)); b != baseHeld {
		t.Fatalf("a refused batch released ada anyway: %s", b)
	}
	if err := c.o.ChronicleCustodyRelease("g1", []int{0}); err != nil {
		t.Fatal(err)
	}
}

// People counts each name's messages from the archive itself while the
// export is not located.
func TestPeopleCountsWithoutTheMap(t *testing.T) {
	c := benzeneCast(t)
	pv, err := c.o.ChroniclePeople("g1")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range pv.Names {
		if r.Messages != 2 || r.First == 0 {
			t.Fatalf("%s: %d messages, first %d; want the archive's count", r.Name, r.Messages, r.First)
		}
	}
}

// Give to… someone not here fails before it holds the name when the mint
// would fail (here: an export name no username can be): nothing is
// declined or left held.
func TestOfferInviteFailsBeforeTheHold(t *testing.T) {
	c := custodyCast(t)
	c.o.pinv.hostID = testHostID(t)
	saveMap(t, c.o, authorMap{Chronicle: c.chronID(), DiscordServer: "1000", Authors: []authorMapEntry{
		{Index: 0, Key: "id:111", Name: "ada"}, {Index: 1, Key: "id:333", Name: strings.Repeat("n", 100)}, {Index: 2, Key: "id:222", Name: "linus"}}})
	if _, err := c.o.ChronicleOfferInvite("g1", 1); err == nil {
		t.Fatal("minted for a name no username can be")
	}
	v := c.o.guildLinkView("g1")
	if b, _, _ := v.Reg.base(v.pid(1)); b == baseHeld {
		t.Fatal("a failed Give left the name held")
	}
	if hs := opsOf(c.o, opPersonaHold); len(hs) != 0 {
		t.Fatalf("a failed Give logged a hold: %+v", hs)
	}
}
