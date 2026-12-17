package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/identity"
)

// The register (docs/MIGRATION-DISCORD.md 2.18; the design's 4.6).
//
// The owner keeps, inside his signed link table, which names a member may
// ask for. A name's base is open (a seated member may ask), held (nobody may
// ask; the owner gives it out) or retired (nobody, ever). A guild default,
// mode, says what a name with no entry is: ask (open) or handed (held).
//
//	"custody": { "mode": "ask",
//	  "entries": [ { "pid": "…", "base": "held", "kind": "bot", "since": 1797120000 } ] }
//
// Every rule here is a refusal over state every member holds:
//
//   - a consent on a name that is not open is not stored, by any client that
//     knows the register, and the owner's client never confirms one;
//   - an entry that is malformed, or a pid named twice, reads as held; a
//     register that cannot be read, or is over its caps, holds every name;
//   - holding a name does not touch a link already made: only the member's
//     own withdrawal or the owner's Unlink ends a link.
//
// A build before this one carries the field under the owner's signature and
// stores a request on a held name; the owner's device declines it in its
// next edition. Every change of the register the owner's device makes is
// written to the moderation log as an audit-only line (persona_hold,
// persona_open, persona_mode), and every client compares the two.

const (
	custodyAsk    = "ask"
	custodyHanded = "handed"

	baseOpen    = "open"
	baseHeld    = "held"
	baseRetired = "retired"

	custodyKindBot      = "bot"
	custodyKindClosed   = "closed"
	custodyKindMemorial = "memorial"

	maxCustodyEntries = 2048
	maxCustodyOffers  = 64
	maxCustodyRoles   = 16

	opPersonaHold  = "persona_hold"
	opPersonaOpen  = "persona_open"
	opPersonaOffer = "persona_offer"
	opPersonaMode  = "persona_mode"
)

var errClaimHeld = errors.New("app: the guild's owner is holding this name back, so nobody can ask for it")

// errNoEdition is an edit with nothing to change: no edition is signed.
var errNoEdition = errors.New("app: nothing to change")

// linkCustody is the register as it is written.
type linkCustody struct {
	Mode    string         `json:"mode"`
	Entries []custodyEntry `json:"entries"`
}

// custodyEntry is one name's explicit state. Offer, Roles and Keeps belong
// to later parts of the design (offers, roles, retirement); this build
// carries them as they are and reads an offer in force as closed to
// everyone, which is safe until offers can be opened.
type custodyEntry struct {
	Pid   string          `json:"pid"`
	Base  string          `json:"base"`
	Kind  string          `json:"kind,omitempty"`
	Since int64           `json:"since,omitempty"`
	Roles []string        `json:"roles,omitempty"`
	Offer json.RawMessage `json:"offer,omitempty"`
	Keeps string          `json:"keeps,omitempty"`
}

func (e custodyEntry) hasOffer() bool {
	return len(e.Offer) > 0 && string(e.Offer) != "null"
}

var custodyRoleRe = regexp.MustCompile(`^[0-9A-Za-z_-]{1,64}$`)

// custodyEntryOK is the shape of one entry; kind comes from a fixed list, so
// the owner can publish no free text about a person.
func custodyEntryOK(e custodyEntry) bool {
	if !pidRe.MatchString(e.Pid) || e.Since < 0 || len(e.Roles) > maxCustodyRoles {
		return false
	}
	switch e.Base {
	case baseOpen:
		if e.Kind != "" {
			return false
		}
	case baseHeld:
		if e.Kind != "" && e.Kind != custodyKindBot {
			return false
		}
	case baseRetired:
		if e.Kind != custodyKindClosed && e.Kind != custodyKindMemorial {
			return false
		}
	default:
		return false
	}
	if e.Keeps != "" && !fprRe.MatchString(e.Keeps) {
		return false
	}
	for _, r := range e.Roles {
		if !custodyRoleRe.MatchString(r) {
			return false
		}
	}
	if e.hasOffer() && !json.Valid(e.Offer) {
		return false
	}
	return true
}

// custodyReg is the register as a client reads it.
type custodyReg struct {
	// Has: the table carries a register. Without one every name follows
	// mode ask, which is how every guild behaved before it.
	Has  bool
	Mode string
	// Bad: the register cannot be read or is over its caps, and every name
	// reads as held.
	Bad   bool
	ByPid map[string]custodyEntry
	// Void is every pid named twice or by a malformed entry: held.
	Void map[string]bool
}

