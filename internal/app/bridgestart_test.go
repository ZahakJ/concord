package app

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/domain"
)

// archiveOn signs an archive on the owner's device and keeps it there, as
// AttachChronicle does without the announcement.
func archiveOn(t *testing.T, s *Service, channels []chronicleChannel, byChannel map[string][]chronicleMessage) {
	t.Helper()
	raw, chunks, err := s.buildChronicle(mgGuild, "Benzene on Discord", "", channels, []chronicleAuthor{{Name: "ada"}}, byChannel, 0, 0)
	if err != nil {
		t.Fatalf("buildChronicle: %v", err)
	}
	for id, ct := range chunks {
		if err := s.store.SaveChronicleChunk(id, ct, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.store.SaveChronicleManifest(chronicleIDOf(raw), mgGuild, raw); err != nil {
		t.Fatal(err)
	}
}

func snow(n int) string { return strconv.FormatInt(1100000000000000000+int64(n), 10) }

func TestCursorFromArchiveLastPage(t *testing.T) {
	w := newMirrorWorld(t)
	if _, err := w.s.ArchiveCursors(mgGuild); err == nil {
		t.Fatal("a member read where the mirror starts")
	}
	w.s.id = w.owner
	if _, err := w.s.ArchiveCursors(mgGuild); !errors.Is(err, ErrNoArchive) {
		t.Fatalf("no archive: %v", err)
	}

	// #general spans several pages; its last message is on the newest one.
	n := 2*chronicleChunkMessages + 7
	var general []chronicleMessage
	for i := 1; i <= n; i++ {
		general = append(general, chronicleMessage{ID: snow(i * 10), Nano: int64(1_600_000_000_000_000_000 + i*1_000_000_000), Content: "m"})
	}
	// #pics has one page, and one row on it without an id (a system line
	// the import kept).
	pics := []chronicleMessage{
		{ID: snow(5), Nano: 1_600_000_000_000_000_000, Content: "a"},
		{ID: snow(7), Nano: 1_600_000_001_000_000_000, Content: "b"},
		{Nano: 1_600_000_002_000_000_000, Content: "c"},
	}
	archiveOn(t, w.s, []chronicleChannel{
		{ID: mgRemote, Name: "general", Type: "text", Mapped: mgRoom},
		{ID: "1101234567890888888", Name: "pics", Type: "text", Mapped: mgOther},
		{ID: "src-forum", Name: "forum", Type: "text"},
	}, map[string][]chronicleMessage{mgRemote: general, "1101234567890888888": pics, "src-forum": {{ID: "x", Nano: 1, Content: "x"}}})

	m, _, _ := w.s.guildChronicle(mgGuild)
	pages := 0
	for _, c := range m.Chunks {
		if c.Channel == mgRemote {
			pages++
		}
	}
	if pages < 3 {
		t.Fatalf("the fixture made %d pages of #general, want several", pages)
	}

	got, err := w.s.ArchiveCursors(mgGuild)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d channels, want #general and #pics (not the non-Discord one): %+v", len(got), got)
	}
	if g := got[0]; g.Name != "general" || g.Remote != mgRemote || g.Channel != mgRoom || g.Last != snow(n*10) || g.NoIDs {
		t.Fatalf("#general: %+v, want last %s", g, snow(n*10))
	}
	if p := got[1]; p.Name != "pics" || p.Last != snow(7) || p.NoIDs {
		t.Fatalf("#pics: %+v, want last %s", p, snow(7))
	}
}

func TestArchiveWithoutIDsAsksForExport(t *testing.T) {
	w := newMirrorWorld(t)
	w.s.id = w.owner
	archiveOn(t, w.s, []chronicleChannel{{ID: mgRemote, Name: "general", Type: "text", Mapped: mgRoom}},
		map[string][]chronicleMessage{mgRemote: {
			{Nano: 1_600_000_000_000_000_000, Content: "an import that kept no ids"},
			{Nano: 1_600_000_001_000_000_000, Content: "so no cursor"},
		}})
	got, err := w.s.ArchiveCursors(mgGuild)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Last != "" || !got[0].NoIDs {
		t.Fatalf("got %+v, want #general with no cursor and the export asked for", got)
	}
}

func TestPolicyFromAndPausedAtChecked(t *testing.T) {
	w := newMirrorWorld(t)
	p := w.policy(1)
	p.Rooms[0].From = "12ab"
	if ok, _ := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, p)); ok {
		t.Fatal("a room starting from a non-id was accepted")
	}
	p = w.policy(1)
	p.PausedAt = 1797120400
	if ok, _ := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, p)); ok {
		t.Fatal("a pause time on a policy that is on was accepted")
	}
	p.State = "paused"
	p.Rooms[0].From = snow(3)
	if ok, err := w.s.ingestBridgePolicy(mgGuild, signPolicy(t, w.owner, p)); !ok || err != nil {
		t.Fatalf("a paused policy with a start was refused: %v", err)
	}
	v := w.s.BridgePolicyFor(mgGuild, "discord")
	if v.PausedAt != 1797120400 || v.Rooms[0].From != snow(3) {
		t.Fatalf("view: %+v", v)
	}
}

