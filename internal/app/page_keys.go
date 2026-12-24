package app

import (
	"bytes"
	"cmp"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/pagenet"
	"github.com/ZahakJ/concord/internal/pages"
)

// Slice 4b: the store's token key id and node id in every door, what a
// contact compares, and the warnings (SOCIAL §10, "Required before the
// token switch is offered to people", and "Slice 4b as built").
//
// Every door this device writes names, in its sealed notice, the page's
// stores from the Notes record, each with the token key id the account's
// devices took there (pages.EncodeNotice). A contact's door, read by slice
// 5, is handed to PageContactDoor, which opens its notice with the pair
// key and keeps what it names. The comparisons are over what the record,
// this device's token ways and the contacts' latest doors name.

// The kinds of PageWarning. Each has one fixed text (pageWarnText).
const (
	// PageWarnKeyMismatch: one of this page's stores is named with another
	// token key id, by a contact's door or by another of the account's
	// devices. The token's way for that store waits (no step is taken)
	// until the person goes on (PageTokenGo) or cancels it.
	PageWarnKeyMismatch = "key-mismatch"
	// PageWarnKeySplit: two contacts' doors name different token key ids
	// for one store this page does not hold a token key for.
	PageWarnKeySplit = "key-split"
	// PageWarnKeyChanged: a contact's door named one token key id for a
	// store and a later door of that contact another (Store is the
	// store). Rotation is not built (slice 2b as built, item 9). Also a
	// door that opens with a contact's pair key but is signed by another
	// key than the contact's doors taken before (fix round 4b, M2; Store
	// is empty): it changes nothing.
	PageWarnKeyChanged = "key-changed"
	// PageWarnStoreAlone: no contact's door names, with a real key id, a
	// store this page holds a token key for: nobody can compare the key
	// (fix round 4b, M3: a contact admitted there by code names no key).
	PageWarnStoreAlone = "store-alone"
	// PageWarnKeyUnknown: the token's way holds a token whose key id it
	// cannot say (a state written before 4b). It is not spent.
	PageWarnKeyUnknown = "key-unknown"
	// PageWarnKeyUnnamed: the token's way waits until a door this page
	// put on another of its stores names the way's key (slice 5, N2), so
	// contacts can compare it before the token is spent.
	PageWarnKeyUnnamed = "key-unnamed"
)

var pageWarnText = map[string]string{
	PageWarnKeyMismatch: "Another page names a different token key for one of your stores. " +
		"Its operator may be giving each person a key of their own, and could then tell which page is yours. " +
		"Your token for this store waits until you go on or cancel it.",
	PageWarnKeySplit: "Two of your contacts were given different token keys for one store. " +
		"Its operator may be giving each person a key of their own, and could then tell their pages apart.",
	PageWarnKeyChanged: "A contact's store changed its token key, or a contact's door came signed by a new key. " +
		"Neither changes yet, so a store's operator may be giving out keys one person at a time.",
	PageWarnStoreAlone: "None of your contacts names this store with its token key, so nobody can check yours. " +
		"There, your page may hide among no other pages at all.",
	PageWarnKeyUnknown: "This store's token cannot be checked against your contacts, so it is not used. " +
		"Cancel it and ask the store's operator for a new code.",
	PageWarnKeyUnnamed: "This store's token waits until your page on another store names its key, so your contacts can check it. " +
		"It goes on once one of your other stores takes your page.",
}

// PageWarning is one warning for the Social screen: its kind, the store
// it is about (its node id), the fixed text, and the contacts whose doors
// gave rise to it.
type PageWarning struct {
	Kind     string   `json:"kind"`
	Store    string   `json:"store"`
	Text     string   `json:"text"`
	Contacts []string `json:"contacts,omitempty"`
}

var (
	// ErrPageOldDoor is a contact's door below one already taken from that
	// slot, or past its expiry: what it names changes nothing.
	ErrPageOldDoor = errors.New("that door is older than one already read: it changes nothing")
	// ErrPageNoContact is a door handed in for someone not in the contact
	// table.
	ErrPageNoContact = errors.New("that is not one of your contacts")
	// ErrPageNotHeld is PageTokenGo on a store whose token is not waiting
	// on a mismatch.
	ErrPageNotHeld = errors.New("this store's token is not waiting on a warning")
	// ErrPageNoStore is a store the page does not use.
	ErrPageNoStore = errors.New("your page does not use that store")
	// ErrPageOwnDoor is one of this page's own doors (or of a page that
	// lost to it) handed in as a contact's: it opens with the pair key too,
	// and is never taken (fix round 4b, M2).
	ErrPageOwnDoor = errors.New("that door is your own page's, not your contact's")
	// ErrPageDoorMoved is a contact's door signed by another key than the
	// doors of that contact taken before: it changes nothing, and the
	// contact is shown as key-changed (fix round 4b, M2).
	ErrPageDoorMoved = errors.New("that door is signed by another key than your contact's doors: it changes nothing")
	// ErrPageTokenNotYet is the token's way asked for before this build
	// reads contacts' doors (fix round 4b, L6): until slice 5, nothing
	// could compare its key.
	ErrPageTokenNotYet = errors.New("a store's token cannot be used yet: this version does not read your contacts' doors")
	// ErrPageTokenAlone is a CS2 code for a page with no other store that
	// holds it (slice 5, N2): the way's key would be in no door before the
	// token is spent, so no contact could check it. Add a store by an
	// ordinary code first.
	ErrPageTokenAlone = errors.New("a store's token needs another store that already holds your page, so your contacts can check its key first")
)