func parseCustody(raw json.RawMessage) custodyReg {
	r := custodyReg{Mode: custodyAsk}
	if len(raw) == 0 || string(raw) == "null" {
		return r
	}
	r.Has = true
	var c linkCustody
	if err := json.Unmarshal(raw, &c); err != nil {
		r.Bad, r.Mode = true, custodyHanded
		return r
	}
	switch c.Mode {
	case custodyAsk, "":
		r.Mode = custodyAsk
	case custodyHanded:
		r.Mode = custodyHanded
	default:
		// A mode this build does not know closes every name it does not
		// name: the safe direction.
		r.Mode = custodyHanded
	}
	if len(c.Entries) > maxCustodyEntries {
		r.Bad = true
		return r
	}
	count := map[string]int{}
	for _, e := range c.Entries {
		if pidRe.MatchString(e.Pid) {
			count[e.Pid]++
		}
	}
	r.ByPid, r.Void = map[string]custodyEntry{}, map[string]bool{}
	offers := 0
	for _, e := range c.Entries {
		if !pidRe.MatchString(e.Pid) {
			continue
		}
		if count[e.Pid] > 1 || !custodyEntryOK(e) {
			r.Void[e.Pid] = true
			continue
		}
		r.ByPid[e.Pid] = e
		if e.hasOffer() {
			offers++
		}
	}
	if offers > maxCustodyOffers {
		r.Bad = true
	}
	return r
}

// base is a pid's state: its base and kind, and whether an entry names it.
// A persona with no pid follows the mode.
func (r custodyReg) base(pid string) (base, kind string, explicit bool) {
	if r.Bad {
		return baseHeld, "", false
	}
	if pid != "" {
		if r.Void[pid] {
			return baseHeld, "", true
		}
		if e, ok := r.ByPid[pid]; ok {
			return e.Base, e.Kind, true
		}
	}
	if r.Mode == custodyHanded {
		return baseHeld, "", false
	}
	return baseOpen, "", false
}

// closed: nobody may ask for pid. An offer in force closes it to everyone
// until this build can tell its addressee.
func (r custodyReg) closed(pid string) bool {
	if b, _, _ := r.base(pid); b != baseOpen {
		return true
	}
	if e, ok := r.ByPid[pid]; ok && e.hasOffer() {
		return true
	}
	return false
}

// custodyDoc is the register to edit: the valid entries as they are, every
// voided pid as an explicit held entry, so an edit never opens a name the
// register held.
func custodyDoc(raw json.RawMessage) linkCustody {
	r := parseCustody(raw)
	doc := linkCustody{Mode: r.Mode, Entries: []custodyEntry{}}
	if r.Bad {
		doc.Mode = custodyHanded
	}
	var c linkCustody
	_ = json.Unmarshal(raw, &c)
	seen := map[string]bool{}
	offers := 0
	for _, e := range c.Entries {
		if len(doc.Entries) >= maxCustodyEntries {
			break
		}
		if !pidRe.MatchString(e.Pid) || seen[e.Pid] {
			continue
		}
		seen[e.Pid] = true
		ok, valid := r.ByPid[e.Pid]
		if r.Void[e.Pid] || !valid || (ok.hasOffer() && offers >= maxCustodyOffers) {
			doc.Entries = append(doc.Entries, custodyEntry{Pid: e.Pid, Base: baseHeld})
			continue
		}
		if ok.hasOffer() {
			offers++
		}
		doc.Entries = append(doc.Entries, ok)
	}
	return doc
}

func (d *linkCustody) find(pid string) int {
	for i := range d.Entries {
		if d.Entries[i].Pid == pid {
			return i
		}
	}
	return -1
}

// baseOf is pid's base in the document.
func (d *linkCustody) baseOf(pid string) (string, string) {
	if i := d.find(pid); i >= 0 {
		return d.Entries[i].Base, d.Entries[i].Kind
	}
	if d.Mode == custodyHanded {
		return baseHeld, ""
	}
	return baseOpen, ""
}

