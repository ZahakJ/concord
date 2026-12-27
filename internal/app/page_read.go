package app

// Slice 5: reading a contact's page (SOCIAL §3.4, §3.5, §7, §8).
//
// A device reads only while the Social screen is open: PageScreenOpen and
// PageScreenClose are the screen's calls (slice 8 makes the screen), and
// PageContactPage refuses while it is shut. The read sessions are opened by
// PageContactPage then, one per store, each from a throwaway identity
// (pagenet.SocialScreenOpened), and closed with the screen; nothing else in
// the app opens one (TestPageReadOnlyFromScreen).
//
// A read uses one store (fix round 5, M4): the contact's store for the
// day, drawn at random among its stores not benched and kept until the UTC
// day turns, so only that store's operator learns of this device's reads of
// the contact. The door is fetched from it and handed to PageContactDoor
// (4b's comparisons), and the page assembled (pages.AssemblePage), with the
// last page taken as Last: the slice-1 rule. Another store is tried only
// when that one fails (unreachable, a door or room that does not open or
// is refused, an older page than one taken); each failover keeps as Last
// the newest door this same read verified (L1). Once a day per contact, at
// a random time while the screen is open, or at its close if that comes
// first (fix round 5 r2, M-1), the door is fetched from each of the
// contact's other stores, each over a session of its own opened for that
// one get (M-2), and handed to PageContactDoor too, so 4b's cross-store
// comparisons still run (pageCompare). The store of the day and the day
// the compare ran are kept in the contact's claim, so a restart draws
// neither again (M-3). A store whose reply is refused (an object whose
// hash is not its name, one larger than its kind can be, a door or room
// that does not parse or open) is benched for that contact until the UTC
// day turns (M2); the bench is in memory. The stores are the ones the contact's
// latest door names in its notice, else its grant's (L5). A store named
// through a relay that is not one of this device's is reached through
// this device's own relays. Every get is metered against the contact's
// daily meter (pageReadDaily) before it is made, and a get that fails is
// charged what crossed the wire, or all it asked when that is not known
// (H1, L8): a hostile publisher, or a store it names, costs at most a day.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/pagenet"
	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

var (
	// ErrPageScreenShut is a read while the Social screen is not open.
	ErrPageScreenShut = errors.New("pages are read only while the Social screen is open")
	// ErrPageNoGrant is a contact connected before this build, whose door
	// slots and stores this device was never given: connect again by code.
	ErrPageNoGrant = errors.New("this contact's page cannot be read until you connect again by code")
	// ErrPageMeter is a contact whose daily reading is used up.
	ErrPageMeter = errors.New("today's reading of this contact's page is used up")
	// ErrPageNoStoreAnswered is a read that no store of the contact's gave.
	ErrPageNoStoreAnswered = errors.New("none of this contact's stores gave their page")
)

// pageReadDaily is what one contact's pages may cost this device a day:
// the first screen of 20 rooms and previews is about 1 MiB (§7), a whole
// page of 500 posts and 32 chunks with previews a few MiB.
const pageReadDaily = 64 << 20

// pageReader is one read session: pagenet.ReadSession.
type pageReader interface {
	Get(ctx context.Context, slot pages.Slot, name string, max int64) ([]byte, error)
	Close() error
}

func (n netDevice) SocialScreenOpened(ctx context.Context) (pageReader, error) {
	r, err := n.d.SocialScreenOpened(ctx)
	if err != nil {
		return nil, err
	}
	return r, nil
}

// pageReadState is the reading side's state, under its own lock (taken
// after pg.mu, never before it).
type pageReadState struct {
	mu     sync.Mutex
	open   bool
	visit  int64                       // counts screen visits: a close ends only the one it began in
	shut   int64                       // the visit a close is under way for
	sess   map[string]pageReader       // by store path, while the screen is open
	cache  map[string]*PageContactView // contact/ring: the last page shown
	meter  map[string]*pageMeter       // by contact
	cap    int64                       // tests: the daily meter; zero is pageReadDaily
	bench  map[string]map[string]int64 // contact → store path → the day it is benched for (M2)
	sticky map[string]pageSticky       // contact → the store its reads use today (M4)
	cmp    map[string]*pageCmp         // contact → today's compare (M4)
	// after (tests) arms a compare: nil is time.AfterFunc.
	after func(d time.Duration, f func()) (stop func() bool)
}

type pageMeter struct{ day, used int64 }

// pageSticky is the one store a contact's reads use on a day (M4).
type pageSticky struct {
	day  int64
	path string
}

