package httpapi

import (
	"context"
	"testing"

	"github.com/ZahakJ/concord/internal/bridge"
)

// A call's signalling goes to the page holding the call and no other: the
// page that answers the far side's offer is the page the audio goes to, and
// with every page of the node answering, the call's audio went to whichever
// one won — often a tab nobody was looking at. Events with no addressee still
// reach every page.
func TestSignallingReachesOnlyThePageHoldingTheCall(t *testing.T) {
	b := bridge.New(context.Background())
	s := NewWith(b, false)
	holder, other := make(chan sseEvent, 4), make(chan sseEvent, 4)
	s.addClient(holder, "tab-1")
	s.addClient(other, "tab-2")

	s.send(sseEvent{"voice-signal", "offer"}, []string{"tab-1"})
	if len(holder) != 1 || len(other) != 0 {
		t.Fatalf("signalling for tab-1 reached holder=%d other=%d", len(holder), len(other))
	}
	s.broadcast(sseEvent{"message", "hi"})
	if len(holder) != 2 || len(other) != 1 {
		t.Fatalf("a broadcast reached holder=%d other=%d", len(holder), len(other))
	}
}
