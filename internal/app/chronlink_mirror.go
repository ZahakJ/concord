package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/chronimport"
)

// Mirrored authors are archive authors (docs/DISCORD-BRIDGE.md 15).
//
// The owner's link table maps each mirrored persona to the archive author who
// is the same Discord account (personas), and makes a persona with no archive
// author into one (mirrorAuthors, indexes after the manifest's). The bridge
// proposes the correspondence; only the owner signs it. Every client then
// draws a mirrored row of a mapped persona as an archived row of its author,
// and every claim, link and look rule that names an author index covers it.

const (
	// maxMirrorAuthors bounds the table's mirror authors: each is a pid and
	// a name, about a hundred bytes, inside the table's cap.
	maxMirrorAuthors = 1024
	// personaMapVersion is the bridge's proposal record's.
	personaMapVersion = 1
	// mirrorAdoptDelay gathers a burst of new personas into one edition.
	mirrorAdoptDelay = 5 * time.Second
)

// linkPersona maps a persona to an archive author.
type linkPersona struct {
	Pid    string `json:"pid"`
	Author int    `json:"author"`
}

// mirrorAuthor is a persona made into an author: the name it had when the
// owner's device added it. It has no portrait of its own; rows draw the
// persona's current picture.
type mirrorAuthor struct {
	Pid  string `json:"pid"`
	Name string `json:"name"`
}

// mirrorIndex reads the table's correspondence against an archive of n
// authors: the mirror authors as author slots (in order, an invalid one kept
// as an empty slot so no later index moves), and every persona id that maps
// to exactly one author. A persona named twice in personas, or an archive
// author named twice, maps nowhere; a persona in personas wins over the same
// persona among the mirror authors, whose slot then draws no live row.
func (t linkTable) mirrorIndex(n int) ([]chronicleAuthor, map[string]int) {
	extras := make([]chronicleAuthor, len(t.MirrorAuthors))
	byPid := map[string]int{}
	pidCount := map[string]int{}
	authorCount := map[int]int{}
	for _, p := range t.Personas {
		if pidRe.MatchString(p.Pid) && p.Author >= 0 && p.Author < n {
			pidCount[p.Pid]++
			authorCount[p.Author]++
		}
	}
	for _, p := range t.Personas {
		if pidRe.MatchString(p.Pid) && p.Author >= 0 && p.Author < n && pidCount[p.Pid] == 1 && authorCount[p.Author] == 1 {
			byPid[p.Pid] = p.Author
		}
	}
	extraCount := map[string]int{}
	for _, a := range t.MirrorAuthors {
		extraCount[a.Pid]++
	}
	for i, a := range t.MirrorAuthors {
		if !pidRe.MatchString(a.Pid) || !validMirrorName(a.Name) {
			continue // an empty slot: nobody can be linked to it
		}
		extras[i] = chronicleAuthor{Name: a.Name}
		if _, taken := pidCount[a.Pid]; !taken && extraCount[a.Pid] == 1 {
			byPid[a.Pid] = n + i
		}
	}
	return extras, byPid
}

// withMirrorAuthors is m with the table's mirror authors after its own. The
// manifest's slice is never written to.
func withMirrorAuthors(m chronicleManifest, extras []chronicleAuthor) chronicleManifest {
	if len(extras) == 0 {
		return m
	}
	m.Authors = append(slices.Clip(m.Authors), extras...)
	return m
}

// linkChronicle is the guild's current archive as the link machinery reads
// it: its authors followed by the table's mirror authors.
func (s *Service) linkChronicle(guildID string) (chronicleManifest, string, bool) {
	m, id, ok := s.guildChronicle(guildID)
	if !ok {
		return m, id, ok
	}
	v := s.guildLinkView(guildID)
	if v.HasTable && v.Table.Chronicle == id && len(v.Authors) > len(m.Authors) {
		m.Authors = v.Authors
	}
	return m, id, true
}