// pageTokenWayOffered is the gate on the token's way (fix round 4b, L6):
// false refuses PageAddStore with a CS2 code and every step of a way.
// Slice 5 reads contacts' doors (PageContactPage hands each to
// PageContactDoor) and holds the conditions SOCIAL §10 set for it (N1,
// N2, N3, N5 and the rest of L2: "Slice 5 as built"), so it is true.
const pageTokenWayOffered = true

func (s *Service) pageTokenWayOpen() bool { return pageTokenWayOffered && !s.pg.tokenWayShut }

// pageClaimLife is how long what a contact's door named counts (fix round
// 4b, L3): a little past an epoch, after which every page writes a new
// door. A contact whose doors stopped coming names nothing.
const pageClaimLife = 35 * 24 * time.Hour

// pageKeyNameAfter and pageKeyNameSpread: a token key this device's way
// took is named in the doors at a refresh brought to a random time
// pageKeyNameAfter to pageKeyNameAfter+pageKeyNameSpread after the fetch
// (fix round 4b, M4): not at the fetch, so the door's rewrite is not the
// token session's moment, and before the earliest spend (the issue comes
// at least pagenet.IssueGap after the fetch, the spend at least
// pagenet.SpendFloor after the issue), so contacts whose ways run at the
// same time see it before either spends.
const (
	pageKeyNameAfter  = 10 * time.Minute
	pageKeyNameSpread = time.Hour
)

// pageClaim is what a contact's doors name: the contact's door slots,
// bound at its first doors, each with the version last taken from it (no
// door at or below the highest of them is taken, from any slot: fix round
// 4b, M1), the stores the last door named, each store whose key id changed
// between two of its doors, with the key id before, when the last door
// was taken, and Moved: a door that opened with the pair key came from a
// slot not bound (M2).
//
// Slice 5: Stores is a union (N1). Each non-zero key a door named is kept,
// with the time of the last door that named it, until pageClaimLife after
// that, whatever later doors name; zeros are what the last door named.
// So a store that serves an older door, of any slot and from any store,
// cannot clear a key-mismatch within the claim's life. Grant is what the
// contact sent when the two connected (§3.7): its door slots, which bind
// the claim from the start (N4), its stores, token keys and reach. Seen
// is the last page taken from each ring (pages.Seen, by ring), and
// Meter/MeterDay what this device fetched for the contact today.
type pageClaim struct {
	Doors    map[string]uint64     `json:"doors"`
	Stores   []pageKey             `json:"stores,omitempty"`
	Changed  []pageKey             `json:"changed,omitempty"`
	At       int64                 `json:"at"`
	Moved    bool                  `json:"moved,omitempty"`
	Grant    *pages.Grant          `json:"grant,omitempty"`
	Seen     map[string]pages.Seen `json:"seen,omitempty"`
	Meter    int64                 `json:"meter,omitempty"`
	MeterDay int64                 `json:"meterDay,omitempty"`
	// Sticky/StickyDay is the store this device reads the contact from
	// that UTC day, CmpDay the day its daily compare ran (fix round 5 r2,
	// M-3): kept so a restart neither draws another store nor compares
	// again that day.
	Sticky    string `json:"sticky,omitempty"`
	StickyDay int64  `json:"stickyDay,omitempty"`
	CmpDay    int64  `json:"cmpDay,omitempty"`
	// Name is the one on their card when it was last read.
	Name string `json:"name,omitempty"`
}

// bound is the contact's door slots its grant gave (hex), or nil for a
// contact connected before slice 5, whose slots are bound at its first
// doors (4b, M2).
func (cl *pageClaim) bound() []string {
	if cl.Grant == nil {
		return nil
	}
	var out []string
	for _, r := range pageRings {
		sl := cl.Grant.Door(r)
		out = append(out, hex.EncodeToString(sl[:]))
	}
	return out
}

