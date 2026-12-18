package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/discord/discordfake"
)

// Not a real token: the shape of one, made up for these tests.
const fakeToken = "MTEwMDAwMDAwMDAwMDAwMDAwMQ.GabcdE.abcdefghijklmnopqrstuvwxyz0123456789ABCD"

const msgRoute = "GET /channels/{c}/messages"

type world struct {
	f *discordfake.Server
	c *Client

	mu   sync.Mutex
	logs bytes.Buffer
}

func newWorld(t *testing.T) *world {
	t.Helper()
	f := discordfake.New(fakeToken)
	t.Cleanup(f.Close)
	tok, err := ParseToken(fakeToken)
	if err != nil {
		t.Fatal(err)
	}
	host, _, _ := strings.Cut(f.Host(), ":")
	c := newClient(tok, f.APIBase(), func(h string) bool { return h == host }, f.Roots())
	c.backoffMin, c.backoffMax = 20*time.Millisecond, 200*time.Millisecond
	c.minBeatMS = 10
	c.anyPort = true
	w := &world{f: f, c: c}
	c.SetLogger(func(format string, args ...any) {
		w.mu.Lock()
		fmt.Fprintf(&w.logs, format+"\n", args...)
		w.mu.Unlock()
	})
	return w
}

func (w *world) logText() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.logs.String()
}

func message(id, ch, content string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"id": id, "channel_id": ch, "content": content, "timestamp": "2026-12-13T10:00:00.000000+00:00",
		"type": 0, "author": map[string]any{"id": "1200000000000000001", "username": "malik"},
	})
	return b
}

// ---- REST

func TestRESTBucketWaits(t *testing.T) {
	w := newWorld(t)
	w.f.SetBucket(msgRoute, 2, 400*time.Millisecond)
	ctx := context.Background()
	start := time.Now()
	for i := 0; i < 5; i++ {
		if _, err := w.c.Messages(ctx, "1300000000000000001", "0", 50); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	// Two a window: calls 3 and 4 wait one reset, call 5 a second.
	if el := time.Since(start); el < 700*time.Millisecond {
		t.Fatalf("five calls in a bucket of two per 400ms took %v; the client did not wait", el)
	}
	for _, r := range w.f.Requests() {
		if r.Status == 429 {
			t.Fatalf("the client ran into a 429 it should have waited out: %+v", r)
		}
	}
}

func TestREST429RetryAfter(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.f.RateLimitNext(msgRoute, 0.3, false)
	start := time.Now()
	if _, err := w.c.Messages(ctx, "1300000000000000001", "0", 50); err != nil {
		t.Fatal(err)
	}
	if el := time.Since(start); el < 300*time.Millisecond {
		t.Fatalf("retried after %v, before retry_after", el)
	}
	if n := len(w.f.Requests()); n != 2 {
		t.Fatalf("%d requests, want the 429 and one retry", n)
	}

	// A global 429 holds every route.
	w.f.RateLimitNext(msgRoute, 0.4, true)
	done := make(chan time.Time, 1)
	go func() {
		_, _ = w.c.Messages(ctx, "1300000000000000001", "0", 50)
		done <- time.Now()
	}()
	time.Sleep(100 * time.Millisecond)
	before := time.Now()
	if _, err := w.c.Me(ctx); err != nil {
		t.Fatal(err)
	}
	reqs := w.f.Requests()
	var limitedAt, meAt time.Time
	for _, r := range reqs {
		if r.Status == 429 {
			limitedAt = r.At
		}
		if r.Path == "/api/v10/users/@me" {
			meAt = r.At
		}
	}
	if meAt.Sub(limitedAt) < 350*time.Millisecond {
		t.Fatalf("another route went %v after a global 429 of 0.4s (asked at %v)", meAt.Sub(limitedAt), before.Sub(limitedAt))
	}
	<-done
}

func TestREST429BoundsAHugeWait(t *testing.T) {
	if got := boundWait(1e12); got != maxWait {
		t.Fatalf("a retry_after of 1e12s waits %v", got)
	}
	for _, v := range []float64{-1, 0} {
		if got := boundWait(v); got != 0 {
			t.Fatalf("boundWait(%v) = %v", v, got)
		}
	}
}

func TestBackoffOn5xx(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.f.FailNext(msgRoute, 500, 502, 503)
	if _, err := w.c.Messages(ctx, "1300000000000000001", "0", 50); err != nil {
		t.Fatalf("after three 5xx: %v", err)
	}
	reqs := w.f.Requests()
	if len(reqs) != 4 {
		t.Fatalf("%d requests, want 4", len(reqs))
	}
	for i := 2; i < len(reqs); i++ {
		gap := reqs[i].At.Sub(reqs[i-1].At)
		if gap < w.c.backoffMin/2 {
			t.Fatalf("retry %d came %v after the last; no backoff", i, gap)
		}
	}
	// A 4xx other than 401 and 429 is not retried.
	w.f.FailNext(msgRoute, 404)
	n := len(w.f.Requests())
	if _, err := w.c.Messages(ctx, "1300000000000000001", "0", 50); !IsNotFound(err) {
		t.Fatalf("a 404: %v", err)
	}
	if len(w.f.Requests()) != n+1 {
		t.Fatal("a 404 was retried")
	}
	// A run of 5xx past the attempts gives up.
	w.c.maxAttempts = 3
	w.f.FailNext(msgRoute, 500, 500, 500, 500)
	if _, err := w.c.Messages(ctx, "1300000000000000001", "0", 50); err == nil {
		t.Fatal("five 5xx with three attempts succeeded")
	}
}

func TestUnauthorizedStopsTheClient(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.f.FailNext(msgRoute, 401)
	if _, err := w.c.Messages(ctx, "1300000000000000001", "0", 50); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("a 401: %v", err)
	}
	n := len(w.f.Requests())
	if _, err := w.c.Me(ctx); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("after a 401: %v", err)
	}
	if len(w.f.Requests()) != n {
		t.Fatal("the client made a request after its token was refused")
	}
}

