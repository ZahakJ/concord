package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	stdimage "image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
	"github.com/ZahakJ/concord/internal/store"
)

// ---- a world of in-process stores and devices (no network, no listener) ----

type pgClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *pgClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *pgClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func pgOn(k string) string {
	if k == pages.SocialEnv {
		return "1"
	}
	return ""
}

// pgSrv is one store, in process: what a device's write session reaches.
type pgSrv struct {
	t        *testing.T
	clk      *pgClock
	node     peer.ID
	path     string
	mu       sync.Mutex
	st       *pagestore.Store
	down     bool                                                // unreachable
	lie      func(slot pages.Slot, name string) []byte           // a store that serves what it likes
	busy     func(slot pages.Slot, name string) bool             // an own read the store will not answer now
	gets     func(slot pages.Slot, name string, max int64)       // every own read, with its max
	seen     func(verb string, k ed25519.PublicKey, body []byte) // every write, before the store
	opens    int                                                 // write sessions
	reads    int                                                 // read sessions (slice 5)
	readGets int                                                 // gets in read sessions
	sent     int64                                               // bytes read sessions were sent
	verbs    []string
}

func newPgID(t *testing.T) peer.ID {
	t.Helper()
	k, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func newPgSrv(t *testing.T, clk *pgClock) *pgSrv {
	t.Helper()
	srv := &pgSrv{t: t, clk: clk, node: newPgID(t)}
	srv.path = fmt.Sprintf("/p2p/%s/p2p-circuit/p2p/%s", newPgID(t), srv.node)
	srv.wipe()
	return srv
}

// wipe is the store's disk lost: a new database, the same node.
func (srv *pgSrv) wipe() {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.st != nil {
		srv.st.Close()
	}
	st, err := pagestore.Open(pagestore.Config{Dir: srv.t.TempDir(), MaxDisk: 64 * pagestore.AllocBytes, DailyBytes: 30e9, Now: srv.clk.Now, Getenv: pgOn}, []byte(srv.node))
	if err != nil {
		srv.t.Fatal(err)
	}
	srv.t.Cleanup(func() { st.Close() })
	srv.st = st
}

func (srv *pgSrv) code() string {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	c, err := srv.st.NewCode()
	if err != nil {
		srv.t.Fatal(err)
	}
	return c
}

func (srv *pgSrv) handle(req pagestore.Request, body []byte) (pagestore.Response, []byte) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	srv.verbs = append(srv.verbs, req.Verb)
	return srv.st.Handle(req, body, "s")
}

// get reads as anyone reads: a get with no signature.
func (srv *pgSrv) get(slot pages.Slot, name string) []byte {
	resp, out := srv.handle(pagestore.Request{Verb: pagestore.VerbGet, Slot: slot[:], Name: name, Max: pages.MaxObject}, nil)
	if !resp.OK {
		return nil
	}
	return out
}

type pgDev struct{ srv *pgSrv }

func (d pgDev) OpenWrite(ctx context.Context) (pageConn, error) {
	d.srv.mu.Lock()
	defer d.srv.mu.Unlock()
	if d.srv.down {
		return nil, errors.New("unreachable")
	}
	d.srv.opens++
	return &pgConn{srv: d.srv}, nil
}
func (d pgDev) StartToken(string, []byte) error { return errors.New("no token here") }
func (d pgDev) TokenStep(context.Context, ed25519.PrivateKey, uint64, uint64) (time.Time, bool, error) {
	return time.Time{}, false, errors.New("no token here")
}
func (d pgDev) TokenKeyID() ([32]byte, bool, error) { return [32]byte{}, false, nil }
func (d pgDev) CancelToken() error                  { return nil }
func (d pgDev) TokenKey() ([]byte, bool, error)     { return nil, false, nil }
func (d pgDev) TokenSpendNext() (bool, error)       { return false, nil }

// SocialScreenOpened is a read session to the store (slice 5).
func (d pgDev) SocialScreenOpened(context.Context) (pageReader, error) {
	d.srv.mu.Lock()
	defer d.srv.mu.Unlock()
	if d.srv.down {
		return nil, errors.New("the store is not reachable")
	}
	d.srv.reads++
	return pgReader{d.srv}, nil
}

// pgReader is a read session: gets with no signature, as anyone reads.
type pgReader struct{ srv *pgSrv }

func (r pgReader) Get(_ context.Context, slot pages.Slot, name string, max int64) ([]byte, error) {
	r.srv.mu.Lock()
	down, lie := r.srv.down, r.srv.lie
	r.srv.readGets++
	r.srv.mu.Unlock()
	if down {
		return nil, errors.New("the store is not reachable")
	}
	if lie != nil {
		if b := lie(slot, name); b != nil {
			if int64(len(b)) > max {
				return nil, pagestore.ErrTooBig
			}
			r.srv.mu.Lock()
			r.srv.sent += int64(len(b))
			r.srv.mu.Unlock()
			// As pagestore.Client.Get: an object whose hash is not its
			// name is read, then refused (fix round 5, H1).
			if name != pagestore.HeadName && pagestore.ObjectName(b) != name {
				return nil, &pagestore.ReadError{N: int64(len(b)), Err: pagestore.ErrMismatch}
			}
			return b, nil
		}
	}
	resp, out := r.srv.handle(pagestore.Request{Verb: pagestore.VerbGet, Slot: slot[:], Name: name, Max: max}, nil)
	switch {
	case !resp.OK:
		return nil, &pagestore.ReadError{Err: pagestore.ErrRefused}
	case !resp.Body:
		return nil, pagestore.ErrTooBig
	}
	r.srv.mu.Lock()
	r.srv.sent += int64(len(out))
	r.srv.mu.Unlock()
	return out, nil
}