// set gives pid an explicit base. Explicit entries stay explicit: a name the
// owner held or released keeps that state when he changes the mode.
func (d *linkCustody) set(pid, base, kind string, since int64) error {
	if i := d.find(pid); i >= 0 {
		e := &d.Entries[i]
		if e.Base == baseRetired {
			return fmt.Errorf("app: that name is closed for good")
		}
		e.Base, e.Kind, e.Since = base, kind, since
		return nil
	}
	if len(d.Entries) >= maxCustodyEntries {
		return fmt.Errorf("app: the register already names %d names, the most it holds", maxCustodyEntries)
	}
	d.Entries = append(d.Entries, custodyEntry{Pid: pid, Base: base, Kind: kind, Since: since})
	return nil
}

func (d linkCustody) raw() json.RawMessage {
	if d.Entries == nil {
		d.Entries = []custodyEntry{}
	}
	b, _ := json.Marshal(d)
	return b
}

// ---- reading: the consent check against base ----

// custodyClosed is whether a consent by fpr on the persona with pid (at
// author in the view's archive, or -1) is refused by the register. The
// owner's own consent is not a request to anyone, and the holder of a link
// signing again for it (Let everyone check this link) is not a new request:
// holding a name does not void a link.
func (s *Service) custodyClosed(guildID string, v linkView, author int, pid, fpr string) bool {
	if !v.HasTable || !v.Reg.closed(pid) {
		return false
	}
	if fpr != "" && fpr == s.effectiveOwner(guildID) {
		return false
	}
	if author >= 0 {
		if l, ok := v.Links[author]; ok && l.KeyFpr == fpr {
			return false
		}
	}
	return true
}

// claimPersona is the current archive's author and pid a claim names, as far
// as the view can tell: by its pid where it has one, else by its index when
// it was made against the archive the table names.
func claimPersona(v linkView, c linkClaim) (int, string) {
	if c.Pid != "" {
		return v.pidAuthor(c.Pid), c.Pid
	}
	if v.HasTable && c.Chronicle == v.Table.Chronicle {
		return c.Author, v.pid(c.Author)
	}
	return -1, ""
}

// ---- the owner's device: requests on closed names ----

type custodyState struct {
	mu     sync.Mutex
	strays map[string]map[string]linkDecline
	busy   map[string]bool
	// seen is when each disagreement between the register and the log was
	// first seen, so one that a sync is about to settle is not reported.
	seen map[string]map[string]int64
	// jobs is which background job runs for which guild, so an ingest
	// starts at most one, and one more after it when asked meanwhile.
	jobs map[string]int
	// ensured is the state ensureCustody last found needing nothing.
	ensured map[string]string
}

