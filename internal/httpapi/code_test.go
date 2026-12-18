package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/bridge"
)

// A locked core's refusal carries a machine-readable code beside the sentence,
// so the window branches on the code, not on the words.
func TestRPCErrorCarriesCode(t *testing.T) {
	t.Setenv("CONCORD_HOME", t.TempDir())
	s := NewWith(bridge.New(context.Background()), true)
	req := httptest.NewRequest(http.MethodPost, "/rpc", strings.NewReader(`{"method":"Guilds","args":[]}`))
	w := httptest.NewRecorder()
	s.HandleRPC(w, req)
	var resp struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Code != bridge.CodeLocked || resp.Error == "" {
		t.Fatalf("locked call: %+v", resp)
	}
}

// A request body past maxRPCBody is refused before it is dispatched.
func TestRPCBodyIsCapped(t *testing.T) {
	t.Setenv("CONCORD_HOME", t.TempDir())
	s := NewWith(bridge.New(context.Background()), true)
	called := false
	s.dispatch = func(string, []json.RawMessage) (any, error) { called = true; return nil, nil }
	big := `{"method":"Guilds","args":["` + strings.Repeat("x", maxRPCBody) + `"]}`
	w := httptest.NewRecorder()
	s.HandleRPC(w, httptest.NewRequest(http.MethodPost, "/rpc", strings.NewReader(big)))
	if called || !strings.Contains(w.Body.String(), "bad request") {
		t.Fatalf("oversize body dispatched (called %v): %.80s", called, w.Body.String())
	}
	w = httptest.NewRecorder()
	s.HandleRPC(w, httptest.NewRequest(http.MethodPost, "/rpc", strings.NewReader(`{"method":"Guilds","args":[]}`)))
	if !called {
		t.Fatal("a small body was not dispatched")
	}
}
