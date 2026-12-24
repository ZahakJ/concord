package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

// Shutting a contact out, and letting them back (SOCIAL §3.6, §6.1), and
// what a device must know around it: where the new doors have landed, which
// of the account's devices have not said they heard, whether a merge has
// undone what the person did, and whether this device has been away too
// long to post without asking.
//
// The act is the removed set's counter and a new epoch in both rings. It is
// written to this device's file before anything is sent, and the publish
// that already retries carries it until every store serves it.

var (
	// ErrPageShutOut is a read of a contact this account has shut out.
	ErrPageShutOut = errors.New("app: this person is shut out")
	// ErrPageUnheard is a post from a device that may not have heard that
	// another device of the account shut someone out (§3.6, "The case that
	// remains"). The post goes only with an explicit yes.
	ErrPageUnheard = errors.New("app: another device of yours may have shut someone out that this one has not heard about")
)

const (
	// pageUnheardAfter is how long Notes mail is kept: a device that has had
	// no record from a sibling for longer may have missed one for good.
	pageUnheardAfter = 14 * 24 * time.Hour
	// pageActRetry is how soon the publish runs again while a shut-out or a
	// let-back has not reached every store.
	pageActRetry = time.Hour
	// pageActHeadsKept is how many door heads an act remembers as carrying
	// it: a store not reached across that many epochs counts as not landed.
	pageActHeadsKept = 32
)

// pageAct is the last change to one contact's place that this device knows
// of. It stays on this device.
type pageAct struct {
	// Mine is an act the person made here. Only such an act is reported as
	// undone, or waits for the other devices.
	Mine bool  `json:"mine,omitempty"`
	Out  bool  `json:"out,omitempty"`
	At   int64 `json:"at"`
	// Ctr is the contact's counter in each ring after the act: odd is out.
	Ctr map[pages.Ring]uint32 `json:"ctr,omitempty"`
	// Good is, per ring, the door heads made with the act in force. A store
	// serving any other door has not taken it, or has gone back.
	Good map[pages.Ring][][]byte `json:"good,omitempty"`
	// Waiting is the account's other devices, at the act, that have not yet
	// sent a record holding it. Unknown: they could not be listed.
	Waiting []string `json:"waiting,omitempty"`
	Unknown bool     `json:"unknown,omitempty"`
	// Full is a shut-out the removed set had no room for: the contact was
	// disconnected instead.
	Full bool `json:"full,omitempty"`
}

// holds says whether the record still says what the act said.
func (a *pageAct) holds(rec *pageRecord, cid pages.ContactID) bool {
	for _, ring := range pageRings {
		if rec.ring(ring).removed().Out(cid) != (a.Ctr[ring]%2 == 1) {
			return false
		}
	}
	return true
}

func pageContactID(key string) (pages.ContactID, bool) {
	var id pages.ContactID
	b, err := base64.RawURLEncoding.DecodeString(key)
	if err != nil || len(b) != len(id) {
		return id, false
	}
	copy(id[:], b)
	return id, true
}

// pageOutOf says whether either ring's removed set holds the contact out.
func pageOutOf(rec *pageRecord, cid pages.ContactID) bool {
	for _, ring := range pageRings {
		if rec.ring(ring).removed().Out(cid) {
			return true
		}
	}
	return false
}

// pageContactShut says whether the contact is shut out. Callers hold pg.mu.
func (s *Service) pageContactShut(contact string) bool {
	st := s.pg.st
	if st.self == nil {
		return false
	}
	cid, ok := pageContactID(contact)
	return ok && pageOutOf(&st.self.Rec, cid)
}

// PageShutOut shuts a contact out of both rings: they open nothing sealed
// from now on. An error means the act was not saved. Where it has got to is
// PageShutStatus: a store that could not be reached is tried again.
func (s *Service) PageShutOut(ctx context.Context, contact string) error {
	return s.pageShut(ctx, contact, true)
}

// PageLetBack lets a shut-out contact read again, from a new epoch.
func (s *Service) PageLetBack(ctx context.Context, contact string) error {
	return s.pageShut(ctx, contact, false)
}