// authorMapToken changes when the owner's author map does.
func (s *Service) authorMapToken(guildID string) string {
	raw, ok, err := s.store.LinkAuthorMap(guildID)
	if err != nil || !ok {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// kickCustodyJob runs job for guildID in the background, once at a time:
// asked while it runs, it runs once more after. The ingest that asks may
// hold the lock editions are made under.
func (s *Service) kickCustodyJob(guildID, name string, job func(string)) {
	cs := &s.custody
	k := name + "|" + guildID
	cs.mu.Lock()
	if cs.jobs == nil {
		cs.jobs = map[string]int{}
	}
	cs.jobs[k]++
	start := cs.jobs[k] == 1
	cs.mu.Unlock()
	if !start {
		return
	}
	go func() {
		for {
			job(guildID)
			cs.mu.Lock()
			if cs.jobs[k] > 1 {
				cs.jobs[k] = 1
				cs.mu.Unlock()
				continue
			}
			delete(cs.jobs, k)
			cs.mu.Unlock()
			return
		}
	}()
}

// noteStray queues a request on a closed name for decline, on the owner's
// device: a build that does not know the register stores it and shows its
// member waiting, and only an edition ends that.
func (s *Service) noteStray(guildID string, c linkClaim) {
	if s.id == nil || s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return
	}
	fpr := identity.FingerprintOf(c.Key)
	d := linkDecline{Member: fpr, ID: c.ID, At: c.At}
	cs := &s.custody
	cs.mu.Lock()
	if cs.strays == nil {
		cs.strays, cs.busy = map[string]map[string]linkDecline{}, map[string]bool{}
	}
	if cs.strays[guildID] == nil {
		cs.strays[guildID] = map[string]linkDecline{}
	}
	if _, had := cs.strays[guildID][d.key()]; had {
		cs.mu.Unlock()
		return
	}
	cs.strays[guildID][d.key()] = d
	start := !cs.busy[guildID]
	cs.busy[guildID] = true
	cs.mu.Unlock()
	if start {
		// Outside the ingest that found it, which may hold the lock editions
		// are made under.
		go s.flushStrays(guildID)
	}
}

func (s *Service) flushStrays(guildID string) {
	cs := &s.custody
	for {
		cs.mu.Lock()
		batch := cs.strays[guildID]
		delete(cs.strays, guildID)
		if len(batch) == 0 {
			cs.busy[guildID] = false
			cs.mu.Unlock()
			return
		}
		cs.mu.Unlock()
		if err := s.declineStrays(guildID, batch); err != nil && !errors.Is(err, errNoEdition) {
			log.Printf("link table: declining requests on held names: %v", err)
		}
	}
}

// declineStrays puts the queued requests on the declined list in one
// edition, as long as the list has room: a full list leaves them waiting
// to expire, as it does for the owner's own declines.
func (s *Service) declineStrays(guildID string, batch map[string]linkDecline) error {
	if s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return nil
	}
	// Nothing to sign when every one is declined already or the list is
	// full of declines still fresh: asked again on every read of the
	// pending set, that must cost no edition.
	now := time.Now().Unix()
	v := s.guildLinkView(guildID)
	fresh, todo := 0, 0
	for _, d := range v.Table.Declined {
		if claimFresh(d.At, now) {
			fresh++
		}
	}
	for k, d := range batch {
		if !v.Declined[k] && claimFresh(d.At, now) {
			todo++
		}
	}
	if todo == 0 || fresh >= maxLinkDeclined {
		return errNoEdition
	}
	return s.publishNextTable(guildID, func(t *linkTable, _ chronicleManifest) error {
		pruneDeclined(t, now)
		have := map[string]bool{}
		for _, d := range t.Declined {
			have[d.key()] = true
		}
		keys := make([]string, 0, len(batch))
		for k := range batch {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		added := 0
		for _, k := range keys {
			d := batch[k]
			if have[k] || !claimFresh(d.At, now) || len(t.Declined) >= maxLinkDeclined {
				continue
			}
			t.Declined = append(t.Declined, d)
			added++
		}
		if added == 0 {
			return errNoEdition
		}
		return nil
	})
}

// pruneDeclined drops declines whose claims have expired.
func pruneDeclined(t *linkTable, now int64) {
	kept := t.Declined[:0]
	for _, x := range t.Declined {
		if claimFresh(x.At, now) {
			kept = append(kept, x)
		}
	}
	t.Declined = kept
}

// declineOn adds to t's declined list every pending request on the given
// authors that the register would now refuse, but the owner's own and a
// holder's re-consent. Requests the full list has no room for stay pending
// until they expire.
func (s *Service) declineOn(guildID string, t *linkTable, pend []pendingClaim, authors map[int]bool, owner string, holders map[int]string) {
	now := time.Now().Unix()
	pruneDeclined(t, now)
	have := map[string]bool{}
	for _, d := range t.Declined {
		have[d.key()] = true
	}
	for _, p := range pend {
		if !authors[p.Claim.Author] {
			continue
		}
		fpr := identity.FingerprintOf(p.Claim.Key)
		if fpr == owner || holders[p.Claim.Author] == fpr {
			continue
		}
		d := linkDecline{Member: fpr, ID: p.Claim.ID, At: p.Claim.At}
		if have[d.key()] || len(t.Declined) >= maxLinkDeclined {
			continue
		}
		have[d.key()] = true
		t.Declined = append(t.Declined, d)
	}
}

// ---- the owner's acts ----

type personaAct struct {
	Pid, Name string
}

// ChronicleCustodyHold holds back the named authors: nobody may ask for
// them, and requests waiting on them are declined in the same edition. A
// link already made stays.
func (s *Service) ChronicleCustodyHold(guildID string, authors []int) error {
	return s.custodySetBase(guildID, authors, baseHeld)
}

// ChronicleCustodyRelease opens the named authors to requests again.
func (s *Service) ChronicleCustodyRelease(guildID string, authors []int) error {
	return s.custodySetBase(guildID, authors, baseOpen)
}

func (s *Service) custodySetBase(guildID string, authors []int, base string) error {
	if err := s.requireOwner(guildID); err != nil {
		return err
	}
	if len(authors) == 0 {
		return fmt.Errorf("app: choose a name")
	}
	if len(authors) > maxChronicleAuthors+maxMirrorAuthors {
		return fmt.Errorf("app: too many names at once")
	}
	s.ensureLinkIDs(guildID)
	pend := s.pendingClaims(guildID)
	v := s.guildLinkView(guildID)
	holders := map[int]string{}
	for a, l := range v.Links {
		holders[a] = l.KeyFpr
	}
	owner := s.id.Fingerprint()
	var acts []personaAct
	err := s.publishNextTable(guildID, func(t *linkTable, m chronicleManifest) error {
		pids := t.pidIndex(len(m.Authors) - len(t.MirrorAuthors))
		doc := custodyDoc(t.Custody)
		touched := map[int]bool{}
		now := time.Now().Unix()
		for _, a := range authors {
			if a < 0 || a >= len(m.Authors) {
				return fmt.Errorf("app: no such name")
			}
			pid := pids[a]
			if pid == "" {
				return fmt.Errorf("app: %s has no id yet, so it cannot be held back or released. Locate the export this archive was made from first", m.Authors[a].Name)
			}
			cur, kind := doc.baseOf(pid)
			if cur == baseRetired {
				return fmt.Errorf("app: %s is closed for good", m.Authors[a].Name)
			}
			if doc.find(pid) >= 0 && cur == base {
				continue
			}
			// A name that follows the mode is written down either way, so a
			// later change of mode does not move it; and logged, so the
			// register and the log agree.
			k := ""
			if base == baseHeld && cur == baseHeld {
				k = kind
			}
			if err := doc.set(pid, base, k, now); err != nil {
				return err
			}
			acts = append(acts, personaAct{pid, m.Authors[a].Name})
			touched[a] = true
		}
		if len(acts) == 0 {
			return errNoEdition
		}
		if base == baseHeld {
			s.declineOn(guildID, t, pend, touched, owner, holders)
		}
		t.Custody = doc.raw()
		return nil
	})
	if errors.Is(err, errNoEdition) {
		return nil
	}
	if err != nil {
		return err
	}
	typ := opPersonaOpen
	if base == baseHeld {
		typ = opPersonaHold
	}
	for _, a := range acts {
		s.logPersonaOp(guildID, typ, a.Pid, a.Name)
	}
	return nil
}

// ChronicleCustodyMode sets what a name nobody has held back or released
// is: "ask" (members may ask) or "handed" (the owner hands names out). Going
// to handed declines the requests waiting on names it closes.
func (s *Service) ChronicleCustodyMode(guildID, mode string) error {
	if err := s.requireOwner(guildID); err != nil {
		return err
	}
	if mode != custodyAsk && mode != custodyHanded {
		return fmt.Errorf("app: the mode is ask or handed")
	}
	s.ensureLinkIDs(guildID)
	pend := s.pendingClaims(guildID)
	v := s.guildLinkView(guildID)
	holders := map[int]string{}
	for a, l := range v.Links {
		holders[a] = l.KeyFpr
	}
	err := s.publishNextTable(guildID, func(t *linkTable, m chronicleManifest) error {
		doc := custodyDoc(t.Custody)
		if t.Custody != nil && doc.Mode == mode {
			return errNoEdition
		}
		doc.Mode = mode
		if mode == custodyHanded {
			pids := t.pidIndex(len(m.Authors) - len(t.MirrorAuthors))
			closing := map[int]bool{}
			for a := range m.Authors {
				if b, _ := doc.baseOf(pids[a]); b != baseOpen {
					closing[a] = true
				}
			}
			s.declineOn(guildID, t, pend, closing, s.id.Fingerprint(), holders)
		}
		t.Custody = doc.raw()
		return nil
	})
	if errors.Is(err, errNoEdition) {
		return nil
	}
	if err != nil {
		return err
	}
	_ = s.issueGovOp(guildID, govOp{Type: opPersonaMode, Name: mode})
	return nil
}

// logPersonaOp writes one change of the register to the moderation log: the
// pid in RoleID, the name in Name, fields every build already relays.
func (s *Service) logPersonaOp(guildID, typ, pid, name string) {
	if pid == "" || name == "" {
		return
	}
	_ = s.issueGovOp(guildID, govOp{Type: typ, RoleID: pid, Name: name})
}

// ---- defaults: bots and deleted accounts are held ----

// deletedUserRe is the name Discord gives an account its holder deleted.
var deletedUserRe = regexp.MustCompile(`^Deleted User(?: #?[0-9a-fA-F]{4,8})?$`)

// custodyDefaults gives the register, on the owner's device, to an edition
// that has none, and holds every name the author map or the mirror marks as
// a bot, and every deleted account, that the register does not name yet. It
// returns what it held, for the log.
func (s *Service) custodyDefaults(guildID string, next *linkTable, arch, m chronicleManifest) []personaAct {
	doc := custodyDoc(next.Custody)
	n := len(arch.Authors)
	if len(m.Authors) < n {
		return nil
	}
	pids := next.pidIndex(n)
	amap, _ := s.loadAuthorMap(guildID)
	if amap != nil && amap.Chronicle != next.Chronicle {
		amap = nil
	}
	_, byPid := next.mirrorIndex(n)
	aliases := pidsByAuthor(byPid)
	var acts []personaAct
	now := time.Now().Unix()
	authors := make([]int, 0, len(pids))
	for a := range pids {
		authors = append(authors, a)
	}
	sort.Ints(authors)
	for _, a := range authors {
		pid := pids[a]
		if a >= len(m.Authors) || doc.find(pid) >= 0 {
			continue
		}
		bot, deleted := false, false
		if e, ok := amap.author(a); ok && a < n && e.Bot {
			bot = true
		}
		if !bot && len(aliases[a]) > 0 && s.botPersonaAuthor(guildID, aliases, a) {
			bot = true
		}
		if deletedUserRe.MatchString(strings.TrimSpace(m.Authors[a].Name)) {
			deleted = true
		}
		if !bot && !deleted {
			continue
		}
		kind := ""
		if bot {
			kind = custodyKindBot
		}
		if doc.set(pid, baseHeld, kind, now) != nil {
			break
		}
		acts = append(acts, personaAct{pid, m.Authors[a].Name})
	}
	next.Custody = doc.raw()
	return acts
}

// ensureCustody publishes an edition when this device is the owner's and
// the register is missing a hold it would make by default.
func (s *Service) ensureCustody(guildID string) {
	if s.id == nil || s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return
	}
	m, chronID, ok := s.guildChronicle(guildID)
	if !ok {
		return
	}
	v := s.guildLinkView(guildID)
	if v.HasTable && v.Table.Chronicle != chronID {
		return // the carry to a new archive is the import's
	}
	// Asked once per edition, author map and persona generation: People
	// asks on every open.
	key := v.TableID + "|" + s.authorMapToken(guildID) + "|" + s.linkBotToken(guildID)
	cs := &s.custody
	cs.mu.Lock()
	done := cs.ensured[guildID] == key
	cs.mu.Unlock()
	if done {
		return
	}
	if v.HasTable {
		trial := v.Table
		trial.Custody = append(json.RawMessage(nil), v.Table.Custody...)
		lm, _, _ := s.linkChronicle(guildID)
		if acts := s.custodyDefaults(guildID, &trial, m, lm); len(acts) == 0 && v.Reg.Has {
			cs.mu.Lock()
			if cs.ensured == nil {
				cs.ensured = map[string]string{}
			}
			cs.ensured[guildID] = key
			cs.mu.Unlock()
			return
		}
	}
	if err := s.publishNextTable(guildID, func(*linkTable, chronicleManifest) error { return nil }); err != nil {
		log.Printf("link table register: %v", err)
	}
}

