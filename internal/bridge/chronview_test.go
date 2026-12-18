package bridge

import (
	"errors"
	"fmt"
	"testing"

	appsvc "github.com/ZahakJ/concord/internal/app"
)

// TestChronicleUnavailableIsAState pins the archive page nobody connected
// holds. It used to cross the bridge as an error, and the feed showed its raw
// text as a toast over an empty timeline, although nothing was wrong: the page
// exists and its holder was offline. It is a state the feed waits on.
func TestChronicleUnavailableIsAState(t *testing.T) {
	wrapped := fmt.Errorf("fetch: %w", appsvc.ErrChronicleUnavailable)
	v, err := chronicleMessagesView(nil, wrapped)
	if err != nil {
		t.Fatalf("an unreachable page came back as an error: %v", err)
	}
	if !v.Unavailable || v.Metered || len(v.Messages) != 0 {
		t.Fatalf("view = %+v, want Unavailable only", v)
	}

	if v, err := chronicleMessagesView(nil, appsvc.ErrChronicleMetered); err != nil || !v.Metered || v.Unavailable {
		t.Fatalf("metered: view %+v, err %v", v, err)
	}
	damaged := errors.New("app: archive page does not decrypt")
	if _, err := chronicleMessagesView(nil, damaged); !errors.Is(err, damaged) {
		t.Fatalf("a real failure was swallowed: %v", err)
	}
	rows := []appsvc.ChronicleMessageView{{ID: "m1"}}
	if v, err := chronicleMessagesView(rows, nil); err != nil || len(v.Messages) != 1 || v.Unavailable {
		t.Fatalf("a page: view %+v, err %v", v, err)
	}
}