// personGroups is the author slots the table names under one persona id,
// each group keyed by its lowest index, for groups of two or more. A persona
// the mirror added as an author before the owner's map matched it to an
// archive name keeps that slot (mirror authors only grow), so the same
// Discord account stood in the list under its old name and its mirror name.
// A group holds at most one archive author: a persona id the table gives two
// archive names is a conflict, shown as it is, never folded.
func (t linkTable) personGroups(n, total int) map[int][]int {
	byPid := map[string]map[int]bool{}
	add := func(pid string, ix int) {
		if !pidRe.MatchString(pid) || ix < 0 || ix >= total {
			return
		}
		if byPid[pid] == nil {
			byPid[pid] = map[int]bool{}
		}
		byPid[pid][ix] = true
	}
	for _, x := range t.IDs {
		if validLinkID(x, n) {
			add(x.Pid, x.Author)
		}
	}
	// Only what mirrorIndex would map: a persona named twice, an archive
	// author two personas claim, or a pid on two mirror slots is a conflict
	// in the table, and two different accounts must not become one row.
	pidCount, authorCount, slotCount := map[string]int{}, map[int]int{}, map[string]int{}
	for _, p := range t.Personas {
		pidCount[p.Pid]++
		authorCount[p.Author]++
	}
	for _, a := range t.MirrorAuthors {
		slotCount[a.Pid]++
	}
	for _, p := range t.Personas {
		if p.Author < n && pidCount[p.Pid] == 1 && authorCount[p.Author] == 1 {
			add(p.Pid, p.Author)
		}
	}
	for i, a := range t.MirrorAuthors {
		if validMirrorName(a.Name) && slotCount[a.Pid] == 1 {
			add(a.Pid, n+i)
		}
	}
	parent := map[int]int{}
	var find func(int) int
	find = func(i int) int {
		p, ok := parent[i]
		if !ok || p == i {
			return i
		}
		r := find(p)
		parent[i] = r
		return r
	}
	// A mirror slot has one persona id, so no chain of shared slots joins two
	// archive authors.
	for _, set := range byPid {
		if len(set) < 2 {
			continue
		}
		archives := 0
		var ixs []int
		for ix := range set {
			if ix < n {
				archives++
			}
			ixs = append(ixs, ix)
		}
		if archives > 1 {
			continue
		}
		sort.Ints(ixs)
		for _, ix := range ixs[1:] {
			a, b := find(ixs[0]), find(ix)
			if a == b {
				continue
			}
			if b < a {
				a, b = b, a
			}
			parent[b] = a
		}
	}
	out := map[int][]int{}
	for ix := range parent {
		r := find(ix)
		if r != ix {
			out[r] = append(out[r], ix)
		}
	}
	for r, ms := range out {
		ms = append(ms, r)
		sort.Ints(ms)
		out[r] = ms
	}
	return out
}

// mirrorAuthorFor is the author a mirrored persona is drawn as, if the table
// maps it: its index, name and archive portrait (empty for a mirror author).
func (v linkView) mirrorAuthorFor(pid string) (int, chronicleAuthor, bool) {
	ix, ok := v.Personas[pid]
	if !ok || ix < 0 || ix >= len(v.Authors) {
		return 0, chronicleAuthor{}, false
	}
	return ix, v.Authors[ix], true
}

// ---- the bridge's proposal ----

// PersonaMapEntry is one archive author the bridge found on Discord.
type PersonaMapEntry struct {
	Author int    `json:"author"`
	Pid    string `json:"pid"`
}

// PersonaMap is the bridge's proposal (15.2): which persona each archive
// author is. Complete says every author was tried.
type PersonaMap struct {
	V         int               `json:"v"`
	Guild     string            `json:"guild"`
	Net       string            `json:"net"`
	Chronicle string            `json:"chronicle"`
	Seq       int64             `json:"seq"`
	Complete  bool              `json:"complete"`
	Map       []PersonaMapEntry `json:"map"`
}

var errPersonaMapShape = errors.New("app: persona map failed validation")

// validPersonaMap: every pid and every author at most once, authors within
// an archive of n.
func validPersonaMap(p PersonaMap, guildID string, n int) bool {
	if p.V != personaMapVersion || p.Guild != guildID || !bridgeNets[p.Net] || !hex64Re.MatchString(p.Chronicle) ||
		p.Seq < 1 || p.Seq > maxBridgeSeq || len(p.Map) > maxChronicleAuthors {
		return false
	}
	pids, authors := map[string]bool{}, map[int]bool{}
	for _, e := range p.Map {
		if !pidRe.MatchString(e.Pid) || e.Author < 0 || e.Author >= n || pids[e.Pid] || authors[e.Author] {
			return false
		}
		pids[e.Pid], authors[e.Author] = true, true
	}
	return true
}

func personaMapSetting(guildID string) string { return "mirror.personamap." + guildID }