// pageCmp is a contact's daily compare (M4): the day it is for, the ring
// and the store of the day it compares against, whether it ran (done) or
// was started (fired: by its timer or at the screen's close, never both),
// and the timer that runs it while the screen is open.
type pageCmp struct {
	day   int64
	ring  pages.Ring
	used  string
	done  bool
	fired bool
	stop  func() bool
}

// pageCompareSpread is how long after a contact's first read of a screen
// visit its daily compare may come, drawn at random: not at the read, so
// the other stores' gets are not the read's moment.
const pageCompareSpread = 5 * time.Minute

// PageContactView is one ring of a contact's page as shown: the card (card
// ring) or the posts (page ring), the store it came from, and Cached when
// it is the last page shown, not one read now.
type PageContactView struct {
	Contact string       `json:"contact"`
	Ring    pages.Ring   `json:"ring"`
	Card    *pages.Card  `json:"card,omitempty"`
	Items   []pages.Item `json:"items,omitempty"`
	Store   string       `json:"store,omitempty"`
	Cached  bool         `json:"cached,omitempty"`
}

// pageDueCmp is a compare a close found due.
type pageDueCmp struct {
	contact string
	c       *pageCmp
}

// PageScreenOpen is the Social screen opening: reads may be made until
// PageScreenClose. Nothing is dialled here.
func (s *Service) PageScreenOpen() error {
	if !s.socialOn() {
		return ErrSocialOff
	}
	rd := &s.pg.rd
	rd.mu.Lock()
	rd.open = true
	rd.visit++
	rd.mu.Unlock()
	return nil
}

// PageScreenClose is the Social screen closing: a daily compare set and
// not yet run runs now, before the screen shuts (fix round 5 r2, M-1: a
// visit shorter than the compare's random delay would lose it). The
// visit's read sessions end first: a compare has its own. The compares may
// take up to a minute, so a screen opened again meanwhile is another
// visit, which this close leaves open; a second close of the same visit
// returns at once and leaves the first to end it.
func (s *Service) PageScreenClose() error {
	if rest := s.pageScreenShut(); rest != nil {
		rest()
	}
	return nil
}

// PageScreenCloseStart is PageScreenClose for a caller that must not wait:
// the close has begun when it returns, so a screen opened after it is
// another visit, and the rest runs on its own.
func (s *Service) PageScreenCloseStart() {
	if rest := s.pageScreenShut(); rest != nil {
		go rest()
	}
}

// pageScreenDrop ends the screen with no compare run, for a service that is
// closing: no read session outlives it and no timer of it fires later. A
// daily compare that was due is not made up for: the next read of that
// contact sets it again.
func (s *Service) pageScreenDrop() {
	rd := &s.pg.rd
	rd.mu.Lock()
	sess := rd.sess
	rd.sess, rd.open = nil, false
	rd.visit++
	for _, c := range rd.cmp {
		c.fired = true
		if c.stop != nil {
			c.stop()
		}
	}
	rd.cmp = nil
	rd.mu.Unlock()
	pageSessionsClose(sess)
}

// pageScreenShut marks this visit closing and returns what is left of the
// close, nil if there is nothing to close.
func (s *Service) pageScreenShut() (rest func()) {
	rd := &s.pg.rd
	day := dayStart(s.pageNow())
	var run []pageDueCmp
	rd.mu.Lock()
	if !rd.open || rd.shut == rd.visit {
		rd.mu.Unlock()
		return nil
	}
	visit := rd.visit
	rd.shut = visit
	sess := rd.sess
	rd.sess = nil
	for cid, c := range rd.cmp {
		if c.done || c.fired || c.day != day {
			continue
		}
		c.fired = true
		if c.stop != nil {
			c.stop()
		}
		run = append(run, pageDueCmp{cid, c})
	}
	rd.mu.Unlock()
	return func() { s.pageScreenShutRest(visit, sess, run) }
}

// pageScreenShutRest is the slow part of a close: the sessions taken at its
// start end, the compares it found due run, and the screen shuts unless it
// was opened again meanwhile.
func (s *Service) pageScreenShutRest(visit int64, sess map[string]pageReader, run []pageDueCmp) {
	rd := &s.pg.rd
	pageSessionsClose(sess)
	if len(run) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		for _, d := range run {
			s.pageCompareRun(ctx, d.contact, d.c)
		}
		cancel()
	}
	rd.mu.Lock()
	if rd.visit != visit {
		for _, d := range run {
			if !d.c.done && rd.cmp[d.contact] == d.c {
				delete(rd.cmp, d.contact) // armed again at this visit's read
			}
		}
		rd.mu.Unlock()
		return
	}
	sess = rd.sess // a read in flight at the close may have opened one
	rd.sess, rd.open = nil, false
	for cid, c := range rd.cmp {
		if !c.done {
			if c.stop != nil {
				c.stop()
			}
			delete(rd.cmp, cid) // armed again at the next visit's read
		}
	}
	rd.mu.Unlock()
	pageSessionsClose(sess)
}

