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
