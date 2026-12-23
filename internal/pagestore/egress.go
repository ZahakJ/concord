package pagestore

import (
	"fmt"
	"maps"
	"strconv"
	"sync"
	"time"
)

// egress is the day's account of bytes served, on the model of the TURN
// relay's daily budget (cmd/rendezvous/turn.go): a UTC day, a cap with no
// unlimited setting.
//
// The cap is split (SOCIAL.md §3.3): a tenth for `heads`; of the rest, half
// is the floor pool, divided equally into a floor per live allocation, and
// half is first come (shared), less a twentieth of the cap that is the
// owners' own reads (getOwn, fix round 4a r2, N7). The four parts add up to
// the cap: what leaves the store in a day is at most the cap, owners' reads
// included. A `get` is paid from the shared half while it
// lasts, then from the floor of the allocation it reads, and the floors
// together never pass the pool: as allocations open and expire during a day
// each one's floor moves, and what was already spent is still counted. So
// reading in a loop spends the shared half and then the floors of pages
// the reader can name, and every other page keeps its floor. `heads` is
// paid only from its tenth and never touches a floor or the shared half.
//
// A reply is charged before it is sent and what is not sent is given back
// (refund), so a reader that hangs up spends what it received.
//
// The day's four totals survive a restart (fix check 2a, finding 4; the
// owners' own total since fix round 4a r2, N7). A
// clean stop (Close) writes them exactly, refunds included, so a store
// restarted any number of times counts what it served and nothing more.
// While it runs, the disk holds for each total a mark a step (a hundredth
// of its part, never past the part) above what is spent, written when the
// spending passes the old mark, so a store that dies without Close starts
// from the marks: it errs by at most a step a total, toward refusing, and
// only for a run that spent past its loaded mark. A start that spends
// nothing writes nothing. Each allocation's floor spending is not kept:
// after a restart a page's floor is whole again, and the pool's total
// still holds. Each allocation's own reads are kept (fix round 4a r4, Q2),
// by the same marks, a step of the own part over its use: the own floors
// and each owner's budget hold across a restart the same day.
type egress struct {
	mu        sync.Mutex
	cap       int64
	day       int64
	headsUsed int64
	shared    int64
	floorAll  int64
	floor     map[string]int64
	keyUsed   int64            // `tokenkey`, from its own thousandth; memory only
	keyNet    map[string]int64 // of that, by address key ("" relayed or none)
	issueUsed int64            // `issue`, from a thousandth of its own; memory only
	ownUsed   map[string]int64 // owners' own reads, by allocation; on the disk (r4, Q2)
	ownMarks  map[string]int64 // of ownUsed, what the disk covers
	ownAll    int64            // owners' own reads, all allocations: the own part
	marks     [4]int64         // heads, shared, floors, own: what the disk covers
	charged   bool             // this store has charged a reply since it opened
	save      func(day int64, marks [4]int64) error
	saveOwn   func(day int64, marks map[string]int64) error // the allocations given; drops other days
}

// Where a charge was paid from.
const (
	paidNone = iota
	paidHeads
	paidShared
	paidFloor
	paidKey
	paidIssue
	paidOwn
)

// charge is one reply's payment, to give back what was not sent.
type charge struct {
	day   int64
	from  int
	alloc string // the allocation (paidFloor), or the address key (paidKey)
	n     int64
}

func newEgress(cap int64) *egress {
	return &egress{cap: cap, floor: map[string]int64{}, keyNet: map[string]int64{}, ownUsed: map[string]int64{}, ownMarks: map[string]int64{}}
}

func (e *egress) split() (heads, shared, floorPool, own int64) {
	heads = e.cap / 10
	rest := e.cap - heads
	own = e.cap / 20
	shared = rest/2 - own
	return heads, shared, rest - rest/2, own
}