func pageSessionsClose(sess map[string]pageReader) {
	for _, r := range sess {
		_ = r.Close()
	}
}

// PageContactCached is the last page shown of a contact's ring, from
// memory, with nothing fetched: shown at once while PageContactPage reads
// (§7, "Page seen before"). Nil if none.
func (s *Service) PageContactCached(contact string, ring pages.Ring) *PageContactView {
	if !s.socialOn() {
		return nil
	}
	rd := &s.pg.rd
	rd.mu.Lock()
	defer rd.mu.Unlock()
	v := rd.cache[pageCacheKey(contact, ring)]
	if v == nil {
		return nil
	}
	c := *v
	c.Cached = true
	return &c
}

func pageCacheKey(contact string, ring pages.Ring) string { return fmt.Sprintf("%s/%d", contact, ring) }

// pageReadForget drops what is held in memory of a contact's pages (a
// re-pair, a removal): the pages shown, the store of the day and the
// stores benched. The meter stays: a re-pair carries it in the claim
// anyway, and the one in memory also holds what gets in flight have
// reserved, which a meter taken again from the claim would not.
// Callers may hold pg.mu.
func (s *Service) pageReadForget(contact string) {
	rd := &s.pg.rd
	rd.mu.Lock()
	defer rd.mu.Unlock()
	for _, r := range pageRings {
		delete(rd.cache, pageCacheKey(contact, r))
	}
	delete(rd.sticky, contact)
	delete(rd.bench, contact)
	if c := rd.cmp[contact]; c != nil && c.stop != nil {
		c.stop()
	}
	delete(rd.cmp, contact)
}

// pageReadPlan is what a read needs from the page state, taken under the
// lock and used without it.
type pageReadPlan struct {
	P     [pages.KeySize]byte
	slot  pages.Slot
	blob  pages.Slot
	paths []string
	last  *pages.Seen
	// taken is the version of the door this device took from the ring's
	// slot (the claim's Doors): a read shows nothing below it, though it
	// was taken in an earlier read (fix round 5 r2, L-b).
	taken uint64
}

func (s *Service) pageReadPlan(contact string, ring pages.Ring) (*pageReadPlan, error) {
	if !s.socialOn() {
		return nil, ErrSocialOff
	}
	if ring != pages.RingCard && ring != pages.RingPage {
		return nil, pages.ErrBad
	}
	rd := &s.pg.rd
	rd.mu.Lock()
	open := rd.open
	rd.mu.Unlock()
	if !open {
		return nil, ErrPageScreenShut
	}
	done, err := s.pageView()
	if err != nil {
		return nil, err
	}
	defer done()
	st := s.pg.st
	c, ok := st.contacts[contact]
	if !ok || c.Gone {
		return nil, ErrPageNoContact
	}
	if s.pageContactShut(contact) {
		return nil, ErrPageShutOut
	}
	_, P, ok := c.ContactKey()
	if !ok {
		return nil, ErrPageNoContact
	}
	cl := st.claims[contact]
	if cl == nil || cl.Grant == nil {
		return nil, ErrPageNoGrant
	}
	pl := &pageReadPlan{P: P, slot: cl.Grant.Door(ring), blob: cl.Grant.BlobSlot(), paths: pageReadPaths(cl)}
	if seen, ok := cl.Seen[fmt.Sprint(ring)]; ok {
		pl.last = &seen
	}
	pl.taken = cl.Doors[hex.EncodeToString(pl.slot[:])]
	today := dayStart(s.pageNow())
	rd.mu.Lock()
	if rd.meter == nil {
		rd.meter = map[string]*pageMeter{}
	}
	if rd.meter[contact] == nil {
		rd.meter[contact] = &pageMeter{day: cl.MeterDay, used: cl.Meter}
	}
	// M-3: the store of the day and the day's compare, as the claim kept
	// them (a restart): not drawn or run again the same day.
	if _, ok := rd.sticky[contact]; !ok && cl.StickyDay == today && cl.Sticky != "" {
		if rd.sticky == nil {
			rd.sticky = map[string]pageSticky{}
		}
		rd.sticky[contact] = pageSticky{day: today, path: cl.Sticky}
	}
	if _, ok := rd.cmp[contact]; !ok && cl.CmpDay == today {
		if rd.cmp == nil {
			rd.cmp = map[string]*pageCmp{}
		}
		rd.cmp[contact] = &pageCmp{day: today, done: true, fired: true}
	}
	rd.mu.Unlock()
	if len(pl.paths) == 0 {
		return nil, ErrPageNoStoreAnswered
	}
	return pl, nil
}

