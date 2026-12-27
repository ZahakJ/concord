package app

// Social slice 4a, fix round 5: the survivors of the round-4 box run.
//
// switch-receive and switch-say: with Social off, a page frame from
// another device of the account (a record, an ask, a "none") reaches
// nothing of the page: no work for the page's worker, no answer marked, no
// ask woken, nothing said to Notes. The worker's own calls are switched
// too (applyPageRecord, answerPageAsk), so the receive switch is the only
// thing that keeps the frame off the worker; the test holds the worker
// busy and reads its inbox.
//
// guard-fork-read and guard-fork-write: a door of the record's epoch with
// another removed head is a fork (§10 slice 4, item 8): no door is written
// over it.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
)

// pgFrames hands s, as receiveGuildMeta would, a valid record from leaf
// "1", an ask from leaf "1" and a "none" from leaf "2", with the worker
// held busy and an ask waiting, and reports what of it reached the page:
// work queued for the worker, answers marked, and whether the ask woke.
func pgFrames(s *Service) (queued []func(), answers map[string]bool, woke bool) {
	s.pg.inMu.Lock()
	s.pg.working = true // what is queued stays in the inbox, where it is read
	s.pg.inMu.Unlock()
	ch := make(chan struct{}, 1)
	s.pg.askMu.Lock()
	s.pg.answers, s.pg.askCh = map[string]bool{}, ch
	s.pg.askMu.Unlock()

	O := make([]byte, pages.KeySize)
	rand.Read(O)
	rec := pageRecord{O: O, Born: 1, Rings: []pageRingRecord{
		{Ring: pages.RingCard, Removed: pages.Removed{}.Encode()}, {Ring: pages.RingPage, Removed: pages.Removed{}.Encode()}}}
	if !rec.valid() {
		panic("pgFrames: the record is not valid")
	}
	s.receivePageRecord("1", &rec)
	s.receivePageSay("1", pageSay{Ask: true})
	s.receivePageSay("2", pageSay{None: true})

	s.pg.inMu.Lock()
	queued, s.pg.inbox, s.pg.working = s.pg.inbox, nil, false
	s.pg.inMu.Unlock()
	s.pg.askMu.Lock()
	answers, s.pg.answers, s.pg.askCh = s.pg.answers, nil, nil
	s.pg.askMu.Unlock()
	select {
	case <-ch:
		woke = true
	default:
	}
	return queued, answers, woke
}

// TestPageR5OffReceivesNothing: with Social off a device neither receives
// nor says page frames; with it on, the same frames reach the worker, mark
// the "none", wake the ask and get an answer (the control).
func TestPageR5OffReceivesNothing(t *testing.T) {
	w := newPgWorld(t)
	a := w.device()
	var said, told int
	a.s.pg.say = func(pageSay) { said++ }
	a.s.pg.notes = func(pageRecord) { told++ }

	a.s.pg.getenv = func(string) string { return "" }
	queued, answers, woke := pgFrames(a.s)
	if len(queued) != 0 {
		t.Errorf("Social off: %d page frames queued for the worker, want none", len(queued))
	}
	if len(answers) != 0 {
		t.Errorf("Social off: a sibling's \"none\" was marked: %v", answers)
	}
	if woke {
		t.Error("Social off: a page frame woke the ask")
	}
	for _, f := range queued {
		f()
	}
	if said != 0 || told != 0 || a.s.pg.st != nil {
		t.Errorf("Social off: the device said %d frames and told %d records (page loaded: %v)", said, told, a.s.pg.st != nil)
	}

	// The control: the same frames with Social on.
	a.s.pg.getenv = pgOn
	queued, answers, woke = pgFrames(a.s)
	if len(queued) != 2 || !answers["2"] || !woke {
		t.Fatalf("Social on: queued %d (want 2: the record, the ask), answers %v, woke %v", len(queued), answers, woke)
	}
	for _, f := range queued {
		f()
	}
	if said+told == 0 {
		t.Fatal("Social on: the ask got no answer")
	}
}

// TestPageR5ForkedDoorNotWrittenOver: b holds the record's epoch with
// another removed set than the door a put on the store (the fork of §3.6,
// before Notes settles it). b's publish says it is behind and writes neither
// room nor door: the door on the store is still a's.
func TestPageR5ForkedDoorNotWrittenOver(t *testing.T) {
	_, srv, a, b := pgPair(t)
	pgContact(t, a)
	if err := a.publish(t); err != nil {
		t.Fatal(err)
	}
	a.tell(t, b)
	O := a.owner()
	dslot := pages.SlotOf(pages.DoorSigner(O, pages.RingPage).Public().(ed25519.PublicKey))
	before, err := pages.ParseDoor(srv.get(dslot, pagestore.HeadName), dslot)
	if err != nil {
		t.Fatalf("a's door: %v", err)
	}

	// b, apart from a: the same epoch, another removed set.
	var gone pages.ContactID
	rand.Read(gone[:])
	Tb := pages.Removed{}
	Tb.ShutOut(gone)
	done, err := b.s.pageReady()
	if err != nil {
		t.Fatal(err)
	}
	rr := b.s.pg.st.self.Rec.ring(pages.RingPage)
	e := rr.Epoch
	rr.Removed = Tb.Encode()
	done()
	if before.Epoch != e || before.THead == pages.HeadOf(O, pages.RingPage, e, Tb.Hash()) {
		t.Fatalf("setup: a's door at %d is no fork of b's record at %d", before.Epoch, e)
	}

	var roomAt, doors []uint32
	srv.seen = func(verb string, k ed25519.PublicKey, body []byte) {
		if verb != pagestore.VerbPut {
			return
		}
		sl := pages.SlotOf(k)
		if sl == dslot {
			if d, err := pages.ParseDoor(body, sl); err == nil {
				doors = append(doors, d.Epoch)
			}
		} else if r, err := pages.ParseRoom(body, sl); err == nil && sl == pages.SlotOf(pages.RoomSigner(O, pages.RingPage, e, Tb.Hash()).Public().(ed25519.PublicKey)) {
			roomAt = append(roomAt, r.Epoch)
		}
	}
	if _, err := b.s.PagePost(context.Background(), PagePostInput{Text: "on the fork"}); !errors.Is(err, ErrPageBehind) {
		t.Errorf("b's post on a fork: %v, want ErrPageBehind", err)
	}
	srv.seen = nil
	if len(roomAt) != 0 {
		t.Errorf("b wrote %d rooms next to the fork (epochs %v)", len(roomAt), roomAt)
	}
	if len(doors) != 0 {
		t.Errorf("b put %d doors over the fork (epochs %v)", len(doors), doors)
	}
	after, err := pages.ParseDoor(srv.get(dslot, pagestore.HeadName), dslot)
	if err != nil {
		t.Fatalf("the door after b's publish: %v", err)
	}
	if after.THead != before.THead || after.Version != before.Version {
		t.Fatalf("the door on the store changed: version %d -> %d, removed head changed %v", before.Version, after.Version, after.THead != before.THead)
	}
}

// pgSwitch is a Social switch a test flips on a started Service (the box
// tests): the Service reads it through Config.socialGetenv, so a flip is
// an atomic store, not a write to the Service. Hooks a test hands the
// Service go in before the flip; the flip publishes them.
type pgSwitch struct{ on atomic.Bool }

func (w *pgSwitch) getenv(k string) string {
	if w.on.Load() {
		return pgOn(k)
	}
	return ""
}
