package app

// Owning a page (docs/SOCIAL.md §10, slice 4a): the device side of a page
// this account owns. Post, edit, expire and erase; pictures through the
// cleaner chat uses; the owner slot; the Notes record that carries O, each
// ring's epoch and removed set, and the key ids a re-pair replaced; the
// daily refresh. Everything here is off unless the Social switch is on
// (pages.SocialEnv): every exported call says ErrSocialOff and nothing
// dials, refreshes or takes a Notes record.
//
// What the page keeps on this device is in the store's sealed page table
// (internal/store/pages.go): one row for the page's own record, one per
// post, per erased post (its id and revision only), per contact and per
// store; pictures in the sealed picture table. An erased post's rows and
// pictures are deleted and the write-ahead log emptied, so its bytes are
// gone from the file.
//
// What travels:
//   - to the account's other devices, the Notes record (page_record, Notes
//     only, own devices only): O, its birth, each ring's (e, T), the day
//     its epoch started, the MemberKeyID of every pair key a re-pair
//     replaced, and the page's stores;
//   - to each store, through write sessions only (pagenet.WriteSession):
//     the two doors, the two rooms, the pictures, and the owner slot, which
//     holds the contact table and every post's revision.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/store"
)

// ErrSocialOff is every page call while the Social switch is off.
var ErrSocialOff = errors.New("Social is off")

// ErrPageNoPost is an edit or erase of a post this page does not hold.
var ErrPageNoPost = errors.New("that post is not on your page")

// ErrPageNoPage is a call that needs the page before it exists here (this
// device has neither made one nor had the Notes record of one).
var ErrPageNoPage = errors.New("you have no page yet")

// pageEpochDays is the clock epoch (§3.6): a ring's epoch rises 30 days
// after it started. pageDoorDays is how long a door is good for: from the
// UTC day its epoch started, a day past the store's 35-day ceiling, so a
// door outlives its epoch and two devices of one epoch sign one expiry.
const (
	pageEpochDays = 30
	pageDoorDays  = 36
	pageRoomLife  = 35 * 24 * time.Hour
	pageStale     = 7 * 24 * time.Hour // the refresh puts back what is older
)

// pageRings is the two rings in the order everything walks them.
var pageRings = []pages.Ring{pages.RingCard, pages.RingPage}

// pageRingRecord is one ring's part of the Notes record.
type pageRingRecord struct {
	Ring    pages.Ring `json:"ring"`
	Epoch   uint32     `json:"e"`
	Removed []byte     `json:"t"`     // pages.Removed.Encode()
	Start   int64      `json:"start"` // unix seconds: the UTC day the epoch started
	// Replaced is the MemberKeyID of every pair key a re-pair replaced in
	// this ring (§3.8, "A door after a re-pair"). Every door this device
	// writes passes them as DoorInput.Replaced.
	Replaced [][]byte `json:"replaced,omitempty"`
}

// pageRecord is the Notes record (§3.6, §3.8): what every device of the
// account must agree on and must never take from a store.
type pageRecord struct {
	O      []byte           `json:"o"`
	Born   int64            `json:"born"` // unix ms the page was made
	Rings  []pageRingRecord `json:"rings"`
	Stores []string         `json:"stores,omitempty"` // the page's stores, as paths
	// Used says the page has had a store or a contact (fix round 4a, M3):
	// of two pages made apart, a used one beats one that is not, whatever
	// their births; only between two unused (or two used) pages does the
	// earlier birth win.
	Used bool `json:"used,omitempty"`
	// Keys is the token key id each of the account's devices took for a
	// store (slice 4b, a deviation from 4a's record): the page's doors
	// name them to its contacts. Sorted by node, then key, no duplicate,
	// at most pages.MaxNoticeStores. Two keys for one node mean two of the
	// account's devices were given different keys there: both are named,
	// and the token waits (PageWarnKeyMismatch).
	Keys []pageKey `json:"keys,omitempty"`
}

// pageKey is one store's token key id: the store's node id (peer id,
// as a string) and the full 32-byte key id. At, in the record, is when a
// device of the account named it (fix round 4b, L1: the newest key of a
// store is the one kept when the record is full); two copies of one key
// keep the later.
type pageKey struct {
	Node string `json:"n"`
	Key  []byte `json:"k"`
	At   int64  `json:"t,omitempty"`
}

// equal says two records are the same, field by field.
func (r pageRecord) equal(o pageRecord) bool {
	a, _ := json.Marshal(r)
	b, _ := json.Marshal(o)
	return bytes.Equal(a, b)
}

const (
	maxPageReplaced = 4096
	maxPageStores   = 3
)

// valid checks a record from another device before anything of it is used.
func (r *pageRecord) valid() bool {
	if r == nil || len(r.O) != pages.KeySize || r.Born <= 0 || len(r.Rings) != len(pageRings) || len(r.Stores) > maxPageStores {
		return false
	}
	if len(r.Keys) > pages.MaxNoticeStores {
		return false
	}
	for _, k := range r.Keys {
		if !pageNodeOK(k.Node) || len(k.Key) != pages.TokenKeyIDSize || k.At < 0 {
			return false
		}
	}
	for i, rr := range r.Rings {
		if rr.Ring != pageRings[i] || rr.Start < 0 || len(rr.Replaced) > maxPageReplaced {
			return false
		}
		if _, err := pages.DecodeRemoved(rr.Removed); err != nil {
			return false
		}
		for _, k := range rr.Replaced {
			if len(k) != pages.KeySize {
				return false
			}
		}
	}
	return true
}

// clone is a deep copy: a record handed out or taken in shares no slice
// with the one this device keeps.
func (r pageRecord) clone() pageRecord {
	out := r
	out.O = bytes.Clone(r.O)
	out.Stores = slices.Clone(r.Stores)
	out.Keys = canonKeys(r.Keys)
	if r.Keys == nil {
		out.Keys = nil
	}
	out.Rings = make([]pageRingRecord, len(r.Rings))
	for i, rr := range r.Rings {
		rr.Removed = bytes.Clone(rr.Removed)
		rep := make([][]byte, len(rr.Replaced))
		for j, k := range rr.Replaced {
			rep[j] = bytes.Clone(k)
		}
		if rr.Replaced == nil {
			rep = nil
		}
		rr.Replaced = rep
		out.Rings[i] = rr
	}
	return out
}

func (r *pageRecord) ring(ring pages.Ring) *pageRingRecord {
	for i := range r.Rings {
		if r.Rings[i].Ring == ring {
			return &r.Rings[i]
		}
	}
	return nil
}

func (r *pageRecord) owner() [pages.KeySize]byte { return [pages.KeySize]byte(r.O) }

func (rr *pageRingRecord) removed() pages.Removed {
	t, err := pages.DecodeRemoved(rr.Removed)
	if err != nil {
		return pages.Removed{}
	}
	return t
}

func (rr *pageRingRecord) replaced() [][pages.KeySize]byte {
	out := make([][pages.KeySize]byte, 0, len(rr.Replaced))
	for _, k := range rr.Replaced {
		out = append(out, [pages.KeySize]byte(k))
	}
	return out
}