// pageSession is the read session to a store, opened now if there is none
// while the screen is open.
func (s *Service) pageSession(ctx context.Context, path string) (pageReader, error) {
	rd := &s.pg.rd
	rd.mu.Lock()
	if !rd.open {
		rd.mu.Unlock()
		return nil, ErrPageScreenShut
	}
	if r := rd.sess[path]; r != nil {
		rd.mu.Unlock()
		return r, nil
	}
	rd.mu.Unlock()
	r, err := s.pageReadOpen(ctx, path)
	if err != nil {
		return nil, err
	}
	rd.mu.Lock()
	defer rd.mu.Unlock()
	if !rd.open {
		_ = r.Close()
		return nil, ErrPageScreenShut
	}
	if old := rd.sess[path]; old != nil {
		_ = r.Close()
		return old, nil
	}
	if rd.sess == nil {
		rd.sess = map[string]pageReader{}
	}
	rd.sess[path] = r
	return r, nil
}

// pageReadOpen opens a read session to the store at path. A contact's
// store is named by the contact's path, through the contact's relay; a
// device dials only through its own relays (pageRelays; pagenet,
// ErrUnknownRelay), so such a store is tried through each of this
// device's relays in turn, the store's own id kept.
func (s *Service) pageReadOpen(ctx context.Context, path string) (pageReader, error) {
	dev, err := s.pageDev(path)
	if err == nil {
		return dev.SocialScreenOpened(ctx)
	}
	if !errors.Is(err, pagenet.ErrUnknownRelay) {
		return nil, err
	}
	store, perr := pageStoreID(path)
	if perr != nil {
		return nil, perr
	}
	errs := []error{err}
	for _, relay := range s.pageRelays() {
		dev, err := s.pageDev("/p2p/" + relay.ID.String() + "/p2p-circuit/p2p/" + store)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		r, err := dev.SocialScreenOpened(ctx)
		if err == nil {
			return r, nil
		}
		errs = append(errs, err)
	}
	return nil, errors.Join(errs...)
}

// pageReadPaths is where a contact's page is read (L5): the stores its
// latest door taken names in its notice, each by the grant's path for it,
// or else through the relay of the grant's first path (pageReadOpen falls
// to this device's own relays); a contact with no door taken yet, or whose
// door names none, is read on its grant's stores.
func pageReadPaths(cl *pageClaim) []string {
	grant := slices.Clone(cl.Grant.Stores)
	if cl.At == 0 {
		return grant
	}
	var nodes []string
	for _, k := range cl.Stores {
		if k.At == cl.At && !slices.Contains(nodes, k.Node) {
			nodes = append(nodes, k.Node)
		}
	}
	if len(nodes) == 0 {
		return grant
	}
	via := ""
	if len(grant) > 0 {
		if i := strings.Index(grant[0], "/p2p-circuit/"); i > 0 {
			via = grant[0][:i]
		}
	}
	var out []string
	for _, n := range nodes {
		i := slices.IndexFunc(grant, func(p string) bool { return pageStoreName(p) == n })
		switch {
		case i >= 0:
			out = append(out, grant[i])
		case via != "":
			out = append(out, via+"/p2p-circuit/p2p/"+n)
		}
	}
	if len(out) == 0 {
		return grant
	}
	return out
}

// pageSessionDrop ends a store's read session after a failure, so the next
// read opens another.
func (s *Service) pageSessionDrop(path string, r pageReader) {
	rd := &s.pg.rd
	rd.mu.Lock()
	if rd.sess[path] == r {
		delete(rd.sess, path)
	}
	rd.mu.Unlock()
	_ = r.Close()
}