// maxClaimDoors is how many door slots a contact is bound to: its two
// doors (card and page ring), the first two slots whose doors opened with
// the pair key (fix round 4b, M2). Only the contact and this account hold
// the pair key, and this account's own doors are refused (ErrPageOwnDoor),
// so only the contact can make a door that is taken; a door from a third
// slot (another page of the contact's) changes nothing.
const maxClaimDoors = 2

// high is the highest version taken from any of the contact's slots.
func (cl *pageClaim) high() (uint64, bool) {
	var h uint64
	for _, v := range cl.Doors {
		h = max(h, v)
	}
	return h, len(cl.Doors) > 0
}

// pageFresh says whether something a contact's door named at at still
// counts (L3).
func (s *Service) pageFresh(at int64) bool {
	return at > s.pageNow().Add(-pageClaimLife).Unix()
}

// claimFresh says whether the claim's last door still counts (L3).
func (s *Service) claimFresh(cl *pageClaim) bool { return s.pageFresh(cl.At) }

// claimKeyFresh says whether one key the contact named still counts: each
// key ages from the last door that named it (slice 5, N1). A key with no
// time of its own (a claim from 4b) ages with the claim.
func (s *Service) claimKeyFresh(cl *pageClaim, k pageKey) bool {
	at := k.At
	if at == 0 {
		at = cl.At
	}
	return s.pageFresh(at)
}

var zeroKey = make([]byte, pages.TokenKeyIDSize)

func pageNodeOK(n string) bool {
	id, err := peer.Decode(n)
	return err == nil && len(id) > 0 && len(id) <= pages.MaxNodeID
}

func pageKeyEqual(a, b pageKey) bool { return a.Node == b.Node && bytes.Equal(a.Key, b.Key) }

func pageKeyCompare(a, b pageKey) int {
	if c := strings.Compare(a.Node, b.Node); c != 0 {
		return c
	}
	return bytes.Compare(a.Key, b.Key)
}

// pageKeysSame says two key lists are the same, times too.
func pageKeysSame(a, b []pageKey) bool {
	return slices.EqualFunc(a, b, func(x, y pageKey) bool { return pageKeyEqual(x, y) && x.At == y.At })
}

// canonKeys is a key list's one form: valid entries only, sorted by node
// then key, no duplicate (two copies of a key keep the later At). Nothing
// is cut: a record's keys are fitted to its stores by fitKeys.
func canonKeys(list []pageKey) []pageKey {
	var out []pageKey
	for _, k := range list {
		if pageNodeOK(k.Node) && len(k.Key) == pages.TokenKeyIDSize {
			out = append(out, pageKey{Node: k.Node, Key: bytes.Clone(k.Key), At: max(k.At, 0)})
		}
	}
	slices.SortFunc(out, pageKeyCompare)
	var res []pageKey
	for _, k := range out {
		if n := len(res); n > 0 && pageKeyEqual(res[n-1], k) {
			res[n-1].At = max(res[n-1].At, k.At)
			continue
		}
		res = append(res, k)
	}
	return res
}

// fitKeys is a record's keys tied to its stores (fix round 4b, L1): a key
// for a store the record does not name is dropped, and past
// pages.MaxNoticeStores the newest key of each store is kept first, then
// the newest of the rest. Every device fits one list the same way.
func fitKeys(keys []pageKey, stores []string) []pageKey {
	ids := map[string]bool{}
	for _, p := range stores {
		if id, err := pageStoreID(p); err == nil {
			ids[id] = true
		}
	}
	var in []pageKey
	for _, k := range canonKeys(keys) {
		if ids[k.Node] {
			in = append(in, k)
		}
	}
	if len(in) <= pages.MaxNoticeStores {
		return in
	}
	by := slices.Clone(in)
	slices.SortStableFunc(by, func(a, b pageKey) int {
		if a.At != b.At {
			return cmp.Compare(b.At, a.At)
		}
		return pageKeyCompare(a, b)
	})
	var keep, rest []pageKey
	seen := map[string]bool{}
	for _, k := range by {
		if seen[k.Node] {
			rest = append(rest, k)
			continue
		}
		seen[k.Node] = true
		keep = append(keep, k)
	}
	keep = append(keep, rest...)
	keep = keep[:pages.MaxNoticeStores]
	slices.SortFunc(keep, pageKeyCompare)
	return keep
}

