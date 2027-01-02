package app

import (
	"testing"
	"time"
)

// pidsByDiscord is the held table's pid for each Discord id of the map.
func pidsByDiscord(t *testing.T, s *Service, amap authorMap) map[string]string {
	t.Helper()
	tab, err := decodeLinkTable(tableRaw(t, s))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, x := range tab.IDs {
		for _, e := range amap.Authors {
			if e.Index == x.Author {
				out[e.Key] = x.Pid
			}
		}
	}
	return out
}

// A pid is a fact about a Discord account in this guild (4.2), kept across
// re-imports so that every consent bound to it still verifies. The owner's
// own re-import kept it; a re-import by the guild's next owner minted every
// author a new one, because ensureLinkIDs' edition reused the ids of the
// earlier archive's table only when its signer was the one publishing. Every
// member's bound consent stopped verifying the moment ownership changed
// hands and the new owner imported again.
func TestANewOwnersReimportKeepsThePids(t *testing.T) {
	c := custodyCast(t)
	xmap := authorMap{Chronicle: c.chronID(), DiscordServer: "1000", Authors: []authorMapEntry{
		{Index: 0, Key: "id:111", Name: "ada"}, {Index: 1, Key: "id:333", Name: "grace"}, {Index: 2, Key: "id:222", Name: "linus"}}}
	before := pidsByDiscord(t, c.a, xmap)
	if len(before) != 3 {
		t.Fatalf("the owner's table gave %d ids, want 3", len(before))
	}

	// Alice becomes the owner. She holds the former owner's table, and the
	// export: her device has the author map of the archive.
	st := newGuildState()
	st.owner = c.alice.Fingerprint()
	c.a.mu.Lock()
	c.a.govState["g1"] = st
	c.a.mu.Unlock()
	c.a.bumpLinkVersion()
	saveMap(t, c.a, xmap)

	// She imports the same server again: the same three accounts, in
	// another order.
	time.Sleep(time.Until(time.Unix(time.Now().Unix()+1, 0)))
	authors := []chronicleAuthor{{Name: "grace", Avatar: graceAvatar}, {Name: "linus"}, {Name: "ada"}}
	ids := []string{"333", "222", "111"}
	acc := &importAccumulator{source: "/export", server: "1000", authors: authors}
	var msgs []chronicleMessage
	ymap := authorMap{DiscordServer: "1000"}
	for i, a := range authors {
		msgs = append(msgs, chronicleMessage{ID: "n" + string(rune('a'+i)), Author: i, Nano: 1_300_000_000_000_000_000 + int64(i)*1_000_000_000, Content: "hello"})
		e := authorMapEntry{Index: i, Name: a.Name, Key: "id:" + ids[i]}
		acc.mapEntries = append(acc.mapEntries, e)
		ymap.Authors = append(ymap.Authors, e)
	}
	raw, chunks, err := c.a.buildChronicle("g1", "the old forum", "again", []chronicleChannel{{ID: "src-general", Name: "general", Type: "text"}},
		authors, map[string][]chronicleMessage{"src-general": msgs}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.a.attachWithAuthorMap("g1", raw, chunks, acc); err != nil {
		t.Fatal(err)
	}
	if _, id, _ := c.a.guildChronicle("g1"); id != chronicleIDOf(raw) {
		t.Fatal("the new archive was not attached")
	}
	if _, err := c.a.carryLinksNow("g1"); err != nil {
		t.Fatal(err)
	}
	c.a.ensureLinkIDs("g1")

	tab, _ := decodeLinkTable(tableRaw(t, c.a))
	if tab.Signer != c.alice.Fingerprint() || tab.Chronicle != chronicleIDOf(raw) {
		t.Fatalf("no edition of the new owner's for the new archive: signer %s", tab.Signer)
	}
	after := pidsByDiscord(t, c.a, ymap)
	for k, p := range before {
		if after[k] != p {
			t.Errorf("account %s: pid %s became %q under the new owner", k, p[:8], after[k])
		}
	}
}
