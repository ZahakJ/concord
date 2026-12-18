package invitesrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/domain"
)

type fake struct {
	Backend
	confirmed []string
}

func (f *fake) Guilds() []domain.Guild { return []domain.Guild{{ID: "g1", Name: "Benzene"}} }
func (f *fake) InvitesConfirm(gid, iid string) error {
	f.confirmed = append(f.confirmed, gid+"/"+iid)
	return nil
}
func (f *fake) InvitesReissue(string, string, bool, time.Duration, string) (app.InviteOutboxLine, error) {
	return app.InviteOutboxLine{IID: "new"}, errors.New("the table edition did not go out")
}

var right = []byte("the route key of the unlocked keystore")

func newServer(f *fake) *Server {
	return &Server{
		DataDir: "/profiles/a",
		Backend: func() (Backend, error) { return f, nil },
		Key:     func() ([]byte, error) { return right, nil },
		sleep:   func(time.Duration) {},
	}
}

func serve(t *testing.T, h http.Handler) *http.Client {
	t.Helper()
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	addr := strings.TrimPrefix(ts.URL, "http://")
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}}}
}

func post(s *Server, q request) response {
	body, _ := json.Marshal(q)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodPost, Path, bytes.NewReader(body)))
	var r response
	_ = json.Unmarshal(w.Body.Bytes(), &r)
	return r
}

func TestInvitesRouteChecksWhoAsks(t *testing.T) {
	f := &fake{}
	s := newServer(f)
	hc := serve(t, s)
	ctx := context.Background()

	if _, err := Dial(ctx, hc, "/profiles/a", []byte("another key")); err == nil || !strings.Contains(err.Error(), "wrong passphrase") {
		t.Fatalf("a wrong key: %v", err)
	}
	if _, err := Dial(ctx, hc, "/profiles/b", right); err == nil || !strings.Contains(err.Error(), "another profile") {
		t.Fatalf("another profile: %v", err)
	}
	c, err := Dial(ctx, hc, "/profiles/a", right)
	if err != nil {
		t.Fatal(err)
	}
	if g := c.Guilds(); len(g) != 1 || g[0].Name != "Benzene" {
		t.Fatalf("guilds: %+v", g)
	}
	if err := c.InvitesConfirm("g1", "abc"); err != nil || len(f.confirmed) != 1 {
		t.Fatalf("confirm: %v %v", err, f.confirmed)
	}
	// A minted line comes back with the error that followed the mint.
	if line, err := c.InvitesReissue("g1", "100", false, 0, ""); line.IID != "new" || err == nil {
		t.Fatalf("reissue: %+v %v", line, err)
	}
	// A forged session runs nothing.
	forged := &Client{http: hc, profile: ProfileID("/profiles/a"), session: strings.Repeat("0", 64)}
	if err := forged.InvitesConfirm("g1", "x"); err == nil || len(f.confirmed) != 1 {
		t.Fatalf("a forged session: %v", err)
	}
	// A nonce answers once.
	n := post(s, request{Profile: ProfileID(s.DataDir), Op: "hello"})
	var nonce string
	_ = json.Unmarshal(n.Result, &nonce)
	proof := Proof(right, ProfileID(s.DataDir), nonce)
	if r := post(s, request{Profile: ProfileID(s.DataDir), Op: "open", Nonce: nonce, Proof: proof}); r.Error != "" {
		t.Fatal(r.Error)
	}
	if r := post(s, request{Profile: ProfileID(s.DataDir), Op: "open", Nonce: nonce, Proof: proof}); r.Error == "" {
		t.Fatal("a nonce opened a second session")
	}
	// A session left unused lapses.
	now := time.Now()
	s.now = func() time.Time { return now.Add(sessionIdle + time.Second) }
	if err := c.InvitesConfirm("g1", "late"); err == nil {
		t.Fatal("a lapsed session ran a step")
	}
	s.now = nil
}

// Review 33 V3. The passphrase never crosses the socket: what a listener at
// the socket's path receives is the profile's name, and then a MAC over its
// own nonce, of no use without the keystore.
func TestInvitesRouteNeverSendsThePassphrase(t *testing.T) {
	var seen []string
	hc := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw map[string]any
		_ = json.NewDecoder(r.Body).Decode(&raw)
		b, _ := json.Marshal(raw)
		seen = append(seen, string(b))
		if raw["op"] == "hello" {
			_ = json.NewEncoder(w).Encode(response{Result: json.RawMessage(`"` + strings.Repeat("ab", 32) + `"`)})
			return
		}
		_ = json.NewEncoder(w).Encode(response{Error: "wrong passphrase"})
	}))
	key, pass := []byte("derived from the keystore"), "correct horse battery staple"
	_, _ = Dial(context.Background(), hc, "/profiles/a", key)
	if len(seen) == 0 || !strings.Contains(seen[0], `"op":"hello"`) || strings.Contains(seen[0], "proof") {
		t.Fatalf("the first request said more than which profile: %v", seen)
	}
	for _, q := range seen {
		if strings.Contains(q, pass) || strings.Contains(q, string(key)) {
			t.Fatalf("a secret crossed the socket: %s", q)
		}
	}
}

