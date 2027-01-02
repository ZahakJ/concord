package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/ZahakJ/concord/internal/chronimport"
)

// The owner's author map (MIGRATION-DISCORD 2.11, PERSONAL-INVITES 6.1).
//
// The manifest holds names and portraits and no Discord ids; which Discord
// account wrote as which author existed only inside the import run. Locate
// the export runs the importer's reading over the export directory again,
// importing nothing, and rebuilds the author table in the order the import
// did. The result is accepted only if it is the archive's own table, name
// for name and portrait for portrait; otherwise the directory is not the
// export this archive was made from and nothing is stored.
//
// The map lives in the owner's sealed store, is never put in the manifest and
// never gossiped. It gives his queue the Discord id the export recorded for
// an author, the server-id check on a pasted message link, and the export
// directory for the full-size pictures of a later slice.

// authorMap is the owner-local map for one archive.
type authorMap struct {
	Chronicle     string           `json:"chronicle"`
	DiscordServer string           `json:"discordServer,omitempty"`
	Dir           string           `json:"dir"`
	Authors       []authorMapEntry `json:"authors"`
	// Auto: the core found the export by itself, in the folder the owner
	// imported from (chronlink_autolocate.go), and he has not yet said to
	// use it in the register. Until he does, the map serves this device
	// only: People, the bot flags and invites read it, and no edition the
	// owner's device signs takes anything from it (signingAuthorMap).
	Auto bool `json:"auto,omitempty"`
}

// authorMapEntry is one author as the export knew them.
type authorMapEntry struct {
	Index int `json:"index"`
	// Key is the importer's author key: "id:<discord user id>", or
	// "name:<display>" for an export without ids. Empty for the stand-in
	// that collects the names past the manifest's cap.
	Key      string `json:"key"`
	Name     string `json:"name"`
	Display  string `json:"display"`
	Messages int64  `json:"messages"`
	First    int64  `json:"first"`
	Bot      bool   `json:"bot"`
	// Avatar is where the export keeps the author's portrait (relative to
	// its asset root), for the full-size picture of 2.9. Empty in a map
	// located before it was recorded: Locate again to fill it.
	Avatar string `json:"avatar,omitempty"`
}

// discordID is the Discord user id the export recorded, or "".
func (e authorMapEntry) discordID() string {
	id, ok := strings.CutPrefix(e.Key, "id:")
	if !ok || !discordIDRe.MatchString(id) {
		return ""
	}
	return id
}

func (m *authorMap) author(i int) (authorMapEntry, bool) {
	if m == nil || i < 0 || i >= len(m.Authors) || m.Authors[i].Index != i {
		return authorMapEntry{}, false
	}
	return m.Authors[i], true
}

// loadAuthorMap opens the owner's map for the guild's current archive, or
// nil when there is none or it was made for another archive.
func (s *Service) loadAuthorMap(guildID string) (*authorMap, error) {
	raw, ok, err := s.store.LinkAuthorMap(guildID)
	if err != nil || !ok {
		return nil, err
	}
	var m authorMap
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	_, cur, has := s.guildChronicle(guildID)
	if !has || m.Chronicle != cur {
		return nil, nil
	}
	return &m, nil
}

// signingAuthorMap is the map an edition the owner's device signs may take
// facts from: the Discord server, the ids, the bot holds, a link entry's
// Discord account and picture. nil while the map is one the core found by
// itself and the owner has not adopted: what the guild is told rests on an
// act of his, never on a folder read in the background.
func (s *Service) signingAuthorMap(guildID string) *authorMap {
	m, _ := s.loadAuthorMap(guildID)
	if m == nil || m.Auto {
		return nil
	}
	return m
}

// errLocateStopped ends a rebuild whose service is closing.
var errLocateStopped = errors.New("app: stopped")