func (s *Service) pageShut(ctx context.Context, contact string, out bool) error {
	done, err := s.pageReady()
	if err != nil {
		return err
	}
	defer done()
	st := s.pg.st
	c, ok := st.contacts[contact]
	if st.self == nil || !ok || c.Gone {
		return ErrPageNoContact
	}
	cid, pair, ok := c.ContactKey()
	if !ok {
		return ErrPageNoContact
	}
	sibs, known := s.pageSiblings()
	now := s.pageNow()
	before := st.self.Rec.clone()
	act := &pageAct{Mine: true, Out: out, At: now.Unix(), Ctr: map[pages.Ring]uint32{}, Waiting: sibs, Unknown: !known}
	for _, ring := range pageRings {
		rr := st.self.Rec.ring(ring)
		T := rr.removed()
		changed := false
		if out {
			changed, err = T.ShutOut(cid)
			if errors.Is(err, pages.ErrRemovedFull) {
				act.Full = true
				break
			}
		} else {
			changed = T.LetBack(cid)
		}
		act.Ctr[ring] = T[cid]
		if changed {
			rr.Removed = T.Encode()
			rr.Epoch++
			rr.Start = dayStart(now)
		}
	}
	var ops []pageOpT
	if act.Full {
		// The set has no room, and a set that cannot grow fails open. The
		// contact is kept out the other way: no row in any door, their pair
		// key refused to a device that still lists them, and a new epoch.
		st.self.Rec = before.clone()
		old := pages.MemberKeyID(pair)
		for _, ring := range pageRings {
			rr := st.self.Rec.ring(ring)
			rr.Replaced = addReplaced(rr.Replaced, old[:])
			rr.Epoch++
			rr.Start = dayStart(now)
		}
		c.Gone, c.Rev = true, s.pageRev(c.Rev)
		ops = append(ops, pageOp(pkContact, contact, c))
	}
	if st.self.Acts == nil {
		st.self.Acts = map[string]*pageAct{}
	}
	prevAct, hadAct := st.self.Acts[contact]
	next := st.self.NextRefresh
	st.self.Acts[contact] = act
	// Due now, in the same write as the act: if this device stops before the
	// publish below ends, the first tick after it starts again publishes.
	st.self.NextRefresh = now.Unix()
	if err := s.pageSave(ops...); err != nil {
		st.self.Rec, st.self.NextRefresh = before, next
		if hadAct {
			st.self.Acts[contact] = prevAct
		} else {
			delete(st.self.Acts, contact)
		}
		return err
	}
	if act.Full {
		st.contacts[contact] = c
	}
	s.pageReadForget(contact)
	s.pageTellNotes()
	_ = s.pagePublish(ctx, false) // what did not land is in PageShutStatus
	if next <= now.Unix() {
		next = pageNextRefresh(now)
	}
	st.self.NextRefresh = next
	s.pageActRefreshAt()
	_ = s.pageSave()
	return nil
}

// PageKeepAsItIs is the person's answer to an act a merge undid, when they
// let the merge's result stand. With nothing undone it changes nothing.
func (s *Service) PageKeepAsItIs(contact string) error {
	done, err := s.pageReady()
	if err != nil {
		return err
	}
	defer done()
	st := s.pg.st
	if st.self == nil {
		return ErrPageNoContact
	}
	a := st.self.Acts[contact]
	cid, ok := pageContactID(contact)
	if a == nil || !ok {
		return ErrPageNoContact
	}
	if !a.Mine || a.Full || a.holds(&st.self.Rec, cid) {
		return nil
	}
	cp := *a
	cp.Mine, cp.Out, cp.Waiting, cp.Unknown = false, pageOutOf(&st.self.Rec, cid), nil, false
	cp.Ctr, cp.Good = map[pages.Ring]uint32{}, nil
	for _, ring := range pageRings {
		cp.Ctr[ring] = st.self.Rec.ring(ring).removed()[cid]
	}
	st.self.Acts[contact] = &cp
	if err := s.pageSave(); err != nil {
		st.self.Acts[contact] = a
		return err
	}
	return nil
}

// pageActHeads adds the doors of the record as it is now to every act it
// still holds. pageSave runs it, so no change of epoch is missed.
func (s *Service) pageActHeads() {
	self := s.pg.st.self
	if self == nil || len(self.Acts) == 0 || len(self.Rec.O) != pages.KeySize {
		return
	}
	O := self.Rec.owner()
	heads := map[pages.Ring][]byte{}
	for _, ring := range pageRings {
		rr := self.Rec.ring(ring)
		T := rr.removed()
		th := pages.HeadOf(O, ring, rr.Epoch, T.Hash())
		heads[ring] = th[:]
	}
	for key, a := range self.Acts {
		cid, ok := pageContactID(key)
		if !ok || (!a.Full && !a.holds(&self.Rec, cid)) {
			continue
		}
		for _, ring := range pageRings {
			h := heads[ring]
			if slices.ContainsFunc(a.Good[ring], func(x []byte) bool { return bytes.Equal(x, h) }) {
				continue
			}
			if a.Good == nil {
				a.Good = map[pages.Ring][][]byte{}
			}
			a.Good[ring] = append(a.Good[ring], h)
			if n := len(a.Good[ring]); n > pageActHeadsKept {
				a.Good[ring] = a.Good[ring][n-pageActHeadsKept:]
			}
		}
	}
}

