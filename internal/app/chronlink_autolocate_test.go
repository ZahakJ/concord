package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/identity"
)

// Finding the export by itself (chronlink_autolocate.go): an archive
// imported before the import kept its author map, whose export is still in
// the folder the import wizard remembers. The map is found in the
// background and serves People and invites at once; nothing is published to
// the guild until the owner says so.

// oldImport is the owner's device holding an archive imported from dir by
// a build that kept no author map: no map, no link table. The export has
// two people and a bot; the ids are invented.
func oldImport(t *testing.T) (*Service, string, *identity.Identity) {
	t.Helper()
	owner := mustID(t)
	dir := t.TempDir()
	at := time.Date(2021, 5, 1, 12, 0, 0, 0, time.UTC)
	ada := dceAuthor("100000000000000001", "ada", false)
	grace := dceAuthor("100000000000000002", "grace", false)
	bot := dceAuthor("100000000000000009", "Dyno", true)
	writeDCE(t, dir, "Benzene - general [900000000000000001].json",
		map[string]any{"id": "900000000000000001", "type": "GuildTextChat", "name": "general"},
		[]map[string]any{
			dceMsg("1", "Default", at, "hello", ada),
			dceMsg("2", "Default", at.Add(time.Minute), "hi ada", grace),
			dceMsg("3", "Default", at.Add(2*time.Minute), "Ada leveled up!", bot),
			dceMsg("4", "Default", at.Add(3*time.Minute), "thanks", ada),
		})
	builder := chronicleTestService(t, owner, owner)
	_, acc := runImportOffline(t, builder, dir, chronimport.DefaultPolicy())
	raw, _, err := builder.buildChronicle("g1", "Benzene, imported", "", acc.manifestChannels(), acc.authors, acc.byChannel, acc.sealed, acc.sealedBytes)
	if err != nil {
		t.Fatal(err)
	}
	s := linkSvc(t, owner, owner, raw, owner)
	if m, _ := s.loadAuthorMap("g1"); m != nil {
		t.Fatal("the old import has a map")
	}
	// The owner had opened People on it: its register's first edition,
	// with no ids, is what his device holds.
	if _, err := s.ChroniclePeople("g1"); err != nil {
		t.Fatal(err)
	}
	return s, dir, owner
}

// remember is the import wizard's list of recent folders, as the page keeps it.
func remember(t *testing.T, s *Service, paths ...string) {
	t.Helper()
	var list []map[string]any
	for _, p := range paths {
		list = append(list, map[string]any{"path": p, "file": false, "at": 1797206674636})
	}
	b, _ := json.Marshal(list)
	if err := s.store.WritePageValues(map[string]string{importRecentPageKey: string(b)}, nil); err != nil {
		t.Fatal(err)
	}
}

// countReads counts the folders read, and restores the reader after.
func countReads(t *testing.T) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	prev := autoLocateRead
	autoLocateRead = func(s *Service, dir string, m chronicleManifest, chronID string, stop func() bool) (*authorMap, error) {
		n.Add(1)
		return prev(s, dir, m, chronID, stop)
	}
	t.Cleanup(func() { autoLocateRead = prev })
	return &n
}