// PublishPersonaMap sends the bridge's proposal to the guild. Only the
// guild's bridge; only the owner's device acts on it.
func (s *Service) PublishPersonaMap(guildID string, p PersonaMap) error {
	pol := s.bridgePolicy(guildID, p.Net)
	if pol == nil || !bytes.Equal(pol.Bridge, s.PublicKey()) {
		return fmt.Errorf("app: this account is not the guild's bridge")
	}
	m, chronID, ok := s.guildChronicle(guildID)
	if !ok || chronID != p.Chronicle {
		return fmt.Errorf("app: the map is not for this guild's archive")
	}
	p.V, p.Guild = personaMapVersion, guildID
	if !validPersonaMap(p, guildID, len(m.Authors)) {
		return errPersonaMapShape
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	s.mu.RLock()
	g, tracked := s.guilds[guildID]
	s.mu.RUnlock()
	if !tracked {
		return fmt.Errorf("app: not in this guild")
	}
	s.publishMeta(g.GroupID, guildMeta{Type: "persona_map", PersonaMap: raw})
	return nil
}

// applyPersonaMapMeta keeps the bridge's proposal on the owner's device. The
// group authenticates the sender; it is taken only from the bridge in force,
// never relayed, and only by the guild's effective owner.
func (s *Service) applyPersonaMapMeta(guildID, actor string, m guildMeta) {
	if len(m.PersonaMap) == 0 || len(m.PersonaMap) > maxLinkTableBytes || s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return
	}
	var p PersonaMap
	if json.Unmarshal(m.PersonaMap, &p) != nil {
		return
	}
	pol := s.bridgePolicy(guildID, p.Net)
	if pol == nil || fingerprintOfKey(pol.Bridge) != actor {
		return
	}
	man, chronID, ok := s.guildChronicle(guildID)
	if !ok || chronID != p.Chronicle || !validPersonaMap(p, guildID, len(man.Authors)) {
		return
	}
	// The sequence orders one bridge's proposals. A map held from a bridge
	// no longer in force is not held at all (heldPersonaMap), so a former
	// bridge's high number cannot shut out its successor.
	if cur, ok := s.heldPersonaMap(guildID); ok && cur.Chronicle == p.Chronicle && cur.Seq >= p.Seq {
		return
	}
	held, err := json.Marshal(heldMap{By: actor, Map: m.PersonaMap})
	if err != nil {
		return
	}
	if err := s.store.SetSetting(personaMapSetting(guildID), string(held)); err != nil {
		return
	}
	s.scheduleMirrorAdopt(guildID)
	s.emitGuildUpdate()
}

// heldMap is a proposal as the owner's device keeps it: with the account
// that sent it, which the group authenticated.
type heldMap struct {
	By  string          `json:"by"`
	Map json.RawMessage `json:"map"`
}

// heldPersonaMap is the latest proposal this device keeps from the bridge in
// force. One a former bridge sent stands for nothing: it is neither adopted
// nor compared against, whatever the policy names now.
func (s *Service) heldPersonaMap(guildID string) (PersonaMap, bool) {
	raw, err := s.store.GetSetting(personaMapSetting(guildID))
	if err != nil || raw == "" {
		return PersonaMap{}, false
	}
	var h heldMap
	var p PersonaMap
	if json.Unmarshal([]byte(raw), &h) != nil || h.By == "" || json.Unmarshal(h.Map, &p) != nil {
		return PersonaMap{}, false
	}
	pol := s.bridgePolicy(guildID, p.Net)
	if pol == nil || fingerprintOfKey(pol.Bridge) != h.By {
		return PersonaMap{}, false
	}
	return p, true
}

// ---- adoption on the owner's device ----

// hostedBridges: the bridge account this app runs as its child, by guild
// (9.7). Set by the bridge host once the child says who it is.
type hostedBridges struct {
	mu  sync.Mutex
	fpr map[string]string
	// adopt: a pending adoption per guild (scheduleMirrorAdopt).
	adopt map[string]*time.Timer
}

// SetHostedBridge records that this app runs fpr as guildID's bridge.
func (s *Service) SetHostedBridge(guildID, fpr string) {
	h := &s.hosted
	h.mu.Lock()
	if h.fpr == nil {
		h.fpr = map[string]string{}
	}
	h.fpr[guildID] = fpr
	h.mu.Unlock()
	s.scheduleMirrorAdopt(guildID)
}

