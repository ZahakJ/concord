package app

// What the Social screen shows (SOCIAL §7, §10): the feed, one picture, the
// own card and the warnings in plain words. The screen only draws what these
// return: the order, the reasons a contact was not read and the wording of a
// warning are made here.

import (
	"bytes"
	"context"
	"errors"
	goimage "image"
	_ "image/jpeg" // the two picture kinds a page holds
	_ "image/png"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

// ErrPageNoPicture is a picture that no post or card held here names, or
// that is not the kind of picture it says it is.
var ErrPageNoPicture = errors.New("that picture is not there")

// Why a contact's page was not read at the last try.
const (
	PageWhyUsedUp      = "used-up"     // the day's reading of this contact is spent
	PageWhyReconnect   = "reconnect"   // connected before this device kept what reading needs
	PageWhyShut        = "shut"        // their page no longer opens for this account
	PageWhyRefused     = "refused"     // their store refused to serve it
	PageWhyBadStore    = "bad-store"   // their store sent something that is not their page
	PageWhyStale       = "stale"       // only an older copy than one already seen
	PageWhyFork        = "forked"      // their devices disagree for now
	PageWhyUnreachable = "unreachable" // no store of theirs answered
	PageWhyNoStore     = "no-store"    // they had no store when they connected
	PageWhyWaiting     = "waiting"     // not reached yet in this round
	PageWhyFailed      = "failed"
)

const (
	// pageFeedAtOnce is how many contacts are read at one time: a phone on
	// a slow link opens no more than this many store sessions at once.
	pageFeedAtOnce = 4
	// A round starts no new contact after pageFeedStartWithin and gives one
	// contact pageFeedContactTime, so a refresh answers within a minute
	// however many contacts are away. Who was not reached is first in the
	// next round.
	pageFeedStartWithin = 20 * time.Second
	pageFeedContactTime = 30 * time.Second
	// pageFeedAgain keeps two screens refreshing side by side from spending
	// a contact's daily reading twice.
	pageFeedAgain = 45 * time.Second
	// pageFeedCardAgain: a card changes rarely and costs as much to read as
	// a page of posts.
	pageFeedCardAgain = 10 * time.Minute
	// pageMaxPixels bounds what a contact's picture may ask a screen to
	// decode: about twice the most a page's own pictures are scaled to
	// (2,048 pixels a side).
	pageMaxPixels = 8_000_000
)

// pageFeedState is the feed's own state, under its own lock (held for no
// call out of it).
type pageFeedState struct {
	mu    sync.Mutex
	run   *pageFeedRun         // the round under way; nil when none
	why   map[string]string    // contact → why its last read failed
	tried map[string]time.Time // contact → when it was last tried
	ok    map[string]time.Time // contact → when its posts were last read
	card  map[string]time.Time // contact → when its card was last read
	// first is when a contact's post dated ahead of this device's clock was
	// first seen here: contact → post → unix seconds.
	first map[string]map[string]int64
}

// pageFeedRun is one round: err may be read once done is closed.
type pageFeedRun struct {
	done chan struct{}
	err  error
}

// PageFeedPerson is this account (ID empty) or a contact, as the screen
// shows them.
type PageFeedPerson struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	Note string `json:"note,omitempty"`
	Pic  bool   `json:"pic,omitempty"`
	Met  bool   `json:"met"`
	Why  string `json:"why,omitempty"`
	Read bool   `json:"read"`           // their posts have been read since Concord started
	Shut bool   `json:"shut,omitempty"` // shut out by this account: not read
}

// PageFeedPicture is a post's picture as the screen lays it out; the bytes
// are asked for by the post and the picture's place in it.
type PageFeedPicture struct {
	W int `json:"w,omitempty"`
	H int `json:"h,omitempty"`
}

// PageFeedPost is one post of the feed. Author is empty for this account's.
type PageFeedPost struct {
	Author   string            `json:"author"`
	ID       string            `json:"id"`
	At       int64             `json:"at"`
	Text     string            `json:"text"`
	Pictures []PageFeedPicture `json:"pictures"`
	Expires  int64             `json:"expires,omitempty"`
}

