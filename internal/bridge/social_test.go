package bridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/pages"
)

// fakeSocial stands in for the core: it writes down every call and answers
// what the test set.
type fakeSocial struct {
	on     bool
	calls  []string
	err    error // every changing call's
	posts  []appsvc.PagePostView
	stores []appsvc.PageStoreView
	card   *pages.Card
	feed   *appsvc.PageFeed
	keep   bool // a failing change is kept all the same, as a publish failure is
	// refresh, when set, runs inside PageFeedRefresh.
	refresh func()
	shut    []appsvc.PageShutPerson
	// held: this device may not have heard; unheard: the last post's yes.
	held, unheard bool
}

func (f *fakeSocial) note(format string, a ...any) {
	f.calls = append(f.calls, fmt.Sprintf(format, a...))
}

func (f *fakeSocial) SocialOn() bool                 { f.note("SocialOn"); return f.on }
func (f *fakeSocial) PageCard() (*pages.Card, error) { f.note("card"); return f.card, nil }
func (f *fakeSocial) PageSetCard(_ context.Context, name, note string) error {
	f.note("setcard %s %s", name, note)
	if f.held {
		return appsvc.ErrPageUnheard
	}
	if f.err == nil || f.keep {
		f.card = &pages.Card{Name: name, Note: note}
	}
	return f.err
}
func (f *fakeSocial) PageSetCardUnheard(ctx context.Context, name, note string) error {
	f.note("setcard-unheard %s", name)
	f.held = false
	return f.PageSetCard(ctx, name, note)
}
func (f *fakeSocial) PagePosts() ([]appsvc.PagePostView, error) { f.note("posts"); return f.posts, nil }
func (f *fakeSocial) PagePost(_ context.Context, in appsvc.PagePostInput) (string, error) {
	f.note("post %s %d", in.Text, len(in.Pictures))
	f.unheard = in.Unheard
	if f.held && !in.Unheard {
		return "", appsvc.ErrPageUnheard
	}
	if f.err != nil && !f.keep {
		return "", f.err
	}
	f.posts = append(f.posts, appsvc.PagePostView{ID: "p1", Text: in.Text})
	return "p1", f.err
}
func (f *fakeSocial) PageEdit(_ context.Context, id, text string) error {
	f.note("edit %s %s", id, text)
	if f.held {
		return appsvc.ErrPageUnheard
	}
	if f.err == nil || f.keep {
		for i := range f.posts {
			if f.posts[i].ID == id {
				f.posts[i].Text = text
			}
		}
	}
	return f.err
}
func (f *fakeSocial) PageEditUnheard(ctx context.Context, id, text string) error {
	f.note("edit-unheard %s", id)
	f.held = false
	return f.PageEdit(ctx, id, text)
}
func (f *fakeSocial) PageShutOut(_ context.Context, id string) error {
	f.note("shutout %s", id)
	return f.err
}
func (f *fakeSocial) PageLetBack(_ context.Context, id string) error {
	f.note("letback %s", id)
	return f.err
}
func (f *fakeSocial) PageKeepAsItIs(id string) error { f.note("keep %s", id); return f.err }
func (f *fakeSocial) PageShutStatus() ([]appsvc.PageShutPerson, error) {
	f.note("shut")
	return f.shut, f.err
}
func (f *fakeSocial) PageErase(_ context.Context, id string) error {
	f.note("erase %s", id)
	if f.err == nil || f.keep {
		f.posts = slices.DeleteFunc(f.posts, func(p appsvc.PagePostView) bool { return p.ID == id })
	}
	return f.err
}
func (f *fakeSocial) PageStores() ([]appsvc.PageStoreView, error) {
	f.note("stores")
	return f.stores, nil
}
func (f *fakeSocial) PageAddStore(_ context.Context, path, code string) error {
	f.note("addstore %s %s", path, code)
	return f.err
}
func (f *fakeSocial) PageCodeMake(m pages.Mode) (string, error) {
	f.note("make %d", m)
	return "CP1-TEST", f.err
}
func (f *fakeSocial) PageCodeRedeem(_ context.Context, code string, camera bool) (string, error) {
	f.note("redeem %s %v", code, camera)
	if f.err != nil {
		return "", f.err
	}
	return "c1", nil
}
func (f *fakeSocial) PageFeedCached() (*appsvc.PageFeed, error) {
	f.note("cached")
	if f.feed == nil {
		return &appsvc.PageFeed{People: []appsvc.PageFeedPerson{{}}, Posts: []appsvc.PageFeedPost{}}, f.err
	}
	return f.feed, f.err
}
func (f *fakeSocial) PageFeedRefresh(context.Context) (*appsvc.PageFeed, error) {
	f.note("refresh")
	if f.refresh != nil {
		f.refresh()
	}
	return &appsvc.PageFeed{}, f.err
}
func (f *fakeSocial) PageFeedImage(_ context.Context, author, post string, n int, preview bool) ([]byte, string, error) {
	f.note("image %q %s %d %v", author, post, n, preview)
	return []byte{1, 2, 3}, "image/jpeg", f.err
}
func (f *fakeSocial) PageScreenWarnings() ([]appsvc.PageScreenWarning, error) {
	f.note("warnings")
	return []appsvc.PageScreenWarning{{Kind: "removed", Line: "x"}}, f.err
}
func (f *fakeSocial) PageTokenGo(id string) error     { f.note("tokengo %s", id); return f.err }
func (f *fakeSocial) PageCancelToken(id string) error { f.note("tokencancel %s", id); return f.err }
func (f *fakeSocial) PageScreenOpen() error           { f.note("open"); return nil }
func (f *fakeSocial) PageScreenCloseStart()           { f.note("close") }

