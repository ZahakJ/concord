package store

import (
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// The inbox scan marks a row that carries a bridge's origin, so the app can
// refuse it a mention (review 21, E5).
func TestInboxMarksMirroredRows(t *testing.T) {
	s, _ := openTestStore(t)
	at := time.Now().Add(-time.Minute)
	plain := domain.Message{ID: "m1", ChannelID: "c1", Sender: []byte("alice"), Name: "alice", Content: "@ada hi", Sent: at}
	mirrored := domain.Message{ID: "m2", ChannelID: "c1", Sender: []byte("bridge"), Name: "bridge", Content: "@ada hi",
		Sent: at.Add(time.Second), Origin: []byte(`{"net":"discord"}`)}
	for _, m := range []domain.Message{plain, mirrored} {
		if _, err := s.SaveMessage(m); err != nil {
			t.Fatal(err)
		}
	}
	hits, err := s.InboxCandidates([]byte("ada"), []string{"@ada"}, 0, 0, 10)
	if err != nil || len(hits) != 2 {
		t.Fatalf("%d hits, %v", len(hits), err)
	}
	for _, h := range hits {
		if h.Mirrored != (h.ID == "m2") {
			t.Fatalf("row %s marked mirrored=%v", h.ID, h.Mirrored)
		}
	}
}
