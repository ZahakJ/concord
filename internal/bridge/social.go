package bridge

// The Social screen's calls (docs/SOCIAL.md §10, slice 8). Every one says
// Social is off while the switch is, and none is open to bots or passes the
// App Lock gate. The page only draws what they return.

import (
	"context"
	"encoding/base64"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/pagenet"
	"github.com/ZahakJ/concord/internal/pages"
)

// socialCore is what these calls need of the running session: *app.Service.
// Tests give the bridge one of their own, so none starts a core.
type socialCore interface {
	SocialOn() bool
	PageCard() (*pages.Card, error)
	PageSetCard(ctx context.Context, name, note string) error
	PageSetCardUnheard(ctx context.Context, name, note string) error
	PagePosts() ([]appsvc.PagePostView, error)
	PagePost(ctx context.Context, in appsvc.PagePostInput) (string, error)
	PageEdit(ctx context.Context, id, text string) error
	PageEditUnheard(ctx context.Context, id, text string) error
	PageShutOut(ctx context.Context, contact string) error
	PageLetBack(ctx context.Context, contact string) error
	PageKeepAsItIs(contact string) error
	PageShutStatus() ([]appsvc.PageShutPerson, error)
	PageErase(ctx context.Context, id string) error
	PageStores() ([]appsvc.PageStoreView, error)
	PageAddStore(ctx context.Context, path, code string) error
	PageCodeMake(mode pages.Mode) (string, error)
	PageCodeRedeem(ctx context.Context, code string, camera bool) (string, error)
	PageFeedCached() (*appsvc.PageFeed, error)
	PageFeedRefresh(ctx context.Context) (*appsvc.PageFeed, error)
	PageFeedImage(ctx context.Context, author, post string, n int, preview bool) ([]byte, string, error)
	PageScreenWarnings() ([]appsvc.PageScreenWarning, error)
	PageTokenGo(store string) error
	PageCancelToken(store string) error
	PageScreenOpen() error
	PageScreenCloseStart()
}

// The codes of a Social call's failure, for the page to branch on.
const (
	CodeSocialOff     = "social-off"
	CodeSocialNoNotes = "social-no-notes" // this device has not joined Notes yet
	CodeSocialCode    = "social-code"     // a connect code that cannot be used
	CodeSocialStore   = "social-store"    // a store that did not take the page
	CodeSocialRefused = "social-refused"  // something that cannot be posted or set
)

var errSocialOff = &CodedError{Code: CodeSocialOff, Msg: "Social is off"}

const (
	// socialCallTime is the longest a call that reaches a store or another
	// device goes on.
	socialCallTime = 60 * time.Second
	// socialPicturesMax is the most the pictures of one post may hold
	// together as they come from the page, before the core scales them.
	socialPicturesMax = 32 << 20
)

// social is the session's core with Social on.
func (b *Bridge) social() (socialCore, error) {
	c, err := b.socialSession()
	if err != nil {
		return nil, err
	}
	if !c.SocialOn() {
		return nil, errSocialOff
	}
	return c, nil
}

func (b *Bridge) socialSession() (socialCore, error) {
	if b.socialTest != nil {
		return b.socialTest, nil
	}
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc, nil
}

func (b *Bridge) socialContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(b.ctx, socialCallTime)
}

// socialError puts a core failure in words for the screen, with a code. One
// it has no words for may name a store, a contact or a file: that goes to the
// log, and the screen gets a plain sentence.
func socialError(err error) error {
	known, e := socialWords(err)
	if !known {
		log.Printf("social: %v", err)
	}
	return e
}