// pageNotice is the notice every door of this page carries: the record's
// stores, each with every token key id the record holds for it, or zeros
// for a store with none (admitted by code, or a token still on its way).
//
// Past pages.MaxNoticeStores the cut is fair (slice 5, the rest of L2):
// each store's newest key (or its zeros) goes in first, then the newest of
// the rest, so one store with seven or more keys cannot push another store
// out. Then the claims are sorted, so the notice is the same on every
// device whatever the record's order.
func (s *Service) pageNotice() []byte {
	rec := &s.pg.st.self.Rec
	type cand struct {
		c  pages.StoreClaim
		at int64
	}
	var first, rest []cand
	for _, p := range rec.Stores {
		id, err := pageStoreID(p)
		if err != nil {
			continue
		}
		node, err := peer.Decode(id)
		if err != nil {
			continue
		}
		var mine []cand
		for _, k := range rec.Keys {
			if k.Node == id {
				mine = append(mine, cand{pages.StoreClaim{Node: []byte(node), Key: [pages.TokenKeyIDSize]byte(k.Key)}, k.At})
			}
		}
		if len(mine) == 0 {
			first = append(first, cand{c: pages.StoreClaim{Node: []byte(node)}})
			continue
		}
		slices.SortStableFunc(mine, func(a, b cand) int {
			if a.at != b.at {
				return cmp.Compare(b.at, a.at)
			}
			return bytes.Compare(a.c.Key[:], b.c.Key[:])
		})
		first = append(first, mine[0])
		rest = append(rest, mine[1:]...)
	}
	slices.SortStableFunc(rest, func(a, b cand) int {
		if a.at != b.at {
			return cmp.Compare(b.at, a.at)
		}
		if c := bytes.Compare(a.c.Node, b.c.Node); c != 0 {
			return c
		}
		return bytes.Compare(a.c.Key[:], b.c.Key[:])
	})
	var cs []pages.StoreClaim
	for _, c := range append(first, rest...) {
		if len(cs) == pages.MaxNoticeStores {
			break
		}
		cs = append(cs, c.c)
	}
	slices.SortFunc(cs, func(a, b pages.StoreClaim) int {
		if c := bytes.Compare(a.Node, b.Node); c != 0 {
			return c
		}
		return bytes.Compare(a.Key[:], b.Key[:])
	})
	b, err := pages.EncodeNotice(cs)
	if err != nil {
		return nil
	}
	return b
}

// pageKeyAdd puts the key id this device's token way took for a store
// into the record; true if the record changed. The caller saves it and
// tells Notes.
func (s *Service) pageKeyAdd(id string, key []byte) bool {
	if len(key) != pages.TokenKeyIDSize {
		return false
	}
	rec := &s.pg.st.self.Rec
	if slices.ContainsFunc(rec.Keys, func(k pageKey) bool { return k.Node == id && bytes.Equal(k.Key, key) }) {
		return false
	}
	keys := fitKeys(append(slices.Clone(rec.Keys), pageKey{Node: id, Key: key, At: s.pageNow().Unix()}), rec.Stores)
	if pageKeysSame(keys, rec.Keys) {
		return false
	}
	rec.Keys = keys
	return true
}

// pageKeyTaken puts the key id into the record, which goes to Notes, so
// every device's doors name it.
func (s *Service) pageKeyTaken(id string, key []byte) {
	if s.pageKeyAdd(id, key) && s.pageSave() == nil {
		s.pageTellNotes()
	}
}

// pageWayKey is the key id this device's way holds for a store, learnt
// before or after a step. A new one is named in the doors at a refresh
// brought to a random time after now (M4): the next refresh is moved to
// it, if later.
func (s *Service) pageWayKey(ps *pageStore, k []byte) {
	if bytes.Equal(ps.Key, k) {
		return
	}
	ps.Key = bytes.Clone(k)
	n, err := rand.Int(rand.Reader, big.NewInt(int64(pageKeyNameSpread)))
	if err != nil {
		n = big.NewInt(int64(pageKeyNameSpread / 2))
	}
	ps.KeyAt = s.pageNow().Add(pageKeyNameAfter + time.Duration(n.Int64())).Unix()
	s.pageKeyRefreshAt()
}

// pageKeyRefreshAt brings the next refresh to the earliest time a way's
// key is to be named, if that is sooner.
//
// A way held until its key is in a door (PageWarnKeyUnnamed, N2) brings
// it to within pageUnnamedRetry, so the doors go out again soon.
func (s *Service) pageKeyRefreshAt() {
	self := s.pg.st.self
	bring := func(at int64) {
		if self.NextRefresh == 0 || at < self.NextRefresh {
			self.NextRefresh = at
		}
	}
	for _, ps := range s.pg.st.stores {
		if ps.KeyAt > 0 {
			bring(ps.KeyAt)
		}
		if ps.Token && ps.Held == PageWarnKeyUnnamed {
			bring(s.pageNow().Add(pageUnnamedRetry).Unix())
		}
	}
}