// PageFeed is this account's posts and every contact's, newest first, and
// the people they are by: this account first, then contacts by name.
type PageFeed struct {
	People []PageFeedPerson `json:"people"`
	Posts  []PageFeedPost   `json:"posts"`
}

func pageFeedPost(author, id string, at int64, text string, media []pages.Media, exp int64) PageFeedPost {
	p := PageFeedPost{Author: author, ID: id, At: at, Text: text, Expires: exp, Pictures: []PageFeedPicture{}}
	for _, m := range media {
		p.Pictures = append(p.Pictures, PageFeedPicture{W: m.W, H: m.H})
	}
	return p
}

// SocialOn says whether the Social switch is on: what the screen's calls ask
// before they do anything.
func (s *Service) SocialOn() bool { return s.socialOn() }

// PageCard is this page's card, nil if none was set.
func (s *Service) PageCard() (*pages.Card, error) {
	done, err := s.pageView()
	if err != nil {
		return nil, err
	}
	defer done()
	if s.pg.st.self == nil || s.pg.st.self.Card == nil {
		return nil, nil
	}
	c := *s.pg.st.self.Card
	return &c, nil
}

// pageFeedContact is what a round needs to know of a contact.
type pageFeedContact struct {
	id      string
	met     bool
	noStore bool
	shut    bool
	name    string // as last read, for a contact whose card is not held
}