// addReplaced adds k to a replaced list, which is kept sorted with no
// duplicate (fix round 4a r2, N3), so two devices that heard the same keys
// in two orders hold the same list.
func addReplaced(list [][]byte, k []byte) [][]byte {
	for _, x := range list {
		if bytes.Equal(x, k) {
			return list
		}
	}
	return canonReplaced(append(slices.Clone(list), bytes.Clone(k)))
}

func canonReplaced(list [][]byte) [][]byte {
	if len(list) == 0 {
		return list
	}
	slices.SortFunc(list, bytes.Compare)
	return slices.CompactFunc(list, bytes.Equal)
}

// canonStores is a record's store list (fix round 4a r2, N3): one path a
// store (the lowest, for a store named by two paths), paths that do not
// parse left out, sorted, the first maxPageStores. The first three of a
// union are the first three of the union of firsts, so two devices that
// unite what they hear agree, however many stores they hold between them.
func canonStores(paths []string) []string {
	by := map[string]string{}
	for _, p := range paths {
		id, err := pageStoreID(p)
		if err != nil {
			continue
		}
		if cur, ok := by[id]; !ok || p < cur {
			by[id] = p
		}
	}
	out := make([]string, 0, len(by))
	for _, p := range by {
		out = append(out, p)
	}
	sort.Strings(out)
	if len(out) > maxPageStores {
		out = out[:maxPageStores]
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// canon puts a record's lists in their one form: replaced keys sorted with
// no duplicate, stores as canonStores (N3). Records are compared in it.
func (r *pageRecord) canon() {
	for i := range r.Rings {
		r.Rings[i].Replaced = canonReplaced(r.Rings[i].Replaced)
	}
	r.Stores = canonStores(r.Stores)
	r.Keys = fitKeys(r.Keys, r.Stores)
}

// pagePost is a post as this device keeps it: the item and its revision.
type pagePost struct {
	Item pages.Item `json:"item"`
	Rev  int64      `json:"rev"`
}

// pageGone is an erased post: its id and the revision of the erase. It is
// kept while the owner slot has room for it, not for a time (fix round 4a
// r3, residual a): a device that comes back after any time still reads the
// erase and erases. Exp is the erased post's own expiry where this device
// knew the post (0: none, or not known): once the slot is full, only an
// erase whose post would have expired by now anyway is forgotten.
type pageGone struct {
	Rev int64 `json:"rev"`
	At  int64 `json:"at,omitempty"`  // unix seconds of the erase's UTC day (Rev/1000)
	Exp int64 `json:"exp,omitempty"` // the erased post's expiry, if known
}

// pageGoneDay rounds a kept erase's revision down to its UTC day (fix
// round 4a r4): a tombstone is final whatever its revision, so its time
// need not be kept to the millisecond, and a seized device or a holder of
// O learns only the day of each erase.
func pageGoneDay(rev int64) int64 { return rev - rev%86_400_000 }

// expired says the erased post would have left every device by now anyway
// (its own life ended), so its erase protects nothing.
func (g *pageGone) expired(now int64) bool { return g.Exp != 0 && g.Exp <= now }

// pageSelf is the page's own row: the Notes record and what this device
// keeps beside it.
type pageSelf struct {
	Rec     pageRecord  `json:"rec"`
	Card    *pages.Card `json:"card,omitempty"`
	CardRev int64       `json:"cardRev,omitempty"`
	// Seen is, per ring, the highest epoch any verified head of this page
	// showed (§3.6 rule 1): a device never writes a ring whose Seen is above
	// its record's epoch, since it cannot derive that epoch's secret.
	Seen map[pages.Ring]uint32 `json:"seen,omitempty"`
	// Clock is a hybrid clock, unix ms (fix round 4a, H2): above every
	// revision this device handed out and every revision it merged from
	// another device, so an erase, an edit or a re-pair is always above what
	// it acts on, whatever the clocks of the account's devices say.
	Clock int64 `json:"clock"`
	// RefusedRevs counts revisions read from a store that were above
	// pageRevCeiling, and so not merged (fix round 4a r2, N6; r3, P1).
	RefusedRevs int64 `json:"refusedRevs,omitempty"`
	// DoorAt is, per ring, the epoch of the last door this device put: a
	// record that adds a replaced key at that epoch starts the next (L7).
	DoorAt map[pages.Ring]uint32 `json:"doorAt,omitempty"`
	// NextRefresh is when the daily refresh next runs (unix seconds).
	NextRefresh int64 `json:"nextRefresh,omitempty"`
	// DoorHigh is, per ring, the highest door version this device put on
	// any store (page_store.go).
	DoorHigh map[pages.Ring]uint64 `json:"doorHigh,omitempty"`
	// HeadHigh is, per slot (hex), the highest head version this device put
	// on any store (fix round 4a r3, P2): a head below it climbs.
	HeadHigh map[string]uint64 `json:"headHigh,omitempty"`
	// Chunks names each sealed older chunk by what it was sealed from, so
	// the same chunk is the same object at every publish.
	Chunks map[string]string `json:"chunks,omitempty"`
	// Acts is, by contact, the last shut-out or let-back this device knows
	// of, and Heard the last time another device of the account sent the
	// record (unix seconds); both page_shut.go.
	Acts  map[string]*pageAct `json:"acts,omitempty"`
	Heard int64               `json:"heard,omitempty"`
	// Forks is the doors met that show an act of another device this one has
	// not heard of (pageForkSeen, page_shut.go).
	Forks []pageFork `json:"forks,omitempty"`
}

// pageLocal is everything the page keeps, loaded.
type pageLocal struct {
	self     *pageSelf
	posts    map[string]*pagePost
	gone     map[string]*pageGone
	contacts map[string]pages.OwnerContact // by OwnerContact.ID
	stores   map[string]*pageStore         // by store id (peer id)
	claims   map[string]*pageClaim         // what each contact's door names, by contact id (slice 4b)
	lost     map[string]*pageRecord        // records of pages that lost to this one, by hex O
}

// maxPageLost is how many losing records a device keeps (M3).
const maxPageLost = 4

// pageRuntime is the Service's page state.
//
// Two locks (fix round 4a, L11). pub is one changing operation at a time
// (a post, an edit, a publish, a record), held across the network. mu is
// the state; every network call of a publish lets it go (pageNet), so the
// owner's own list, pictures and stores are read while a store is slow.
// Order: pub, then mu.
type pageRuntime struct {
	pub sync.Mutex
	mu  sync.Mutex
	st  *pageLocal // nil until loaded

	// Notes records and asks from other devices wait here for one worker,
	// not one goroutine each (L11).
	inMu    sync.Mutex
	inbox   []func()
	working bool

	// The ask of a device with no record (M3): which siblings said they
	// have none, and a signal for each answer.
	askMu   sync.Mutex
	answers map[string]bool
	askCh   chan struct{}
	// askWait is how long a device with no record waits for its siblings'
	// answers; zero is pageAskWait.
	askWait time.Duration
	// siblings, when set (tests), lists this account's other current
	// devices instead of Notes.
	siblings func() []string
	// say, when set (tests), is handed every ask and "none" this device
	// would put in Notes, instead of Notes.
	say func(pageSay)

	// getenv reads the Social switch; nil is os.Getenv. Tests set it: the
	// switch is never set in a test process's environment.
	getenv func(string) string
	// now is the clock; nil is time.Now.
	now func() time.Time
	// device makes a store's device (pagenet.Device in production).
	device func(path string) (pageDevice, error)
	// notes, when set (tests), is handed every record this device would put
	// in Notes, instead of Notes.
	notes func(pageRecord)
	// tokenWayOpen, when set (tests), opens the token way's gate
	// (pageTokenWayOffered).
	tokenWayOpen bool

	// Slice 5: connecting (page_connect.go) and reading (page_read.go).
	pair pagePairState
	rd   pageReadState

	// The screen's feed (page_feed.go); feedStart (tests) is how long a
	// round goes on starting contacts, zero is pageFeedStartWithin.
	feed      pageFeedState
	feedStart time.Duration
}

func (s *Service) socialOn() bool {
	g := s.pg.getenv
	if g == nil {
		g = os.Getenv
	}
	return pages.SocialEnabled(g)
}

func (s *Service) pageNow() time.Time {
	if s.pg.now != nil {
		return s.pg.now()
	}
	return time.Now()
}

// pageRev hands out the next revision, a hybrid clock (fix round 4a, H2):
// one above the clock, this device's Clock and every revision it replaces,
// whichever is highest. Clock rises over every revision merged too
// (pageSaw), so an act is always above what it acts on.
//
// A revision it replaces above pageRevMerge (fix round 4a r4, Q1) still
// puts the act above it, up to pageRevCeiling (at the ceiling itself the
// act ties, and the content hash picks one for every device), but lifts
// the clock only to pageRevMerge: one item written high by a holder of O
// does not carry every later act of this device past the ceiling.
func (s *Service) pageRev(replaces ...int64) int64 {
	st := s.pg.st
	base := max(s.pageNow().UnixMilli(), st.self.Clock)
	n := base
	for _, r := range replaces {
		n = max(n, r)
	}
	n = min(n+1, max(base+1, pageRevCeiling))
	st.self.Clock = min(n, max(base+1, pageRevMerge))
	return n
}

// pageSaw raises the hybrid clock over a revision merged from another
// device, but never above pageRevMerge (fix round 4a r4, Q1).
func (s *Service) pageSaw(rev int64) {
	rev = min(rev, pageRevMerge)
	if st := s.pg.st; st.self != nil && rev > st.self.Clock {
		st.self.Clock = rev
	}
}

// Row kinds in the sealed page table.
const (
	pkSelf    = "self"
	pkPost    = "post"
	pkGone    = "gone"
	pkContact = "contact"
	pkStore   = "store"
	pkLost    = "lost"  // a page's record that lost to this one (M3)
	pkClaim   = "claim" // the stores a contact's door names (slice 4b)
)

// pageLoad reads the page table once. Callers hold pg.mu.
func (s *Service) pageLoad() error {
	if s.pg.st != nil {
		return nil
	}
	rows, err := s.store.PageRows()
	if err != nil {
		return err
	}
	st := &pageLocal{posts: map[string]*pagePost{}, gone: map[string]*pageGone{}, contacts: map[string]pages.OwnerContact{}, stores: map[string]*pageStore{}, lost: map[string]*pageRecord{}, claims: map[string]*pageClaim{}}
	for _, r := range rows {
		switch r.Kind {
		case pkSelf:
			var v pageSelf
			if err := json.Unmarshal(r.Body, &v); err != nil {
				return fmt.Errorf("app: page record: %w", err)
			}
			st.self = &v
		case pkPost:
			var v pagePost
			if err := json.Unmarshal(r.Body, &v); err != nil {
				return fmt.Errorf("app: page post: %w", err)
			}
			st.posts[r.ID] = &v
		case pkGone:
			var v pageGone
			if err := json.Unmarshal(r.Body, &v); err != nil {
				return fmt.Errorf("app: page erase: %w", err)
			}
			st.gone[r.ID] = &v
		case pkContact:
			var v pages.OwnerContact
			if err := json.Unmarshal(r.Body, &v); err != nil {
				return fmt.Errorf("app: page contact: %w", err)
			}
			st.contacts[r.ID] = v
		case pkStore:
			var v pageStore
			if err := json.Unmarshal(r.Body, &v); err != nil {
				return fmt.Errorf("app: page store: %w", err)
			}
			v.norm()
			st.stores[r.ID] = &v
		case pkClaim:
			var v pageClaim
			if err := json.Unmarshal(r.Body, &v); err != nil {
				return fmt.Errorf("app: page contact's stores: %w", err)
			}
			st.claims[r.ID] = &v
		case pkLost:
			var v pageRecord
			if err := json.Unmarshal(r.Body, &v); err != nil {
				return fmt.Errorf("app: page lost record: %w", err)
			}
			st.lost[r.ID] = &v
		}
	}
	s.pg.st = st
	// An erase is final (H2): one id is never both a post and an erase. A
	// device that was left holding both (before this fix) heals here.
	var heal []pageOpT
	for id := range st.gone {
		if st.posts[id] != nil {
			delete(st.posts, id)
			heal = append(heal, pageDel(pkPost, id))
		}
	}
	if len(heal) > 0 {
		if err := s.pageWrite(heal); err != nil {
			return err
		}
		if st.self != nil {
			return s.pageKeepBlobs()
		}
	}
	return nil
}

// pageOp is a row of the page table to put; kind and id name it.
func pageOp(kind, id string, v any) pageOpT {
	b, _ := json.Marshal(v)
	return pageOpT{kind: kind, id: id, body: b}
}

type pageOpT struct {
	kind, id string
	body     []byte
	del      bool
}

func pageDel(kind, id string) pageOpT { return pageOpT{kind: kind, id: id, del: true} }

// pageSave writes ops and the page's own row in one transaction.
func (s *Service) pageSave(ops ...pageOpT) error {
	s.pageActHeads()
	ops = append(ops, pageOp(pkSelf, "", s.pg.st.self))
	return s.pageWrite(ops)
}

func (s *Service) pageWrite(ops []pageOpT) error {
	out := make([]store.PageOp, 0, len(ops))
	for _, o := range ops {
		out = append(out, store.PageOp{Kind: o.kind, ID: o.id, Body: o.body, Delete: o.del})
	}
	return s.store.PageWrite(out)
}

// pageReady takes the switch, both locks and the table, for an operation
// that changes the page or reaches a store; done releases the locks.
func (s *Service) pageReady() (done func(), err error) {
	if !s.socialOn() {
		return nil, ErrSocialOff
	}
	s.pg.pub.Lock()
	s.pg.mu.Lock()
	if err := s.pageLoad(); err != nil {
		s.pg.mu.Unlock()
		s.pg.pub.Unlock()
		return nil, err
	}
	return func() { s.pg.mu.Unlock(); s.pg.pub.Unlock() }, nil
}

// pageView takes the switch, the state lock and the table, for a call that
// only reads: it does not wait for a publish's network (L11).
func (s *Service) pageView() (done func(), err error) {
	if !s.socialOn() {
		return nil, ErrSocialOff
	}
	s.pg.mu.Lock()
	if err := s.pageLoad(); err != nil {
		s.pg.mu.Unlock()
		return nil, err
	}
	return s.pg.mu.Unlock, nil
}

// pageNet runs a network call of an operation that holds both locks with
// the state lock let go, so readers do not wait on a store (L11). The
// publish lock stays held: nothing else changes the page meanwhile.
func (s *Service) pageNet(f func()) {
	s.pg.mu.Unlock()
	defer s.pg.mu.Lock()
	f()
}

// dayStart is the UTC midnight at or before t, in unix seconds: an epoch's
// start, and so a door's expiry, is on a day mark (which is a five-minute
// mark, pagestore.ExpiryMark), the same on every device of the epoch.
func dayStart(t time.Time) int64 {
	u := t.Unix()
	return u - u%86400
}

// ErrPageNoNotes is a device that has not joined the account's Notes yet
// (fix round 4a r2, N8): it cannot ask its other devices, so it makes no
// page. Page code never makes Notes; opening Notes does (NotesDM), so that
// is what the message asks for: "try again shortly" was true only when
// Notes was on its way by itself (fix round 4a r3, P8).
var ErrPageNoNotes = errors.New("this device has not joined your Notes yet: open Notes on this device, then try again")

// pageAskWait is how long a device with no record waits for answers
// before it makes a page of its own (N4).
const pageAskWait = 60 * time.Second

// pageEnsure makes the page if this device has none: first it asks its
// other devices in Notes for the record (M3) and takes it if one has it;
// only if none has, it makes a new O and a random start epoch for each
// ring (pages.StartEpoch), and says so in Notes. Callers hold both locks;
// the ask lets them go while it waits.
func (s *Service) pageEnsure() error {
	st := s.pg.st
	if st.self != nil {
		return nil
	}
	if err := s.pageAsk(); err != nil {
		return err
	}
	if st.self != nil {
		return nil
	}
	var O [pages.KeySize]byte
	if _, err := rand.Read(O[:]); err != nil {
		return err
	}
	now := s.pageNow()
	rec := pageRecord{O: O[:], Born: now.UnixMilli()}
	for _, r := range pageRings {
		rec.Rings = append(rec.Rings, pageRingRecord{Ring: r, Epoch: pages.StartEpoch(), Removed: pages.Removed{}.Encode(), Start: dayStart(now)})
	}
	st.self = &pageSelf{Rec: rec, Seen: map[pages.Ring]uint32{}, Clock: now.UnixMilli(), Heard: now.Unix()}
	if err := s.pageSave(); err != nil {
		st.self = nil
		return err
	}
	s.pageTellNotes()
	return nil
}

// pageSay is an ask ("send me the record") or an answer that this device
// has none, to the account's other devices over Notes.
type pageSay struct {
	Ask  bool
	None bool
}

func (s *Service) pageSayNotes(m pageSay) {
	if s.pg.say != nil {
		s.pg.say(m)
		return
	}
	notes, ok := s.findNotesDM()
	if !ok || s.mintBarred(notes.ID) != nil {
		return
	}
	s.publishMeta(notes.GroupID, guildMeta{Type: "page_record", PageAsk: m.Ask, PageNone: m.None})
}

// pageSiblings is this account's other current devices in Notes, by leaf.
// known is false when it cannot tell (N8): no Notes on this device yet, no
// MLS, or leaves it cannot read. That is not "no siblings".
func (s *Service) pageSiblings() (sibs []string, known bool) {
	if s.pg.siblings != nil {
		return s.pg.siblings(), true
	}
	notes, ok := s.findNotesDM()
	if !ok || s.mls == nil {
		return nil, false
	}
	own, mine, err := s.ownDeviceLeaves(notes.GroupID)
	if err != nil {
		return nil, false
	}
	var out []string
	for _, l := range own {
		if l.Index == mine {
			continue
		}
		if cert, ok := identity.ParseDeviceCert(l.Credential); ok && s.deviceIsRevoked(cert.DevicePub) {
			continue
		}
		out = append(out, strconv.FormatUint(uint64(l.Index), 10))
	}
	return out, true
}

// pageAsk asks the account's other devices for the record and waits, both
// locks let go, until the record comes (applyPageRecord), every sibling
// says it has none, or askWait passes; then the caller makes a page if
// none came (fix round 4a r2, N4). A silent sibling (Social off, an older
// build, a phone in a drawer) holds this device back for askWait only: if
// it has a page after all, the two are settled by pageRecordWins and the
// loser is kept (lost). A device that has not joined Notes cannot ask and
// makes no page (ErrPageNoNotes, N8).
func (s *Service) pageAsk() error {
	sibs, known := s.pageSiblings()
	if !known {
		return ErrPageNoNotes
	}
	if len(sibs) == 0 {
		return nil // a single-device account: nobody to ask
	}
	ch := make(chan struct{}, 1)
	s.pg.askMu.Lock()
	s.pg.answers, s.pg.askCh = map[string]bool{}, ch
	s.pg.askMu.Unlock()
	wait := s.pg.askWait
	if wait <= 0 {
		wait = pageAskWait
	}
	s.pg.mu.Unlock()
	s.pg.pub.Unlock()
	s.pageSayNotes(pageSay{Ask: true})
	timer := time.NewTimer(wait)
	defer timer.Stop()
	allNone := func(list []string) bool {
		s.pg.askMu.Lock()
		defer s.pg.askMu.Unlock()
		for _, k := range list {
			if !s.pg.answers[k] {
				return false
			}
		}
		return true
	}
	for {
		s.pg.mu.Lock()
		has := s.pg.st != nil && s.pg.st.self != nil
		s.pg.mu.Unlock()
		if has || allNone(sibs) {
			break
		}
		select {
		case <-ch:
			continue
		case <-timer.C:
		}
		break
	}
	s.pg.pub.Lock()
	s.pg.mu.Lock()
	s.pg.askMu.Lock()
	s.pg.askCh = nil
	s.pg.askMu.Unlock()
	return nil
}

// pageAnswered marks a sibling's "none" and wakes an ask.
func (s *Service) pageAnswered(from string, none bool) {
	s.pg.askMu.Lock()
	defer s.pg.askMu.Unlock()
	if none && s.pg.answers != nil {
		s.pg.answers[from] = true
	}
	if s.pg.askCh != nil {
		select {
		case s.pg.askCh <- struct{}{}:
		default:
		}
	}
}

// pageTellNotes puts this device's record in Notes, for the account's other
// devices. A single-device account has nobody to tell.
func (s *Service) pageTellNotes() {
	s.pageMarkUsed()
	rec := s.pg.st.self.Rec.clone()
	if s.pg.notes != nil {
		s.pg.notes(rec)
		return
	}
	notes, ok := s.findNotesDM()
	if !ok || s.mintBarred(notes.ID) != nil {
		return
	}
	s.publishMeta(notes.GroupID, guildMeta{Type: "page_record", PageRec: &rec})
}

// pageMarkUsed sets the record's Used once the page has a store or a
// contact. It never goes back.
func (s *Service) pageMarkUsed() {
	st := s.pg.st
	if len(st.stores) > 0 || len(st.contacts) > 0 {
		st.self.Rec.Used = true
	}
}

// maxPageInbox bounds what waits for the worker; past it the oldest goes
// (a record is sent again at the next change or refresh).
const maxPageInbox = 16

// pageQueue runs f on the page's one worker, off the topic reader:
// applying may wait on a publish in progress (L11).
func (s *Service) pageQueue(f func()) {
	s.pg.inMu.Lock()
	defer s.pg.inMu.Unlock()
	if len(s.pg.inbox) >= maxPageInbox {
		s.pg.inbox = s.pg.inbox[1:]
	}
	s.pg.inbox = append(s.pg.inbox, f)
	if s.pg.working {
		return
	}
	s.pg.working = true
	go func() {
		for {
			s.pg.inMu.Lock()
			if len(s.pg.inbox) == 0 {
				s.pg.working = false
				s.pg.inMu.Unlock()
				return
			}
			next := s.pg.inbox[0]
			s.pg.inbox = s.pg.inbox[1:]
			s.pg.inMu.Unlock()
			next()
		}
	}()
}

// receivePageRecord is a record from another device of this account, over
// the Notes group (receiveGuildMeta checked both).
func (s *Service) receivePageRecord(from string, rec *pageRecord) {
	if !s.socialOn() || !rec.valid() {
		return
	}
	r := rec.clone()
	s.pageQueue(func() { _ = s.applyPageRecordFrom(from, r) })
	s.pageAnswered(from, false)
}

// receivePageSay is an ask or a "none" from another device of this
// account, over the Notes group (receiveGuildMeta checked both).
func (s *Service) receivePageSay(from string, m pageSay) {
	if !s.socialOn() {
		return
	}
	if m.None {
		s.pageAnswered(from, true)
	}
	if m.Ask {
		s.pageQueue(func() { _ = s.answerPageAsk() })
	}
}

// answerPageAsk answers a sibling's ask: the record, or that this device
// has none.
func (s *Service) answerPageAsk() error {
	done, err := s.pageReady()
	if err != nil {
		return err
	}
	defer done()
	if s.pg.st.self == nil {
		s.pageSayNotes(pageSay{None: true})
		return nil
	}
	s.pageTellNotes()
	return nil
}

// applyPageRecord merges another device's record into this one's
// (§3.6). Of two pages made apart, a used one (a store or a contact) wins
// over one that is not; between two of a kind the earlier birth wins; the
// loser's record is kept in a row (M3). Within one page, per ring, the
// removed sets are always merged contact by contact (pages.Merge, H1): the
// higher epoch wins only if its set already holds the merge; otherwise, as
// for one epoch with two sets (the fork of 3.6), the ring heals at
// max(e) + 1 with the merged set. Replaced key ids and stores are united. A
// store can raise nothing here: only Notes can. This device answers any
// record not equal to its own after the merge, and one that changed who is
// shut out, so the device that made the change hears it was taken (rule 3).
func (s *Service) applyPageRecord(in pageRecord) error { return s.applyPageRecordFrom("", in) }

// applyPageRecordFrom is applyPageRecord for a record whose sending device
// is known (its leaf in Notes).
func (s *Service) applyPageRecordFrom(from string, in pageRecord) error {
	done, err := s.pageReady()
	if err != nil {
		return err
	}
	defer done()
	defer s.pageAnswered("", false) // wakes an ask waiting for the record
	if !in.valid() {
		return errors.New("app: page record refused")
	}
	in = in.clone()
	in.canon()
	st := s.pg.st
	if st.self == nil {
		st.self = &pageSelf{Rec: in, Seen: map[pages.Ring]uint32{}, Clock: s.pageNow().UnixMilli(), Heard: s.pageNow().Unix()}
		s.pageAddStores(in.Stores)
		shut := s.pageActsFollow(nil, &st.self.Rec)
		if err := s.pageSave(s.pageStoreOps()...); err != nil {
			return err
		}
		if shut {
			s.pageTellNotes()
		}
		return nil
	}
	cur := &st.self.Rec
	cur.canon()
	if !bytes.Equal(cur.O, in.O) {
		s.pageMarkUsed()
		if pageRecordWins(in, *cur) {
			// The other page is the account's: this device's posts go into it
			// at the next publish. Its own record is kept (M3).
			lost, win := cur.clone(), in.clone()
			carried, err := pageCarryShut(&win, &lost, dayStart(s.pageNow()))
			if err != nil {
				return err
			}
			st.self.Rec = win
			st.self.Heard = s.pageNow().Unix()
			st.self.Seen, st.self.Forks = map[pages.Ring]uint32{}, nil
			st.self.DoorAt, st.self.DoorHigh, st.self.HeadHigh = nil, nil, nil
			for _, ps := range st.stores {
				// What the losing page put on this store is dropped at the
				// next publish (fix round 4a r3, P3).
				if ps.Admitted || len(ps.Slots) > 0 || len(ps.Heads) > 0 {
					ps.Lost = append(ps.Lost, pageLostAlloc{O: bytes.Clone(lost.O), Rooms: slices.Clone(ps.Rooms)})
				}
				ps.reset()
			}
			s.pageAddStores(in.Stores)
			s.pageActsFollow(&lost, &st.self.Rec)
			ops := append(s.pageStoreOps(), s.pageKeepLost(lost)...)
			if err := s.pageSave(ops...); err != nil {
				return err
			}
			if carried {
				s.pageTellNotes()
			}
			return nil
		}
		var ops []pageOpT
		_, had := st.lost[hex.EncodeToString(in.O)]
		if !had {
			ops = s.pageKeepLost(in)
		}
		// Whoever the other page shut out is out of this one from now, not
		// from when that device has taken it over: it may never publish again.
		before := cur.clone()
		carried, cerr := pageCarryShut(cur, &in, dayStart(s.pageNow()))
		if carried {
			s.pageActsFollow(&before, cur)
			st.self.NextRefresh = s.pageNow().Unix()
		}
		if !had {
			s.pageActsLost(cur, &in)
		}
		if carried || !had {
			if err := s.pageSave(ops...); err != nil {
				return err
			}
		}
		s.pageTellNotes() // ours wins: tell the other
		return cerr
	}
	changed, keyed := false, false
	today := dayStart(s.pageNow())
	before := cur.clone()
	for _, ring := range pageRings {
		a, b := cur.ring(ring), in.ring(ring)
		added := false
		for _, k := range b.Replaced {
			if !slices.ContainsFunc(a.Replaced, func(x []byte) bool { return bytes.Equal(x, k) }) {
				a.Replaced = addReplaced(a.Replaced, k)
				added = true
			}
		}
		merged, err := pages.Merge(a.removed(), b.removed())
		if err != nil {
			return err // ErrRemovedFull: this device stops publishing the ring
		}
		me, aT, bT := merged.Encode(), a.removed().Encode(), b.removed().Encode()
		switch {
		case b.Epoch > a.Epoch && bytes.Equal(me, bT):
			a.Epoch, a.Removed, a.Start = b.Epoch, me, b.Start
			changed = true
		case b.Epoch < a.Epoch && bytes.Equal(me, aT):
			// Behind: nothing to take; it is answered below.
		case b.Epoch == a.Epoch && bytes.Equal(aT, bT):
			if a.Start != b.Start {
				// One epoch reached by two roads (L7): the earlier start, so
				// the doors of the epoch are the same bytes on every device.
				a.Start = min(a.Start, b.Start)
				changed = true
			}
		default:
			// The sets differ: a fork at one epoch, or a higher epoch that
			// lacks what this device holds. Both devices heal it the same
			// way, at max(e) + 1 with the merge, so nobody comes back.
			a.Epoch, a.Removed, a.Start = max(a.Epoch, b.Epoch)+1, me, max(a.Start, b.Start)
			changed = true
		}
		if added {
			changed = true
			keyed = keyed || len(merged) >= pages.MaxRemoved
			// A replaced key this device's door of this epoch may still hold
			// (its door was written before it heard): the next epoch (L7).
			if at, ok := st.self.DoorAt[ring]; ok && at == a.Epoch {
				a.Epoch++
				a.Start = today
			}
		}
	}
	if in.Used && !cur.Used {
		cur.Used = true
		changed = true
	}
	if s.pageAddStores(in.Stores) {
		changed = true
	}
	// The keys, united, tied to the stores the record names now (fix
	// round 4b, L1).
	if keys := fitKeys(append(slices.Clone(cur.Keys), in.Keys...), cur.Stores); !pageKeysSame(keys, cur.Keys) {
		cur.Keys = keys
		changed = true
	}
	// Who is shut out changed: the doors must show it, at the next tick.
	shut := s.pageActsFollow(&before, cur)
	if shut {
		st.self.NextRefresh = s.pageNow().Unix()
		changed = true
	}
	if s.pageHeardFrom(from, &in) {
		changed = true
	}
	if s.pageForksHeard(&in) {
		changed = true
	}
	if changed {
		if err := s.pageSave(s.pageStoreOps()...); err != nil {
			return err
		}
	}
	s.pageMarkUsed()
	// Answered only when the merge differs from what came (N3): a record
	// that adds nothing to the sender's gets no answer, so two devices go
	// quiet once both hold the merge. With the removed set full, a new pair
	// key to refuse is answered once: a shut-out (pageAct.Full) waits for it.
	if shut || keyed || !cur.equal(in) {
		s.pageTellNotes()
	}
	return nil
}

// pageRecordWins says whether record a beats record b, two pages made
// apart (M3): a used page beats an unused one; between two of a kind the
// earlier birth, then the lower O.
func pageRecordWins(a, b pageRecord) bool {
	if a.Used != b.Used {
		return a.Used
	}
	if a.Born != b.Born {
		return a.Born < b.Born
	}
	return bytes.Compare(a.O, b.O) < 0
}

// pageKeepLost keeps a losing page's record in a row, the newest
// maxPageLost of them (M3: nothing of a page is lost for good on a merge).
func (s *Service) pageKeepLost(r pageRecord) []pageOpT {
	st := s.pg.st
	id := hex.EncodeToString(r.O)
	rc := r.clone()
	st.lost[id] = &rc
	ops := []pageOpT{pageOp(pkLost, id, &rc)}
	for len(st.lost) > maxPageLost {
		var oldest string
		for k, v := range st.lost {
			if oldest == "" || v.Born < st.lost[oldest].Born {
				oldest = k
			}
		}
		delete(st.lost, oldest)
		ops = append(ops, pageDel(pkLost, oldest))
	}
	return ops
}

// pageAddStores adds stores a record names that this device lacks, not yet
// confirmed: the next publish renews the allocation under A to confirm it.
func (s *Service) pageAddStores(paths []string) bool {
	st := s.pg.st
	added := false
	for _, p := range paths {
		id, err := pageStoreID(p)
		if err != nil || st.stores[id] != nil || len(st.stores) >= maxPageStores {
			continue // at most maxPageStores, whatever records name (L11)
		}
		st.stores[id] = newPageStore(p)
		added = true
	}
	// The record's list unites what it held, what was heard and this
	// device's own stores, in its one form (N3).
	rec := &st.self.Rec
	all := append(slices.Clone(rec.Stores), paths...)
	for _, ps := range st.stores {
		all = append(all, ps.Path)
	}
	before := rec.Stores
	rec.Stores = canonStores(all)
	return added || !slices.Equal(before, rec.Stores)
}

func (s *Service) pageStoreOps() []pageOpT {
	var ops []pageOpT
	for id, ps := range s.pg.st.stores {
		ops = append(ops, pageOp(pkStore, id, ps))
	}
	return ops
}

// ---- the owner's acts ----

// PagePostInput is a new post: text, pictures (any picture chat could
// send; each is cleaned, scaled and previewed as chat does), and a life
// (zero keeps it).
type PagePostInput struct {
	Text     string
	Pictures [][]byte
	Life     time.Duration
	// Unheard is the person's yes to ErrPageUnheard: post although this
	// device may not have heard of a shut-out. Never set without asking.
	Unheard bool `json:"unheard,omitempty"`
}

// PagePostView is one of this page's posts as its owner sees it.
type PagePostView struct {
	ID       string        `json:"id"`
	At       int64         `json:"at"`
	Text     string        `json:"text"`
	Pictures []pages.Media `json:"pictures,omitempty"`
	Expires  int64         `json:"expires,omitempty"`
}

// PagePost puts a post on the page: kept here first, then published to
// every store. A store that cannot be reached now gets it at the next
// publish or the daily refresh; the error says so, and the post is kept.
func (s *Service) PagePost(ctx context.Context, in PagePostInput) (string, error) {
	var ask bool
	defer func() { s.pageAskAfter(ask) }() // after the locks are let go
	done, err := s.pageReady()
	if err != nil {
		return "", err
	}
	defer done()
	if err := s.pageEnsure(); err != nil {
		return "", err
	}
	if s.pageAskFirst(ctx, in.Unheard) {
		ask = true
		return "", ErrPageUnheard
	}
	if len(s.pg.st.posts) >= pages.MaxPosts {
		return "", pages.ErrTooMany
	}
	if len(in.Pictures) > pages.MaxMedia {
		return "", pages.ErrTooMany
	}
	now := s.pageNow()
	it := pages.Item{ID: pages.NewID(), At: now.Unix(), Text: domain.CleanBody(in.Text)}
	if in.Life > 0 {
		it.Exp = now.Add(in.Life).Unix()
	}
	var blobs []pageBlob
	for _, raw := range in.Pictures {
		m, bs, err := s.pagePicture(raw)
		if err != nil {
			return "", err
		}
		it.Media = append(it.Media, m)
		blobs = append(blobs, bs...)
	}
	if err := pageChunkOK(pages.Chunk{Items: []pages.Item{it}}); err != nil {
		return "", err
	}
	p := &pagePost{Item: it, Rev: s.pageRev()}
	s.pg.st.posts[it.ID] = p
	if _, _, err := s.pageChunks(pages.RingPage); err != nil {
		delete(s.pg.st.posts, it.ID) // past what a room holds (L4)
		return "", err
	}
	for _, b := range blobs {
		if err := s.store.PageBlobPut(b.name, b.data); err != nil {
			delete(s.pg.st.posts, it.ID)
			return "", err
		}
	}
	if err := s.pageSave(pageOp(pkPost, it.ID, p)); err != nil {
		delete(s.pg.st.posts, it.ID)
		return "", err
	}
	return it.ID, s.pagePublish(ctx, false)
}

// PageEdit changes a post's text. Its pictures, time and life stay.
func (s *Service) PageEdit(ctx context.Context, id, text string) error {
	return s.pageEdit(ctx, id, text, false)
}

// PageEditUnheard is PageEdit with the person's yes to ErrPageUnheard: new
// words are published as a post's are.
func (s *Service) PageEditUnheard(ctx context.Context, id, text string) error {
	return s.pageEdit(ctx, id, text, true)
}

func (s *Service) pageEdit(ctx context.Context, id, text string, unheard bool) error {
	var ask bool
	defer func() { s.pageAskAfter(ask) }()
	done, err := s.pageReady()
	if err != nil {
		return err
	}
	defer done()
	p := s.pg.st.posts[id]
	if p == nil {
		return ErrPageNoPost
	}
	if s.pageAskFirst(ctx, unheard) {
		ask = true
		return ErrPageUnheard
	}
	it := p.Item
	it.Text = domain.CleanBody(text)
	if err := pageChunkOK(pages.Chunk{Items: []pages.Item{it}}); err != nil {
		return err
	}
	np := &pagePost{Item: it, Rev: s.pageRev(p.Rev)}
	s.pg.st.posts[id] = np
	if _, _, err := s.pageChunks(pages.RingPage); err != nil {
		s.pg.st.posts[id] = p // past what a room holds (L4)
		return err
	}
	if err := s.pageSave(pageOp(pkPost, id, np)); err != nil {
		s.pg.st.posts[id] = p
		return err
	}
	return s.pagePublish(ctx, false)
}

// PageErase erases a post: its rows and pictures leave this device's file,
// and each store is asked to delete it (§6.3). What is kept is its id and
// the erase's revision, so a device that still holds it erases it too.
func (s *Service) PageErase(ctx context.Context, id string) error {
	done, err := s.pageReady()
	if err != nil {
		return err
	}
	defer done()
	p := s.pg.st.posts[id]
	if p == nil {
		return ErrPageNoPost
	}
	if err := s.pageEraseLocal(id, s.pageRev(p.Rev)); err != nil {
		return err
	}
	return s.pagePublish(ctx, false)
}

// pageEraseLocal drops a post here, keeps its tombstone, and scrubs.
func (s *Service) pageEraseLocal(id string, rev int64) error {
	st := s.pg.st
	rev = pageGoneDay(rev)
	g := &pageGone{Rev: rev, At: rev / 1000}
	if p := st.posts[id]; p != nil {
		g.Exp = p.Item.Exp
	}
	if err := s.pageSave(pageDel(pkPost, id), pageOp(pkGone, id, g)); err != nil {
		return err
	}
	delete(st.posts, id)
	st.gone[id] = g
	return s.pageKeepBlobs()
}

// pageKeepBlobs drops every picture no kept post names, and empties the
// write-ahead log of what went.
func (s *Service) pageKeepBlobs() error {
	if _, err := s.store.PageBlobsKeep(s.pageBlobNames()); err != nil {
		return err
	}
	s.store.PageScrub()
	return nil
}

// pageBlobNames is every name the picture table keeps: the pictures and
// previews of kept posts, the card's picture, and the sealed older chunks
// of the current content (so a chunk that did not change is the same
// object at every publish, L2 and L5).
func (s *Service) pageBlobNames() []string {
	var out []string
	for _, name := range s.pg.st.self.Chunks {
		out = append(out, name)
	}
	for _, p := range s.pg.st.posts {
		for _, m := range p.Item.Media {
			out = append(out, m.Blob)
			if m.Pv != nil {
				out = append(out, m.Pv.Blob)
			}
		}
	}
	if c := s.pg.st.self.Card; c != nil && c.Pic != nil {
		out = append(out, c.Pic.Blob)
	}
	return out
}

// pageExpire drops posts past their life, as erasing does but with no
// tombstone: every device drops them at the same time.
func (s *Service) pageExpire() error {
	now := s.pageNow().Unix()
	var ops []pageOpT
	for id, p := range s.pg.st.posts {
		if p.Item.Exp != 0 && p.Item.Exp <= now {
			ops = append(ops, pageDel(pkPost, id))
			delete(s.pg.st.posts, id)
		}
	}
	ops = append(ops, s.pageGonePrune(now)...)
	if len(ops) == 0 {
		return nil
	}
	if err := s.pageSave(ops...); err != nil {
		return err
	}
	return s.pageKeepBlobs()
}

// pageGonePrune forgets erases only while the owner slot has no room for
// them all (fix round 4a r3, residual a): past MaxOwnerItems, counting the
// kept posts, the oldest erases whose posts would have expired by now go,
// and no other. An erase of a post with no end, or one this device never
// held, is kept: forgetting it would let a device that was away put the
// post back.
func (s *Service) pageGonePrune(now int64) []pageOpT {
	st := s.pg.st
	over := len(st.gone) + len(st.posts) - pages.MaxOwnerItems
	if over <= 0 {
		return nil
	}
	var old []string
	for id, g := range st.gone {
		if g.expired(now) {
			old = append(old, id)
		}
	}
	sort.Slice(old, func(i, j int) bool {
		if a, b := st.gone[old[i]].Rev, st.gone[old[j]].Rev; a != b {
			return a < b
		}
		return old[i] < old[j]
	})
	var ops []pageOpT
	for _, id := range old[:min(over, len(old))] {
		ops = append(ops, pageDel(pkGone, id))
		delete(st.gone, id)
	}
	return ops
}

// PageSetCard sets what every contact sees: a name and a note.
func (s *Service) PageSetCard(ctx context.Context, name, note string) error {
	return s.pageSetCard(ctx, name, note, false)
}

// PageSetCardUnheard is PageSetCard with the person's yes to ErrPageUnheard:
// a shut-out covers the card too, so a new one is published as a post is.
func (s *Service) PageSetCardUnheard(ctx context.Context, name, note string) error {
	return s.pageSetCard(ctx, name, note, true)
}

func (s *Service) pageSetCard(ctx context.Context, name, note string, unheard bool) error {
	var ask bool
	defer func() { s.pageAskAfter(ask) }() // after the locks are let go
	done, err := s.pageReady()
	if err != nil {
		return err
	}
	defer done()
	if err := s.pageEnsure(); err != nil {
		return err
	}
	if s.pageAskFirst(ctx, unheard) {
		ask = true
		return ErrPageUnheard
	}
	c := &pages.Card{Name: name, Note: note}
	if err := pageChunkOK(pages.Chunk{Card: c}); err != nil {
		return err
	}
	self := s.pg.st.self
	was, wasRev := self.Card, self.CardRev
	self.Card, self.CardRev = c, s.pageRev(wasRev)
	if err := s.pageSave(); err != nil {
		self.Card, self.CardRev = was, wasRev
		return err
	}
	return s.pagePublish(ctx, false)
}

// PagePosts is this page's posts, newest first.
func (s *Service) PagePosts() ([]PagePostView, error) {
	done, err := s.pageView()
	if err != nil {
		return nil, err
	}
	defer done()
	var out []PagePostView
	for _, p := range s.pageLive() {
		out = append(out, PagePostView{ID: p.Item.ID, At: p.Item.At, Text: p.Item.Text, Pictures: p.Item.Media, Expires: p.Item.Exp})
	}
	return out, nil
}

// PagePicture opens one of this page's own pictures (or previews) by the
// name its Media gives.
func (s *Service) PagePicture(m pages.Media) ([]byte, error) {
	done, err := s.pageView()
	if err != nil {
		return nil, err
	}
	defer done()
	blob, ok, err := s.store.PageBlobGet(m.Blob)
	if err != nil || !ok {
		return nil, errors.Join(ErrPageNoPost, err)
	}
	return pages.OpenPicture(blob, m)
}

// pageLive is the posts not past their life, newest first.
func (s *Service) pageLive() []*pagePost {
	now := s.pageNow().Unix()
	var out []*pagePost
	for _, p := range s.pg.st.posts {
		if p.Item.Exp == 0 || p.Item.Exp > now {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Item.At != out[j].Item.At {
			return out[i].Item.At > out[j].Item.At
		}
		return out[i].Item.ID < out[j].Item.ID
	})
	return out
}

// ---- contacts ----

func contactKey(id pages.ContactID) string { return base64.RawURLEncoding.EncodeToString(id[:]) }

// pageAddContact puts a contact in the table (slice 5's redeeming calls it).
// Adding starts no epoch: the contact's row is added to the current doors
// (§3.7).
func (s *Service) pageAddContact(id pages.ContactID, P [pages.KeySize]byte, met bool) error {
	st := s.pg.st
	cur, had := st.contacts[contactKey(id)]
	if !had && len(st.contacts) >= pages.MaxOwnerContacts {
		return pages.ErrTooMany // the owner slot holds no more (L4)
	}
	c := pages.OwnerContact{ID: contactKey(id), Pair: base64.RawURLEncoding.EncodeToString(P[:]), Rev: s.pageRev(cur.Rev), Met: met}
	if err := s.pageSave(pageOp(pkContact, c.ID, c)); err != nil {
		return err
	}
	st.contacts[c.ID] = c
	return nil
}

// pageRepair takes a contact's re-pair (§3.8; the note itself is slice 7):
// the new pair key replaces the old in the table, the old key's
// MemberKeyID goes into each ring's record, both rings start a new epoch,
// and the record goes to Notes before anything is published, so no device
// of the account writes a door of the new epoch with the old key.
//
// The contact's door slots bound before are let go (slice 5, N3): a
// contact who re-pairs because it made a new page is read again, from
// the slots its new grant gives (g, when the re-pair came by code) or, with
// none, the first two whose doors open with the new pair key. A re-pair
// is authenticated (the pair key), so this does not open M2 again. What
// its doors named stays, each key to its own age (N1).
func (s *Service) pageRepair(ctx context.Context, id pages.ContactID, newP [pages.KeySize]byte) error {
	return s.pageRepairWith(ctx, id, newP, nil)
}

func (s *Service) pageRepairWith(ctx context.Context, id pages.ContactID, newP [pages.KeySize]byte, g *pages.Grant) error {
	st := s.pg.st
	c, ok := st.contacts[contactKey(id)]
	if !ok {
		return ErrPageNoPost
	}
	_, oldP, ok := c.ContactKey()
	if !ok {
		return errors.New("app: page contact damaged")
	}
	if oldP == newP {
		return pages.ErrSamePair
	}
	for _, other := range st.contacts {
		if _, p, ok := other.ContactKey(); ok && p == newP {
			return pages.ErrSamePair
		}
	}
	old := pages.MemberKeyID(oldP)
	c.Pair = base64.RawURLEncoding.EncodeToString(newP[:])
	c.Rev = s.pageRev(c.Rev)
	today := dayStart(s.pageNow())
	for _, ring := range pageRings {
		rr := st.self.Rec.ring(ring)
		rr.Replaced = addReplaced(rr.Replaced, old[:])
		rr.Epoch++
		rr.Start = today
	}
	cl := &pageClaim{Grant: g}
	if old := st.claims[c.ID]; old != nil {
		cl.Name = old.Name
		cl.Stores, cl.Changed, cl.At = old.Stores, old.Changed, old.At
		cl.Meter, cl.MeterDay = old.Meter, old.MeterDay
	}
	if err := s.pageSave(pageOp(pkContact, c.ID, c), pageOp(pkClaim, c.ID, cl)); err != nil {
		return err
	}
	st.contacts[c.ID] = c
	st.claims[c.ID] = cl
	s.pageReadForget(c.ID)
	s.pageTellNotes()
	return s.pagePublish(ctx, false)
}

// members is the door's members for a ring: every contact that has not
// left. The removed set leaves the shut-out ones out.
func (s *Service) pageMembers() []pages.Member {
	var out []pages.Member
	for _, c := range s.pg.st.contacts {
		if c.Gone {
			continue
		}
		id, P, ok := c.ContactKey()
		if !ok {
			continue
		}
		out = append(out, pages.Member{ID: id, Pair: P})
	}
	sort.Slice(out, func(i, j int) bool { return bytes.Compare(out[i].ID[:], out[j].ID[:]) < 0 })
	return out
}

// pageTurnClock starts a ring's clock epoch (§3.6: every 30 days) and says
// so in Notes.
func (s *Service) pageTurnClock() bool {
	now := s.pageNow()
	turned := false
	for _, ring := range pageRings {
		rr := s.pg.st.self.Rec.ring(ring)
		if now.Unix()-rr.Start >= pageEpochDays*86400 {
			rr.Epoch++
			rr.Start = dayStart(now)
			turned = true
		}
	}
	return turned
}

// pageChunkOK checks a chunk as a reader will: pages.ParseChunk takes only
// valid content in its one encoding.
func pageChunkOK(c pages.Chunk) error {
	js, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = pages.ParseChunk(js)
	return err
}