// pageUnnamedRetry is how soon the doors go out again while a way waits
// for its key to be in one (N2).
const pageUnnamedRetry = time.Hour

// pageWayPub keeps the token key the way holds, in its blind RSA
// encoding, for the grant (§3.7): a contact given a code for the store
// takes it from there instead of fetching it (contactKey).
func (s *Service) pageWayPub(dev pageDevice, ps *pageStore) {
	if kp, ok, err := dev.TokenKey(); err == nil && ok && len(kp) <= pages.MaxGrantKey {
		ps.KeyPub = bytes.Clone(kp)
	}
}

// pageNameKeys, at a refresh, puts into the record every way's key whose
// time has come; true if the record changed.
func (s *Service) pageNameKeys() bool {
	now := s.pageNow().Unix()
	changed := false
	for id, ps := range s.pg.st.stores {
		if ps.KeyAt > 0 && now >= ps.KeyAt {
			ps.KeyAt = 0
			if s.pageKeyAdd(id, ps.Key) {
				changed = true
			}
		}
	}
	return changed
}

// pageKeyOthers is every other token key id than key named for the store
// id: by the record (another of the account's devices) or by a contact's
// latest door that still counts. Zeros (a store that admitted by code) are
// not a key.
func (s *Service) pageKeyOthers(id string, key []byte) [][]byte {
	st := s.pg.st
	var out [][]byte
	add := func(k pageKey) {
		if k.Node == id && !bytes.Equal(k.Key, zeroKey) && !bytes.Equal(k.Key, key) &&
			!slices.ContainsFunc(out, func(x []byte) bool { return bytes.Equal(x, k.Key) }) {
			out = append(out, bytes.Clone(k.Key))
		}
	}
	for _, k := range st.self.Rec.Keys {
		add(k)
	}
	for cid, cl := range st.claims {
		if c, ok := st.contacts[cid]; !ok || c.Gone || s.pageContactShut(cid) {
			continue
		}
		for _, k := range cl.Stores {
			if s.claimKeyFresh(cl, k) {
				add(k)
			}
		}
	}
	slices.SortFunc(out, bytes.Compare)
	return out
}

// pageKeyMismatch says whether anything names another token key id for
// the store id than key that the person has not gone on past.
func (s *Service) pageKeyMismatch(id string, key []byte, ps *pageStore) bool {
	others := s.pageKeyOthers(id, key)
	if len(others) == 0 {
		return false
	}
	if !bytes.Equal(ps.KeyOK, key) {
		return true
	}
	for _, o := range others {
		if !slices.ContainsFunc(ps.KeyOKWith, func(x []byte) bool { return bytes.Equal(x, o) }) {
			return true // a key named since the person went on (L5)
		}
	}
	return false
}

// pageTokenHeld compares the token key id of a store's way with what the
// record and the contacts name, before a step: true holds the way (no
// step is taken). A key not yet taken has nothing to compare, and its
// fetch spends nothing. A key named otherwise holds it, unless the person
// chose to go on with that key past those keys (PageTokenGo); a key named
// since holds it again. A token whose key id cannot be said holds it for
// good (PageWarnKeyUnknown). Slice 5 (N2, N5): once the key's naming
// time has come, the way also waits until a door on another of the
// page's stores names it (PageWarnKeyUnnamed); before that time the
// way's steps run (the fetch and the issue: the spend comes at least
// pagenet.IssueGap+SpendFloor after the fetch, past the naming time).
func (s *Service) pageTokenHeld(id string, ps *pageStore) bool {
	dev, err := s.pageDev(ps.Path)
	if err != nil {
		return true
	}
	k, ok, err := dev.TokenKeyID()
	held := ""
	switch {
	case errors.Is(err, pagenet.ErrStateDamaged):
		held = PageWarnKeyUnknown
	case err != nil:
		return true // the way's lock is taken, or its file unreadable now: next time
	case !ok:
	default:
		s.pageWayKey(ps, k[:])
		s.pageWayPub(dev, ps)
		now := s.pageNow().Unix()
		switch {
		case s.pageKeyMismatch(id, k[:], ps):
			held = PageWarnKeyMismatch
		case ps.KeyAt > 0 && now >= ps.KeyAt:
			// Its naming is due and not done (slice 5, N5): the refresh
			// that names it comes before any step.
			held = PageWarnKeyUnnamed
		case ps.KeyAt == 0 && !bytes.Equal(ps.KeyShown, k[:]):
			// Named in the record, and in no door this page put on
			// another store yet (N2): no step until one is.
			held = PageWarnKeyUnnamed
		case !bytes.Equal(ps.KeyShown, k[:]) && s.pageSpendNext(dev):
			// The spend waits until a door read back from another store
			// names the key (fix round 5, L7), however soon the issue
			// came (a contact's key skips the fetch): a naming time still
			// ahead is brought to now.
			if ps.KeyAt > now {
				ps.KeyAt = now
				s.pageKeyRefreshAt()
			}
			held = PageWarnKeyUnnamed
		}
	}
	ps.Held = held
	_ = s.pageSave(pageOp(pkStore, id, ps))
	return held != ""
}