// pageFeedContacts is the contacts not gone. Callers hold pg.mu.
func (s *Service) pageFeedContacts() []pageFeedContact {
	var out []pageFeedContact
	for id, c := range s.pg.st.contacts {
		if c.Gone {
			continue
		}
		cl := s.pg.st.claims[id]
		fc := pageFeedContact{id: id, met: c.Met, noStore: cl != nil && cl.Grant != nil && len(cl.Grant.Stores) == 0,
			shut: s.pageContactShut(id)}
		if cl != nil {
			fc.name = pageCardLine(cl.Name)
		}
		out = append(out, fc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// PageFeedCached is the feed from what is held now, with nothing fetched.
func (s *Service) PageFeedCached() (*PageFeed, error) {
	done, err := s.pageView()
	if err != nil {
		return nil, err
	}
	me := PageFeedPerson{Met: true, Read: true}
	posts := []PageFeedPost{}
	if self := s.pg.st.self; self != nil && self.Card != nil {
		me.Name, me.Note, me.Pic = self.Card.Name, self.Card.Note, self.Card.Pic != nil
	}
	for _, p := range s.pageLive() {
		it := p.Item
		posts = append(posts, pageFeedPost("", it.ID, it.At, it.Text, it.Media, it.Exp))
	}
	contacts := s.pageFeedContacts()
	done()

	now := s.pageNow().Unix()
	f := &s.pg.feed
	others := []PageFeedPerson{}
	for _, c := range contacts {
		who := PageFeedPerson{ID: c.id, Met: c.met, Name: c.name}
		if c.shut {
			who.Shut = true
			others = append(others, who)
			continue
		}
		if v := s.PageContactCached(c.id, pages.RingCard); v != nil && v.Card != nil {
			who.Name, who.Note, who.Pic = pageCardLine(v.Card.Name), pageCardLine(v.Card.Note), v.Card.Pic != nil
		}
		if v := s.PageContactCached(c.id, pages.RingPage); v != nil {
			who.Read = true
			at := s.pageFeedTimes(c.id, v.Items, now)
			for i, it := range v.Items {
				if it.Exp != 0 && it.Exp <= now {
					continue
				}
				posts = append(posts, pageFeedPost(c.id, it.ID, at[i], it.Text, it.Media, it.Exp))
			}
		}
		f.mu.Lock()
		who.Why = f.why[c.id]
		f.mu.Unlock()
		others = append(others, who)
	}
	sort.SliceStable(others, func(i, j int) bool { return strings.ToLower(others[i].Name) < strings.ToLower(others[j].Name) })
	sort.Slice(posts, func(i, j int) bool {
		a, b := posts[i], posts[j]
		if a.At != b.At {
			return a.At > b.At
		}
		if a.Author != b.Author {
			return a.Author < b.Author
		}
		return a.ID < b.ID
	})
	return &PageFeed{People: append([]PageFeedPerson{me}, others...), Posts: posts}, nil
}

// pageFeedTimes is the time to show for each of a contact's posts. The time
// is the contact's word: one ahead of this device's clock is held at when
// the post was first seen here, so a wrong clock or a lie keeps no post on
// top of the feed, and none is a date a screen cannot write.
func (s *Service) pageFeedTimes(contact string, items []pages.Item, now int64) []int64 {
	f := &s.pg.feed
	f.mu.Lock()
	defer f.mu.Unlock()
	was, held := f.first[contact], map[string]int64{}
	out := make([]int64, len(items))
	for i, it := range items {
		out[i] = max(it.At, 0)
		first, ok := was[it.ID]
		if !ok && it.At > now {
			first, ok = now, true
		}
		if ok {
			held[it.ID] = first
			out[i] = min(out[i], first)
		}
	}
	if f.first == nil {
		f.first = map[string]map[string]int64{}
	}
	f.first[contact] = held
	return out
}

// pageCardLine is a contact's name or note as the screen may show it: one
// line, with nothing in it that turns the text around it, and empty when
// nothing of it can be seen.
func pageCardLine(text string) string {
	text, _ = cleanDisplayName(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, text))
	return text
}

// PageFeedRefresh reads the contacts' pages now and returns the feed. Only
// while the Social screen is open. One round runs at a time: a call made
// while one is under way waits for it, so no more than pageFeedAtOnce
// contacts are ever being read. A contact that fails keeps what was read of
// it before and gets a reason.
func (s *Service) PageFeedRefresh(ctx context.Context) (*PageFeed, error) {
	if !s.socialOn() {
		return nil, ErrSocialOff
	}
	f := &s.pg.feed
	f.mu.Lock()
	run := f.run
	if run == nil {
		// The round is every screen's, so it is no caller's: one going away
		// does not end it, and none waits for it past its own time.
		run = &pageFeedRun{done: make(chan struct{})}
		f.run = run
		go func() {
			run.err = s.pageFeedRound(context.WithoutCancel(ctx))
			f.mu.Lock()
			f.run = nil
			f.mu.Unlock()
			close(run.done)
		}()
	}
	f.mu.Unlock()
	select {
	case <-run.done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if run.err != nil {
		return nil, run.err
	}
	return s.PageFeedCached()
}

func (s *Service) pageFeedRound(ctx context.Context) error {
	done, err := s.pageView()
	if err != nil {
		return err
	}
	contacts := s.pageFeedContacts()
	done()

	f := &s.pg.feed
	f.mu.Lock()
	if f.why == nil {
		f.why, f.tried, f.ok, f.card = map[string]string{}, map[string]time.Time{}, map[string]time.Time{}, map[string]time.Time{}
	}
	slices.SortStableFunc(contacts, func(a, b pageFeedContact) int { return f.tried[a.id].Compare(f.tried[b.id]) })
	f.mu.Unlock()

	start := time.Now()
	slots := make(chan struct{}, pageFeedAtOnce)
	var wg sync.WaitGroup
	for _, c := range contacts {
		if c.shut {
			continue
		}
		slots <- struct{}{}
		if time.Since(start) > s.pageFeedStart() {
			<-slots
			f.mu.Lock()
			f.why[c.id] = PageWhyWaiting
			f.mu.Unlock()
			continue
		}
		wg.Add(1)
		go func(c pageFeedContact) {
			defer func() { <-slots; wg.Done() }()
			s.pageFeedOne(ctx, c)
		}(c)
	}
	wg.Wait()
	return nil
}

func (s *Service) pageFeedStart() time.Duration {
	if s.pg.feedStart != 0 {
		return s.pg.feedStart
	}
	return pageFeedStartWithin
}

// pageFeedOne reads one contact's posts, and its card when that is due.
func (s *Service) pageFeedOne(ctx context.Context, c pageFeedContact) {
	f := &s.pg.feed
	now := s.pageNow()
	f.mu.Lock()
	last, cardAt := f.ok[c.id], f.card[c.id]
	f.tried[c.id] = now
	if c.noStore {
		f.why[c.id] = PageWhyNoStore
	}
	f.mu.Unlock()
	hasPosts := s.PageContactCached(c.id, pages.RingPage) != nil
	if c.noStore || (hasPosts && now.Sub(last) < pageFeedAgain) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, pageFeedContactTime)
	defer cancel()
	_, err := s.PageContactPage(ctx, c.id, pages.RingPage)
	posts := err == nil
	card := false
	if err == nil && (s.PageContactCached(c.id, pages.RingCard) == nil || now.Sub(cardAt) >= pageFeedCardAgain) {
		_, err = s.PageContactPage(ctx, c.id, pages.RingCard)
		card = err == nil
	}
	if errors.Is(err, ErrPageScreenShut) || errors.Is(err, ErrPageShutOut) {
		return // the screen closed, or they were shut out: nothing to say of them
	}
	if errors.Is(err, pages.ErrNoRow) {
		s.pageCacheDrop(c.id) // shut out: what they showed this account goes
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if posts {
		f.ok[c.id] = now
	}
	if card {
		f.card[c.id] = now
	}
	if err == nil {
		delete(f.why, c.id)
		return
	}
	f.why[c.id] = pageFeedWhy(err)
}

// pageCacheDrop drops what is held of a contact's pages, and nothing else of
// what reading them keeps.
func (s *Service) pageCacheDrop(contact string) {
	rd := &s.pg.rd
	rd.mu.Lock()
	defer rd.mu.Unlock()
	for _, r := range pageRings {
		delete(rd.cache, pageCacheKey(contact, r))
	}
}

// pageFeedWhy is a read's error as a reason. A read over several stores
// joins their errors, so what a store did is looked for before the plain
// "none answered".
func pageFeedWhy(err error) string {
	switch {
	case errors.Is(err, ErrPageMeter):
		return PageWhyUsedUp
	case errors.Is(err, ErrPageNoGrant):
		return PageWhyReconnect
	case errors.Is(err, pages.ErrNoRow):
		return PageWhyShut
	case pageReplyRefused(err):
		return PageWhyBadStore
	case errors.Is(err, pagestore.ErrRefused):
		return PageWhyRefused
	case errors.Is(err, pages.ErrFork):
		return PageWhyFork
	case errors.Is(err, pages.ErrStale):
		return PageWhyStale
	case errors.Is(err, ErrPageNoStoreAnswered), errors.Is(err, context.DeadlineExceeded):
		return PageWhyUnreachable
	}
	return PageWhyFailed
}

// PageFeedImage is the picture at place n of a post (or of a person's card,
// when post is empty), its preview if asked and it has one, with its type.
// Author is empty for this account. A contact's is read from their store,
// so only while the Social screen is open.
func (s *Service) PageFeedImage(ctx context.Context, author, post string, n int, preview bool) ([]byte, string, error) {
	m, err := s.pageFeedMedia(author, post, n)
	if err != nil {
		return nil, "", err
	}
	if preview && m.Pv != nil {
		m = *m.Pv
	}
	var data []byte
	if author == "" {
		data, err = s.PagePicture(m)
	} else {
		data, err = s.PageContactPicture(ctx, author, m)
	}
	if err != nil {
		return nil, "", err
	}
	// The kind and the size are the publisher's word until looked at.
	cfg, format, err := goimage.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != m.Type || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > pageMaxPixels/cfg.Height {
		return nil, "", ErrPageNoPicture
	}
	return data, "image/" + format, nil
}

func (s *Service) pageFeedMedia(author, post string, n int) (pages.Media, error) {
	var list []pages.Media
	done, err := s.pageView()
	if err != nil {
		return pages.Media{}, err
	}
	if author == "" {
		if post == "" {
			if self := s.pg.st.self; self != nil && self.Card != nil && self.Card.Pic != nil {
				list = []pages.Media{*self.Card.Pic}
			}
		} else if p := s.pg.st.posts[post]; p != nil {
			list = p.Item.Media
		}
	}
	done()
	if author != "" {
		if post == "" {
			if v := s.PageContactCached(author, pages.RingCard); v != nil && v.Card != nil && v.Card.Pic != nil {
				list = []pages.Media{*v.Card.Pic}
			}
		} else if v := s.PageContactCached(author, pages.RingPage); v != nil {
			for _, it := range v.Items {
				if it.ID == post {
					list = it.Media
					break
				}
			}
		}
	}
	if n < 0 || n >= len(list) {
		return pages.Media{}, ErrPageNoPicture
	}
	return list[n], nil
}

// ---- warnings ----

// What a person can do with a store's held token from the screen.
const (
	PageTokenDecide = "decide" // go on (PageTokenGo) or cancel
	PageTokenCancel = "cancel"
)

// PageScreenWarning is one line of the screen: what is wrong and what to do
// (Line), the longer fixed text if there is one (Detail), the store and
// contacts it is about, and what may be done with the store's token.
type PageScreenWarning struct {
	Kind     string   `json:"kind"`
	Store    string   `json:"store,omitempty"`
	Line     string   `json:"line"`
	Detail   string   `json:"detail,omitempty"`
	Token    string   `json:"token,omitempty"`
	Contacts []string `json:"contacts,omitempty"`
}

// pageStoreShort is a store's id cut to what tells two apart on screen: ids
// share their first letters.
func pageStoreShort(id string) string {
	if len(id) > 6 {
		id = id[len(id)-6:]
	}
	return "Store …" + id
}

// PageScreenWarnings is the key warnings (PageWarnings) and what each store
// of the page is waiting on, in the words the screen shows.
func (s *Service) PageScreenWarnings() ([]PageScreenWarning, error) {
	done, err := s.pageView()
	if err != nil {
		return nil, err
	}
	defer done()
	st := s.pg.st
	out := []PageScreenWarning{}
	decide := func(id string) bool {
		ps := st.stores[id]
		return ps != nil && ps.Token && ps.Held == PageWarnKeyMismatch
	}
	for _, w := range s.pageWarnings() {
		v := PageScreenWarning{Kind: w.Kind, Store: w.Store, Detail: w.Text, Contacts: w.Contacts}
		switch w.Kind {
		case PageWarnKeyMismatch:
			if decide(w.Store) {
				v.Line = pageStoreShort(w.Store) + ": your token is held back, because others were given another key for this store. Go on only if you trust its operator, or cancel."
				v.Token = PageTokenDecide
			} else {
				v.Line = pageStoreShort(w.Store) + ": others were given another key for this store. Ask its operator, or use another store."
			}
		case PageWarnKeySplit:
			v.Line = "Two contacts were given different keys for one store. Tell them: its operator may be telling their pages apart."
		case PageWarnKeyChanged:
			if w.Store != "" {
				v.Line = "A contact's store changed its key. Nothing was changed here. Ask that contact before you trust the store."
			} else {
				v.Line = "A contact's page came signed by a new key and was not taken. If they made a new page, connect again by code."
			}
		case PageWarnStoreAlone:
			v.Line = pageStoreShort(w.Store) + ": no contact can check your key for it yet. Nothing to do until a contact uses this store too."
		case PageWarnKeyUnknown:
			v.Line = pageStoreShort(w.Store) + ": your token is not used, because no contact can check it. Cancel it and ask the operator for a new code."
			v.Token = PageTokenCancel
		case PageWarnKeyUnnamed:
			v.Line = pageStoreShort(w.Store) + ": your token waits until your page on another store names its key. Add a second store, or fix the other one."
			v.Token = PageTokenCancel
		default:
			v.Line = w.Text
		}
		out = append(out, v)
	}
	ids := make([]string, 0, len(st.stores))
	for id := range st.stores {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		ps, v := st.stores[id], PageScreenWarning{Store: id}
		switch {
		case ps.Removed:
			v.Kind, v.Line = "removed", ": its operator removed your page. Use another store."
		case ps.NeedCode:
			v.Kind, v.Line = "need-code", ": it asks for a new code. Ask its operator, then add the store again with that code."
		case ps.Token && ps.Held == "":
			v.Kind, v.Line, v.Token = "token-waiting", ": your code is still being turned into a place there. This takes a while; keep Concord running.", PageTokenCancel
		case ps.Token:
			continue // held: its key warning above says so
		case !ps.Admitted:
			v.Kind, v.Line = "not-on-store", ": your page is not on it. It was not reached, or the code ran out or was refused. Add it again with a code."
		case ps.Rollback:
			v.Kind, v.Line = "rollback", ": it showed an old copy of your page. It is being put right; if this stays, use another store."
		default:
			continue
		}
		v.Line = pageStoreShort(id) + v.Line
		out = append(out, v)
	}
	return out, nil
}