// ---- the ban that holds ----

// custodyAfterBan runs on the owner's device when a ban arrives: every link
// of a banned account leaves the table, and its name is held, in one
// edition. A member or moderator may ban; only the owner's device signs.
func (s *Service) custodyAfterBan(guildID string) {
	if s.id == nil || s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return
	}
	v := s.guildLinkView(guildID)
	if !v.HasTable {
		return
	}
	any := false
	for _, e := range v.Table.Links {
		if len(e.Key) == 32 && s.isBanned(guildID, identity.FingerprintOf(e.Key)) {
			any = true
			break
		}
	}
	if !any {
		return
	}
	type gone struct{ fpr, pid, name string }
	var dropped []gone
	var held []personaAct
	err := s.publishNextTable(guildID, func(t *linkTable, m chronicleManifest) error {
		pids := t.pidIndex(len(m.Authors) - len(t.MirrorAuthors))
		doc := custodyDoc(t.Custody)
		kept := t.Links[:0]
		now := time.Now().Unix()
		for _, e := range t.Links {
			if len(e.Key) != 32 || !s.isBanned(guildID, identity.FingerprintOf(e.Key)) {
				kept = append(kept, e)
				continue
			}
			name := ""
			if e.Author >= 0 && e.Author < len(m.Authors) {
				name = m.Authors[e.Author].Name
			}
			pid := pids[e.Author]
			dropped = append(dropped, gone{identity.FingerprintOf(e.Key), pid, name})
			if pid != "" {
				if b, _ := doc.baseOf(pid); b != baseRetired && (b != baseHeld || doc.find(pid) < 0) {
					if doc.set(pid, baseHeld, "", now) == nil {
						held = append(held, personaAct{pid, name})
					}
				}
			}
		}
		if len(dropped) == 0 {
			return errNoEdition
		}
		t.Links = kept
		t.Custody = doc.raw()
		return nil
	})
	if err != nil {
		if !errors.Is(err, errNoEdition) {
			log.Printf("link table: after a ban: %v", err)
		}
		return
	}
	for _, d := range dropped {
		s.logLinkOpPid(guildID, "link_remove", d.fpr, d.name, d.pid)
	}
	for _, h := range held {
		s.logPersonaOp(guildID, opPersonaHold, h.Pid, h.Name)
	}
}