// pageGet is one metered get for contact, asking max: a day with less
// than max left makes no get (ErrPageMeter; fix round 5 r2, L-a: no
// partial get, so no get is refused at the meter's end and asked again
// every read). What it may cost is taken from the meter before the get
// (L8: two reads at once cannot both spend what is left), and what it did
// not cost is given back after: a reply costs its length; a get that
// failed what the reader says crossed the wire (pagestore.ReadCount: 0
// for one that failed before its request was written, L-c), or else all
// it asked (H1), a reply refused from its header (pagestore.ErrTooBig)
// too, since a store may push body before the reset (L-a).
func (s *Service) pageGet(ctx context.Context, contact string, r pageReader, slot pages.Slot, name string, max int64) ([]byte, error) {
	rd := &s.pg.rd
	limit := rd.cap
	if limit <= 0 {
		limit = pageReadDaily
	}
	day := dayStart(s.pageNow())
	rd.mu.Lock()
	m := rd.meter[contact]
	if m == nil {
		m = &pageMeter{}
		if rd.meter == nil {
			rd.meter = map[string]*pageMeter{}
		}
		rd.meter[contact] = m
	}
	if m.day != day {
		m.day, m.used = day, 0
	}
	left := limit - m.used
	ask := max
	if left >= ask {
		m.used += ask
	}
	rd.mu.Unlock()
	if left < ask {
		return nil, ErrPageMeter
	}
	b, err := r.Get(ctx, slot, name, ask)
	cost := ask
	switch n, ok := pagestore.ReadCount(err); {
	case err == nil:
		cost = int64(len(b))
	case ok:
		cost = n
	}
	rd.mu.Lock()
	if m.day == day {
		m.used = max64(0, m.used+cost-ask)
	}
	rd.mu.Unlock()
	if err == nil && int64(len(b)) > ask {
		return nil, ErrPageMeter
	}
	return b, err
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// pageReadFailed says whether a read's error means the session is gone
// (and not a refusal, a lie, or an object the store does not hold).
func pageReadFailed(err error) bool {
	return err != nil && !errors.Is(err, pagestore.ErrRefused) && !errors.Is(err, pagestore.ErrTooBig) &&
		!errors.Is(err, pagestore.ErrMismatch) && !errors.Is(err, ErrPageMeter)
}

// pageReplyRefused says whether a get's error is a reply this device
// refused: an object whose hash is not its name, or one larger than its
// kind can be (M2). Such a store is benched.
func pageReplyRefused(err error) bool {
	return errors.Is(err, pagestore.ErrMismatch) || errors.Is(err, pagestore.ErrTooBig)
}

// pageBench benches a store for contact until the UTC day turns (M2): a
// store whose reply was refused is not asked again for that contact today,
// and the contact's other stores are read.
func (s *Service) pageBench(contact, path string) {
	rd := &s.pg.rd
	rd.mu.Lock()
	defer rd.mu.Unlock()
	if rd.bench == nil {
		rd.bench = map[string]map[string]int64{}
	}
	if rd.bench[contact] == nil {
		rd.bench[contact] = map[string]int64{}
	}
	rd.bench[contact][path] = dayStart(s.pageNow())
	if st, ok := rd.sticky[contact]; ok && st.path == path {
		delete(rd.sticky, contact)
	}
}

// pageReadOrder is the order a read tries a contact's stores in (M4): the
// store of the day first, then the others not benched, at random. A day
// with no store of the day draws one at random among those not benched.
func (s *Service) pageReadOrder(contact string, paths []string) []string {
	day := dayStart(s.pageNow())
	rd := &s.pg.rd
	rd.mu.Lock()
	defer rd.mu.Unlock()
	var ok []string
	for _, p := range paths {
		if rd.bench[contact][p] != day {
			ok = append(ok, p)
		}
	}
	pageShuffle(ok)
	if st, have := rd.sticky[contact]; have && st.day == day {
		if i := slices.Index(ok, st.path); i > 0 {
			ok[0], ok[i] = ok[i], ok[0]
		}
	}
	return ok
}

// pageStick makes path the store of the day for contact.
func (s *Service) pageStick(contact, path string) {
	rd := &s.pg.rd
	rd.mu.Lock()
	defer rd.mu.Unlock()
	if rd.sticky == nil {
		rd.sticky = map[string]pageSticky{}
	}
	rd.sticky[contact] = pageSticky{day: dayStart(s.pageNow()), path: path}
}

// pageShuffle puts a list in a random order (crypto/rand: which store is
// the store of the day is not to be guessed).
func pageShuffle(l []string) {
	for i := len(l) - 1; i > 0; i-- {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			return
		}
		j := int(n.Int64())
		l[i], l[j] = l[j], l[i]
	}
}