// pageSpendNext says whether the way's next step is the spend; a way
// that cannot say is taken as spending.
func (s *Service) pageSpendNext(dev pageDevice) bool {
	spend, err := dev.TokenSpendNext()
	return spend || err != nil
}

// pageWarnings compares what this page's record and token ways hold with
// what the contacts' latest doors name.
func (s *Service) pageWarnings() []PageWarning {
	st := s.pg.st
	if st.self == nil {
		return nil
	}
	own := map[string]map[string]bool{} // store → its token key ids, hex
	addOwn := func(node string, key []byte) {
		if len(key) != pages.TokenKeyIDSize || bytes.Equal(key, zeroKey) {
			return
		}
		if own[node] == nil {
			own[node] = map[string]bool{}
		}
		own[node][hex.EncodeToString(key)] = true
	}
	for _, k := range st.self.Rec.Keys {
		addOwn(k.Node, k.Key)
	}
	for id, ps := range st.stores {
		addOwn(id, ps.Key)
	}
	named := map[string]bool{}               // stores some contact names with a key id
	keys := map[string]map[string][]string{} // store → key id hex → contacts
	changed := map[string][]string{}         // store → contacts whose key for it changed
	var moved []string                       // contacts a door came for from another slot
	for cid, cl := range st.claims {
		if c, ok := st.contacts[cid]; !ok || c.Gone || s.pageContactShut(cid) {
			continue
		}
		if cl.Moved {
			moved = append(moved, cid)
		}
		for _, k := range cl.Stores {
			if !s.claimKeyFresh(cl, k) {
				continue
			}
			if bytes.Equal(k.Key, zeroKey) {
				// Admitted by code: names no key to compare (M3).
				continue
			}
			named[k.Node] = true
			if keys[k.Node] == nil {
				keys[k.Node] = map[string][]string{}
			}
			h := hex.EncodeToString(k.Key)
			keys[k.Node][h] = append(keys[k.Node][h], cid)
		}
		if !s.claimFresh(cl) {
			continue
		}
		for _, k := range cl.Changed {
			changed[k.Node] = append(changed[k.Node], cid)
		}
	}
	var out []PageWarning
	warn := func(kind, store string, contacts []string) {
		sort.Strings(contacts)
		contacts = slices.Compact(contacts)
		out = append(out, PageWarning{Kind: kind, Store: store, Text: pageWarnText[kind], Contacts: contacts})
	}
	for node, mine := range own {
		var who []string
		for h, cs := range keys[node] {
			if !mine[h] {
				who = append(who, cs...)
			}
		}
		if len(who) > 0 || len(mine) > 1 {
			warn(PageWarnKeyMismatch, node, who)
		}
		if !named[node] {
			warn(PageWarnStoreAlone, node, nil)
		}
	}
	for node, ks := range keys {
		if own[node] != nil || len(ks) < 2 {
			continue
		}
		var who []string
		for _, cs := range ks {
			who = append(who, cs...)
		}
		// One contact's two keys (kept by the union, N1) are its change,
		// told as key-changed; a split is between contacts.
		sort.Strings(who)
		if len(slices.Compact(who)) < 2 {
			continue
		}
		warn(PageWarnKeySplit, node, who)
	}
	for node, who := range changed {
		warn(PageWarnKeyChanged, node, who)
	}
	if len(moved) > 0 {
		warn(PageWarnKeyChanged, "", moved)
	}
	for id, ps := range st.stores {
		switch ps.Held {
		case PageWarnKeyUnknown, PageWarnKeyUnnamed:
			warn(ps.Held, id, nil)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Store < out[j].Store
	})
	return out
}

// PageWarnings is every warning the comparisons give now.
func (s *Service) PageWarnings() ([]PageWarning, error) {
	done, err := s.pageView()
	if err != nil {
		return nil, err
	}
	defer done()
	return s.pageWarnings(), nil
}

