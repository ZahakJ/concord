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
	"sync/atomic"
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

const (
	// declineReserve is the room on the declined list that declines the
	// owner's device makes by itself (requests on closed names) never take:
	// the owner's own Decline, Pick and Hold keep it.
	declineReserve = 64
	// maxStraysPerAccount is how many of one account's requests on closed
	// names the owner's device holds for decline at once.
	maxStraysPerAccount = maxLinkPendingPerAccount
)

// strayDelay is how long the owner's device gathers requests on closed
// names before it declines them in one edition.
var strayDelay = newDurationKnob(1500 * time.Millisecond)

// durationKnob is a duration tests may change while background jobs of
// other tests read it.
type durationKnob struct{ v atomic.Int64 }

func newDurationKnob(d time.Duration) *durationKnob {
	k := &durationKnob{}
	k.v.Store(int64(d))
	return k
}
func (k *durationKnob) get() time.Duration  { return time.Duration(k.v.Load()) }
func (k *durationKnob) set(d time.Duration) { k.v.Store(int64(d)) }

// makeDeclineRoom drops expired declines from t and, for an act of the
// owner's, the oldest fresh ones until n more fit. A dropped decline is
// spent durably on every device that took it, the owner's among them.
func makeDeclineRoom(t *linkTable, n int, now int64) {
	pruneDeclined(t, now)
	over := len(t.Declined) + n - maxLinkDeclined
	if over <= 0 {
		return
	}
	sort.SliceStable(t.Declined, func(i, j int) bool { return t.Declined[i].At < t.Declined[j].At })
	if over > len(t.Declined) {
		over = len(t.Declined)
	}
	t.Declined = append([]linkDecline(nil), t.Declined[over:]...)
}

// errNoEdition is an edit with nothing to change: no edition is signed.
var errNoEdition = errors.New("app: nothing to change")

// linkCustody is the register as it is written.
type linkCustody struct {
	Mode    string         `json:"mode"`
	Entries []custodyEntry `json:"entries"`
}

// custodyEntry is one name's explicit state. Offer is a blind offer
// (chronlink_offer.go); Roles and Keeps belong to later parts of the design
// (roles, retirement) and are carried as they are.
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
	if e.hasOffer() {
		if _, ok := parseOffer(e.Offer); !ok {
			return false
		}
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
	// Alt is the register of the other edition of a fork standing against
	// the held table: a name is closed if either edition closes it.
	Alt []custodyReg
	// Offers is each valid entry's offer, in force or not.
	Offers map[string]custodyOffer
}