// Review 33 V1. Proofs are checked one at a time; a second is refused while
// one is checked, and each wrong one is followed by a pause that grows.
func TestInvitesRouteChecksOneProofAtATime(t *testing.T) {
	gate := make(chan struct{})
	var inside, peak atomic.Int64
	var pauses []time.Duration
	var mu sync.Mutex
	s := newServer(&fake{})
	s.Key = func() ([]byte, error) {
		n := inside.Add(1)
		if n > peak.Load() {
			peak.Store(n)
		}
		<-gate
		inside.Add(-1)
		return right, nil
	}
	s.sleep = func(d time.Duration) { mu.Lock(); pauses = append(pauses, d); mu.Unlock() }
	var wg sync.WaitGroup
	var busy atomic.Int64
	for i := 0; i < 32; i++ {
		n := post(s, request{Profile: ProfileID(s.DataDir), Op: "hello"})
		var nonce string
		_ = json.Unmarshal(n.Result, &nonce)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r := post(s, request{Profile: ProfileID(s.DataDir), Op: "open", Nonce: nonce, Proof: "guess"}); strings.Contains(r.Error, "another command") {
				busy.Add(1)
			}
		}()
	}
	time.Sleep(200 * time.Millisecond)
	close(gate)
	wg.Wait()
	if peak.Load() != 1 || busy.Load() == 0 {
		t.Fatalf("%d checks at once, %d refused", peak.Load(), busy.Load())
	}
	// One after another, wrong: the pause grows.
	s.Key = func() ([]byte, error) { return right, nil }
	pauses = nil
	for i := 0; i < 4; i++ {
		n := post(s, request{Profile: ProfileID(s.DataDir), Op: "hello"})
		var nonce string
		_ = json.Unmarshal(n.Result, &nonce)
		post(s, request{Profile: ProfileID(s.DataDir), Op: "open", Nonce: nonce, Proof: "guess"})
	}
	for i := 1; i < len(pauses); i++ {
		if pauses[i] <= pauses[i-1] {
			t.Fatalf("the pause after a wrong proof does not grow: %v", pauses)
		}
	}
	if len(pauses) != 4 {
		t.Fatalf("pauses: %v", pauses)
	}
}

// Review 33 V2. A command closes its session when it ends, and a full table
// gives way to a new command: the session used longest ago goes.
func TestInvitesRouteNeverRefusesTheNextCommand(t *testing.T) {
	s := newServer(&fake{})
	hc := serve(t, s)
	ctx := context.Background()
	first, err := Dial(ctx, hc, "/profiles/a", right)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3*maxSessions; i++ {
		c, err := Dial(ctx, hc, "/profiles/a", right)
		if err != nil {
			t.Fatalf("command %d: %v", i+2, err)
		}
		if i%2 == 0 {
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(s.sessions) > maxSessions {
		t.Fatalf("%d sessions held", len(s.sessions))
	}
	if err := first.InvitesConfirm("g1", "x"); err == nil {
		t.Fatal("the session used longest ago was kept over newer ones")
	}
	c, _ := Dial(ctx, hc, "/profiles/a", right)
	_ = c.Close()
	if err := c.InvitesConfirm("g1", "y"); err == nil {
		t.Fatal("a closed session ran a step")
	}
}

// Review 33. A lock ends every session; a step during one says so.
func TestInvitesRouteSessionsEndWithTheLock(t *testing.T) {
	f := &fake{}
	s := newServer(f)
	hc := serve(t, s)
	c, err := Dial(context.Background(), hc, "/profiles/a", right)
	if err != nil {
		t.Fatal(err)
	}
	s.DropSessions() // what the app does as it locks
	if err := c.InvitesConfirm("g1", "x"); err == nil || len(f.confirmed) != 0 {
		t.Fatalf("a session outlived the lock: %v", err)
	}
	c2, err := Dial(context.Background(), hc, "/profiles/a", right)
	if err != nil {
		t.Fatal(err)
	}
	s.Backend = func() (Backend, error) { return nil, errors.New("locked") }
	if err := c2.InvitesConfirm("g1", "y"); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("locked: %v", err)
	}
	s.Backend = func() (Backend, error) { return f, nil }
	if err := c2.InvitesConfirm("g1", "z"); err == nil {
		t.Fatal("a session used during the lock came back after it")
	}
	// Locked, no session opens either.
	s.Key = func() ([]byte, error) { return nil, errors.New("locked") }
	if _, err := Dial(context.Background(), hc, "/profiles/a", right); err == nil {
		t.Fatal("a session opened on a locked app")
	}
}

// Review 33. On Windows one directory spelt in another case is one profile.
func TestInvitesRouteProfileFoldsWindowsCase(t *testing.T) {
	if profileIDOn("windows", `C:\Users\Ada\AppData\Roaming\Concord`) != profileIDOn("windows", `c:\users\ada\appdata\roaming\concord`) {
		t.Fatal("two spellings of one Windows directory are two profiles")
	}
	if profileIDOn("linux", "/home/Ada/concord") == profileIDOn("linux", "/home/ada/concord") {
		t.Fatal("case folded where paths do care")
	}
}