func socialWords(err error) (known bool, e error) {
	coded := func(code, msg string) (bool, error) { return true, &CodedError{Code: code, Msg: msg} }
	var said *CodedError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &said):
		return true, said
	case errors.Is(err, appsvc.ErrSocialOff):
		return true, errSocialOff
	case errors.Is(err, appsvc.ErrPageNoNotes):
		return coded(CodeSocialNoNotes, "This device has not joined your Notes yet.")
	case errors.Is(err, pages.ErrCodeBad):
		return coded(CodeSocialCode, "That is not a connect code.")
	case errors.Is(err, pages.ErrCodeExpired):
		return coded(CodeSocialCode, "That code has expired. Ask for a new one.")
	case errors.Is(err, pages.ErrCodeUsed):
		return coded(CodeSocialCode, "That code was already used. Ask for a new one.")
	case errors.Is(err, appsvc.ErrPairSelf):
		return coded(CodeSocialCode, "That is your own code.")
	case errors.Is(err, appsvc.ErrPairNoCode):
		return coded(CodeSocialCode, "That code is no longer open on the other device: it was used or has expired. Ask for a new one.")
	case errors.Is(err, appsvc.ErrPairBusy):
		return coded(CodeSocialCode, "Someone else is using that code right now. Ask for a new one.")
	case errors.Is(err, appsvc.ErrPairRefused), errors.Is(err, appsvc.ErrPairProof),
		errors.Is(err, appsvc.ErrPairCred), errors.Is(err, appsvc.ErrPairOwnSlots):
		return coded(CodeSocialCode, "The other device did not finish connecting. Ask for a new code.")
	case errors.Is(err, appsvc.ErrPairNoIdentity):
		return coded(CodeSocialCode, "This device cannot connect yet. Try again when Concord is online.")
	case errors.Is(err, pages.ErrBad), errors.Is(err, pages.ErrTooLong):
		return coded(CodeSocialRefused, "That is too long, or holds something a page cannot take.")
	case errors.Is(err, pages.ErrTooMany):
		return coded(CodeSocialRefused, "That is too many. A page holds 500 posts, 10 pictures a post and 512 contacts.")
	case errors.Is(err, appsvc.ErrPagePicture):
		return coded(CodeSocialRefused, "One of those pictures cannot be scaled for your page.")
	case errors.Is(err, appsvc.ErrPageUnheard):
		return coded(CodeSocialUnheard, "Another device of yours may have shut someone out that this one has not heard about.")
	case errors.Is(err, appsvc.ErrPageShutOut):
		return coded(CodeSocialRefused, "You have shut this person out.")
	case errors.Is(err, appsvc.ErrPageNoContact):
		return coded(CodeSocialRefused, "That person is not in your contacts.")
	case errors.Is(err, appsvc.ErrPageStoreRemoved):
		return coded(CodeSocialStore, "That store's operator removed your page.")
	case errors.Is(err, appsvc.ErrPageTokenAlone), errors.Is(err, appsvc.ErrPageTokenNotYet):
		return coded(CodeSocialStore, err.Error())
	}
	return false, errors.New("Concord could not do that. Try again in a moment.")
}

// ---- own card and posts ----

// SocialStatus is whether Social is on. Off is an answer, not a failure:
// the page asks once it is unlocked and shows nothing of Social without it.
type SocialStatus struct {
	On bool `json:"on"`
}

// SocialStatus says whether the Social screen is there to be shown.
func (b *Bridge) SocialStatus() (SocialStatus, error) {
	c, err := b.socialSession()
	if err != nil {
		return SocialStatus{}, err
	}
	return SocialStatus{On: c.SocialOn()}, nil
}

// SocialCardView is the name and note every contact sees.
type SocialCardView struct {
	Name string `json:"name"`
	Note string `json:"note"`
}

// SocialSaved is a change that was kept here. Unsent: no store has it yet.
type SocialSaved struct {
	Unsent bool `json:"unsent"`
}

// SocialCard is this account's card.
func (b *Bridge) SocialCard() (SocialCardView, error) {
	c, err := b.social()
	if err != nil {
		return SocialCardView{}, err
	}
	card, err := c.PageCard()
	if err != nil || card == nil {
		return SocialCardView{}, socialError(err)
	}
	return SocialCardView{Name: card.Name, Note: card.Note}, nil
}

// SocialSetCard sets this account's card. unheard is as SocialPost's.
func (b *Bridge) SocialSetCard(name, note string, unheard bool) (SocialSaved, error) {
	c, err := b.social()
	if err != nil {
		return SocialSaved{}, err
	}
	ctx, cancel := b.socialContext()
	defer cancel()
	set := c.PageSetCard
	if unheard {
		set = c.PageSetCardUnheard
	}
	err = set(ctx, name, note)
	if errors.Is(err, appsvc.ErrPageUnheard) {
		// Held, not kept: said even when the card asked for is the one there.
		return SocialSaved{}, socialError(err)
	}
	if err != nil {
		// Kept here and not sent is not a failure to save: see which.
		if card, cerr := c.PageCard(); cerr != nil || card == nil || card.Name != name || card.Note != note {
			return SocialSaved{}, socialError(err)
		}
	}
	return SocialSaved{Unsent: err != nil || !socialHasStore(c)}, nil
}

