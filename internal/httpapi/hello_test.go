package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The proof is HMAC-SHA256(key, label || nonce): what the page computes with
// WebCrypto. A known vector, so the two sides cannot drift apart unnoticed.
func TestHelloProofVector(t *testing.T) {
	key := strings.Repeat("k", 64)
	nonce := strings.Repeat("n", 32)
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte("concord-hello-v1\x00" + nonce))
	if want := hex.EncodeToString(m.Sum(nil)); helloProof(key, nonce) != want {
		t.Fatal("proof is not HMAC(key, label||nonce)")
	}
	if helloProof(key, nonce) == helloProof(key+"x", nonce) {
		t.Fatal("the proof does not depend on the key")
	}
}

// Answers without a key, never echoes the key, and refuses a short nonce.
func TestHandleHello(t *testing.T) {
	key := strings.Repeat("ab", 32)
	s := &Server{authToken: key}
	post := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.HandleHello(w, httptest.NewRequest(http.MethodPost, "/hello", strings.NewReader(body)))
		return w
	}
	nonce := strings.Repeat("0f", 16)
	w := post(`{"nonce":"` + nonce + `"}`)
	if w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	if strings.Contains(w.Body.String(), key) {
		t.Fatal("the answer carries the key")
	}
	var out struct{ Proof string }
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if out.Proof != helloProof(key, nonce) {
		t.Fatalf("proof %q", out.Proof)
	}
	if post(`{"nonce":"short"}`).Code != 400 {
		t.Fatal("a short nonce was answered")
	}
	if post(`{"nonce":"`+strings.Repeat("a", 200)+`"}`).Code != 400 {
		t.Fatal("a long nonce was answered")
	}
}

// A short pinned key gets no oracle: /hello answers 404, whatever is asked.
func TestHelloShortKeyIsNotAnswered(t *testing.T) {
	nonce := strings.Repeat("0f", 16)
	for key, want := range map[string]int{
		strings.Repeat("k", 31): http.StatusNotFound,
		"dev":                   http.StatusNotFound,
		strings.Repeat("k", 32): http.StatusOK,
	} {
		s := &Server{authToken: key}
		w := httptest.NewRecorder()
		s.HandleHello(w, httptest.NewRequest(http.MethodPost, "/hello", strings.NewReader(`{"nonce":"`+nonce+`"}`)))
		if w.Code != want {
			t.Errorf("key of %d bytes: status %d, want %d", len(key), w.Code, want)
		}
	}
}

// DNS rebinding: a page whose own name now resolves to 127.0.0.1 sends that
// name as Host, and is refused on every route; the loopback names and IP
// literals on the listened port pass.
func TestHostGuard(t *testing.T) {
	h := HostGuard("127.0.0.1:8787", nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	for host, want := range map[string]int{
		"127.0.0.1:8787":         200,
		"localhost:8787":         200,
		"[::1]:8787":             200,
		"evil.example:8787":      403,
		"127.0.0.1.nip.io:8787":  403,
		"127.0.0.1:8788":         403,
		"127.0.0.1":              403,
		"localhost.evil.example": 403,
		"":                       403,
	} {
		for _, path := range []string{"/rpc", "/events", "/hello", "/launch", "/files/read", "/"} {
			r := httptest.NewRequest(http.MethodPost, path, nil)
			r.Host = host
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != want {
				t.Errorf("Host %q %s: status %d, want %d", host, path, w.Code, want)
			}
		}
	}
}

// CONCORD_WEB_HOSTS: listed names pass, by name alone or name:port, in any
// case; anything else still does not.
func TestHostGuardAllowList(t *testing.T) {
	list := ParseHosts("MyBox.local, concord.example.com:443 tail.net")
	h := HostGuard("127.0.0.1:8787", list, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	for host, want := range map[string]int{
		"mybox.local:8787":        200,
		"MYBOX.LOCAL":             200,
		"concord.example.com:443": 200,
		"concord.example.com":     403,
		"concord.example.com:80":  403,
		"tail.net:9999":           200,
		"evil.example:8787":       403,
		"mybox.local.evil:8787":   403,
		"127.0.0.1:8787":          200,
	} {
		r := httptest.NewRequest(http.MethodGet, "/rpc", nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("Host %q: status %d, want %d", host, w.Code, want)
		}
	}
}

// With an origin of its own, only that exact host:port is served; IP
// literals, localhost and any other label get 421 with nothing in the answer
// that names the right one. The Origin check narrows to the same origin.
func TestOriginGuardExactHost(t *testing.T) {
	const own = "abcdefghijklmnopqrstuvwxya.localhost:8787"
	h := OriginGuard(func() string { return own }, []string{"mybox.local"}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	for host, want := range map[string]int{
		own: 200,
		"ABCDEFGHIJKLMNOPQRSTUVWXYA.localhost:8787": 200,
		"mybox.local:8787":                          200,
		"127.0.0.1:8787":                            421,
		"localhost:8787":                            421,
		"[::1]:8787":                                421,
		"abcdefghijklmnopqrstuvwxya.localhost:8788": 421,
		"zzzzzzzzzzzzzzzzzzzzzzzzza.localhost:8787": 421,
		"abcdefghijklmnopqrstuvwxya.localhost":      421,
		"evil.example:8787":                         421,
		"":                                          421,
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("Host %q: status %d, want %d", host, w.Code, want)
		}
		if w.Code == 421 && strings.Contains(w.Body.String(), "abcdefghij") {
			t.Errorf("Host %q: the refusal names the label", host)
		}
	}
	s := &Server{}
	s.SetOwnOrigin("http://"+own, []string{"mybox.local"})
	for o, want := range map[string]bool{
		"":                         true,
		"http://" + own:            true,
		"http://127.0.0.1:8787":    false,
		"http://localhost:8787":    false,
		"http://mybox.local:8787":  true,
		"http://evil.example:8787": false,
		"https://" + own:           false,
	} {
		if got := s.originOK(o); got != want {
			t.Errorf("originOK(%q) = %v", o, got)
		}
	}
}

// A service worker script request is refused and reported, whatever its
// path; every other request passes.
func TestServiceWorkerGuard(t *testing.T) {
	n := 0
	h := ServiceWorkerGuard(func() { n++ }, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	for _, c := range []struct {
		path, header string
		want, seen   int
	}{
		{"/", "", 200, 0},
		{"/sw.js", "", 200, 0},
		{"/sw.js", "script", 403, 1},
		{"/", "script", 403, 2},
		{"/assets/x.js", "", 200, 2},
	} {
		r := httptest.NewRequest(http.MethodGet, c.path, nil)
		if c.header != "" {
			r.Header.Set("Service-Worker", c.header)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want || n != c.seen {
			t.Errorf("%s (Service-Worker %q): status %d, reported %d times; want %d, %d", c.path, c.header, w.Code, n, c.want, c.seen)
		}
	}
}
