package httpapi

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/bridge"
	"github.com/ZahakJ/concord/internal/identity"
)

// fakeFiles stands in for the app's endpoints: it answers 200 and counts.
type fakeFiles struct{ ingests, reads int }

func (f *fakeFiles) ServeFileIngest(w http.ResponseWriter, _ *http.Request) {
	f.ingests++
	w.WriteHeader(200)
}

func (f *fakeFiles) ServeFileRead(w http.ResponseWriter, _ *http.Request) {
	f.reads++
	w.WriteHeader(200)
}

func filesServer(t *testing.T, trusted bool, opts ...Option) (*Server, *fakeFiles) {
	t.Helper()
	t.Setenv("CONCORD_HOME", t.TempDir())
	t.Setenv("CONCORD_DISABLE_MDNS", "1")
	t.Setenv("CONCORD_BOOTSTRAP", "")
	b := bridge.New(context.Background())
	t.Cleanup(b.Close)
	s := NewWith(b, trusted, opts...)
	ff := &fakeFiles{}
	s.files = func() (fileEndpoints, error) { return ff, nil }
	return s, ff
}

func doFile(s *Server, method, path, host, origin, auth string) int {
	r := httptest.NewRequest(method, path, strings.NewReader("body"))
	r.Host = host
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if auth != "" {
		r.Header.Set("Authorization", "Bearer "+auth)
	}
	w := httptest.NewRecorder()
	if strings.HasPrefix(path, "/files/ingest") {
		s.HandleFileIngest(w, r)
	} else {
		s.HandleFileRead(w, r)
	}
	return w.Code
}

// The file endpoints of a loopback server refuse a foreign Origin and a
// Host that is not loopback (DNS rebinding), and the ingest endpoint wants
// the bearer token where one is set; what passes is handed to the app,
// which checks the ticket.
func TestFileEndpointsGuard(t *testing.T) {
	s, ff := filesServer(t, false, WithAuthToken("tok"), WithCORSOrigins([]string{"http://localhost"}))
	const ok, read, ingest = "127.0.0.1:4100", "/files/read?t=x", "/files/ingest?t=x"
	cases := []struct {
		name, method, path, host, origin, auth string
		want                                   int
	}{
		{"read, no origin", "GET", read, ok, "", "", 200},
		{"read, loopback origin", "GET", read, "localhost:4100", "http://127.0.0.1:4100", "", 200},
		{"read, webview origin", "GET", read, ok, "http://localhost", "", 200},
		{"read, ipv6 loopback host", "GET", read, "[::1]:4100", "", "", 200},
		{"read, foreign origin", "GET", read, ok, "https://evil.example", "", 403},
		{"read, rebound host", "GET", read, "evil.example:4100", "", "", 403},
		{"read, loopback-looking host", "GET", read, "127.0.0.1.evil.example", "", "", 403},
		{"read, null origin", "GET", read, ok, "null", "", 403},
		{"ingest, token", "POST", ingest, ok, "http://localhost", "tok", 200},
		{"ingest, no token", "POST", ingest, ok, "http://localhost", "", 401},
		{"ingest, wrong token", "POST", ingest, ok, "", "nope", 401},
		{"ingest, foreign origin", "POST", ingest, ok, "https://evil.example", "tok", 403},
		{"ingest, rebound host", "POST", ingest, "evil.example", "", "tok", 403},
	}
	for _, c := range cases {
		if got := doFile(s, c.method, c.path, c.host, c.origin, c.auth); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
	if ff.reads != 4 || ff.ingests != 1 {
		t.Fatalf("handed on %d reads and %d ingests, want 4 and 1", ff.reads, ff.ingests)
	}
}

// The native webview (trusted) reaches the endpoints over its own scheme,
// whose host is not loopback; the ticket still guards them.
func TestFileEndpointsTrusted(t *testing.T) {
	s, ff := filesServer(t, true)
	if got := doFile(s, "GET", "/files/read?t=x", "wails", "wails://wails", ""); got != 200 {
		t.Fatalf("trusted read: %d", got)
	}
	if got := doFile(s, "POST", "/files/ingest?t=x", "wails", "wails://wails", ""); got != 200 {
		t.Fatalf("trusted ingest: %d", got)
	}
	if ff.reads != 1 || ff.ingests != 1 {
		t.Fatal("not handed on")
	}
}

// Behind the App Lock gate neither endpoint answers.
func TestFileEndpointsGated(t *testing.T) {
	s, ff := filesServer(t, false)
	b := s.Bridge()
	if err := b.Login("ada-pass-1"); err != nil {
		t.Fatal(err)
	}
	slotID, u := make([]byte, identity.DeviceSlotIDSize), make([]byte, identity.DeviceSecretSize)
	_, _ = rand.Read(slotID)
	_, _ = rand.Read(u)
	if err := b.EnrolDeviceSecret(slotID, append([]byte(nil), u...), ""); err != nil {
		t.Fatal(err)
	}
	b.EngageAppLock()
	if got := doFile(s, "GET", "/files/read?t=x", "127.0.0.1:1", "", ""); got != 403 {
		t.Fatalf("gated read: %d", got)
	}
	if got := doFile(s, "POST", "/files/ingest?t=x", "127.0.0.1:1", "", ""); got != 403 {
		t.Fatalf("gated ingest: %d", got)
	}
	if ff.reads+ff.ingests != 0 {
		t.Fatal("handed on behind the gate")
	}
}