func (e *egress) roll(now time.Time) {
	if d := now.UTC().Unix() / 86400; d != e.day {
		e.day, e.headsUsed, e.shared, e.floorAll, e.keyUsed, e.issueUsed, e.ownAll = d, 0, 0, 0, 0, 0, 0
		e.marks = [4]int64{}
		clear(e.floor)
		clear(e.keyNet)
		clear(e.ownUsed)
		clear(e.ownMarks)
	}
}

// load starts the day from the disk, if it is today's: the exact totals
// of a clean stop, or the marks of a run that died. Each is held to its
// part.
func (e *egress) load(now time.Time, day int64, marks [4]int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.roll(now)
	if day != e.day {
		return
	}
	parts := e.parts()
	for i := range marks {
		marks[i] = min(max(marks[i], 0), parts[i])
	}
	e.headsUsed, e.shared, e.floorAll, e.ownAll = marks[0], marks[1], marks[2], marks[3]
	e.marks = marks
}

// loadOwn starts each allocation's own reads from the disk, the rows of
// today only (fix round 4a r4, Q2). Each is held to ownDaily.
func (e *egress) loadOwn(now time.Time, day int64, used map[string]int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.roll(now)
	if day != e.day {
		return
	}
	for a, n := range used {
		if n = min(max(n, 0), ownDaily); n > 0 {
			e.ownUsed[a], e.ownMarks[a] = n, n
		}
	}
}

// persistOwn raises alloc's own mark when its use passed it, to a step (a
// hundredth of the own part) above, at most ownDaily, as persist does for
// the totals. A failed write keeps the old mark.
func (e *egress) persistOwn(alloc string) {
	if e.saveOwn == nil || e.ownUsed[alloc] <= e.ownMarks[alloc] {
		return
	}
	_, _, _, part := e.split()
	next := min(e.ownUsed[alloc]+max(part/100, 1), ownDaily)
	if e.saveOwn(e.day, map[string]int64{alloc: next}) == nil {
		e.ownMarks[alloc] = next
	}
}

func (e *egress) parts() [4]int64 {
	h, sh, pool, own := e.split()
	return [4]int64{h, sh, pool, own}
}

func (e *egress) used() [4]int64 { return [4]int64{e.headsUsed, e.shared, e.floorAll, e.ownAll} }

// persist raises the mark of each total that has passed its mark, and only
// those, to a step above it and at most its part. A failed write keeps the
// old marks, and is tried again with the next charge.
func (e *egress) persist() {
	if e.save == nil {
		return
	}
	used, parts := e.used(), e.parts()
	next := e.marks
	moved := false
	for i := range used {
		if used[i] > e.marks[i] {
			next[i] = min(used[i]+max(parts[i]/100, 1), parts[i])
			moved = true
		}
	}
	if moved && e.save(e.day, next) == nil {
		e.marks = next
	}
}

// flush writes the day's exact totals, refunds included (Close), if this
// store charged anything. A store that served nothing (an operator's
// command, beside a running node) writes nothing: its totals are the ones
// it loaded, and writing them would put a running node's mark back (fix
// check 2a r2, finding 5).
func (e *egress) flush(now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.save == nil || !e.charged {
		return
	}
	e.roll(now)
	if used := e.used(); e.save(e.day, used) == nil {
		e.marks = used
	}
	if e.saveOwn != nil && len(e.ownMarks) > 0 {
		exact := map[string]int64{}
		for a := range e.ownMarks {
			exact[a] = e.ownUsed[a]
		}
		if e.saveOwn(e.day, exact) == nil {
			maps.Copy(e.ownMarks, exact)
		}
	}
}

