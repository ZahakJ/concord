package mailbox

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
)

// The census counts boxes past the envelope and byte thresholds, the
// mailboxes used in 48 hours, and what the store holds, in the same pass as
// GC: an expired envelope is neither held nor counted.
func TestGCCensusCountsCrowdedAndHeavyBoxes(t *testing.T) {
	s := New()
	for _, mid := range []string{"crowded", "heavy", "small", "idle"} {
		s.Register(mid)
	}
	for i := 0; i < CrowdedEnvelopes+1; i++ {
		s.Deposit("crowded", "dep"+strconv.Itoa(i), []byte("x"), time.Hour)
	}
	big := make([]byte, 60<<10)
	for i := 0; i < 13; i++ { // 780 KiB
		s.Deposit("heavy", "dep", big, time.Hour)
	}
	s.Deposit("small", "dep", []byte("x"), time.Hour)
	s.Deposit("small", "dep", []byte("gone"), time.Nanosecond)
	s.mu.Lock()
	s.registered["idle"] = time.Now().Add(-72 * time.Hour)
	s.mu.Unlock()
	time.Sleep(time.Millisecond)

	c := s.GCCensus()
	want := Census{
		Mailboxes: 3, Envelopes: CrowdedEnvelopes + 1 + 13 + 1,
		Bytes:   CrowdedEnvelopes + 1 + 13*len(big) + 1,
		Crowded: 1, Heavy: 1, Registered48h: 3,
	}
	if c != want {
		t.Fatalf("census %+v, want %+v", c, want)
	}
}

// The census hook is called once when the mailbox starts, without waiting
// for the first ten-minute tick.
func TestOnCensusFiresAtStart(t *testing.T) {
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan Census, 1)
	NewService(New()).OnCensus(func(c Census) { got <- c }).Attach(ctx, h)
	select {
	case c := <-got:
		if c != (Census{}) {
			t.Fatalf("an empty store's census is %+v", c)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no census at start")
	}
}
