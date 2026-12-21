package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// A gateway that fails once and then answers: the call gets its servers. The
// first failure used to be the answer, and the call went out with none.
func TestFetchIceAsksAgainAfterPassingTrouble(t *testing.T) {
	old := iceFetchPause
	iceFetchPause = time.Millisecond
	defer func() { iceFetchPause = old }()
	for name, first := range map[string]http.HandlerFunc{
		"503":      func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "starting", http.StatusServiceUnavailable) },
		"429":      func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "slow down", http.StatusTooManyRequests) },
		"cut body": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"iceServers":[{"urls":["stun:`)) },
	} {
		var n atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/turn" {
				t.Errorf("asked for %s, want /turn", r.URL.Path)
			}
			if n.Add(1) == 1 {
				first(w, r)
				return
			}
			_, _ = w.Write([]byte(`{"iceServers":[{"urls":["stun:rv.example:3478"]},{"urls":["turn:rv.example:3478?transport=tcp"],"username":"u","credential":"p"}],"ttl":3600}`))
		}))
		cfg := fetchIce(context.Background(), srv.URL)
		srv.Close()
		if cfg.Status != IceOK || len(cfg.IceServers) != 2 || !cfg.RelayAvailable {
			t.Errorf("%s then an answer: got status %q, %d servers, relay %v; want ok, 2, true", name, cfg.Status, len(cfg.IceServers), cfg.RelayAvailable)
		}
	}
}

// An empty list always says why.
func TestFetchIceSaysWhyTheListIsEmpty(t *testing.T) {
	old := iceFetchPause
	iceFetchPause = time.Millisecond
	defer func() { iceFetchPause = old }()

	if cfg := fetchIce(context.Background(), ""); cfg.Status != IceNoRendezvous || cfg.IceServers == nil {
		t.Errorf("no rendezvous: status %q, servers %v", cfg.Status, cfg.IceServers)
	}

	// The gateway runs neither server: /turn is not there. That is its answer,
	// and it is asked once.
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		http.NotFound(w, r)
	}))
	cfg := fetchIce(context.Background(), srv.URL)
	srv.Close()
	if cfg.Status != IceNotOffered || len(cfg.IceServers) != 0 || cfg.IceServers == nil || cfg.RelayAvailable {
		t.Errorf("404: status %q, servers %v, relay %v; want not-offered and an empty list", cfg.Status, cfg.IceServers, cfg.RelayAvailable)
	}
	if asked.Load() != 1 {
		t.Errorf("404 asked %d times, want 1", asked.Load())
	}

	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"iceServers":[],"ttl":3600}`))
	}))
	cfg = fetchIce(context.Background(), srv.URL)
	srv.Close()
	if cfg.Status != IceNotOffered {
		t.Errorf("an empty list: status %q, want not-offered", cfg.Status)
	}

	// Trouble every time: unreachable, after every try was spent.
	asked.Store(0)
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		http.Error(w, "down", http.StatusBadGateway)
	}))
	cfg = fetchIce(context.Background(), srv.URL)
	srv.Close()
	if cfg.Status != IceUnreachable || cfg.IceServers == nil {
		t.Errorf("502 throughout: status %q, servers %v; want unreachable and an empty list", cfg.Status, cfg.IceServers)
	}
	if int(asked.Load()) != iceFetchTries {
		t.Errorf("502 throughout asked %d times, want %d", asked.Load(), iceFetchTries)
	}

	// Nothing listening at all.
	srv = httptest.NewServer(http.NotFoundHandler())
	dead := srv.URL
	srv.Close()
	if cfg := fetchIce(context.Background(), dead); cfg.Status != IceUnreachable {
		t.Errorf("nothing listening: status %q, want unreachable", cfg.Status)
	}
}

// A release asks /turn and nothing else; the development switch asks for the
// staged relay, which no release does.
func TestFetchIceStagedSwitch(t *testing.T) {
	var asked atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Store(r.URL.RequestURI())
		_, _ = w.Write([]byte(`{"iceServers":[{"urls":["stun:rv.example:3478"]}]}`))
	}))
	defer srv.Close()
	t.Setenv("CONCORD_DEV_STAGED_RELAY", "")
	fetchIce(context.Background(), srv.URL)
	if got := asked.Load(); got != "/turn" {
		t.Fatalf("a release asked %v", got)
	}
	t.Setenv("CONCORD_DEV_STAGED_RELAY", "1")
	fetchIce(context.Background(), srv.URL)
	if got := asked.Load(); got != "/turn?staged=1" {
		t.Fatalf("the staged switch asked %v", got)
	}
}

// A gateway that holds its relay back says busy. That is not a node without a
// relay: read as one, a meeting's host or a member who hides their address
// starts the call with direct paths allowed, and anyone who can spend the
// address's credentials (a guest toggling Join) decides when that happens.
// The busy answer is asked again, and if it holds, reported as busy.
func TestFetchIceReportsABusyRelay(t *testing.T) {
	old := iceFetchPause
	iceFetchPause = time.Millisecond
	defer func() { iceFetchPause = old }()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		_, _ = w.Write([]byte(`{"iceServers":[{"urls":["stun:rv.example:3478"]}],"ttl":300,"relay":"busy"}`))
	}))
	defer srv.Close()
	cfg := fetchIce(context.Background(), srv.URL)
	if cfg.RelayAvailable || !cfg.RelayBusy || cfg.Status != IceOK {
		t.Fatalf("a busy relay: relay %v busy %v status %q; want false, true, ok", cfg.RelayAvailable, cfg.RelayBusy, cfg.Status)
	}
	if got := n.Load(); got != int32(iceFetchTries) {
		t.Fatalf("asked %d times, want %d: a busy answer is worth asking again", got, iceFetchTries)
	}
}