// get charges n bytes read from allocation alloc, of live allocations in
// all, or refuses and charges nothing.
func (e *egress) get(now time.Time, alloc string, n, live int64) (charge, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.roll(now)
	_, sharedCap, pool, _ := e.split()
	c := charge{day: e.day, alloc: alloc, n: n}
	if e.shared+n <= sharedCap {
		e.shared += n
		c.from = paidShared
	} else {
		if live < 1 {
			live = 1
		}
		if e.floor[alloc]+n > pool/live || e.floorAll+n > pool {
			return charge{}, false
		}
		e.floor[alloc] += n
		e.floorAll += n
		c.from = paidFloor
	}
	e.charged = true
	e.persist()
	return c, true
}

func (e *egress) heads(now time.Time, n int64) (charge, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.roll(now)
	headsCap, _, _, _ := e.split()
	if e.headsUsed+n > headsCap {
		return charge{}, false
	}
	e.headsUsed += n
	e.charged = true
	e.persist()
	return charge{day: e.day, from: paidHeads, n: n}, true
}

// keyShares is how the key budget is shared out by address (fix check 2b,
// F2: one host with new identities emptied it in minutes): each direct
// address key (an IPv4 address, an IPv6 /56: netKey) takes at most a
// 64th of it, and every relayed or unkeyed request together at most half.
// So one host empties a 64th, a relay's clients half, and the direct
// devices of other addresses keep the rest.
const (
	keyShareNet   = 64
	keyShareNoNet = 2
)

// key charges n bytes of `tokenkey` to its own budget, a thousandth of the
// cap, apart from the three parts (review 2b F2: it was paid from the heads
// tenth, which one stranger could empty), and to the share of net, the
// address key of the request. It is not on the disk: a restart gives the
// day's key budget back, which costs at most a thousandth more.
func (e *egress) key(now time.Time, net string, n int64) (charge, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.roll(now)
	budget := e.cap / 1000
	share := budget / keyShareNet
	if net == "" {
		share = budget / keyShareNoNet
	}
	// At least one key a day for each (fix check 2b r2, I2: at a small
	// CONCORD_STORE_DAILY_GB the 64th rounded below one key, and no direct
	// address got any). The budget as a whole still holds.
	share = max(share, n)
	if e.keyUsed+n > budget || e.keyNet[net]+n > share {
		return charge{}, false
	}
	e.keyUsed += n
	e.keyNet[net] += n
	e.charged = true
	return charge{day: e.day, from: paidKey, alloc: net, n: n}, true
}

// issue charges n bytes of an `issue` answer to a thousandth of the cap of
// its own (fix check 2b, N3), apart from the key budget, so a device that
// holds the key buys its token when strangers have emptied the key budget
// (F2). Only the holder of a good code is answered, at most 1 + issueRepeats
// times a code, so what empties it is codes the operator minted. Memory
// only, as the key budget.
func (e *egress) issue(now time.Time, n int64) (charge, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.roll(now)
	if e.issueUsed+n > e.cap/1000 {
		return charge{}, false
	}
	e.issueUsed += n
	e.charged = true
	return charge{day: e.day, from: paidIssue, n: n}, true
}

// ownDaily is what an allocation's owner may read of its own slots a UTC
// day (getOwn): its whole allocation twice.
const ownDaily = 2 * AllocBytes

// own charges n bytes of an owner's read of its own slots (fix round 4a,
// M1) to the cap's own part, a twentieth of the cap (fix round 4a r2, N7),
// and to the allocation's own budget, ownDaily a day. Readers never touch
// the own part, so they cannot spend what an owner needs to write; one
// allocation takes at most ownDaily of it. The own part's total is on the
// disk with the other three, so a restart does not give it back; so is each
// allocation's use (fix round 4a r4, Q2), so a restart gives back neither
// an owner's budget nor what it spent of its floor.
//
// Each of the live allocations has a floor in the own part (fix round 4a
// r3, P4), as readers have one per page: half the part, shared equally.
// An own read is refused when it would leave the part less than what the
// other allocations have not yet spent of their floors, so one owner (or
// many) reading in a loop cannot stop another from reading its own heads.
func (e *egress) own(now time.Time, alloc string, n, live int64) (charge, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.roll(now)
	_, _, _, part := e.split()
	if e.ownUsed[alloc]+n > ownDaily || e.ownAll+n > part-e.ownKept(alloc, part, live) {
		return charge{}, false
	}
	e.ownUsed[alloc] += n
	e.ownAll += n
	e.charged = true
	e.persist()
	e.persistOwn(alloc)
	return charge{day: e.day, from: paidOwn, alloc: alloc, n: n}, true
}

