package discord

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// Review 20 of the Discord client (S2): D1 to D5, each a repro at 84dde873.

// D5. A Token held by value in a struct's unexported field prints as an
// address, never the token: fmt cannot call its methods there.
func TestReview20ATokenInAStructFieldDoesNotPrint(t *testing.T) {
	tok, _ := ParseToken(fakeToken)
	type runner struct {
		name string
		tok  Token
	}
	for _, s := range []string{fmt.Sprintf("%+v", runner{"bridge", tok}), fmt.Sprintf("%#v", runner{"bridge", tok}), fmt.Sprintf("%v", []Token{tok})} {
		if strings.Contains(s, fakeToken) || strings.Contains(s, strings.SplitN(fakeToken, ".", 3)[2]) {
			t.Fatalf("a Token in a struct field printed: %s", s)
		}
	}
}

// D1. A dispatch past the frame cap is skipped, not replayed on every
// resume: the stream goes on, on the same session.
func TestReview20AnOversizedDispatchIsSkipped(t *testing.T) {
	w := newWorld(t)
	// A long beat: the ACK queues behind the 8 MiB frame, and under the race
	// detector on a slow runner reading that frame took longer than two
	// one-second beats, so the heartbeat called the connection a zombie and
	// resumed. Discord's own interval is about 41 s.
	w.f.SetHeartbeat(30 * time.Second)
	s := w.stream(t)
	waitConnected(t, w)
	dispatch(w, "1500000000000000001", "before")
	waitFor(t, "the first message", func() bool { return len(s.contents()) == 1 })
	w.f.Dispatch("GUILD_CREATE", map[string]string{"id": "1200000000000000001", "pad": strings.Repeat("x", maxFrameBytes)})
	dispatch(w, "1500000000000000002", "after")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(s.contents()) < 2 {
		time.Sleep(20 * time.Millisecond)
	}
	if got := strings.Join(s.contents(), ","); got != "before,after" {
		t.Fatalf("after one oversized GUILD_CREATE: delivered %q, %d reconnects", got, strings.Count(w.logText(), "reconnecting in"))
	}
	if ids, res := w.f.Counts(); ids != 1 || res != 0 {
		t.Fatalf("an oversized frame cost the connection: %d identifies, %d resumes", ids, res)
	} // The runner is told which guild it missed, to fetch it over REST.
	s.mu.Lock()
	defer s.mu.Unlock()
	var skipped []Event
	for _, e := range s.events {
		if e.Skipped {
			skipped = append(skipped, e)
		}
	}
	if len(skipped) != 1 || skipped[0].Type != "GUILD_CREATE" || skipped[0].GuildID != "1200000000000000001" || skipped[0].Data != nil {
		t.Fatalf("the skipped frame was reported as %+v", skipped)
	}
}

// The skimmer keeps the sequence, the name and the guild whatever the key
// order, and refuses what is not a dispatch.
func TestSkimFrame(t *testing.T) {
	pad := strings.Repeat("z", 1000)
	cases := []struct {
		in    string
		ok    bool
		seq   int64
		guild string
	}{
		{`{"t":"GUILD_CREATE","s":7,"op":0,"d":{"id":"1200000000000000001","channels":[{"name":"` + pad + `"}]}}`, true, 7, "1200000000000000001"},
		{`{"d":{"members":[1,2,{"a":"}"}],"id":"1200000000000000002"},"op":0,"s":8,"t":"GUILD_CREATE"}`, true, 8, "1200000000000000002"},
		{`{"op":0,"s":9,"t":"MESSAGE_CREATE","d":{"id":"1500000000000000001","guild_id":"1200000000000000003","content":"a\"b"}}`, true, 9, "1200000000000000003"},
		{`{"op":0,"s":9,"t":"MESSAGE_CREATE","d":{"id":"1500000000000000001"}}`, true, 9, ""},
		{`{"op":0,"s":10,"t":"X","d":null}`, true, 10, ""},
		{`{"op":11,"d":null}`, false, 0, ""},
		{`{"op":0,"t":"X","d":{}}`, false, 0, ""},
		{`{"op":0,"s":1,"t":"lower","d":{}}`, false, 0, ""},
		{`{"op":0,"s":1,"t":"X","d":{"a":[}`, false, 0, ""},
		{`{"op":0,"s":1,"t":"X","d":{}}x`, false, 0, ""},
		{`{"op":0,"s":1,"t":"X","d":{"a":"` + "\x01" + `"}} `, false, 0, ""},
	}
	for _, c := range cases {
		f, err := skimFrame(strings.NewReader(c.in))
		if (err == nil) != c.ok {
			t.Fatalf("skim %.80q: %v, want ok=%v", c.in, err, c.ok)
		}
		if err == nil && (*f.S != c.seq || f.guild != c.guild || !f.skipped) {
			t.Fatalf("skim %.80q: seq %d guild %q", c.in, *f.S, f.guild)
		}
	}
}

