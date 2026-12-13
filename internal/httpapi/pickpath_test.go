package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/bridge"
	"github.com/ZahakJ/concord/internal/pathpick"
)

// The browse call is an ordinary RPC: no token, no answer; a foreign page,
// no answer; the page with the key, a listing.
func TestBrowseNeedsTheKeyAndTheOrigin(t *testing.T) {
	b := bridge.New(context.Background())
	home := t.TempDir()
	b.SetPathRules(pathpick.NewRules(home))
	s := NewWith(b, false, WithAuthToken("0123456789abcdef0123456789abcdef"))
	do := func(token, origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/rpc",
			strings.NewReader(`{"method":"BrowseDir","args":["`+home+`"]}`))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		s.HandleRPC(w, req)
		return w
	}
	if w := do("", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", w.Code)
	}
	if w := do("wrong-token-wrong-token-wrong-tok", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", w.Code)
	}
	if w := do("0123456789abcdef0123456789abcdef", "https://evil.example"); w.Code != http.StatusForbidden {
		t.Fatalf("foreign origin: %d", w.Code)
	}
	w := do("0123456789abcdef0123456789abcdef", "http://127.0.0.1:7777")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"entries"`) {
		t.Fatalf("with the key: %d %s", w.Code, w.Body.String())
	}
}