func peopleRow(t *testing.T, pv PeopleView, name string) PersonRow {
	t.Helper()
	for _, r := range append(pv.Names, pv.BotNames...) {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("People has no %q", name)
	return PersonRow{}
}

// unchanged fails when the owner's device has signed an edition since the
// table it held was tableID.
func unchanged(t *testing.T, s *Service, tableID, when string) {
	t.Helper()
	if row, _, _ := s.store.LinkTable("g1"); row.TableID != tableID {
		t.Fatalf("%s: an edition was published", when)
	}
}

func heldTable(s *Service) string {
	row, _, _ := s.store.LinkTable("g1")
	return row.TableID
}

func TestAutoLocateBackfillsAnOldImport(t *testing.T) {
	s, dir, _ := oldImport(t)
	reads := countReads(t)
	base := heldTable(s)
	remember(t, s, dir)

	pv, err := s.ChroniclePeople("g1")
	if err != nil {
		t.Fatal(err)
	}
	if pv.InviteWhyNot != inviteWhySearching && pv.ExportSearch != exportFound {
		t.Fatalf("while reading, People says %q / %q", pv.InviteWhyNot, pv.ExportSearch)
	}
	eventually(t, "the map found", func() bool { m, _ := s.loadAuthorMap("g1"); return m != nil })

	amap, _ := s.loadAuthorMap("g1")
	if !amap.Auto || amap.Dir != dir || amap.DiscordServer == "" || len(amap.Authors) != 3 {
		t.Fatalf("found map: %+v", amap)
	}
	pv, _ = s.ChroniclePeople("g1")
	if pv.InviteWhyNot != "" || pv.ExportSearch != exportFound || pv.ExportDir != dir {
		t.Fatalf("People after: why %q search %q dir %q", pv.InviteWhyNot, pv.ExportSearch, pv.ExportDir)
	}
	for _, name := range []string{"ada", "grace"} {
		r := peopleRow(t, pv, name)
		if !r.Invitable || r.InviteWhyNot != "" || r.Bot {
			t.Fatalf("%s: invitable %v why %q bot %v", name, r.Invitable, r.InviteWhyNot, r.Bot)
		}
		if why, _ := s.InvitesWhyNot("g1", r.Author); why != "" {
			t.Fatalf("the card says %q for %s", why, name)
		}
	}
	if b := peopleRow(t, pv, "Dyno"); !b.Bot || b.InviteWhyNot != inviteWhyBot || pv.Bots != 1 {
		t.Fatalf("the bot: %+v (bots %d)", b, pv.Bots)
	}
	if got, _ := s.ChronicleLocatedExport("g1"); !got.Auto || got.Dir != dir || got.WithIDs != 3 {
		t.Fatalf("located: %+v", got)
	}

	// Nothing went to the guild: People's own ensure calls, opened twice,
	// published no edition, and neither does an edition the device makes
	// for another reason take the found map's ids, server or bot holds.
	unchanged(t, s, base, "after the search")
	s.ensureLinkIDs("g1")
	s.ensureCustody("g1")
	unchanged(t, s, base, "ensure with a found map")
	if err := s.publishNextTable("g1", func(*linkTable, chronicleManifest) error { return nil }); err != nil {
		t.Fatal(err)
	}
	v := s.guildLinkView("g1")
	if len(v.Table.IDs) != 0 || v.Table.DiscordServer != "" || len(custodyDoc(v.Table.Custody).Entries) != 0 {
		t.Fatalf("an edition took the unadopted map: ids %d server %q register %s", len(v.Table.IDs), v.Table.DiscordServer, v.Table.Custody)
	}
	if n := reads.Load(); n != 1 {
		t.Fatalf("the export was read %d times", n)
	}

	// Update the register: the owner's act publishes ids and the bot hold.
	seq := v.Table.Seq
	if err := s.ChronicleExportAdopt("g1"); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.loadAuthorMap("g1"); m == nil || m.Auto {
		t.Fatalf("adopted map: %+v", m)
	}
	v = s.guildLinkView("g1")
	if v.Table.Seq <= seq || len(v.Table.IDs) != 3 || v.Table.DiscordServer != amap.DiscordServer {
		t.Fatalf("after adopting: seq %d (was %d), ids %d, server %q", v.Table.Seq, seq, len(v.Table.IDs), v.Table.DiscordServer)
	}
	bot := peopleRow(t, pv, "Dyno").Author
	if base, kind, _, _ := v.stateOf(bot, v.pid(bot)); base != baseHeld || kind != custodyKindBot {
		t.Fatalf("the bot is %s/%s after adopting", base, kind)
	}
	pv, _ = s.ChroniclePeople("g1")
	if pv.ExportSearch != "" || pv.NoIDs != 0 {
		t.Fatalf("after adopting People says search %q, %d without ids", pv.ExportSearch, pv.NoIDs)
	}
	// Adopting again does nothing.
	seq = s.guildLinkView("g1").Table.Seq
	if err := s.ChronicleExportAdopt("g1"); err != nil || s.guildLinkView("g1").Table.Seq != seq {
		t.Fatalf("a second adopt published: %v", err)
	}
}

// The remembered folder is gone, or holds another export, or nothing is
// remembered: Locate stays, with its reason, and a folder is read once.
func TestAutoLocateFallsBackToLocate(t *testing.T) {
	t.Run("nothing remembered", func(t *testing.T) {
		s, _, _ := oldImport(t)
		reads := countReads(t)
		pv, _ := s.ChroniclePeople("g1")
		if pv.InviteWhyNot != inviteWhyNoExport || pv.ExportSearch != exportUnknown {
			t.Fatalf("People: %q / %q", pv.InviteWhyNot, pv.ExportSearch)
		}
		if why, _ := s.InvitesWhyNot("g1", 0); why != inviteWhyNoExport {
			t.Fatalf("the card says %q", why)
		}
		if reads.Load() != 0 {
			t.Fatal("read something")
		}
	})
	t.Run("folder gone", func(t *testing.T) {
		s, dir, _ := oldImport(t)
		reads := countReads(t)
		base := heldTable(s)
		gone := filepath.Join(t.TempDir(), "moved")
		remember(t, s, gone)
		s.ChroniclePeople("g1")
		eventually(t, "the search over", func() bool { return !s.autoLocateRunning("g1") })
		pv, _ := s.ChroniclePeople("g1")
		if pv.InviteWhyNot != inviteWhyNoExport || pv.ExportSearch != exportGone || pv.ExportDir != gone {
			t.Fatalf("People: %q / %q / %q", pv.InviteWhyNot, pv.ExportSearch, pv.ExportDir)
		}
		if r := peopleRow(t, pv, "ada"); r.InviteWhyNot != inviteWhyNoExport {
			t.Fatalf("ada: %q", r.InviteWhyNot)
		}
		if got, _ := s.ChronicleLocatedExport("g1"); got.Dir != "" || got.Search != exportGone || got.Remembered != gone {
			t.Fatalf("located: %+v", got)
		}
		if reads.Load() != 0 {
			t.Fatal("read a folder that is not there")
		}
		// Put back where it was remembered: found on the next look.
		if err := os.Rename(dir, gone); err != nil {
			t.Fatal(err)
		}
		// Asked again as the page asks while it shows the box: a folder's
		// state is cached for a few seconds.
		eventually(t, "the map found", func() bool {
			s.ChroniclePeople("g1")
			m, _ := s.loadAuthorMap("g1")
			return m != nil
		})
		unchanged(t, s, base, "found after being put back")
	})
	t.Run("another export", func(t *testing.T) {
		s, _, _ := oldImport(t)
		reads := countReads(t)
		base := heldTable(s)
		other := t.TempDir()
		if _, err := chronimport.BuildTestExport(other); err != nil {
			t.Fatal(err)
		}
		remember(t, s, other)
		for range 3 {
			s.ChroniclePeople("g1")
			eventually(t, "the search over", func() bool { return !s.autoLocateRunning("g1") })
		}
		if n := reads.Load(); n != 1 {
			t.Fatalf("another export was read %d times; once is enough", n)
		}
		pv, _ := s.ChroniclePeople("g1")
		if m, _ := s.loadAuthorMap("g1"); m != nil || pv.ExportSearch != exportGone || pv.InviteWhyNot != inviteWhyNoExport {
			t.Fatalf("map %v, People %q / %q", m, pv.ExportSearch, pv.InviteWhyNot)
		}
		// Changed since: read again.
		later := time.Now().Add(time.Hour)
		if err := os.Chtimes(other, later, later); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the search over", func() bool {
			s.ChroniclePeople("g1")
			return !s.autoLocateRunning("g1") && reads.Load() == 2
		})
		// A folder that keeps changing is not read on every look.
		for i := range 4 {
			at := time.Now().Add(time.Duration(i+2) * time.Hour)
			if err := os.Chtimes(other, at, at); err != nil {
				t.Fatal(err)
			}
			s.autoLocate.mu.Lock()
			clear(s.autoLocate.stamps)
			s.autoLocate.mu.Unlock()
			s.ChroniclePeople("g1")
			eventually(t, "the search over", func() bool { return !s.autoLocateRunning("g1") })
		}
		if n := reads.Load(); n != autoLocateTriesPerPath {
			t.Fatalf("a changing folder was read %d times; at most %d", n, autoLocateTriesPerPath)
		}
		unchanged(t, s, base, "after refusing another export")
	})
}

