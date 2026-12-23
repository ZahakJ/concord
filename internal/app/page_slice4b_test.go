package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/pagenet"
	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

// ---- slice 4b: the store's key id and node id in the door, what a contact
// compares, the warnings and the token's way (SOCIAL §10, "Required before
// the token switch is offered to people", "Slice 4b as built") ----

// pgKey is a token key id: 32 bytes of b, the last 16 of last.
func pgKey(b, last byte) []byte {
	k := bytes.Repeat([]byte{b}, 32)
	for i := 16; i < 32; i++ {
		k[i] = last
	}
	return k
}

// pgCS2 is a CS2 code naming key (its first 16 bytes), good for a day.
func pgCS2(t *testing.T, key []byte, now time.Time) string {
	t.Helper()
	b := make([]byte, 16)
	rand.Read(b)
	b = append(b, key[:16]...)
	b = binary.BigEndian.AppendUint32(b, uint32(now.Add(24*time.Hour).Unix()))
	s := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	var parts []string
	for len(s) > 4 {
		parts, s = append(parts, s[:4]), s[4:]
	}
	code := "CS2-" + strings.Join(append(parts, s), "-")
	if _, ok := pagestore.CodeKeyID(code); !ok {
		t.Fatal("not a CS2 code")
	}
	return code
}

// pgTok is a store's token way as the app sees it: the key id it holds
// once its key is taken, and a step that opens the allocation (by a code,
// in process: the blind token itself is pagenet's, tested there).
type pgTok struct {
	mu    sync.Mutex
	key   []byte
	code  string
	err   error // what TokenKeyID says, if set
	steps int
	pub   []byte   // the key itself, for TokenKey (slice 5)
	given [][]byte // every contactKey StartToken was handed (slice 5)
	wrong bool     // StartToken refuses a contactKey (ErrWrongKey)
	spend bool     // TokenSpendNext says the step is the spend (fix round 5)
}

type pgTokDev struct {
	pgDev
	tk *pgTok
}

func (d pgTokDev) StartToken(code string, key []byte) error {
	d.tk.mu.Lock()
	defer d.tk.mu.Unlock()
	d.tk.given = append(d.tk.given, key)
	if key != nil && d.tk.wrong {
		return pagestore.ErrWrongKey
	}
	d.tk.code = code
	return nil
}

func (d pgTokDev) TokenKey() ([]byte, bool, error) {
	d.tk.mu.Lock()
	defer d.tk.mu.Unlock()
	if d.tk.code == "" || d.tk.pub == nil {
		return nil, false, nil
	}
	return d.tk.pub, true, nil
}

// TokenSpendNext: the fake's one step opens the allocation; it says it
// is the spend only when spend is set (fix round 5, L7), so the tests of
// the holds before it see a step that is not held for the spend.
func (d pgTokDev) TokenSpendNext() (bool, error) {
	d.tk.mu.Lock()
	defer d.tk.mu.Unlock()
	return d.tk.spend && d.tk.code != "" && d.tk.key != nil, nil
}

func (d pgTokDev) TokenKeyID() ([32]byte, bool, error) {
	d.tk.mu.Lock()
	defer d.tk.mu.Unlock()
	if d.tk.err != nil {
		return [32]byte{}, false, d.tk.err
	}
	if d.tk.code == "" || d.tk.key == nil {
		return [32]byte{}, false, nil
	}
	return [32]byte(d.tk.key), true, nil
}

func (d pgTokDev) TokenStep(ctx context.Context, a ed25519.PrivateKey, v, _ uint64) (time.Time, bool, error) {
	d.tk.mu.Lock()
	d.tk.steps++
	d.tk.mu.Unlock()
	c := &pgConn{srv: d.srv}
	if err := c.Open(ctx, a, "code", []byte(d.srv.code()), v); err != nil {
		return time.Time{}, false, err
	}
	d.tk.mu.Lock()
	d.tk.code = ""
	d.tk.mu.Unlock()
	return time.Time{}, true, nil
}

func (d pgTokDev) CancelToken() error {
	d.tk.mu.Lock()
	defer d.tk.mu.Unlock()
	d.tk.code = ""
	return nil
}