// baseRank orders bases from open to retired, for the stricter of two.
func baseRank(b string) int {
	switch b {
	case baseOpen:
		return 0
	case baseHeld:
		return 1
	}
	return 2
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
			if o, ok := parseOffer(e.Offer); ok {
				if r.Offers == nil {
					r.Offers = map[string]custodyOffer{}
				}
				r.Offers[e.Pid] = o
			}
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

// state is pid's base, kind, whether an entry names it, and whether an
// offer stands on it: the stricter of this register and any fork's.
func (r custodyReg) state(pid string) (base, kind string, explicit, offer bool) {
	base, kind, explicit = r.base(pid)
	if o, ok := r.offer(pid); ok && !r.Bad && o.inForce(time.Now().Unix()) {
		offer = true
	}
	for _, a := range r.Alt {
		ab, ak, ae, ao := a.state(pid)
		if baseRank(ab) > baseRank(base) {
			base, kind = ab, ak
		}
		explicit = explicit || ae
		offer = offer || ao
	}
	return base, kind, explicit, offer
}

// offer is the offer on pid's entry, in force or not.
func (r custodyReg) offer(pid string) (custodyOffer, bool) {
	o, ok := r.Offers[pid]
	return o, ok
}

// closed: nobody may ask for pid. An offer in force closes it to everyone;
// its addressee's consent is let through by custodyClosedOffer.
func (r custodyReg) closed(pid string) bool {
	b, _, _, offer := r.state(pid)
	return b != baseOpen || offer
}

// stateOf is the state of the view's author: the register's for its pid,
// and, for a name with no pid, held when it is a deleted account's, as the
// owner's device would hold it if it could name it (review 11).
func (v linkView) stateOf(author int, pid string) (base, kind string, explicit, offer bool) {
	base, kind, explicit, offer = v.Reg.state(pid)
	if pid == "" && base == baseOpen && author >= 0 && author < len(v.Authors) && deletedUserRe.MatchString(v.Authors[author].Name) {
		base = baseHeld
	}
	return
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
//
// Only a held name is open to its owner: a retired or offered one is closed
// to him too (D6). With no table yet from the guild's present owner, while
// one from a former owner is held, every name reads closed until the new
// owner's first edition (review 13).
func (s *Service) custodyClosed(guildID string, v linkView, author int, pid, fpr string) bool {
	owner := s.effectiveOwner(guildID)
	if !v.HasTable {
		return v.StaleOwner && (fpr == "" || fpr != owner)
	}
	base, _, _, offer := v.stateOf(author, pid)
	if base == baseOpen && !offer {
		return false
	}
	if fpr != "" && fpr == owner && base == baseHeld && !offer {
		return false
	}
	if author >= 0 && base != baseRetired {
		if l, ok := v.Links[author]; ok && l.KeyFpr == fpr {
			return false
		}
	}
	return true
}

// custodyClosedClaim is custodyClosed for a stored consent: one that cites
// the offer in force on its persona, and whose key the offer's commitment
// names, is let through on a name that is not retired (chronlink_offer.go).
// Every other consent is checked as custodyClosed checks it.
func (s *Service) custodyClosedClaim(guildID string, v linkView, author int, pid string, c linkClaim) bool {
	fpr := identity.FingerprintOf(c.Key)
	if !s.custodyClosed(guildID, v, author, pid, fpr) {
		return false
	}
	return !v.offerAccepts(pid, c)
}

// offerAccepts: c accepts the offer in force on pid, in the held table and
// in any fork's, on a name no register retires.
func (v linkView) offerAccepts(pid string, c linkClaim) bool {
	if !v.HasTable || pid == "" || c.Offer == "" || c.Pid != pid || v.StaleOwner {
		return false
	}
	base, _, _, _ := v.Reg.state(pid)
	if base == baseRetired {
		return false
	}
	now := time.Now().Unix()
	regs := append([]custodyReg{v.Reg}, v.Reg.Alt...)
	for _, r := range regs {
		off, ok := r.offer(pid)
		if r.Bad || !ok || !off.inForce(now) || !offerSatisfied(v.Table.Guild, pid, c.offerBytes(), c.Key, off) {
			return false
		}
	}
	return true
}

// custodyRefusesInvite: the register forbids a personal invite for the
// name: retired, or offered to someone. A held name keeps its invites, for
// an invite is the owner handing the name out; holding one cancels those
// already out, and switching to handed does not (re-review N2).
func (s *Service) custodyRefusesInvite(v linkView, author int) bool {
	return custodyInviteWhyNot(v, author) != ""
}

// custodyInviteWhyNot is which of the two refuses it (inviteWhyRetired,
// inviteWhyOffered), or "".
func custodyInviteWhyNot(v linkView, author int) string {
	if !v.HasTable {
		return ""
	}
	base, _, _, offer := v.stateOf(author, v.pid(author))
	switch {
	case base == baseRetired:
		return inviteWhyRetired
	case offer:
		return inviteWhyOffered
	}
	return ""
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
	// jobs is which background job runs for which guild, so an ingest
	// starts at most one, and one more after it when asked meanwhile.
	jobs map[string]int
	// ensured is the state ensureCustody last found needing nothing.
	ensured map[string]string
	// ops is appliedLinkOps' answer per guild and governance generation.
	ops map[string]appliedOpsCache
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
	// Without a table of this owner's (he has just become owner) a request
	// is refused or hidden, never declined: the names read closed only
	// until his first edition, an act of his, since a new owner's edition
	// carries the register and the ids but none of the former owner's
	// links (re-review N1).
	if v := s.guildLinkView(guildID); !v.HasTable {
		return
	}
	fpr := identity.FingerprintOf(c.Key)
	// An account already declined its share, or with its share queued, is
	// refused without another decline (review 2).
	if s.freshDeclines(guildID, fpr) >= maxLinkDeclinesPerAccount {
		return
	}
	d := linkDecline{Member: fpr, ID: c.ID, At: c.At}
	cs := &s.custody
	cs.mu.Lock()
	queued := 0
	for _, q := range cs.strays[guildID] {
		if q.Member == fpr {
			queued++
		}
	}
	if queued >= maxStraysPerAccount {
		cs.mu.Unlock()
		return
	}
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
		// Gathered first, so a burst is one edition.
		time.Sleep(strayDelay.get())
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
	if todo == 0 || fresh >= maxLinkDeclined-declineReserve {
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
			if have[k] || !claimFresh(d.At, now) || len(t.Declined) >= maxLinkDeclined-declineReserve {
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
	var add []linkDecline
	for _, p := range pend {
		if !authors[p.Claim.Author] {
			continue
		}
		fpr := identity.FingerprintOf(p.Claim.Key)
		if fpr == owner || holders[p.Claim.Author] == fpr {
			continue
		}
		d := linkDecline{Member: fpr, ID: p.Claim.ID, At: p.Claim.At}
		if have[d.key()] {
			continue
		}
		have[d.key()] = true
		add = append(add, d)
	}
	// The owner's act: room is made, never a request skipped (review 2).
	if len(add) > maxLinkDeclined {
		add = add[:maxLinkDeclined]
	}
	makeDeclineRoom(t, len(add), now)
	t.Declined = append(t.Declined, add...)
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
// A deleted account stays held: the sheet offers no Release for it, and a
// batch that picks one is refused whole, saying so, rather than releasing
// the rest and leaving the owner to think it went too.
func (s *Service) ChronicleCustodyRelease(guildID string, authors []int) error {
	if m, _, ok := s.linkChronicle(guildID); ok {
		for _, a := range authors {
			if deletedName(m, a) {
				return errReleaseDeleted
			}
		}
	}
	return s.custodySetBase(guildID, authors, baseOpen)
}

var errReleaseDeleted = errors.New("app: a deleted account stays held; leave Deleted User out of the release")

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
	pids := map[string]bool{}
	for _, a := range acts {
		s.logPersonaOp(guildID, typ, a.Pid, a.Name)
		pids[a.Pid] = true
	}
	if base == baseHeld {
		s.revokeInvitesFor(guildID, pids)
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

// errClaimDeleted refuses a link to Discord's deleted account: whoever
// claims it, nobody is behind it (walkthrough of 0.69.33).
var errClaimDeleted = errors.New("app: a deleted account: nobody is behind it, so nobody can be linked to it")

// deletedName: the archive's author is Discord's name for a deleted account.
func deletedName(m chronicleManifest, author int) bool {
	return author >= 0 && author < len(m.Authors) && deletedUserRe.MatchString(strings.TrimSpace(m.Authors[author].Name))
}

// deletedHeld: a deleted account as the register keeps it by default, held
// (or with no pid to name it yet). Closed to the owner too: People says
// nobody can be linked to it, and This is me must not say otherwise. One an
// owner opened by hand on an older build keeps the rules of an open name.
func deletedHeld(v linkView, m chronicleManifest, author int) bool {
	if !deletedName(m, author) {
		return false
	}
	pid := v.pid(author)
	if pid == "" || !v.Reg.Has {
		return true
	}
	b, _, _ := v.Reg.base(pid)
	return b == baseHeld
}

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
	amap := s.signingAuthorMap(guildID)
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
	if raw, _ := s.store.GetSetting(custodyRestoreSetting(guildID)); raw != "" {
		s.restoreCustody(guildID)
	}
	// A ban whose edition never came (the device was off, or it failed)
	// is swept here too (review 9).
	if s.bannedLinked(guildID) {
		s.custodyAfterBan(guildID)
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
	pids := map[string]bool{}
	for _, h := range held {
		s.logPersonaOp(guildID, opPersonaHold, h.Pid, h.Name)
		pids[h.Pid] = true
	}
	s.revokeInvitesFor(guildID, pids)
}

// bannedLinked: the held table links an account the guild has banned.
func (s *Service) bannedLinked(guildID string) bool {
	v := s.guildLinkView(guildID)
	if !v.HasTable {
		return false
	}
	for _, e := range v.Table.Links {
		if len(e.Key) == 32 && s.isBanned(guildID, identity.FingerprintOf(e.Key)) {
			return true
		}
	}
	return false
}

// revokeInvitesFor cancels, on the owner's device, every personal invite
// still out for a name the register now holds: an invite minted before the
// hold would otherwise give it away (review 4).
func (s *Service) revokeInvitesFor(guildID string, pids map[string]bool) {
	if len(pids) == 0 || s.id == nil || s.effectiveOwner(guildID) != s.id.Fingerprint() {
		return
	}
	amap, _ := s.loadAuthorMap(guildID)
	if amap == nil {
		return
	}
	v := s.guildLinkView(guildID)
	keys := map[string]bool{}
	for pid := range pids {
		if a := v.pidAuthor(pid); a >= 0 {
			if e, ok := amap.author(a); ok && e.Key != "" {
				keys[e.Key] = true
			}
		}
	}
	for _, r := range s.pinvRows(guildID) {
		if r.State != pinvIssued || !keys[r.AuthorKey] {
			continue
		}
		_, _ = s.pinvUpdate(r.IID, func(r *pinvRow) error {
			if r.State == pinvIssued {
				r.State = pinvRevoked
			}
			return nil
		})
	}
}

// ---- the register across editions ----

func lastCustodySetting(guildID string) string { return "chronlink.custody." + guildID }

// lastCustody is the last register this device took in an edition of the
// guild's table, and its signer.
type lastCustody struct {
	Signer string          `json:"signer"`
	Seq    uint64          `json:"seq"`
	Raw    json.RawMessage `json:"raw"`
}

// noteCustody runs after an edition is taken. It keeps the last register it
// carried; and when an edition of the owner's own account came without one
// that the edition before it had (a device of his on a build before the
// register), his device publishes the register again, the stricter of the
// two, and People says so (review 13c).
func (s *Service) noteCustody(guildID string, t linkTable) {
	var last lastCustody
	if raw, err := s.store.GetSetting(lastCustodySetting(guildID)); err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &last)
	}
	if len(t.Custody) > 0 && string(t.Custody) != "null" {
		if b, err := json.Marshal(lastCustody{Signer: t.Signer, Seq: t.Seq, Raw: t.Custody}); err == nil {
			_ = s.store.SetSetting(lastCustodySetting(guildID), string(b))
		}
		return
	}
	if len(last.Raw) == 0 || last.Signer != t.Signer || t.Seq <= last.Seq {
		return
	}
	if s.id == nil || t.Signer != s.id.Fingerprint() || s.effectiveOwner(guildID) != t.Signer {
		return
	}
	_ = s.store.SetSetting(custodyDroppedSetting(guildID), fmt.Sprint(t.Seq))
	// Kept until it is done, so a restart before the job runs loses
	// nothing: Start and People run it again (re-review).
	if b, err := json.Marshal(last); err == nil {
		_ = s.store.SetSetting(custodyRestoreSetting(guildID), string(b))
	}
	s.kickCustodyJob(guildID, "restore", s.restoreCustody)
}

func custodyRestoreSetting(guildID string) string { return "chronlink.custody.restore." + guildID }

// restoreCustody publishes the register an edition of the owner's own
// dropped, when one is pending, and then forgets it.
func (s *Service) restoreCustody(guildID string) {
	raw, err := s.store.GetSetting(custodyRestoreSetting(guildID))
	if err != nil || raw == "" {
		return
	}
	var last lastCustody
	if json.Unmarshal([]byte(raw), &last) != nil || len(last.Raw) == 0 || s.id == nil || s.effectiveOwner(guildID) != s.id.Fingerprint() {
		_ = s.store.SetSetting(custodyRestoreSetting(guildID), "")
		return
	}
	err = s.publishNextTable(guildID, func(n *linkTable, _ chronicleManifest) error {
		if len(n.Custody) > 0 && string(n.Custody) != "null" {
			n.Custody = mergeCustody(custodyDoc(n.Custody), custodyDoc(last.Raw)).raw()
		} else {
			n.Custody = custodyDoc(last.Raw).raw()
		}
		return nil
	})
	if err != nil {
		log.Printf("link table: putting the register back: %v", err)
		return
	}
	_ = s.store.SetSetting(custodyRestoreSetting(guildID), "")
}

// resumeCustody runs, at start, a restore of the register that a restart
// interrupted.
func (s *Service) resumeCustody() {
	s.mu.RLock()
	ids := make([]string, 0, len(s.guilds))
	for id := range s.guilds {
		ids = append(ids, id)
	}
	s.mu.RUnlock()
	for _, id := range ids {
		if raw, _ := s.store.GetSetting(custodyRestoreSetting(id)); raw != "" {
			s.restoreCustody(id)
		}
	}
}

func custodyDroppedSetting(guildID string) string { return "chronlink.custody.dropped." + guildID }

// mergeCustody is the stricter of two registers, name by name: handed if
// either is, and each name at the stricter of its two states, explicit.
// Used when a fork is settled and when a register is put back.
func mergeCustody(a, b linkCustody) linkCustody {
	out := linkCustody{Mode: a.Mode, Entries: []custodyEntry{}}
	if b.Mode == custodyHanded {
		out.Mode = custodyHanded
	}
	var pids []string
	seen := map[string]bool{}
	for _, d := range []linkCustody{a, b} {
		for _, e := range d.Entries {
			if !seen[e.Pid] {
				seen[e.Pid] = true
				pids = append(pids, e.Pid)
			}
		}
	}
	for _, pid := range pids {
		var pick custodyEntry
		have := false
		for _, d := range []*linkCustody{&a, &b} {
			if i := d.find(pid); i >= 0 {
				e := d.Entries[i]
				if !have || baseRank(e.Base) > baseRank(pick.Base) || (baseRank(e.Base) == baseRank(pick.Base) && e.hasOffer() && !pick.hasOffer()) {
					pick, have = e, true
				}
			} else if base, _ := d.baseOf(pid); !have || baseRank(base) > baseRank(pick.Base) {
				pick, have = custodyEntry{Pid: pid, Base: base}, true
			}
		}
		if len(out.Entries) < maxCustodyEntries {
			out.Entries = append(out.Entries, pick)
		} else {
			// A union past the cap cannot name every name: the ones left
			// out follow the mode, which closes them (re-review N4).
			out.Mode = custodyHanded
		}
	}
	return out
}

// ---- the log ----

// appliedLinkOps is the guild's governance ops that the fold applied, in
// canonical order, of the types that speak of names. The fold's verdicts
// use the service's signature cache, and the answer is kept per governance
// generation: People, History and the register check each ask for it.
func (s *Service) appliedLinkOps(guildID string) []govOp {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	if !ok {
		s.mu.RUnlock()
		return nil
	}
	gen := s.govGen[guildID]
	cs := &s.custody
	cs.mu.Lock()
	if c, hit := cs.ops[guildID]; hit && c.gen == gen && c.n == len(s.govOps[guildID]) {
		cs.mu.Unlock()
		s.mu.RUnlock()
		return c.ops
	}
	cs.mu.Unlock()
	ops := append([]govOp(nil), s.govOps[guildID]...)
	anchor := s.foldAnchorLocked(g)
	s.mu.RUnlock()
	_, verdicts := replayGuildFold(guildID, accessFoldable(g), anchor, ops, true, s.govSigs.verify)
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
	cs.mu.Lock()
	if cs.ops == nil {
		cs.ops = map[string]appliedOpsCache{}
	}
	cs.ops[guildID] = appliedOpsCache{gen: gen, n: len(ops), ops: out}
	cs.mu.Unlock()
	return out
}

type appliedOpsCache struct {
	gen uint64
	n   int
	ops []govOp
}

// CustodyDisagreement is one name, or the mode, on which the register and
// the moderation log say different things.
type CustodyDisagreement struct {
	// Author is the name's index; -1 for the mode, -2 for a register that
	// cannot be read, -3 for an entry naming a pid no name of the history
	// has.
	Author   int    `json:"author"`
	Name     string `json:"name"`
	Register string `json:"register"`
	// Log is the state the log's last line says, or "" when it has none.
	Log string `json:"log"`
}

// custodyLogGrace is how long a disagreement must stand before it is
// reported: the edition and the log line travel separately. It is counted
// from when this device first saw it, which it records on every ingest of
// a table or a name's log line and keeps across restarts.
var custodyLogGrace = newDurationKnob(2 * time.Minute)

// custodyDisagreements compares the register with the log's last line for
// each name, and the mode with the last mode line. An explicit entry with no
// line, or one the last line contradicts, is a register change with no
// matching log line; so is a retired name with no retirement in the log, an
// offer with no line reserving it, an entry for a pid no name has, and a
// register that cannot be read.
func (s *Service) custodyDisagreements(guildID string, v linkView, m chronicleManifest, ops []govOp) []CustodyDisagreement {
	return s.settleDisagreements(guildID, s.registerDisagreements(v, m, ops))
}

func (s *Service) registerDisagreements(v linkView, m chronicleManifest, ops []govOp) []CustodyDisagreement {
	var out []CustodyDisagreement
	if !v.HasTable || v.Table.Chronicle != v.Chronicle {
		return out
	}
	last := map[string]string{}
	mode := ""
	for _, o := range ops {
		switch o.Type {
		case opPersonaHold:
			last[o.RoleID] = baseHeld
		case opPersonaOpen:
			last[o.RoleID] = baseOpen
		case opPersonaOffer:
			last[o.RoleID] = "offered"
		case opPersonaMode:
			mode = o.Name
		}
	}
	if v.Reg.Bad {
		out = append(out, CustodyDisagreement{Author: -2, Register: "unreadable"})
	}
	if v.Reg.Has && !v.Reg.Bad {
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
	nameOf := func(a int) string {
		if a >= 0 && a < len(m.Authors) {
			return m.Authors[a].Name
		}
		return ""
	}
	for _, a := range authors {
		pid := v.Pids[a]
		b, _, explicit := v.Reg.base(pid)
		e, hasEntry := v.Reg.ByPid[pid]
		lb, has := last[pid]
		switch {
		case b == baseRetired:
			// Retirement is an enforcing op of its own (persona_retire, a
			// later build); a register that says so with none is flagged.
			out = append(out, CustodyDisagreement{Author: a, Name: nameOf(a), Register: baseRetired, Log: lb})
		case hasEntry && e.hasOffer():
			if lb != "offered" {
				out = append(out, CustodyDisagreement{Author: a, Name: nameOf(a), Register: "offered", Log: lb})
			}
		case lb == "offered":
			// An offer line is written when an offer is made and again when
			// it ends (accepted, turned down, taken back: the same op), so a
			// register with no offer after it agrees. Flagging it put a note
			// with nothing to do on every answered offer (walkthrough of
			// 0.69.33).
		case (explicit && (!has || lb != b)) || (!explicit && has && lb != b):
			out = append(out, CustodyDisagreement{Author: a, Name: nameOf(a), Register: b, Log: lb})
		}
	}
	// Entries for a pid no name of this history has: the register names
	// someone the history does not.
	if !v.Reg.Bad {
		var orphans []string
		for pid := range v.Reg.ByPid {
			if _, ok := v.ByPid[pid]; !ok {
				orphans = append(orphans, pid)
			}
		}
		for pid := range v.Reg.Void {
			if _, ok := v.ByPid[pid]; !ok {
				orphans = append(orphans, pid)
			}
		}
		sort.Strings(orphans)
		for _, pid := range orphans {
			b, _, _ := v.Reg.base(pid)
			out = append(out, CustodyDisagreement{Author: -3, Register: b, Log: last[pid], Name: pid})
		}
	}
	return out
}

func regCheckSetting(guildID string) string { return "chronlink.regcheck." + guildID }

// noteRegisterCheck records, on ingest, when each disagreement was first
// seen, so the grace is counted from the data's arrival and not from the
// first time anyone opened a page.
func (s *Service) noteRegisterCheck(guildID string) {
	m, _, ok := s.linkChronicle(guildID)
	if !ok {
		return
	}
	_ = s.settleDisagreements(guildID, s.registerDisagreements(s.guildLinkView(guildID), m, s.appliedLinkOps(guildID)))
}

// settleDisagreements keeps only what has stood for custodyLogGrace, by the
// first-seen times this device keeps.
func (s *Service) settleDisagreements(guildID string, now []CustodyDisagreement) []CustodyDisagreement {
	cs := &s.custody
	cs.mu.Lock()
	defer cs.mu.Unlock()
	prev := map[string]int64{}
	if raw, err := s.store.GetSetting(regCheckSetting(guildID)); err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &prev)
	}
	next := map[string]int64{}
	t := time.Now().UnixNano()
	var out []CustodyDisagreement
	for _, d := range now {
		k := fmt.Sprintf("%d|%s|%s|%s", d.Author, d.Register, d.Log, d.Name)
		first, ok := prev[k]
		if !ok {
			first = t
		}
		next[k] = first
		if time.Duration(t-first) >= custodyLogGrace.get() {
			out = append(out, d)
		}
	}
	if len(next) != len(prev) || func() bool {
		for k, v := range next {
			if prev[k] != v {
				return true
			}
		}
		return false
	}() {
		if b, err := json.Marshal(next); err == nil {
			_ = s.store.SetSetting(regCheckSetting(guildID), string(b))
		}
	}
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
	m, chronID, ok := s.linkChronicle(guildID)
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
	// The owner's declines of requests for this name: no log op, so they
	// come from the notes this device kept when it spent them (noteDeclines).
	if notes := s.declineNotes(guildID); len(notes) > 0 {
		for _, n := range notes {
			if n.Author != author || n.Chronicle != chronID {
				continue
			}
			signer := n.Signer
			if signer == "" {
				signer = s.effectiveOwner(guildID)
			}
			out = append(out, NameHistoryLine{
				Type: "link_decline", At: n.At * 1000, Signer: signer, SignerName: s.govActorName(guildID, signer),
				Target: n.Member, TargetName: s.govActorName(guildID, n.Member),
			})
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	}
	return out, nil
}

// declineNote is what a device remembers of a declined request once its
// claim is spent and its row gone: whose, for which name, made when. Kept on
// this device only, for the name's History; the table's list of declines
// carries no author.
type declineNote struct {
	Member    string `json:"m"`
	ID        string `json:"id"`
	Author    int    `json:"a"`
	Chronicle string `json:"c"`
	At        int64  `json:"at"`
	// Signer is the account whose table declined it: the owner then, who
	// need not be the owner now.
	Signer string `json:"s,omitempty"`
}

const maxDeclineNotes = 512

// declineMu orders the read-modify-write of the notes.
var declineMu sync.Mutex

func declineNotesKey(guildID string) string { return "chronDeclines:" + guildID }

func (s *Service) declineNotes(guildID string) []declineNote {
	raw, err := s.store.GetSetting(declineNotesKey(guildID))
	if err != nil || raw == "" {
		return nil
	}
	var out []declineNote
	if json.Unmarshal([]byte(raw), &out) != nil {
		return nil
	}
	return out
}

// noteDeclines keeps a note of each declined claim this device still holds
// the row of, before the row is dropped. Called as a table is taken; only the
// owner's own device keeps notes (People is his page), and they go when the
// guild does.
func (s *Service) noteDeclines(guildID, signer string, declined []linkDecline) {
	if s.id == nil || signer != s.id.Fingerprint() {
		return
	}
	rows, err := s.store.LinkClaims(guildID)
	if err != nil || len(rows) == 0 {
		return
	}
	byKey := make(map[string][]byte, len(rows))
	for _, r := range rows {
		byKey[r.KeyFpr+"|"+r.ClaimID] = r.Raw
	}
	declineMu.Lock()
	defer declineMu.Unlock()
	notes := s.declineNotes(guildID)
	seen := make(map[string]bool, len(notes))
	for _, n := range notes {
		seen[n.Member+"|"+n.ID] = true
	}
	added := false
	for _, d := range declined {
		raw, ok := byKey[d.key()]
		if !ok || seen[d.key()] {
			continue
		}
		c, err := decodeLinkClaim(raw)
		if err != nil || c.ID != d.ID || identity.FingerprintOf(c.Key) != d.Member {
			continue
		}
		seen[d.key()] = true
		notes = append(notes, declineNote{Member: d.Member, ID: d.ID, Author: c.Author, Chronicle: c.Chronicle, At: d.At, Signer: signer})
		added = true
	}
	if !added {
		return
	}
	if len(notes) > maxDeclineNotes {
		notes = notes[len(notes)-maxDeclineNotes:]
	}
	if b, err := json.Marshal(notes); err == nil {
		_ = s.store.SetSetting(declineNotesKey(guildID), string(b))
	}
}

// pidNames is each name's pid in the history the guild shows, to its name.
func (s *Service) pidNames(guildID string) map[string]string {
	out := map[string]string{}
	m, _, ok := s.linkChronicle(guildID)
	if !ok {
		return out
	}
	v := s.guildLinkView(guildID)
	for a, p := range v.Pids {
		if a < len(m.Authors) {
			out[p] = m.Authors[a].Name
		}
	}
	return out
}
