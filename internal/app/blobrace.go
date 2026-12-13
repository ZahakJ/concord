package app

// Fetching a blob from the members who might hold it.
//
// Holders are asked in a race rather than one after another: one that is
// offline, or slow to start, used to hold a picture up for its whole
// fifteen-second allowance before the next was asked. The race starts the
// best-placed holder at once and another every raceStagger while none is
// sending, at most raceWidth at a time; a holder that fails makes room for
// the next immediately. "Sending" is at least raceMovingBytes of the reply
// having arrived within the last raceMoving: a holder that has started its
// answer and keeps it moving is left to finish alone, and one that stalls,
// or trickles slower than that, lets the next start. The first
// answer that passes the caller's check wins and the rest are aborted
// mid-transfer. So a good first holder means one download, however large the
// blob (without the progress rule, anything taking over 250 ms was fetched in
// full from two or three members).
//
// Which holder is best placed comes from a small in-memory record per peer
// (holderScores): one that answered recently, quickly, comes first; then a
// peer on a direct connection; one that has just failed goes last.
//
// The race decides only who is asked and in what order. What counts as an
// answer is unchanged and lives with the caller: the bytes must hash to the
// blob ID (attachmentCiphertext).

import (
	"context"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

const (
	raceWidth   = 3
	raceStagger = 250 * time.Millisecond
	// An attempt that has received another raceMovingBytes of its reply
	// within raceMoving is sending, and holds off the next holder: 16 KiB/s,
	// far below any link a picture is worth waiting on, far above a trickle.
	raceMoving      = time.Second
	raceMovingBytes = 16 << 10
	// How long a holder may take to start answering (net.RequestAttachment
	// then lets a large blob take as long as it keeps moving).
	raceStartWithin = 15 * time.Second
)

// raceFetch asks one holder for the blob. ctx bounds the start; abort, when
// done, stops the transfer at once; progress is called with the count
// whenever bytes of the reply arrive.
type raceFetch func(ctx, abort context.Context, p peer.ID, progress func(n int)) ([]byte, error)

// raceBlob asks peers, in order, as described above, and returns the first
// answer ok accepts with the peer that gave it. Every attempt is reported to
// scores (nil for none). It returns errNotFound when every peer has failed,
// and ctx's error if ctx ends first. It does not wait for aborted attempts to
// unwind; each ends on its own once its stream is reset.
func raceBlob(ctx context.Context, peers []peer.ID, fetch raceFetch, ok func([]byte) bool, scores *holderScores, width int, stagger time.Duration) ([]byte, peer.ID, error) {
	if len(peers) == 0 {
		return nil, "", errNotFound
	}
	abort, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		i   int
		p   peer.ID
		ct  []byte
		err error
		d   time.Duration
	}
	results := make(chan result, len(peers)) // buffered: a loser never blocks
	next, active := 0, 0
	// When each attempt last completed another raceMovingBytes of its reply
	// (unix nanos, 0 = not yet), by attempt index. Written by the attempts,
	// read by the ticker.
	moved := make([]atomic.Int64, len(peers))
	live := make([]bool, len(peers))
	start := func() {
		i := next
		p := peers[i]
		next++
		active++
		live[i] = true
		go func() {
			t0 := time.Now()
			sctx, scancel := context.WithTimeout(abort, raceStartWithin)
			defer scancel()
			got := 0 // only this attempt's goroutine calls progress
			ct, err := fetch(sctx, abort, p, func(n int) {
				if (got+n)/raceMovingBytes > got/raceMovingBytes {
					moved[i].Store(time.Now().UnixNano())
				}
				got += n
			})
			if err == nil && (len(ct) == 0 || !ok(ct)) {
				err = errNotFound
			}
			results <- result{i, p, ct, err, time.Since(t0)}
		}()
	}
	// sending: some live attempt has received bytes within raceMoving.
	sending := func() bool {
		now := time.Now().UnixNano()
		for i := range next {
			if t := moved[i].Load(); live[i] && t != 0 && now-t < int64(raceMoving) {
				return true
			}
		}
		return false
	}
	start()
	tick := time.NewTicker(stagger)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, "", ctx.Err()
		case <-tick.C:
			if next < len(peers) && active < width && !sending() {
				start()
			}
		case r := <-results:
			active--
			live[r.i] = false
			if r.err == nil {
				scores.note(r.p, true, r.d)
				return r.ct, r.p, nil
			}
			if abort.Err() == nil {
				scores.note(r.p, false, r.d)
			}
			if next < len(peers) {
				start() // a failure makes room at once
			} else if active == 0 {
				return nil, "", errNotFound
			}
		}
	}
}

// holderScores is the in-memory record of how each peer has answered blob
// requests. Nothing here is persisted or sent.
type holderScores struct {
	mu sync.Mutex
	m  map[peer.ID]*holderScore
}

type holderScore struct {
	lastOK   time.Time
	lastFail time.Time
	latency  time.Duration // smoothed time to a complete answer
}

const holderMemory = 10 * time.Minute

func (h *holderScores) note(p peer.ID, ok bool, d time.Duration) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.m == nil {
		h.m = map[peer.ID]*holderScore{}
	}
	s := h.m[p]
	if s == nil {
		s = &holderScore{}
		h.m[p] = s
	}
	now := time.Now()
	if ok {
		s.lastOK = now
		if s.latency == 0 {
			s.latency = d
		} else {
			s.latency = (s.latency*3 + d) / 4
		}
	} else {
		s.lastFail = now
	}
}

// order sorts peers best first: answered recently (fastest first), then on a
// direct connection, then the rest, and last any that failed recently
// without answering since. The sort is stable, so ties keep the caller's
// order.
func (h *holderScores) order(peers []peer.ID, direct func(peer.ID) bool) []peer.ID {
	now := time.Now()
	type ranked struct {
		p    peer.ID
		tier int
		lat  time.Duration
	}
	rs := make([]ranked, len(peers))
	if h != nil {
		h.mu.Lock()
	}
	for i, p := range peers {
		r := ranked{p: p, tier: 2}
		var s *holderScore
		if h != nil && h.m != nil {
			s = h.m[p]
		}
		switch {
		case s != nil && now.Sub(s.lastFail) < holderMemory && s.lastFail.After(s.lastOK):
			r.tier = 3
		case s != nil && now.Sub(s.lastOK) < holderMemory:
			r.tier, r.lat = 0, s.latency
		case direct != nil && direct(p):
			r.tier = 1
		}
		rs[i] = r
	}
	if h != nil {
		h.mu.Unlock()
	}
	sort.SliceStable(rs, func(i, j int) bool {
		if rs[i].tier != rs[j].tier {
			return rs[i].tier < rs[j].tier
		}
		return rs[i].lat < rs[j].lat
	})
	out := make([]peer.ID, len(rs))
	for i, r := range rs {
		out[i] = r.p
	}
	return out
}