// PageContactDoor takes a contact's door, as slice 5's reader fetches it
// from slot: it is parsed (its signature by the slot's key), opened with
// the pair key held for the contact, and the stores its notice names
// replace what that contact's doors named before. This page's own doors
// open with the pair key too, and are refused (ErrPageOwnDoor). The
// contact's door slots are bound at its first two doors; a door from
// another slot changes nothing and shows the contact as key-changed
// (ErrPageDoorMoved). A door not above the highest version taken from any
// of the contact's slots, or past its expiry, changes nothing
// (ErrPageOldDoor): a store that serves an old door of either ring
// cannot move a contact's stores back (fix round 4b, M1, M2). It returns
// the warnings as they are then.
func (s *Service) PageContactDoor(contact string, slot pages.Slot, door []byte) ([]PageWarning, error) {
	done, err := s.pageReady()
	if err != nil {
		return nil, err
	}
	defer done()
	st := s.pg.st
	if st.self == nil {
		return nil, ErrPageNoPage
	}
	c, ok := st.contacts[contact]
	if !ok || c.Gone {
		return nil, ErrPageNoContact
	}
	if s.pageContactShut(contact) {
		return nil, ErrPageShutOut // their doors claim nothing here
	}
	pb, err := base64.RawURLEncoding.DecodeString(c.Pair)
	if err != nil || len(pb) != pages.KeySize {
		return nil, ErrPageNoContact
	}
	if s.pageOwnDoor(slot) {
		return nil, ErrPageOwnDoor
	}
	d, err := pages.ParseDoor(door, slot)
	if err != nil {
		return nil, err
	}
	now := s.pageNow().Unix()
	if int64(d.Expiry) <= now {
		return nil, ErrPageOldDoor
	}
	e, ok := d.Open([pages.KeySize]byte(pb))
	if !ok {
		return nil, pages.ErrNoRow
	}
	claims, err := d.Stores(e.S)
	if err != nil {
		return nil, err
	}
	cl := st.claims[contact]
	if cl == nil {
		cl = &pageClaim{}
	}
	if cl.Doors == nil {
		cl.Doors = map[string]uint64{}
	}
	sl := hex.EncodeToString(slot[:])
	last, bound := cl.Doors[sl]
	high, taken := cl.high()
	if !bound {
		if b := cl.bound(); (b != nil && !slices.Contains(b, sl)) || len(cl.Doors) >= maxClaimDoors {
			// A door that opens with the pair key from a slot the contact
			// is not bound to: another page of the contact's. It changes
			// nothing. A contact connected in slice 5 is bound to the
			// slots its grant gave from the start (N4).
			if !cl.Moved {
				cl.Moved = true
				st.claims[contact] = cl
				if err := s.pageSave(pageOp(pkClaim, contact, cl)); err != nil {
					return nil, err
				}
			}
			return nil, ErrPageDoorMoved
		}
		// A door of the contact's opened from this slot: the slot is the
		// contact's from now on, whether this door is taken or not.
		cl.Doors[sl] = 0
	}
	if taken && d.Version <= high {
		if bound && d.Version == last && last == high {
			return s.pageWarnings(), nil // the door already taken
		}
		if !bound {
			st.claims[contact] = cl
			if err := s.pageSave(pageOp(pkClaim, contact, cl)); err != nil {
				return nil, err
			}
		}
		return nil, ErrPageOldDoor
	}
	var named []pageKey
	for _, c := range claims {
		if p, err := peer.IDFromBytes(c.Node); err == nil {
			named = append(named, pageKey{Node: p.String(), Key: bytes.Clone(c.Key[:]), At: now})
		}
	}
	named = canonKeys(named)
	// A store this contact named with one key id and now names with
	// another (rotation is not built), kept while the contact names it.
	var changed []pageKey
	for _, old := range cl.Changed {
		if slices.ContainsFunc(named, func(k pageKey) bool { return k.Node == old.Node }) {
			changed = append(changed, old)
		}
	}
	for _, old := range cl.Stores {
		if bytes.Equal(old.Key, zeroKey) || slices.ContainsFunc(named, func(k pageKey) bool { return pageKeyEqual(k, old) }) {
			continue
		}
		if slices.ContainsFunc(named, func(k pageKey) bool { return k.Node == old.Node && !bytes.Equal(k.Key, zeroKey) }) {
			changed = append(changed, old)
		}
	}
	cl.Changed = canonKeys(changed)
	// The union (slice 5, N1): a non-zero key named before and still
	// within its life stays, whatever this door names, so an older door
	// served by any store cannot take a key out.
	keep := named
	for _, old := range cl.Stores {
		if !bytes.Equal(old.Key, zeroKey) && s.claimKeyFresh(cl, old) {
			if old.At == 0 {
				old.At = cl.At
			}
			keep = append(keep, old)
		}
	}
	cl.Stores = capClaimKeys(canonKeys(keep), now)
	cl.At = now
	cl.Doors[sl] = d.Version
	st.claims[contact] = cl
	if err := s.pageSave(pageOp(pkClaim, contact, cl)); err != nil {
		return nil, err
	}
	return s.pageWarnings(), nil
}

