//go:build !wails

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A browser fetching a service worker's script says so in a header; the
// listener refuses it, so no service worker can be installed on the origin.
func TestNoServiceWorkerOnTheOrigin(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("console.log(1)")) })
	h := noServiceWorker(ok)
	req := httptest.NewRequest("GET", "/assets/x.js", nil)
	req.Header.Set("Service-Worker", "script")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("service worker script served: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/assets/x.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ordinary fetch refused: %d", rec.Code)
	}
}

// Every answer of the listener forbids framing, by both headers: the page's
// own CSP is a meta tag, where frame-ancestors does nothing, so without these
// any site could put the signed-in app in a frame and lay its own picture
// over it.
func TestNoPageMayFrameTheOrigin(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/", staticAssets())
	h := noFraming(noServiceWorker(mux))
	for _, path := range []string{"/", "/index.html", "/rpc", "/missing"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
			t.Errorf("%s: X-Frame-Options = %q, want DENY", path, got)
		}
		if got := rec.Header().Get("Content-Security-Policy"); got != "frame-ancestors 'none'" {
			t.Errorf("%s: Content-Security-Policy = %q", path, got)
		}
	}
}
