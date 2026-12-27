package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/imgmeta"
	"github.com/ZahakJ/concord/internal/imgscale"
	"github.com/ZahakJ/concord/internal/pagenet"
	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

// ErrPageBehind is a ring this device cannot write: one of its own heads on
// a store showed a higher epoch than its Notes record holds (§3.6 rule 1).
// It waits for the record.
var ErrPageBehind = errors.New("another of your devices moved your page on; this one waits until it hears")

// ErrPageNeedsCode is a store that holds no allocation of this page any
// more (it was wiped, or the allocation ran out): a new code from its
// operator opens it again, and the page is put back at its current epoch.
var ErrPageNeedsCode = errors.New("this store no longer holds your page: ask its operator for a new code")

// ErrPageStoreRemoved is a store whose operator removed this page (store
// rm). Nothing is put back there.
var ErrPageStoreRemoved = errors.New("this store's operator removed your page")

// pageConn is one write session to one store: pagenet.WriteSession.
type pageConn interface {
	Open(ctx context.Context, a ed25519.PrivateKey, kind string, cred []byte, version uint64) error
	Renew(ctx context.Context, a ed25519.PrivateKey, version uint64) error
	AddSlot(ctx context.Context, a, wk ed25519.PrivateKey, version uint64) error
	PutHead(ctx context.Context, wk ed25519.PrivateKey, head []byte, version uint64) error
	Put(ctx context.Context, wk ed25519.PrivateKey, obj []byte, version uint64) error
	Del(ctx context.Context, wk ed25519.PrivateKey, name string, version uint64) error
	Drop(ctx context.Context, wk ed25519.PrivateKey, version uint64) error
	GetOwn(ctx context.Context, wk ed25519.PrivateKey, name string, max int64) ([]byte, error)
	Close() error
}

// pageDevice is a device's way to one store: pagenet.Device. Only write
// sessions and the token's steps: the owner's side never opens a read
// session (§3.5; reading is slice 5, from the Social screen).
type pageDevice interface {
	OpenWrite(ctx context.Context) (pageConn, error)
	StartToken(code string, contactKey []byte) error
	TokenStep(ctx context.Context, a ed25519.PrivateKey, version, renewVersion uint64) (time.Time, bool, error)
	// TokenKeyID is the full id of the token key the way holds (slice 4b):
	// compared with the contacts' before every step.
	TokenKeyID() ([32]byte, bool, error)
	// TokenSpendNext says whether the way holds a token, so its next step
	// is the spend (fix round 5, L7: the spend waits for the key to be
	// shown).
	TokenSpendNext() (bool, error)
	// TokenKey is the token key itself, in its blind RSA encoding, once the
	// way holds it (slice 5: the grant carries it, §3.7).
	TokenKey() ([]byte, bool, error)
	CancelToken() error
	// SocialScreenOpened opens a read session (slice 5). Only
	// PageContactPage calls it, and only while the Social screen is open
	// (page_read.go).
	SocialScreenOpened(ctx context.Context) (pageReader, error)
}

// netDevice is pagenet.Device as a pageDevice.
type netDevice struct{ d *pagenet.Device }

func (n netDevice) OpenWrite(ctx context.Context) (pageConn, error) {
	w, err := n.d.OpenWrite(ctx)
	if err != nil {
		return nil, err
	}
	return w, nil
}

func (n netDevice) StartToken(code string, key []byte) error { return n.d.StartToken(code, key) }

func (n netDevice) TokenStep(ctx context.Context, a ed25519.PrivateKey, v, rv uint64) (time.Time, bool, error) {
	return n.d.TokenStep(ctx, a, v, rv)
}

func (n netDevice) TokenKeyID() ([32]byte, bool, error) { return n.d.TokenKeyID() }

func (n netDevice) CancelToken() error { return n.d.CancelToken() }

func (n netDevice) TokenKey() ([]byte, bool, error) { return n.d.TokenKey() }
func (n netDevice) TokenSpendNext() (bool, error)   { return n.d.TokenSpendNext() }

// pageRelays is the relays a store is reached through: the device's
// rendezvous list, and the relays its owner named for Social alone
// (pages.SocialRelayEnv), which nothing outside Social is told of. A value
// that does not parse is left out whole and logged.
func (s *Service) pageRelays() []peer.AddrInfo {
	own, err := parseBootstrapPeers(strings.Split(os.Getenv(pages.SocialRelayEnv), ","))
	if err != nil {
		log.Printf("concord/app: %s left out: %v", pages.SocialRelayEnv, err)
		return s.bootstrapPeers()
	}
	return append(s.bootstrapPeers(), own...)
}

// pageDev is the device for a store: through the device's own relays only
// (pageRelays; pagenet.New refuses a path through any other, slice 3a F4,
// R1), its token state in the profile.
func (s *Service) pageDev(path string) (pageDevice, error) {
	if s.pg.device != nil {
		return s.pg.device(path)
	}
	p, err := pagenet.ParsePath(path)
	if err != nil {
		return nil, err
	}
	d, err := pagenet.New(filepath.Join(s.dataDir, "pagenet"), p, s.pageRelays(), s.pg.now)
	if err != nil {
		return nil, err
	}
	return netDevice{d}, nil
}

// pageStoreID is a store's id, its node's peer id, from its path.
func pageStoreID(path string) (string, error) {
	p, err := pagenet.ParsePath(path)
	if err != nil {
		return "", err
	}
	return p.Store.String(), nil
}

// pageHead is what this device last put as one head on one store.
type pageHead struct {
	Version uint64 `json:"v"`
	Digest  []byte `json:"d,omitempty"` // of what it was built from
	PutAt   int64  `json:"at"`
}

// pageRoomSlot is a room this device added to a store, so it can drop it
// once a newer epoch's door is there.
type pageRoomSlot struct {
	Ring    pages.Ring `json:"ring"`
	Epoch   uint32     `json:"e"`
	Removed []byte     `json:"t"`
}

// pageStore is one of the page's stores as this device knows it.
type pageStore struct {
	Path     string `json:"path"`
	Admitted bool   `json:"admitted,omitempty"`
	NeedCode bool   `json:"needCode,omitempty"`
	Removed  bool   `json:"removed,omitempty"`
	// Token: the token's way is under way (pagenet.StartToken); TokenNext
	// is its next step. Offered from slice 4b, behind the Social switch.
	Token     bool  `json:"token,omitempty"`
	TokenNext int64 `json:"tokenNext,omitempty"`
	// Key is the full id of the token key this device took for the store
	// (slice 4b), from the token's way; KeyOK is a key the person chose to
	// go on with although a contact or a sibling names another; Held is
	// why the token's way waits (a PageWarning kind), empty when it does
	// not.
	Key   []byte `json:"key,omitempty"`
	KeyOK []byte `json:"keyOK,omitempty"`
	Held  string `json:"held,omitempty"`
	// KeyOKWith is the other key ids named when the person went on: a key
	// named later holds the way again (fix round 4b, L5). KeyAt is when
	// Key is to be named in the doors, at a refresh brought to it (M4);
	// zero once named.
	KeyOKWith [][]byte `json:"keyOKWith,omitempty"`
	KeyAt     int64    `json:"keyAt,omitempty"`
	// KeyShown is the way's key once a door this page put on another of
	// its stores named it (slice 5, N2): until then, after its naming
	// time, no step is taken. KeyPub is the token key itself (blind RSA
	// encoding), kept for the grant (§3.7, contactKey).
	KeyShown []byte `json:"keyShown,omitempty"`
	KeyPub   []byte `json:"keyPub,omitempty"`
	// Seq is the last counter sent: the allocation's and every slot's
	// (rising). SeqOK: the store has taken a write at it; until then a write
	// refused `expired` drops the seed (fix round 4a r3, P5).
	Seq   uint64               `json:"seq"`
	SeqOK bool                 `json:"seqOK,omitempty"`
	Heads map[string]*pageHead `json:"heads,omitempty"` // by slot hex
	Objs  map[string]int64     `json:"objs,omitempty"`  // "slot/name" → unix of the last put
	Slots map[string]bool      `json:"slots,omitempty"` // slots added to the allocation
	Rooms []pageRoomSlot       `json:"rooms,omitempty"`
	// Rollback: the store showed a head below one this device put there
	// (L6). Shown in the settings. It clears once a later session reads
	// back every head at what this device put (the store is healed), or
	// with a new code (fix round 4a r3, P7).
	Rollback bool `json:"rollback,omitempty"`
	// Lost is what a page that lost a fork left on this store (fix round 4a
	// r3, P3): its slots are dropped at the next publish, so nothing of it,
	// an erased post included, stays readable there.
	Lost []pageLostAlloc `json:"lost,omitempty"`
	// Door is, per ring, the head of the door the store last served this
	// device (page_shut.go: where a shut-out has landed).
	Door map[pages.Ring][]byte `json:"door,omitempty"`
}

// pageLostAlloc is a losing page's allocation on a store: its O and the
// rooms this device put there. Its owner slot, doors and pictures' slot
// come from O.
type pageLostAlloc struct {
	O     []byte         `json:"o"`
	Rooms []pageRoomSlot `json:"rooms,omitempty"`
}

func newPageStore(path string) *pageStore {
	ps := &pageStore{Path: path}
	ps.norm()
	return ps
}

func (ps *pageStore) norm() {
	if ps.Heads == nil {
		ps.Heads = map[string]*pageHead{}
	}
	if ps.Objs == nil {
		ps.Objs = map[string]int64{}
	}
	if ps.Slots == nil {
		ps.Slots = map[string]bool{}
	}
}

// reset forgets what the store held: the next publish puts everything.
func (ps *pageStore) reset() {
	ps.Admitted, ps.Rollback = false, false
	ps.Heads, ps.Objs, ps.Slots, ps.Rooms, ps.Door = nil, nil, nil, nil, nil
	ps.norm()
}

// pageSeq is the next counter for a store (fix round 4a, M4): the last
// plus one, seeded once from the five-minute mark (pagestore.ExpiryMark)
// times a thousand. Counters need only rise; the clock to the millisecond
// in every signed request told the store this device's clock offset.
func (s *Service) pageSeq(ps *pageStore) uint64 {
	if ps.Seq == 0 {
		u := s.pageNow().Unix()
		ps.Seq = uint64(u-u%pagestore.ExpiryMark) * 1000
	}
	ps.Seq++
	return ps.Seq
}

