package app

// Slice 5: connecting and reading (SOCIAL §10, item 5), and the
// conditions set before the token's way is offered (N1 to N5, the rest of
// L2, and the fix check's surviving mutants).

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/pagenet"
	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

// ---- a network of in-process stores and accounts with identities ----

// pg5Net is the stores every account in a test reaches, by path.
type pg5Net struct {
	t      *testing.T
	clk    *pgClock
	stores map[string]*pgSrv
}

func newPg5Net(t *testing.T) *pg5Net {
	return &pg5Net{t: t, clk: &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}, stores: map[string]*pgSrv{}}
}

func (n *pg5Net) store() *pgSrv {
	srv := newPgSrv(n.t, n.clk)
	n.stores[srv.path] = srv
	return srv
}

// account is a device of a new account with an identity (a bare account
// key, which is also its peer id), its page admitted on homes.
func (n *pg5Net) account(homes ...*pgSrv) *pgDevice {
	t := n.t
	w := newPgWorld(t)
	w.clk = n.clk
	w.stores = n.stores
	d := w.device()
	k, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := k.GetPublic().Raw()
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPublicKey(k.GetPublic())
	if err != nil {
		t.Fatal(err)
	}
	d.s.myCredential = raw
	d.s.pg.pair.self = id.String()
	for _, h := range homes {
		if err := d.s.PageAddStore(context.Background(), h.path, h.code()); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

// pgPipe is one end of an in-process stream: framed messages each way.
type pgPipe struct {
	in   <-chan []byte
	out  chan<- []byte
	done chan struct{}
	once *sync.Once
}

func pgPipes() (pgPipe, pgPipe) {
	a, b := make(chan []byte, 8), make(chan []byte, 8)
	done, once := make(chan struct{}), &sync.Once{}
	return pgPipe{in: a, out: b, done: done, once: once}, pgPipe{in: b, out: a, done: done, once: once}
}

func (p pgPipe) Send(b []byte) error {
	select {
	case <-p.done:
		return io.ErrClosedPipe
	default:
	}
	p.out <- bytes.Clone(b)
	return nil
}

func (p pgPipe) Recv() ([]byte, error) {
	select {
	case b := <-p.in:
		return b, nil
	default:
	}
	select {
	case b := <-p.in:
		return b, nil
	case <-p.done:
		select {
		case b := <-p.in:
			return b, nil
		default:
		}
		return nil, io.EOF
	}
}

func (p pgPipe) Close() error { p.once.Do(func() { close(p.done) }); return nil }

// dialTo makes scanner reach issuer for every code; each exchange's error
// on the issuer's side goes to the returned channel.
func dialTo(scanner, issuer *pgDevice) chan error {
	errs := make(chan error, 16)
	scanner.s.pg.pair.dial = func(ctx context.Context, c *pages.Code) (pagePairConn, error) {
		if c.PeerID != issuer.s.pg.pair.self {
			return nil, errors.New("no such device")
		}
		mine, theirs := pgPipes()
		go func() { errs <- issuer.s.pagePairServe(ctx, theirs, scanner.s.pg.pair.self) }()
		return mine, nil
	}
	return errs
}

// pgConnect connects a (minting a code of mode) and b (redeeming it, by
// camera): it returns b's id in a's table and a's in b's.
func pgConnect(t *testing.T, a, b *pgDevice, mode pages.Mode) (bInA, aInB string) {
	t.Helper()
	errs := dialTo(b, a)
	code, err := a.s.PageCodeMake(mode)
	if err != nil {
		t.Fatal(err)
	}
	aInB, err = b.s.PageCodeRedeem(context.Background(), code, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	for id, c := range a.s.pg.st.contacts {
		if !c.Gone && b.s.pg.st.contacts[aInB].Pair == c.Pair {
			return id, aInB
		}
	}
	t.Fatal("a holds no contact with b's pair key")
	return "", ""
}

// pgRead reads contact's ring with the screen open.
func pgRead5(t *testing.T, d *pgDevice, contact string, ring pages.Ring) (*PageContactView, error) {
	t.Helper()
	if err := d.s.PageScreenOpen(); err != nil {
		t.Fatal(err)
	}
	return d.s.PageContactPage(context.Background(), contact, ring)
}

func pgItemTexts(v *PageContactView) []string {
	var out []string
	for _, it := range v.Items {
		out = append(out, it.Text)
	}
	return out
}

func pgPost(t *testing.T, d *pgDevice, text string) {
	t.Helper()
	if _, err := d.s.PagePost(context.Background(), PagePostInput{Text: text}); err != nil {
		t.Fatal(err)
	}
}

// ---- connecting ----

// TestPagePairKeyBothSides (§10 item 5: the pair key matches on both
// sides): a code redeemed adds each account to the other's table with one
// pair key, the contact's id the SHA-256 of its account key, each holding
// the other's grant (door slots, pictures' slot, stores), and met on both
// sides for a code shown in person and read by camera.
func TestPagePairKeyBothSides(t *testing.T) {
	n := newPg5Net(t)
	sa, sb := n.store(), n.store()
	a, b := n.account(sa), n.account(sb)
	bInA, aInB := pgConnect(t, a, b, pages.ModeMeet)
	ca, cb := a.s.pg.st.contacts[bInA], b.s.pg.st.contacts[aInB]
	if ca.Pair == "" || ca.Pair != cb.Pair || !ca.Met || !cb.Met {
		t.Fatalf("a: %+v, b: %+v", ca, cb)
	}
	idB, _, _ := ca.ContactKey()
	if idB != pages.ContactID(sha256Sum(b.s.myCredential)) {
		t.Fatal("the contact is not the SHA-256 of its account key")
	}
	g := a.s.pg.st.claims[bInA].Grant
	if g == nil || g.Door(pages.RingCard) != pages.SlotOf(pages.DoorSigner(b.owner(), pages.RingCard).Public().(ed25519.PublicKey)) ||
		g.BlobSlot() != pages.SlotOf(pages.BlobSigner(b.owner()).Public().(ed25519.PublicKey)) ||
		!slices.Equal(g.Stores, []string{sb.path}) || !bytes.Equal(g.Cred, b.s.myCredential) {
		t.Fatalf("a holds b's grant as %+v", g)
	}
	if g := b.s.pg.st.claims[aInB].Grant; g == nil || g.Door(pages.RingPage) != pages.SlotOf(pages.DoorSigner(a.owner(), pages.RingPage).Public().(ed25519.PublicKey)) {
		t.Fatal("b does not hold a's grant")
	}
	// Each reads the other's card at once: the new contact's row is in the
	// current door (no epoch, §3.7).
	if v, err := pgRead5(t, b, aInB, pages.RingCard); err != nil || v.Store != sa.node.String() {
		t.Fatalf("b reads a: %+v %v", v, err)
	}
	if _, err := pgRead5(t, a, bInA, pages.RingCard); err != nil {
		t.Fatalf("a reads b: %v", err)
	}
}

func sha256Sum(b []byte) [32]byte { return sha256.Sum256(b) }

// TestPageCodeRedeemsOnce (§10 item 5: a code redeems once): the second
// redeeming of a code is refused (ErrCodeUsed) and adds nobody; a code past
// its life is refused (ErrCodeExpired); a code being redeemed is not given
// to a second scanner at the same time; an unknown code is refused.
func TestPageCodeRedeemsOnce(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a, b, c := n.account(s), n.account(s), n.account(s)
	errsB := dialTo(b, a)
	errsC := dialTo(c, a)
	code, err := a.s.PageCodeMake(pages.ModeLink)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := b.s.PageCodeRedeem(ctx, code, false); err != nil {
		t.Fatal(err)
	}
	<-errsB
	if _, err := c.s.PageCodeRedeem(ctx, code, false); !errors.Is(err, pages.ErrCodeUsed) {
		t.Fatalf("the second redeeming: %v", err)
	}
	<-errsC
	if len(a.s.pg.st.contacts) != 1 || len(c.s.pg.st.contacts) != 0 {
		t.Fatal("a used code added a contact")
	}
	// Busy: a code held by an exchange is not given to another.
	code2, _ := a.s.PageCodeMake(pages.ModeLink)
	cc, _ := pages.DecodeCode(code2, n.clk.Now())
	if ic, why := a.s.pageCodeTake(pages.KID(cc.Secret)); ic == nil || why != "" {
		t.Fatal(why)
	}
	if _, err := c.s.PageCodeRedeem(ctx, code2, false); !errors.Is(err, ErrPairBusy) {
		t.Fatalf("a busy code: %v", err)
	}
	<-errsC
	// Expired, by the issuer's clock.
	code3, _ := a.s.PageCodeMake(pages.ModeMeet)
	n.clk.add(pages.ModeMeet.TTL() + time.Second)
	if _, err := c.s.PageCodeRedeem(ctx, code3, true); !errors.Is(err, pages.ErrCodeExpired) {
		t.Fatalf("an expired code: %v", err)
	}
	<-errsC
	// A code a never made (another device's secret, a's address).
	other, _ := pages.NewCode(pages.ModeLink, a.s.pg.pair.self, nil, nil, n.clk.Now())
	if _, err := c.s.PageCodeRedeem(ctx, other.Encode(), false); !errors.Is(err, pages.ErrCodeBad) {
		t.Fatalf("an unknown code: %v", err)
	}
	<-errsC
	if len(c.s.pg.st.contacts) != 0 {
		t.Fatal("c was added")
	}
}

// TestPageConnectMet: "met" only for a code shown in person, and on the
// scanner's side only read by camera; a link code is never met.
func TestPageConnectMet(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	for _, tc := range []struct {
		mode           pages.Mode
		camera         bool
		issuer, reader bool
	}{{pages.ModeMeet, true, true, true}, {pages.ModeMeet, false, true, false}, {pages.ModeLink, true, false, false}} {
		a, b := n.account(s), n.account(s)
		errs := dialTo(b, a)
		code, err := a.s.PageCodeMake(tc.mode)
		if err != nil {
			t.Fatal(err)
		}
		aInB, err := b.s.PageCodeRedeem(context.Background(), code, tc.camera)
		if err != nil || <-errs != nil {
			t.Fatal(err)
		}
		var met bool
		for _, c := range a.s.pg.st.contacts {
			met = c.Met
		}
		if met != tc.issuer || b.s.pg.st.contacts[aInB].Met != tc.reader {
			t.Fatalf("%+v: issuer met %v, scanner met %v", tc, met, b.s.pg.st.contacts[aInB].Met)
		}
	}
}

// TestPageConnectRefusesOthersCred: a grant whose credential is not the
// device's at the other end (a stolen account key presented by another
// device) adds nobody; a scanner that does not hold the code's secret is
// refused before any grant of the issuer's is opened by it, and the code
// stays good; a code of one's own is refused.
func TestPageConnectRefusesOthersCred(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a, b, victim := n.account(s), n.account(s), n.account(s)
	errs := dialTo(b, a)
	b.s.myCredential = victim.s.myCredential
	code, _ := a.s.PageCodeMake(pages.ModeLink)
	if _, err := b.s.PageCodeRedeem(context.Background(), code, false); err == nil {
		t.Fatal("b connected with another account's key")
	}
	if err := <-errs; !errors.Is(err, ErrPairCred) {
		t.Fatalf("the issuer: %v", err)
	}
	if len(a.s.pg.st.contacts) != 0 || len(b.s.pg.st.contacts) != 0 {
		t.Fatal("a contact was added")
	}
	// A scanner with the wrong secret: the issuer's proof does not check.
	c := n.account(s)
	errs = dialTo(c, a)
	code2, _ := a.s.PageCodeMake(pages.ModeLink)
	cc, _ := pages.DecodeCode(code2, n.clk.Now())
	cc.Secret[0] ^= 1
	if _, err := c.s.PageCodeRedeem(context.Background(), cc.Encode(), false); err == nil {
		t.Fatal("a wrong secret connected")
	}
	<-errs
	if _, err := a.s.PageCodeRedeem(context.Background(), code2, false); !errors.Is(err, ErrPairSelf) {
		t.Fatalf("own code: %v", err)
	}
	// Another device of this account passes every check of the exchange, and
	// is refused for the account it names, whatever slots its grant does.
	g, err := a.s.pageGrantOwn()
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := c.s.pageGrantOwn()
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range []*pages.Grant{&g, &stranger} {
		if _, err := a.s.pageConnected(context.Background(), identity.AccountKeyOf(a.s.myCredential), [pages.KeySize]byte{1}, g, false); !errors.Is(err, ErrPairSelf) {
			t.Fatalf("this account as its own contact: %v", err)
		}
	}
	if len(a.s.pg.st.contacts) != 0 {
		t.Fatal("this account is its own contact")
	}
}

// TestPageConnectAgainRebinds (N3, N4): a contact who lost its device
// makes a new page and connects again by code: the re-pair replaces the
// pair key and grant, its slots bound before are let go, and its new page
// is read; a stale page's doors never pin a contact connected by grant.
func TestPageConnectAgainRebinds(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a, r := n.account(s), n.account(s)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	pgPost(t, a, "old page")
	if v, err := pgRead5(t, r, aInR, pages.RingPage); err != nil || !slices.Equal(pgItemTexts(v), []string{"old page"}) {
		t.Fatalf("%v %v", v, err)
	}
	// The contact's new page and device, the same account key.
	a2 := n.account(s)
	a2.s.myCredential, a2.s.pg.pair.self = a.s.myCredential, a.s.pg.pair.self
	if a2.owner() == a.owner() {
		t.Fatal("setup")
	}
	if got, aInR2 := pgConnect(t, a2, r, pages.ModeLink); aInR2 != aInR || got == "" {
		t.Fatalf("connecting again made another contact: %s", aInR2)
	}
	cl := r.s.pg.st.claims[aInR]
	if cl.Moved || len(cl.Doors) != 0 || len(cl.Seen) != 0 || cl.Grant.Door(pages.RingCard) != pages.SlotOf(pages.DoorSigner(a2.owner(), pages.RingCard).Public().(ed25519.PublicKey)) {
		t.Fatalf("the re-pair kept the old binding: %+v", cl)
	}
	pgPost(t, a2, "new page")
	v, err := pgRead5(t, r, aInR, pages.RingPage)
	if err != nil || !slices.Equal(pgItemTexts(v), []string{"new page"}) {
		t.Fatalf("the new page: %v %v", v, err)
	}
	// The old page's doors still open with... nothing: the old pair key is
	// gone. Its door from the old slot is refused as moved.
	sl, d := pgDoor(s, a.owner(), pages.RingCard)
	if _, err := r.s.PageContactDoor(aInR, sl, d); err == nil {
		t.Fatal("the old page's door was taken")
	}
}

// TestPageGrantBindsSlots (N4): a contact connected by code is bound to the
// slots its grant gave from the start: a stale page made with the same
// pair key, whose doors a store serves first, is refused as moved, and the
// contact's real doors are taken.
func TestPageGrantBindsSlots(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	cur, r := n.account(s), n.account(s)
	curInR, rInCur := pgConnect(t, r, cur, pages.ModeLink)
	_ = rInCur
	P := r.s.pg.st.contacts[curInR].Pair
	old := n.account(s)
	raw, _ := base64Raw(P)
	var id pages.ContactID
	rand.Read(id[:])
	pgAddContact(t, old, id, [pages.KeySize]byte(raw))
	if err := old.publish(t); err != nil {
		t.Fatal(err)
	}
	for _, ring := range pageRings {
		sl, d := pgDoor(s, old.owner(), ring)
		if _, err := r.s.PageContactDoor(curInR, sl, d); !errors.Is(err, ErrPageDoorMoved) {
			t.Fatalf("a stale page's door: %v", err)
		}
	}
	if err := cur.publish(t); err != nil {
		t.Fatal(err)
	}
	sl, d := pgDoor(s, cur.owner(), pages.RingCard)
	if _, err := r.s.PageContactDoor(curInR, sl, d); err != nil {
		t.Fatalf("the contact's real door after a stale page's: %v", err)
	}
}

// TestPageConnectOff: with the switch off nothing of connecting or
// reading runs.
func TestPageConnectOff(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a, b := n.account(s), n.account(s)
	code, err := a.s.PageCodeMake(pages.ModeLink)
	if err != nil {
		t.Fatal(err)
	}
	_, aInB := pgConnect(t, a, b, pages.ModeLink)
	errs := dialTo(b, a)
	code2, _ := a.s.PageCodeMake(pages.ModeLink)
	for _, d := range []*pgDevice{a, b} {
		d.s.pg.getenv = func(string) string { return "" }
	}
	if _, err := a.s.PageCodeMake(pages.ModeLink); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	if _, err := b.s.PageCodeRedeem(context.Background(), code, false); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	// The switch is asked before anything is read out of the code.
	if _, err := b.s.PageCodeRedeem(context.Background(), "not a code", false); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	mine, theirs := pgPipes()
	go func() { _ = pairSend(mine, pairHello{}) }()
	if err := a.s.pagePairServe(context.Background(), theirs, b.s.pg.pair.self); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	if err := b.s.PageScreenOpen(); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	if _, err := b.s.PageContactPage(context.Background(), aInB, pages.RingCard); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	if b.s.PageContactCached(aInB, pages.RingCard) != nil {
		t.Fatal("a cached page with the switch off")
	}
	if _, err := b.s.PageContactPicture(context.Background(), aInB, pages.Media{}); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	_ = code2
	select {
	case err := <-errs:
		t.Fatalf("an exchange ran: %v", err)
	default:
	}
}

// ---- reading ----

// TestPageReadOnlyFromScreen: a read session opens only from the Social
// screen's API. Before PageScreenOpen and after PageScreenClose a read is
// refused with no session opened; the timer, the refresh and a publish
// never open one; and outside page_read.go no app file opens one (the
// interface names it once, in page_store.go).
func TestPageReadOnlyFromScreen(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a, r := n.account(s), n.account(s)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	ctx := context.Background()
	if _, err := r.s.PageContactPage(ctx, aInR, pages.RingCard); !errors.Is(err, ErrPageScreenShut) {
		t.Fatalf("before the screen: %v", err)
	}
	n.clk.add(48 * time.Hour)
	pgDue(r)
	pgDue(r)
	if err := r.publish(t); err != nil {
		t.Fatal(err)
	}
	if s.reads != 0 {
		t.Fatalf("%d read sessions without the screen", s.reads)
	}
	if _, err := pgRead5(t, r, aInR, pages.RingCard); err != nil {
		t.Fatal(err)
	}
	if s.reads != 1 {
		t.Fatalf("%d read sessions", s.reads)
	}
	if _, err := r.s.PageContactPage(ctx, aInR, pages.RingPage); err != nil || s.reads != 1 {
		t.Fatalf("a second read opened another session: %v %d", err, s.reads)
	}
	if err := r.s.PageScreenClose(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.PageContactPage(ctx, aInR, pages.RingCard); !errors.Is(err, ErrPageScreenShut) {
		t.Fatalf("after the screen: %v", err)
	}
	if v := r.s.PageContactCached(aInR, pages.RingCard); v == nil || !v.Cached {
		t.Fatal("no cached page")
	}
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		calls := bytes.Count(b, []byte("SocialScreenOpened("))
		switch f {
		case "page_read.go":
			// netDevice's method (its declaration and its call of
			// pagenet's) and pageReadOpen's two. pageReadOpen: under
			// pageSession, and the daily compare's own session (fix
			// round 5 r2, M-2), which runs only from the screen (its
			// timer while open, or the close). pageSession: the read,
			// the picture.
			if calls != 4 || bytes.Count(b, []byte("s.pageReadOpen(")) != 2 || bytes.Count(b, []byte("s.pageSession(")) != 2 {
				t.Fatalf("page_read.go: %d SocialScreenOpened, %d pageSession", calls, bytes.Count(b, []byte("s.pageSession(")))
			}
		case "page_store.go":
			if calls != 1 || !bytes.Contains(b, []byte("\tSocialScreenOpened(ctx context.Context) (pageReader, error)\n")) {
				t.Fatalf("page_store.go names SocialScreenOpened %d times", calls)
			}
		default:
			for _, bad := range []string{"SocialScreenOpened", "ReadSession", ".Heads(", "pageSession("} {
				if bytes.Contains(b, []byte(bad)) {
					t.Fatalf("%s uses %s", f, bad)
				}
			}
		}
	}
}

// TestPageReadHighestAcrossStores (§10 item 5: an older head is refused
// after a newer one; the slice-1 rule across stores): a contact on two
// stores, one of which missed its latest post. The reader takes the newer
// page from its store of the day; with that store gone, the older store's
// page is refused (ErrStale) and nothing older is shown; a store that
// serves a broken door is benched and passed over for the next (failover),
// which is the store of the day from then on.
func TestPageReadHighestAcrossStores(t *testing.T) {
	n := newPg5Net(t)
	s1, s2 := n.store(), n.store()
	a, r := n.account(s1, s2), n.account(s1)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	pgPost(t, a, "one")
	s2.down = true
	n.clk.add(time.Minute)
	_, _ = a.s.PagePost(context.Background(), PagePostInput{Text: "two"}) // s2 misses it
	s2.down = false
	pgStick(r, aInR, s1)
	v, err := pgRead5(t, r, aInR, pages.RingPage)
	if err != nil || !slices.Equal(pgItemTexts(v), []string{"two", "one"}) || v.Store != s1.node.String() {
		t.Fatalf("the newer store's page: %+v %v", v, err)
	}
	s1.down = true
	if _, err := r.s.PageContactPage(context.Background(), aInR, pages.RingPage); !errors.Is(err, pages.ErrStale) {
		t.Fatalf("the older store after the newer: %v", err)
	}
	if v := r.s.PageContactCached(aInR, pages.RingPage); v == nil || !slices.Equal(pgItemTexts(v), []string{"two", "one"}) {
		t.Fatal("the cache moved back")
	}
	// Both caught up; s1 serves a broken door: s2 is read.
	s1.down = false
	n.clk.add(time.Minute)
	pgPost(t, a, "three")
	door := r.s.pg.st.claims[aInR].Grant.Door(pages.RingPage)
	s1.lie = func(slot pages.Slot, name string) []byte {
		if name == pagestore.HeadName && slot == door {
			return bytes.Repeat([]byte{7}, 6000)
		}
		return nil
	}
	v, err = r.s.PageContactPage(context.Background(), aInR, pages.RingPage)
	if err != nil || v.Store != s2.node.String() || !slices.Equal(pgItemTexts(v), []string{"three", "two", "one"}) {
		t.Fatalf("failover: %+v %v", v, err)
	}
	g1 := s1.readGets
	if v, err = r.s.PageContactPage(context.Background(), aInR, pages.RingPage); err != nil || v.Store != s2.node.String() || s1.readGets != g1 {
		t.Fatalf("after the failover: %+v %v, the benched store asked %d times", v, err, s1.readGets-g1)
	}
}

// pgStick makes srv the contact's store of the day on d (M4 draws it).
func pgStick(d *pgDevice, contact string, srv *pgSrv) {
	d.s.pageStick(contact, srv.path)
}

// TestPageReadDoorsCompared: every door read goes through PageContactDoor,
// so 4b's comparisons run on real reads: a contact's door naming another
// token key for a store the reader holds a key for warns key-mismatch, and
// the door's slot and version are taken.
func TestPageReadDoorsCompared(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a, r := n.account(s), n.account(s)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	pgTakeKey(t, r, s, pgKey(1, 1))
	pgTakeKey(t, a, s, pgKey(2, 2))
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if _, err := pgRead5(t, r, aInR, pages.RingCard); err != nil {
		t.Fatal(err)
	}
	cl := r.s.pg.st.claims[aInR]
	sl := cl.Grant.Door(pages.RingCard)
	if v, ok := cl.Doors[hexSlot(sl)]; !ok || v == 0 {
		t.Fatalf("the door read was not taken: %v", cl.Doors)
	}
	if ws, _ := r.s.PageWarnings(); !slices.Contains(pgKinds(ws), PageWarnKeyMismatch) {
		t.Fatalf("no mismatch after a read: %v", pgKinds(ws))
	}
}

// TestPageReadMeterHoldsAgainstHostilePublisher (§10 item 5: per-contact
// meters hold against a hostile publisher; §8: "a reader fetches what it
// scrolls to, within a per-contact daily meter"): a contact whose page
// names pictures as large as a store allows costs the reader at most its
// day's meter, counted on what its store sent. Once it is used, no get is
// made for that contact until the next day; another contact is read as
// before; the meter is kept in the contact's row.
func TestPageReadMeterHoldsAgainstHostilePublisher(t *testing.T) {
	n := newPg5Net(t)
	bad, good := n.store(), n.store()
	h, ok, r := n.account(bad), n.account(good), n.account(good)
	_, hInR := pgConnect(t, h, r, pages.ModeLink)
	_, okInR := pgConnect(t, ok, r, pages.ModeLink)
	if _, err := h.s.PagePost(context.Background(), PagePostInput{Text: "pic", Pictures: [][]byte{pgJPEG(t, 64, 48)}}); err != nil {
		t.Fatal(err)
	}
	v, err := pgRead5(t, r, hInR, pages.RingPage)
	if err != nil || len(v.Items) != 1 || len(v.Items[0].Media) != 1 {
		t.Fatalf("%+v %v", v, err)
	}
	m := v.Items[0].Media[0]
	const capB = 3 << 20
	r.s.pg.rd.cap = capB
	sent0 := bad.sent
	met := false
	for i := 0; i < 200 && !met; i++ {
		_, err := r.s.PageContactPicture(context.Background(), hInR, m)
		switch {
		case errors.Is(err, ErrPageMeter):
			met = true
		case err != nil:
			t.Fatalf("fetch %d: %v", i, err)
		}
	}
	if !met {
		t.Fatal("the meter never held")
	}
	// What is left is less than a picture: the card is read until the
	// day is used up (fix round 5 r2, L-a: a get is made only when its
	// whole ask is left, so a door may still fit when a room no longer
	// does; used up is a read refused with nothing sent).
	for i := 0; i < 2000; i++ {
		before := bad.sent
		if _, err := r.s.PageContactPage(context.Background(), hInR, pages.RingCard); errors.Is(err, ErrPageMeter) && bad.sent == before {
			break
		}
	}
	if got := bad.sent - sent0; got > capB {
		t.Fatalf("%d bytes crossed the wire against a %d day", got, capB)
	}
	sent := bad.sent
	if _, err := r.s.PageContactPage(context.Background(), hInR, pages.RingCard); !errors.Is(err, ErrPageMeter) {
		t.Fatalf("past the meter: %v", err)
	}
	if bad.sent != sent {
		t.Fatal("a body was fetched past the meter")
	}
	if cl := r.s.pg.st.claims[hInR]; cl.Meter < capB-int64(pages.MaxObject) || cl.MeterDay != dayStart(n.clk.Now()) {
		t.Fatalf("the meter was not kept: %d %d", cl.Meter, cl.MeterDay)
	}
	if _, err := r.s.PageContactPage(context.Background(), okInR, pages.RingCard); err != nil {
		t.Fatalf("another contact: %v", err)
	}
	n.clk.add(24 * time.Hour)
	if _, err := r.s.PageContactPage(context.Background(), hInR, pages.RingCard); err != nil {
		t.Fatalf("the next day: %v", err)
	}
}

// TestPageReadMeterCountsRefusedBody (fix round 5, H1): a store that
// answers a picture with a body whose hash is not its name is read in
// full and refused, as pagestore.Client does; what crossed the wire is
// charged to the contact's meter, and the store is benched for the
// contact for the day (M2), so it is not asked again.
func TestPageReadMeterCountsRefusedBody(t *testing.T) {
	n := newPg5Net(t)
	bad := n.store()
	h, r := n.account(bad), n.account(bad)
	_, hInR := pgConnect(t, h, r, pages.ModeLink)
	if _, err := h.s.PagePost(context.Background(), PagePostInput{Text: "pic", Pictures: [][]byte{pgJPEG(t, 64, 48)}}); err != nil {
		t.Fatal(err)
	}
	v, err := pgRead5(t, r, hInR, pages.RingPage)
	if err != nil || len(v.Items) != 1 || len(v.Items[0].Media) != 1 {
		t.Fatalf("%+v %v", v, err)
	}
	m := v.Items[0].Media[0]
	junk := bytes.Repeat([]byte{9}, 1<<20)
	bad.lie = func(_ pages.Slot, name string) []byte {
		if name == m.Blob {
			return junk
		}
		return nil
	}
	before := r.s.pg.rd.meter[hInR].used
	sent := bad.sent
	if _, err := r.s.PageContactPicture(context.Background(), hInR, m); !errors.Is(err, pagestore.ErrMismatch) {
		t.Fatalf("a body whose hash is not its name: %v", err)
	}
	if got, crossed := r.s.pg.rd.meter[hInR].used-before, bad.sent-sent; crossed != int64(len(junk)) || got != crossed {
		t.Fatalf("charged %d for %d bytes sent", got, crossed)
	}
	gets := bad.readGets
	if _, err := r.s.PageContactPicture(context.Background(), hInR, m); !errors.Is(err, ErrPageNoStoreAnswered) || bad.readGets != gets {
		t.Fatalf("a benched store was asked again: %v", err)
	}
	n.clk.add(24 * time.Hour)
	bad.lie = nil
	if _, err := r.s.PageContactPicture(context.Background(), hInR, m); err != nil {
		t.Fatalf("the next day: %v", err)
	}
}

// TestPageReadPicture: a picture of a contact's page is fetched from the
// pictures' slot the grant gave and opened with the item's key.
func TestPageReadPicture(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a, r := n.account(s), n.account(s)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	if _, err := a.s.PagePost(context.Background(), PagePostInput{Text: "pic", Pictures: [][]byte{pgJPEG(t, 64, 48)}}); err != nil {
		t.Fatal(err)
	}
	v, err := pgRead5(t, r, aInR, pages.RingPage)
	if err != nil || len(v.Items) != 1 || len(v.Items[0].Media) != 1 {
		t.Fatalf("%+v %v", v, err)
	}
	m := v.Items[0].Media[0]
	b, err := r.s.PageContactPicture(context.Background(), aInR, m)
	if err != nil || len(b) < 2 || b[0] != 0xff || b[1] != 0xd8 {
		t.Fatalf("the picture: %d bytes, %v", len(b), err)
	}
}

// ---- the conditions before the token's way (N1 to N5, L2) ----

// TestPageCrossStoreRollbackKeepsKey (N1; the fix check's probe): a store
// lagging more than one session's climb serves an older door whose version
// is above a newer door's from the other store. It is taken, but the key
// the newer door named stays: the mismatch holds.
func TestPageCrossStoreRollbackKeepsKey(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	X, Z := newPgSrv(t, clk), newPgSrv(t, clk)
	a := pg5AccountOn(t, clk, X, Z)
	csl := pages.SlotOf(pages.DoorSigner(a.owner(), pages.RingCard).Public().(ed25519.PublicKey))
	r := pg5AccountOn(t, clk, X)
	aInR, _ := pgLink(t, r, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	X.down = true
	for i := 0; i < pageClimbMax+4; i++ {
		var id pages.ContactID
		var P [pages.KeySize]byte
		rand.Read(id[:])
		rand.Read(P[:])
		pgAddContact(t, a, id, P)
		clk.add(time.Minute)
		_ = a.publish(t)
	}
	X.down = false
	_, zOld := pgDoor(Z, a.owner(), pages.RingCard)
	pgTakeKey(t, r, X, pgKey(1, 1))
	pgTakeKey(t, a, X, pgKey(2, 2))
	clk.add(time.Minute)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	_, xNew := pgDoor(X, a.owner(), pages.RingCard)
	if pg5DoorVersion(t, csl, zOld) <= pg5DoorVersion(t, csl, xNew) {
		t.Fatal("setup: Z's older door is not above X's newer one")
	}
	if ws, err := r.s.PageContactDoor(aInR, csl, xNew); err != nil || !slices.Contains(pgKinds(ws), PageWarnKeyMismatch) {
		t.Fatalf("setup: %v %v", err, pgKinds(ws))
	}
	ws, err := r.s.PageContactDoor(aInR, csl, zOld)
	if err != nil || !slices.Contains(pgKinds(ws), PageWarnKeyMismatch) {
		t.Fatalf("store Z's older door erased the mismatch: %v %v", err, pgKinds(ws))
	}
}

// TestPageClaimKeyAgesAlone (N1): each key ages from the last door that
// named it: a key no door has named for pageClaimLife stops counting
// although later doors keep the claim fresh.
func TestPageClaimKeyAgesAlone(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv := newPgSrv(t, clk)
	a, r := pgAccount(t, clk, srv), pgAccount(t, clk, srv)
	aInR, _ := pgLink(t, r, a)
	pgTakeKey(t, r, srv, pgKey(1, 1))
	pgTakeKey(t, a, srv, pgKey(2, 2))
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	pgTake(t, r, aInR, srv, a, pages.RingCard)
	// a's key leaves its record (its store's key is dropped); later doors
	// name zeros.
	done, _ := a.s.pageReady()
	a.s.pg.st.self.Rec.Keys = nil
	_ = a.s.pageSave()
	done()
	for d := 0; d < 4; d++ {
		clk.add(10 * 24 * time.Hour)
		var id pages.ContactID
		var P [pages.KeySize]byte
		rand.Read(id[:])
		rand.Read(P[:])
		pgAddContact(t, a, id, P) // a new door
		pgDue(a)                  // the refresh: a new epoch's doors when due
		if err := a.publish(t); err != nil {
			t.Fatal(err)
		}
		ws := pgTake(t, r, aInR, srv, a, pages.RingCard)
		has := slices.Contains(pgKinds(ws), PageWarnKeyMismatch)
		if want := d < 3; has != want {
			t.Fatalf("after %d days: mismatch %v", (d+1)*10, has)
		}
	}
}

// TestPageTokenAloneRefused (N2, the choice): a CS2 code for a page with
// no other store that holds it is refused (ErrPageTokenAlone) and starts
// nothing; with one, it starts.
func TestPageTokenAloneRefused(t *testing.T) {
	w := newPgWorld(t)
	srv, home := w.store(), w.store()
	a := w.device()
	tk := &pgTok{key: pgKey(5, 5)}
	withWay(a, srv, tk, home)
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, pgCS2(t, tk.key, w.clk.Now())); !errors.Is(err, ErrPageTokenAlone) {
		t.Fatalf("a token store alone: %v", err)
	}
	if tk.code != "" {
		t.Fatal("the way started")
	}
	pgHome(t, a, home)
	if err := a.s.PageAddStore(ctx, srv.path, pgCS2(t, tk.key, w.clk.Now())); err != nil {
		t.Fatal(err)
	}
}

// TestPageTokenWaitsForDoor (N2, N5): a device asleep through its key's
// naming time and its next step: at the wake the refresh names the key
// first; its doors cannot go to the other store (down), so the way is held
// (key-unnamed, told) and takes no step; once a publish puts the doors
// there, the way goes on, with the key in the door on that store.
func TestPageTokenWaitsForDoor(t *testing.T) {
	w := newPgWorld(t)
	srv, home := w.store(), w.store()
	a := w.device()
	tk := &pgTok{key: pgKey(5, 5)}
	withWay(a, srv, tk, home)
	pgHome(t, a, home)
	var cid pages.ContactID
	var P [pages.KeySize]byte
	rand.Read(cid[:])
	rand.Read(P[:])
	pgAddContact(t, a, cid, P) // a contact, whose row names the stores
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, pgCS2(t, tk.key, w.clk.Now())); err != nil {
		t.Fatal(err)
	}
	pgDue(a) // the step that takes the key; KeyAt in 10 to 70 minutes
	if pgSteps(tk) != 1 {
		t.Fatal("setup: no step")
	}
	home.down = true
	w.clk.add(4 * time.Hour) // past KeyAt and the next step
	pgDue(a)
	ps := a.s.pg.st.stores[srv.node.String()]
	if pgSteps(tk) != 1 || ps.Held != PageWarnKeyUnnamed || len(a.s.pg.st.self.Rec.Keys) != 1 {
		t.Fatalf("a step with the key in no door: %d steps, held %q", pgSteps(tk), ps.Held)
	}
	if ws, _ := a.s.PageWarnings(); !slices.Contains(pgKinds(ws), PageWarnKeyUnnamed) {
		t.Fatalf("%v", pgKinds(ws))
	}
	if next := a.s.pg.st.self.NextRefresh; next > w.clk.Now().Add(pageUnnamedRetry).Unix() {
		t.Fatal("the doors do not go out again soon")
	}
	home.down = false
	w.clk.add(pageUnnamedRetry)
	pgDue(a)
	if pgSteps(tk) != 2 || ps.Held != "" || !bytes.Equal(ps.KeyShown, tk.key) {
		t.Fatalf("after the doors went out: %d steps, held %q", pgSteps(tk), ps.Held)
	}
	_, door := pgDoor(home, a.owner(), pages.RingCard)
	if !bytes.Contains(pgNoticeKeys(t, a, home, door), tk.key) {
		t.Fatal("the door on the other store does not name the key")
	}
}

// pgNoticeKeys is the token key ids a's door on srv names, joined.
func pgNoticeKeys(t *testing.T, a *pgDevice, srv *pgSrv, door []byte) []byte {
	t.Helper()
	sl := pages.SlotOf(pages.DoorSigner(a.owner(), pages.RingCard).Public().(ed25519.PublicKey))
	d, err := pages.ParseDoor(door, sl)
	if err != nil {
		t.Fatal(err)
	}
	var P [pages.KeySize]byte
	for _, c := range a.s.pg.st.contacts {
		_, P, _ = c.ContactKey()
	}
	e, ok := d.Open(P)
	if !ok {
		t.Fatal("no row")
	}
	cs, err := d.Stores(e.S)
	if err != nil {
		t.Fatal(err)
	}
	var out []byte
	for _, c := range cs {
		out = append(out, c.Key[:]...)
	}
	return out
}

// TestPageSpendAfterNameAfterSleep (N5; the fix check's probe): a device
// asleep from before its key's naming time until after the spend's: the
// refresh that names the key, and puts it in the door on the other store,
// comes before the spend.
func TestPageSpendAfterNameAfterSleep(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv, home := newPgSrv(t, clk), newPgSrv(t, clk)
	a := pg5AccountOn(t, clk, home)
	tk := &pgTok{key: pgKey(5, 5)}
	var seen []bool
	a.s.pg.device = func(path string) (pageDevice, error) {
		if path == home.path {
			return pgDev{home}, nil
		}
		return pg5SeqDev{pgTokDev{pgDev{srv}, tk}, func() bool {
			_, door := pgDoor(home, a.owner(), pages.RingCard)
			return len(a.s.pg.st.self.Rec.Keys) > 0 && len(door) > 0
		}, &seen}, nil
	}
	ctx := context.Background()
	pgDue(a)
	if err := a.s.PageAddStore(ctx, srv.path, pgCS2(t, tk.key, clk.Now())); err != nil {
		t.Fatal(err)
	}
	pgDue(a) // fetch
	// With the key's naming due and not done, not even the issue runs.
	ps, id := a.s.pg.st.stores[srv.node.String()], srv.node.String()
	keyAt := ps.KeyAt
	done, err := a.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	ps.KeyAt = clk.Now().Unix()
	held := a.s.pageTokenHeld(id, ps)
	ps.KeyAt = keyAt
	done()
	if !held || ps.Held != PageWarnKeyUnnamed || pgSteps(tk) != 1 {
		t.Fatalf("a step could go before the naming that is due: %v %q, %d steps", held, ps.Held, pgSteps(tk))
	}
	clk.add(20 * time.Minute)
	pgDue(a)               // issue
	clk.add(3 * time.Hour) // asleep through KeyAt and SpendAt
	pgDue(a)
	if len(seen) != 1 || !seen[0] {
		t.Fatalf("the spend ran before the key was named: %v", seen)
	}
	if ps := a.s.pg.st.stores[srv.node.String()]; !ps.Admitted || ps.Token {
		t.Fatalf("%+v", ps)
	}
}

// pg5SeqDev is a way of three steps: the fetch, the issue 20 minutes
// later, the spend an hour after the issue (opens the allocation). At the
// spend it records whether the key was already named in a door.
type pg5SeqDev struct {
	pgTokDev
	named func() bool
	seen  *[]bool
}

// TokenSpendNext: the third step is the spend.
func (d pg5SeqDev) TokenSpendNext() (bool, error) {
	d.tk.mu.Lock()
	defer d.tk.mu.Unlock()
	return d.tk.steps >= 2, nil
}

func (d pg5SeqDev) TokenStep(ctx context.Context, a ed25519.PrivateKey, v, rv uint64) (time.Time, bool, error) {
	d.tk.mu.Lock()
	d.tk.steps++
	n := d.tk.steps
	d.tk.mu.Unlock()
	switch n {
	case 1:
		return d.srv.clk.Now().Add(20 * time.Minute), false, nil
	case 2:
		return d.srv.clk.Now().Add(time.Hour), false, nil
	}
	*d.seen = append(*d.seen, d.named())
	return d.pgTokDev.TokenStep(ctx, a, v, rv)
}

// TestPageNameWindowBeforeSpend (N5): the naming window (10 to 70 minutes
// after the step that learnt the key) ends no later than the earliest
// spend pagenet allows: the issue at least IssueGap after the fetch, the
// spend at least SpendFloor after the issue.
func TestPageNameWindowBeforeSpend(t *testing.T) {
	if pageKeyNameAfter+pageKeyNameSpread > pagenet.IssueGap+pagenet.SpendFloor {
		t.Fatalf("a key is named as late as %s after the fetch; a spend may come %s after it",
			pageKeyNameAfter+pageKeyNameSpread, pagenet.IssueGap+pagenet.SpendFloor)
	}
	if pageKeyNameAfter <= 0 {
		t.Fatal("a key would be named at the fetch")
	}
}

// TestPageRepairRebinds (N3; the fix check's probe): a contact that
// re-pairs (pageRepair) after making a new page is read again: its old
// slots are let go.
func TestPageRepairRebinds(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv, mine := newPgSrv(t, clk), newPgSrv(t, clk)
	a, r := pgAccount(t, clk, srv), pgAccount(t, clk, mine)
	aInR, _, _ := pgLinkP(t, r, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	pgTake(t, r, aInR, srv, a, pages.RingCard)
	psl, pdoor := pgDoor(srv, a.owner(), pages.RingPage)
	if _, err := r.s.PageContactDoor(aInR, psl, pdoor); err != nil && !errors.Is(err, ErrPageOldDoor) {
		t.Fatal(err)
	}
	a2 := pgAccount(t, clk, srv)
	var newP [pages.KeySize]byte
	rand.Read(newP[:])
	var rid pages.ContactID
	rand.Read(rid[:])
	pgAddContact(t, a2, rid, newP)
	raw, _ := base64Raw(aInR)
	done, err := r.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	err = r.s.pageRepair(context.Background(), pages.ContactID(raw), newP)
	done()
	if err != nil {
		t.Fatal(err)
	}
	clk.add(time.Minute)
	if err := a2.publish(t); err != nil {
		t.Fatal(err)
	}
	sl, d := pgDoor(srv, a2.owner(), pages.RingCard)
	if _, err := r.s.PageContactDoor(aInR, sl, d); err != nil {
		t.Fatalf("the re-paired contact's new page is refused: %v", err)
	}
	if r.s.pg.st.claims[aInR].Moved {
		t.Fatal("Moved stayed")
	}
}

// TestPageNoticeFairCut (the rest of L2): a store with eight keys cannot
// push another store out of the notice's eight claims.
func TestPageNoticeFairCut(t *testing.T) {
	w := newPgWorld(t)
	x, y := w.store(), w.store()
	a := w.device()
	for _, s := range []*pgSrv{x, y} {
		if err := a.s.PageAddStore(context.Background(), s.path, s.code()); err != nil {
			t.Fatal(err)
		}
	}
	done, err := a.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	var keys []pageKey
	for i := 0; i < pages.MaxNoticeStores; i++ {
		keys = append(keys, pageKey{Node: x.node.String(), Key: pgKey(byte(10+i), 1), At: int64(1000 + i)})
	}
	// y's one key is older than all of x's.
	keys = append(keys, pageKey{Node: y.node.String(), Key: pgKey(9, 9), At: 1})
	a.s.pg.st.self.Rec.Keys = keys
	cs, err := pages.ParseNotice(a.s.pageNotice())
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != pages.MaxNoticeStores || !slices.ContainsFunc(cs, func(c pages.StoreClaim) bool { return bytes.Equal(c.Key[:], pgKey(9, 9)) }) {
		t.Fatalf("store y was pushed out: %d claims", len(cs))
	}
	// The newest of x's keys stay: the oldest one is cut.
	if slices.ContainsFunc(cs, func(c pages.StoreClaim) bool { return bytes.Equal(c.Key[:], pgKey(10, 1)) }) {
		t.Fatal("x's oldest key was kept over a newer one")
	}
}

// ---- tests for the fix check's surviving mutants ----

// TestPageFitKeysKeepsEachStore (m15): fitKeys keeps a store's key when
// another store has eight newer ones.
func TestPageFitKeysKeepsEachStore(t *testing.T) {
	x, y := newPgSrv(t, &pgClock{}), newPgSrv(t, &pgClock{})
	var keys []pageKey
	for i := 0; i < pages.MaxNoticeStores; i++ {
		keys = append(keys, pageKey{Node: x.node.String(), Key: pgKey(byte(10+i), 1), At: int64(100 + i)})
	}
	keys = append(keys, pageKey{Node: y.node.String(), Key: pgKey(9, 9), At: 1})
	got := fitKeys(keys, []string{x.path, y.path})
	if len(got) != pages.MaxNoticeStores || !slices.ContainsFunc(got, func(k pageKey) bool { return k.Node == y.node.String() }) {
		t.Fatalf("y's key was dropped: %v", got)
	}
}

// TestPageCanonKeysKeepsLaterAt (m16): two copies of a key keep the later
// time, in either order.
func TestPageCanonKeysKeepsLaterAt(t *testing.T) {
	n := newPgID(t).String()
	for _, in := range [][]pageKey{
		{{Node: n, Key: pgKey(1, 1), At: 5}, {Node: n, Key: pgKey(1, 1), At: 9}},
		{{Node: n, Key: pgKey(1, 1), At: 9}, {Node: n, Key: pgKey(1, 1), At: 5}},
	} {
		if got := canonKeys(in); len(got) != 1 || got[0].At != 9 {
			t.Fatalf("%v", got)
		}
	}
}

// TestPageClaimLifeBoundary (m07): a key named exactly pageClaimLife ago
// no longer counts; one second younger it does.
func TestPageClaimLifeBoundary(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv := newPgSrv(t, clk)
	a, r := pgAccount(t, clk, srv), pgAccount(t, clk, srv)
	aInR, _ := pgLink(t, r, a)
	pgTakeKey(t, r, srv, pgKey(1, 1))
	pgTakeKey(t, a, srv, pgKey(2, 2))
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	pgTake(t, r, aInR, srv, a, pages.RingCard)
	taken := clk.Now()
	clk.t = taken.Add(pageClaimLife - time.Second)
	if ws, _ := r.s.PageWarnings(); !slices.Contains(pgKinds(ws), PageWarnKeyMismatch) {
		t.Fatal("a second before its life ends the key does not count")
	}
	clk.t = taken.Add(pageClaimLife)
	if ws, _ := r.s.PageWarnings(); slices.Contains(pgKinds(ws), PageWarnKeyMismatch) {
		t.Fatal("at its life's end the key still counts")
	}
	if r.s.claimFresh(r.s.pg.st.claims[aInR]) {
		t.Fatal("the claim is fresh at its life's end")
	}
}

// TestPageStartTokenClearsStale (m19): a new way clears the last way's
// naming time and the person's choice.
func TestPageStartTokenClearsStale(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	tk := &pgTok{key: pgKey(5, 5)}
	withTok(a, srv, tk)
	if err := a.s.PageAddStore(context.Background(), srv.path, pgCS2(t, tk.key, w.clk.Now())); err != nil {
		t.Fatal(err)
	}
	done, err := a.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	id := srv.node.String()
	ps := a.s.pg.st.stores[id]
	ps.KeyAt, ps.KeyOKWith, ps.KeyOK, ps.KeyShown, ps.KeyPub = 12345, [][]byte{pgKey(7, 7)}, pgKey(5, 5), pgKey(5, 5), []byte{1}
	if err := a.s.pageStartToken(id, pgCS2(t, tk.key, w.clk.Now())); err != nil {
		t.Fatal(err)
	}
	if ps.KeyAt != 0 || ps.KeyOKWith != nil || ps.KeyOK != nil || ps.KeyShown != nil || ps.KeyPub != nil {
		t.Fatalf("a new way kept the last one's state: %+v", ps)
	}
}

// pgEndDev is a way whose second step ends it (a refused code).
type pgEndDev struct{ pgTokDev }

func (d pgEndDev) TokenStep(context.Context, ed25519.PrivateKey, uint64, uint64) (time.Time, bool, error) {
	d.tk.mu.Lock()
	d.tk.steps++
	n := d.tk.steps
	d.tk.mu.Unlock()
	if n == 1 {
		return d.srv.clk.Now().Add(5 * time.Minute), false, nil
	}
	return time.Time{}, false, pagestore.ErrRefused
}

// TestPageEndedWayNamesNothing (m29): a way that ends before its key's
// naming time names nothing: its naming time is cleared, and no later
// refresh puts the key in the record.
func TestPageEndedWayNamesNothing(t *testing.T) {
	w := newPgWorld(t)
	srv, home := w.store(), w.store()
	a := w.device()
	tk := &pgTok{key: pgKey(5, 5)}
	a.s.pg.device = func(path string) (pageDevice, error) {
		if path == home.path {
			return pgDev{home}, nil
		}
		return pgEndDev{pgTokDev{pgDev{srv}, tk}}, nil
	}
	pgHome(t, a, home)
	if err := a.s.PageAddStore(context.Background(), srv.path, pgCS2(t, tk.key, w.clk.Now())); err != nil {
		t.Fatal(err)
	}
	pgDue(a) // learns the key: KeyAt 10 to 70 minutes on
	ps := a.s.pg.st.stores[srv.node.String()]
	if ps.KeyAt == 0 {
		t.Fatal("setup: no naming time")
	}
	w.clk.add(5 * time.Minute)
	pgDue(a) // the way ends
	if ps.Token || ps.KeyAt != 0 {
		t.Fatalf("the ended way: token %v, KeyAt %d", ps.Token, ps.KeyAt)
	}
	w.clk.add(2 * time.Hour)
	pgDue(a)
	w.clk.add(48 * time.Hour)
	pgDue(a)
	if len(a.s.pg.st.self.Rec.Keys) != 0 {
		t.Fatalf("an ended way's key was named: %v", a.s.pg.st.self.Rec.Keys)
	}
}

// TestPageNamedAtExactlyKeyAt (m24): a key is named at a refresh at
// exactly its naming time.
func TestPageNamedAtExactlyKeyAt(t *testing.T) {
	w := newPgWorld(t)
	srv, home := w.store(), w.store()
	a := w.device()
	tk := &pgTok{key: pgKey(5, 5)}
	withWay(a, srv, tk, home)
	pgHome(t, a, home)
	if err := a.s.PageAddStore(context.Background(), srv.path, pgCS2(t, tk.key, w.clk.Now())); err != nil {
		t.Fatal(err)
	}
	pgDue(a)
	ps := a.s.pg.st.stores[srv.node.String()]
	at := ps.KeyAt
	if at == 0 || a.s.pg.st.self.NextRefresh != at {
		t.Fatalf("setup: KeyAt %d, next refresh %d", at, a.s.pg.st.self.NextRefresh)
	}
	w.clk.t = time.Unix(at, 0).UTC()
	pgDue(a)
	if len(a.s.pg.st.self.Rec.Keys) != 1 || ps.KeyAt != 0 {
		t.Fatal("the key was not named at exactly its time")
	}
}

// TestPageSecondWayBroughtAfterRefresh (m26): two ways whose keys are to
// be named at two times: the refresh at the first time brings the next
// refresh to the second (not to the next day), and the second key is named
// then.
func TestPageSecondWayBroughtAfterRefresh(t *testing.T) {
	w := newPgWorld(t)
	s1, s2, home := w.store(), w.store(), w.store()
	a := w.device()
	t1, t2 := &pgTok{key: pgKey(5, 5)}, &pgTok{key: pgKey(6, 6)}
	a.s.pg.device = func(path string) (pageDevice, error) {
		switch path {
		case home.path:
			return pgDev{home}, nil
		case s1.path:
			return pgWayTok{pgTokDev{pgDev{s1}, t1}}, nil
		}
		return pgWayTok{pgTokDev{pgDev{s2}, t2}}, nil
	}
	pgHome(t, a, home)
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, s1.path, pgCS2(t, t1.key, w.clk.Now())); err != nil {
		t.Fatal(err)
	}
	if err := a.s.PageAddStore(ctx, s2.path, pgCS2(t, t2.key, w.clk.Now())); err != nil {
		t.Fatal(err)
	}
	pgDue(a)
	p1, p2 := a.s.pg.st.stores[s1.node.String()], a.s.pg.st.stores[s2.node.String()]
	if p1.KeyAt == 0 || p2.KeyAt == 0 {
		t.Fatal("setup")
	}
	if p1.KeyAt == p2.KeyAt {
		t.Skip("the two draws fell on one second")
	}
	first, second := p1.KeyAt, p2.KeyAt
	if second < first {
		first, second = second, first
	}
	w.clk.t = time.Unix(first, 0).UTC()
	pgDue(a)
	if got := a.s.pg.st.self.NextRefresh; got != second {
		t.Fatalf("after the first naming the next refresh is %d, not the second way's %d", got, second)
	}
	w.clk.t = time.Unix(second, 0).UTC()
	pgDue(a)
	if len(a.s.pg.st.self.Rec.Keys) != 2 {
		t.Fatalf("the second key: %v", a.s.pg.st.self.Rec.Keys)
	}
}

// ---- contactKey and the grant's token keys ----

// TestPageTokenContactKey (§3.7, contactKey): a store's token key a
// contact's grant gave is handed to StartToken, so no key is fetched; a
// key whose id is not the code's is dropped and the way fetches its own.
// A key this device's way took goes into its own grant.
func TestPageTokenContactKey(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	tk := &pgTok{key: pgKey(5, 5), pub: []byte("the store's key, blind RSA")}
	withTok(a, srv, tk)
	a.s.myCredential = bytes.Repeat([]byte{3}, 32)
	var cid pages.ContactID
	rand.Read(cid[:])
	var P [pages.KeySize]byte
	rand.Read(P[:])
	pgAddContact(t, a, cid, P)
	given := []byte("a contact's copy of the key")
	done, _ := a.s.pageReady()
	a.s.pg.st.claims[contactKey(cid)] = &pageClaim{Grant: &pages.Grant{Keys: []pages.GrantKey{{Node: srv.node.String(), Key: given}}}}
	done()
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, pgCS2(t, tk.key, w.clk.Now())); err != nil {
		t.Fatal(err)
	}
	if len(tk.given) != 1 || !bytes.Equal(tk.given[0], given) {
		t.Fatalf("StartToken was handed %q", tk.given)
	}
	if err := a.s.PageCancelToken(srv.node.String()); err != nil {
		t.Fatal(err)
	}
	tk.wrong, tk.given = true, nil
	if err := a.s.PageAddStore(ctx, srv.path, pgCS2(t, tk.key, w.clk.Now())); err != nil {
		t.Fatal(err)
	}
	if len(tk.given) != 2 || tk.given[1] != nil || tk.code == "" {
		t.Fatalf("a wrong key: %q", tk.given)
	}
	pgDue(a)
	done, _ = a.s.pageReady()
	g, err := a.s.pageGrantOwn()
	done()
	if err != nil || len(g.Keys) != 1 || g.Keys[0].Node != srv.node.String() || !bytes.Equal(g.Keys[0].Key, tk.pub) {
		t.Fatalf("own grant's keys: %+v %v", g.Keys, err)
	}
}

// ---- helpers from the fix check's probes ----

func base64Raw(s string) ([]byte, error) { return base64.RawURLEncoding.DecodeString(s) }

func hexSlot(sl pages.Slot) string { return hex.EncodeToString(sl[:]) }

// pg5AccountOn is pgAccount on several stores.
func pg5AccountOn(t *testing.T, clk *pgClock, srvs ...*pgSrv) *pgDevice {
	t.Helper()
	w := newPgWorld(t)
	w.clk = clk
	for _, s := range srvs {
		w.stores[s.path] = s
	}
	d := w.device()
	d.s.pg.now = clk.Now
	for _, s := range srvs {
		if err := d.s.PageAddStore(context.Background(), s.path, s.code()); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func pg5DoorVersion(t *testing.T, sl pages.Slot, b []byte) uint64 {
	t.Helper()
	d, err := pages.ParseDoor(b, sl)
	if err != nil {
		t.Fatal(err)
	}
	return d.Version
}

// pgRelayDev reaches the stores only through the relay it is given: a path
// through another relay is refused as pagenet refuses it.
func pgRelayOnly(d *pgDevice, relay string, stores map[string]*pgSrv) {
	d.s.pg.device = func(path string) (pageDevice, error) {
		if !strings.HasPrefix(path, "/p2p/"+relay+"/") {
			return nil, pagenet.ErrUnknownRelay
		}
		id, err := pageStoreID(path)
		if err != nil {
			return nil, err
		}
		for _, s := range stores {
			if s.node.String() == id {
				return pgDev{s}, nil
			}
		}
		return nil, errors.New("no such store")
	}
}

// TestPageReadThroughOwnRelay: a contact's store named through the
// contact's relay, which is not one of the reader's, is read through the
// reader's own relay.
func TestPageReadThroughOwnRelay(t *testing.T) {
	n := newPg5Net(t)
	s := n.store()
	a, r := n.account(s), n.account(s)
	_, aInR := pgConnect(t, a, r, pages.ModeLink)
	mine := newPgID(t)
	r.s.setBootstrapPeers([]peer.AddrInfo{{ID: newPgID(t)}, {ID: mine}})
	pgRelayOnly(r, mine.String(), n.stores)
	v, err := pgRead5(t, r, aInR, pages.RingCard)
	if err != nil || v.Store != s.node.String() || s.reads != 1 {
		t.Fatalf("through the reader's relay: %+v %v, %d sessions", v, err, s.reads)
	}
}

// TestPagePairOffNotRegistered: the page-pair protocol is registered in
// one place, pagePairSyncLocked, only with the switch on and a live code
// (fix round 5), so a device with Social off, or with no code, does not
// name it (a source check: the service's host is not started in tests;
// TestPagePairListensOnlyWithLiveCode is the behaviour, and
// internal/net's TestPagePairUnhandled the host's side).
func TestPagePairOffNotRegistered(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	n := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		n += bytes.Count(b, []byte("HandlePagePair("))
		if bytes.Contains(b, []byte("HandlePagePair(")) && (f != "page_connect.go" ||
			!bytes.Contains(b, []byte("\ton := live > 0 && s.socialOn()\n"))) {
			t.Fatalf("%s: HandlePagePair is not under the switch and a live code", f)
		}
	}
	if n != 1 {
		t.Fatalf("HandlePagePair named %d times", n)
	}
}