// bridgeHostedHere: the bridge in force for the guild is this app's child.
func (s *Service) bridgeHostedHere(guildID string) bool {
	pol := s.bridgePolicy(guildID, "discord")
	if pol == nil {
		return false
	}
	h := &s.hosted
	h.mu.Lock()
	defer h.mu.Unlock()
	f := h.fpr[guildID]
	return f != "" && f == fingerprintOfKey(pol.Bridge)
}

// scheduleMirrorAdopt folds new personas into the table as mirror authors
// soon, on the owner's device with the bridge hosted here. The bridge's map
// of archive authors waits for the owner's Apply from every bridge, the
// hosted one included (MIGRATION-DISCORD 4.2): once a client has taken a
// match it is kept for good, so the owner takes it, not the bridge.
func (s *Service) scheduleMirrorAdopt(guildID string) {
	if s.effectiveOwner(guildID) != s.id.Fingerprint() || !s.bridgeHostedHere(guildID) {
		return
	}
	h := &s.hosted
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.adopt == nil {
		h.adopt = map[string]*time.Timer{}
	}
	if t := h.adopt[guildID]; t != nil {
		t.Reset(mirrorAdoptDelay)
		return
	}
	h.adopt[guildID] = time.AfterFunc(mirrorAdoptDelay, func() {
		h.mu.Lock()
		delete(h.adopt, guildID)
		h.mu.Unlock()
		if _, err := s.adoptMirrorAuthors(guildID, false); err != nil {
			log.Printf("mirror authors: %v", err)
		}
	})
}

// MirrorAuthorsView is what Migration → Mirrored authors shows the owner.
type MirrorAuthorsView struct {
	// Hosted: the bridge runs here. Its new authors are added without
	// asking; its matches wait for Apply, as a remote bridge's do.
	Hosted bool `json:"hosted"`
	// Proposal: the bridge has sent a map; Complete, every author tried.
	Proposal bool `json:"proposal"`
	Complete bool `json:"complete"`
	// Matched: archive authors the table maps a persona to now. Pending:
	// what Apply would change.
	Matched       int `json:"matched"`
	MirrorAuthors int `json:"mirrorAuthors"`
	Pending       int `json:"pending"`
	// Changes names what Apply would do, one line each, so the owner is
	// not asked to sign "3 changes" blind. At most maxNamedChanges; Pending
	// is the whole count.
	Changes []MirrorChange `json:"changes,omitempty"`
}

// MirrorChange is one change the mirror proposes. Kind: "match" (an
// archive author is matched to a Discord account, or matched anew),
// "unmatch" (a match the proposal no longer has) or "new" (someone who
// joined Discord after the export, added as an author of their own).
// Author is the archive's name for the author, Name the account's name on
// Discord as the bridge published it; either may be empty when unknown.
type MirrorChange struct {
	Kind   string `json:"kind"`
	Author string `json:"author,omitempty"`
	Name   string `json:"name,omitempty"`
}

const maxNamedChanges = 50

// MirrorAuthors is the owner's view of the correspondence.
func (s *Service) MirrorAuthors(guildID string) (MirrorAuthorsView, error) {
	if err := s.requireOwner(guildID); err != nil {
		return MirrorAuthorsView{}, err
	}
	out := MirrorAuthorsView{Hosted: s.bridgeHostedHere(guildID)}
	p, ok := s.heldPersonaMap(guildID)
	out.Proposal, out.Complete = ok, ok && p.Complete
	v := s.guildLinkView(guildID)
	if v.HasTable {
		out.Matched, out.MirrorAuthors = len(v.Table.Personas), len(v.Table.MirrorAuthors)
	}
	_, n := s.mirrorAdoption(guildID, v, true)
	out.Pending = n
	if n > 0 {
		out.Changes = s.mirrorChangeList(guildID, v)
	}
	s.ensureLinkIDs(guildID)
	return out, nil
}

