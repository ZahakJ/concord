package store

import (
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

func TestUnprotectedFlagRoundTrip(t *testing.T) {
	s, _ := openTestStore(t)
	a := domain.Message{ID: "a", ChannelID: "c", Sender: make([]byte, 32), Content: "x", Sent: time.Unix(1, 0), Unprotected: true}
	b := domain.Message{ID: "b", ChannelID: "c", Sender: make([]byte, 32), Content: "y", Sent: time.Unix(2, 0)}
	for _, m := range []domain.Message{a, b} {
		if _, err := s.SaveMessage(m); err != nil {
			t.Fatal(err)
		}
	}
	got, _, err := s.MessageByID("a")
	if err != nil || !got.Unprotected {
		t.Fatal("the flag did not survive a save")
	}
	if got, _, _ := s.MessageByID("b"); got.Unprotected {
		t.Fatal("a sealed row came back unprotected")
	}
	ms, err := s.Messages("c", 10)
	if err != nil || len(ms) != 2 {
		t.Fatal(err)
	}
	for _, m := range ms {
		if m.Unprotected != (m.ID == "a") {
			t.Fatalf("row %s: unprotected %v", m.ID, m.Unprotected)
		}
	}
	if n, _ := s.UnprotectedCount("c"); n != 1 {
		t.Fatalf("count %d", n)
	}
	if err := s.PurgeChannel("c"); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.UnprotectedCount("c"); n != 0 {
		t.Fatal("a purge left the flags")
	}
}