// socialHasStore says whether some store takes this page's writes now.
func socialHasStore(c socialCore) bool {
	stores, err := c.PageStores()
	if err != nil {
		return false
	}
	for _, s := range stores {
		if s.Admitted && !s.NeedCode && !s.Removed && !s.Token {
			return true
		}
	}
	return false
}

// SocialPosts is this account's own posts, newest first. A picture is its
// size only: the keys that open pictures stay in the core.
func (b *Bridge) SocialPosts() ([]appsvc.PageFeedPost, error) {
	c, err := b.social()
	if err != nil {
		return nil, err
	}
	posts, err := c.PagePosts()
	if err != nil {
		return nil, socialError(err)
	}
	out := []appsvc.PageFeedPost{}
	for _, p := range posts {
		v := appsvc.PageFeedPost{ID: p.ID, At: p.At, Text: p.Text, Expires: p.Expires, Pictures: []appsvc.PageFeedPicture{}}
		for _, m := range p.Pictures {
			v.Pictures = append(v.Pictures, appsvc.PageFeedPicture{W: m.W, H: m.H})
		}
		out = append(out, v)
	}
	return out, nil
}

// SocialPosted is a new post's id. Unsent: it is kept here and no store has
// it yet.
type SocialPosted struct {
	ID     string `json:"id"`
	Unsent bool   `json:"unsent"`
}

// socialPictures reads the page's data URLs into bytes, within the cap.
func socialPictures(urls []string) ([][]byte, error) {
	refused := &CodedError{Code: CodeSocialRefused, Msg: "One of those is not a picture this can take."}
	tooMuch := &CodedError{Code: CodeSocialRefused, Msg: "Those pictures are too large together. Add fewer."}
	if len(urls) > pages.MaxMedia {
		return nil, socialError(pages.ErrTooMany)
	}
	var out [][]byte
	total := 0
	for _, u := range urls {
		head, body, ok := strings.Cut(u, ";base64,")
		if !ok || !strings.HasPrefix(head, "data:image/") {
			return nil, refused
		}
		if total += base64.StdEncoding.DecodedLen(len(body)); total > socialPicturesMax {
			return nil, tooMuch
		}
		raw, err := base64.StdEncoding.DecodeString(body)
		if err != nil || len(raw) == 0 {
			return nil, refused
		}
		out = append(out, raw)
	}
	return out, nil
}

// SocialPost puts a post on the page. pictures are data URLs. unheard is
// the person's yes to social-unheard: the page passes it only after asking.
func (b *Bridge) SocialPost(text string, pictures []string, unheard bool) (SocialPosted, error) {
	c, err := b.social()
	if err != nil {
		return SocialPosted{}, err
	}
	raw, err := socialPictures(pictures)
	if err != nil {
		return SocialPosted{}, err
	}
	text = domain.CleanBody(text) // as the core does: what is left may be nothing
	if strings.TrimSpace(text) == "" && len(raw) == 0 {
		return SocialPosted{}, &CodedError{Code: CodeSocialRefused, Msg: "Write something or add a picture."}
	}
	ctx, cancel := b.socialContext()
	defer cancel()
	id, err := c.PagePost(ctx, appsvc.PagePostInput{Text: text, Pictures: raw, Unheard: unheard})
	// An id with an error is a post kept here that a store did not take.
	if id == "" {
		if err == nil {
			err = errors.New("the post was not kept")
		}
		return SocialPosted{}, socialError(err)
	}
	return SocialPosted{ID: id, Unsent: err != nil || !socialHasStore(c)}, nil
}