// pageSeqDone notes how a store answered a write that carried the counter
// (fix round 4a r3, P5). Taken: the seed stands from now on. Refused
// `expired` before the store ever took one: the seed came from a clock the
// store says is wrong, so it is dropped and the next write seeds again,
// from the clock as it is then. A seed from a date ahead would otherwise
// stand above every sibling's counter for as long as the date was off.
func (ps *pageStore) pageSeqDone(err error) {
	switch {
	case err == nil:
		ps.SeqOK = true
	case !ps.SeqOK && !ps.Admitted && writerCode(err) == pagestore.CodeExpired:
		ps.Seq = 0
	}
}

func writerCode(err error) string {
	var we *pagestore.WriterError
	if errors.As(err, &we) {
		return we.Code
	}
	return ""
}

// PageStoreView is one of the page's stores, for the settings.
type PageStoreView struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	Admitted bool   `json:"admitted"`
	NeedCode bool   `json:"needCode"`
	Removed  bool   `json:"removed"`
	Rollback bool   `json:"rollback"`       // showed a head below one this device put there, not yet read back healed
	Token    bool   `json:"token"`          // the token's way is under way
	Held     string `json:"held,omitempty"` // why it waits: a PageWarning kind
}

// PageStores lists the page's stores.
func (s *Service) PageStores() ([]PageStoreView, error) {
	done, err := s.pageView()
	if err != nil {
		return nil, err
	}
	defer done()
	var out []PageStoreView
	for id, ps := range s.pg.st.stores {
		out = append(out, PageStoreView{ID: id, Path: ps.Path, Admitted: ps.Admitted, NeedCode: ps.NeedCode, Removed: ps.Removed, Rollback: ps.Rollback, Token: ps.Token, Held: ps.Held})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// PageAddStore adds a store by its path, with the code its operator gave,
// and puts the page there. A store the page already uses takes a code too:
// it opens the allocation again after a wipe. With no code, a store
// another device of the account opened is confirmed by renewing under A.
// A CS2 code (a store whose token is on) starts the token's way instead
// (slice 4b): nothing is dialled now; the daily timer takes its steps,
// each only while no contact or sibling names another key for the store,
// and the page goes there once the allocation is open.
func (s *Service) PageAddStore(ctx context.Context, path, code string) error {
	done, err := s.pageReady()
	if err != nil {
		return err
	}
	defer done()
	_, cs2 := pagestore.CodeKeyID(code)
	if cs2 && !s.pageTokenWayOpen() {
		return ErrPageTokenNotYet // fix round 4b, L6
	}
	if err := s.pageEnsure(); err != nil {
		return err
	}
	id, err := pageStoreID(path)
	if err != nil {
		return err
	}
	st := s.pg.st
	if cs2 && !s.pageHasOtherStore(id) {
		return ErrPageTokenAlone // slice 5, N2
	}
	ps := st.stores[id]
	if ps == nil {
		if len(st.stores) >= maxPageStores {
			return fmt.Errorf("a page has at most %d stores", maxPageStores)
		}
		ps = newPageStore(path)
		st.stores[id] = ps
		s.pageAddStores(nil)
		if err := s.pageSave(pageOp(pkStore, id, ps)); err != nil {
			return err
		}
		s.pageTellNotes()
	}
	if cs2 {
		// A CS2 code: the token's way (slice 4b), which opens the
		// allocation days later and puts the page there then.
		return s.pageStartToken(id, code)
	}
	s.pageDoorsFirst(ctx, id)
	err = s.pagePublishTo(ctx, id, ps, false, code)
	_ = s.pageSave(pageOp(pkStore, id, ps))
	return err
}

// pagePublish puts the page on every store it uses. A store not reachable
// now gets it at the next publish or the daily refresh.
func (s *Service) pagePublish(ctx context.Context, refresh bool) error {
	st := s.pg.st
	s.pageDoorsFirst(ctx, "")
	ids := make([]string, 0, len(st.stores))
	for id := range st.stores {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var errs []error
	for _, id := range ids {
		ps := st.stores[id]
		if len(ps.Lost) > 0 && !ps.Removed {
			if err := s.pageDropLost(ctx, ps); err != nil {
				errs = append(errs, fmt.Errorf("store %s: %w", id, err))
			}
			if err := s.pageSave(pageOp(pkStore, id, ps)); err != nil {
				errs = append(errs, err)
			}
		}
		if ps.Removed || ps.NeedCode || ps.Token {
			continue
		}
		// A store written to has its doors read back for the ways' keys
		// (keysReadBack, N2 and L7).
		if err := s.pagePublishTo(ctx, id, ps, refresh, ""); err != nil {
			errs = append(errs, fmt.Errorf("store %s: %w", id, err))
		}
		if err := s.pageSave(pageOp(pkStore, id, ps)); err != nil {
			errs = append(errs, err)
		}
	}
	// Only the sealed chunks of what the page holds now stay on this device:
	// a chunk an edit or an erase replaced goes from the picture table, and
	// its digest from Chunks (fix round 4a, L2).
	if err := s.pagePruneChunks(); err != nil {
		errs = append(errs, err)
	}
	// The rows this publish replaced (the page's own row, each store's,
	// which names every object put there) leave the log and the file now,
	// as an erased post's do: a seized device holds the page as it is, not
	// as it was (§6.4).
	s.store.PageScrub()
	return errors.Join(errs...)
}

// pageDropLost drops, on one store, every slot of the pages that lost a
// fork to this one (fix round 4a r3, P3): the owner slot, both doors, the
// pictures' slot and every room this device put there. A slot the store
// does not hold any more is done; anything else is tried again at the next
// publish. A store that wants a new code for this page still gets these:
// the losing allocation is another one.
func (s *Service) pageDropLost(ctx context.Context, ps *pageStore) error {
	dev, err := s.pageDev(ps.Path)
	if err != nil {
		return err
	}
	var raw pageConn
	s.pageNet(func() { raw, err = dev.OpenWrite(ctx) })
	if err != nil {
		return err
	}
	conn := pageLockedConn{s: s, c: raw}
	defer conn.Close()
	var keep []pageLostAlloc
	var errs []error
	for _, l := range ps.Lost {
		if len(l.O) != pages.KeySize {
			continue
		}
		O := [pages.KeySize]byte(l.O)
		w := &pageWriter{s: s, ps: ps, c: conn, O: O}
		keys := []ed25519.PrivateKey{pages.OwnerSigner(O), pages.BlobSigner(O)}
		for _, ring := range pageRings {
			keys = append(keys, pages.DoorSigner(O, ring))
		}
		for _, r := range l.Rooms {
			if T, err := pages.DecodeRemoved(r.Removed); err == nil {
				keys = append(keys, pages.RoomSigner(O, r.Ring, r.Epoch, T.Hash()))
			}
		}
		var failed error
		for _, k := range keys {
			err := w.counter(func(v uint64) error { return conn.Drop(ctx, k, v) })
			if c := writerCode(err); err != nil && c != pagestore.CodeRefused && c != pagestore.CodeRemoved {
				failed = err // not now: tried again at the next publish
			}
		}
		if failed != nil {
			keep = append(keep, l)
			errs = append(errs, failed)
		}
	}
	ps.Lost = keep
	return errors.Join(errs...)
}

// pagePruneChunks keeps in Chunks, and in the picture table, only the
// sealed older chunks of the page's current content at the record's epoch.
func (s *Service) pagePruneChunks() error {
	st := s.pg.st
	if len(st.self.Chunks) == 0 {
		return nil
	}
	keep := map[string]bool{}
	rr := st.self.Rec.ring(pages.RingPage)
	T := rr.removed()
	S := pages.RingSecret(st.self.Rec.owner(), pages.RingPage, rr.Epoch, T.Hash())
	roomPub := pages.RoomSigner(st.self.Rec.owner(), pages.RingPage, rr.Epoch, T.Hash()).Public().(ed25519.PublicKey)
	if _, older, err := s.pageChunks(pages.RingPage); err == nil {
		for _, c := range older {
			keep[pageChunkKey(S, roomPub, c)] = true
		}
	}
	changed := false
	for k := range st.self.Chunks {
		if !keep[k] {
			delete(st.self.Chunks, k)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	if err := s.pageSave(); err != nil {
		return err
	}
	_, err := s.store.PageBlobsKeep(s.pageBlobNames())
	return err
}

// errPageStale is a head the store already holds at our version: another
// device wrote. The page is read again and merged, then written again.
var errPageStale = errors.New("app: a store holds a newer head")

// errPageAgain is a put that found a slot gone: the slot was added again,
// and what was in it is put again in another round.
var errPageAgain = errors.New("app: a slot was gone; put again")

// pageLockedConn is a write session whose every call lets the page's state
// lock go (pageNet, L11).
type pageLockedConn struct {
	s *Service
	c pageConn
}

func (l pageLockedConn) Open(ctx context.Context, a ed25519.PrivateKey, kind string, cred []byte, v uint64) (err error) {
	l.s.pageNet(func() { err = l.c.Open(ctx, a, kind, cred, v) })
	return
}
func (l pageLockedConn) Renew(ctx context.Context, a ed25519.PrivateKey, v uint64) (err error) {
	l.s.pageNet(func() { err = l.c.Renew(ctx, a, v) })
	return
}
func (l pageLockedConn) AddSlot(ctx context.Context, a, wk ed25519.PrivateKey, v uint64) (err error) {
	l.s.pageNet(func() { err = l.c.AddSlot(ctx, a, wk, v) })
	return
}
func (l pageLockedConn) PutHead(ctx context.Context, wk ed25519.PrivateKey, head []byte, v uint64) (err error) {
	l.s.pageNet(func() { err = l.c.PutHead(ctx, wk, head, v) })
	return
}
func (l pageLockedConn) Put(ctx context.Context, wk ed25519.PrivateKey, obj []byte, v uint64) (err error) {
	l.s.pageNet(func() { err = l.c.Put(ctx, wk, obj, v) })
	return
}
func (l pageLockedConn) Del(ctx context.Context, wk ed25519.PrivateKey, name string, v uint64) (err error) {
	l.s.pageNet(func() { err = l.c.Del(ctx, wk, name, v) })
	return
}
func (l pageLockedConn) Drop(ctx context.Context, wk ed25519.PrivateKey, v uint64) (err error) {
	l.s.pageNet(func() { err = l.c.Drop(ctx, wk, v) })
	return
}
func (l pageLockedConn) GetOwn(ctx context.Context, wk ed25519.PrivateKey, name string, max int64) (b []byte, err error) {
	l.s.pageNet(func() { b, err = l.c.GetOwn(ctx, wk, name, max) })
	return
}
func (l pageLockedConn) Close() (err error) {
	l.s.pageNet(func() { err = l.c.Close() })
	return
}

// pagePublishTo writes the page to one store in one write session: first
// it reads its own heads there and merges what another device wrote (§3.6
// rule 2, §3.9), then it puts what is missing or changed. Callers hold
// both locks; every network call lets the state lock go.
func (s *Service) pagePublishTo(ctx context.Context, id string, ps *pageStore, refresh bool, code string) error {
	node, err := peer.Decode(id)
	if err != nil {
		return err
	}
	dev, err := s.pageDev(ps.Path)
	if err != nil {
		return err
	}
	var raw pageConn
	s.pageNet(func() { raw, err = dev.OpenWrite(ctx) })
	if err != nil {
		return err
	}
	conn := pageLockedConn{s: s, c: raw}
	defer conn.Close()
	w := &pageWriter{s: s, ps: ps, c: conn, O: s.pg.st.self.Rec.owner(), node: []byte(node)}
	w.A = pages.AllocationSigner(w.O, w.node)
	if err := w.admit(ctx, code); err != nil {
		return err
	}
	if refresh {
		if err := w.counter(func(v uint64) error { return conn.Renew(ctx, w.A, v) }); err != nil {
			return w.refusal(err)
		}
	}
	for range 3 {
		if err := w.sync(ctx); err != nil {
			return err
		}
		err = w.put(ctx, refresh)
		if !errors.Is(err, errPageStale) && !errors.Is(err, errPageAgain) {
			break
		}
	}
	if err == nil && !ps.Token && s.pageKeysUnshown() {
		w.keysReadBack(ctx)
	}
	return err
}

// pageKeysUnshown says whether a token's way holds a key not yet shown
// (pageStore.KeyShown).
func (s *Service) pageKeysUnshown() bool {
	for _, ps := range s.pg.st.stores {
		if ps.Token && len(ps.Key) == pages.TokenKeyIDSize && !bytes.Equal(ps.KeyShown, ps.Key) {
			return true
		}
	}
	return false
}

// keysReadBack reads this page's card door back from the store just
// written, a store not under a token's way, and takes each way's key its
// notice names as shown (slice 5, N2; fix round 5, L7): a contact reading
// that store sees the key, and only then may the way spend. The door
// read is the store's, not what this device meant to put.
func (w *pageWriter) keysReadBack(ctx context.Context) {
	s := w.s
	st := s.pg.st
	dw := pages.DoorSigner(w.O, pages.RingCard)
	b, err := w.c.GetOwn(ctx, dw, pagestore.HeadName, maxDoorHead)
	if err != nil {
		return
	}
	d, err := pages.ParseDoor(b, pages.SlotOf(dw.Public().(ed25519.PublicKey)))
	rr := st.self.Rec.ring(pages.RingCard)
	if err != nil || d.Epoch != rr.Epoch {
		return
	}
	claims, err := d.Stores(pages.RingSecret(w.O, pages.RingCard, rr.Epoch, rr.removed().Hash()))
	if err != nil {
		return
	}
	for id, ps := range st.stores {
		if !ps.Token || len(ps.Key) != pages.TokenKeyIDSize || bytes.Equal(ps.KeyShown, ps.Key) {
			continue
		}
		node, err := peer.Decode(id)
		if err != nil {
			continue
		}
		if slices.ContainsFunc(claims, func(c pages.StoreClaim) bool {
			return bytes.Equal(c.Node, []byte(node)) && bytes.Equal(c.Key[:], ps.Key)
		}) {
			ps.KeyShown = bytes.Clone(ps.Key)
			_ = s.pageSave(pageOp(pkStore, id, ps))
		}
	}
}

// pageWriter is one write session's work on one store.
type pageWriter struct {
	s    *Service
	ps   *pageStore
	c    pageConn
	O    [pages.KeySize]byte
	A    ed25519.PrivateKey
	node []byte

	// What this session read, by slot hex: the version of each head found,
	// which the store said it does not hold (missing), and which it would
	// not show now (unknown: a refusal, never taken for a loss, M1).
	read    map[string]uint64
	missing map[string]bool
	unknown map[string]bool
	// What the heads read hold, to put a head only where it differs from
	// what this device would write (L10).
	doors map[pages.Ring]*pages.Door
	owner *pages.OwnerBody
	roomD map[string][]byte
	// again: a put found a slot gone and some of its objects must go again.
	again bool
	// rolled: a head read in this session is below one this device put on
	// this store (a store restored from a backup, N1): every object is put
	// again, and the pictures of erased posts its rooms still name go.
	rolled    bool
	reput     map[string]bool // objects put again in this session
	goneBlobs []string
	// climbs is the extra puts of heads this session made to climb (P2).
	climbs int
}

// noteRead notes the version of a head read in this session. Below what
// this device last put in that slot of this store, the store went back:
// it is flagged (PageStoreView.Rollback) and healed in this session.
func (w *pageWriter) noteRead(sl string, v uint64) {
	w.read[sl] = v
	if h := w.ps.Heads[sl]; h != nil && v < h.Version {
		w.ps.Rollback = true
		w.rolled = true
	}
}

func slotHex(w ed25519.PrivateKey) string {
	sl := pages.SlotOf(w.Public().(ed25519.PublicKey))
	return hex.EncodeToString(sl[:])
}

// admit opens the allocation with a code, or confirms with renew that it
// is open (one opened by another device of the account, under the same A).
func (w *pageWriter) admit(ctx context.Context, code string) error {
	ps, s := w.ps, w.s
	if code != "" {
		err := w.c.Open(ctx, w.A, "code", []byte(code), s.pageSeq(ps))
		ps.pageSeqDone(err)
		if err == nil {
			ps.reset()
			ps.Admitted, ps.NeedCode = true, false
			return nil
		}
		if writerCode(err) == pagestore.CodeRemoved {
			ps.Removed = true
			return ErrPageStoreRemoved
		}
		if writerCode(err) != pagestore.CodeRefused {
			return err
		}
		// Refused: a bad code, or an allocation already open under A (one
		// of the account's devices opened it). Renew tells which.
	}
	if ps.Admitted && code == "" {
		return nil
	}
	if err := w.counter(func(v uint64) error { return w.c.Renew(ctx, w.A, v) }); err != nil {
		if writerCode(err) == pagestore.CodeRefused {
			ps.Admitted, ps.NeedCode = false, true
			return ErrPageNeedsCode
		}
		return w.refusal(err)
	}
	ps.Admitted, ps.NeedCode = true, false
	return nil
}

// pageSeqCeiling is the most a `stale` reply may move a store's counter to
// (fix round 4a r2, N5): the five-minute mark of this device's clock plus a
// day, times 1000. Every device of the account seeds its counter from the
// mark of its own first write and adds one a write, so a sibling linked
// any time before now counts below it (it would take 86.4 million writes
// in a day to pass the margin); a store's number past it is not believed
// (it is the store's word, unsigned). It moves with the clock, not with
// the last value, so a sibling that started a year later is caught up with
// in one reply.
func (s *Service) pageSeqCeiling() uint64 {
	u := s.pageNow().Add(24 * time.Hour).Unix()
	return uint64(u-u%pagestore.ExpiryMark) * 1000
}

// counter runs a write that carries the allocation's or a slot's counter.
// A stale reply says another device of the account counted higher: its
// number (the store's word, unsigned) only moves this device's counter up,
// to pageSeqCeiling at most, never down (so never below the mark it was
// seeded from), and the write is tried once more (2a item 7 allows it for
// counters, never for a head's version).
func (w *pageWriter) counter(f func(v uint64) error) error {
	err := f(w.s.pageSeq(w.ps))
	var we *pagestore.WriterError
	if errors.As(err, &we) && we.Code == pagestore.CodeStale {
		w.ps.Seq = max(w.ps.Seq, min(we.Version, w.s.pageSeqCeiling()))
		err = f(w.s.pageSeq(w.ps))
	}
	w.ps.pageSeqDone(err)
	return err
}

// refusal turns a store's refusal into what this device does about it.
func (w *pageWriter) refusal(err error) error {
	switch writerCode(err) {
	case pagestore.CodeRemoved:
		w.ps.Removed = true
		return ErrPageStoreRemoved
	case pagestore.CodeStale:
		return errPageStale
	}
	return err
}

// errPageAbsent is an own read the store answered "absent": it does not
// hold the object. errPageUnknown is one it refused for any other reason
// (its memory, its budget, a store from before owner reads): nothing is
// learned from it, and above all not that the store lost the page (M1).
var (
	errPageAbsent  = errors.New("app: the store does not hold it")
	errPageUnknown = errors.New("app: the store would not say now")
)

// get reads one of the page's own objects.
func (w *pageWriter) get(ctx context.Context, k ed25519.PrivateKey, name string, max int64) ([]byte, error) {
	b, err := w.c.GetOwn(ctx, k, name, max)
	switch {
	case err == nil:
		return b, nil
	case errors.Is(err, pagestore.ErrAbsent):
		return nil, errPageAbsent
	case errors.Is(err, pagestore.ErrRefused), errors.Is(err, pagestore.ErrTooBig), writerCode(err) != "":
		return nil, errPageUnknown
	}
	return nil, err
}

// head reads a head of one of the page's slots and notes it as read,
// missing or unknown. b is nil unless it was read.
func (w *pageWriter) head(ctx context.Context, k ed25519.PrivateKey, max int64) ([]byte, error) {
	sl := slotHex(k)
	b, err := w.get(ctx, k, pagestore.HeadName, max)
	switch {
	case errors.Is(err, errPageAbsent):
		w.missing[sl] = true
		return nil, nil
	case errors.Is(err, errPageUnknown):
		w.unknown[sl] = true
		return nil, nil
	}
	return b, err
}

// forget is a slot the store no longer holds: it is added again, and every
// object this device put in it goes again. The versions of what this
// device put stay: a head goes at the last one plus one. It says how many
// objects it forgot.
func (w *pageWriter) forget(sl string) int {
	delete(w.ps.Slots, sl)
	n := 0
	for key := range w.ps.Objs {
		if s, _, _ := cutSlash(key); s == sl {
			delete(w.ps.Objs, key)
			n++
		}
	}
	return n
}

var (
	maxOwnerHead = int64(pages.OwnerSizes[len(pages.OwnerSizes)-1])
	maxDoorHead  = int64(pages.DoorSizes[len(pages.DoorSizes)-1])
	maxRoomHead  = int64(pages.RoomSizes[len(pages.RoomSizes)-1])
)

// sync reads this page's own heads on the store and merges what another
// device of the account wrote: the owner slot's contacts and revisions,
// each ring's room at the record's epoch. The doors only raise what this
// device has seen. Nothing read here lowers an epoch: those come from
// Notes alone (§3.6 rule 1, §8 "serves an old owner slot or an old door").
func (w *pageWriter) sync(ctx context.Context) error {
	s := w.s
	st := s.pg.st
	w.read, w.missing, w.unknown = map[string]uint64{}, map[string]bool{}, map[string]bool{}
	w.doors, w.owner, w.roomD = map[pages.Ring]*pages.Door{}, nil, map[string][]byte{}
	w.goneBlobs = nil
	m := newPageMerge(s)

	ow := pages.OwnerSigner(w.O)
	b, err := w.head(ctx, ow, maxOwnerHead)
	if err != nil {
		return err
	}
	if b != nil {
		if o, err := pages.ParseOwner(b, pages.SlotOf(ow.Public().(ed25519.PublicKey))); err == nil {
			w.noteRead(slotHex(ow), o.Version)
			if body, err := o.Open(w.O); err == nil {
				m.owner(body)
				w.owner = body
			}
		}
	}
	for _, ring := range pageRings {
		rr := st.self.Rec.ring(ring)
		T := rr.removed()
		dw := pages.DoorSigner(w.O, ring)
		b, err := w.head(ctx, dw, maxDoorHead)
		if err != nil {
			return err
		}
		if !w.unknown[slotHex(dw)] {
			w.doorServed(ring, pages.SlotOf(dw.Public().(ed25519.PublicKey)), b)
		}
		if b != nil {
			if d, err := pages.ParseDoor(b, pages.SlotOf(dw.Public().(ed25519.PublicKey))); err == nil {
				w.noteRead(slotHex(dw), d.Version)
				w.doors[ring] = d
				if d.Epoch > st.self.Seen[ring] {
					if st.self.Seen == nil {
						st.self.Seen = map[pages.Ring]uint32{}
					}
					st.self.Seen[ring] = d.Epoch
				}
				if d.Epoch == rr.Epoch && d.THead != pages.HeadOf(w.O, ring, rr.Epoch, T.Hash()) {
					s.pageForkSeen(ring, d) // slice 6 heals it; no door is written over it
				}
			}
		}
		rw := pages.RoomSigner(w.O, ring, rr.Epoch, T.Hash())
		rsl := slotHex(rw)
		b, err = w.head(ctx, rw, maxRoomHead)
		if err != nil {
			return err
		}
		if b == nil {
			continue
		}
		r, err := pages.ParseRoom(b, pages.SlotOf(rw.Public().(ed25519.PublicKey)))
		if err != nil || r.Epoch != rr.Epoch {
			continue
		}
		w.noteRead(rsl, r.Version)
		S := pages.RingSecret(w.O, ring, rr.Epoch, T.Hash())
		body, err := r.Open(S)
		if err != nil {
			continue
		}
		chunks := []pages.Chunk{body.First}
		whole := true
		var cat []byte
		for _, name := range body.Older {
			cat = append(cat, name[:]...)
			nameHex := hex.EncodeToString(name[:])
			// A chunk object is named by its hash: one this device holds by
			// that name is the same bytes, and is not read again (fix round
			// 4a r3, P4). Only its presence is asked, with a max of one
			// byte: the store answers its size and sends nothing, and
			// charges nothing, or says absent. A store that lost it gets it
			// again at this publish (fix round 4a r4, Q3).
			obj, held := s.pageHeldChunk(name)
			if held {
				if _, err := w.get(ctx, rw, nameHex, 1); errors.Is(err, errPageAbsent) {
					// The store lost it: put again. The room head is still
					// right, and this device holds the chunk, so the room
					// counts as whole and no head is put for it.
					delete(w.ps.Objs, rsl+"/"+nameHex)
				} else if err != nil && !errors.Is(err, errPageUnknown) {
					return err
				}
			} else {
				var err error
				obj, err = w.get(ctx, rw, nameHex, maxRoomHead)
				if errors.Is(err, errPageAbsent) {
					delete(w.ps.Objs, rsl+"/"+nameHex) // the store lost it: put again
					whole = false
					continue
				}
				if errors.Is(err, errPageUnknown) {
					whole = false
					continue
				}
				if err != nil {
					return err
				}
			}
			c, err := pages.OpenChunk(S, r.WPub, obj, name)
			if err != nil {
				whole = false
				continue
			}
			chunks = append(chunks, c)
			if ring == pages.RingPage {
				// The same content is the same object on every device: a
				// chunk another device sealed is kept, and named, as if this
				// one had sealed it (L10).
				if err := s.pageAdoptChunk(S, r.WPub, c, nameHex, obj); err != nil {
					return err
				}
				if !held {
					w.ps.Objs[rsl+"/"+nameHex] = s.pageNow().Unix()
				}
			}
		}
		if whole {
			js, _ := json.Marshal(body.First)
			w.roomD[rsl] = digest([]byte{byte(ring)}, binary.BigEndian.AppendUint32(nil, rr.Epoch), rr.Removed, js, cat)
		}
		for _, c := range chunks {
			m.chunk(ring, c)
			for _, it := range c.Items {
				if st.gone[it.ID] == nil {
					continue
				}
				for _, md := range it.Media {
					w.goneBlobs = append(w.goneBlobs, md.Blob)
					if md.Pv != nil {
						w.goneBlobs = append(w.goneBlobs, md.Pv.Blob)
					}
				}
			}
		}
	}
	// A store that went back may hold the pictures of posts erased since:
	// they are listed as put, so the deletes below send them (N1).
	if w.rolled {
		bsl := slotHex(pages.BlobSigner(w.O))
		for _, name := range w.goneBlobs {
			w.ps.Objs[bsl+"/"+name] = s.pageNow().Unix()
		}
	}
	// A flagged store that shows every head this device put there at what
	// it put, with nothing refused and nothing missing, has been healed and
	// read back right: the flag clears (fix round 4a r3, P7).
	if w.ps.Rollback && !w.rolled && len(w.read) > 0 && len(w.unknown) == 0 && !w.lostHead() {
		w.ps.Rollback = false
	}
	// A head this device put that the store says it does not hold: that
	// slot is gone, and the store may have lost the pictures' slot too,
	// which has no head: one picture is read to tell.
	lost := false
	for sl := range w.missing {
		if w.ps.Heads[sl] != nil {
			w.forget(sl)
			lost = true
		}
	}
	if lost {
		if err := w.checkBlobs(ctx); err != nil {
			return err
		}
	}
	return m.apply(ctx, w)
}

// lostHead says a head this device put is missing on the store.
func (w *pageWriter) lostHead() bool {
	for sl := range w.missing {
		if w.ps.Heads[sl] != nil {
			return true
		}
	}
	return false
}

// checkBlobs reads one picture this device put, to learn whether the
// store still holds the pictures' slot.
func (w *pageWriter) checkBlobs(ctx context.Context) error {
	bw := pages.BlobSigner(w.O)
	bsl := slotHex(bw)
	var names []string
	for key := range w.ps.Objs {
		if sl, name, _ := cutSlash(key); sl == bsl {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	sort.Strings(names)
	_, err := w.get(ctx, bw, names[0], pages.MaxObject)
	switch {
	case errors.Is(err, errPageAbsent):
		w.forget(bsl)
		return nil
	case errors.Is(err, errPageUnknown):
		return nil
	}
	return err
}

// pageItemHash is what an owner slot's item carries of a post (M2): the
// first bytes of a digest of the post as a room holds it.
func pageItemHash(it pages.Item) []byte {
	js, _ := json.Marshal(it)
	return digest([]byte("concord page item v1"), js)[:pages.OwnerHashSize]
}

// pageCardHash is the same for the card.
func pageCardHash(c *pages.Card) []byte {
	js, _ := json.Marshal(c)
	return digest([]byte("concord page card v1"), js)[:pages.OwnerHashSize]
}

// pageMerge gathers what a sync read, then applies it in one transaction
// (§11.2: one transaction per applied reply).
type pageMerge struct {
	s        *Service
	revs     map[string]pages.OwnerItem
	cardRev  int64
	cardHash []byte
	card     *pages.Card
	posts    map[string]*pagePost
	contacts []pages.OwnerContact
	// ceiling is the highest revision merged (N6, r3 P1): pageRevCeiling.
	// refused counts what was above it.
	ceiling int64
	refused int64
}

// pageRevCeiling is the highest revision merged (fix round 4a r3, P1): half
// the range, where no honest clock is. A revision above it is refused, so
// no holder of O can push the hybrid clock to the top of the range, where
// the next revision wraps below zero (N6); below it every sibling's
// revision is merged, whatever its clock said, so one act made with the
// date ahead does not split the account's devices (F1). A post's time in a
// room is held to it in seconds (At * 1000 cannot wrap either).
const pageRevCeiling = int64(1) << 62

// pageRevMerge is the highest revision the hybrid clock follows (fix round
// 4a r4, Q1): a quarter of the range, half the ceiling. A revision between
// it and pageRevCeiling is still merged, but neither pageSaw nor pageRev
// lifts the clock past it, so one revision written at the ceiling by a
// holder of O cannot carry every device's next act above the ceiling,
// where each sibling would refuse it. The clock stays 2^61 acts below the
// refusal line. The cost: an edit of an item written above this line
// loses to that item (an erase still wins, erases are final).
const pageRevMerge = int64(1) << 61

func newPageMerge(s *Service) *pageMerge {
	return &pageMerge{s: s, revs: map[string]pages.OwnerItem{}, posts: map[string]*pagePost{},
		ceiling: pageRevCeiling}
}

func (m *pageMerge) owner(b *pages.OwnerBody) {
	for _, it := range b.Items {
		if it.Rev > m.ceiling {
			m.refused++
			continue
		}
		m.revs[it.ID] = it
	}
	if b.Card > m.ceiling {
		m.refused++
	} else {
		m.cardRev, m.cardHash = b.Card, b.CardHash
	}
	for _, c := range b.Contacts {
		if c.Rev > m.ceiling {
			m.refused++
			continue
		}
		m.contacts = append(m.contacts, c)
	}
}

func (m *pageMerge) chunk(ring pages.Ring, c pages.Chunk) {
	if ring == pages.RingCard {
		if c.Card != nil {
			m.card = c.Card
		}
		return
	}
	now := m.s.pageNow().Unix()
	for _, it := range c.Items {
		if it.Exp != 0 && it.Exp <= now {
			continue // past its life: every device drops it, none brings it back
		}
		if it.At > m.ceiling/1000 {
			m.refused++ // its time is its revision until it is listed (N6)
			continue
		}
		rev := it.At * 1000 // a post the owner slot does not list yet
		if r, ok := m.revs[it.ID]; ok {
			if r.Gone {
				continue
			}
			if bytes.Equal(r.Hash, pageItemHash(it)) {
				rev = r.Rev
			} else {
				// Content the revision is not of (M2): older than it.
				rev = min(rev, r.Rev-1)
			}
		}
		m.posts[it.ID] = &pagePost{Item: it, Rev: rev}
	}
}

// pagePostNewer says p wins over cur: the later revision, and at one
// revision the higher content hash, so every device picks the same.
func pagePostNewer(p, cur *pagePost) bool {
	if p.Rev != cur.Rev {
		return p.Rev > cur.Rev
	}
	return bytes.Compare(pageItemHash(p.Item), pageItemHash(cur.Item)) > 0
}

// pageContactNewer is the same for contacts.
func pageContactNewer(c, cur pages.OwnerContact) bool {
	if c.Rev != cur.Rev {
		return c.Rev > cur.Rev
	}
	a, _ := json.Marshal(c)
	b, _ := json.Marshal(cur)
	return bytes.Compare(a, b) > 0
}

// apply folds what was read into this device's page: an erase is final (a
// post whose id is erased is dropped, whatever its revision, and never
// taken again, H2); per post and per contact the later revision wins; the
// card follows its revision. Every revision merged raises the hybrid
// clock.
func (m *pageMerge) apply(ctx context.Context, w *pageWriter) error {
	s := m.s
	st := s.pg.st
	st.self.RefusedRevs += m.refused
	for _, r := range m.revs {
		s.pageSaw(r.Rev)
	}
	for _, c := range m.contacts {
		s.pageSaw(c.Rev)
	}
	s.pageSaw(m.cardRev)
	var ops []pageOpT
	var erased bool
	for id, r := range m.revs {
		if !r.Gone {
			continue
		}
		// Every erase read is learned, however old (fix round 4a r3,
		// residual a): a device back after months erases what was erased
		// while it was away.
		var exp int64
		if p := st.posts[id]; p != nil {
			exp = p.Item.Exp
		} else if g := st.gone[id]; g != nil {
			exp = g.Exp
		}
		if st.posts[id] != nil {
			ops = append(ops, pageDel(pkPost, id))
			delete(st.posts, id)
			erased = true
		}
		if rev := pageGoneDay(r.Rev); st.gone[id] == nil || st.gone[id].Rev < rev {
			ng := &pageGone{Rev: rev, At: rev / 1000, Exp: exp}
			st.gone[id] = ng
			ops = append(ops, pageOp(pkGone, id, ng))
		}
	}
	ids := make([]string, 0, len(m.posts))
	for id := range m.posts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var added []string
	for _, id := range ids {
		p := m.posts[id]
		if st.gone[id] != nil {
			continue // an erase is final
		}
		cur := st.posts[id]
		if cur != nil && !pagePostNewer(p, cur) {
			continue
		}
		if cur == nil && len(st.posts) >= pages.MaxPosts {
			continue // a page holds no more (L4)
		}
		// The pictures come with it: they are this page's, and this device
		// may be the one that puts them back on a wiped store.
		for _, md := range p.Item.Media {
			for _, mm := range []*pages.Media{&md, md.Pv} {
				if mm == nil {
					continue
				}
				if _, ok, _ := s.store.PageBlobGet(mm.Blob); ok {
					continue
				}
				b, err := w.get(ctx, pages.BlobSigner(w.O), mm.Blob, pages.MaxObject)
				if errors.Is(err, errPageAbsent) || errors.Is(err, errPageUnknown) {
					continue
				}
				if err != nil {
					return err
				}
				if err := s.store.PageBlobPut(mm.Blob, b); err != nil {
					return err
				}
			}
		}
		st.posts[id] = p
		if cur == nil {
			added = append(added, id)
		}
		ops = append(ops, pageOp(pkPost, id, p))
	}
	// Past what a room holds, the posts just taken go again, oldest first
	// (L4).
	sort.Slice(added, func(i, j int) bool { return st.posts[added[i]].Item.At < st.posts[added[j]].Item.At })
	for len(added) > 0 {
		if _, _, err := s.pageChunks(pages.RingPage); err == nil {
			break
		}
		delete(st.posts, added[0])
		ops = append(ops, pageDel(pkPost, added[0]))
		added = added[1:]
	}
	for _, c := range m.contacts {
		if cur, ok := st.contacts[c.ID]; !ok || pageContactNewer(c, cur) {
			if !ok && len(st.contacts) >= pages.MaxOwnerContacts {
				continue
			}
			st.contacts[c.ID] = c
			ops = append(ops, pageOp(pkContact, c.ID, c))
		}
	}
	if m.card != nil {
		rev := int64(0) // a card the revision is not of counts as older (M2)
		if bytes.Equal(m.cardHash, pageCardHash(m.card)) {
			rev = m.cardRev
		}
		cur := st.self.Card
		if rev > st.self.CardRev || (rev == st.self.CardRev && rev > 0 && cur != nil && bytes.Compare(pageCardHash(m.card), pageCardHash(cur)) > 0) {
			st.self.Card, st.self.CardRev = m.card, rev
		}
	}
	if err := s.pageSave(ops...); err != nil {
		return err
	}
	if erased {
		return s.pageKeepBlobs()
	}
	return nil
}

func digest(parts ...[]byte) []byte {
	h := sha256.New()
	for _, p := range parts {
		h.Write(binary.BigEndian.AppendUint32(nil, uint32(len(p))))
		h.Write(p)
	}
	return h.Sum(nil)
}

// headVersion is the version to put a head at (fix round 4a r2, N1). The
// store takes a head only at its stored version plus one (slice 2a), so a
// head read in this session goes at that version plus one, whatever this
// device put there before (a store below it is flagged, noteRead). With no
// head read (missing, or a refusal), at the last version this device put
// in that slot of this store plus one; in a slot it never put a head in,
// above floor. Never the number in a `stale` reply (2a item 7). Versions
// are kept per store and per slot.
func (w *pageWriter) headVersion(sl string, floor uint64) uint64 {
	if r, ok := w.read[sl]; ok {
		return r + 1
	}
	st := w.s.pg.st
	floor = max(floor, st.self.headHigh(sl, st.stores))
	if h := w.ps.Heads[sl]; h != nil {
		// A head the store lost from a slot it keeps: the store keeps the
		// slot's version (slice 2a), so it goes at the last put + 1 and
		// climbs from there (putHead).
		return h.Version + 1
	}
	// A slot this device never put a head in on this store, or one opened
	// again after a wipe: above every version it put anywhere (r3, P2:
	// rooms after a wipe too).
	return floor + 1
}

// due says whether a head must be put: missing on the store; read and not
// what this device would write; not read and changed since this device
// last put it; or, at the refresh, put more than a week ago. A head read
// that holds what this device would write is taken as its own, whoever
// wrote it, so two idle devices do not rewrite each other's heads (L10).
func (w *pageWriter) due(sl string, d []byte, same, refresh bool) bool {
	now := w.s.pageNow().Unix()
	if w.missing[sl] {
		return true
	}
	h := w.ps.Heads[sl]
	if v, ok := w.read[sl]; ok {
		if !same {
			return true
		}
		st := w.s.pg.st
		if v < st.self.headHigh(sl, st.stores) {
			return true // a climb to finish (P2)
		}
		if h == nil || h.Version != v || !bytes.Equal(h.Digest, d) {
			put := now
			if h != nil && h.Version == v {
				put = h.PutAt
			}
			h = &pageHead{Version: v, Digest: d, PutAt: put}
			w.ps.Heads[sl] = h
		}
		return refresh && now-h.PutAt >= int64(pageStale/time.Second)
	}
	if h == nil || !bytes.Equal(h.Digest, d) {
		return true
	}
	return refresh && now-h.PutAt >= int64(pageStale/time.Second)
}

// slot makes sure a slot is in the allocation. A refusal here means the
// allocation is gone (a wiped store, or one past its 35 days): the page
// waits for a new code.
func (w *pageWriter) slot(ctx context.Context, k ed25519.PrivateKey) error {
	sl := slotHex(k)
	if w.ps.Slots[sl] {
		return nil
	}
	if err := w.counter(func(v uint64) error { return w.c.AddSlot(ctx, w.A, k, v) }); err != nil {
		if writerCode(err) == pagestore.CodeRefused {
			w.ps.reset()
			w.ps.NeedCode = true
			return ErrPageNeedsCode
		}
		return w.refusal(err)
	}
	w.ps.Slots[sl] = true
	return nil
}

// retry runs a write once, and again after re-adding its slot if the store
// refused it as if the slot were not there. Then the objects this device
// put in that slot go again (M1: re-put only after a put refused for a
// missing slot).
func (w *pageWriter) retry(ctx context.Context, k ed25519.PrivateKey, f func() error) error {
	if err := w.slot(ctx, k); err != nil {
		return err
	}
	err := f()
	if writerCode(err) == pagestore.CodeRefused {
		if w.forget(slotHex(k)) > 0 {
			w.again = true
		}
		if err := w.slot(ctx, k); err != nil {
			return err
		}
		err = f()
	}
	if err != nil {
		return w.refusal(err)
	}
	return nil
}

// pageClimbMax is how many extra puts of a head one write session may make
// to climb (fix round 4a r3, P2); what is left goes on at the next.
const pageClimbMax = 16

// putHead puts a head at v, the store's version plus one. Where v is below
// the highest version this device has put in that slot on any store, the
// head is put again at each next version until it is not (the climb, fix
// round 4a r3, P2): one version line across stores, so a reader that saw
// the head on one store takes it from another, and from a store that went
// back once it is healed (slice 1's rule: a version below the last
// accepted is stale). build makes the same head at another version. At
// most pageClimbMax extra puts a session; due() picks the climb up at the
// next. It says the version the head is at.
func (w *pageWriter) putHead(ctx context.Context, k ed25519.PrivateKey, head []byte, v uint64, d []byte, build func(uint64) ([]byte, error)) (uint64, error) {
	sl := slotHex(k)
	st := w.s.pg.st
	high := st.self.headHigh(sl, st.stores)
	for {
		if err := w.retry(ctx, k, func() error { return w.c.PutHead(ctx, k, head, v) }); err != nil {
			return v, err
		}
		w.ps.Heads[sl] = &pageHead{Version: v, Digest: d, PutAt: w.s.pageNow().Unix()}
		st.self.setHeadHigh(sl, v)
		if v >= high || w.climbs >= pageClimbMax {
			return v, nil
		}
		next, err := build(v + 1)
		if err != nil {
			return v, nil // the head is put; the climb goes on at the next session
		}
		w.climbs++
		v, head = v+1, next
	}
}

func (w *pageWriter) putObj(ctx context.Context, k ed25519.PrivateKey, obj []byte, refresh bool) error {
	key := slotHex(k) + "/" + pagestore.ObjectName(obj)
	if at, ok := w.ps.Objs[key]; ok && (!w.rolled || w.reput[key]) && !(refresh && w.s.pageNow().Unix()-at >= int64(pageStale/time.Second)) {
		return nil
	}
	if err := w.retry(ctx, k, func() error { return w.counter(func(v uint64) error { return w.c.Put(ctx, k, obj, v) }) }); err != nil {
		return err
	}
	w.ps.Objs[key] = w.s.pageNow().Unix()
	if w.rolled {
		if w.reput == nil {
			w.reput = map[string]bool{}
		}
		w.reput[key] = true
	}
	return nil
}

// doorSame says the door read holds what this device would write: the
// epoch, the removed set, the members, the expiry, no notes, and the same
// notice, the page's stores (L10; slice 4b).
func (w *pageWriter) doorSame(ring pages.Ring, e uint32, T pages.Removed, mHash [32]byte, expiry uint32, notice []byte) bool {
	d := w.doors[ring]
	if d == nil || d.Epoch != e || d.Expiry != expiry || d.Notes != nil {
		return false
	}
	if d.THead != pages.HeadOf(w.O, ring, e, T.Hash()) || d.MHead != pages.MembersHeadOf(w.O, ring, e, T.Hash(), d.Version, mHash) {
		return false
	}
	got, err := d.Notice(pages.RingSecret(w.O, ring, e, T.Hash()))
	return err == nil && bytes.Equal(got, notice)
}

// put writes what the store lacks: pictures, each ring's older chunks and
// room, each ring's door, the owner slot; then deletes what no kept post
// names and drops rooms of epochs past. A head that fails to build is
// told, and the deletes still run.
func (w *pageWriter) put(ctx context.Context, refresh bool) error {
	s := w.s
	st := s.pg.st
	now := s.pageNow()
	w.again = false
	bw := pages.BlobSigner(w.O)
	wanted := map[string]bool{}
	for _, name := range s.pageBlobNames() {
		blob, ok, err := s.store.PageBlobGet(name)
		if err != nil || !ok {
			continue
		}
		if !isPicture(name, st) {
			continue // a sealed chunk: put below, in its room's slot
		}
		wanted[slotHex(bw)+"/"+name] = true
		if err := w.putObj(ctx, bw, blob, refresh); err != nil {
			return err
		}
	}
	var errs []error
	doorsAt := map[pages.Ring]bool{}
	written := map[pages.Ring]bool{} // rings whose room holds this device's content
	for _, ring := range pageRings {
		rr := st.self.Rec.ring(ring)
		if st.self.Seen[ring] > rr.Epoch || s.pageForkNow(ring, rr.Epoch) {
			errs = append(errs, ErrPageBehind)
			continue
		}
		T := rr.removed()
		rw := pages.RoomSigner(w.O, ring, rr.Epoch, T.Hash())
		S := pages.RingSecret(w.O, ring, rr.Epoch, T.Hash())
		first, older, err := s.pageChunks(ring)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var names [][32]byte
		var objs [][]byte
		for _, c := range older {
			obj, name, err := s.pageChunkObject(S, rw.Public().(ed25519.PublicKey), c)
			if err != nil {
				return err
			}
			names, objs = append(names, name), append(objs, obj)
		}
		for i, obj := range objs {
			wanted[slotHex(rw)+"/"+hex.EncodeToString(names[i][:])] = true
			if err := w.putObj(ctx, rw, obj, refresh); err != nil {
				return err
			}
		}
		js, _ := json.Marshal(first)
		var cat []byte
		for _, n := range names {
			cat = append(cat, n[:]...)
		}
		d := digest([]byte{byte(ring)}, binary.BigEndian.AppendUint32(nil, rr.Epoch), rr.Removed, js, cat)
		sl := slotHex(rw)
		if w.due(sl, d, bytes.Equal(w.roomD[sl], d), refresh) {
			build := func(v uint64) ([]byte, error) {
				return pages.BuildRoom(pages.RoomInput{Owner: w.O, Ring: ring, Epoch: rr.Epoch, Removed: T, Version: v,
					Expiry: uint32(pagestore.RoundExpiry(now.Add(pageRoomLife).Unix())), First: first, Older: names})
			}
			v := w.headVersion(sl, 0)
			head, err := build(v)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if _, err := w.putHead(ctx, rw, head, v, d, build); err != nil {
				return err
			}
			w.ps.addRoom(ring, rr.Epoch, rr.Removed)
		}
		written[ring] = true
		// The door: one row for every member, every replaced pair key from
		// the record refused (§3.8). On ErrReplacedKey nothing is written
		// for the ring's door until the contact table has the new key.
		dw := pages.DoorSigner(w.O, ring)
		members := s.pageMembers()
		mHash := pages.MembersHash(members)
		expiry := uint32(rr.Start + pageDoorDays*86400)
		notice := s.pageNotice()
		dd := digest([]byte{byte(ring)}, binary.BigEndian.AppendUint32(nil, rr.Epoch), rr.Removed, mHash[:], binary.BigEndian.AppendUint32(nil, expiry), notice)
		dsl := slotHex(dw)
		if !w.due(dsl, dd, w.doorSame(ring, rr.Epoch, T, mHash, expiry, notice), refresh) {
			doorsAt[ring] = true
			continue
		}
		build := func(v uint64) ([]byte, error) {
			return pages.BuildDoor(pages.DoorInput{Owner: w.O, Ring: ring, Epoch: rr.Epoch, Removed: T, Members: members,
				Version: v, Expiry: expiry, Notice: notice, Replaced: rr.replaced()})
		}
		v := w.headVersion(dsl, st.self.doorHigh(ring))
		door, err := build(v)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		v, err = w.putHead(ctx, dw, door, v, dd, build)
		if err != nil {
			return err
		}
		st.self.setDoorHigh(ring, v)
		if st.self.DoorAt == nil {
			st.self.DoorAt = map[pages.Ring]uint32{}
		}
		st.self.DoorAt[ring] = rr.Epoch
		doorsAt[ring] = true
		w.doorPut(ring, pages.SlotOf(dw.Public().(ed25519.PublicKey)), pages.HeadOf(w.O, ring, rr.Epoch, T.Hash()),
			func() ([]byte, error) { return w.get(ctx, dw, pagestore.HeadName, maxDoorHead) })
	}

	// The owner slot: never a revision for content this session could not
	// write to its room (M2).
	ow := pages.OwnerSigner(w.O)
	body := s.pageOwnerBody(written, w.owner)
	bjs, _ := json.Marshal(body)
	od := digest(bjs)
	osl := slotHex(ow)
	same := false
	if w.owner != nil {
		rjs, _ := json.Marshal(w.owner)
		same = bytes.Equal(rjs, bjs)
	}
	// A ring this session did not write lists the revisions read from the
	// store; with the owner slot not read now, there are none to list, and
	// the slot is left as it is rather than written without them.
	blind := w.unknown[osl] && (!written[pages.RingCard] || !written[pages.RingPage])
	if !blind && w.due(osl, od, same, refresh) {
		build := func(v uint64) ([]byte, error) {
			return pages.BuildOwner(pages.OwnerInput{Owner: w.O, Version: v, Expiry: uint32(pagestore.RoundExpiry(now.Add(pageRoomLife).Unix())), Body: body})
		}
		v := w.headVersion(osl, 0)
		head, err := build(v)
		if err != nil {
			errs = append(errs, err) // the deletes below still run
		} else if _, err := w.putHead(ctx, ow, head, v, od, build); err != nil {
			return err
		}
	}

	// What no kept post names leaves the store (§6.3), and rooms of past
	// epochs go once the door of the current one is there.
	for key := range w.ps.Objs {
		if wanted[key] {
			continue
		}
		sl, name, _ := cutSlash(key)
		if !w.keyed(sl, written) {
			continue // a room this session did not write: its objects stay
		}
		k := w.keyFor(sl)
		if k == nil {
			delete(w.ps.Objs, key)
			continue
		}
		err := w.counter(func(v uint64) error { return w.c.Del(ctx, k, name, v) })
		if err != nil && writerCode(err) != pagestore.CodeRefused {
			return w.refusal(err)
		}
		delete(w.ps.Objs, key)
	}
	var keep []pageRoomSlot
	for _, r := range w.ps.Rooms {
		rr := st.self.Rec.ring(r.Ring)
		if (r.Epoch == rr.Epoch && bytes.Equal(r.Removed, rr.Removed)) || !doorsAt[r.Ring] {
			keep = append(keep, r)
			continue
		}
		T, err := pages.DecodeRemoved(r.Removed)
		if err != nil {
			continue
		}
		k := pages.RoomSigner(w.O, r.Ring, r.Epoch, T.Hash())
		if err := w.counter(func(v uint64) error { return w.c.Drop(ctx, k, v) }); err != nil && writerCode(err) != pagestore.CodeRefused {
			return w.refusal(err)
		}
		sl := slotHex(k)
		delete(w.ps.Heads, sl)
		delete(w.ps.Slots, sl)
		delete(st.self.HeadHigh, sl) // a past epoch's room is never put again
		for key := range w.ps.Objs {
			if s, _, _ := cutSlash(key); s == sl {
				delete(w.ps.Objs, key)
			}
		}
	}
	w.ps.Rooms = keep
	if err := s.pageSave(); err != nil {
		return err
	}
	if w.again {
		return errPageAgain
	}
	return errors.Join(errs...)
}

// isPicture says a name in the picture table is a picture or a preview,
// not a sealed chunk.
func isPicture(name string, st *pageLocal) bool {
	for _, n := range st.self.Chunks {
		if n == name {
			return false
		}
	}
	return true
}

// keyed says whether this session may delete the objects of a slot: the
// pictures' slot, and the room of a ring it wrote (a ring it is behind on
// keeps its room as it is).
func (w *pageWriter) keyed(sl string, written map[pages.Ring]bool) bool {
	if sl == slotHex(pages.BlobSigner(w.O)) {
		return true
	}
	st := w.s.pg.st
	for _, ring := range pageRings {
		rr := st.self.Rec.ring(ring)
		if slotHex(pages.RoomSigner(w.O, ring, rr.Epoch, rr.removed().Hash())) == sl {
			return written[ring]
		}
	}
	return true // a past epoch's room
}

func cutSlash(k string) (string, string, bool) {
	i := bytes.IndexByte([]byte(k), '/')
	if i < 0 {
		return k, "", false
	}
	return k[:i], k[i+1:], true
}

// keyFor is the signing key of one of the page's slots on this store.
func (w *pageWriter) keyFor(sl string) ed25519.PrivateKey {
	if k := pages.BlobSigner(w.O); slotHex(k) == sl {
		return k
	}
	st := w.s.pg.st
	for _, ring := range pageRings {
		rr := st.self.Rec.ring(ring)
		if k := pages.RoomSigner(w.O, ring, rr.Epoch, rr.removed().Hash()); slotHex(k) == sl {
			return k
		}
	}
	for _, r := range w.ps.Rooms {
		T, err := pages.DecodeRemoved(r.Removed)
		if err != nil {
			continue
		}
		if k := pages.RoomSigner(w.O, r.Ring, r.Epoch, T.Hash()); slotHex(k) == sl {
			return k
		}
	}
	return nil
}

func (ps *pageStore) addRoom(ring pages.Ring, e uint32, T []byte) {
	for _, r := range ps.Rooms {
		if r.Ring == ring && r.Epoch == e && bytes.Equal(r.Removed, T) {
			return
		}
	}
	ps.Rooms = append(ps.Rooms, pageRoomSlot{Ring: ring, Epoch: e, Removed: bytes.Clone(T)})
}

// headHigh is the highest version this device has put in a slot on any
// store (fix round 4a r3, P2): HeadHigh, which a new code does not reset,
// and what the stores' rows hold (rows from before r3 carry it there).
func (p *pageSelf) headHigh(sl string, stores map[string]*pageStore) uint64 {
	v := p.HeadHigh[sl]
	for _, ps := range stores {
		if h := ps.Heads[sl]; h != nil {
			v = max(v, h.Version)
		}
	}
	return v
}

func (p *pageSelf) setHeadHigh(sl string, v uint64) {
	if p.HeadHigh == nil {
		p.HeadHigh = map[string]uint64{}
	}
	if v > p.HeadHigh[sl] {
		p.HeadHigh[sl] = v
	}
}

// doorHigh is the highest door version this device put for a ring, on any
// store: a door put where the slot has no head starts above it, so a
// reader who saw it on one store is not shown a lower one on another.
func (p *pageSelf) doorHigh(ring pages.Ring) uint64 {
	return p.DoorHigh[ring]
}

func (p *pageSelf) setDoorHigh(ring pages.Ring, v uint64) {
	if p.DoorHigh == nil {
		p.DoorHigh = map[pages.Ring]uint64{}
	}
	if v > p.DoorHigh[ring] {
		p.DoorHigh[ring] = v
	}
}

// pageOwnerBody is the owner slot's content: the contact table, the card's
// revision and every post's, erased ones included. For a ring this session
// did not write (behind it), the revisions are the ones read from the
// store, not this device's: a revision goes out only with the content it
// is of (M2). An erased id is never listed as a post (H2). Past
// MaxOwnerItems or past what the slot's largest head holds, the erases of
// expired posts go first, then the oldest (L4, r3 residual a).
func (s *Service) pageOwnerBody(written map[pages.Ring]bool, read *pages.OwnerBody) pages.OwnerBody {
	st := s.pg.st
	var b pages.OwnerBody
	switch {
	case written[pages.RingCard]:
		b.Card = st.self.CardRev
		if st.self.Card != nil && b.Card > 0 {
			b.CardHash = pageCardHash(st.self.Card)
		}
	case read != nil:
		b.Card, b.CardHash = read.Card, read.CardHash
	}
	for _, c := range st.contacts {
		b.Contacts = append(b.Contacts, c)
	}
	sort.Slice(b.Contacts, func(i, j int) bool { return b.Contacts[i].ID < b.Contacts[j].ID })
	if len(b.Contacts) > pages.MaxOwnerContacts {
		b.Contacts = b.Contacts[:pages.MaxOwnerContacts]
	}
	readItems := map[string]pages.OwnerItem{}
	if read != nil {
		for _, it := range read.Items {
			readItems[it.ID] = it
		}
	}
	for id, p := range st.posts {
		if st.gone[id] != nil {
			continue
		}
		if written[pages.RingPage] {
			b.Items = append(b.Items, pages.OwnerItem{ID: id, Rev: p.Rev, Hash: pageItemHash(p.Item)})
		} else if r, ok := readItems[id]; ok && !r.Gone {
			b.Items = append(b.Items, r)
		}
	}
	var gone []pages.OwnerItem
	now := s.pageNow().Unix()
	for id, g := range st.gone {
		gone = append(gone, pages.OwnerItem{ID: id, Rev: g.Rev, Gone: true})
	}
	// Past the slot's room the erases of posts that would have expired by
	// now go first, then the oldest (fix round 4a r3, residual a).
	sort.Slice(gone, func(i, j int) bool {
		if ei, ej := st.gone[gone[i].ID].expired(now), st.gone[gone[j].ID].expired(now); ei != ej {
			return ej
		}
		if gone[i].Rev != gone[j].Rev {
			return gone[i].Rev > gone[j].Rev
		}
		return gone[i].ID < gone[j].ID
	})
	if room := pages.MaxOwnerItems - len(b.Items); len(gone) > room {
		gone = gone[:max(room, 0)]
	}
	// Past the largest head, the oldest erases go.
	js, _ := json.Marshal(b)
	size := len(js)
	for _, g := range gone {
		gj, _ := json.Marshal(g)
		size += len(gj) + 1
	}
	for len(gone) > 0 && size > pages.MaxOwnerBody {
		gj, _ := json.Marshal(gone[len(gone)-1])
		size -= len(gj) + 1
		gone = gone[:len(gone)-1]
	}
	b.Items = append(b.Items, gone...)
	sort.Slice(b.Items, func(i, j int) bool { return b.Items[i].ID < b.Items[j].ID })
	return b
}

// Room chunk bounds: the first chunk shares the room head with up to 31
// hashes of older chunks; an older chunk is alone in its object.
const (
	pageFirstMax = 64<<10 - (32 + 4 + 8 + 4 + 24 + 16 + 64) - 4 - 1 - 32*(pages.MaxChunks-1)
	pageOlderMax = 64<<10 - (24 + 16) - 4
)

// pageChunks is a ring's content: the card, or the posts packed from the
// oldest, so a new post changes only the first chunk until it fills.
func (s *Service) pageChunks(ring pages.Ring) (pages.Chunk, []pages.Chunk, error) {
	if ring == pages.RingCard {
		c := s.pg.st.self.Card
		if c == nil {
			c = &pages.Card{}
		}
		return pages.Chunk{Card: c}, nil, nil
	}
	live := s.pageLive() // newest first
	var groups [][]pages.Item
	var cur []pages.Item
	for i := len(live) - 1; i >= 0; i-- {
		next := append(append([]pages.Item(nil), cur...), live[i].Item)
		js, _ := json.Marshal(pages.Chunk{Items: next})
		if len(js) > pageFirstMax && len(cur) > 0 {
			groups = append(groups, cur)
			cur = []pages.Item{live[i].Item}
			continue
		}
		cur = next
	}
	if len(cur) > 0 || len(groups) == 0 {
		groups = append(groups, cur)
	}
	if len(groups) > pages.MaxChunks {
		return pages.Chunk{}, nil, pages.ErrTooMany
	}
	order := func(its []pages.Item) []pages.Item { // newest first inside a chunk
		out := append([]pages.Item(nil), its...)
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
		return out
	}
	first := pages.Chunk{Items: order(groups[len(groups)-1])}
	var older []pages.Chunk
	for i := len(groups) - 2; i >= 0; i-- { // newest first
		older = append(older, pages.Chunk{Items: order(groups[i])})
	}
	return first, older, nil
}

// pageChunkObject seals an older chunk once and keeps the object, so the
// same chunk is the same object at every publish and on every store.
func (s *Service) pageChunkObject(S [pages.KeySize]byte, roomPub ed25519.PublicKey, c pages.Chunk) ([]byte, [32]byte, error) {
	key := pageChunkKey(S, roomPub, c)
	st := s.pg.st
	if name, ok := st.self.Chunks[key]; ok {
		if obj, ok, err := s.store.PageBlobGet(name); err == nil && ok {
			return obj, sha256.Sum256(obj), nil
		}
	}
	obj, name, err := pages.SealChunk(S, roomPub, c)
	if err != nil {
		return nil, name, err
	}
	if err := s.store.PageBlobPut(hex.EncodeToString(name[:]), obj); err != nil {
		return nil, name, err
	}
	if st.self.Chunks == nil {
		st.self.Chunks = map[string]string{}
	}
	st.self.Chunks[key] = hex.EncodeToString(name[:])
	return obj, name, nil
}

// pageChunkKey names an older chunk by what it is sealed from.
func pageChunkKey(S [pages.KeySize]byte, roomPub ed25519.PublicKey, c pages.Chunk) string {
	js, _ := json.Marshal(c)
	return hex.EncodeToString(digest(S[:], roomPub, js))
}

// pageHeldChunk is a sealed chunk object this device holds under its name
// (the SHA-256 of its bytes), checked against the name.
func (s *Service) pageHeldChunk(name [32]byte) ([]byte, bool) {
	obj, ok, err := s.store.PageBlobGet(hex.EncodeToString(name[:]))
	if err != nil || !ok || sha256.Sum256(obj) != name {
		return nil, false
	}
	return obj, true
}

// pageAdoptChunk keeps a chunk object read from the store as the one this
// device seals that chunk to, so both devices name it alike (L10).
func (s *Service) pageAdoptChunk(S [pages.KeySize]byte, roomPub ed25519.PublicKey, c pages.Chunk, name string, obj []byte) error {
	key := pageChunkKey(S, roomPub, c)
	st := s.pg.st
	if st.self.Chunks[key] == name {
		return nil
	}
	if err := s.store.PageBlobPut(name, obj); err != nil {
		return err
	}
	if st.self.Chunks == nil {
		st.self.Chunks = map[string]string{}
	}
	st.self.Chunks[key] = name
	return nil
}

// pageBlob is a sealed picture and its name.
type pageBlob struct {
	name string
	data []byte
}

// pagePicture runs a picture through what chat sends pictures through
// (cleanImage, then sizeImage: metadata out, scaled to 2,048 pixels,
// re-encoded, a preview of about 480), and seals the picture and its
// preview, each padded to a multiple of 64 KiB (pages.SealPicture), so a
// store sees a picture's size only to within 64 KiB.
func (s *Service) pagePicture(raw []byte) (pages.Media, []pageBlob, error) {
	clean, err := cleanImage(raw)
	if err != nil {
		return pages.Media{}, nil, err
	}
	r, err := s.pageSizeImage(clean)
	if err != nil {
		return pages.Media{}, nil, err
	}
	if r.Format == "" {
		r.Format = imgmeta.Format(r.Data)
	}
	if r.Format != "jpeg" && r.Format != "png" {
		return pages.Media{}, nil, errors.New("a page takes jpeg and png pictures")
	}
	wd, ht := r.W, r.H
	if wd == 0 || ht == 0 {
		if wd, ht, err = imgmeta.Size(r.Data); err != nil {
			return pages.Media{}, nil, err
		}
	}
	if wd > pages.MaxPictureSide || ht > pages.MaxPictureSide {
		return pages.Media{}, nil, ErrPagePicture
	}
	blob, m, err := pages.SealPicture(r.Data, r.Format, wd, ht)
	if err != nil {
		return pages.Media{}, nil, err
	}
	out := []pageBlob{{name: m.Blob, data: blob}}
	if r.Preview != nil && (r.PreviewFormat == "jpeg" || r.PreviewFormat == "png") {
		pblob, pm, err := pages.SealPicture(r.Preview, r.PreviewFormat, r.PW, r.PH)
		if err == nil {
			m.Pv = &pm
			out = append(out, pageBlob{name: pm.Blob, data: pblob})
		}
	}
	return m, out, nil
}

// ErrPagePicture is a picture the scaler could not bring to at most 2,048
// pixels a side (fix round 4a, L3): a page does not take it as it is.
var ErrPagePicture = errors.New("this picture cannot be scaled for your page")

// pageSizeImage is sizeImage for a page: where chat sends the cleaned
// picture as it is when the scaler fails, a page refuses it (L3).
func (s *Service) pageSizeImage(plain []byte) (imgscale.Result, error) {
	r, err := imgscale.Process(s.ctx, plain, imgscale.Default)
	if err != nil {
		return imgscale.Result{}, fmt.Errorf("%w: %w", ErrPagePicture, err)
	}
	if r.Recoded {
		c, err := cleanImage(r.Data)
		if err != nil {
			return imgscale.Result{}, fmt.Errorf("%w: %w", ErrPagePicture, err)
		}
		r.Data = c
	}
	if r.Preview != nil {
		if c, err := cleanImage(r.Preview); err == nil {
			r.Preview = c
		} else {
			r.Preview = nil
		}
	}
	return r, nil
}

// ---- the daily refresh ----

// pageNextRefresh is a random time on the UTC day after now's.
func pageNextRefresh(now time.Time) int64 {
	n, err := rand.Int(rand.Reader, big.NewInt(86400))
	if err != nil {
		n = big.NewInt(43200)
	}
	return dayStart(now) + 86400 + n.Int64()
}

// pageDue is the page's timer: the daily refresh at its random time, and
// the token's steps when due. It is all that runs while the Social screen
// is closed, and it opens write and token sessions only (§3.3 "Refresh",
// §3.5). With the switch off it does nothing.
func (s *Service) pageDue(ctx context.Context) {
	done, err := s.pageReady()
	if err != nil {
		return
	}
	defer done()
	st := s.pg.st
	if st.self == nil {
		return
	}
	now := s.pageNow()
	// The refresh first (slice 5, N5): a device that slept through a
	// way's naming time and its spend time names the key, and puts it in
	// its doors, before the step that may spend.
	switch {
	case st.self.NextRefresh == 0:
		st.self.NextRefresh = pageNextRefresh(now)
		s.pageKeyRefreshAt()
		s.pageActRefreshAt()
		_ = s.pageSave()
	case now.Unix() >= st.self.NextRefresh:
		st.self.NextRefresh = pageNextRefresh(now)
		_ = s.pageRefresh(ctx)
		_ = s.pageSave()
	}
	ids := make([]string, 0, len(st.stores))
	for id := range st.stores {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		ps := st.stores[id]
		if ps.Token && s.pageTokenWayOpen() && now.Unix() >= ps.TokenNext && !s.pageTokenHeld(id, ps) {
			s.pageTokenStep(ctx, id, ps)
		}
	}
	// A way's key still to be named, sooner; a way held until its key is
	// in a door (N2), within the hour.
	next := st.self.NextRefresh
	s.pageKeyRefreshAt() // a way's key or a held way brings the refresh
	s.pageActRefreshAt() // and so does an act that has not landed
	if st.self.NextRefresh != next {
		_ = s.pageSave()
	}
}

// pageHasOtherStore says whether the page has a store other than id that
// holds it now: admitted, not removed, not waiting for a code or a token
// (slice 5, N2). A token's way is begun only beside one, so the way's key
// can be in a door before the spend.
func (s *Service) pageHasOtherStore(id string) bool {
	for oid, ps := range s.pg.st.stores {
		if oid != id && ps.Admitted && !ps.Removed && !ps.NeedCode && !ps.Token {
			return true
		}
	}
	return false
}

// pageRefresh is the daily refresh (§3.3): posts past their life go, a
// ring whose epoch is 30 days old starts the next, the record goes to
// Notes, and each store is read in a write session and given back
// whatever is missing or older than a week, heads signed at a new version.
func (s *Service) pageRefresh(ctx context.Context) error {
	if err := s.pageExpire(); err != nil {
		return err
	}
	s.pageTurnClock()
	s.pageNameKeys() // the ways' keys whose time has come (fix round 4b, M4)
	if err := s.pageSave(s.pageStoreOps()...); err != nil {
		return err
	}
	s.pageTellNotes()
	return s.pagePublish(ctx, true)
}

// pageStartToken takes a store's code into the token's way (pagenet,
// slice 3a item 4), from PageAddStore (slice 4b).
func (s *Service) pageStartToken(id, code string) error {
	ps := s.pg.st.stores[id]
	if ps == nil {
		return ErrPageNoPage
	}
	dev, err := s.pageDev(ps.Path)
	if err != nil {
		return err
	}
	// contactKey (slice 5): a contact's grant gave the store's token key;
	// it is taken if its id is the code's, and then no key is fetched. A
	// key whose id is not the code's is not used, and the key is fetched.
	key := s.pageContactTokenKey(id)
	err = dev.StartToken(code, key)
	if key != nil && errors.Is(err, pagestore.ErrWrongKey) {
		err = dev.StartToken(code, nil)
	}
	if err != nil {
		return err
	}
	ps.Token, ps.TokenNext = true, s.pageNow().Unix()
	ps.Key, ps.KeyOK, ps.KeyOKWith, ps.KeyAt, ps.Held = nil, nil, nil, 0, ""
	ps.KeyShown, ps.KeyPub = nil, nil
	return s.pageSave(pageOp(pkStore, id, ps))
}

// pageTokenStep runs the token's next step for a store, with the
// allocation key A this device derives for it (slice 3a item 4: the
// package keeps no A; slice 4 holds it and passes it to each step).
func (s *Service) pageTokenStep(ctx context.Context, id string, ps *pageStore) {
	node, err := peer.Decode(id)
	if err != nil {
		return
	}
	dev, err := s.pageDev(ps.Path)
	if err != nil {
		return
	}
	A := pages.AllocationSigner(s.pg.st.self.Rec.owner(), []byte(node))
	v, rv := s.pageSeq(ps), s.pageSeq(ps)
	var next time.Time
	var done bool
	s.pageNet(func() { next, done, err = dev.TokenStep(ctx, A, v, rv) })
	switch {
	case done:
		ps.Token, ps.Admitted, ps.NeedCode = false, true, false
		ps.KeyAt = 0
		s.pageKeyTaken(id, ps.Key)
		s.pageDoorsFirst(ctx, id)
		_ = s.pagePublishTo(ctx, id, ps, false, "")
	case err != nil && next.IsZero():
		ps.Token, ps.Held, ps.KeyAt = false, "", 0 // the way ended (a lapsed or refused token, a refused code)
	default:
		if next.IsZero() {
			next = s.pageNow().Add(time.Hour)
		}
		ps.TokenNext = next.Unix()
		// The key fetched by this step is named at a refresh soon after
		// (fix round 4b, M4), not at the spend.
		if k, ok, kerr := dev.TokenKeyID(); kerr == nil && ok {
			s.pageWayKey(ps, k[:])
			s.pageWayPub(dev, ps)
		}
	}
	_ = s.pageSave(pageOp(pkStore, id, ps))
}

// runPageLoop is the page's timer, from Start. With the switch off it
// returns at once and nothing of Social runs.
func (s *Service) runPageLoop() {
	if !s.socialOn() {
		return
	}
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(time.Minute):
		}
		s.pageDue(s.ctx)
	}
}
