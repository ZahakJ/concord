package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// sendOver answers like a holder sending size bytes in 64 KiB chunks spread
// evenly over d, reporting each chunk to progress, unless aborted first.
func sendOver(abort context.Context, progress func(int), size int, d time.Duration) ([]byte, error) {
	const step = 64 << 10
	chunks := (size + step - 1) / step
	for i := 0; i < chunks; i++ {
		select {
		case <-time.After(d / time.Duration(chunks)):
			progress(min(step, size-i*step))
		case <-abort.Done():
			return nil, abort.Err()
		}
	}
	return []byte("blob"), nil
}

// Review repro (B1): three good holders and a blob that takes a second to
// arrive. The first holder is visibly sending the whole time, so it is the
// only one asked; before the progress rule all three sent the whole blob.
func TestBlobRaceRvGoodFirstHolderAskedAlone(t *testing.T) {
	var started atomic.Int32
	fetch := func(ctx, abort context.Context, p peer.ID, progress func(int)) ([]byte, error) {
		started.Add(1)
		return sendOver(abort, progress, 5<<20, time.Second) // 5 MiB on a 40 Mbit link
	}
	ct, _, err := raceBlob(context.Background(), []peer.ID{"a", "b", "c"}, fetch, func([]byte) bool { return true }, nil, raceWidth, raceStagger)
	if err != nil || string(ct) != "blob" {
		t.Fatalf("got %q, %v", ct, err)
	}
	if n := started.Load(); n != 1 {
		t.Errorf("a healthy first holder was sending, yet %d holders were asked for the whole blob", n)
	}
}

// A holder that starts sending and then stalls lets the next one start once
// it has been silent for raceMoving; the next one's answer wins.
func TestBlobRaceRvStalledSenderLetsNextStart(t *testing.T) {
	var asked atomic.Int32
	fetch := func(ctx, abort context.Context, p peer.ID, progress func(int)) ([]byte, error) {
		asked.Add(1)
		if p == "stalls" {
			progress(4)
			progress(64 << 10)
			<-abort.Done()
			return nil, abort.Err()
		}
		return []byte("blob"), nil
	}
	t0 := time.Now()
	ct, p, err := raceBlob(context.Background(), []peer.ID{"stalls", "good"}, fetch, func([]byte) bool { return true }, nil, raceWidth, raceStagger)
	if err != nil || string(ct) != "blob" || p != "good" {
		t.Fatalf("got %q from %q, %v", ct, p, err)
	}
	if d := time.Since(t0); d < raceMoving || d > raceMoving+2*time.Second {
		t.Errorf("the next holder started after %v; want just over %v", d, raceMoving)
	}
}

// A holder trickling well under raceMovingBytes a second does not count as
// sending: the stagger runs as if it had not answered.
func TestBlobRaceRvTrickleDoesNotHold(t *testing.T) {
	fetch := func(ctx, abort context.Context, p peer.ID, progress func(int)) ([]byte, error) {
		if p == "trickle" {
			for {
				select {
				case <-time.After(50 * time.Millisecond):
					progress(64)
				case <-abort.Done():
					return nil, abort.Err()
				}
			}
		}
		return []byte("blob"), nil
	}
	t0 := time.Now()
	_, p, err := raceBlob(context.Background(), []peer.ID{"trickle", "good"}, fetch, func([]byte) bool { return true }, nil, raceWidth, raceStagger)
	if err != nil || p != "good" {
		t.Fatalf("got %q, %v", p, err)
	}
	if d := time.Since(t0); d > raceStagger+500*time.Millisecond {
		t.Errorf("a trickle held off the next holder for %v", d)
	}
}

// Review probe: a wrong answer racing a right one, many times, under -race;
// the wrong ones report progress too, so they also hold the stagger.
func TestBlobRaceRvWrongNeverWins(t *testing.T) {
	for i := 0; i < 300; i++ {
		fetch := func(ctx, abort context.Context, p peer.ID, progress func(int)) ([]byte, error) {
			progress(raceMovingBytes)
			if p == "good" {
				return []byte("good"), nil
			}
			return []byte("evil"), nil
		}
		peers := []peer.ID{"e1", "good", "e2", "e3"}
		if i%2 == 0 {
			peers = []peer.ID{"good", "e1", "e2"}
		}
		ct, p, err := raceBlob(context.Background(), peers, fetch, func(b []byte) bool { return string(b) == "good" }, &holderScores{}, 3, time.Microsecond)
		if err != nil || string(ct) != "good" || p != "good" {
			t.Fatalf("round %d: %q from %q, %v", i, ct, p, err)
		}
	}
}