// pageMeterSave writes the contact's meter to its claim, once a read,
// and the store of the day and the day its compare ran (M-3).
func (s *Service) pageMeterSave(contact string) {
	rd := &s.pg.rd
	rd.mu.Lock()
	m := rd.meter[contact]
	var day, used int64
	if m != nil {
		day, used = m.day, m.used
	}
	st := rd.sticky[contact]
	cmpDay, ran := int64(0), false
	if c := rd.cmp[contact]; c != nil && c.done {
		cmpDay, ran = c.day, true
	}
	rd.mu.Unlock()
	if m == nil {
		return
	}
	done, err := s.pageReady()
	if err != nil {
		return
	}
	defer done()
	cl := s.pg.st.claims[contact]
	if cl == nil {
		return
	}
	if !ran {
		cmpDay = cl.CmpDay
	}
	if cl.Meter != used || cl.MeterDay != day || cl.Sticky != st.path || cl.StickyDay != st.day || cl.CmpDay != cmpDay {
		cl.Meter, cl.MeterDay = used, day
		cl.Sticky, cl.StickyDay, cl.CmpDay = st.path, st.day, cmpDay
		_ = s.pageSave(pageOp(pkClaim, contact, cl))
	}
}

// pageFetch is one metered get from the store at path: a store whose reply
// is refused is benched (M2), a session that failed is dropped.
func (s *Service) pageFetch(ctx context.Context, contact, path string, r pageReader, slot pages.Slot, name string, max int64) ([]byte, error) {
	b, err := s.pageGet(ctx, contact, r, slot, name, max)
	switch {
	case err == nil, errors.Is(err, ErrPageMeter):
	case pageReplyRefused(err):
		s.pageBench(contact, path)
	case pageReadFailed(err):
		s.pageSessionDrop(path, r)
	}
	return b, err
}

// PageContactPage reads one ring of a contact's page now, from the
// contact's store of the day, and from another only if that one fails (see
// the top of this file). Only while the Social screen is open.
func (s *Service) PageContactPage(ctx context.Context, contact string, ring pages.Ring) (*PageContactView, error) {
	pl, err := s.pageReadPlan(contact, ring)
	if err != nil {
		return nil, err
	}
	defer s.pageMeterSave(contact)
	floor := pl.last
	var errs []error
	for _, path := range s.pageReadOrder(contact, pl.paths) {
		pg, err := s.pageReadFrom(ctx, contact, ring, pl, path, &floor)
		if errors.Is(err, ErrPageMeter) {
			return nil, err
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("store %s: %w", pageStoreName(path), err))
			continue
		}
		s.pageStick(contact, path)
		v := &PageContactView{Contact: contact, Ring: ring, Card: pg.Card, Items: pg.Items, Store: pageStoreName(path)}
		if err := s.pageSeen(contact, ring, pg.Seen); err != nil {
			return nil, err
		}
		if pg.Card != nil {
			s.pageKeepName(contact, pg.Card.Name)
		}
		if err := s.pageKeepView(v); err != nil {
			return nil, err
		}
		s.pageCompareArm(contact, ring, path)
		return v, nil
	}
	return nil, errors.Join(append([]error{ErrPageNoStoreAnswered}, errs...)...)
}

func pageStoreName(path string) string {
	if id, err := pageStoreID(path); err == nil {
		return id
	}
	return ""
}