// rebuildAuthorTable reads an export the way the import did, for the
// channels and the time spans the archive holds, and returns the author
// table it would have made, with each author's export facts.
//
// The import policy is not recorded, so it is recovered from the archive:
// the channels are the manifest's, in its order (which is the scan's), and
// each channel's span is its pages' first and last instants. A message
// outside a channel's span was left out by the date range; one inside it was
// not.
//
// stop, when not nil, is asked between messages; once it says true the
// rebuild ends with errLocateStopped.
//
// legacy rebuilds the table of an archive imported before 0.69.43, which
// dropped a message with nothing in it (legacyEmpty) and every poll or
// forward type (LegacySkippable); later imports keep them, with a line
// saying what the export left out.
func (s *Service) rebuildAuthorTable(dir string, m chronicleManifest, stop func() bool, legacy bool) ([]chronicleAuthor, []authorMapEntry, string, error) {
	stopped := func() bool { return stop != nil && stop() }
	stats, err := s.ScanChatExport(dir)
	if err != nil {
		return nil, nil, "", err
	}
	if stopped() {
		return nil, nil, "", errLocateStopped
	}
	type span struct{ lo, hi int64 }
	spans := map[string]span{}
	for _, c := range m.Chunks {
		sp, ok := spans[c.Channel]
		if !ok {
			sp = span{c.FirstNano, c.LastNano}
		}
		sp.lo = min(sp.lo, c.FirstNano)
		sp.hi = max(sp.hi, c.LastNano)
		spans[c.Channel] = sp
	}
	// The same two roots the import used (importChatExport): channel files
	// resolve against the export root, and avatars are read only from the
	// asset root, which for a single exported file is its own media folder
	// and never the folder the file was saved in.
	root := chronimport.ExportRoot(dir)
	assets := chronimport.AssetRoot(dir)
	acc := &importAccumulator{dir: root, assets: assets, seen: map[string]int{}}
	var entries []authorMapEntry
	read := map[string]bool{}
	server := ""
	for _, ch := range m.Channels {
		cs, ok := stats.ChannelByID(ch.ID)
		if !ok {
			return nil, nil, "", fmt.Errorf("app: the folder has no channel %q, which the archive holds", ch.Name)
		}
		sp, ok := spans[ch.ID]
		if !ok {
			continue
		}
		for _, rel := range cs.Files {
			path := filepath.Join(root, rel)
			_, err := chronimport.Walk(path, func(h chronimport.Header) error {
				if server == "" && discordIDRe.MatchString(h.Guild.ID) {
					server = h.Guild.ID
				}
				return nil
			}, func(msg *chronimport.Message) error {
				if stopped() {
					return errLocateStopped
				}
				key := ch.ID + "\x00" + msg.ID
				if read[key] {
					return nil
				}
				read[key] = true
				if msg.Skippable() || (legacy && msg.LegacySkippable()) {
					return nil
				}
				nano, ok := msg.At()
				if !ok || nano < sp.lo || nano > sp.hi {
					return nil
				}
				if (legacy && legacyEmpty(msg)) || (!legacy && emptyStarter(msg)) {
					return nil
				}
				before := len(acc.authors)
				i := acc.authorIndex(msg.Author, func() string { return s.importedAvatar(acc.assets, msg.Author) })
				if len(acc.authors) > before {
					e := authorMapEntry{Index: i, Key: msg.Author.Key(), Name: msg.Author.Name, Display: msg.Author.Display(), Bot: msg.Author.IsBot, First: nano / 1e9, Avatar: msg.Author.AvatarURL}
					if i == acc.overflow && acc.overflow != 0 {
						e = authorMapEntry{Index: i, Name: "someone", Display: "someone", First: nano / 1e9}
					}
					entries = append(entries, e)
				}
				if i < len(entries) {
					entries[i].Messages++
					if f := nano / 1e9; f < entries[i].First {
						entries[i].First = f
					}
				}
				return nil
			})
			if errors.Is(err, errLocateStopped) || stopped() {
				return nil, nil, "", errLocateStopped
			}
			if err != nil && len(acc.authors) == 0 {
				continue
			}
		}
	}
	return acc.authors, entries, server, nil
}

// LocateExportResult says what Locate the export found.
type LocateExportResult struct {
	Dir           string `json:"dir"`
	Authors       int    `json:"authors"`
	DiscordServer string `json:"discordServer,omitempty"`
	// WithIDs is how many authors the export named by Discord id.
	WithIDs int `json:"withIds"`
	// Auto: found by the core itself, in the folder the import was made
	// from, and not yet used in the register (ChronicleExportAdopt).
	Auto bool `json:"auto,omitempty"`
	// Search, when there is no map: where the core's own search stands
	// (exportSearching, exportGone, exportUnknown), and Remembered the
	// folder it looked in.
	Search     string `json:"search,omitempty"`
	Remembered string `json:"remembered,omitempty"`
}