func (r pgReader) Close() error { return nil }

// pgConn is a write session as pagestore.Client signs it.
type pgConn struct{ srv *pgSrv }

func (c *pgConn) send(req pagestore.Request, k ed25519.PrivateKey, body []byte) error {
	if c.srv.seen != nil {
		c.srv.seen(req.Verb, k.Public().(ed25519.PublicKey), body)
	}
	if req.Expiry == 0 {
		req.Expiry = pagestore.RoundExpiry(c.srv.clk.Now().Add(5 * time.Minute).Unix())
	}
	pagestore.Sign(&req, []byte(c.srv.node), k, body)
	resp, _ := c.srv.handle(req, body)
	if resp.OK {
		return nil
	}
	if resp.Code != "" {
		return &pagestore.WriterError{Code: resp.Code, Version: resp.Version, Time: resp.Time}
	}
	return pagestore.ErrRefused
}

func (c *pgConn) Open(_ context.Context, a ed25519.PrivateKey, kind string, cred []byte, v uint64) error {
	return c.send(pagestore.Request{Verb: pagestore.VerbOpen, Kind: kind, Version: v}, a, cred)
}
func (c *pgConn) Renew(_ context.Context, a ed25519.PrivateKey, v uint64) error {
	return c.send(pagestore.Request{Verb: pagestore.VerbRenew, Version: v}, a, nil)
}
func (c *pgConn) AddSlot(_ context.Context, a, w ed25519.PrivateKey, v uint64) error {
	wpub := w.Public().(ed25519.PublicKey)
	sl := pages.SlotOf(wpub)
	req := pagestore.Request{Verb: pagestore.VerbSlot, Name: hex.EncodeToString(sl[:]), Version: v,
		Expiry: pagestore.RoundExpiry(c.srv.clk.Now().Add(5 * time.Minute).Unix())}
	req.Claim = ed25519.Sign(w, pagestore.ClaimMessage([]byte(c.srv.node), wpub, a.Public().(ed25519.PublicKey), v, req.Expiry))
	return c.send(req, a, wpub)
}
func (c *pgConn) PutHead(_ context.Context, w ed25519.PrivateKey, head []byte, v uint64) error {
	return c.send(pagestore.Request{Verb: pagestore.VerbPut, Name: pagestore.HeadName, Version: v}, w, head)
}
func (c *pgConn) Put(_ context.Context, w ed25519.PrivateKey, obj []byte, v uint64) error {
	return c.send(pagestore.Request{Verb: pagestore.VerbPut, Name: pagestore.ObjectName(obj), Version: v}, w, obj)
}
func (c *pgConn) Del(_ context.Context, w ed25519.PrivateKey, name string, v uint64) error {
	return c.send(pagestore.Request{Verb: pagestore.VerbDel, Name: name, Version: v}, w, nil)
}
func (c *pgConn) Drop(_ context.Context, w ed25519.PrivateKey, v uint64) error {
	return c.send(pagestore.Request{Verb: pagestore.VerbDrop, Version: v}, w, nil)
}

// GetOwn is an owner's own read as pagestore.Client.GetOwn signs it: the
// store tells "absent" apart from "not now" (fix round 4a, M1).
func (c *pgConn) GetOwn(_ context.Context, w ed25519.PrivateKey, name string, max int64) ([]byte, error) {
	sl := pages.SlotOf(w.Public().(ed25519.PublicKey))
	if c.srv.lie != nil {
		if b := c.srv.lie(sl, name); b != nil {
			return b, nil
		}
	}
	if c.srv.gets != nil {
		c.srv.gets(sl, name, max)
	}
	if c.srv.busy != nil && c.srv.busy(sl, name) {
		return nil, &pagestore.WriterError{Code: pagestore.CodeBusy}
	}
	req := pagestore.Request{Verb: pagestore.VerbGet, Slot: sl[:], Name: name, Max: max,
		Expiry: pagestore.RoundExpiry(c.srv.clk.Now().Add(5 * time.Minute).Unix())}
	pagestore.Sign(&req, []byte(c.srv.node), w, nil)
	resp, out := c.srv.handle(req, nil)
	switch {
	case resp.OK && resp.Body:
		if name != pagestore.HeadName && pagestore.ObjectName(out) != name {
			return nil, pagestore.ErrRefused
		}
		return out, nil
	case resp.OK:
		return nil, pagestore.ErrTooBig
	case resp.Code == pagestore.CodeAbsent:
		return nil, pagestore.ErrAbsent
	case resp.Code != "":
		return nil, &pagestore.WriterError{Code: resp.Code, Version: resp.Version, Time: resp.Time}
	}
	return nil, pagestore.ErrRefused
}
func (c *pgConn) Close() error { return nil }

// pgDevice is one device of the account: a bare Service with its own
// profile database, its Notes record outbox, and the world's stores.
type pgDevice struct {
	s      *Service
	dbPath string
	mu     sync.Mutex
	outbox []pageRecord
	dials  int
	key    string   // its leaf, as Notes names it
	gone   bool     // unlinked: no longer a sibling
	cmps   []func() // daily compares armed (slice 5 fix round, M4), run by the test
}

type pgWorld struct {
	t      *testing.T
	clk    *pgClock
	stores map[string]*pgSrv // by path
	devs   []*pgDevice       // the account's devices, in Notes
}

func newPgWorld(t *testing.T) *pgWorld {
	return &pgWorld{t: t, clk: &pgClock{t: time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)}, stores: map[string]*pgSrv{}}
}

func (w *pgWorld) store() *pgSrv {
	srv := newPgSrv(w.t, w.clk)
	w.stores[srv.path] = srv
	return srv
}