// SocialEdit changes a post's text. unheard is as SocialPost's.
func (b *Bridge) SocialEdit(id, text string, unheard bool) (SocialSaved, error) {
	c, err := b.social()
	if err != nil {
		return SocialSaved{}, err
	}
	text = domain.CleanBody(text)
	if strings.TrimSpace(text) == "" {
		if p, ok := socialPost(c, id); ok && len(p.Pictures) == 0 {
			return SocialSaved{}, &CodedError{Code: CodeSocialRefused, Msg: "A post needs words or a picture. Erase it if you want it gone."}
		}
	}
	ctx, cancel := b.socialContext()
	defer cancel()
	edit := c.PageEdit
	if unheard {
		edit = c.PageEditUnheard
	}
	err = edit(ctx, id, text)
	if errors.Is(err, appsvc.ErrPageUnheard) {
		return SocialSaved{}, socialError(err) // held, as in SocialSetCard
	}
	if err != nil {
		if p, ok := socialPost(c, id); !ok || p.Text != text {
			return SocialSaved{}, socialError(err)
		}
	}
	return SocialSaved{Unsent: err != nil || !socialHasStore(c)}, nil
}

// SocialErase erases a post here and asks each store to delete it.
func (b *Bridge) SocialErase(id string) (SocialSaved, error) {
	c, err := b.social()
	if err != nil {
		return SocialSaved{}, err
	}
	if _, ok := socialPost(c, id); !ok {
		return SocialSaved{}, &CodedError{Code: CodeSocialRefused, Msg: "That post is not on your page."}
	}
	ctx, cancel := b.socialContext()
	defer cancel()
	err = c.PageErase(ctx, id)
	if err != nil {
		if _, ok := socialPost(c, id); ok {
			return SocialSaved{}, socialError(err)
		}
	}
	return SocialSaved{Unsent: err != nil || !socialHasStore(c)}, nil
}

func socialPost(c socialCore, id string) (appsvc.PagePostView, bool) {
	posts, err := c.PagePosts()
	if err != nil {
		return appsvc.PagePostView{}, false
	}
	for _, p := range posts {
		if p.ID == id {
			return p, true
		}
	}
	return appsvc.PagePostView{}, false
}

// ---- stores ----

// SocialStores is the stores this page uses.
func (b *Bridge) SocialStores() ([]appsvc.PageStoreView, error) {
	c, err := b.social()
	if err != nil {
		return nil, err
	}
	stores, err := c.PageStores()
	if err != nil {
		return nil, socialError(err)
	}
	if stores == nil {
		stores = []appsvc.PageStoreView{}
	}
	return stores, nil
}

// SocialAddStore adds a store by its address and the code its operator gave,
// and puts the page there.
func (b *Bridge) SocialAddStore(path, code string) (SocialSaved, error) {
	c, err := b.social()
	if err != nil {
		return SocialSaved{}, err
	}
	path, code = strings.TrimSpace(path), strings.TrimSpace(code)
	where, err := pagenet.ParsePath(path)
	if err != nil {
		return SocialSaved{}, &CodedError{Code: CodeSocialStore, Msg: "That is not a store address. Copy the whole address its operator gave."}
	}
	ctx, cancel := b.socialContext()
	defer cancel()
	err = c.PageAddStore(ctx, path, code)
	if known, e := socialWords(err); known && err != nil {
		return SocialSaved{}, e
	}
	// No error is not yet the page on the store: a code may only have begun
	// the token's way. A store that has the page and did not answer now still
	// has it; one that asked for a new code did not take this one.
	stores, serr := c.PageStores()
	if serr == nil {
		for _, s := range stores {
			if s.ID == where.Store.String() {
				if err == nil {
					return SocialSaved{Unsent: s.Token || !s.Admitted}, nil
				}
				if (s.Admitted && !s.NeedCode) || s.Token {
					return SocialSaved{Unsent: true}, nil
				}
				return SocialSaved{}, &CodedError{Code: CodeSocialStore, Msg: "The store did not take your page. It could not be reached, or the code is wrong or already used."}
			}
		}
	}
	return SocialSaved{}, socialError(err)
}

// SocialTokenGo goes on with a store's token that a warning holds back.
func (b *Bridge) SocialTokenGo(store string) error {
	c, err := b.social()
	if err != nil {
		return err
	}
	return socialError(c.PageTokenGo(store))
}