// pageLanded says whether the door ps last served, in each ring, was made
// with the act in force.
func pageLanded(ps *pageStore, a *pageAct) bool {
	for _, ring := range pageRings {
		h := ps.Door[ring]
		if len(h) == 0 || !slices.ContainsFunc(a.Good[ring], func(x []byte) bool { return bytes.Equal(x, h) }) {
			return false
		}
	}
	return true
}

// pageCounts says whether a store may be serving a door from before the
// act: not one that removed the page, nor one waiting for a code once every
// older door has expired, nor one the page was never put on for want of a
// token. A store that asked for a new code and was given a token is of the
// second kind: it may still serve the old door.
func (s *Service) pageCounts(ps *pageStore, a *pageAct) bool {
	switch {
	case ps.Removed:
		return false
	case ps.NeedCode:
		return s.pageNow().Unix()-a.At <= pageDoorDays*86400
	}
	return !ps.Token || ps.Admitted
}

// pageActPending says whether ps has yet to show an act.
func (s *Service) pageActPending(ps *pageStore) bool {
	self := s.pg.st.self
	for _, a := range self.Acts {
		if s.pageCounts(ps, a) && !pageLanded(ps, a) {
			return true
		}
	}
	return false
}

// pageActRefreshAt brings the next refresh within the hour while a store a
// publish can reach has not taken an act.
func (s *Service) pageActRefreshAt() {
	self := s.pg.st.self
	if self == nil {
		return
	}
	soon := s.pageNow().Add(pageActRetry).Unix()
	if self.NextRefresh <= soon {
		return
	}
	for key, a := range self.Acts {
		cid, ok := pageContactID(key)
		if !ok || (!a.Full && !a.holds(&self.Rec, cid)) {
			continue
		}
		for _, ps := range s.pg.st.stores {
			if !ps.NeedCode && !ps.Token && s.pageCounts(ps, a) && !pageLanded(ps, a) {
				self.NextRefresh = soon
				return
			}
		}
	}
}

// doorServed records the door a store served for a ring: b nil is a store
// that says it holds none, and a door that does not parse is none either.
func (w *pageWriter) doorServed(ring pages.Ring, slot pages.Slot, b []byte) {
	if b != nil {
		if d, err := pages.ParseDoor(b, slot); err == nil {
			if w.ps.Door == nil {
				w.ps.Door = map[pages.Ring][]byte{}
			}
			w.ps.Door[ring] = d.THead[:]
			return
		}
	}
	delete(w.ps.Door, ring)
}

// doorPut records what a store serves after a door was put there. While an
// act waits to land the door is read back: a store's yes to a put is only
// its word, and "shut out" is not said on it.
func (w *pageWriter) doorPut(ring pages.Ring, slot pages.Slot, head [pages.THashSize]byte, read func() ([]byte, error)) {
	if !w.s.pageActPending(w.ps) {
		if w.ps.Door == nil {
			w.ps.Door = map[pages.Ring][]byte{}
		}
		w.ps.Door[ring] = head[:]
		return
	}
	b, err := read()
	switch {
	case err == nil:
		w.doorServed(ring, slot, b)
	case errors.Is(err, errPageAbsent):
		delete(w.ps.Door, ring)
	}
}

// pageActsFollow notes, for every contact whose place a record from another
// device changed, that the doors must now show it, and drops what is held of
// the pages of those now shut out. An act made here is left as it was: if
// the change undid it, that is for the person to see (§3.6, "Forks").
func (s *Service) pageActsFollow(before, after *pageRecord) (changed bool) {
	st := s.pg.st
	ids := map[pages.ContactID]bool{}
	for _, ring := range pageRings {
		var from pages.Removed
		if before != nil {
			from = before.ring(ring).removed()
		}
		for _, id := range pages.Flipped(from, after.ring(ring).removed()) {
			ids[id] = true
		}
	}
	for cid := range ids {
		changed = true
		key := contactKey(cid)
		out := pageOutOf(after, cid)
		if out {
			s.pageReadForget(key)
		}
		if a := st.self.Acts[key]; a != nil && a.Mine {
			continue
		}
		a := &pageAct{Out: out, At: s.pageNow().Unix(), Ctr: map[pages.Ring]uint32{}}
		for _, ring := range pageRings {
			a.Ctr[ring] = after.ring(ring).removed()[cid]
		}
		if st.self.Acts == nil {
			st.self.Acts = map[string]*pageAct{}
		}
		st.self.Acts[key] = a
	}
	return changed
}

