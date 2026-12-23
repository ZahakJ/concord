package pagestore

import (
	"fmt"
	"strconv"
	"sync"
	"time"
)

// egress is the day's account of bytes served, on the model of the TURN
// relay's daily budget (cmd/rendezvous/turn.go): a UTC day, a cap with no
// unlimited setting.
//
// The cap is split (SOCIAL.md §3.3): a tenth for `heads`; of the rest, half
// is first come (shared) and half is the floor pool, divided equally into a
// floor per live allocation. A `get` is paid from the shared half while it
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
// The day's three totals survive a restart (fix check 2a, finding 4). A
// clean stop (Close) writes them exactly, refunds included, so a store
// restarted any number of times counts what it served and nothing more.
// While it runs, the disk holds for each total a mark a step (a hundredth
// of its part, never past the part) above what is spent, written when the
// spending passes the old mark, so a store that dies without Close starts
// from the marks: it errs by at most a step a total, toward refusing, and
// only for a run that spent past its loaded mark. A start that spends
// nothing writes nothing. Each allocation's own floor spending is not
// kept: after a restart a page's floor is whole again, and the pool's
// total still holds.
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
	marks     [3]int64         // heads, shared, floors: what the disk covers
	charged   bool             // this store has charged a reply since it opened
	save      func(day int64, marks [3]int64) error
}

// Where a charge was paid from.
const (
	paidNone = iota
	paidHeads
	paidShared
	paidFloor
	paidKey
	paidIssue
)

// charge is one reply's payment, to give back what was not sent.
type charge struct {
	day   int64
	from  int
	alloc string // the allocation (paidFloor), or the address key (paidKey)
	n     int64
}

func newEgress(cap int64) *egress {
	return &egress{cap: cap, floor: map[string]int64{}, keyNet: map[string]int64{}}
}

func (e *egress) split() (heads, shared, floorPool int64) {
	heads = e.cap / 10
	rest := e.cap - heads
	shared = rest / 2
	return heads, shared, rest - shared
}

func (e *egress) roll(now time.Time) {
	if d := now.UTC().Unix() / 86400; d != e.day {
		e.day, e.headsUsed, e.shared, e.floorAll, e.keyUsed, e.issueUsed = d, 0, 0, 0, 0, 0
		e.marks = [3]int64{}
		clear(e.floor)
		clear(e.keyNet)
	}
}

// load starts the day from the disk, if it is today's: the exact totals
// of a clean stop, or the marks of a run that died. Each is held to its
// part.
func (e *egress) load(now time.Time, day int64, marks [3]int64) {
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
	e.headsUsed, e.shared, e.floorAll = marks[0], marks[1], marks[2]
	e.marks = marks
}

func (e *egress) parts() [3]int64 {
	h, sh, pool := e.split()
	return [3]int64{h, sh, pool}
}

func (e *egress) used() [3]int64 { return [3]int64{e.headsUsed, e.shared, e.floorAll} }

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
}

// get charges n bytes read from allocation alloc, of live allocations in
// all, or refuses and charges nothing.
func (e *egress) get(now time.Time, alloc string, n, live int64) (charge, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.roll(now)
	_, sharedCap, pool := e.split()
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
	headsCap, _, _ := e.split()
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