// SocialTokenCancel ends a store's token way.
func (b *Bridge) SocialTokenCancel(store string) error {
	c, err := b.social()
	if err != nil {
		return err
	}
	return socialError(c.PageCancelToken(store))
}

// ---- connecting ----

// SocialCode is a connect code to show, and when it stops working (unix ms).
type SocialCode struct {
	Code    string `json:"code"`
	Expires int64  `json:"expires"`
}

// SocialCodeMake makes a one-time connect code: meet is one shown in person
// (two minutes), else one to send (a day).
func (b *Bridge) SocialCodeMake(meet bool) (SocialCode, error) {
	c, err := b.social()
	if err != nil {
		return SocialCode{}, err
	}
	mode := pages.ModeLink
	if meet {
		mode = pages.ModeMeet
	}
	made := time.Now()
	code, err := c.PageCodeMake(mode)
	if err != nil {
		return SocialCode{}, socialError(err)
	}
	return SocialCode{Code: code, Expires: made.Add(mode.TTL()).UnixMilli()}, nil
}

// SocialCodeRedeem connects with whoever made code. camera says it was read
// off their screen, which is what counts as having met.
func (b *Bridge) SocialCodeRedeem(code string, camera bool) (string, error) {
	c, err := b.social()
	if err != nil {
		return "", err
	}
	ctx, cancel := b.socialContext()
	defer cancel()
	id, err := c.PageCodeRedeem(ctx, strings.TrimSpace(code), camera)
	return id, socialError(err)
}

// ---- reading ----

// SocialContacts is the contacts: id, card name and note, met or not.
func (b *Bridge) SocialContacts() ([]appsvc.PageFeedPerson, error) {
	f, err := b.SocialFeed()
	if err != nil {
		return nil, err
	}
	out := []appsvc.PageFeedPerson{}
	for _, p := range f.People {
		if p.ID != "" {
			out = append(out, p)
		}
	}
	return out, nil
}

// SocialFeed is the feed from what is held, with nothing fetched.
func (b *Bridge) SocialFeed() (*appsvc.PageFeed, error) {
	c, err := b.social()
	if err != nil {
		return nil, err
	}
	f, err := c.PageFeedCached()
	return f, socialError(err)
}

// SocialFeedRefresh reads the contacts' pages and returns the feed. page is
// the calling page's id: the screen stays open while it goes on asking.
func (b *Bridge) SocialFeedRefresh(page string) (*appsvc.PageFeed, error) {
	turn := b.screens.session()
	c, err := b.social()
	if err != nil {
		return nil, err
	}
	done, err := b.screens.hold(c, page, turn)
	if err != nil {
		return nil, err
	}
	defer done()
	// The core bounds a round itself; this bounds the wait for one.
	ctx, cancel := b.socialContext()
	defer cancel()
	f, err := c.PageFeedRefresh(ctx)
	return f, socialError(err)
}

// SocialPictureData is a picture's bytes and their type.
type SocialPictureData struct {
	Type string `json:"type"`
	Data []byte `json:"data"`
}

// SocialPicture is the picture at place n of a post, or of a card when post
// is empty; author is empty for this account. A contact's is fetched from
// their store, so it holds the screen open for page as a refresh does.
func (b *Bridge) SocialPicture(page, author, post string, n int, preview bool) (SocialPictureData, error) {
	turn := b.screens.session()
	c, err := b.social()
	if err != nil {
		return SocialPictureData{}, err
	}
	if author != "" {
		done, err := b.screens.hold(c, page, turn)
		if err != nil {
			return SocialPictureData{}, err
		}
		defer done()
	}
	ctx, cancel := b.socialContext()
	defer cancel()
	data, typ, err := c.PageFeedImage(ctx, author, post, n, preview)
	if err != nil {
		return SocialPictureData{}, socialError(err)
	}
	return SocialPictureData{Type: typ, Data: data}, nil
}

// SocialWarnings is what is wrong with this page's stores and keys.
func (b *Bridge) SocialWarnings() ([]appsvc.PageScreenWarning, error) {
	c, err := b.social()
	if err != nil {
		return nil, err
	}
	w, err := c.PageScreenWarnings()
	return w, socialError(err)
}