func (f *fakeSocial) did(prefix string) int {
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func socialBridge(f *fakeSocial) *Bridge {
	return &Bridge{ctx: context.Background(), socialTest: f}
}

// socialMethods is every Social call the bridge has, read off the type, so a
// new one is tested by the rules below without being listed.
func socialMethods(t *testing.T) []reflect.Method {
	t.Helper()
	typ := reflect.TypeOf(&Bridge{})
	var out []reflect.Method
	for i := range typ.NumMethod() {
		if m := typ.Method(i); strings.HasPrefix(m.Name, "Social") {
			out = append(out, m)
		}
	}
	if len(out) < 19 {
		t.Fatalf("found only %d Social methods", len(out))
	}
	return out
}

// socialZero calls m on b with zero arguments and returns its results.
func socialZero(b *Bridge, m reflect.Method) (value any, err error) {
	args := []reflect.Value{reflect.ValueOf(b)}
	for i := 1; i < m.Type.NumIn(); i++ {
		args = append(args, reflect.Zero(m.Type.In(i)))
	}
	out := m.Func.Call(args)
	err, _ = out[len(out)-1].Interface().(error)
	if len(out) > 1 {
		value = out[0].Interface()
	}
	return value, err
}

func TestSocialEveryMethodIsClosedToBotsAndTheGate(t *testing.T) {
	names, _ := dispatchMethods(t)
	for _, m := range socialMethods(t) {
		if !slices.Contains(names, m.Name) {
			t.Errorf("%s has no dispatch case", m.Name)
		}
		if ok, why := BotRPC(m.Name); ok || why != whySocial {
			t.Errorf("%s: open to bots %v, %q", m.Name, ok, why)
		}
		f := &fakeSocial{on: true}
		b := socialBridge(f)
		if _, err := b.DispatchBot(m.Name, nil); err == nil || !strings.Contains(err.Error(), "not open to bots") {
			t.Errorf("%s for a bot: %v", m.Name, err)
		}
		b.gated.Store(true)
		if _, err := b.Dispatch(m.Name, nil); !errors.Is(err, ErrAppLocked) {
			t.Errorf("%s behind the gate: %v", m.Name, err)
		}
		b.gated.Store(false)
		b.HoldGate()
		if _, err := b.Dispatch(m.Name, nil); !errors.Is(err, ErrAppLocked) {
			t.Errorf("%s with the gate closing: %v", m.Name, err)
		}
		if len(f.calls) != 0 {
			t.Errorf("%s reached the core while refused: %v", m.Name, f.calls)
		}
	}
	// And the other way: a Social dispatch case names a method of the type.
	for _, n := range names {
		if _, ok := reflect.TypeOf(&Bridge{}).MethodByName(n); strings.HasPrefix(n, "Social") && !ok {
			t.Errorf("dispatch answers %s, which is no method", n)
		}
	}
}

func TestSocialEveryMethodSaysOffWithTheSwitchOff(t *testing.T) {
	for _, m := range socialMethods(t) {
		f := &fakeSocial{}
		v, err := socialZero(socialBridge(f), m)
		if m.Name == "SocialStatus" {
			if err != nil || v.(SocialStatus).On {
				t.Errorf("status with the switch off: %+v %v", v, err)
			}
		} else {
			var coded *CodedError
			if !errors.As(err, &coded) || coded.Code != CodeSocialOff {
				t.Errorf("%s with the switch off: %v", m.Name, err)
			}
		}
		if !slices.Equal(f.calls, []string{"SocialOn"}) {
			t.Errorf("%s with the switch off called %v", m.Name, f.calls)
		}
	}
}

func TestSocialEveryMethodNeedsASession(t *testing.T) {
	for _, m := range socialMethods(t) {
		if _, err := socialZero(&Bridge{ctx: context.Background()}, m); !errors.Is(err, errLocked) {
			t.Errorf("%s with no session: %v", m.Name, err)
		}
	}
}

// socialClock is a lease clock and timer the test moves.
type socialClock struct {
	t      time.Time
	due    time.Time
	f      func()
	stops  int
	armedD time.Duration
}

func (c *socialClock) wire(b *Bridge) {
	c.t = time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	b.screens.now = func() time.Time { return c.t }
	b.screens.after = func(d time.Duration, f func()) func() bool {
		c.due, c.f, c.armedD = c.t.Add(d), f, d
		return func() bool { c.stops++; c.f = nil; return true }
	}
}

// pass moves the clock on, running the timer when it comes due.
func (c *socialClock) pass(d time.Duration) {
	end := c.t.Add(d)
	for c.f != nil && !c.due.After(end) {
		f := c.f
		c.f, c.t = nil, c.due
		f()
	}
	c.t = end
}

func leaseRig(t *testing.T) (*fakeSocial, *Bridge, *socialClock, func(page string)) {
	t.Helper()
	f := &fakeSocial{on: true}
	b := socialBridge(f)
	c := &socialClock{}
	c.wire(b)
	return f, b, c, func(page string) {
		t.Helper()
		if _, err := b.SocialFeedRefresh(page); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSocialScreenOpensAtTheFirstLeaseAndClosesAtTheLast(t *testing.T) {
	f, b, _, refresh := leaseRig(t)
	refresh("a")
	refresh("b")
	refresh("a")
	if f.did("open") != 1 || f.did("close") != 0 {
		t.Fatalf("calls %v", f.calls)
	}
	if f.calls[1] != "open" || f.calls[2] != "refresh" {
		t.Fatalf("the screen opens before the read: %v", f.calls)
	}
	for _, page := range []string{"a", "a", "nobody"} {
		if err := b.SocialScreenClose(page); err != nil {
			t.Fatal(err)
		}
	}
	if f.did("close") != 0 {
		t.Fatal("closed while b shows it")
	}
	if err := b.SocialScreenClose("b"); err != nil {
		t.Fatal(err)
	}
	if f.did("close") != 1 {
		t.Fatalf("calls %v", f.calls)
	}
	refresh("a")
	if f.did("open") != 2 {
		t.Fatal("not opened again")
	}
}

func TestSocialLeaseLapses(t *testing.T) {
	f, _, c, refresh := leaseRig(t)
	refresh("a")
	c.pass(time.Minute)
	refresh("b")
	// A beat a whole minute late still finds the lease.
	c.pass(time.Minute)
	refresh("a")
	if f.did("open") != 1 || f.did("close") != 0 {
		t.Fatalf("calls %v", f.calls)
	}
	// b dies without a word: its lease ends, a keeps the screen.
	for range 3 {
		c.pass(time.Minute)
		refresh("a")
	}
	if f.did("close") != 0 {
		t.Fatal("closed under a live page")
	}
	c.pass(socialLeaseLife - time.Second)
	if f.did("close") != 0 {
		t.Fatal("closed early")
	}
	c.pass(time.Second)
	if f.did("close") != 1 {
		t.Fatalf("not closed %v after the last beat: %v", socialLeaseLife, f.calls)
	}
	if c.f != nil {
		t.Fatal("a timer left armed with no lease")
	}
}

func TestSocialLeaseHeldByACallAndReleasedUnderOne(t *testing.T) {
	f, b, c, refresh := leaseRig(t)
	f.refresh = func() { c.pass(10 * time.Minute) }
	refresh("a")
	if f.did("close") != 0 {
		t.Fatal("lapsed under a call")
	}
	c.pass(socialLeaseLife)
	if f.did("close") != 1 {
		t.Fatal("did not lapse after the call")
	}
	f.refresh = func() {
		if err := b.SocialScreenClose("a"); err != nil {
			t.Fatal(err)
		}
	}
	refresh("a")
	if f.did("close") != 2 || len(b.screens.leases) != 0 {
		t.Fatalf("a call brought a released lease back: %v %v", f.calls, b.screens.leases)
	}
}

// The timer that ends one page's lease leaves another page alone whose call has
// run past its own time.
func TestSocialLeaseUnderACallOutlivesAnothersLapse(t *testing.T) {
	f, b, c, refresh := leaseRig(t)
	refresh("b")
	f.refresh = func() {
		c.pass(10 * time.Minute)
		if b.screens.leases["b"] != nil || b.screens.leases["a"] == nil {
			t.Errorf("under a's call: leases %v", b.screens.leases)
		}
	}
	refresh("a")
	if f.did("close") != 0 || f.did("open") != 1 {
		t.Fatalf("the screen closed under a call: %v", f.calls)
	}
}

func TestSocialLeaseBounds(t *testing.T) {
	f, b, c, refresh := leaseRig(t)
	for _, page := range []string{"", strings.Repeat("x", maxClientIDLen+1)} {
		if _, err := b.SocialFeedRefresh(page); err == nil {
			t.Fatalf("page %q took a lease", page)
		}
	}
	for i := range socialMaxLeases {
		refresh(fmt.Sprint(i))
	}
	if _, err := b.SocialFeedRefresh("one more"); err == nil {
		t.Fatal("no bound on leases")
	}
	refresh("0") // a page that holds one still renews
	c.pass(socialLeaseLife)
	refresh("one more")
	if f.did("close") != 1 {
		t.Fatalf("lapsed leases made no room, or did not close: %v", f.calls)
	}
}

func TestSocialLeasesEndWithTheSession(t *testing.T) {
	f, b, c, refresh := leaseRig(t)
	refresh("a")
	b.mu.Lock()
	b.sessionEnded()
	b.mu.Unlock()
	if len(b.screens.leases) != 0 || c.f != nil || f.did("close") != 0 {
		t.Fatalf("after the session: %v %v", b.screens.leases, f.calls)
	}
	// Another session's screen is opened anew, whatever the last one held.
	refresh("a")
	g := &fakeSocial{on: true}
	b.socialTest = g
	refresh("a")
	if g.did("open") != 1 {
		t.Fatalf("the new session's screen was not opened: %v", g.calls)
	}
}

func TestSocialContactPicturesHoldTheScreen(t *testing.T) {
	f, b, _, _ := leaseRig(t)
	p, err := b.SocialPicture("a", "", "p1", 0, true)
	if err != nil || p.Type != "image/jpeg" || len(p.Data) != 3 || f.did("open") != 0 {
		t.Fatalf("own picture: %+v %v %v", p, err, f.calls)
	}
	if _, err := b.SocialPicture("a", "c1", "p1", 2, false); err != nil || f.did("open") != 1 {
		t.Fatalf("a contact's picture: %v %v", err, f.calls)
	}
	if !slices.Contains(f.calls, `image "c1" p1 2 false`) {
		t.Fatalf("calls %v", f.calls)
	}
	if _, err := b.SocialPicture("", "c1", "p1", 0, false); err == nil {
		t.Fatal("a contact's picture with no page")
	}
}

func dataURL(n int) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(make([]byte, n))
}

func TestSocialPostKeptAndSent(t *testing.T) {
	ok := []appsvc.PageStoreView{{Admitted: true}}
	f := &fakeSocial{on: true, stores: ok}
	b := socialBridge(f)
	got, err := b.SocialPost("hi", []string{dataURL(4)}, false)
	if err != nil || got != (SocialPosted{ID: "p1"}) || !slices.Contains(f.calls, "post hi 1") {
		t.Fatalf("%+v %v %v", got, err, f.calls)
	}
	// A store that did not take it: kept, and said to be unsent.
	f.err, f.keep = errors.New("store x: down"), true
	if got, err = b.SocialPost("hi", nil, false); err != nil || got != (SocialPosted{ID: "p1", Unsent: true}) {
		t.Fatalf("%+v %v", got, err)
	}
	// Not kept at all: a failure, so the page keeps the draft.
	f.keep = false
	if got, err = b.SocialPost("hi", nil, false); err == nil || got.ID != "" {
		t.Fatalf("%+v %v", got, err)
	}
	// No store would take it though none failed.
	f.err = nil
	for _, s := range []appsvc.PageStoreView{{}, {Admitted: true, NeedCode: true}, {Admitted: true, Removed: true}, {Admitted: true, Token: true}} {
		f.stores = []appsvc.PageStoreView{s}
		if got, err = b.SocialPost("hi", nil, false); err != nil || !got.Unsent {
			t.Fatalf("%+v: %+v %v", s, got, err)
		}
	}
}

func TestSocialPostRefusals(t *testing.T) {
	f := &fakeSocial{on: true}
	b := socialBridge(f)
	many := slices.Repeat([]string{dataURL(1)}, pages.MaxMedia+1)
	for name, c := range map[string]struct {
		text string
		pics []string
	}{
		"empty":         {"  \n", nil},
		"nothing seen":  {"\x01 \x1b", nil},
		"not a picture": {"x", []string{"data:text/html;base64,AAAA"}},
		"not base64":    {"x", []string{"data:image/png;base64,!!"}},
		"no bytes":      {"x", []string{"data:image/png;base64,"}},
		"a link":        {"x", []string{"https://example.com/a.png"}},
		"too many":      {"x", many},
		"too large":     {"x", []string{dataURL(socialPicturesMax/2 + 1), dataURL(socialPicturesMax / 2)}},
	} {
		var coded *CodedError
		if _, err := b.SocialPost(c.text, c.pics, false); !errors.As(err, &coded) || coded.Code != CodeSocialRefused {
			t.Errorf("%s: %v", name, err)
		}
	}
	if f.did("post ") != 0 {
		t.Fatalf("the core was asked: %v", f.calls)
	}
}

func TestSocialChangesThatDidNotReachAStore(t *testing.T) {
	down := errors.New("store x: down")
	f := &fakeSocial{on: true, stores: []appsvc.PageStoreView{{Admitted: true}}}
	b := socialBridge(f)
	set := func() (SocialSaved, error) { return b.SocialSetCard("n", "o", false) }
	edit := func() (SocialSaved, error) { return b.SocialEdit("p1", "new", false) }
	erase := func() (SocialSaved, error) { return b.SocialErase("p1") }
	for name, call := range map[string]func() (SocialSaved, error){"card": set, "edit": edit, "erase": erase} {
		for _, c := range []struct {
			err  error
			keep bool
		}{{nil, false}, {down, true}, {down, false}} {
			f.err, f.keep, f.card = c.err, c.keep, nil
			f.posts = []appsvc.PagePostView{{ID: "p1", Text: "old"}}
			got, err := call()
			if failed := c.err != nil && !c.keep; (err != nil) != failed || got.Unsent != (c.err != nil && c.keep) {
				t.Errorf("%s %+v: %+v %v", name, c, got, err)
			}
		}
	}
	// Either half of a card that was not kept is a failure to save.
	for _, was := range []pages.Card{{Name: "n", Note: "older"}, {Name: "older", Note: "o"}} {
		f.err, f.keep, f.card = down, false, &was
		if got, err := set(); err == nil {
			t.Errorf("a card not kept over %+v said saved: %+v", was, got)
		}
	}
	// An edit to nothing: refused in its own words, unless a picture is left.
	f.err, f.keep, f.posts = nil, false, []appsvc.PagePostView{{ID: "p1", Text: "old"}, {ID: "p2", Text: "old", Pictures: []pages.Media{{}}}}
	if _, err := b.SocialEdit("p1", " \n", false); err == nil || !strings.Contains(err.Error(), "Erase it") || f.did("edit p1  ") != 0 {
		t.Fatalf("edit to nothing: %v", err)
	}
	if _, err := b.SocialEdit("p2", "", false); err != nil {
		t.Fatalf("a picture with no words: %v", err)
	}
	f.err, f.posts = nil, nil
	if _, err := b.SocialErase("gone"); err == nil || f.did("erase gone") != 0 {
		t.Fatalf("erase of no post: %v", err)
	}
}

func TestSocialReadsCarryNoKeys(t *testing.T) {
	f := &fakeSocial{
		on:    true,
		card:  &pages.Card{Name: "n", Note: "o", Pic: &pages.Media{Key: "SECRET"}},
		posts: []appsvc.PagePostView{{ID: "p1", At: 5, Text: "t", Expires: 9, Pictures: []pages.Media{{Blob: "BLOB", Key: "SECRET", W: 4, H: 3}}}},
		feed: &appsvc.PageFeed{People: []appsvc.PageFeedPerson{{Name: "me"}, {ID: "c1", Name: "Bo", Note: "hi"}},
			Posts: []appsvc.PageFeedPost{}},
	}
	b := socialBridge(f)
	posts, err := b.SocialPosts()
	if err != nil {
		t.Fatal(err)
	}
	card, err := b.SocialCard()
	if err != nil || card != (SocialCardView{Name: "n", Note: "o"}) {
		t.Fatalf("%+v %v", card, err)
	}
	raw, _ := json.Marshal([]any{posts, card})
	if strings.Contains(string(raw), "SECRET") || strings.Contains(string(raw), "BLOB") {
		t.Fatalf("a key or a name of a blob reached the page: %s", raw)
	}
	if len(posts) != 1 || posts[0].Text != "t" || posts[0].Expires != 9 || posts[0].Pictures[0] != (appsvc.PageFeedPicture{W: 4, H: 3}) {
		t.Fatalf("%+v", posts)
	}
	people, err := b.SocialContacts()
	if err != nil || len(people) != 1 || people[0].ID != "c1" {
		t.Fatalf("%+v %v", people, err)
	}
	if feed, err := b.SocialFeed(); err != nil || feed != f.feed {
		t.Fatalf("%+v %v", feed, err)
	}
	f.card = nil
	if card, err := b.SocialCard(); err != nil || card != (SocialCardView{}) {
		t.Fatalf("no card: %+v %v", card, err)
	}
	stores, err := b.SocialStores()
	if err != nil || stores == nil {
		t.Fatalf("no stores is an empty list: %#v %v", stores, err)
	}
	if w, err := b.SocialWarnings(); err != nil || len(w) != 1 {
		t.Fatalf("%+v %v", w, err)
	}
}

const testStorePath = "/ip4/203.0.113.9/tcp/4001/p2p/12D3KooWDpJ7As7BWAwRMfu1VU2WCqNjvq387JEYKDBj4kx6nXTN/p2p-circuit/p2p/12D3KooWGzBqk6gVgmhHnnrP1zqdrYTQ5xCE5uGbaRFJBPpAo8Ns"
const testStoreID = "12D3KooWGzBqk6gVgmhHnnrP1zqdrYTQ5xCE5uGbaRFJBPpAo8Ns"

func TestSocialAddStore(t *testing.T) {
	f := &fakeSocial{on: true}
	b := socialBridge(f)
	coded := func(err error) string {
		var c *CodedError
		if errors.As(err, &c) {
			return c.Code
		}
		return ""
	}
	if _, err := b.SocialAddStore("not an address", "x"); coded(err) != CodeSocialStore || f.did("addstore") != 0 {
		t.Fatalf("%v", err)
	}
	got, err := b.SocialAddStore(" "+testStorePath+" \n", " CS1 ")
	if err != nil || got.Unsent || !slices.Contains(f.calls, "addstore "+testStorePath+" CS1") {
		t.Fatalf("%+v %v %v", got, err, f.calls)
	}
	f.err = errors.New("store x: refused")
	f.stores = []appsvc.PageStoreView{{ID: testStoreID}}
	if _, err := b.SocialAddStore(testStorePath, "CS1"); coded(err) != CodeSocialStore {
		t.Fatalf("refused: %v", err)
	}
	// It has the page and did not answer now.
	f.stores = []appsvc.PageStoreView{{ID: testStoreID, Admitted: true}}
	if got, err = b.SocialAddStore(testStorePath, "CS1"); err != nil || !got.Unsent {
		t.Fatalf("%+v %v", got, err)
	}
	// It had the page, asked for a new code, and did not take this one.
	f.stores = []appsvc.PageStoreView{{ID: testStoreID, Admitted: true, NeedCode: true}}
	if _, err = b.SocialAddStore(testStorePath, "CS1"); coded(err) != CodeSocialStore {
		t.Fatalf("a code that failed: %v", err)
	}
	f.stores = []appsvc.PageStoreView{{ID: testStoreID, Token: true}}
	if got, err = b.SocialAddStore(testStorePath, "CS2"); err != nil || !got.Unsent {
		t.Fatalf("%+v %v", got, err)
	}
	// A code that only began the token's way: no error, and no page there yet.
	f.err = nil
	if got, err = b.SocialAddStore(testStorePath, "CS2"); err != nil || !got.Unsent {
		t.Fatalf("%+v %v", got, err)
	}
	f.stores = nil
	f.err = errors.New("store 12D3KooWsecret: dial")
	if _, err = b.SocialAddStore(testStorePath, "CS1"); err == nil || strings.Contains(err.Error(), "12D3") {
		t.Fatalf("a store that was not saved: %v", err)
	}
	f.err = appsvc.ErrPageNoNotes
	if _, err = b.SocialAddStore(testStorePath, "CS1"); coded(err) != CodeSocialNoNotes {
		t.Fatalf("%v", err)
	}
}

// TestSocialCallOfAnEndedSession: a call that took its core before a logout
// and got to the lease after the next login leaves the new screen alone.
func TestSocialCallOfAnEndedSession(t *testing.T) {
	was, now := &fakeSocial{on: true}, &fakeSocial{on: true}
	b := socialBridge(was)
	turn := b.screens.session()
	b.screens.drop()
	done, err := b.screens.hold(now, "new", b.screens.session())
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if _, err := b.screens.hold(was, "old", turn); err == nil {
		t.Fatal("held for a session that ended")
	}
	if b.screens.leases["new"] == nil || b.screens.core != socialCore(now) || len(was.calls) != 0 {
		t.Fatalf("the new screen: %v, old calls %v", b.screens.leases, was.calls)
	}
}

func TestSocialConnectAndTokens(t *testing.T) {
	f := &fakeSocial{on: true}
	b := socialBridge(f)
	for _, c := range []struct {
		meet bool
		mode pages.Mode
	}{{true, pages.ModeMeet}, {false, pages.ModeLink}} {
		before := time.Now().Add(c.mode.TTL()).UnixMilli()
		got, err := b.SocialCodeMake(c.meet)
		if err != nil || got.Code != "CP1-TEST" || got.Expires < before || got.Expires > before+5000 {
			t.Fatalf("%+v %v", got, err)
		}
		if !slices.Contains(f.calls, fmt.Sprintf("make %d", c.mode)) {
			t.Fatalf("calls %v", f.calls)
		}
	}
	id, err := b.SocialCodeRedeem(" abc ", true)
	if err != nil || id != "c1" || !slices.Contains(f.calls, "redeem abc true") {
		t.Fatalf("%s %v %v", id, err, f.calls)
	}
	if err := b.SocialTokenGo("s"); err != nil || f.did("tokengo s") != 1 {
		t.Fatal(err)
	}
	if err := b.SocialTokenCancel("s"); err != nil || f.did("tokencancel s") != 1 {
		t.Fatal(err)
	}
	f.err = pages.ErrCodeExpired
	var coded *CodedError
	if _, err := b.SocialCodeRedeem("abc", false); !errors.As(err, &coded) || coded.Code != CodeSocialCode {
		t.Fatalf("%v", err)
	}
}

func TestSocialErrorWords(t *testing.T) {
	for _, c := range []struct {
		err  error
		code string
	}{
		{appsvc.ErrSocialOff, CodeSocialOff},
		{appsvc.ErrPageNoNotes, CodeSocialNoNotes},
		{pages.ErrCodeBad, CodeSocialCode},
		{pages.ErrCodeExpired, CodeSocialCode},
		{pages.ErrCodeUsed, CodeSocialCode},
		{appsvc.ErrPairSelf, CodeSocialCode},
		{appsvc.ErrPairNoCode, CodeSocialCode},
		{appsvc.ErrPairBusy, CodeSocialCode},
		{appsvc.ErrPairRefused, CodeSocialCode},
		{appsvc.ErrPairProof, CodeSocialCode},
		{appsvc.ErrPairCred, CodeSocialCode},
		{appsvc.ErrPairOwnSlots, CodeSocialCode},
		{appsvc.ErrPairNoIdentity, CodeSocialCode},
		{pages.ErrBad, CodeSocialRefused},
		{pages.ErrTooLong, CodeSocialRefused},
		{pages.ErrTooMany, CodeSocialRefused},
		{appsvc.ErrPagePicture, CodeSocialRefused},
		{appsvc.ErrPageUnheard, CodeSocialUnheard},
		{appsvc.ErrPageShutOut, CodeSocialRefused},
		{appsvc.ErrPageNoContact, CodeSocialRefused},
		{appsvc.ErrPageStoreRemoved, CodeSocialStore},
		{appsvc.ErrPageTokenAlone, CodeSocialStore},
		{appsvc.ErrPageTokenNotYet, CodeSocialStore},
	} {
		var coded *CodedError
		if got := socialError(fmt.Errorf("wrapped: %w", c.err)); !errors.As(got, &coded) || coded.Code != c.code || coded.Msg == "" {
			t.Errorf("%v: %v", c.err, got)
		}
	}
	// One without words names nothing of the machine; one already in words stays.
	if got := socialError(errors.New("open /home/ana/page.db: disk")); got == nil || strings.Contains(got.Error(), "ana") {
		t.Fatalf("an unknown error: %v", got)
	}
	said := &CodedError{Code: CodeSocialCode, Msg: "words"}
	if socialError(said) != error(said) || socialError(nil) != nil {
		t.Fatal("an error in words, or none, changed")
	}
}

// A held post says so with its own code, and goes only when the page passes
// the person's yes, which nothing does for it.
func TestSocialUnheardNeedsTheYes(t *testing.T) {
	f := &fakeSocial{on: true, held: true, stores: []appsvc.PageStoreView{{Admitted: true}}, posts: []appsvc.PagePostView{{ID: "p1", Text: "old"}},
		card: &pages.Card{Name: "N", Note: "O"}}
	b := socialBridge(f)
	arg := func(v ...any) (out []json.RawMessage) {
		for _, a := range v {
			j, _ := json.Marshal(a)
			out = append(out, j)
		}
		return out
	}
	var coded *CodedError
	// The page's older two arguments are no yes.
	for _, c := range []struct {
		method string
		args   []any
	}{{"SocialPost", []any{"T", []string{}}}, {"SocialPost", []any{"T", []string{}, false}}, {"SocialEdit", []any{"p1", "E"}},
		{"SocialSetCard", []any{"M", "O"}},
		// Held is said even when the change asked for is what is there.
		{"SocialEdit", []any{"p1", "old"}}, {"SocialSetCard", []any{"N", "O"}}} {
		if _, err := b.Dispatch(c.method, arg(c.args...)); !errors.As(err, &coded) || coded.Code != CodeSocialUnheard {
			t.Errorf("%s %v: %v", c.method, c.args, err)
		}
	}
	if _, err := b.Dispatch("SocialPost", arg("T", []string{}, true)); err != nil || !f.unheard {
		t.Fatalf("with the yes: %v %v", err, f.unheard)
	}
	if _, err := b.Dispatch("SocialEdit", arg("p1", "E", true)); err != nil || f.posts[0].Text != "E" {
		t.Fatalf("edit with the yes: %v %v", err, f.posts[0])
	}
	f.held = true
	if _, err := b.Dispatch("SocialSetCard", arg("M", "O", true)); err != nil || f.card.Name != "M" {
		t.Fatalf("card with the yes: %v %v", err, f.card)
	}
}

// The page sends arguments by place; each must arrive at its own.
func TestSocialDispatchArguments(t *testing.T) {
	f := &fakeSocial{on: true, stores: []appsvc.PageStoreView{{Admitted: true}}, posts: []appsvc.PagePostView{{ID: "p1"}}}
	b := socialBridge(f)
	for _, c := range []struct {
		method string
		args   []any
		want   string
	}{
		{"SocialSetCard", []any{"N", "O"}, "setcard N O"},
		{"SocialSetCard", []any{"N", "O", true}, "setcard-unheard N"},
		{"SocialPost", []any{"T", []string{dataURL(1)}}, "post T 1"},
		{"SocialEdit", []any{"p1", "E"}, "edit p1 E"},
		{"SocialEdit", []any{"p1", "E", true}, "edit-unheard p1"},
		{"SocialShutOut", []any{"c1"}, "shutout c1"},
		{"SocialLetBack", []any{"c1"}, "letback c1"},
		{"SocialKeepAsItIs", []any{"c1"}, "keep c1"},
		{"SocialShut", nil, "shut"},
		{"SocialAddStore", []any{testStorePath, "K"}, "addstore " + testStorePath + " K"},
		{"SocialCodeMake", []any{true}, fmt.Sprintf("make %d", pages.ModeMeet)},
		{"SocialCodeRedeem", []any{"C", true}, "redeem C true"},
		{"SocialFeedRefresh", []any{"pg"}, "refresh"},
		{"SocialPicture", []any{"pg", "c1", "p9", 3, true}, `image "c1" p9 3 true`},
		{"SocialTokenGo", []any{"S"}, "tokengo S"},
		{"SocialTokenCancel", []any{"S"}, "tokencancel S"},
		{"SocialScreenClose", []any{"pg"}, "close"},
		{"SocialErase", []any{"p1"}, "erase p1"},
		{"SocialStatus", nil, "SocialOn"},
		{"SocialCard", nil, "card"},
		{"SocialPosts", nil, "posts"},
		{"SocialStores", nil, "stores"},
		{"SocialContacts", nil, "cached"},
		{"SocialFeed", nil, "cached"},
		{"SocialWarnings", nil, "warnings"},
	} {
		var raw []json.RawMessage
		for _, a := range c.args {
			j, _ := json.Marshal(a)
			raw = append(raw, j)
		}
		f.calls = nil
		if _, err := b.Dispatch(c.method, raw); err != nil || !slices.Contains(f.calls, c.want) {
			t.Errorf("%s: %v %v, want %q", c.method, err, f.calls, c.want)
		}
	}
}
