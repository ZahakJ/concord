package mirror

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ZahakJ/concord/internal/app"
)

const tChron = "c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00"

func archiveWorld(t *testing.T) (*world, *Runner) {
	t.Helper()
	w := newWorld(t)
	w.core.chron, w.core.nAuthors = tChron, 4
	w.core.samples = map[int][]app.ArchiveSample{
		0: {{Channel: "1101234567890999999", ID: "1300000000000000101"}},
		// Author 1's newest archived message is gone from Discord; the next
		// one answers.
		1: {{Channel: "1101234567890999999", ID: "1300000000000000201"}, {Channel: "1101234567890999999", ID: "1300000000000000202"}},
		// Author 2 is a webhook that wrote under someone's name.
		2: {{Channel: "1101234567890999999", ID: "1300000000000000301"}},
		// Author 3 has nothing left on Discord.
		3: {{Channel: "1101234567890999999", ID: "1300000000000000401"}},
	}
	w.net.authors = map[string]Author{
		"1300000000000000101": {ID: "1200000000000000007", Name: "Malik"},
		"1300000000000000202": {ID: "1200000000000000008", Name: "Avicenna"},
		"1300000000000000301": {ID: "1200000000000000999", Name: "Avicenna", Bot: true},
	}
	r := w.runner(t)
	if err := r.syncPolicy(context.Background()); err != nil {
		t.Fatal(err)
	}
	return w, r
}

// The bridge proposes which persona each archive author is, from the author
// Discord reports for one of their archived messages, skipping a message
// that is gone and never matching a webhook or bot author (15.2).
func TestPersonaMapFromArchivedMessages(t *testing.T) {
	w, r := archiveWorld(t)
	r.matchArchive(context.Background())
	if len(w.core.maps) != 1 {
		t.Fatalf("%d maps sent, want 1", len(w.core.maps))
	}
	pm := w.core.maps[0]
	if !pm.Complete || pm.Chronicle != tChron || pm.Net != "discord" {
		t.Fatalf("map %+v", pm)
	}
	got := map[int]string{}
	for _, e := range pm.Map {
		got[e.Author] = e.Pid
	}
	want := map[int]string{
		0: app.PersonaID(r.kPersona, "discord", tSpace, "1200000000000000007"),
		1: app.PersonaID(r.kPersona, "discord", tSpace, "1200000000000000008"),
	}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("map %v, want %v", got, want)
	}
	// The pid is the one the runner gives the same account's live rows.
	if live := r.persona(nil, Author{ID: "1200000000000000008", Name: "Avicenna"}); live != got[1] {
		t.Fatalf("live persona %s, archive author's %s", live, got[1])
	}
	// Kept: the next start sends it again without asking Discord.
	asks := w.net.asks
	r2 := w.runner(t)
	_ = r2.syncPolicy(context.Background())
	r2.matchArchive(context.Background())
	if w.net.asks != asks || len(w.core.maps) != 2 || len(w.core.maps[1].Map) != 2 {
		t.Fatalf("the second start asked Discord %d more times, sent %d maps", w.net.asks-asks, len(w.core.maps))
	}
}

// Two archive authors that are one Discord account match neither.
func TestPersonaMapDuplicateAccountMatchesNeither(t *testing.T) {
	w, r := archiveWorld(t)
	w.net.authors["1300000000000000401"] = Author{ID: "1200000000000000007", Name: "Malik again"}
	r.matchArchive(context.Background())
	for _, e := range w.core.maps[0].Map {
		if e.Author == 0 || e.Author == 3 {
			t.Fatalf("an author of a shared account was matched: %+v", w.core.maps[0].Map)
		}
	}
}

// A failure that is not an answer about the message leaves the map
// incomplete and unkept, so the next start tries again.
func TestPersonaMapErrorIsIncomplete(t *testing.T) {
	w, r := archiveWorld(t)
	w.net.authorErr = errors.New("discord unreachable")
	r.matchArchive(context.Background())
	if len(w.core.maps) != 1 || w.core.maps[0].Complete {
		t.Fatalf("maps %+v", w.core.maps)
	}
	w.net.authorErr = nil
	r.matchArchive(context.Background())
	if len(w.core.maps) != 2 || !w.core.maps[1].Complete || len(w.core.maps[1].Map) != 2 {
		t.Fatalf("the retry: %+v", w.core.maps[1])
	}
}

// Only a message Discord says a person wrote reaches the code watch, with
// its persona and where it is (15.5).
func TestCodeWatchOnlyForPersons(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	person := msg(1, "CONCORD-LINK K7Q2M-4XD9F-3APTC-ZR6HN")
	person.Person = true
	hook := msg(2, "CONCORD-LINK K7Q2M-4XD9F-3APTC-ZR6HN")
	hook.Author.Bot = true // a webhook or bot: the adapter leaves Person false
	w.net.post(person)
	w.net.post(hook)
	start(t, w.runner(t))
	eventually(t, "2", func() bool { return w.cursor(t) == mid(2) })
	w.core.mu.Lock()
	codes := slices.Clone(w.core.codes)
	w.core.mu.Unlock()
	if len(codes) != 1 {
		t.Fatalf("%d messages handed to the code watch, want 1", len(codes))
	}
	if codes[0].Post != tSpace+"/"+string(tRemote)+"/"+mid(1) || codes[0].Pid == "" || codes[0].Net != "discord" {
		t.Fatalf("code input %+v", codes[0])
	}
}
