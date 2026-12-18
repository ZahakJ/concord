package app

import (
	"bytes"
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// fakeHolders answers per peer: "hang" never answers until aborted, "slow"
// answers after 600 ms, "fast" after 40 ms, "bad" quickly with wrong bytes,
// "none" quickly with nothing.
func fakeHolders(kinds map[peer.ID]string, good []byte, started *atomic.Int32) raceFetch {
	return func(ctx, abort context.Context, p peer.ID, _ func(int)) ([]byte, error) {
		started.Add(1)
		wait := func(d time.Duration) error {
			select {
			case <-time.After(d):
				return nil
			case <-abort.Done():
				return abort.Err()
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		switch kinds[p] {
		case "hang":
			<-abort.Done()
			return nil, abort.Err()
		case "slow":
			if err := wait(600 * time.Millisecond); err != nil {
				return nil, err
			}
			return good, nil
		case "fast":
			if err := wait(40 * time.Millisecond); err != nil {
				return nil, err
			}
			return good, nil
		case "bad":
			return []byte("not it"), nil
		}
		return nil, nil
	}
}

func settleGoroutines(t *testing.T, base int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > base && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > base {
		t.Fatalf("goroutines leaked: %d, was %d", n, base)
	}
}

// One holder that hangs and one that is slow, ahead of a fast one: the fast
// one's answer arrives in well under a second (it used to wait out the
// hanging holder's fifteen seconds first), the losers are aborted, and no
// goroutine is left behind.
func TestRaceBlobHangSlowFast(t *testing.T) {
	base := runtime.NumGoroutine()
	good := []byte("the blob")
	ok := func(b []byte) bool { return bytes.Equal(b, good) }
	kinds := map[peer.ID]string{"h": "hang", "s": "slow", "f": "fast"}
	var started atomic.Int32
	var scores holderScores
	t0 := time.Now()
	ct, from, err := raceBlob(context.Background(), []peer.ID{"h", "s", "f"}, fakeHolders(kinds, good, &started), ok, &scores, raceWidth, raceStagger)
	took := time.Since(t0)
	if err != nil || from != "f" || !bytes.Equal(ct, good) {
		t.Fatalf("got %q from %q, %v", ct, from, err)
	}
	// Started at 2 x stagger (500 ms), answered 40 ms later.
	if took > 900*time.Millisecond {
		t.Fatalf("first verified answer took %v", took)
	}
	settleGoroutines(t, base)

	// Next time the fast holder is asked first and alone.
	order := scores.order([]peer.ID{"h", "s", "f"}, nil)
	if order[0] != "f" {
		t.Fatalf("order %v: the holder that answered goes first", order)
	}
	started.Store(0)
	t0 = time.Now()
	if _, from, err := raceBlob(context.Background(), order, fakeHolders(kinds, good, &started), ok, &scores, raceWidth, raceStagger); err != nil || from != "f" {
		t.Fatalf("second race: %q %v", from, err)
	}
	if took := time.Since(t0); took > 200*time.Millisecond || started.Load() != 1 {
		t.Fatalf("second race took %v and asked %d holders", took, started.Load())
	}
	settleGoroutines(t, base)
}

// Wrong bytes and empty answers are not answers: the race moves on at once,
// and ends with errNotFound when nobody has the blob.
func TestRaceBlobRejectsAndEnds(t *testing.T) {
	base := runtime.NumGoroutine()
	good := []byte("the blob")
	ok := func(b []byte) bool { return bytes.Equal(b, good) }
	var started atomic.Int32
	kinds := map[peer.ID]string{"b": "bad", "n": "none", "f": "fast"}
	var scores holderScores
	t0 := time.Now()
	_, from, err := raceBlob(context.Background(), []peer.ID{"b", "n", "f"}, fakeHolders(kinds, good, &started), ok, &scores, raceWidth, raceStagger)
	if err != nil || from != "f" {
		t.Fatalf("got from %q, %v", from, err)
	}
	if took := time.Since(t0); took > 300*time.Millisecond {
		t.Fatalf("failures should make room at once; took %v", took)
	}
	if o := scores.order([]peer.ID{"b", "n", "f"}, nil); o[0] != "f" || o[2] != "n" && o[2] != "b" {
		t.Fatalf("order %v: failed holders go last", o)
	}
	_, _, err = raceBlob(context.Background(), []peer.ID{"b", "n"}, fakeHolders(kinds, good, &started), ok, nil, raceWidth, raceStagger)
	if !errors.Is(err, errNotFound) {
		t.Fatalf("nobody has it: %v", err)
	}
	if _, _, err := raceBlob(context.Background(), nil, nil, ok, nil, raceWidth, raceStagger); !errors.Is(err, errNotFound) {
		t.Fatalf("no holders: %v", err)
	}
	settleGoroutines(t, base)
}

// At most raceWidth holders are asked at once, and a cancelled caller gets
// its context's error with every attempt aborted.
func TestRaceBlobWidthAndCancel(t *testing.T) {
	base := runtime.NumGoroutine()
	kinds := map[peer.ID]string{"1": "hang", "2": "hang", "3": "hang", "4": "hang", "5": "hang"}
	var started atomic.Int32
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_, _, err := raceBlob(ctx, []peer.ID{"1", "2", "3", "4", "5"}, fakeHolders(kinds, nil, &started), func([]byte) bool { return true }, nil, raceWidth, raceStagger)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
	if n := started.Load(); n != raceWidth {
		t.Fatalf("%d holders asked at once, want %d", n, raceWidth)
	}
	settleGoroutines(t, base)
}

// A direct connection ranks above an unknown peer; ties keep their order.
func TestHolderOrderPrefersDirect(t *testing.T) {
	var scores holderScores
	o := scores.order([]peer.ID{"a", "b", "c"}, func(p peer.ID) bool { return p == "c" })
	if o[0] != "c" || o[1] != "a" || o[2] != "b" {
		t.Fatalf("order %v", o)
	}
}