func TestUserTokenRefused(t *testing.T) {
	if _, err := ParseToken("mfa.abcdefghijklmnopqrstuvwxyz0123456789"); !errors.Is(err, ErrUserToken) {
		t.Fatalf("an mfa token: %v", err)
	}
	for _, bad := range []string{"", "hello", "a.b.c", fakeToken + "!", strings.Repeat("A", 200)} {
		if _, err := ParseToken(bad); !errors.Is(err, ErrTokenShape) {
			t.Fatalf("ParseToken(%q): %v", bad, err)
		}
	}
	if tok, err := ParseToken("Bot " + fakeToken); err != nil || tok.secret() != fakeToken {
		t.Fatalf("a pasted \"Bot \" prefix: %v", err)
	}
	w := newWorld(t)
	w.f.SetUserAccount()
	if _, err := w.c.Me(context.Background()); !errors.Is(err, ErrUserToken) {
		t.Fatalf("a personal account: %v", err)
	}
	if !errors.Is(w.c.Stopped(), ErrUserToken) {
		t.Fatal("the client goes on with a personal account's token")
	}
	// And on the gateway, where READY names the account.
	w2 := newWorld(t)
	w2.f.SetUserAccount()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := w2.c.Stream(ctx, BridgeIntents, nil, nil); !errors.Is(err, ErrUserToken) {
		t.Fatalf("the gateway with a personal account: %v", err)
	}
}

func TestStrictDecoding(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.f.AddMessage("1300000000000000001", json.RawMessage(`{"id":"1500000000000000001","channel_id":"not-a-snowflake","timestamp":"2026-12-13T10:00:00Z","author":{"id":"1"}}`))
	if _, err := w.c.Messages(ctx, "1300000000000000001", "0", 50); !errors.Is(err, errShape) {
		t.Fatalf("a message with a bad id: %v", err)
	}
	w.f.SetObject("/guilds/1400000000000000001", json.RawMessage(`{"id":"1400000000000000001","name":"Benzene"} {"x":1}`))
	if _, err := w.c.Guild(ctx, "1400000000000000001"); err == nil {
		t.Fatal("an answer with trailing data was taken")
	}
	w.f.SetObject("/guilds/1400000000000000002", json.RawMessage(`[1,2,3]`))
	if _, err := w.c.Guild(ctx, "1400000000000000002"); err == nil {
		t.Fatal("an array for an object was taken")
	}
	big := `{"id":"1400000000000000003","name":"` + strings.Repeat("x", maxResponseBytes) + `"}`
	w.f.SetObject("/guilds/1400000000000000003", json.RawMessage(big))
	if _, err := w.c.Guild(ctx, "1400000000000000003"); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Fatalf("an answer past the size cap: %v", err)
	}
	// Ids from a caller never reach a path unchecked.
	if _, err := w.c.Messages(ctx, "../../users/@me", "0", 50); !errors.Is(err, errBadID) {
		t.Fatalf("a path in a channel id: %v", err)
	}
	// And an honest page comes back oldest first.
	w2 := newWorld(t)
	for _, id := range []string{"1500000000000000001", "1500000000000000002", "1500000000000000003"} {
		w2.f.AddMessage("1300000000000000001", message(id, "1300000000000000001", "hi"))
	}
	ms, err := w2.c.Messages(ctx, "1300000000000000001", "1500000000000000001", 50)
	if err != nil || len(ms) != 2 || ms[0].ID != "1500000000000000002" {
		t.Fatalf("a page: %v %+v", err, ms)
	}
}

// ---- hosts