// A large export is read in the background: People answers at once, and a
// closing service stops the read without keeping a half-made map or
// recording the folder as tried.
func TestAutoLocateDoesNotBlock(t *testing.T) {
	s, dir, _ := oldImport(t)
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	prev := autoLocateRead
	autoLocateRead = func(s *Service, dir string, m chronicleManifest, chronID string, stop func() bool) (*authorMap, error) {
		started <- struct{}{}
		<-release
		return prev(s, dir, m, chronID, stop)
	}
	t.Cleanup(func() { autoLocateRead = prev })
	remember(t, s, dir)

	t0 := time.Now()
	pv, err := s.ChroniclePeople("g1")
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if took := time.Since(t0); took > 2*time.Second {
		t.Fatalf("People waited %v on the read", took)
	}
	if pv.InviteWhyNot != inviteWhySearching || pv.ExportSearch != exportSearching {
		t.Fatalf("People while reading: %q / %q", pv.InviteWhyNot, pv.ExportSearch)
	}
	t1 := time.Now()
	for range 5 {
		if got, _ := s.ChronicleLocatedExport("g1"); got.Search != exportSearching {
			t.Fatalf("located while reading: %+v", got)
		}
		if pv, _ := s.ChroniclePeople("g1"); pv.InviteWhyNot != inviteWhySearching {
			t.Fatalf("People while reading: %q", pv.InviteWhyNot)
		}
	}
	if time.Since(t1) > 2*time.Second {
		t.Fatal("asking while the read runs blocked")
	}
	close(release)
	eventually(t, "the map found", func() bool { m, _ := s.loadAuthorMap("g1"); return m != nil })
}

