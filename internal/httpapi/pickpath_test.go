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

type fakeChooser struct{ opened *int }

func (fakeChooser) Name() string { return "zenity" }
func (f fakeChooser) Pick(context.Context, pathpick.Request) (string, error) {
	*f.opened++
	return "/picked", nil
}

// The system chooser opens on the core's own screen, so only a page on that
// machine is offered it: one reached by a LAN name or through a proxy gets
// the in-app browser, and its ChooseImportPath opens nothing.
func TestNativeChooserOnlyForThisMachine(t *testing.T) {
	b := bridge.New(context.Background())
	b.SetPathRules(pathpick.NewRules(t.TempDir()))
	opened := 0
	b.FindChooser = func() pathpick.Chooser { return fakeChooser{&opened} }
	const tok = "0123456789abcdef0123456789abcdef"
	s := NewWith(b, false, WithAuthToken(tok))
	do := func(method, remote, host string, hdr map[string]string) string {
		req := httptest.NewRequest(http.MethodPost, "/rpc", strings.NewReader(`{"method":"`+method+`","args":[true,""]}`))
		req.RemoteAddr, req.Host = remote, host
		req.Header.Set("Authorization", "Bearer "+tok)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		s.HandleRPC(w, req)
		return w.Body.String()
	}
	if got := do("ImportPicker", "127.0.0.1:5000", "127.0.0.1:7777", nil); !strings.Contains(got, `"native":true`) {
		t.Fatalf("loopback page: %s", got)
	}
	if got := do("ChooseImportPath", "127.0.0.1:5000", "localhost:7777", nil); !strings.Contains(got, "/picked") || opened != 1 {
		t.Fatalf("loopback pick: %s (opened %d)", got, opened)
	}
	far := []struct {
		remote, host string
		hdr          map[string]string
	}{
		{"192.168.1.20:5000", "desk.lan:7777", nil},
		{"127.0.0.1:5000", "desk.lan:7777", nil},
		{"127.0.0.1:5000", "127.0.0.1:7777", map[string]string{"X-Forwarded-For": "100.64.0.3"}},
		{"127.0.0.1:5000", "127.0.0.1:7777", map[string]string{"Forwarded": "for=100.64.0.3"}},
	}
	for _, c := range far {
		if got := do("ImportPicker", c.remote, c.host, c.hdr); !strings.Contains(got, `"native":false`) {
			t.Fatalf("%+v offered the native chooser: %s", c, got)
		}
		if got := do("ChooseImportPath", c.remote, c.host, c.hdr); !strings.Contains(got, "only on the machine") {
			t.Fatalf("%+v: %s", c, got)
		}
	}
	if opened != 1 {
		t.Fatalf("a far page opened %d dialogs", opened-1)
	}
}