// discordID is a Discord id written at t.
func discordID(t time.Time, n int) string {
	return strconv.FormatUint(uint64(t.UnixMilli()-discordEpochMS)<<22+uint64(n), 10)
}

func TestDiscordIDAtAgreesWithTheBridge(t *testing.T) {
	// discordnet.TestCursorAtAgreesWithTheImport holds the same number.
	if got := discordIDAt(1797120400); got != "1581462323199999999" {
		t.Fatalf("discordIDAt = %s", got)
	}
}

// TestReimportBesideMirrorNoDuplicates: an import made while the mirror
// runs (or again after it) keeps only what is at or before where the
// mirror took over, in each channel the mirror carries; channels it does
// not carry import whole. Ids are the shared key: the archive's ids and
// the mirror's are the same Discord ids.
func TestReimportBesideMirrorNoDuplicates(t *testing.T) {
	s := importTestService(t)
	s.guilds = map[string]*domain.Guild{mgGuild: {ID: mgGuild, OwnerID: s.id.PublicKey()}}
	bridge := mustID(t)
	const archived, fresh, other = "1101234567890999991", "1101234567890999992", "1101234567890999993"
	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	ada := dceAuthor("u1", "Ada", false)
	dir := t.TempDir()
	var a, f, o []map[string]any
	for i := 1; i <= 10; i++ {
		at := t0.Add(time.Duration(i) * time.Minute)
		a = append(a, dceMsg(discordID(at, 1), "Default", at, "archived "+strconv.Itoa(i), ada))
		f = append(f, dceMsg(discordID(at, 2), "Default", at, "fresh "+strconv.Itoa(i), ada))
		o = append(o, dceMsg(discordID(at, 3), "Default", at, "other "+strconv.Itoa(i), ada))
	}
	writeDCE(t, dir, "a.json", map[string]any{"id": archived, "type": "GuildTextChat", "name": "general"}, a)
	writeDCE(t, dir, "f.json", map[string]any{"id": fresh, "type": "GuildTextChat", "name": "news"}, f)
	writeDCE(t, dir, "o.json", map[string]any{"id": other, "type": "GuildTextChat", "name": "lounge"}, o)

	// #general continues the archive after its sixth message; #news was
	// named without an archive at the start of the eighth minute; #lounge
	// is not mirrored.
	p := BridgePolicy{
		V: 1, Guild: mgGuild, Seq: 1, Bridge: bridge.PublicKey(), Net: "discord", Space: mgSpace, SpaceName: "Benzene", State: "on",
		Rooms: []BridgeRoom{
			{Channel: mgRoom, Remote: archived, Mode: "mirror", Since: t0.Unix(), From: discordID(t0.Add(6*time.Minute), 1)},
			{Channel: mgOther, Remote: fresh, Mode: "mirror", Since: t0.Add(8 * time.Minute).Unix()},
		},
		Auto: "ask", Signer: s.id.Fingerprint(), SignerKey: s.id.PublicKey(),
	}
	if ok, err := s.ingestBridgePolicy(mgGuild, signPolicy(t, s.id, p)); !ok || err != nil {
		t.Fatalf("policy: %v", err)
	}

	stats, err := chronimport.ScanChatExport(dir)
	if err != nil {
		t.Fatal(err)
	}
	policy := chronimport.NormalizePolicy(chronimport.DefaultPolicy())
	acc := &importAccumulator{
		dir: dir, assets: dir, policy: policy, plan: testPlan(stats, policy),
		seen: map[string]int{}, imported: map[string]bool{}, byChannel: map[string][]chronicleMessage{},
		mirrorCuts: s.mirrorCuts(mgGuild),
	}
	if err := s.readChatExport(&chatImportJob{id: "job", guildID: mgGuild, dir: dir}, stats, acc, 0); err != nil {
		t.Fatal(err)
	}
	texts := func(ch string) []string {
		var out []string
		for _, m := range acc.byChannel[ch] {
			out = append(out, m.Content)
		}
		return out
	}
	if got := texts(archived); len(got) != 6 || got[5] != "archived 6" {
		t.Fatalf("#general kept %v, want archived 1..6", got)
	}
	if got := texts(fresh); len(got) != 7 || got[6] != "fresh 7" {
		t.Fatalf("#news kept %v, want fresh 1..7 (the mirror has the eighth on)", got)
	}
	if got := texts(other); len(got) != 10 {
		t.Fatalf("#lounge kept %d, want all 10", len(got))
	}
	if acc.skippedMirrored != 4+3 {
		t.Fatalf("skippedMirrored = %d, want 7", acc.skippedMirrored)
	}
}

