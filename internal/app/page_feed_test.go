package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	goimage "image"
	"image/png"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

// feedPair is account a connected with each of n others, every account on a
// store of its own, each having set a card.
func feedPair(t *testing.T, names ...string) (net *pg5Net, a *pgDevice, others []*pgDevice, stores []*pgSrv, ids []string) {
	t.Helper()
	net = newPg5Net(t)
	a = net.account(net.store())
	for _, name := range names {
		srv := net.store()
		d := net.account(srv)
		if err := d.s.PageSetCard(context.Background(), name, "note of "+name); err != nil {
			t.Fatal(err)
		}
		bInA, _ := pgConnect(t, a, d, pages.ModeLink)
		others, stores, ids = append(others, d), append(stores, srv), append(ids, bInA)
	}
	return net, a, others, stores, ids
}

func feedTexts(f *PageFeed) []string {
	out := []string{}
	for _, p := range f.Posts {
		out = append(out, p.Text)
	}
	return out
}

func feedPerson(t *testing.T, f *PageFeed, id string) PageFeedPerson {
	t.Helper()
	for _, p := range f.People {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("no person %q in %+v", id, f.People)
	return PageFeedPerson{}
}

func feedRefresh(t *testing.T, d *pgDevice) *PageFeed {
	t.Helper()
	f, err := d.s.PageFeedRefresh(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestPageFeedOffSaysOff(t *testing.T) {
	w := newPgWorld(t)
	d := w.device()
	d.s.pg.getenv = func(string) string { return "" }
	ctx := context.Background()
	_, e1 := d.s.PageFeedCached()
	_, e2 := d.s.PageFeedRefresh(ctx)
	_, _, e3 := d.s.PageFeedImage(ctx, "", "x", 0, false)
	_, e4 := d.s.PageCard()
	_, e5 := d.s.PageScreenWarnings()
	for i, err := range []error{e1, e2, e3, e4, e5} {
		if !errors.Is(err, ErrSocialOff) {
			t.Fatalf("call %d with Social off: %v", i+1, err)
		}
	}
	d.s.PageScreenCloseStart()
	if d.dials != 0 || d.s.pg.st != nil {
		t.Fatalf("Social off dialled %d times or read the table", d.dials)
	}
}

func TestPageFeedCachedThenRefreshNewestFirst(t *testing.T) {
	net, a, others, _, ids := feedPair(t, "Zed", "amy")
	ctx := context.Background()
	if err := a.s.PageSetCard(ctx, "Me", ""); err != nil {
		t.Fatal(err)
	}
	for _, p := range []struct {
		d    *pgDevice
		text string
	}{{others[0], "zed one"}, {a, "mine"}, {others[1], "amy one"}, {others[0], "zed two"}} {
		net.clk.add(time.Minute)
		pgPost(t, p.d, p.text)
	}
	if err := a.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	cached, err := a.s.PageFeedCached()
	if err != nil {
		t.Fatal(err)
	}
	if got := feedTexts(cached); !slices.Equal(got, []string{"mine"}) {
		t.Fatalf("before a refresh: %v", got)
	}
	if p := feedPerson(t, cached, ids[0]); p.Read || p.Why != "" {
		t.Fatalf("an unread contact shows %+v", p)
	}
	f := feedRefresh(t, a)
	if got := feedTexts(f); !slices.Equal(got, []string{"zed two", "amy one", "mine", "zed one"}) {
		t.Fatalf("feed %v", got)
	}
	var names []string
	for _, p := range f.People {
		names = append(names, p.Name)
	}
	if !slices.Equal(names, []string{"Me", "amy", "Zed"}) {
		t.Fatalf("people %v", names)
	}
	if p := feedPerson(t, f, ids[0]); !p.Read || p.Why != "" || p.Note != "note of Zed" || p.Met {
		t.Fatalf("zed: %+v", p)
	}
	if f.Posts[2].Author != "" || f.Posts[0].Author != ids[0] || f.Posts[0].Pictures == nil {
		t.Fatalf("posts %+v", f.Posts)
	}
}

func TestPageFeedOneContactFailingHidesNoOther(t *testing.T) {
	net, a, others, stores, ids := feedPair(t, "Bo", "Cy")
	pgPost(t, others[0], "from bo")
	if err := a.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	feedRefresh(t, a)
	stores[0].mu.Lock()
	stores[0].down = true
	stores[0].mu.Unlock()
	net.clk.add(time.Hour)
	pgPost(t, others[1], "from cy")
	f := feedRefresh(t, a)
	if got := feedTexts(f); !slices.Equal(got, []string{"from cy", "from bo"}) {
		t.Fatalf("with one store down: %v", got)
	}
	if p := feedPerson(t, f, ids[0]); p.Why != PageWhyUnreachable {
		t.Fatalf("bo: %+v", p)
	}
	if p := feedPerson(t, f, ids[1]); p.Why != "" {
		t.Fatalf("cy: %+v", p)
	}
}

func TestPageFeedUsedUp(t *testing.T) {
	_, a, others, _, ids := feedPair(t, "Bo")
	pgPost(t, others[0], "hi")
	a.s.pg.rd.cap = 10
	if err := a.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	if p := feedPerson(t, feedRefresh(t, a), ids[0]); p.Why != PageWhyUsedUp {
		t.Fatalf("%+v", p)
	}
}

// Shut screen: a refresh gives what is held and says nothing of anyone.
func TestPageFeedRefreshScreenShut(t *testing.T) {
	_, a, others, stores, ids := feedPair(t, "Bo")
	pgPost(t, others[0], "hi")
	f := feedRefresh(t, a)
	if len(f.Posts) != 0 || feedPerson(t, f, ids[0]).Why != "" || stores[0].reads != 0 {
		t.Fatalf("%+v reads %d", f, stores[0].reads)
	}
}

func TestPageFeedReadsFourAtATimeInOneRound(t *testing.T) {
	_, a, _, stores, _ := feedPair(t, "a", "b", "c", "d", "e", "f", "g")
	var mu sync.Mutex
	now, most, gets := 0, 0, 0
	for _, srv := range stores {
		srv.lie = func(pages.Slot, string) []byte {
			mu.Lock()
			now++
			gets++
			most = max(most, now)
			mu.Unlock()
			time.Sleep(40 * time.Millisecond)
			mu.Lock()
			now--
			mu.Unlock()
			return nil
		}
	}
	if err := a.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f, err := a.s.PageFeedRefresh(context.Background())
			if err != nil {
				t.Error(err)
				return
			}
			for _, p := range f.People[1:] {
				if !p.Read {
					t.Errorf("%s not read when the refresh came back", p.Name)
				}
			}
		}()
	}
	wg.Wait()
	mu.Lock()
	first := gets
	mu.Unlock()
	if most > pageFeedAtOnce || most < 2 {
		t.Fatalf("%d contacts read at once", most)
	}
	// A door and a room for each ring of each of seven contacts, once.
	if first != 7*4 {
		t.Fatalf("%d gets for three refreshes at once", first)
	}
	// Side by side screens: a contact just read is not read again.
	feedRefresh(t, a)
	mu.Lock()
	defer mu.Unlock()
	if gets != first {
		t.Fatalf("read again at once: %d gets", gets-first)
	}
}

func TestPageFeedCardReadOnlyWhenDue(t *testing.T) {
	net, a, _, stores, _ := feedPair(t, "Bo")
	if err := a.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	gets := func() int {
		stores[0].mu.Lock()
		defer stores[0].mu.Unlock()
		return stores[0].readGets
	}
	feedRefresh(t, a)
	first := gets()
	net.clk.add(pageFeedAgain)
	feedRefresh(t, a)
	if got := gets() - first; got != 2 {
		t.Fatalf("a minute later: %d gets, want the posts only", got)
	}
	net.clk.add(pageFeedCardAgain)
	second := gets()
	feedRefresh(t, a)
	if got := gets() - second; got != 4 {
		t.Fatalf("ten minutes later: %d gets", got)
	}
}

func TestPageFeedLeftForTheNextRound(t *testing.T) {
	_, a, _, stores, ids := feedPair(t, "Bo")
	if err := a.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	a.s.pg.feedStart = -1
	f := feedRefresh(t, a)
	if p := feedPerson(t, f, ids[0]); p.Why != PageWhyWaiting || stores[0].reads != 0 {
		t.Fatalf("%+v reads %d", p, stores[0].reads)
	}
	a.s.pg.feedStart = 0
	if p := feedPerson(t, feedRefresh(t, a), ids[0]); p.Why != "" || !p.Read {
		t.Fatalf("next round: %+v", p)
	}
}

// TestPageFeedLongestWaitingFirst: a round that runs out of time does not
// leave the same contacts out of the next one.
func TestPageFeedLongestWaitingFirst(t *testing.T) {
	net, a, _, stores, _ := feedPair(t, "a", "b", "c", "d", "e", "f", "g")
	for _, srv := range stores {
		srv.lie = func(pages.Slot, string) []byte { time.Sleep(300 * time.Millisecond); return nil }
	}
	if err := a.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	a.s.pg.feedStart = 200 * time.Millisecond
	read := func() (n int) {
		for _, p := range feedRefresh(t, a).People[1:] {
			if p.Read {
				n++
			}
		}
		return n
	}
	if n := read(); n != pageFeedAtOnce {
		t.Fatalf("%d contacts read in a short round", n)
	}
	net.clk.add(pageFeedAgain)
	if n := read(); n != 7 {
		t.Fatalf("%d of 7 contacts read after two rounds", n)
	}
}

func TestPageFeedWhy(t *testing.T) {
	joined := func(e error) error {
		return errors.Join(ErrPageNoStoreAnswered, fmt.Errorf("store x: %w", e))
	}
	for _, c := range []struct {
		err  error
		want string
	}{
		{ErrPageMeter, PageWhyUsedUp},
		{ErrPageNoGrant, PageWhyReconnect},
		{joined(pages.ErrNoRow), PageWhyShut},
		{joined(&pagestore.ReadError{Err: pagestore.ErrMismatch}), PageWhyBadStore},
		{joined(pagestore.ErrTooBig), PageWhyBadStore},
		{joined(&pagestore.ReadError{Err: pagestore.ErrRefused}), PageWhyRefused},
		{joined(pages.ErrStale), PageWhyStale},
		{joined(errors.New("dial failed")), PageWhyUnreachable},
		{context.DeadlineExceeded, PageWhyUnreachable},
		{errors.New("disk"), PageWhyFailed},
	} {
		if got := pageFeedWhy(c.err); got != c.want {
			t.Errorf("%v: %q, want %q", c.err, got, c.want)
		}
	}
}

func TestPageCardAndNoStoreContact(t *testing.T) {
	_, a, _, _, ids := feedPair(t, "Bo")
	if c, err := a.s.PageCard(); err != nil || c != nil {
		t.Fatalf("no card set: %+v %v", c, err)
	}
	if err := a.s.PageSetCard(context.Background(), "Me", "hello"); err != nil {
		t.Fatal(err)
	}
	c, err := a.s.PageCard()
	if err != nil || c == nil || c.Name != "Me" || c.Note != "hello" {
		t.Fatalf("card %+v %v", c, err)
	}
	c.Name = "changed"
	if c2, _ := a.s.PageCard(); c2.Name != "Me" {
		t.Fatal("PageCard hands out the page's own card")
	}
	a.s.pg.st.claims[ids[0]].Grant.Stores = nil
	if err := a.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	if p := feedPerson(t, feedRefresh(t, a), ids[0]); p.Why != PageWhyNoStore {
		t.Fatalf("%+v", p)
	}
}

func TestPageFeedImage(t *testing.T) {
	_, a, others, _, ids := feedPair(t, "Bo")
	ctx := context.Background()
	mine, err := a.s.PagePost(ctx, PagePostInput{Text: "m", Pictures: [][]byte{pgJPEG(t, 900, 600)}})
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := others[0].s.PagePost(ctx, PagePostInput{Text: "t", Pictures: [][]byte{pgJPEG(t, 900, 600)}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	f := feedRefresh(t, a)
	for _, p := range f.Posts {
		if len(p.Pictures) != 1 || p.Pictures[0].W != 900 || p.Pictures[0].H != 600 {
			t.Fatalf("pictures %+v", p.Pictures)
		}
	}
	for _, c := range []struct{ author, post string }{{"", mine}, {ids[0], theirs}} {
		full, typ, err := a.s.PageFeedImage(ctx, c.author, c.post, 0, false)
		if err != nil || typ != "image/jpeg" || len(full) == 0 {
			t.Fatalf("%q: %v %s %d", c.author, err, typ, len(full))
		}
		pv, _, err := a.s.PageFeedImage(ctx, c.author, c.post, 0, true)
		if err != nil || len(pv) == 0 || len(pv) >= len(full) {
			t.Fatalf("%q preview: %v %d of %d", c.author, err, len(pv), len(full))
		}
		for _, bad := range []struct {
			post string
			n    int
		}{{c.post, 1}, {c.post, -1}, {"nope", 0}, {"", 0}} {
			if _, _, err := a.s.PageFeedImage(ctx, c.author, bad.post, bad.n, false); !errors.Is(err, ErrPageNoPicture) {
				t.Fatalf("%q %+v: %v", c.author, bad, err)
			}
		}
	}
	// A picture that is not the kind it says it is is not shown.
	a.s.pg.rd.mu.Lock()
	a.s.pg.rd.cache[pageCacheKey(ids[0], pages.RingPage)].Items[0].Media[0].Type = "png"
	a.s.pg.rd.mu.Unlock()
	if _, _, err := a.s.PageFeedImage(ctx, ids[0], theirs, 0, false); !errors.Is(err, ErrPageNoPicture) {
		t.Fatalf("a jpeg called png: %v", err)
	}
}

func TestPageScreenWarnings(t *testing.T) {
	net := newPg5Net(t)
	s1, s2 := net.store(), net.store()
	a := net.account(s1, s2)
	id1, id2 := s1.node.String(), s2.node.String()
	warn := func() map[string]PageScreenWarning {
		t.Helper()
		ws, err := a.s.PageScreenWarnings()
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]PageScreenWarning{}
		for _, w := range ws {
			if w.Line == "" || strings.Contains(w.Line, "\n") {
				t.Fatalf("not one line: %+v", w)
			}
			out[w.Kind+" "+w.Store] = w
		}
		return out
	}
	if ws := warn(); len(ws) != 0 {
		t.Fatalf("a healthy page warns %v", ws)
	}
	ps := a.s.pg.st.stores[id1]
	for _, c := range []struct {
		set   func()
		kind  string
		token string
		say   string
	}{
		{func() { ps.Removed = true }, "removed", "", "removed your page"},
		{func() { ps.NeedCode = true }, "need-code", "", "new code"},
		{func() { ps.Admitted = false }, "not-on-store", "", "code ran out or was refused"},
		{func() { ps.Rollback = true }, "rollback", "", "old copy"},
		{func() { ps.Token = true }, "token-waiting", PageTokenCancel, "still being turned"},
		{func() { ps.Token, ps.Held = true, PageWarnKeyUnknown }, PageWarnKeyUnknown, PageTokenCancel, "not used"},
		{func() { ps.Token, ps.Held = true, PageWarnKeyUnnamed }, PageWarnKeyUnnamed, PageTokenCancel, "waits"},
	} {
		was := *ps
		c.set()
		w, ok := warn()[c.kind+" "+id1]
		if !ok || w.Token != c.token || !strings.Contains(w.Line, c.say) || !strings.HasPrefix(w.Line, "Store …"+id1[len(id1)-6:]) {
			t.Fatalf("%s: %+v (%v)", c.kind, w, warn())
		}
		*ps = was
	}
	// Two keys named for one store: with this device's token held, the
	// person goes on or cancels; with none, there is nothing to decide.
	k := func(b byte) []byte { return []byte(strings.Repeat(string([]byte{b}), pages.TokenKeyIDSize)) }
	a.s.pg.st.self.Rec.Keys = []pageKey{{Node: id2, Key: k(1)}, {Node: id2, Key: k(2)}}
	w := warn()[PageWarnKeyMismatch+" "+id2]
	if w.Token != "" || w.Detail != pageWarnText[PageWarnKeyMismatch] || !strings.Contains(w.Line, "another key") {
		t.Fatalf("%+v", w)
	}
	p2 := a.s.pg.st.stores[id2]
	p2.Token, p2.Held = true, PageWarnKeyMismatch
	if w := warn()[PageWarnKeyMismatch+" "+id2]; w.Token != PageTokenDecide || !strings.Contains(w.Line, "held back") {
		t.Fatalf("%+v", w)
	}
}

func TestPageStoreShort(t *testing.T) {
	if got := pageStoreShort("12D3KooWabcdefgh"); got != "Store …cdefgh" {
		t.Fatal(got)
	}
	if got := pageStoreShort("ab"); got != "Store …ab" {
		t.Fatal(got)
	}
}

// pgClosing counts a read session's closes.
type pgClosing struct {
	pageReader
	n *int
}

func (p pgClosing) Close() error { *p.n++; return nil }

func TestPageScreenCloseStartAndDrop(t *testing.T) {
	_, a, others, _, ids := feedPair(t, "Bo")
	pgPost(t, others[0], "hi")
	ctx := context.Background()
	read := func() error {
		_, err := a.s.PageContactPage(ctx, ids[0], pages.RingPage)
		return err
	}
	if err := a.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	if err := read(); err != nil {
		t.Fatal(err)
	}
	a.s.PageScreenCloseStart()
	// A screen opened right after is another visit, which the close that
	// is still running leaves open.
	if err := a.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := read(); err != nil {
		t.Fatalf("the earlier close shut the new visit: %v", err)
	}
	a.s.PageScreenCloseStart()
	deadline := time.Now().Add(5 * time.Second)
	for !errors.Is(read(), ErrPageScreenShut) {
		if time.Now().After(deadline) {
			t.Fatal("the screen never shut")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := a.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	if err := read(); err != nil {
		t.Fatal(err)
	}
	closed := 0
	a.s.pg.rd.mu.Lock()
	for path, r := range a.s.pg.rd.sess {
		a.s.pg.rd.sess[path] = pgClosing{r, &closed}
	}
	open := len(a.s.pg.rd.sess)
	a.s.pg.rd.mu.Unlock()
	a.s.pageScreenDrop()
	if open == 0 || closed != open || !errors.Is(read(), ErrPageScreenShut) || len(a.s.pg.rd.cmp) != 0 {
		t.Fatalf("after the drop: %d of %d sessions closed", closed, open)
	}
}

// TestPageFeedPostDatedAhead: a contact's word on when they posted keeps no
// post on top. A clock a little ahead of this one is now; a time far ahead is
// none, and the post comes last, after a restart of the app as before it.
func TestPageFeedPostDatedAhead(t *testing.T) {
	net, a, others, _, ids := feedPair(t, "Bo")
	for _, text := range []string{"real", "ahead", "far", "before"} {
		net.clk.add(time.Minute)
		pgPost(t, others[0], text)
	}
	if err := a.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	feedRefresh(t, a)
	now := net.clk.Now().Unix()
	rd := &a.s.pg.rd
	rd.mu.Lock()
	items := rd.cache[pageCacheKey(ids[0], pages.RingPage)].Items
	real := int64(0)
	for i := range items {
		switch items[i].Text {
		case "ahead":
			items[i].At = now + 300
		case "far":
			items[i].At = 1 << 50
		case "before":
			items[i].At = -5
		default:
			real = items[i].At
		}
	}
	rd.mu.Unlock()
	look := func(want map[string]int64, order ...string) {
		t.Helper()
		f, err := a.s.PageFeedCached()
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, p := range f.Posts {
			if p.At != want[p.Text] {
				t.Errorf("%q at %d, want %d", p.Text, p.At, want[p.Text])
			}
			if p.At != 0 {
				got = append(got, p.Text)
			}
		}
		if len(f.Posts) != 4 || !slices.Equal(got, order) || f.Posts[2].At != 0 || f.Posts[3].At != 0 {
			t.Errorf("order: %+v", f.Posts)
		}
	}
	look(map[string]int64{"real": real, "ahead": now}, "ahead", "real")
	net.clk.add(time.Hour) // the time it named has come
	look(map[string]int64{"real": real, "ahead": now + 300}, "ahead", "real")
}

// TestPageMoves: an animated PNG is told from a still one, and bytes that
// are neither end the look.
func TestPageMoves(t *testing.T) {
	var still bytes.Buffer
	if err := png.Encode(&still, goimage.NewGray(goimage.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	b := still.Bytes()
	const ihdr = 8 + 25
	moving := slices.Concat(b[:ihdr], []byte{0, 0, 0, 8}, []byte("acTL"), make([]byte, 12), b[ihdr:])
	for name, c := range map[string]struct {
		data []byte
		want bool
	}{
		"still":         {b, false},
		"moving":        {moving, true},
		"cut short":     {moving[:ihdr+6], false},
		"a huge length": {slices.Concat(b[:8], []byte{255, 255, 255, 255}, []byte("tEXt"), make([]byte, 40)), false},
		"jpeg":          {[]byte("\xff\xd8\xff\xe0 acTL acTL acTL"), false},
		"nothing":       {nil, false},
	} {
		if got := pageMoves(c.data); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if !pageShows(b, "png") || pageShows(b, "jpeg") || pageShows(moving, "png") {
		t.Error("shown: want the still png as a png, and nothing else")
	}
}

// TestPageCardLine: a contact's name is one visible line that turns nothing
// around it.
func TestPageCardLine(t *testing.T) {
	for in, want := range map[string]string{
		"Ana":                "Ana",
		" a\nb\x01c\u2028d ": "a b c d",
		"\u202egnp.exe":      "gnp.exe",
		"\u200b\u200b":       "",
		"\n":                 "",
		"علي":                "علي",
	} {
		if got := pageCardLine(in); got != want {
			t.Errorf("%q shows as %q, want %q", in, got, want)
		}
	}
	_, a, others, _, ids := feedPair(t, "Bo")
	if err := others[0].s.PageSetCard(context.Background(), "\u202eBo", "x\ny"); err != nil {
		t.Fatal(err)
	}
	if err := a.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	if p := feedPerson(t, feedRefresh(t, a), ids[0]); p.Name != "Bo" || p.Note != "x y" {
		t.Fatalf("the feed shows %q, %q", p.Name, p.Note)
	}
}

// TestPageFeedRefreshWaitsNoLongerThanAsked: a caller whose time is over is
// let go, first or not, and the round it began goes on for the others.
func TestPageFeedRefreshWaitsNoLongerThanAsked(t *testing.T) {
	_, a, _, stores, ids := feedPair(t, "Bo")
	hold, held := make(chan struct{}), make(chan struct{}, 64)
	stores[0].lie = func(pages.Slot, string) []byte {
		held <- struct{}{}
		<-hold
		return nil
	}
	if err := a.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan error, 1)
	go func() {
		_, err := a.s.PageFeedRefresh(ctx)
		got <- err
	}()
	<-held
	cancel()
	select {
	case err := <-got:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Error("the first caller was held by its round")
	}
	close(hold)
	if p := feedPerson(t, feedRefresh(t, a), ids[0]); !p.Read {
		t.Fatalf("the round did not go on: %+v", p)
	}
}

// TestPageSetCardNotKept: a card that could not be saved is not shown as this
// account's.
func TestPageSetCardNotKept(t *testing.T) {
	_, a, _, _, _ := feedPair(t)
	ctx := context.Background()
	if err := a.s.PageSetCard(ctx, "Me", "one"); err != nil {
		t.Fatal(err)
	}
	rev := a.s.pg.st.self.CardRev
	if err := a.s.store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := a.s.PageSetCard(ctx, "Me", "two"); err == nil {
		t.Fatal("saved to a closed store")
	}
	if c, err := a.s.PageCard(); err != nil || c.Note != "one" || a.s.pg.st.self.CardRev != rev {
		t.Fatalf("%+v %v", c, err)
	}
}

// A post goes out without the control characters no reader has a use for, and
// a contact's is shown without them whatever the contact's device did.
func TestPageFeedPostTextCleaned(t *testing.T) {
	ctx := context.Background()
	_, a, others, _, _ := feedPair(t, "Bo")
	bo := others[0]
	id, err := bo.s.PagePost(ctx, PagePostInput{Text: "o\x01ne\x1b\ntwo\tthree\x7f"})
	if err != nil {
		t.Fatal(err)
	}
	text := func(d *pgDevice) string {
		t.Helper()
		ps, err := d.s.PagePosts()
		if err != nil || len(ps) != 1 {
			t.Fatalf("%d posts, %v", len(ps), err)
		}
		return ps[0].Text
	}
	if got := text(bo); got != "one\ntwo\tthree" {
		t.Fatalf("kept as %q", got)
	}
	if err := bo.s.PageEdit(ctx, id, "\x00new\r\nwords"); err != nil {
		t.Fatal(err)
	}
	if got := text(bo); got != "new\nwords" {
		t.Fatalf("edited to %q", got)
	}
	// A device that does not clean what it posts.
	done, err := bo.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	p := bo.s.pg.st.posts[id]
	p.Item.Text, p.Rev = "![im\x01age](x)", bo.s.pageRev(p.Rev)
	err = bo.s.pagePublish(ctx, false)
	done()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	if got := feedTexts(feedRefresh(t, a)); !slices.Equal(got, []string{"![image](x)"}) {
		t.Fatalf("a contact's words shown as %q", got)
	}
}