// pageReadFrom reads the ring's page from the store at path: its door
// (handed to PageContactDoor), its room and the older chunks it names.
// floor is the newest door this read verified, raised here by a door
// that verifies (signed by the contact's door key, taken or not newer
// than one taken, or shut out of): a store tried after this one is not
// shown below it (L1).
func (s *Service) pageReadFrom(ctx context.Context, contact string, ring pages.Ring, pl *pageReadPlan, path string, floor **pages.Seen) (*pages.Page, error) {
	r, err := s.pageSession(ctx, path)
	if err != nil {
		return nil, err
	}
	b, err := s.pageFetch(ctx, contact, path, r, pl.slot, pagestore.HeadName, maxDoorHead)
	if err != nil {
		return nil, err
	}
	d, err := pages.ParseDoor(b, pl.slot)
	if err != nil {
		s.pageBench(contact, path)
		return nil, err
	}
	// A door of the epoch last shown with another removed head: the owner's
	// devices have forked (§3.6). It is not shown, nor taken as the newest;
	// the contact's other stores are tried, and what was shown stays until
	// the owner's devices settle at a later epoch.
	if l := pl.last; l != nil && d.Epoch == l.Epoch && d.THead != l.THead {
		return nil, pages.ErrFork
	}
	// A door PageContactDoor refuses is not shown (L4); one older than a
	// door already taken (ErrPageOldDoor, from either ring) is, if it is
	// not older than this ring's last page (AssemblePage's Last).
	_, err = s.PageContactDoor(contact, pl.slot, b)
	switch {
	case err == nil, errors.Is(err, pages.ErrNoRow):
		if f := *floor; f == nil || d.Version > f.DoorVersion {
			nf := pages.Seen{DoorVersion: d.Version, Epoch: d.Epoch, THead: d.THead}
			if f != nil && f.Epoch == d.Epoch {
				nf.RoomVersion = f.RoomVersion
			}
			*floor = &nf
		}
		if err != nil {
			return nil, err
		}
	case errors.Is(err, ErrPageOldDoor):
	default:
		return nil, err
	}
	if f := *floor; (f != nil && (d.Version < f.DoorVersion || d.Epoch < f.Epoch)) || d.Version < pl.taken {
		return nil, pages.ErrStale
	}
	e, ok := d.Open(pl.P)
	if !ok {
		return nil, pages.ErrNoRow
	}
	room, err := s.pageFetch(ctx, contact, path, r, e.Room, pagestore.HeadName, maxRoomHead)
	if err != nil {
		return nil, err
	}
	rm, err := pages.ParseRoom(room, e.Room)
	if err != nil {
		s.pageBench(contact, path)
		return nil, err
	}
	body, err := rm.Open(e.S)
	if err != nil {
		s.pageBench(contact, path)
		return nil, err
	}
	objs := map[[32]byte][]byte{}
	for _, n := range body.Older {
		b, err := s.pageFetch(ctx, contact, path, r, e.Room, hex.EncodeToString(n[:]), maxRoomHead)
		if err != nil {
			return nil, err
		}
		objs[n] = b
	}
	return pages.AssemblePage(pages.PageInput{Ring: ring, Door: d, P: pl.P, Room: room, Objects: objs, Now: s.pageNow(), Last: *floor})
}

// pageSeen keeps the page taken as the ring's Last, unless a read that
// ran beside this one took a newer page first.
func (s *Service) pageSeen(contact string, ring pages.Ring, seen pages.Seen) error {
	done, err := s.pageReady()
	if err != nil {
		return err
	}
	defer done()
	cl := s.pg.st.claims[contact]
	if cl == nil {
		return ErrPageNoContact
	}
	if s.pageContactShut(contact) {
		return ErrPageShutOut // shut out while the read ran: nothing is kept
	}
	k := fmt.Sprint(ring)
	if cur, ok := cl.Seen[k]; ok && (cur.DoorVersion > seen.DoorVersion ||
		(cur.DoorVersion == seen.DoorVersion && cur.RoomVersion > seen.RoomVersion)) {
		return nil
	}
	if cl.Seen == nil {
		cl.Seen = map[string]pages.Seen{}
	}
	cl.Seen[k] = seen
	return s.pageSave(pageOp(pkClaim, contact, cl))
}

// pageKeepView holds a page read for the screen, unless the contact was shut
// out or disconnected while the read ran. pg.mu is held across both, so a
// shut-out either is seen here or drops the page after (pageReadForget).
func (s *Service) pageKeepView(v *PageContactView) error {
	done, err := s.pageView()
	if err != nil {
		return err
	}
	defer done()
	if s.pageContactShut(v.Contact) {
		return ErrPageShutOut
	}
	if c, ok := s.pg.st.contacts[v.Contact]; !ok || c.Gone {
		return ErrPageNoContact
	}
	rd := &s.pg.rd
	rd.mu.Lock()
	defer rd.mu.Unlock()
	if rd.cache == nil {
		rd.cache = map[string]*PageContactView{}
	}
	rd.cache[pageCacheKey(v.Contact, v.Ring)] = v
	return nil
}

// pageKeepName keeps the name on a contact's card beside what reading them
// needs, so one who is read no more, or whose page no longer opens, still has one.
func (s *Service) pageKeepName(contact, name string) {
	done, err := s.pageReady()
	if err != nil {
		return
	}
	defer done()
	if cl := s.pg.st.claims[contact]; cl != nil && cl.Name != name {
		cl.Name = name
		_ = s.pageSave(pageOp(pkClaim, contact, cl))
	}
}