// ---- the log ----

// appliedLinkOps is the guild's governance ops that the fold applied, in
// canonical order, of the types that speak of names.
func (s *Service) appliedLinkOps(guildID string) []govOp {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	if !ok {
		s.mu.RUnlock()
		return nil
	}
	ops := append([]govOp(nil), s.govOps[guildID]...)
	anchor := s.foldAnchorLocked(g)
	s.mu.RUnlock()
	_, verdicts := replayGuildFold(guildID, accessFoldable(g), anchor, ops, true, govOp.verifySig)
	var out []govOp
	for _, o := range canonicalOps(ops) {
		switch o.Type {
		case "link_add", "link_remove", opPersonaHold, opPersonaOpen, opPersonaOffer, opPersonaMode:
		default:
			continue
		}
		if verdicts[o.hash()].Applied {
			out = append(out, o)
		}
	}
	return out
}

// CustodyDisagreement is one name, or the mode, on which the register and
// the moderation log say different things.
type CustodyDisagreement struct {
	// Author is -1 for the mode.
	Author   int    `json:"author"`
	Name     string `json:"name"`
	Register string `json:"register"`
	// Log is the state the log's last line says, or "" when it has none.
	Log string `json:"log"`
}

// custodyLogGrace is how long a disagreement must stand before it is
// reported: the edition and the log line travel separately.
var custodyLogGrace = 2 * time.Minute