func (w *pgWorld) device() *pgDevice {
	t := w.t
	p := filepath.Join(t.TempDir(), "concord.db")
	key := make([]byte, 32)
	rand.Read(key)
	st, err := store.Open(p, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	d := &pgDevice{dbPath: p}
	d.s = &Service{store: st, ctx: context.Background()}
	d.s.pg.getenv = pgOn
	d.s.pg.tokenWayOpen = true
	d.s.pg.now = w.clk.Now
	d.s.pg.rd.after = func(_ time.Duration, f func()) func() bool {
		d.mu.Lock()
		d.cmps = append(d.cmps, f)
		d.mu.Unlock()
		return func() bool { return true }
	}
	d.s.pg.notes = func(r pageRecord) {
		d.mu.Lock()
		d.outbox = append(d.outbox, r)
		d.mu.Unlock()
	}
	d.s.pg.device = func(path string) (pageDevice, error) {
		d.mu.Lock()
		d.dials++
		d.mu.Unlock()
		srv := w.stores[path]
		if srv == nil {
			return nil, errors.New("no such store")
		}
		return pgDev{srv}, nil
	}
	// Notes, in process: a device with no record asks its siblings, which
	// answer with the record or "none" (fix round 4a, M3).
	d.key = fmt.Sprint(len(w.devs))
	w.devs = append(w.devs, d)
	d.s.pg.askWait = 50 * time.Millisecond
	d.s.pg.siblings = func() []string {
		var out []string
		for _, o := range w.devs {
			if o != d && !o.gone {
				out = append(out, o.key)
			}
		}
		return out
	}
	d.s.pg.say = func(m pageSay) {
		for _, o := range w.devs {
			if o == d || o.gone {
				continue
			}
			if m.None {
				o.s.receivePageSay(d.key, pageSay{None: true})
			}
			if m.Ask {
				if err := o.s.answerPageAsk(); err != nil {
					t.Errorf("answer: %v", err)
					continue
				}
				if o.s.pg.st != nil && o.s.pg.st.self != nil {
					if err := d.s.applyPageRecord(o.s.pg.st.self.Rec.clone()); err != nil {
						t.Errorf("take the answer: %v", err)
					}
				}
			}
		}
	}
	return d
}

// tell hands every record d put in Notes to the others, as Notes would.
func (d *pgDevice) tell(t *testing.T, to ...*pgDevice) {
	t.Helper()
	d.mu.Lock()
	out := d.outbox
	d.outbox = nil
	d.mu.Unlock()
	for _, r := range out {
		for _, o := range to {
			if err := o.s.applyPageRecord(r); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func (d *pgDevice) lastRecord(t *testing.T) pageRecord {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.outbox) == 0 {
		t.Fatal("no record put in Notes")
	}
	return d.outbox[len(d.outbox)-1]
}

// publish runs a publish as a post does.
func (d *pgDevice) publish(t *testing.T) error {
	t.Helper()
	done, err := d.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	return d.s.pagePublish(context.Background(), false)
}

func (d *pgDevice) owner() [pages.KeySize]byte { return d.s.pg.st.self.Rec.owner() }

func (d *pgDevice) posts(t *testing.T) []string {
	t.Helper()
	ps, err := d.s.PagePosts()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range ps {
		out = append(out, p.Text)
	}
	slices.Sort(out)
	return out
}

// ---- a contact reading the page from the store, as slice 5 will ----

// pgRead opens ring's door with P and assembles the page. err is the
// reader's refusal.
func pgRead(t *testing.T, srv *pgSrv, O [pages.KeySize]byte, ring pages.Ring, P [pages.KeySize]byte, now time.Time) (*pages.Page, *pages.Door, error) {
	t.Helper()
	dw := pages.DoorSigner(O, ring)
	dslot := pages.SlotOf(dw.Public().(ed25519.PublicKey))
	b := srv.get(dslot, pagestore.HeadName)
	if b == nil {
		return nil, nil, errors.New("no door")
	}
	d, err := pages.ParseDoor(b, dslot)
	if err != nil {
		return nil, nil, err
	}
	e, ok := d.Open(P)
	if !ok {
		return nil, d, pages.ErrNoRow
	}
	room := srv.get(e.Room, pagestore.HeadName)
	r, err := pages.ParseRoom(room, e.Room)
	if err != nil {
		return nil, d, err
	}
	body, err := r.Open(e.S)
	if err != nil {
		return nil, d, err
	}
	objs := map[[32]byte][]byte{}
	for _, n := range body.Older {
		objs[n] = srv.get(e.Room, hex.EncodeToString(n[:]))
	}
	pg, err := pages.AssemblePage(pages.PageInput{Ring: ring, Door: d, P: P, Room: room, Objects: objs, Now: now})
	return pg, d, err
}

func pgTexts(pg *pages.Page) []string {
	var out []string
	for _, it := range pg.Items {
		out = append(out, it.Text)
	}
	slices.Sort(out)
	return out
}

func pgContact(t *testing.T, d *pgDevice) (pages.ContactID, [pages.KeySize]byte) {
	t.Helper()
	var id pages.ContactID
	var P [pages.KeySize]byte
	rand.Read(id[:])
	rand.Read(P[:])
	done, err := d.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if err := d.s.pageEnsure(); err != nil {
		t.Fatal(err)
	}
	if err := d.s.pageAddContact(id, P, true); err != nil {
		t.Fatal(err)
	}
	return id, P
}

// onDisk is the profile database and its write-ahead log, as a seizer
// reads them.
func onDisk(t *testing.T, p string) []byte {
	t.Helper()
	var all []byte
	for _, f := range []string{p, p + "-wal"} {
		b, err := os.ReadFile(f)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		all = append(all, b...)
	}
	return all
}

// sealedRows is every sealed body in the two page tables, read raw.
func sealedRows(t *testing.T, p string) [][]byte {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+p+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var out [][]byte
	for _, q := range []string{`SELECT body FROM pages`, `SELECT body FROM page_blobs`} {
		rows, err := db.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var b []byte
			if err := rows.Scan(&b); err != nil {
				t.Fatal(err)
			}
			out = append(out, b)
		}
		rows.Close()
	}
	return out
}

// pgJPEG is a w×h photo with an EXIF block that says where it was taken.
func pgJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := stdimage.NewRGBA(stdimage.Rect(0, 0, w, h))
	for y := 0; y < h; y += 7 {
		for x := 0; x < w; x += 5 {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), uint8(x ^ y), 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	exif := append([]byte("Exif\x00\x00"), []byte("GPS-WHERE-I-LIVE-51.5N")...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(exif)+2))
	seg = append(seg, exif...)
	out := append([]byte{0xFF, 0xD8}, seg...)
	return append(out, b[2:]...)
}

// ---- §10 slice 4 tests ----

// TestPagePostEditExpireErase (§10 slice 4: "post, edit, expire and erase
// round-trip"; "erased post gone from file, bytes"). A contact reads each
// change from the store; an expired post leaves the device and the store
// at the refresh; an erased post's rows and pictures leave this device's
// file and its log, and the store.
func TestPagePostEditExpireErase(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	_, P := pgContact(t, a)
	if err := a.s.PageAddStore(context.Background(), srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	keep, err := a.s.PagePost(ctx, PagePostInput{Text: "kept"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.s.PagePost(ctx, PagePostInput{Text: "an hour", Life: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	gone, err := a.s.PagePost(ctx, PagePostInput{Text: "erase-me-okapi", Pictures: [][]byte{pgJPEG(t, 3000, 2000)}})
	if err != nil {
		t.Fatal(err)
	}
	O := a.owner()
	pg, _, err := pgRead(t, srv, O, pages.RingPage, P, w.clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := pgTexts(pg); !slices.Equal(got, []string{"an hour", "erase-me-okapi", "kept"}) {
		t.Fatalf("read %v", got)
	}
	if err := a.s.PageEdit(ctx, keep, "kept, edited"); err != nil {
		t.Fatal(err)
	}
	pg, _, err = pgRead(t, srv, O, pages.RingPage, P, w.clk.Now())
	if err != nil || !slices.Contains(pgTexts(pg), "kept, edited") || slices.Contains(pgTexts(pg), "kept") {
		t.Fatalf("edit: %v %v", pgTexts(pg), err)
	}

	// Erase: the post's sealed row and its pictures' sealed rows leave the
	// file, the picture leaves the store.
	var media []pages.Media
	for _, p := range a.s.pg.st.posts {
		if p.Item.ID == gone {
			media = p.Item.Media
		}
	}
	if len(media) != 1 || media[0].Pv == nil {
		t.Fatalf("media %+v", media)
	}
	before := sealedRows(t, a.dbPath)
	if err := a.s.PageErase(ctx, gone); err != nil {
		t.Fatal(err)
	}
	after := sealedRows(t, a.dbPath)
	disk := onDisk(t, a.dbPath)
	went := 0
	for _, b := range before {
		if slices.ContainsFunc(after, func(x []byte) bool { return bytes.Equal(x, b) }) {
			continue
		}
		went++
		if bytes.Contains(disk, b[:min(len(b), 64)]) {
			main, _ := os.ReadFile(a.dbPath)
			t.Fatalf("a replaced or erased row's sealed bytes are still in the file (len %d, in main %v)", len(b), bytes.Contains(main, b[:min(len(b), 64)]))
		}
	}
	if went < 3 { // the post and its two pictures, at least
		t.Fatalf("only %d rows went", went)
	}
	for _, m := range []pages.Media{media[0], *media[0].Pv} {
		if _, ok, _ := a.s.store.PageBlobGet(m.Blob); ok {
			t.Fatal("an erased post's picture is still kept")
		}
		if srv.get(pages.SlotOf(pages.BlobSigner(O).Public().(ed25519.PublicKey)), m.Blob) != nil {
			t.Fatal("an erased post's picture is still on the store")
		}
	}
	pg, _, err = pgRead(t, srv, O, pages.RingPage, P, w.clk.Now())
	if err != nil || !slices.Equal(pgTexts(pg), []string{"an hour", "kept, edited"}) {
		t.Fatalf("erase: %v %v", pgTexts(pg), err)
	}

	// Expire: past its life the reader drops it; at the refresh the device
	// does, and the room no longer holds it.
	w.clk.add(2 * time.Hour)
	done, _ := a.s.pageReady()
	if err := a.s.pageRefresh(ctx); err != nil {
		done()
		t.Fatal(err)
	}
	done()
	if got := a.posts(t); !slices.Equal(got, []string{"kept, edited"}) {
		t.Fatalf("device %v", got)
	}
	if len(a.s.pg.st.posts) != 1 {
		t.Fatal("an expired post is still kept")
	}
	pg, _, err = pgRead(t, srv, O, pages.RingPage, P, w.clk.Now())
	if err != nil || !slices.Equal(pgTexts(pg), []string{"kept, edited"}) {
		t.Fatalf("expire: %v %v", pgTexts(pg), err)
	}
}

// TestPagePictures (§10 slice 4: "pictures cleaned, scaled, previewed with
// existing cleaner, store sees only padded sizes"). A big photo with a
// location in it goes through cleanImage and sizeImage: what the store
// holds is a multiple of 64 KiB, the picture is no more than 2,048 pixels
// a side with no metadata, and its preview is smaller; every head the
// store holds is one of its format's sizes.
func TestPagePictures(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	_, P := pgContact(t, a)
	var objs, heads []int
	srv.seen = func(verb string, _ ed25519.PublicKey, body []byte) {
		if verb == pagestore.VerbPut && len(body) > 0 {
			if isHead(body) {
				heads = append(heads, len(body))
			} else {
				objs = append(objs, len(body))
			}
		}
	}
	if err := a.s.PageAddStore(context.Background(), srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	raw := pgJPEG(t, 3000, 2000)
	if _, err := a.s.PagePost(context.Background(), PagePostInput{Text: "a view", Pictures: [][]byte{raw}}); err != nil {
		t.Fatal(err)
	}
	pg, _, err := pgRead(t, srv, a.owner(), pages.RingPage, P, w.clk.Now())
	if err != nil || len(pg.Items) != 1 || len(pg.Items[0].Media) != 1 {
		t.Fatalf("read %v", err)
	}
	m := pg.Items[0].Media[0]
	if m.Pv == nil || m.W > 2048 || m.H > 2048 || m.W == 0 {
		t.Fatalf("media %+v", m)
	}
	bslot := pages.SlotOf(pages.BlobSigner(a.owner()).Public().(ed25519.PublicKey))
	for _, mm := range []pages.Media{m, *m.Pv} {
		blob := srv.get(bslot, mm.Blob)
		if blob == nil || len(blob)%pages.PictureUnit != 0 {
			t.Fatalf("blob %d", len(blob))
		}
		pic, err := pages.OpenPicture(blob, mm)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(pic, []byte("GPS-WHERE")) || bytes.Contains(pic, []byte("Exif")) {
			t.Fatal("metadata reached the store")
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(pic))
		if err != nil || cfg.Width > 2048 || cfg.Height > 2048 {
			t.Fatalf("picture %v %v", cfg, err)
		}
	}
	if m.Pv.W >= m.W {
		t.Fatalf("preview %d not below %d", m.Pv.W, m.W)
	}
	if len(objs) < 2 {
		t.Fatal("no objects put")
	}
	for _, n := range objs {
		if n%pages.PictureUnit != 0 {
			t.Fatalf("an object of %d bytes", n)
		}
	}
	for _, n := range heads {
		if !slices.Contains(pages.DoorSizes, n) && !slices.Contains(pages.RoomSizes, n) && !slices.Contains(pages.OwnerSizes, n) {
			t.Fatalf("a head of %d bytes", n)
		}
	}
}

// isHead says a put body is a head: its first 32 bytes are the signer's
// W.pub, so every head starts with a valid point; a sealed object starts
// with a random nonce. Told apart here by trying each parser on its slot.
func isHead(b []byte) bool {
	if len(b) < 32 {
		return false
	}
	sl := pages.SlotOf(ed25519.PublicKey(b[:32]))
	if _, err := pages.ParseDoor(b, sl); err == nil {
		return true
	}
	if _, err := pages.ParseRoom(b, sl); err == nil {
		return true
	}
	_, err := pages.ParseOwner(b, sl)
	return err == nil
}

// pgPair is two devices of one account on one store, record shared.
func pgPair(t *testing.T) (*pgWorld, *pgSrv, *pgDevice, *pgDevice) {
	t.Helper()
	w := newPgWorld(t)
	srv := w.store()
	a, b := w.device(), w.device()
	if err := a.s.PageAddStore(context.Background(), srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	a.tell(t, b)
	if err := b.publish(t); err != nil { // confirms the store under A
		t.Fatal(err)
	}
	b.tell(t, a)
	if !b.s.pg.st.stores[srv.node.String()].Admitted {
		t.Fatal("the second device did not take the store")
	}
	return w, srv, a, b
}

// TestPageTwoDevicesConverge (§10 slice 4: "two devices post while apart
// and converge"). Each device posts with the store out of reach; then each
// publishes in turn, reading the other's work from its own heads in a write
// session, and both, and a contact, end with every post. An erase on one
// device reaches the other through the owner slot.
func TestPageTwoDevicesConverge(t *testing.T) {
	w, srv, a, b := pgPair(t)
	id, P := pgContact(t, a)
	_ = id
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	srv.down = true
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "from a"}); err == nil {
		t.Fatal("published with the store down")
	}
	w.clk.add(time.Minute)
	bid, err := b.s.PagePost(ctx, PagePostInput{Text: "from b", Pictures: [][]byte{pgJPEG(t, 200, 100)}})
	if err == nil {
		t.Fatal("published with the store down")
	}
	_ = bid
	srv.down = false
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	want := []string{"from a", "from b"}
	if !slices.Equal(a.posts(t), want) || !slices.Equal(b.posts(t), want) {
		t.Fatalf("a %v b %v", a.posts(t), b.posts(t))
	}
	pg, _, err := pgRead(t, srv, a.owner(), pages.RingPage, P, w.clk.Now())
	if err != nil || !slices.Equal(pgTexts(pg), want) {
		t.Fatalf("reader %v %v", err, pg)
	}
	// b's picture came to a with the post.
	var m pages.Media
	for _, p := range a.s.pg.st.posts {
		if p.Item.Text == "from b" {
			m = p.Item.Media[0]
		}
	}
	if _, err := a.s.PagePicture(m); err != nil {
		t.Fatal("the other device's picture did not come with its post:", err)
	}
	// An erase on a goes to b, and b's later publish does not bring it back.
	for _, p := range a.s.pg.st.posts {
		if p.Item.Text == "from b" {
			if err := a.s.PageErase(ctx, p.Item.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(b.posts(t), []string{"from a"}) || !slices.Equal(a.posts(t), []string{"from a"}) {
		t.Fatalf("after erase a %v b %v", a.posts(t), b.posts(t))
	}
	if _, ok, _ := b.s.store.PageBlobGet(m.Blob); ok {
		t.Fatal("the erased post's picture is still on the other device")
	}
}

// pgHeadEpochs records the epoch of every door and room head put.
func pgHeadEpochs(srv *pgSrv) *[]string {
	var got []string
	srv.seen = func(verb string, k ed25519.PublicKey, body []byte) {
		if verb != pagestore.VerbPut || len(body) < 36 {
			return
		}
		sl := pages.SlotOf(k)
		if d, err := pages.ParseDoor(body, sl); err == nil {
			got = append(got, fmt.Sprintf("door %d", d.Epoch))
		} else if r, err := pages.ParseRoom(body, sl); err == nil {
			got = append(got, fmt.Sprintf("room %d", r.Epoch))
		}
	}
	return &got
}

// TestPageOldHeadsNoWriteBelowEpoch (§10 slice 4: "device shown old owner
// slot and old door by a store doesn't write below its Notes epoch"; §3.6
// rule 1, §8). A store serves a device the door and owner slot of an epoch
// past. The device writes its room and door at its Notes epoch, a version
// above, never at the epoch it was shown. And a device shown a door above
// its record writes nothing to that ring until Notes tells it.
func TestPageOldHeadsNoWriteBelowEpoch(t *testing.T) {
	w, srv, a, b := pgPair(t)
	_, P := pgContact(t, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	O := a.owner()
	dslot := pages.SlotOf(pages.DoorSigner(O, pages.RingPage).Public().(ed25519.PublicKey))
	oslot := pages.OwnerSlot(O)
	oldDoor := srv.get(dslot, pagestore.HeadName)
	oldOwner := srv.get(oslot, pagestore.HeadName)
	e0 := a.s.pg.st.self.Rec.ring(pages.RingPage).Epoch

	// a's clock epoch turns (30 days), and Notes tells b.
	w.clk.add(31 * 24 * time.Hour)
	done, _ := a.s.pageReady()
	if err := a.s.pageRefresh(context.Background()); err != nil {
		done()
		t.Fatal(err)
	}
	done()
	a.tell(t, b)
	e1 := b.s.pg.st.self.Rec.ring(pages.RingPage).Epoch
	if e1 <= e0 {
		t.Fatalf("epoch %d after %d", e1, e0)
	}
	// Each ring has its own epoch (a random start each): what b may write
	// is a head at one of its Notes epochs, nothing else.
	notesEpochs := []uint32{b.s.pg.st.self.Rec.ring(pages.RingCard).Epoch, e1}
	// The store lies to b: the door and owner slot of e0.
	srv.lie = func(sl pages.Slot, name string) []byte {
		if name != pagestore.HeadName {
			return nil
		}
		switch sl {
		case dslot:
			return oldDoor
		case oslot:
			return oldOwner
		}
		return nil
	}
	got := pgHeadEpochs(srv)
	// The store holds a's newer door, so a door put over the old one it
	// shows is stale: b keeps the post and writes nothing below e1. (A
	// stale reply's number is never taken as a head's version.)
	_, err := b.s.PagePost(context.Background(), PagePostInput{Text: "after the turn"})
	if err != nil && !errors.Is(err, errPageStale) {
		t.Fatal(err)
	}
	if len(*got) == 0 {
		t.Fatal("nothing written")
	}
	for _, h := range *got {
		var kind string
		var e uint32
		fmt.Sscanf(h, "%s %d", &kind, &e)
		if !slices.Contains(notesEpochs, e) {
			t.Fatalf("b wrote a %s at epoch %d, not its Notes epochs %v", kind, e, notesEpochs)
		}
	}
	srv.lie = nil
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	pg, d, err := pgRead(t, srv, O, pages.RingPage, P, w.clk.Now())
	if err != nil || d.Epoch != e1 || !slices.Contains(pgTexts(pg), "after the turn") {
		t.Fatalf("reader %v %v", err, d)
	}

	// The other way: b is shown a door above its record (a turned again and
	// b has not heard). b writes nothing to the ring.
	w.clk.add(31 * 24 * time.Hour)
	done, _ = a.s.pageReady()
	if err := a.s.pageRefresh(context.Background()); err != nil {
		done()
		t.Fatal(err)
	}
	done()
	*got = nil
	_, err = b.s.PagePost(context.Background(), PagePostInput{Text: "b has not heard"})
	if !errors.Is(err, ErrPageBehind) {
		t.Fatalf("err %v", err)
	}
	for _, h := range *got {
		if strings.HasPrefix(h, "door") || strings.HasPrefix(h, "room") {
			// Both rings turned on a; b writes neither until it hears.
			t.Fatalf("b wrote a %s while behind", h)
		}
	}
	a.tell(t, b)
	if err := b.publish(t); err != nil {
		t.Fatal(err)
	}
	pg, _, err = pgRead(t, srv, O, pages.RingPage, P, w.clk.Now())
	if err != nil || !slices.Contains(pgTexts(pg), "b has not heard") {
		t.Fatalf("after Notes: %v", err)
	}
}

// TestPageRepairRecordCarriesReplaced (§10 slice 4: "re-pair's Notes record
// carries replaced MemberKeyID"; §3.8). The record a re-pair puts in Notes
// names the old pair key in both rings, survives the Notes frame, and a
// device that has it and still the old key in its table writes no door
// until the owner slot gives it the new key; no door anyone writes after
// the re-pair opens with the old key.
func TestPageRepairRecordCarriesReplaced(t *testing.T) {
	w, srv, a, b := pgPair(t)
	id, P1 := pgContact(t, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	if err := b.publish(t); err != nil { // b learns the contact from the owner slot
		t.Fatal(err)
	}
	if len(b.s.pg.st.contacts) != 1 {
		t.Fatal("b did not learn the contact")
	}
	O := a.owner()
	oslot := pages.OwnerSlot(O)
	oldOwner := srv.get(oslot, pagestore.HeadName)

	var P2 [pages.KeySize]byte
	rand.Read(P2[:])
	srv.down = true // a re-pairs with no store in reach: Notes only
	done, _ := a.s.pageReady()
	_ = a.s.pageRepair(context.Background(), id, P2)
	done()
	srv.down = false
	rec := a.lastRecord(t)
	old := pages.MemberKeyID(P1)
	for _, rr := range rec.Rings {
		if !slices.ContainsFunc(rr.Replaced, func(k []byte) bool { return bytes.Equal(k, old[:]) }) {
			t.Fatalf("ring %d's record lacks the replaced key", rr.Ring)
		}
	}
	js, err := json.Marshal(guildMeta{Type: "page_record", PageRec: &rec})
	if err != nil {
		t.Fatal(err)
	}
	var back guildMeta
	if err := json.Unmarshal(js, &back); err != nil || back.PageRec == nil || !back.PageRec.valid() {
		t.Fatal("the record does not survive its frame", err)
	}
	if !bytes.Equal(back.PageRec.Rings[1].Replaced[0], old[:]) {
		t.Fatal("replaced key changed in the frame")
	}
	if err := b.s.applyPageRecord(*back.PageRec); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.outbox = nil
	a.mu.Unlock()

	// b, shown the old owner slot (the old key), writes no door.
	srv.lie = func(sl pages.Slot, name string) []byte {
		if sl == oslot && name == pagestore.HeadName {
			return oldOwner
		}
		return nil
	}
	got := pgHeadEpochs(srv)
	_ = b.publish(t)
	for _, h := range *got {
		if strings.HasPrefix(h, "door") {
			t.Fatalf("b wrote a %s with the replaced key in its table", h)
		}
	}
	// The owner slot with the new key reaches b (a publishes it): b then
	// writes doors, and none opens with the old key.
	srv.lie = nil
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	*got = nil
	w.clk.add(time.Minute)
	if _, err := b.s.PagePost(context.Background(), PagePostInput{Text: "after re-pair"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pgRead(t, srv, O, pages.RingPage, P1, w.clk.Now()); !errors.Is(err, pages.ErrNoRow) {
		t.Fatalf("the old key: %v", err)
	}
	pg, d, err := pgRead(t, srv, O, pages.RingPage, P2, w.clk.Now())
	if err != nil || !slices.Contains(pgTexts(pg), "after re-pair") || d.Epoch != rec.Rings[1].Epoch {
		t.Fatalf("the new key: %v", err)
	}
}

// TestPageWipedStoreRefilled (§10 slice 4: "wiped store refilled at current
// epoch"). A store loses its disk. The device finds its allocation gone,
// waits for a new code, and with it puts the whole page back at the
// record's epoch: doors, rooms, owner slot and pictures.
func TestPageWipedStoreRefilled(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	_, P := pgContact(t, a)
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "one", Pictures: [][]byte{pgJPEG(t, 3000, 2000)}}); err != nil {
		t.Fatal(err)
	}
	w.clk.add(31 * 24 * time.Hour) // an epoch on, so "current" is not the first
	done, _ := a.s.pageReady()
	if err := a.s.pageRefresh(ctx); err != nil {
		done()
		t.Fatal(err)
	}
	done()
	e := a.s.pg.st.self.Rec.ring(pages.RingPage).Epoch

	srv.wipe()
	if err := a.publish(t); !errors.Is(err, ErrPageNeedsCode) {
		t.Fatalf("err %v", err)
	}
	vs, _ := a.s.PageStores()
	if len(vs) != 1 || !vs[0].NeedCode {
		t.Fatalf("stores %+v", vs)
	}
	if err := a.publish(t); err != nil { // waits: nothing sent
		t.Fatal(err)
	}
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	pg, d, err := pgRead(t, srv, a.owner(), pages.RingPage, P, w.clk.Now())
	if err != nil || d.Epoch != e || !slices.Equal(pgTexts(pg), []string{"one"}) {
		t.Fatalf("refilled %v %v", err, d)
	}
	if _, _, err := pgRead(t, srv, a.owner(), pages.RingCard, P, w.clk.Now()); err != nil {
		t.Fatal("card ring:", err)
	}
	m := pg.Items[0].Media[0]
	bslot := pages.SlotOf(pages.BlobSigner(a.owner()).Public().(ed25519.PublicKey))
	if srv.get(bslot, m.Blob) == nil || srv.get(bslot, m.Pv.Blob) == nil {
		t.Fatal("pictures not put back")
	}
	if o := srv.get(pages.OwnerSlot(a.owner()), pagestore.HeadName); o == nil {
		t.Fatal("owner slot not put back")
	}
}

// TestPageDailyRefresh (§10 slice 4: "daily refresh runs with Social closed
// and nothing else does"). The page's timer opens write sessions once a
// day, at a random time on the next UTC day, and at no other time; it
// renews, and puts back heads older than a week at new versions. It opens
// no read session (pageDevice has none; the source check below holds the
// app to it).
func TestPageDailyRefresh(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "x"}); err != nil {
		t.Fatal(err)
	}
	oslot := pages.OwnerSlot(a.owner())
	o0, _ := pages.ParseOwner(srv.get(oslot, pagestore.HeadName), oslot)
	opens := srv.opens
	a.s.pageDue(ctx) // sets the time
	next := a.s.pg.st.self.NextRefresh
	day := dayStart(w.clk.Now())
	if next < day+86400 || next >= day+2*86400 {
		t.Fatalf("next refresh %d not on the next day (%d)", next, day)
	}
	for w.clk.Now().Unix() < next-60 {
		a.s.pageDue(ctx)
		w.clk.add(time.Hour)
	}
	if srv.opens != opens {
		t.Fatalf("%d sessions before the refresh", srv.opens-opens)
	}
	w.clk.add(2 * time.Hour)
	a.s.pageDue(ctx)
	a.s.pageDue(ctx)
	if srv.opens != opens+1 {
		t.Fatalf("%d sessions at the refresh, want 1", srv.opens-opens)
	}
	if a.s.pg.st.self.NextRefresh <= next {
		t.Fatal("next refresh not moved on")
	}
	// A week on, the refresh signs the heads again at new versions.
	for range 8 {
		w.clk.add(24 * time.Hour)
		a.s.pageDue(ctx)
	}
	o1, _ := pages.ParseOwner(srv.get(oslot, pagestore.HeadName), oslot)
	if o1 == nil || o0 == nil || o1.Version <= o0.Version || o1.Expiry <= o0.Expiry {
		t.Fatal("the owner slot was not put again")
	}
	if o1.Expiry%pagestore.ExpiryMark != 0 {
		t.Fatal("a head's expiry is not on a five-minute mark")
	}
	for _, v := range srv.verbs {
		if v == pagestore.VerbHeads {
			t.Fatal("the refresh asked for the table of heads")
		}
	}
}

// TestPageOffDoesNothing: with the Social switch off nothing of a page
// runs: every call is ErrSocialOff, the timer returns, a Notes record is
// not taken, and no device is made, so nothing dials.
func TestPageOffDoesNothing(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	a.s.pg.getenv = func(string) string { return "" }
	ctx := context.Background()
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "x"}); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	if err := a.s.PageAddStore(ctx, srv.path, "code"); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	if err := a.s.PageEdit(ctx, "x", "y"); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	if err := a.s.PageErase(ctx, "x"); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	if err := a.s.PageSetCard(ctx, "n", ""); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	if _, err := a.s.PagePosts(); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	if _, err := a.s.PageStores(); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	ran := make(chan struct{})
	go func() { a.s.runPageLoop(); close(ran) }()
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("the timer runs with Social off")
	}
	a.s.pageDue(ctx)
	rec := pageRecord{O: make([]byte, 32), Born: 1, Rings: []pageRingRecord{
		{Ring: pages.RingCard, Removed: pages.Removed{}.Encode()}, {Ring: pages.RingPage, Removed: pages.Removed{}.Encode()}}}
	a.s.receivePageRecord("1", &rec)
	if err := a.s.applyPageRecord(rec); !errors.Is(err, ErrSocialOff) {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if a.s.pg.st != nil || a.dials != 0 || srv.opens != 0 {
		t.Fatal("something of a page ran with Social off")
	}
	if rows, _ := a.s.store.PageRows(); len(rows) != 0 {
		t.Fatal("a page row was written with Social off")
	}
}

// TestPageAppOpensNoReadSession: the owner's side of a page reaches
// stores through write sessions and the token's steps only (§3.5). No
// non-test file of the app opens a read session or asks for the heads,
// but the reader's (page_read.go, opened only from the Social screen, and
// page_store.go's interface naming it): TestPageReadOnlyFromScreen holds
// those two.
func TestPageAppOpensNoReadSession(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "page_read.go" || f == "page_store.go" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"SocialScreenOpened", "ReadSession", ".Heads("} {
			if bytes.Contains(b, []byte(bad)) {
				t.Fatalf("%s uses %s", f, bad)
			}
		}
	}
}

// TestPageLostSlotsPutBack: a store that lost some of the page's slots
// (an operator's restore from an old backup, a disk fault) while the
// allocation lives. A head this device put that is missing means
// everything there may be gone: the slots are added again and the whole
// page, pictures included, is put back. The store really lost them (the
// slots are dropped), so its own-key read says absent (fix round 4a, M1);
// a refused read does not do this (TestPageFixDrainedEgressBlocksOwner).
func TestPageLostSlotsPutBack(t *testing.T) {
	w := newPgWorld(t)
	srv := w.store()
	a := w.device()
	_, P := pgContact(t, a)
	ctx := context.Background()
	if err := a.s.PageAddStore(ctx, srv.path, srv.code()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.PagePost(ctx, PagePostInput{Text: "one", Pictures: [][]byte{pgJPEG(t, 300, 200)}}); err != nil {
		t.Fatal(err)
	}
	O := a.owner()
	c := &pgConn{srv: srv}
	big := uint64(w.clk.Now().UnixMilli()) + 10_000_000
	for _, k := range []ed25519.PrivateKey{pages.DoorSigner(O, pages.RingPage), pages.BlobSigner(O)} {
		if err := c.Drop(ctx, k, big); err != nil {
			t.Fatal(err)
		}
	}
	w.clk.add(time.Minute)
	if _, err := c.GetOwn(ctx, pages.DoorSigner(O, pages.RingPage), pagestore.HeadName, 1<<20); !errors.Is(err, pagestore.ErrAbsent) {
		t.Fatalf("setup: the dropped door reads %v, want absent", err)
	}
	nv := len(srv.verbs)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	slots := 0
	for _, v := range srv.verbs[nv:] {
		if v == pagestore.VerbSlot {
			slots++
		}
	}
	if slots < 2 {
		t.Fatalf("%d slots added again, want the door's and the pictures'", slots)
	}
	pg, _, err := pgRead(t, srv, O, pages.RingPage, P, w.clk.Now())
	if err != nil || len(pg.Items) != 1 {
		t.Fatalf("read %v", err)
	}
	bslot := pages.SlotOf(pages.BlobSigner(O).Public().(ed25519.PublicKey))
	if srv.get(bslot, pg.Items[0].Media[0].Blob) == nil {
		t.Fatal("the picture was not put back")
	}
}
