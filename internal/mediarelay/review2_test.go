package mediarelay

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
)

// One gated peer that is in no call opens streams and never sends a first
// frame: it holds every pending slot, and a member's grant is reset.
func TestReview2PendingSlotsHeldByOnePeer(t *testing.T) {
	r := newRig(t)
	_, member := r.phone(t, true)
	lurker, _ := r.phone(t, false) // passes Gate, admitted to nothing
	var held []network.Stream
	for i := 0; i < maxPending; i++ {
		st, err := lurker.NewStream(context.Background(), r.desk.ID(), Protocol)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		if _, err := st.Write([]byte{0}); err != nil { // half a length prefix
			t.Fatal(err)
		}
		held = append(held, st)
	}
	defer func() {
		for _, st := range held {
			_ = st.Reset()
		}
	}()
	time.Sleep(300 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := member.Grant(ctx, r.desk.ID(), testChannel); err != nil {
		t.Fatalf("BUG: a call member's grant fails while a non-member idles on %d streams: %v", maxPending, err)
	}
}

// A connection that keeps asking for allocations is cut once it has asked
// more often than any TURN client does on one connection.
func TestAllocateChurnCut(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c := &conn{Conn: a}
	alloc := make([]byte, 20) // an Allocate request with no attributes
	binary.BigEndian.PutUint16(alloc, 0x0003)
	go func() {
		for i := 0; i <= maxAllocRequestsPerConn; i++ {
			if _, err := b.Write(alloc); err != nil {
				return
			}
		}
	}()
	buf := make([]byte, 64)
	for i := 0; i < maxAllocRequestsPerConn; i++ {
		if n, err := c.Read(buf); err != nil || n != len(alloc) {
			t.Fatalf("request %d: %d, %v", i, n, err)
		}
	}
	if _, err := c.Read(buf); !errors.Is(err, errAllocChurn) {
		t.Fatalf("request %d read: %v, want errAllocChurn", maxAllocRequestsPerConn+1, err)
	}
}