// custodyDisagreements compares the register with the log's last line for
// each name, and the mode with the last mode line. An explicit entry with no
// line, or one the last line contradicts, is a register change with no
// matching log line.
func (s *Service) custodyDisagreements(guildID string, v linkView, m chronicleManifest, ops []govOp) []CustodyDisagreement {
	var out []CustodyDisagreement
	if !v.HasTable || v.Table.Chronicle != v.Chronicle {
		return s.settleDisagreements(guildID, out)
	}
	last := map[string]string{}
	mode := ""
	for _, o := range ops {
		switch o.Type {
		case opPersonaHold:
			last[o.RoleID] = baseHeld
		case opPersonaOpen:
			last[o.RoleID] = baseOpen
		case opPersonaMode:
			mode = o.Name
		}
	}
	if v.Reg.Has {
		want := mode
		if want == "" {
			want = custodyAsk
		}
		if v.Reg.Mode != want {
			out = append(out, CustodyDisagreement{Author: -1, Register: v.Reg.Mode, Log: mode})
		}
	}
	authors := make([]int, 0, len(v.Pids))
	for a := range v.Pids {
		authors = append(authors, a)
	}
	sort.Ints(authors)
	for _, a := range authors {
		pid := v.Pids[a]
		b, _, explicit := v.Reg.base(pid)
		if b == baseRetired {
			continue // retirement is its own enforcing op, in a later build
		}
		lb, has := last[pid]
		if (explicit && (!has || lb != b)) || (!explicit && has && lb != b) {
			name := ""
			if a < len(m.Authors) {
				name = m.Authors[a].Name
			}
			out = append(out, CustodyDisagreement{Author: a, Name: name, Register: b, Log: lb})
		}
	}
	return s.settleDisagreements(guildID, out)
}