// pageCompareArm sets the contact's compare for today, if it has not run
// and is not set: at a random time within pageCompareSpread, while the
// screen stays open (M4). A screen closed first leaves it for the next
// visit.
func (s *Service) pageCompareArm(contact string, ring pages.Ring, used string) {
	day := dayStart(s.pageNow())
	rd := &s.pg.rd
	rd.mu.Lock()
	defer rd.mu.Unlock()
	if c := rd.cmp[contact]; c != nil && c.day == day {
		return
	}
	if c := rd.cmp[contact]; c != nil && c.stop != nil {
		c.stop()
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(pageCompareSpread)))
	if err != nil {
		return
	}
	c := &pageCmp{day: day, ring: ring, used: used}
	if rd.cmp == nil {
		rd.cmp = map[string]*pageCmp{}
	}
	rd.cmp[contact] = c
	run := func() {
		rd.mu.Lock()
		if c.fired {
			rd.mu.Unlock()
			return
		}
		c.fired = true
		rd.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		s.pageCompareRun(ctx, contact, c)
	}
	after := rd.after
	if after == nil {
		after = func(d time.Duration, f func()) func() bool { return time.AfterFunc(d, f).Stop }
	}
	c.stop = after(time.Duration(n.Int64()), run)
}

// pageCompareRun runs c, fired by its caller, and marks it done (kept in
// the claim, M-3) if it ran; else it may be fired again.
func (s *Service) pageCompareRun(ctx context.Context, contact string, c *pageCmp) {
	ok := s.pageCompare(ctx, contact, c.ring, c.used)
	rd := &s.pg.rd
	rd.mu.Lock()
	c.done, c.fired = ok, ok
	rd.mu.Unlock()
	if ok {
		s.pageMeterSave(contact)
	}
}

// pageCompare is a contact's daily compare (M4): the ring's door from
// each of the contact's stores other than used (the store of the day,
// which a read just asked), not benched, handed to PageContactDoor, so
// 4b's comparisons see what each store serves. Nothing is assembled. Each
// get is made over a read session opened for it alone and closed after
// (fix round 5 r2, M-2): never the read sessions of the screen, so a store
// cannot join this door get to the reads of other contacts it serves. It
// says whether it ran: the screen open, the contact still there, the time
// not run out, and at least one of the other stores reached, if there is
// one to ask. One that reached none has compared nothing, and counting it
// would leave the day without the check the token spend rests on.
func (s *Service) pageCompare(ctx context.Context, contact string, ring pages.Ring, used string) bool {
	pl, err := s.pageReadPlan(contact, ring)
	if err != nil {
		return false
	}
	defer s.pageMeterSave(contact)
	asked, reached := 0, 0
	for _, path := range s.pageReadOrder(contact, pl.paths) {
		if path == used {
			continue
		}
		asked++
		r, err := s.pageReadOpen(ctx, path)
		if err != nil {
			continue
		}
		b, err := s.pageGet(ctx, contact, r, pl.slot, pagestore.HeadName, maxDoorHead)
		_ = r.Close()
		if errors.Is(err, ErrPageMeter) {
			return true
		}
		if pageReplyRefused(err) {
			s.pageBench(contact, path)
		}
		if err == nil || pageReplyRefused(err) || errors.Is(err, pagestore.ErrRefused) {
			reached++
		}
		if err != nil {
			continue
		}
		if _, err := pages.ParseDoor(b, pl.slot); err != nil {
			s.pageBench(contact, path)
			continue
		}
		_, _ = s.PageContactDoor(contact, pl.slot, b)
	}
	return ctx.Err() == nil && (asked == 0 || reached > 0)
}

// PageContactPicture fetches one picture of a contact's page (a Media of
// an item or the card) from the pictures' slot the grant gave, from the
// contact's store of the day, or another if that one fails, and opens it.
// Metered as a page read.
func (s *Service) PageContactPicture(ctx context.Context, contact string, m pages.Media) ([]byte, error) {
	pl, err := s.pageReadPlan(contact, pages.RingCard)
	if err != nil {
		return nil, err
	}
	defer s.pageMeterSave(contact)
	var errs []error
	for _, path := range s.pageReadOrder(contact, pl.paths) {
		r, err := s.pageSession(ctx, path)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		b, err := s.pageFetch(ctx, contact, path, r, pl.blob, m.Blob, pages.MaxObject)
		if errors.Is(err, ErrPageMeter) {
			return nil, err
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		plain, err := pages.OpenPicture(b, m)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		return plain, nil
	}
	return nil, errors.Join(append([]error{ErrPageNoStoreAnswered}, errs...)...)
}