// mirrorChangeList names the changes mirrorAdoption counts with its map,
// in the same order: matches, then matches dropped, then new authors.
func (s *Service) mirrorChangeList(guildID string, v linkView) []MirrorChange {
	p, ok := s.heldPersonaMap(guildID)
	m, chronID, hasArchive := s.guildChronicle(guildID)
	if !ok || !hasArchive || p.Chronicle != chronID {
		return nil
	}
	pol := s.bridgePolicy(guildID, p.Net)
	if pol == nil {
		return nil
	}
	var cur linkTable
	if v.HasTable && v.Table.Chronicle == chronID {
		cur = v.Table
	}
	// The bridge's personas by pid, for their names.
	names := map[string]string{}
	if rows, err := s.store.BridgePersonas(guildID, maxPersonas); err == nil {
		for _, r := range rows {
			if r.Net != p.Net || !bytes.Equal(r.Signer, pol.Bridge) {
				continue
			}
			if per, by, err := decodePersona(guildID, r.Raw); err == nil && bytes.Equal(by, pol.Bridge) {
				names[r.PID] = chronimport.SanitizeName(per.Name)
			}
		}
	}
	author := func(i int) string {
		if i >= 0 && i < len(m.Authors) {
			return m.Authors[i].Name
		}
		return ""
	}
	var out []MirrorChange
	add := func(c MirrorChange) {
		if len(out) < maxNamedChanges {
			out = append(out, c)
		}
	}
	have := map[string]int{}
	for _, e := range cur.Personas {
		have[e.Pid] = e.Author
	}
	inMap := map[string]bool{}
	for _, e := range p.Map {
		inMap[e.Pid] = true
		if a, ok := have[e.Pid]; !ok || a != e.Author {
			add(MirrorChange{Kind: "match", Author: author(e.Author), Name: names[e.Pid]})
		}
	}
	for _, e := range cur.Personas {
		if !inMap[e.Pid] {
			add(MirrorChange{Kind: "unmatch", Author: author(e.Author), Name: names[e.Pid]})
		}
	}
	if p.Complete {
		known := map[string]bool{}
		for _, a := range cur.MirrorAuthors {
			known[a.Pid] = true
		}
		rows, err := s.store.BridgePersonas(guildID, maxPersonas)
		if err == nil {
			n := 0
			for _, r := range rows {
				if r.Net != p.Net || !bytes.Equal(r.Signer, pol.Bridge) || inMap[r.PID] || known[r.PID] {
					continue
				}
				per, by, err := decodePersona(guildID, r.Raw)
				if err != nil || !bytes.Equal(by, pol.Bridge) || per.Gone {
					continue
				}
				name := chronimport.SanitizeName(per.Name)
				if !validMirrorName(name) || len(cur.MirrorAuthors)+n >= maxMirrorAuthors {
					continue
				}
				known[r.PID] = true
				n++
				add(MirrorChange{Kind: "new", Name: name})
			}
		}
	}
	return out
}

// MirrorAuthorsApply is the owner's Apply for the bridge's proposal.
func (s *Service) MirrorAuthorsApply(guildID string) (int, error) {
	if err := s.requireOwner(guildID); err != nil {
		return 0, err
	}
	return s.adoptMirrorAuthors(guildID, true)
}