// pageHeardFrom notes a record of this page from another device: this
// device has heard the account as of now, and that device is no longer
// waited for on the acts its record holds. It says whether to save.
func (s *Service) pageHeardFrom(from string, rec *pageRecord) (changed bool) {
	self := s.pg.st.self
	if now := s.pageNow().Unix(); now-self.Heard >= 3600 {
		self.Heard, changed = now, true
	}
	if from == "" {
		return changed
	}
	for key, a := range self.Acts {
		cid, ok := pageContactID(key)
		if !ok || !a.Mine || !slices.Contains(a.Waiting, from) {
			continue
		}
		has := true
		for _, ring := range pageRings {
			n := rec.ring(ring).removed()[cid]
			has = has && n >= a.Ctr[ring] && n%2 == a.Ctr[ring]%2
		}
		if has {
			a.Waiting = slices.DeleteFunc(a.Waiting, func(x string) bool { return x == from })
			changed = true
		}
	}
	return changed
}

// pageCarryShut takes the shut-outs of a page that lost to another into the
// winner (of two pages made apart, §3.9): the contacts come across with this
// device, and must not come back in by it. It is the merge of §3.6, so a
// later act in the winner still wins, and a change starts a new epoch. On an
// error win is as it was.
func pageCarryShut(win, lost *pageRecord, today int64) (changed bool, err error) {
	merged := map[pages.Ring]pages.Removed{}
	for _, ring := range pageRings {
		if merged[ring], err = pages.Merge(win.ring(ring).removed(), lost.ring(ring).removed()); err != nil {
			return false, err
		}
	}
	for _, ring := range pageRings {
		a := win.ring(ring)
		if merged[ring].Equal(a.removed()) {
			continue
		}
		a.Removed, a.Start = merged[ring].Encode(), today
		a.Epoch++
		changed = true
	}
	return changed, nil
}

// pageUnheard says whether this device must ask before it posts: the account
// has other devices, none has sent the record for longer than Notes keeps
// mail, and the stores do not tell it otherwise (pageOwnDoorSeen, §3.6). Any
// sibling's record counts as hearing, though that sibling may itself be
// behind a third device: nothing in a record says how far it has heard.
func (s *Service) pageUnheard(ctx context.Context) bool {
	sibs, known := s.pageSiblings()
	if known && len(sibs) == 0 {
		return false
	}
	if s.pageNow().Unix()-s.pg.st.self.Heard <= int64(pageUnheardAfter/time.Second) {
		return false
	}
	return !s.pageOwnDoorSeen(ctx)
}

// pageOwnDoorSeen reads the page's own doors from every store it can reach
// and says whether they show this device is not behind. A door counts if it
// is signed by this page's door key, has not expired, and is the one this
// device would write or of a later epoch, which then holds the publish back.
// All stores are read, not the first that answers: one that missed another
// device's act still serves this device's own door. A door of this epoch with
// another removed set is another device's act not heard of (a fork): with one
// on any store the person is asked.
func (s *Service) pageOwnDoorSeen(ctx context.Context) bool {
	st := s.pg.st
	ids := make([]string, 0, len(st.stores))
	for id := range st.stores {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	found, forked := false, false
	for _, id := range ids {
		ps := st.stores[id]
		if ps.Removed || ps.NeedCode || ps.Token {
			continue
		}
		node, err := peer.Decode(id)
		if err != nil {
			continue
		}
		dev, err := s.pageDev(ps.Path)
		if err != nil {
			continue
		}
		var raw pageConn
		s.pageNet(func() { raw, err = dev.OpenWrite(ctx) })
		if err != nil {
			continue
		}
		conn := pageLockedConn{s: s, c: raw}
		w := &pageWriter{s: s, ps: ps, c: conn, O: st.self.Rec.owner(), node: []byte(node)}
		w.A = pages.AllocationSigner(w.O, w.node)
		if w.admit(ctx, "") == nil {
			for _, ring := range pageRings {
				dw := pages.DoorSigner(w.O, ring)
				slot := pages.SlotOf(dw.Public().(ed25519.PublicKey))
				b, err := w.get(ctx, dw, pagestore.HeadName, maxDoorHead)
				if err != nil {
					continue
				}
				d, err := pages.ParseDoor(b, slot)
				rr := st.self.Rec.ring(ring)
				if err != nil || int64(d.Expiry) <= s.pageNow().Unix() || d.Epoch < rr.Epoch {
					continue
				}
				w.doorServed(ring, slot, b)
				if d.Epoch == rr.Epoch && d.THead != pages.HeadOf(w.O, ring, rr.Epoch, rr.removed().Hash()) {
					forked = true
					continue
				}
				if st.self.Seen == nil {
					st.self.Seen = map[pages.Ring]uint32{}
				}
				st.self.Seen[ring] = max(st.self.Seen[ring], d.Epoch)
				found = true
			}
		}
		_ = conn.Close()
		_ = s.pageSave(pageOp(pkStore, id, ps))
	}
	return found && !forked
}

// pageAskAfter asks the other devices for the record when a post was held
// back, so that the next try has what they know. Callers hold no lock.
func (s *Service) pageAskAfter(ask bool) {
	if ask {
		s.pageSayNotes(pageSay{Ask: true})
	}
}

// PageShutStore is one store, and whether it serves the act.
type PageShutStore struct {
	ID  string `json:"id"`
	Has bool   `json:"has"`
}

// PageShutDevice is another device of the account; Name is empty if it has
// none to show.
type PageShutDevice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// PageShutPerson is a contact who is shut out, or about whom something is
// not settled yet.
type PageShutPerson struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Out is how the record holds them now.
	Out bool `json:"out"`
	// Done: every store that could serve an older door serves the act. It is
	// never true of an act a merge undid.
	Done bool `json:"done"`
	// Lost: the person did the opposite of Out here, and a merge with another
	// device undid it.
	Lost bool `json:"lost"`
	// Full: there was no room to shut them out, so they were disconnected.
	Full    bool             `json:"full"`
	Stores  []PageShutStore  `json:"stores"`
	Waiting []PageShutDevice `json:"waiting"`
	// Unknown: the account's other devices could not be listed at the act.
	Unknown bool `json:"unknown"`
}