// settleDisagreements keeps only what has stood for custodyLogGrace.
func (s *Service) settleDisagreements(guildID string, now []CustodyDisagreement) []CustodyDisagreement {
	cs := &s.custody
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.seen == nil {
		cs.seen = map[string]map[string]int64{}
	}
	prev := cs.seen[guildID]
	next := map[string]int64{}
	t := time.Now().UnixNano()
	var out []CustodyDisagreement
	for _, d := range now {
		k := fmt.Sprintf("%d|%s|%s", d.Author, d.Register, d.Log)
		first, ok := prev[k]
		if !ok {
			first = t
		}
		next[k] = first
		if time.Duration(t-first) >= custodyLogGrace {
			out = append(out, d)
		}
	}
	cs.seen[guildID] = next
	return out
}

// ChronicleRegisterCheck is what the moderation log says beside its lines:
// the names on which the owner's register and this log disagree.
func (s *Service) ChronicleRegisterCheck(guildID string) ([]CustodyDisagreement, error) {
	m, _, ok := s.linkChronicle(guildID)
	if !ok {
		return []CustodyDisagreement{}, nil
	}
	out := s.custodyDisagreements(guildID, s.guildLinkView(guildID), m, s.appliedLinkOps(guildID))
	if out == nil {
		out = []CustodyDisagreement{}
	}
	return out, nil
}

// NameHistoryLine is one line of a name's History: an act of the owner's on
// it, as the moderation log holds it.
type NameHistoryLine struct {
	Type       string `json:"type"`
	At         int64  `json:"at"` // unix milliseconds
	Signer     string `json:"signer"`
	SignerName string `json:"signerName,omitempty"`
	Target     string `json:"target,omitempty"`
	TargetName string `json:"targetName,omitempty"`
}

// ChronicleNameHistory is the log's lines for one name, oldest first: the
// links and unlinks, holds and releases that name it by its pid, and the
// links and unlinks written before pids were, which name it by its name.
func (s *Service) ChronicleNameHistory(guildID string, author int) ([]NameHistoryLine, error) {
	out := []NameHistoryLine{}
	m, _, ok := s.linkChronicle(guildID)
	if !ok || author < 0 || author >= len(m.Authors) {
		return out, nil
	}
	v := s.guildLinkView(guildID)
	pid := v.pid(author)
	name := m.Authors[author].Name
	twin := false
	for i, a := range m.Authors {
		if i != author && a.Name == name {
			twin = true
			break
		}
	}
	for _, o := range s.appliedLinkOps(guildID) {
		hit := false
		switch o.Type {
		case "link_add", "link_remove":
			hit = (pid != "" && o.RoleID == pid) || (o.RoleID == "" && !twin && o.Name == name)
		case opPersonaHold, opPersonaOpen, opPersonaOffer:
			hit = pid != "" && o.RoleID == pid
		}
		if !hit {
			continue
		}
		l := NameHistoryLine{Type: o.Type, At: time.Unix(0, o.Time).UnixMilli(), Signer: o.signerFpr(), Target: o.Target}
		l.SignerName = s.govActorName(guildID, l.Signer)
		if l.Target != "" && o.Type != opPersonaOffer {
			l.TargetName = s.govActorName(guildID, l.Target)
		}
		out = append(out, l)
	}
	return out, nil
}
