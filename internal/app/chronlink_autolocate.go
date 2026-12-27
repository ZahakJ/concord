package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"
)

// Finding the export by itself (MIGRATION-DISCORD 2.11).
//
// An archive imported by a build before 0.69.14 came with no author map:
// the import kept no record of which Discord account wrote as which name,
// so People could invite nobody and could not tell bots from people until
// the owner pointed at the export again. But the import wizard has kept the
// folders an export was picked from since 0.69.12, in the account's sealed
// page values (concord.importRecent, lib/pathpicker.js), so the core usually
// knows where the export is. It reads each remembered folder the way Locate
// does, in the background, and keeps the map when the folder is the
// archive's own export.
//
// What it keeps serves this device only. A found map is marked Auto: People,
// the bot flags and invites read it at once, and no edition the owner's
// device signs takes anything from it until he says so (ChronicleExportAdopt,
// "Update the register"), because an edition is signed as him and tells the
// whole guild which names are bots. Locate stays for the export that is not
// where it was imported from.
//
// A folder is read once per archive and state: what was tried is recorded
// with each folder's modification time, so a start does not parse a large
// export again, and a folder put back or changed is tried again.

const (
	// exportSearching: the core is reading a remembered folder.
	exportSearching = "searching"
	// exportGone: every remembered folder is missing or holds another
	// export; Locate is the way on.
	exportGone = "gone"
	// exportUnknown: no folder is remembered (an import before 0.69.12, or
	// on another device).
	exportUnknown = "unknown"
	// exportFound: a map the core found, not yet used in the register.
	exportFound = "found"

	// importRecentPageKey is the import wizard's list of recent folders,
	// a page value (lib/pathpicker.js RECENT_KEY).
	importRecentPageKey = "concord.importRecent"
	// autoLocateMax bounds how many remembered folders are tried.
	autoLocateMax = 8
	// autoLocateStartDelay keeps the search out of the start's way.
	autoLocateStartDelay = 20 * time.Second
)

func autoLocateSetting(guildID string) string { return "chronlink.autolocate." + guildID }

// autoLocateState is which guilds' searches run, and the one-at-a-time
// lane they share: a large export is read by one goroutine, never several.
type autoLocateState struct {
	mu      sync.Mutex
	running map[string]bool
	lane    sync.Mutex
	// stamps caches folderStamp for a few seconds: People asks on every
	// open and the page polls while a search runs, and a stat of a
	// sleeping disk or a dead mount should not be paid each time.
	stamps map[string]stampAt
}

type stampAt struct {
	stamp int64
	at    time.Time
}

// autoLocateTriesPerPath bounds how often one remembered folder is read for
// an archive: a folder that is not the export but keeps changing (a
// downloads folder) is not parsed on every start.
const autoLocateTriesPerPath = 3

func (s *Service) cachedStamp(path string) int64 {
	st := &s.autoLocate
	st.mu.Lock()
	c, ok := st.stamps[path]
	st.mu.Unlock()
	if ok && time.Since(c.at) < 5*time.Second {
		return c.stamp
	}
	stamp := folderStamp(path)
	st.mu.Lock()
	if st.stamps == nil {
		st.stamps = map[string]stampAt{}
	}
	if len(st.stamps) > 64 {
		clear(st.stamps)
	}
	st.stamps[path] = stampAt{stamp, time.Now()}
	st.mu.Unlock()
	return stamp
}

// autoLocateRecord is what was tried for one archive.
type autoLocateRecord struct {
	Chronicle string          `json:"chronicle"`
	Tried     []autoLocateTry `json:"tried"`
}

type autoLocateTry struct {
	Path string `json:"path"`
	// Stamp is the folder's modification time in nanoseconds, or -1 when it
	// was not there.
	Stamp int64 `json:"stamp"`
}

// rememberedExports is the folders the import wizard remembers, newest
// first, each once.
func (s *Service) rememberedExports() []string {
	raw, ok, err := s.store.PageValue(importRecentPageKey)
	if err != nil || !ok {
		return nil
	}
	var list []struct {
		Path string `json:"path"`
	}
	if json.Unmarshal([]byte(raw), &list) != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, r := range list {
		p := strings.TrimSpace(r.Path)
		if p == "" || seen[p] || strings.ContainsRune(p, 0) {
			continue
		}
		seen[p] = true
		out = append(out, p)
		if len(out) == autoLocateMax {
			break
		}
	}
	return out
}