// PageShutStatus is every contact who is shut out or not settled, from what
// this device holds; nothing is fetched.
func (s *Service) PageShutStatus() ([]PageShutPerson, error) {
	done, err := s.pageView()
	if err != nil {
		return nil, err
	}
	defer done()
	st := s.pg.st
	out := []PageShutPerson{}
	if st.self == nil {
		return out, nil
	}
	sibs, known := s.pageSiblings()
	storeIDs := make([]string, 0, len(st.stores))
	for id := range st.stores {
		storeIDs = append(storeIDs, id)
	}
	sort.Strings(storeIDs)
	names := map[string]string{}
	for key, a := range st.self.Acts {
		cid, ok := pageContactID(key)
		c, have := st.contacts[key]
		// Gone without a shut-out is no longer a contact. Disconnected for want
		// of room and here again is someone who connected anew: they are in,
		// and must not be shown as out.
		if !ok || (have && c.Gone != a.Full) {
			continue
		}
		p := PageShutPerson{ID: key, Out: a.Full || pageOutOf(&st.self.Rec, cid), Full: a.Full,
			Stores: []PageShutStore{}, Waiting: []PageShutDevice{}}
		if cl := st.claims[key]; cl != nil {
			p.Name = pageCardLine(cl.Name)
		}
		p.Lost = a.Mine && !a.Full && !a.holds(&st.self.Rec, cid)
		p.Done = !p.Lost
		if !p.Lost {
			for _, id := range storeIDs {
				ps := st.stores[id]
				if !s.pageCounts(ps, a) {
					continue
				}
				has := pageLanded(ps, a)
				p.Done = p.Done && has
				p.Stores = append(p.Stores, PageShutStore{ID: id, Has: has})
			}
		}
		if a.Mine && !p.Lost {
			p.Unknown = a.Unknown
			for _, id := range a.Waiting {
				if known && !slices.Contains(sibs, id) {
					continue // unlinked since: nothing to wait for
				}
				if _, ok := names[id]; !ok {
					names[id] = s.pageDeviceName(id)
				}
				p.Waiting = append(p.Waiting, PageShutDevice{ID: id, Name: names[id]})
			}
		}
		if p.Out || p.Lost || !p.Done || len(p.Waiting) > 0 {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// pageDeviceName is the label of another device of the account, by its leaf
// in Notes; empty if it cannot be told.
func (s *Service) pageDeviceName(id string) string {
	index, err := strconv.ParseUint(id, 10, 32)
	notes, ok := s.findNotesDM()
	if err != nil || !ok || s.mls == nil {
		return ""
	}
	own, _, err := s.ownDeviceLeaves(notes.GroupID)
	if err != nil {
		return ""
	}
	for _, l := range own {
		if uint64(l.Index) != index {
			continue
		}
		if cert, ok := identity.ParseDeviceCert(l.Credential); ok {
			return cert.DeviceName
		}
	}
	return ""
}