func TestHostsArePinned(t *testing.T) {
	tok, _ := ParseToken(fakeToken)
	c, err := New(tok)
	if err != nil {
		t.Fatal(err)
	}
	if c.apiBase != "https://discord.com/api/v10" {
		t.Fatalf("API base %q", c.apiBase)
	}
	for _, bad := range []string{
		"wss://evil.example", "ws://gateway.discord.gg", "wss://gateway.discord.gg.evil.example",
		"wss://user:pw@gateway.discord.gg", "wss://gateway.discord.gg/elsewhere", "https://gateway.discord.gg",
		"wss://discord.gg", "wss://a.b.discord.gg", "wss://gateway.discord.gg:8443", "wss://gateway.discord.gg:0",
	} {
		if _, err := c.gatewayURL(bad); !errors.Is(err, ErrGatewayFatal) {
			t.Fatalf("gateway address %q was taken", bad)
		}
	}
	for _, good := range []string{"wss://gateway.discord.gg", "wss://gateway-us-east1-b.discord.gg/", "wss://gateway.discord.gg:443"} {
		u, err := c.gatewayURL(good)
		if err != nil || !strings.HasSuffix(u, "/?v=10&encoding=json") {
			t.Fatalf("gateway address %q: %q %v", good, u, err)
		}
	}
	// Under the request builder, the transport refuses another host.
	r, _ := url.Parse("https://evil.example/api/v10/users/@me")
	if _, err := c.http.Get(r.String()); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("a request to another host: %v", err)
	}
	if c.tls.InsecureSkipVerify || c.tls.MinVersion < 0x0303 {
		t.Fatal("TLS is not verified, or allows a version under 1.2")
	}
}

// ---- the token

func TestTokenNeverLogged(t *testing.T) {
	var std bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&std)
	t.Cleanup(func() { log.SetOutput(prev) })

	w := newWorld(t)
	w.f.EchoAuthorization()
	ctx := context.Background()
	var errs []error
	collect := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	w.f.FailNext(msgRoute, 400)
	_, err := w.c.Messages(ctx, "1300000000000000001", "0", 50)
	collect(err)
	w.f.FailNext(msgRoute, 500, 403)
	_, err = w.c.Messages(ctx, "1300000000000000001", "0", 50)
	collect(err)
	w.f.RateLimitNext(msgRoute, 0.05, false)
	_, err = w.c.Messages(ctx, "1300000000000000001", "0", 50)
	collect(err)
	w.f.SetObject("/guilds/1400000000000000009", json.RawMessage(`{"id":"`+fakeToken+`"}`))
	_, err = w.c.Guild(ctx, "1400000000000000009")
	collect(err)

	// The gateway: a session, a drop and a resume, then a refused token.
	gctx, cancel := context.WithCancel(ctx)
	streamErr := make(chan error, 1)
	go func() { streamErr <- w.c.Stream(gctx, BridgeIntents, nil, nil) }()
	<-w.f.Connected()
	w.f.Drop(4000)
	<-w.f.Connected()
	cancel()
	collect(<-streamErr)

	w.f.FailNext(msgRoute, 401)
	_, err = w.c.Messages(ctx, "1300000000000000001", "0", 50)
	collect(err)

	tok, _ := ParseToken(fakeToken)
	shown := []string{
		fmt.Sprint(tok), fmt.Sprintf("%v %+v %#v %s %q %x %X %d", tok, tok, tok, tok, tok, tok, tok, tok),
		fmt.Sprintf("%v %+v %#v", w.c, w.c, w.c), tok.Last4(),
	}
	if b, _ := json.Marshal(struct{ T Token }{tok}); true {
		shown = append(shown, string(b))
	}
	for _, e := range errs {
		shown = append(shown, e.Error())
	}
	shown = append(shown, w.logText(), std.String())
	if len(errs) < 4 {
		t.Fatalf("only %d errors to look at", len(errs))
	}
	secret := strings.SplitN(fakeToken, ".", 3)[2]
	for _, s := range shown {
		if strings.Contains(s, fakeToken) || strings.Contains(s, secret) {
			t.Fatalf("the token was shown: %q", s)
		}
	}
	if !strings.Contains(errs[0].Error(), "[redacted]") {
		t.Fatalf("the echoed header was not redacted: %v", errs[0])
	}
	// Only the identify and resume frames, to the pinned host, carry it.
	carried := 0
	for _, fr := range w.f.Frames() {
		if strings.Contains(fr, fakeToken) {
			var p struct{ Op int }
			_ = json.Unmarshal([]byte(fr), &p)
			if p.Op != opIdentify && p.Op != opResume {
				t.Fatalf("the token went in a frame of op %d", p.Op)
			}
			carried++
		}
	}
	if carried != 2 {
		t.Fatalf("the token went in %d frames, want the identify and the resume", carried)
	}
}

func TestRedact(t *testing.T) {
	cases := map[string]string{
		"token " + fakeToken + " here":                                            "token [redacted] here",
		"mfa.abcdefghijklmnopqrstuvwxyz012345":                                    "[redacted]",
		"https://discord.com/api/webhooks/123/abcdefghijklmnopqrstuvwxyzABCDEFGH": "https://discord.com/api/webhooks/123/[redacted]",
		"nothing secret in 1300000000000000001":                                   "nothing secret in 1300000000000000001",
	}
	for in, want := range cases {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
}
