package httpapi

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A stream opens the moment it is dialled, before anything has happened to
// report: the page learns it is connected again from that, and fetches what
// it missed. Held until the first event, a redial into a quiet node stayed
// "connecting" indefinitely and the page never caught up.
func TestEventStreamAnswersBeforeAnyEvent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := New(ctx, false, WithAuthToken("tok"))
	ts := httptest.NewServer(http.HandlerFunc(s.HandleEvents))
	defer ts.Close()

	rctx, rcancel := context.WithTimeout(ctx, 3*time.Second)
	defer rcancel()
	req, _ := http.NewRequestWithContext(rctx, http.MethodGet, ts.URL+"/events?token=tok", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("no answer before the first event: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("status %d, content type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || line[0] != ':' {
		t.Fatalf("first line %q (%v), want an SSE comment", line, err)
	}
}

// A stream that had to drop events (a burst bigger than its buffer, sent to a
// page that is not reading) says so once it has caught up, so the page reads
// again what it shows instead of keeping the few rows that got through.
func TestEventStreamSaysWhenItDropped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := New(ctx, false, WithAuthToken("tok"))
	ts := httptest.NewServer(http.HandlerFunc(s.HandleEvents))
	defer ts.Close()

	rctx, rcancel := context.WithTimeout(ctx, 5*time.Second)
	defer rcancel()
	req, _ := http.NewRequestWithContext(rctx, http.MethodGet, ts.URL+"/events?token=tok", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	r := bufio.NewReader(resp.Body)
	if _, err := r.ReadString('\n'); err != nil { // the opening comment
		t.Fatal(err)
	}
	// The stream is registered once it has answered; fill its buffer and
	// then some while nothing on the other end reads, under the lock so the
	// writer cannot drain in between.
	s.mu.Lock()
	var ch chan sseEvent
	for c := range s.clients {
		ch = c
	}
	s.mu.Unlock()
	if ch == nil {
		t.Fatal("no stream registered")
	}
	s.mu.Lock()
	for i := 0; i < cap(ch)+20; i++ {
		select {
		case ch <- sseEvent{"message", i}:
		default:
			s.lossy[ch] = true
		}
	}
	s.mu.Unlock()
	got, lost := 0, false
	for !lost {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("after %d events: %v", got, err)
		}
		switch line {
		case "event: message\n":
			got++
		case "event: events-lost\n":
			lost = true
		}
	}
	// What the buffer held (the writer may take one while it is filled).
	if got < cap(ch) || got >= cap(ch)+20 {
		t.Fatalf("%d events before the notice, want about the %d the buffer held", got, cap(ch))
	}
	// Said once: a quiet stream after it carries no second notice.
	s.broadcast(sseEvent{"message", "after"})
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "event: events-lost\n" {
			t.Fatal("the notice came twice")
		}
		if line == "event: message\n" {
			break
		}
	}
}