func TestAutoLocateStopsWithTheService(t *testing.T) {
	s, dir, _ := oldImport(t)
	ctx, cancel := context.WithCancel(context.Background())
	s.ctx = ctx
	prev := autoLocateRead
	autoLocateRead = func(s *Service, dir string, m chronicleManifest, chronID string, stop func() bool) (*authorMap, error) {
		cancel() // the app closes mid-read
		return prev(s, dir, m, chronID, stop)
	}
	t.Cleanup(func() { autoLocateRead = prev })
	remember(t, s, dir)
	s.ChroniclePeople("g1")
	eventually(t, "the search over", func() bool { return !s.autoLocateRunning("g1") })
	if m, _ := s.loadAuthorMap("g1"); m != nil {
		t.Fatal("a stopped read kept a map")
	}
	if raw, _ := s.store.GetSetting(autoLocateSetting("g1")); raw != "" {
		t.Fatalf("a stopped read recorded the folder as tried: %s", raw)
	}
	// The next start reads it again, to the end.
	autoLocateRead = prev
	s.ctx = context.Background()
	s.ChroniclePeople("g1")
	eventually(t, "the map found", func() bool { m, _ := s.loadAuthorMap("g1"); return m != nil })
}

// The owner's first invite adopts the found map: its redemption is
// published into the register, which must name the Discord server and the
// name, so the edition with the ids and the bot hold goes first.
func TestAutoLocateFirstInviteAdopts(t *testing.T) {
	s, dir, _ := oldImport(t)
	s.pinv.hostID = testHostID(t)
	remember(t, s, dir)
	s.ChroniclePeople("g1")
	eventually(t, "the map found", func() bool { m, _ := s.loadAuthorMap("g1"); return m != nil })
	amap, _ := s.loadAuthorMap("g1")
	pv, _ := s.ChroniclePeople("g1")
	ada := peopleRow(t, pv, "ada").Author
	if _, err := s.InvitesMintFor("g1", []int{ada}); err != nil {
		t.Fatalf("mint: %v", err)
	}
	if m, _ := s.loadAuthorMap("g1"); m == nil || m.Auto {
		t.Fatal("the invite did not adopt the map")
	}
	eventually(t, "the register updated", func() bool { return len(s.guildLinkView("g1").Table.IDs) == 3 })
	v := s.guildLinkView("g1")
	if v.Table.DiscordServer != amap.DiscordServer || len(v.Table.IDs) != 3 {
		t.Fatalf("after the invite the register names server %q and %d ids", v.Table.DiscordServer, len(v.Table.IDs))
	}
	var server string
	for _, r := range s.pinvRows("g1") {
		server = r.DiscordServer
	}
	if server != v.Table.DiscordServer {
		t.Fatalf("the invite is for server %q, the register for %q: its redemption would be refused", server, v.Table.DiscordServer)
	}
}

// The read asks stop inside the export, not only once it is done.
func TestAutoLocateReadStopsInside(t *testing.T) {
	s, dir, _ := oldImport(t)
	m, chronID, _ := s.guildChronicle("g1")
	n := 0
	_, err := s.verifiedAuthorMap(dir, m, chronID, func() bool { n++; return n > 2 })
	if err != errLocateStopped || n != 3 {
		t.Fatalf("stop asked %d times, read ended with %v", n, err)
	}
}