func TestStatusNewRoomsChecked(t *testing.T) {
	st := BridgeStatus{V: bridgeStatusVersion, Guild: mgGuild, Instance: "0123456789abcdef", At: 1797120400, State: "live"}
	good := st
	good.New = []BridgeNewRoom{{Remote: "1101234567890888888", Name: "exam-prep", Kind: "text"}}
	if !validBridgeStatus(good, mgGuild) {
		t.Fatal("a plain new room was refused")
	}
	for name, n := range map[string]BridgeNewRoom{
		"not an id":     {Remote: "x1", Name: "a", Kind: "text"},
		"empty name":    {Remote: "1", Name: "", Kind: "text"},
		"voice":         {Remote: "1", Name: "a", Kind: "voice"},
		"tags on text":  {Remote: "1", Name: "a", Kind: "text", Tags: []string{"Bug"}},
		"tag unclean":   {Remote: "1", Name: "a", Kind: "forum", Tags: []string{"Bug\u202e"}},
		"tag empty":     {Remote: "1", Name: "a", Kind: "forum", Tags: []string{""}},
		"unsanitised":   {Remote: "1", Name: "a‮b", Kind: "text"},
		"name too long": {Remote: "1", Name: strings.Repeat("a", MaxBridgeNewName+1), Kind: "text"},
	} {
		bad := st
		bad.New = []BridgeNewRoom{n}
		if validBridgeStatus(bad, mgGuild) {
			t.Fatalf("%s: accepted", name)
		}
	}
	twice := st
	twice.New = []BridgeNewRoom{good.New[0], good.New[0]}
	if validBridgeStatus(twice, mgGuild) {
		t.Fatal("a room twice was accepted")
	}
}

// A room's stuck mark is a time, and only on a room catching up.
func TestStatusStuckRoomChecked(t *testing.T) {
	st := BridgeStatus{V: bridgeStatusVersion, Guild: mgGuild, Instance: "0123456789abcdef", At: 1797120400, State: "live"}
	room := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, c := range []struct {
		rs BridgeRoomStatus
		ok bool
	}{
		{BridgeRoomStatus{State: "catching-up", Stuck: 1797120000}, true},
		{BridgeRoomStatus{State: "live", Stuck: 1797120000}, false},
		{BridgeRoomStatus{State: "catching-up", Stuck: -1}, false},
		{BridgeRoomStatus{State: "catching-up", Stuck: maxBridgeTime + 1}, false},
	} {
		s := st
		s.Rooms = map[string]BridgeRoomStatus{room: c.rs}
		if validBridgeStatus(s, mgGuild) != c.ok {
			t.Fatalf("%+v: valid %v, want %v", c.rs, !c.ok, c.ok)
		}
	}
}
