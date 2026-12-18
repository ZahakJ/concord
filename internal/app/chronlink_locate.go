package app

import (
	"encoding/json"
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

// rebuildAuthorTable reads an export the way the import did, for the
// channels and the time spans the archive holds, and returns the author
// table it would have made, with each author's export facts.
//
// The import policy is not recorded, so it is recovered from the archive:
// the channels are the manifest's, in its order (which is the scan's), and
// each channel's span is its pages' first and last instants. A message
// outside a channel's span was left out by the date range; one inside it was
// not. What the import dropped for having nothing in it (no text, no file)
// minted no author, and is dropped here by the same test.
func (s *Service) rebuildAuthorTable(dir string, m chronicleManifest) ([]chronicleAuthor, []authorMapEntry, string, error) {
	stats, err := s.ScanChatExport(dir)
	if err != nil {
		return nil, nil, "", err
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
				key := ch.ID + "\x00" + msg.ID
				if read[key] {
					return nil
				}
				read[key] = true
				if msg.Skippable() {
					return nil
				}
				nano, ok := msg.At()
				if !ok || nano < sp.lo || nano > sp.hi {
					return nil
				}
				if len(msg.Attachments) == 0 && importedBody(messageText(msg, nil), nil) == "" {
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
	authors, entries, server, err := s.rebuildAuthorTable(dir, m)
	if err != nil {
		return LocateExportResult{}, err
	}
	notIt := fmt.Errorf("app: that folder is not the export this archive was made from: its authors differ")
	if len(authors) != len(m.Authors) || len(entries) != len(authors) {
		return LocateExportResult{}, notIt
	}
	for i, a := range authors {
		if a.Name != m.Authors[i].Name || portraitHash(a.Avatar) != portraitHash(m.Authors[i].Avatar) {
			return LocateExportResult{}, notIt
		}
	}
	amap := authorMap{Chronicle: chronID, DiscordServer: server, Dir: dir, Authors: entries}
	raw, err := json.Marshal(amap)
	if err != nil {
		return LocateExportResult{}, err
	}
	if err := s.store.SaveLinkAuthorMap(guildID, raw); err != nil {
		return LocateExportResult{}, err
	}
	res := LocateExportResult{Dir: dir, Authors: len(entries), DiscordServer: server}
	for _, e := range entries {
		if e.discordID() != "" {
			res.WithIDs++
		}
	}
	s.ensureLinkIDs(guildID)
	return res, nil
}

// ChronicleLocatedExport reports the export the owner located for the
// current archive, or the zero result.
func (s *Service) ChronicleLocatedExport(guildID string) (LocateExportResult, error) {
	if err := s.requireOwner(guildID); err != nil {
		return LocateExportResult{}, err
	}
	amap, err := s.loadAuthorMap(guildID)
	if err != nil || amap == nil {
		return LocateExportResult{}, err
	}
	res := LocateExportResult{Dir: amap.Dir, Authors: len(amap.Authors), DiscordServer: amap.DiscordServer}
	for _, e := range amap.Authors {
		if e.discordID() != "" {
			res.WithIDs++
		}
	}
	return res, nil
}