// SocialScreenClose is page leaving the Social screen.
func (b *Bridge) SocialScreenClose(page string) error {
	c, err := b.social()
	if err != nil {
		return err
	}
	b.screens.release(c, page)
	return nil
}

// ---- the screen lease ----

// The core has one screen, open or shut, and any number of pages can show
// it. Each page holds a lease under its id, renewed by its once-a-minute
// refresh: the screen opens at the first and closes when the last ends or
// lapses. socialLeaseLife allows for one refresh coming a whole minute late,
// as a browser does to a tab in the background, and still forgets a page that
// died without saying close within two and a half minutes.
const (
	socialLeaseLife = 150 * time.Second
	socialMaxLeases = 16
)

type socialLease struct {
	until time.Time
	busy  int // calls of the page's under way: it does not lapse under one
}

type socialScreens struct {
	mu     sync.Mutex
	core   socialCore // the session whose screen is open
	turn   int        // counts the sessions that ended
	leases map[string]*socialLease
	stop   func() bool // the timer that ends lapsed leases
	// Tests: the clock and the timer.
	now   func() time.Time
	after func(time.Duration, func()) (stop func() bool)
}

func (s *socialScreens) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// session is asked before a call takes its core, and given to hold.
func (s *socialScreens) session() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turn
}

// hold renews page's lease, opening the screen if it is the first, and
// returns what the call does when it is over. A call that began in a session
// that has ended since holds nothing: it would end the next one's leases.
func (s *socialScreens) hold(c socialCore, page string, turn int) (done func(), err error) {
	if page == "" || len(page) > maxClientIDLen {
		return nil, errors.New("that page has no name")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if turn != s.turn {
		return nil, errors.New("that account is no longer open here")
	}
	if s.core != c {
		s.dropLocked()
		s.core = c
	}
	s.sweepLocked()
	l := s.leases[page]
	if l == nil {
		if len(s.leases) >= socialMaxLeases {
			return nil, errors.New("too many open pages are showing Social")
		}
		if len(s.leases) == 0 {
			if err := c.PageScreenOpen(); err != nil {
				return nil, socialError(err)
			}
		}
		if s.leases == nil {
			s.leases = map[string]*socialLease{}
		}
		l = &socialLease{}
		s.leases[page] = l
	}
	l.busy++
	l.until = s.clock().Add(socialLeaseLife)
	s.armLocked()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		// A lease released while the call ran stays released.
		if s.leases[page] != l {
			return
		}
		l.busy--
		l.until = s.clock().Add(socialLeaseLife)
		s.armLocked()
	}, nil
}

// release ends page's lease, and closes the screen if it was the last. The
// close is only started here: what is left of it can take a minute.
func (s *socialScreens) release(c socialCore, page string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.core != c || s.leases[page] == nil {
		return
	}
	delete(s.leases, page)
	if len(s.leases) == 0 {
		c.PageScreenCloseStart()
	}
	s.armLocked()
}

// sweepLocked ends the leases that lapsed.
func (s *socialScreens) sweepLocked() {
	held := len(s.leases)
	now := s.clock()
	for page, l := range s.leases {
		if l.busy == 0 && !now.Before(l.until) {
			delete(s.leases, page)
		}
	}
	if held > 0 && len(s.leases) == 0 {
		s.core.PageScreenCloseStart()
	}
}

// armLocked sets the timer for the next lease to lapse.
func (s *socialScreens) armLocked() {
	if s.stop != nil {
		s.stop()
		s.stop = nil
	}
	var next time.Time
	for _, l := range s.leases {
		if l.busy == 0 && (next.IsZero() || l.until.Before(next)) {
			next = l.until
		}
	}
	if next.IsZero() {
		return
	}
	after := s.after
	if after == nil {
		after = func(d time.Duration, f func()) func() bool { return time.AfterFunc(d, f).Stop }
	}
	s.stop = after(next.Sub(s.clock()), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.sweepLocked()
		s.armLocked()
	})
}

// drop forgets every lease: the session they were on has ended, and its
// close ends its screen.
func (s *socialScreens) drop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.turn++
	s.dropLocked()
}

func (s *socialScreens) dropLocked() {
	if s.stop != nil {
		s.stop()
		s.stop = nil
	}
	s.leases, s.core = nil, nil
}