// maxClaimKeys bounds a contact's union of named keys (fix round 5, L3):
// a door's notice names at most pages.MaxNoticeStores claims, and all of
// the latest door's are kept; as many again are kept from earlier doors,
// at most maxClaimKeysOld for any one store, newest first. One other key
// for a store is enough for a mismatch, and two for a change, so the cap
// loses no warning an honest contact could give, and a hostile contact
// naming eight new keys in every door cannot grow the claim (or
// pageWarnings) past 16 keys.
const (
	maxClaimKeys    = 2 * pages.MaxNoticeStores
	maxClaimKeysOld = 2
)

// capClaimKeys cuts a canonical union to maxClaimKeys: the keys the latest
// door (at now) named, then the older ones newest first, at most
// maxClaimKeysOld a store. The result is canonical.
func capClaimKeys(keys []pageKey, now int64) []pageKey {
	if len(keys) <= maxClaimKeys {
		return keys
	}
	var out, old []pageKey
	for _, k := range keys {
		if k.At == now {
			out = append(out, k)
		} else {
			old = append(old, k)
		}
	}
	slices.SortStableFunc(old, func(a, b pageKey) int { return cmp.Compare(b.At, a.At) })
	per := map[string]int{}
	for _, k := range old {
		if len(out) >= maxClaimKeys {
			break
		}
		if per[k.Node] < maxClaimKeysOld {
			per[k.Node]++
			out = append(out, k)
		}
	}
	return canonKeys(out)
}

// pageOwnDoor says whether slot is a door slot of this page's, or of a
// page that lost to it (M2).
func (s *Service) pageOwnDoor(slot pages.Slot) bool {
	st := s.pg.st
	owners := [][pages.KeySize]byte{st.self.Rec.owner()}
	for _, r := range st.lost {
		if len(r.O) == pages.KeySize {
			owners = append(owners, r.owner())
		}
	}
	for _, O := range owners {
		for _, ring := range pageRings {
			if pages.SlotOf(pages.DoorSigner(O, ring).Public().(ed25519.PublicKey)) == slot {
				return true
			}
		}
	}
	return false
}

// pageContactTokenKey is the token key a contact's grant gave for the
// store id (§3.7), for StartToken's contactKey: the first, by contact id,
// of the contacts still in the table. Nil if none gave one.
func (s *Service) pageContactTokenKey(id string) []byte {
	st := s.pg.st
	cids := make([]string, 0, len(st.claims))
	for cid := range st.claims {
		cids = append(cids, cid)
	}
	sort.Strings(cids)
	for _, cid := range cids {
		cl := st.claims[cid]
		if c, ok := st.contacts[cid]; !ok || c.Gone || cl.Grant == nil || s.pageContactShut(cid) {
			continue
		}
		for _, k := range cl.Grant.Keys {
			if k.Node == id {
				return bytes.Clone(k.Key)
			}
		}
	}
	return nil
}

// PageTokenGo is the person going on with a store's token although
// another page names another key for it (PageWarnKeyMismatch): the key
// the way holds now is taken past the keys named now; another key of the
// way's, or another key named later, holds it again (fix round 4b, L5).
func (s *Service) PageTokenGo(id string) error {
	done, err := s.pageReady()
	if err != nil {
		return err
	}
	defer done()
	ps := s.pg.st.stores[id]
	if ps == nil || !ps.Token || ps.Held != PageWarnKeyMismatch || len(ps.Key) != pages.TokenKeyIDSize {
		return ErrPageNotHeld
	}
	ps.KeyOK, ps.KeyOKWith = bytes.Clone(ps.Key), s.pageKeyOthers(id, ps.Key)
	ps.Held, ps.TokenNext = "", s.pageNow().Unix()
	return s.pageSave(pageOp(pkStore, id, ps))
}

// PageCancelToken ends a store's token way: its state, code or token, is
// removed (a code not yet spent may be given again).
func (s *Service) PageCancelToken(id string) error {
	done, err := s.pageReady()
	if err != nil {
		return err
	}
	defer done()
	ps := s.pg.st.stores[id]
	if ps == nil {
		return ErrPageNoStore
	}
	dev, err := s.pageDev(ps.Path)
	if err != nil {
		return err
	}
	if err := dev.CancelToken(); err != nil {
		return fmt.Errorf("cancel the token: %w", err)
	}
	ps.Token, ps.Held, ps.Key, ps.KeyOK, ps.KeyOKWith, ps.KeyAt = false, "", nil, nil, nil, 0
	return s.pageSave(pageOp(pkStore, id, ps))
}