// ownKept is what the own part keeps for the floors of the live
// allocations other than alloc: each floor is half the part over live, less
// what that allocation spent today. Allocations that read nothing today
// keep their whole floor. Callers hold e.mu.
func (e *egress) ownKept(alloc string, part, live int64) int64 {
	live = max(live, 1)
	floor := part / 2 / live
	kept := (live - 1) * floor // alloc is one of the live ones
	for a, used := range e.ownUsed {
		if a != alloc {
			kept -= min(used, floor)
		}
	}
	return max(kept, 0)
}

// refund gives back n bytes of c that were not sent. A charge from an
// earlier day is not given back: that day's account is closed.
func (e *egress) refund(c charge, n int64) {
	if c.from == paidNone || n <= 0 {
		return
	}
	n = min(n, c.n)
	e.mu.Lock()
	defer e.mu.Unlock()
	if c.day != e.day {
		return
	}
	switch c.from {
	case paidHeads:
		e.headsUsed -= n
	case paidKey:
		e.keyUsed -= n
		if e.keyNet[c.alloc] -= n; e.keyNet[c.alloc] <= 0 {
			delete(e.keyNet, c.alloc)
		}
	case paidIssue:
		e.issueUsed -= n
	case paidOwn:
		if e.ownUsed[c.alloc] -= n; e.ownUsed[c.alloc] <= 0 {
			delete(e.ownUsed, c.alloc)
		}
		e.ownAll -= n
	case paidShared:
		e.shared -= n
	case paidFloor:
		e.floor[c.alloc] -= n
		e.floorAll -= n
	}
}

// Spent reports the day's bytes: heads, shared, and the floor of one
// allocation (by its hex id). For tests and `store status`.
func (s *Store) Spent(allocHex string) (heads, shared, floor int64) {
	e := s.eg
	e.mu.Lock()
	defer e.mu.Unlock()
	e.roll(s.now())
	id, _ := hexID(allocHex)
	return e.headsUsed, e.shared, e.floor[string(id)]
}

// SpentKey is the day's bytes of `tokenkey`. For tests.
func (s *Store) SpentKey() int64 {
	e := s.eg
	e.mu.Lock()
	defer e.mu.Unlock()
	e.roll(s.now())
	return e.keyUsed
}

// SpentIssue is the day's bytes of `issue`. For tests.
func (s *Store) SpentIssue() int64 {
	e := s.eg
	e.mu.Lock()
	defer e.mu.Unlock()
	e.roll(s.now())
	return e.issueUsed
}

// SpentFloors is the day's bytes paid from the floor pool, all pages
// together. For tests.
func (s *Store) SpentFloors() int64 {
	e := s.eg
	e.mu.Lock()
	defer e.mu.Unlock()
	e.roll(s.now())
	return e.floorAll
}

// DailyBytes reads CONCORD_STORE_DAILY_GB: empty is the default, otherwise
// gigabytes above 0 and at most 10000. As for TURN, there is no unlimited.
func DailyBytes(v string) (int64, error) {
	if v == "" {
		return DefaultDailyGB * 1e9, nil
	}
	gb, err := strconv.ParseFloat(v, 64)
	if err != nil || !(gb > 0 && gb <= 10000) {
		return 0, fmt.Errorf("CONCORD_STORE_DAILY_GB=%q is not a number of gigabytes above 0 and at most 10000", v)
	}
	return int64(gb * 1e9), nil
}