func ownServer(t *testing.T, h http.HandlerFunc) (*httptest.Server, *Client) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	tok, _ := ParseToken(fakeToken)
	c := newClient(tok, srv.URL+"/api/v10", func(h string) bool { return h == "127.0.0.1" }, roots)
	c.backoffMin, c.backoffMax = 20*time.Millisecond, 200*time.Millisecond
	c.minBeatMS = 10
	c.anyPort = true
	c.SetLogger(func(string, ...any) {})
	return srv, c
}

// D3. A 429 that names no wait waits at least the floor before each retry.
func TestReview20A429WithNoWaitHasAFloor(t *testing.T) {
	var n atomic.Int64
	_, c := ownServer(t, func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.WriteHeader(429)
		_, _ = w.Write([]byte(`{"message":"You are being rate limited."}`))
	})
	c.rateFloor = 100 * time.Millisecond
	c.maxAttempts = 4
	start := time.Now()
	_, err := c.Me(context.Background())
	if el := time.Since(start); el < 3*c.rateFloor {
		t.Fatalf("%d requests in %v, all 429 (%v): no floor between them", n.Load(), el, err)
	}
}

// D2. A resume address that does not answer is given up after a few tries:
// the session is dropped, /gateway/bot asked again, and the client
// identifies afresh.
func TestReview20ADeadResumeAddressIsGivenUp(t *testing.T) {
	var asks, idents atomic.Int64
	var srvURL atomic.Value
	up := websocket.Upgrader{}
	_, c := ownServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v10/gateway/bot" {
			asks.Add(1)
			host := strings.TrimPrefix(srvURL.Load().(string), "https://")
			_ = json.NewEncoder(w).Encode(map[string]any{"url": "wss://" + host, "shards": 1,
				"session_start_limit": map[string]int{"total": 1000, "remaining": 999, "reset_after": 1000, "max_concurrency": 1}})
			return
		}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		_ = ws.WriteJSON(map[string]any{"op": 10, "d": map[string]int{"heartbeat_interval": 41250}})
		if _, _, err := ws.ReadMessage(); err != nil {
			return
		}
		idents.Add(1)
		_ = ws.WriteJSON(map[string]any{"op": 0, "s": 1, "t": "READY", "d": map[string]any{
			"session_id": "abc", "resume_gateway_url": "wss://127.0.0.1:1",
			"user": map[string]any{"id": "1100000000000000001", "username": "Concord Bridge", "bot": true}}})
		time.Sleep(100 * time.Millisecond)
	})
	srvURL.Store(strings.TrimSuffix(c.apiBase, "/api/v10"))
	c.identifyGap = 10 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_ = c.Stream(ctx, BridgeIntents, nil, nil)
	if asks.Load() < 2 || idents.Load() < 2 {
		t.Fatalf("in 4s with a dead resume address: asked /gateway/bot %d times, identified %d times", asks.Load(), idents.Load())
	}
}

// D4. A session that dies right after READY does not reset the backoff, so
// identifies slow down instead of coming every identify gap.
func TestReview20ASessionThatDiesAfterReadyBacksOff(t *testing.T) {
	w := newWorld(t)
	w.c.identifyGap = 10 * time.Millisecond
	w.c.backoffMin, w.c.backoffMax = 20*time.Millisecond, 400*time.Millisecond
	w.c.sessionWait = func() time.Duration { return 0 }
	_ = w.stream(t)
	start := time.Now()
	for time.Since(start) < 3*time.Second {
		select {
		case <-w.f.Connected():
			w.f.Drop(4009)
		case <-time.After(20 * time.Millisecond):
		}
	}
	if ids, _ := w.f.Counts(); ids > 20 {
		t.Fatalf("%d identifies in 3s from a session that dies at READY: the backoff was reset each time", ids)
	}
}

// D4. With no identifies left, the client asks /gateway/bot again after the
// wait, and identifies only once it shows an allowance.
func TestReview20AnExhaustedAllowanceIsAskedAgain(t *testing.T) {
	w := newWorld(t)
	w.c.rateFloor = 50 * time.Millisecond
	w.f.SetIdentifyLimit(0, 100*time.Millisecond)
	_ = w.stream(t)
	time.Sleep(500 * time.Millisecond)
	opened := time.Now()
	w.f.SetIdentifyLimit(999, time.Second)
	waitConnected(t, w)
	times := w.f.IdentifyTimes()
	if len(times) == 0 || times[0].Before(opened) {
		t.Fatalf("identified with no allowance left: identifies at %v, allowance from %v", times, opened)
	}
	asks := 0
	for _, r := range w.f.Requests() {
		if r.Path == "/api/v10/gateway/bot" {
			asks++
		}
	}
	if asks < 3 {
		t.Fatalf("asked /gateway/bot %d times while the allowance was spent", asks)
	}
}