// mirrorAdoption works out the table's next personas and mirror authors from
// the held proposal and the personas the guild holds, and how many changes
// that is. ok false: nothing to adopt. withMap false leaves the table's map
// of archive authors as it is and counts only new mirror authors.
func (s *Service) mirrorAdoption(guildID string, v linkView, withMap bool) (next func(*linkTable, int), changes int) {
	p, ok := s.heldPersonaMap(guildID)
	_, chronID, hasArchive := s.guildChronicle(guildID)
	if !ok || !hasArchive || p.Chronicle != chronID {
		return nil, 0
	}
	pol := s.bridgePolicy(guildID, p.Net)
	if pol == nil {
		return nil, 0
	}
	var cur linkTable
	if v.HasTable && v.Table.Chronicle == chronID {
		cur = v.Table
	}
	have := map[string]int{}
	for _, e := range cur.Personas {
		have[e.Pid] = e.Author
	}
	if withMap {
		for _, e := range p.Map {
			if a, ok := have[e.Pid]; !ok || a != e.Author {
				changes++
			}
		}
		// Every match the proposal no longer has, by pid: the same lines
		// mirrorChangeList names, so the count and the list agree.
		inMap := make(map[string]bool, len(p.Map))
		for _, e := range p.Map {
			inMap[e.Pid] = true
		}
		for _, e := range cur.Personas {
			if !inMap[e.Pid] {
				changes++
			}
		}
	}
	var adds []mirrorAuthor
	if p.Complete {
		inMap := map[string]bool{}
		for _, e := range p.Map {
			inMap[e.Pid] = true
		}
		known := map[string]bool{}
		for _, a := range cur.MirrorAuthors {
			known[a.Pid] = true
		}
		rows, err := s.store.BridgePersonas(guildID, maxPersonas)
		if err == nil {
			for _, r := range rows {
				if r.Net != p.Net || !bytes.Equal(r.Signer, pol.Bridge) || inMap[r.PID] || known[r.PID] {
					continue
				}
				per, by, err := decodePersona(guildID, r.Raw)
				if err != nil || !bytes.Equal(by, pol.Bridge) || per.Gone {
					continue
				}
				name := chronimport.SanitizeName(per.Name)
				if !validMirrorName(name) {
					continue
				}
				if len(cur.MirrorAuthors)+len(adds) >= maxMirrorAuthors {
					break
				}
				known[r.PID] = true
				adds = append(adds, mirrorAuthor{Pid: r.PID, Name: name})
			}
		}
	}
	changes += len(adds)
	if changes == 0 {
		return nil, 0
	}
	mapped := make([]linkPersona, 0, len(p.Map))
	for _, e := range p.Map {
		mapped = append(mapped, linkPersona{Pid: e.Pid, Author: e.Author})
	}
	return func(t *linkTable, _ int) {
		if withMap {
			t.Personas = mapped
		}
		// Append only: an author index keeps naming the same person.
		known := map[string]bool{}
		for _, a := range t.MirrorAuthors {
			known[a.Pid] = true
		}
		t.MirrorAuthors = slices.Clip(t.MirrorAuthors)
		for _, a := range adds {
			if !known[a.Pid] && len(t.MirrorAuthors) < maxMirrorAuthors {
				t.MirrorAuthors = append(t.MirrorAuthors, a)
			}
		}
	}, changes
}

// adoptMirrorAuthors signs the next table edition with the correspondence:
// the map too only on the owner's Apply.
func (s *Service) adoptMirrorAuthors(guildID string, withMap bool) (int, error) {
	apply, n := s.mirrorAdoption(guildID, s.guildLinkView(guildID), withMap)
	if apply == nil {
		return 0, nil
	}
	err := s.publishNextTable(guildID, func(t *linkTable, m chronicleManifest) error {
		apply(t, len(m.Authors))
		return nil
	})
	return n, err
}

// ArchiveSample is one archived message: its Discord channel and id.
type ArchiveSample struct {
	Channel string `json:"channel"`
	ID      string `json:"id"`
}

// ArchiveAuthorSamples is, for the guild's archive, up to per messages of
// each author, newest first, with rows the source marked bot or webhook left
// out: what the bridge asks Discord about (DISCORD-BRIDGE 15.2). per 0
// answers with the archive's id and author count only.
func (s *Service) ArchiveAuthorSamples(guildID string, per int) (string, int, map[int][]ArchiveSample, error) {
	m, chronID, ok := s.guildChronicle(guildID)
	if !ok {
		return "", 0, nil, nil
	}
	n := len(m.Authors)
	if per <= 0 {
		return chronID, n, nil, nil
	}
	refs := append([]chronicleChunkRef(nil), m.Chunks...)
	slices.SortFunc(refs, func(a, b chronicleChunkRef) int {
		switch {
		case a.LastNano > b.LastNano:
			return -1
		case a.LastNano < b.LastNano:
			return 1
		}
		return 0
	})
	out := map[int][]ArchiveSample{}
	full := 0
	for _, ref := range refs {
		if full == n || !snowflakeIDRe.MatchString(ref.Channel) {
			continue
		}
		ct, err := s.chronicleChunk(guildID, ref.ID, true)
		if err != nil {
			continue
		}
		msgs, err := openChronicleChunk(ct, ref.Keys)
		if err != nil {
			continue
		}
		for i := len(msgs) - 1; i >= 0; i-- {
			msg := msgs[i]
			if msg.Bot || msg.Author < 0 || msg.Author >= n || !snowflakeIDRe.MatchString(msg.ID) || len(out[msg.Author]) >= per {
				continue
			}
			out[msg.Author] = append(out[msg.Author], ArchiveSample{Channel: ref.Channel, ID: msg.ID})
			if len(out[msg.Author]) == per {
				full++
			}
		}
	}
	return chronID, n, out, nil
}

// snowflakeIDRe is a Discord id: only these are asked about.
var snowflakeIDRe = regexp.MustCompile(`^[0-9]{17,20}$`)
