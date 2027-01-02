package app

import (
	"strings"
	"testing"
)

// Find my name listed one Discord account twice: under its archive name and
// under the name the mirror added it as, before the owner's map matched the
// two (mirror authors only grow, so the slot stays). The list now shows one
// row an account, at the archive's slot, under the latest name, with the
// other as "also known as", and a search for either name finds it.
func TestFindMyNameShowsAnAccountOnce(t *testing.T) {
	c := custodyCast(t)
	pid := strings.Repeat("9a", 16)
	other := strings.Repeat("b2", 16)
	raw := c.hostile(t, func(n *linkTable) {
		n.MirrorAuthors = []mirrorAuthor{{Pid: pid, Name: "grace_on_discord"}, {Pid: other, Name: "sara"}}
		n.Personas = []linkPersona{{Pid: pid, Author: 1}}
	})
	for _, s := range []*Service{c.o, c.a} {
		if !s.ingestLinkTable("g1", raw) {
			t.Fatal("the edition was refused")
		}
	}
	all, err := c.a.ChronicleAuthors("g1", "", 200)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	count := map[int]int{}
	for _, a := range all {
		names = append(names, a.Name)
		count[a.Index]++
	}
	grace := 0
	for _, a := range all {
		if a.Name == "grace" || a.Name == "grace_on_discord" || strings.Join(a.AKA, ",") == "grace" {
			grace++
			if a.Index != 1 || a.Name != "grace_on_discord" || len(a.AKA) != 1 || a.AKA[0] != "grace" {
				t.Fatalf("grace's row: %+v", a)
			}
		}
	}
	if grace != 1 || len(all) != 4 {
		t.Fatalf("the list reads %v; want ada, grace (once), linus, sara", names)
	}
	for _, q := range []string{"grace_on", "grac"} {
		hits, _ := c.a.ChronicleAuthors("g1", q, 200)
		if len(hits) != 1 || hits[0].Index != 1 {
			t.Fatalf("a search for %q found %+v", q, hits)
		}
	}
	// A name only the old archive knew finds the row too.
	if hits, _ := c.a.ChronicleAuthors("g1", "grace", 200); len(hits) != 1 {
		t.Fatalf("searching the old name: %+v", hits)
	}
}

// Review: two different accounts must never fold into one row. A pid on two
// mirror slots, or an archive name two personas claim, is a conflict and is
// shown as it is; a mirror slot with its own link keeps its row.
func TestFindMyNameFoldsOnlyWhatTheTableMaps(t *testing.T) {
	two := linkTable{
		MirrorAuthors: []mirrorAuthor{{Pid: strings.Repeat("9a", 16), Name: "x"}, {Pid: strings.Repeat("9a", 16), Name: "y"}},
	}
	if g := two.personGroups(3, 5); len(g) != 0 {
		t.Fatalf("a pid on two mirror slots folded: %v", g)
	}
	claimed := linkTable{
		Personas:      []linkPersona{{Pid: strings.Repeat("9a", 16), Author: 1}, {Pid: strings.Repeat("b2", 16), Author: 1}},
		MirrorAuthors: []mirrorAuthor{{Pid: strings.Repeat("9a", 16), Name: "x"}},
	}
	if g := claimed.personGroups(3, 4); len(g) != 0 {
		t.Fatalf("an archive name two personas claim folded: %v", g)
	}
	ok := linkTable{
		Personas:      []linkPersona{{Pid: strings.Repeat("9a", 16), Author: 1}},
		MirrorAuthors: []mirrorAuthor{{Pid: strings.Repeat("9a", 16), Name: "x"}},
	}
	if g := ok.personGroups(3, 4); len(g[1]) != 2 {
		t.Fatalf("the plain case did not fold: %v", g)
	}
}