func folderStamp(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return -1
	}
	return fi.ModTime().UnixNano()
}

func (s *Service) autoLocateRecord(guildID, chronID string) autoLocateRecord {
	raw, err := s.store.GetSetting(autoLocateSetting(guildID))
	var rec autoLocateRecord
	if err != nil || raw == "" || json.Unmarshal([]byte(raw), &rec) != nil || rec.Chronicle != chronID {
		return autoLocateRecord{Chronicle: chronID}
	}
	return rec
}

func (r autoLocateRecord) tried(path string, stamp int64) bool {
	n := 0
	for _, t := range r.Tried {
		if t.Path != path {
			continue
		}
		if t.Stamp == stamp {
			return true
		}
		// A folder that was not there costs a stat, not a read: putting it
		// back is always tried.
		if t.Stamp >= 0 {
			n++
		}
	}
	return n >= autoLocateTriesPerPath
}

// autoLocateWanted is the remembered folders not yet tried in their present
// state, for the guild's current archive, when this device is the owner's
// and holds no map for it.
func (s *Service) autoLocateWanted(guildID string) (string, []string) {
	if s.id == nil || s.store == nil || s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return "", nil
	}
	_, chronID, ok := s.guildChronicle(guildID)
	if !ok {
		return "", nil
	}
	if amap, _ := s.loadAuthorMap(guildID); amap != nil {
		return "", nil
	}
	rec := s.autoLocateRecord(guildID, chronID)
	var want []string
	for _, p := range s.rememberedExports() {
		if !rec.tried(p, s.cachedStamp(p)) {
			want = append(want, p)
		}
	}
	return chronID, want
}

// kickAutoLocate starts the guild's search in the background when there is
// a remembered folder to read. It returns at once.
func (s *Service) kickAutoLocate(guildID string) {
	chronID, want := s.autoLocateWanted(guildID)
	if len(want) == 0 {
		return
	}
	st := &s.autoLocate
	st.mu.Lock()
	if st.running[guildID] {
		st.mu.Unlock()
		return
	}
	if st.running == nil {
		st.running = map[string]bool{}
	}
	st.running[guildID] = true
	st.mu.Unlock()
	go s.runAutoLocate(guildID, chronID, want)
}

func (s *Service) autoLocateRunning(guildID string) bool {
	st := &s.autoLocate
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.running[guildID]
}

// autoLocateRead is the reading of one folder; a test may slow it.
var autoLocateRead = func(s *Service, dir string, m chronicleManifest, chronID string, stop func() bool) (*authorMap, error) {
	return s.verifiedAuthorMap(dir, m, chronID, stop)
}

func (s *Service) runAutoLocate(guildID, chronID string, want []string) {
	st := &s.autoLocate
	defer func() {
		st.mu.Lock()
		delete(st.running, guildID)
		st.mu.Unlock()
		s.emitGuildUpdate()
	}()
	st.lane.Lock()
	defer st.lane.Unlock()
	stop := func() bool { return s.ctx != nil && s.ctx.Err() != nil }
	rec := s.autoLocateRecord(guildID, chronID)
	for _, dir := range want {
		if stop() {
			return
		}
		m, cur, ok := s.guildChronicle(guildID)
		if !ok || cur != chronID {
			return
		}
		stamp := folderStamp(dir)
		var amap *authorMap
		err := errors.New("missing")
		if stamp >= 0 {
			amap, err = autoLocateRead(s, dir, m, chronID, stop)
		}
		if errors.Is(err, errLocateStopped) || stop() {
			return
		}
		if err == nil {
			kept, serr := s.keepFoundMap(guildID, chronID, amap)
			if kept {
				log.Printf("chronicle %s: found the export in a remembered folder; kept for this device", guildID)
				_ = s.store.DeleteSetting(autoLocateSetting(guildID))
			}
			if serr == nil {
				return
			}
			// Not kept for a fault of the store: recorded as tried, so the
			// page's polling does not read the export again and again.
			log.Printf("chronicle %s: the found export could not be kept: %v", guildID, serr)
		}
		rec.Tried = append(rec.Tried, autoLocateTry{Path: dir, Stamp: stamp})
		if len(rec.Tried) > 4*autoLocateMax {
			rec.Tried = rec.Tried[len(rec.Tried)-4*autoLocateMax:]
		}
		if raw, err := json.Marshal(rec); err == nil {
			_ = s.store.SetSetting(autoLocateSetting(guildID), string(raw))
		}
	}
}