// ChronicleLocateExport rebuilds the author map of the guild's current
// archive from its export directory and keeps it, owner-only. A directory
// whose authors differ from the archive's in number, name or portrait is
// refused and nothing is stored.
func (s *Service) ChronicleLocateExport(guildID, dir string) (LocateExportResult, error) {
	if err := s.requireOwner(guildID); err != nil {
		return LocateExportResult{}, err
	}
	m, chronID, ok := s.guildChronicle(guildID)
	if !ok {
		return LocateExportResult{}, fmt.Errorf("app: this guild has no archive")
	}
	dir = strings.TrimSpace(dir)
	amap, err := s.verifiedAuthorMap(dir, m, chronID, nil)
	if err != nil {
		return LocateExportResult{}, err
	}
	raw, err := json.Marshal(amap)
	if err != nil {
		return LocateExportResult{}, err
	}
	s.linkPublishMu.Lock()
	err = s.store.SaveLinkAuthorMap(guildID, raw)
	s.linkPublishMu.Unlock()
	if err != nil {
		return LocateExportResult{}, err
	}
	s.ensureLinkIDs(guildID)
	return locateResult(amap), nil
}

// verifiedAuthorMap rebuilds the author table from dir and returns the map
// when it is the archive's own table, name for name and portrait for
// portrait; any other folder is refused.
func (s *Service) verifiedAuthorMap(dir string, m chronicleManifest, chronID string, stop func() bool) (*authorMap, error) {
	notIt := fmt.Errorf("app: that folder is not the export this archive was made from: its authors differ")
	// The rule of this build first, then the one archives imported before
	// 0.69.43 were made by.
	for _, legacy := range []bool{false, true} {
		authors, entries, server, err := s.rebuildAuthorTable(dir, m, stop, legacy)
		if err != nil {
			return nil, err
		}
		if sameAuthors(authors, entries, m) {
			return &authorMap{Chronicle: chronID, DiscordServer: server, Dir: dir, Authors: entries}, nil
		}
	}
	return nil, notIt
}

func sameAuthors(authors []chronicleAuthor, entries []authorMapEntry, m chronicleManifest) bool {
	if len(authors) != len(m.Authors) || len(entries) != len(authors) {
		return false
	}
	for i, a := range authors {
		if a.Name != m.Authors[i].Name || portraitHash(a.Avatar) != portraitHash(m.Authors[i].Avatar) {
			return false
		}
	}
	return true
}

// legacyEmpty is what imports before 0.69.43 dropped: a message with no file
// and nothing to say once its body, embeds and stickers were written out.
func legacyEmpty(msg *chronimport.Message) bool {
	if len(msg.Attachments) > 0 {
		return false
	}
	parts := []string{}
	if strings.TrimSpace(msg.Content) != "" {
		parts = append(parts, msg.Content)
	}
	if et := msg.LegacyEmbedText(); et != "" {
		parts = append(parts, et)
	}
	for _, name := range msg.StickerNames() {
		parts = append(parts, chronimport.StickerLine(name))
	}
	return importedBody(strings.Join(parts, "\n"), nil) == ""
}

func locateResult(amap *authorMap) LocateExportResult {
	res := LocateExportResult{Dir: amap.Dir, Authors: len(amap.Authors), DiscordServer: amap.DiscordServer, Auto: amap.Auto}
	for _, e := range amap.Authors {
		if e.discordID() != "" {
			res.WithIDs++
		}
	}
	return res
}

// ChronicleLocatedExport reports the export the owner located for the
// current archive, or the zero result.
func (s *Service) ChronicleLocatedExport(guildID string) (LocateExportResult, error) {
	if err := s.requireOwner(guildID); err != nil {
		return LocateExportResult{}, err
	}
	amap, err := s.loadAuthorMap(guildID)
	if err != nil {
		return LocateExportResult{}, err
	}
	if amap == nil {
		s.kickAutoLocate(guildID)
		search, dir := s.exportSearchState(guildID)
		return LocateExportResult{Search: search, Remembered: dir}, nil
	}
	return locateResult(amap), nil
}