// withTok gives d the token way tk on srv. Slice 5 (N2): a token's way
// is begun only beside another store that holds the page, so d is given
// one, home, admitted by an ordinary code (and the page made).
func withTok(d *pgDevice, srv *pgSrv, tk *pgTok) *pgSrv {
	home := newPgSrv(srv.t, srv.clk)
	d.s.pg.device = func(path string) (pageDevice, error) {
		d.mu.Lock()
		d.dials++
		d.mu.Unlock()
		if path == home.path {
			return pgDev{home}, nil
		}
		return pgTokDev{pgDev{srv}, tk}, nil
	}
	pgHome(srv.t, d, home)
	return home
}

// pgHome admits d's page on home by an ordinary code.
func pgHome(t *testing.T, d *pgDevice, home *pgSrv) {
	t.Helper()
	if err := d.s.PageAddStore(context.Background(), home.path, home.code()); err != nil {
		t.Fatal(err)
	}
}

// pgAccount is one account's device on srv (admitted by a code), in a
// world of its own sharing the store and the clock.
func pgAccount(t *testing.T, clk *pgClock, srv *pgSrv) *pgDevice {
	t.Helper()
	w := newPgWorld(t)
	w.clk = clk
	w.stores[srv.path] = srv
	d := w.device()
	d.s.pg.now = clk.Now
	if err := d.s.PageAddStore(context.Background(), srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	return d
}

// pgLink pairs two accounts with one pair key: each holds the other as a
// contact. It returns b's id in a's table and a's in b's.
func pgLink(t *testing.T, a, b *pgDevice) (bInA, aInB string) {
	t.Helper()
	var P [pages.KeySize]byte
	var ia, ib pages.ContactID
	rand.Read(P[:])
	rand.Read(ia[:])
	rand.Read(ib[:])
	for _, x := range []struct {
		d  *pgDevice
		id pages.ContactID
	}{{a, ib}, {b, ia}} {
		done, err := x.d.s.pageReady()
		if err != nil {
			t.Fatal(err)
		}
		err = x.d.s.pageAddContact(x.id, P, true)
		done()
		if err != nil {
			t.Fatal(err)
		}
	}
	return contactKey(ib), contactKey(ia)
}

// pgTakeKey is a key id this account's token way took for srv, as the
// way's end puts it in the record.
func pgTakeKey(t *testing.T, d *pgDevice, srv *pgSrv, key []byte) {
	t.Helper()
	done, err := d.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	d.s.pageKeyTaken(srv.node.String(), key)
	done()
}

// pgDoor is the door of ring on srv of the page whose owner secret is O.
func pgDoor(srv *pgSrv, O [pages.KeySize]byte, ring pages.Ring) (pages.Slot, []byte) {
	sl := pages.SlotOf(pages.DoorSigner(O, ring).Public().(ed25519.PublicKey))
	return sl, srv.get(sl, pagestore.HeadName)
}

// pgTake hands reader the door of owner's ring from srv, as slice 5 will.
func pgTake(t *testing.T, reader *pgDevice, contact string, srv *pgSrv, owner *pgDevice, ring pages.Ring) []PageWarning {
	t.Helper()
	sl, b := pgDoor(srv, owner.owner(), ring)
	ws, err := reader.s.PageContactDoor(contact, sl, b)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

func pgKinds(ws []PageWarning) []string {
	var out []string
	for _, w := range ws {
		out = append(out, w.Kind)
		if w.Text == "" || w.Text != pageWarnText[w.Kind] {
			panic("a warning without its fixed text")
		}
	}
	return out
}

func pgStores(t *testing.T, srv *pgSrv, O [pages.KeySize]byte, ring pages.Ring, P [pages.KeySize]byte) []pages.StoreClaim {
	t.Helper()
	sl, b := pgDoor(srv, O, ring)
	d, err := pages.ParseDoor(b, sl)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := d.Open(P)
	if !ok {
		t.Fatal("no row")
	}
	cs, err := d.Stores(e.S)
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

// TestPageDoorNamesStores (slice 4b item 2): both doors name the record's
// stores to every contact with a row, the node id with zeros before a token
// key is taken and with the key id after; a sibling that holds the same
// record writes no door over it (the same notice).
func TestPageDoorNamesStores(t *testing.T) {
	_, srv, a, b := pgPair(t)
	_, P := pgContact(t, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	for _, ring := range pageRings {
		cs := pgStores(t, srv, a.owner(), ring, P)
		if len(cs) != 1 || !bytes.Equal(cs[0].Node, []byte(srv.node)) || cs[0].Key != [32]byte{} {
			t.Fatalf("ring %d names %v", ring, cs)
		}
	}
	K := pgKey(7, 8)
	pgTakeKey(t, a, srv, K)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	for _, ring := range pageRings {
		cs := pgStores(t, srv, a.owner(), ring, P)
		if len(cs) != 1 || !bytes.Equal(cs[0].Node, []byte(srv.node)) || !bytes.Equal(cs[0].Key[:], K) {
			t.Fatalf("ring %d names %v after the key", ring, cs)
		}
	}
	a.tell(t, b)
	b.tell(t, a)
	doors := map[pages.Slot]bool{}
	for _, ring := range pageRings {
		doors[pages.SlotOf(pages.DoorSigner(a.owner(), ring).Public().(ed25519.PublicKey))] = true
	}
	var put []string
	srv.seen = func(verb string, k ed25519.PublicKey, _ []byte) {
		if verb == pagestore.VerbPut && doors[pages.SlotOf(k)] {
			put = append(put, verb)
		}
	}
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	if len(put) != 0 {
		t.Fatalf("the sibling wrote %d doors over the same ones", len(put))
	}
}

// TestPageDoorNamesNoKeyInClear (§10, "Required before the token switch":
// no door names a key id or node id in the clear). What the store holds of
// the page, every head and object, holds neither, nor half of either.
func TestPageDoorNamesNoKeyInClear(t *testing.T) {
	_, srv, a, _ := pgPair(t)
	_, P := pgContact(t, a)
	K := pgKey(0x5a, 0xa5)
	pgTakeKey(t, a, srv, K)
	if _, err := a.s.PagePost(context.Background(), PagePostInput{Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	if cs := pgStores(t, srv, a.owner(), pages.RingPage, P); len(cs) != 1 || !bytes.Equal(cs[0].Key[:], K) {
		t.Fatal("the door does not name the key")
	}
	node := []byte(srv.node)
	parts := [][]byte{K[:16], K[16:], node[len(node)-16:]}
	for _, ring := range pageRings {
		_, b := pgDoor(srv, a.owner(), ring)
		for _, p := range parts {
			if bytes.Contains(b, p) {
				t.Fatalf("ring %d's door holds %x in the clear", ring, p)
			}
		}
	}
	ow := pages.OwnerSigner(a.owner())
	osl := pages.SlotOf(ow.Public().(ed25519.PublicKey))
	ob := srv.get(osl, pagestore.HeadName)
	for _, p := range parts {
		if bytes.Contains(ob, p) {
			t.Fatalf("the owner slot holds %x in the clear", p)
		}
	}
}

// TestPageKeyMismatchBothWarned (§10, "Required before the token switch":
// two people given codes that name different keys for one store are both
// warned, and so are two keys whose ids share their first 16 bytes; the
// same key warns nobody).
func TestPageKeyMismatchBothWarned(t *testing.T) {
	for name, kb := range map[string][]byte{
		"different keys":       pgKey(2, 2),
		"first 16 bytes alike": pgKey(1, 9),
		"the same key":         pgKey(1, 1),
	} {
		t.Run(name, func(t *testing.T) {
			clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
			srv := newPgSrv(t, clk)
			a, b := pgAccount(t, clk, srv), pgAccount(t, clk, srv)
			bInA, aInB := pgLink(t, a, b)
			pgTakeKey(t, a, srv, pgKey(1, 1))
			pgTakeKey(t, b, srv, kb)
			if err := a.publish(t); err != nil {
				t.Fatal(err)
			}
			if err := b.publish(t); err != nil {
				t.Fatal(err)
			}
			wa := pgTake(t, a, bInA, srv, b, pages.RingCard)
			wb := pgTake(t, b, aInB, srv, a, pages.RingPage)
			if bytes.Equal(kb, pgKey(1, 1)) {
				if len(wa) != 0 || len(wb) != 0 {
					t.Fatalf("the same key warned: %v %v", pgKinds(wa), pgKinds(wb))
				}
				return
			}
			for who, ws := range map[string][]PageWarning{"a": wa, "b": wb} {
				if len(ws) != 1 || ws[0].Kind != PageWarnKeyMismatch || ws[0].Store != srv.node.String() || len(ws[0].Contacts) != 1 {
					t.Fatalf("%s: %+v", who, ws)
				}
			}
			if wa[0].Contacts[0] != bInA || wb[0].Contacts[0] != aInB {
				t.Fatal("the warning names the wrong contact")
			}
			if got, _ := a.s.PageWarnings(); !slices.Equal(pgKinds(got), []string{PageWarnKeyMismatch}) {
				t.Fatalf("PageWarnings %v", pgKinds(got))
			}
		})
	}
}

// TestPageStoreAloneTold (§10, "Required before the token switch": a
// person whose store no contact names is told). Once a contact's door
// names it, the warning goes.
func TestPageStoreAloneTold(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv, other := newPgSrv(t, clk), newPgSrv(t, clk)
	a := pgAccount(t, clk, srv)
	pgTakeKey(t, a, srv, pgKey(3, 3))
	ws, err := a.s.PageWarnings()
	if err != nil || !slices.Equal(pgKinds(ws), []string{PageWarnStoreAlone}) || ws[0].Store != srv.node.String() {
		t.Fatalf("%+v %v", ws, err)
	}
	// A contact on another store does not share it.
	b := pgAccount(t, clk, other)
	bInA, _ := pgLink(t, a, b)
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	if ws := pgTake(t, a, bInA, other, b, pages.RingCard); !slices.Equal(pgKinds(ws), []string{PageWarnStoreAlone}) {
		t.Fatalf("%v", pgKinds(ws))
	}
	// A contact on the same store admitted by code names no key: nobody
	// can compare a's, so a is still told (fix round 4b, M3).
	c := pgAccount(t, clk, srv)
	cInA, _ := pgLink(t, a, c)
	if err := c.publish(t); err != nil {
		t.Fatal(err)
	}
	if ws := pgTake(t, a, cInA, srv, c, pages.RingCard); !slices.Equal(pgKinds(ws), []string{PageWarnStoreAlone}) {
		t.Fatalf("a by-code contact: %v", pgKinds(ws))
	}
	// Once that contact names the same key, the warning goes.
	pgTakeKey(t, c, srv, pgKey(3, 3))
	clk.add(time.Minute)
	if err := c.publish(t); err != nil {
		t.Fatal(err)
	}
	if ws := pgTake(t, a, cInA, srv, c, pages.RingCard); len(ws) != 0 {
		t.Fatalf("%v", pgKinds(ws))
	}
	// A code store with no key of this page's is never "alone".
	d := pgAccount(t, clk, other)
	if ws, _ := d.s.PageWarnings(); len(ws) != 0 {
		t.Fatalf("%v", pgKinds(ws))
	}
}

// TestPageKeySplitWarned (§10, "Required before the token switch": two
// contacts must not see different key ids for one store): a reader with
// no token key there is told two of its contacts were given two keys.
func TestPageKeySplitWarned(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv, mine := newPgSrv(t, clk), newPgSrv(t, clk)
	a, b, r := pgAccount(t, clk, srv), pgAccount(t, clk, srv), pgAccount(t, clk, mine)
	aInR, _ := pgLink(t, r, a)
	bInR, _ := pgLink(t, r, b)
	pgTakeKey(t, a, srv, pgKey(4, 4))
	pgTakeKey(t, b, srv, pgKey(4, 5))
	for _, d := range []*pgDevice{a, b} {
		if err := d.publish(t); err != nil {
			t.Fatal(err)
		}
	}
	if ws := pgTake(t, r, aInR, srv, a, pages.RingCard); len(ws) != 0 {
		t.Fatalf("one contact: %v", pgKinds(ws))
	}
	ws := pgTake(t, r, bInR, srv, b, pages.RingCard)
	if !slices.Equal(pgKinds(ws), []string{PageWarnKeySplit}) || ws[0].Store != srv.node.String() || len(ws[0].Contacts) != 2 {
		t.Fatalf("%+v", ws)
	}
}

// TestPageKeyChangedWarned: a contact's later door names another key id
// for the same store (rotation is not built): the reader is told, and
// stays told while the contact names that store.
func TestPageKeyChangedWarned(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv, mine := newPgSrv(t, clk), newPgSrv(t, clk)
	a, r := pgAccount(t, clk, srv), pgAccount(t, clk, mine)
	aInR, _ := pgLink(t, r, a)
	pgTakeKey(t, a, srv, pgKey(6, 6))
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if ws := pgTake(t, r, aInR, srv, a, pages.RingCard); len(ws) != 0 {
		t.Fatalf("%v", pgKinds(ws))
	}
	a.s.pg.st.self.Rec.Keys = nil // the store gave a's next device another key
	pgTakeKey(t, a, srv, pgKey(6, 7))
	clk.add(time.Minute)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	ws := pgTake(t, r, aInR, srv, a, pages.RingCard)
	if !slices.Equal(pgKinds(ws), []string{PageWarnKeyChanged}) || ws[0].Contacts[0] != aInR {
		t.Fatalf("%+v", ws)
	}
	if ws, _ := r.s.PageWarnings(); !slices.Equal(pgKinds(ws), []string{PageWarnKeyChanged}) {
		t.Fatalf("the warning went: %v", pgKinds(ws))
	}
	// A third door that still names the store with the new key (a moved on:
	// another store added) keeps the warning: the change is not forgotten.
	_, second := pgDoor(srv, a.owner(), pages.RingCard)
	other := newPgSrv(t, clk)
	a.s.pg.device = func(path string) (pageDevice, error) {
		if path == other.path {
			return pgDev{other}, nil
		}
		return pgDev{srv}, nil
	}
	if err := a.s.PageAddStore(context.Background(), other.path, other.code()); err != nil {
		t.Fatal(err)
	}
	clk.add(time.Minute)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if _, third := pgDoor(srv, a.owner(), pages.RingCard); bytes.Equal(third, second) {
		t.Fatal("no third door")
	}
	ws = pgTake(t, r, aInR, srv, a, pages.RingCard)
	if !slices.Equal(pgKinds(ws), []string{PageWarnKeyChanged}) {
		t.Fatalf("a third door dropped the warning: %v", pgKinds(ws))
	}
}

// TestPageOldDoorChangesNothing (slice 4b: a node id does not change
// without the owner's signed door): an older door of a contact, served
// again by a store, a door altered in one byte, a door given under
// another slot, and a door of a page the reader holds no row in change
// nothing the reader holds.
func TestPageOldDoorChangesNothing(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv, mine := newPgSrv(t, clk), newPgSrv(t, clk)
	a, r := pgAccount(t, clk, srv), pgAccount(t, clk, mine)
	aInR, _ := pgLink(t, r, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	sl, old := pgDoor(srv, a.owner(), pages.RingCard)
	if _, err := r.s.PageContactDoor(aInR, sl, old); err != nil {
		t.Fatal(err)
	}
	// a moves: another store in its record, a new door naming both.
	other := newPgSrv(t, clk)
	a.s.pg.device = func(path string) (pageDevice, error) {
		if path == other.path {
			return pgDev{other}, nil
		}
		return pgDev{srv}, nil
	}
	if err := a.s.PageAddStore(context.Background(), other.path, other.code()); err != nil {
		t.Fatal(err)
	}
	clk.add(time.Minute)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	_, now := pgDoor(srv, a.owner(), pages.RingCard)
	if _, err := r.s.PageContactDoor(aInR, sl, now); err != nil {
		t.Fatal(err)
	}
	want := slices.Clone(r.s.pg.st.claims[aInR].Stores)
	if len(want) != 2 {
		t.Fatalf("the new door names %v", want)
	}
	if _, err := r.s.PageContactDoor(aInR, sl, old); !errors.Is(err, ErrPageOldDoor) {
		t.Fatalf("an old door: %v", err)
	}
	bad := bytes.Clone(now)
	bad[len(bad)/2] ^= 1
	if _, err := r.s.PageContactDoor(aInR, sl, bad); err == nil {
		t.Fatal("an altered door was taken")
	}
	psl, pdoor := pgDoor(srv, a.owner(), pages.RingPage)
	if _, err := r.s.PageContactDoor(aInR, psl, now); err == nil {
		t.Fatal("a door under another slot was taken")
	}
	if _, err := r.s.PageContactDoor("nobody", psl, pdoor); !errors.Is(err, ErrPageNoContact) {
		t.Fatal(err)
	}
	// Another account's door, in which the contact's pair key has no row.
	c := pgAccount(t, clk, srv)
	if err := c.publish(t); err != nil {
		t.Fatal(err)
	}
	csl, cdoor := pgDoor(srv, c.owner(), pages.RingCard)
	if _, err := r.s.PageContactDoor(aInR, csl, cdoor); !errors.Is(err, pages.ErrNoRow) {
		t.Fatalf("a door with no row: %v", err)
	}
	clk.add(40 * 24 * time.Hour)
	if _, err := r.s.PageContactDoor(aInR, psl, pdoor); !errors.Is(err, ErrPageOldDoor) {
		t.Fatalf("an expired door: %v", err)
	}
	if !slices.EqualFunc(r.s.pg.st.claims[aInR].Stores, want, pageKeyEqual) {
		t.Fatal("what the contact names changed")
	}
}

// TestPageTokenHeldOnMismatch (slice 4b: no silent use of the token on a
// mismatch): a CS2 code given to PageAddStore starts the token's way and
// dials nothing; while a contact's door names another key id for the
// store, the timer takes no step and the store says why; once the person
// goes on, the next step opens the allocation, the key goes into the
// record, and the doors name it.
func TestPageTokenHeldOnMismatch(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv := newPgSrv(t, clk)
	b := pgAccount(t, clk, srv)
	pgTakeKey(t, b, srv, pgKey(9, 9))
	w := newPgWorld(t)
	w.clk = clk
	w.stores[srv.path] = srv
	a := w.device()
	tk := &pgTok{key: pgKey(8, 8)}
	withTok(a, srv, tk)
	bInA, aInB := pgLink2(t, a, b)
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	opens := srv.opens
	if err := a.s.PageAddStore(ctx, srv.path, pgCS2(t, tk.key, clk.Now())); err != nil {
		t.Fatal(err)
	}
	if srv.opens != opens || tk.code == "" {
		t.Fatal("a CS2 code dialled, or started no way")
	}
	pgTake(t, a, bInA, srv, b, pages.RingCard)
	a.s.pageDue(ctx)
	if tk.steps != 0 {
		t.Fatal("a step was taken on a mismatch")
	}
	sv, _ := a.s.PageStores()
	i := slices.IndexFunc(sv, func(v PageStoreView) bool { return v.ID == srv.node.String() })
	if len(sv) != 2 || i < 0 || !sv[i].Token || sv[i].Held != PageWarnKeyMismatch {
		t.Fatalf("%+v", sv)
	}
	if ws, _ := a.s.PageWarnings(); !slices.Contains(pgKinds(ws), PageWarnKeyMismatch) {
		t.Fatalf("%v", pgKinds(ws))
	}
	clk.add(time.Hour)
	a.s.pageDue(ctx)
	if tk.steps != 0 {
		t.Fatal("a later step was taken on a mismatch")
	}
	if err := a.s.PageTokenGo(srv.node.String()); err != nil {
		t.Fatal(err)
	}
	a.s.pageDue(ctx)
	if tk.steps != 1 {
		t.Fatalf("%d steps after going on", tk.steps)
	}
	ps := a.s.pg.st.stores[srv.node.String()]
	if ps.Token || !ps.Admitted || ps.Held != "" {
		t.Fatalf("%+v", ps)
	}
	rec := a.s.pg.st.self.Rec
	if len(rec.Keys) != 1 || !bytes.Equal(rec.Keys[0].Key, tk.key) {
		t.Fatalf("record keys %v", rec.Keys)
	}
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	// b reads a's door and is warned in turn.
	if ws := pgTake(t, b, aInB, srv, a, pages.RingCard); !slices.Equal(pgKinds(ws), []string{PageWarnKeyMismatch}) {
		t.Fatalf("b: %v", pgKinds(ws))
	}
	if err := a.s.PageTokenGo(srv.node.String()); !errors.Is(err, ErrPageNotHeld) {
		t.Fatal(err)
	}
}

// pgLink2 is pgLink for an account that has no page yet: its page is made
// first.
func pgLink2(t *testing.T, a, b *pgDevice) (string, string) {
	t.Helper()
	done, err := a.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	err = a.s.pageEnsure()
	done()
	if err != nil {
		t.Fatal(err)
	}
	return pgLink(t, a, b)
}

// TestPageTokenStepsWithoutMismatch: with nothing naming another key the
// way steps at once, its key goes into the record, and the page is told
// that no contact names the store yet.
func TestPageTokenStepsWithoutMismatch(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	tk := &pgTok{key: pgKey(5, 5)}
	withTok(a, srv, tk)
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, pgCS2(t, tk.key, w.clk.Now())); err != nil {
		t.Fatal(err)
	}
	a.s.pageDue(ctx)
	if tk.steps != 1 {
		t.Fatalf("%d steps", tk.steps)
	}
	if ps := a.s.pg.st.stores[srv.node.String()]; ps.Token || !ps.Admitted || !bytes.Equal(ps.Key, tk.key) {
		t.Fatalf("%+v", ps)
	}
	if len(a.lastRecord(t).Keys) != 1 {
		t.Fatal("the key did not go to Notes")
	}
	if ws, _ := a.s.PageWarnings(); !slices.Equal(pgKinds(ws), []string{PageWarnStoreAlone}) {
		t.Fatalf("%v", pgKinds(ws))
	}
}

// TestPageTokenKeyUnknownHeld: a way whose key id cannot be said (a token
// state from before 4b) takes no step, says so, and is cancelled.
func TestPageTokenKeyUnknownHeld(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	tk := &pgTok{key: pgKey(5, 5)}
	withTok(a, srv, tk)
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, pgCS2(t, tk.key, w.clk.Now())); err != nil {
		t.Fatal(err)
	}
	tk.err = pagenet.ErrStateDamaged
	a.s.pageDue(ctx)
	if tk.steps != 0 {
		t.Fatal("a token whose key is unknown was stepped")
	}
	if ws, _ := a.s.PageWarnings(); !slices.Equal(pgKinds(ws), []string{PageWarnKeyUnknown}) {
		t.Fatalf("%v", pgKinds(ws))
	}
	if err := a.s.PageTokenGo(srv.node.String()); !errors.Is(err, ErrPageNotHeld) {
		t.Fatal("went on with an unknown key")
	}
	if err := a.s.PageCancelToken(srv.node.String()); err != nil {
		t.Fatal(err)
	}
	if ps := a.s.pg.st.stores[srv.node.String()]; ps.Token || ps.Held != "" || tk.code != "" {
		t.Fatalf("%+v", ps)
	}
	if ws, _ := a.s.PageWarnings(); len(ws) != 0 {
		t.Fatalf("%v", pgKinds(ws))
	}
}

// TestPageRecordKeysMerge: the record's keys are united between the
// account's devices in one order whatever the order heard; two keys for
// one store (two devices given two keys) are both kept, both named, and
// warn each device.
func TestPageRecordKeysMerge(t *testing.T) {
	_, srv, a, b := pgPair(t)
	pgTakeKey(t, a, srv, pgKey(1, 2))
	a.tell(t, b)
	if !slices.EqualFunc(b.s.pg.st.self.Rec.Keys, a.s.pg.st.self.Rec.Keys, pageKeyEqual) {
		t.Fatal("the sibling did not take the key")
	}
	pgTakeKey(t, b, srv, pgKey(1, 1))
	b.tell(t, a)
	a.tell(t, b)
	ka, kb := a.s.pg.st.self.Rec.Keys, b.s.pg.st.self.Rec.Keys
	if len(ka) != 2 || !slices.EqualFunc(ka, kb, pageKeyEqual) || pageKeyCompare(ka[0], ka[1]) >= 0 {
		t.Fatalf("a %v b %v", ka, kb)
	}
	for _, d := range []*pgDevice{a, b} {
		ws, _ := d.s.PageWarnings()
		if !slices.Contains(pgKinds(ws), PageWarnKeyMismatch) {
			t.Fatalf("%v", pgKinds(ws))
		}
	}
	_, P := pgContact(t, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if cs := pgStores(t, srv, a.owner(), pages.RingCard, P); len(cs) != 2 {
		t.Fatalf("the door names %v", cs)
	}
	// Quiet: a record that adds nothing gets no answer.
	a.mu.Lock()
	a.outbox = nil
	a.mu.Unlock()
	if err := a.s.applyPageRecord(b.s.pg.st.self.Rec.clone()); err != nil {
		t.Fatal(err)
	}
	if len(a.outbox) != 0 {
		t.Fatal("answered a record that adds nothing")
	}
}

// TestPageRecordKeysRefused: a record whose keys are not store node ids
// and 32-byte ids, or are too many, is refused whole.
func TestPageRecordKeysRefused(t *testing.T) {
	_, srv, a, _ := pgPair(t)
	good := a.s.pg.st.self.Rec.clone()
	node := srv.node.String()
	var many []pageKey
	for i := range pages.MaxNoticeStores + 1 {
		many = append(many, pageKey{Node: node, Key: pgKey(byte(i), 0)})
	}
	for name, keys := range map[string][]pageKey{
		"short key": {{Node: node, Key: make([]byte, 31)}},
		"bad node":  {{Node: "not a node", Key: pgKey(1, 1)}},
		"too many":  many,
	} {
		r := good.clone()
		r.Keys = keys
		if r.valid() {
			t.Errorf("%s: valid", name)
		}
	}
	r := good.clone()
	r.Keys = []pageKey{{Node: node, Key: pgKey(1, 1)}}
	if !r.valid() {
		t.Fatal("a good record refused")
	}
}

// TestPageSocialOffToken (slice 4b: everything stays off behind the
// Social switch): with the switch off, given as a getenv func, a CS2 code,
// a contact's door, the warnings, going on and cancelling are refused,
// and the timer steps no token and dials nothing.
func TestPageSocialOffToken(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	tk := &pgTok{key: pgKey(5, 5)}
	withTok(a, srv, tk)
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, pgCS2(t, tk.key, w.clk.Now())); err != nil {
		t.Fatal(err)
	}
	on := true
	var mu sync.Mutex
	a.s.pg.getenv = func(k string) string {
		mu.Lock()
		defer mu.Unlock()
		if on {
			return pgOn(k)
		}
		return ""
	}
	mu.Lock()
	on = false
	mu.Unlock()
	dials := a.dials
	if err := a.s.PageAddStore(ctx, srv.path, pgCS2(t, tk.key, w.clk.Now())); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	if _, err := a.s.PageContactDoor("x", pages.Slot{}, nil); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	if _, err := a.s.PageWarnings(); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	if err := a.s.PageTokenGo(srv.node.String()); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	if err := a.s.PageCancelToken(srv.node.String()); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	a.s.pageDue(ctx)
	if tk.steps != 0 || a.dials != dials || tk.code == "" {
		t.Fatalf("with Social off: %d steps, %d dials", tk.steps, a.dials-dials)
	}
	mu.Lock()
	on = true
	mu.Unlock()
	a.s.pageDue(ctx)
	if tk.steps != 1 {
		t.Fatal("the control: no step with Social on")
	}
}

// TestPageClaimsKept: what contacts' doors name is kept in the sealed page
// table across a reload, and a contact marked gone (disconnected) is not
// compared, and its doors are not taken.
func TestPageClaimsKept(t *testing.T) {
	clk := &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}
	srv := newPgSrv(t, clk)
	a, b := pgAccount(t, clk, srv), pgAccount(t, clk, srv)
	bInA, _ := pgLink(t, a, b)
	pgTakeKey(t, a, srv, pgKey(1, 1))
	pgTakeKey(t, b, srv, pgKey(2, 2))
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	pgTake(t, a, bInA, srv, b, pages.RingCard)
	a.s.pg.mu.Lock()
	a.s.pg.st = nil // reload from the file
	a.s.pg.mu.Unlock()
	if ws, err := a.s.PageWarnings(); err != nil || !slices.Equal(pgKinds(ws), []string{PageWarnKeyMismatch}) {
		t.Fatalf("after a reload: %v %v", pgKinds(ws), err)
	}
	c := a.s.pg.st.contacts[bInA]
	c.Gone = true
	a.s.pg.st.contacts[bInA] = c
	if ws, _ := a.s.PageWarnings(); !slices.Equal(pgKinds(ws), []string{PageWarnStoreAlone}) {
		t.Fatalf("a gone contact still compared: %v", pgKinds(ws))
	}
	sl, door := pgDoor(srv, b.owner(), pages.RingPage)
	if _, err := a.s.PageContactDoor(bInA, sl, door); !errors.Is(err, ErrPageNoContact) {
		t.Fatalf("a gone contact's door: %v", err)
	}
}