// keepFoundMap saves a found map, marked Auto, unless the archive changed
// or a map arrived meanwhile (an import, or the owner's own Locate). Under
// the lock that orders the owner's editions, as an import's map is saved.
func (s *Service) keepFoundMap(guildID, chronID string, amap *authorMap) (bool, error) {
	s.linkPublishMu.Lock()
	defer s.linkPublishMu.Unlock()
	if _, cur, ok := s.guildChronicle(guildID); !ok || cur != chronID {
		return false, nil
	}
	if have, _ := s.loadAuthorMap(guildID); have != nil {
		return false, nil
	}
	amap.Auto = true
	raw, err := json.Marshal(amap)
	if err != nil {
		return false, err
	}
	if err := s.store.SaveLinkAuthorMap(guildID, raw); err != nil {
		return false, err
	}
	return true, nil
}

// exportSearchState says, for a guild with no map, where the search stands
// and the folder it is reading or last looked in.
func (s *Service) exportSearchState(guildID string) (string, string) {
	remembered := s.rememberedExports()
	if len(remembered) == 0 {
		return exportUnknown, ""
	}
	if s.autoLocateRunning(guildID) {
		return exportSearching, remembered[0]
	}
	if _, want := s.autoLocateWanted(guildID); len(want) > 0 {
		return exportSearching, want[0]
	}
	return exportGone, remembered[0]
}

// resumeAutoLocate, a while after the start, searches for every guild this
// device owns whose archive has no map.
func (s *Service) resumeAutoLocate() {
	select {
	case <-s.ctx.Done():
		return
	case <-time.After(autoLocateStartDelay):
	}
	s.mu.RLock()
	ids := make([]string, 0, len(s.guilds))
	for id := range s.guilds {
		ids = append(ids, id)
	}
	s.mu.RUnlock()
	for _, id := range ids {
		s.kickAutoLocate(id)
	}
}

// ChronicleExportAdopt is the owner's "Update the register" for a map the
// core found by itself: from now on the register is made with it, and the
// edition that gives the names their ids and holds the bots back is
// published now, signed by him. Nothing to do for a map he located himself.
func (s *Service) ChronicleExportAdopt(guildID string) error {
	if err := s.requireOwner(guildID); err != nil {
		return err
	}
	return s.adoptFoundMap(guildID, true)
}

// adoptFoundMap makes a found map the owner's and publishes the edition it
// gives: the ids, the bot holds. Run by an act of his only: Update the
// register, or the first personal invite he mints, whose redemption needs
// the register to name the Discord server and the name. Nothing for a map
// already his.
//
// wait is false for an invite: the link is the owner's at once, and the
// edition, which takes seconds on a large archive, follows in the
// background. Should it fail, the map is his now, and the next People open
// or invite publishes the ids (ensureLinkIDs) before any redemption could
// need them.
func (s *Service) adoptFoundMap(guildID string, wait bool) error {
	s.linkPublishMu.Lock()
	amap, err := s.loadAuthorMap(guildID)
	if err != nil || amap == nil || !amap.Auto {
		s.linkPublishMu.Unlock()
		return err
	}
	amap.Auto = false
	raw, err := json.Marshal(amap)
	if err == nil {
		err = s.store.SaveLinkAuthorMap(guildID, raw)
	}
	s.linkPublishMu.Unlock()
	if err != nil {
		return err
	}
	publish := func() error {
		if err := s.publishNextTable(guildID, func(*linkTable, chronicleManifest) error { return nil }); err != nil {
			return fmt.Errorf("app: the register could not be updated: %w", err)
		}
		s.ensureCustody(guildID)
		return nil
	}
	if !wait {
		go func() {
			if err := publish(); err != nil {
				log.Printf("chronicle %s: %v", guildID, err)
			}
		}()
		return nil
	}
	return publish()
}
