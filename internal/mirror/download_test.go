package mirror

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fileServer is a TLS file host on 127.0.0.1 and a downloader that trusts
// it and lists the given hosts.
func fileServer(t *testing.T, hosts []string, h http.HandlerFunc) (*httptest.Server, *Downloader) {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	d := NewDownloader(hosts)
	d.anyPort = true
	tr := d.client.Transport.(*http.Transport)
	tr.TLSClientConfig.RootCAs = srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	return srv, d
}

func TestDownloadHostAllowlist(t *testing.T) {
	var auth []string
	srv, d := fileServer(t, []string{"127.0.0.1"}, func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization")+r.Header.Get("Cookie"))
		_, _ = w.Write([]byte("file bytes"))
	})
	var buf bytes.Buffer
	if n, err := d.Get(context.Background(), srv.URL+"/a.png", &buf, 1<<20); err != nil || n != 10 || buf.String() != "file bytes" {
		t.Fatalf("a listed host: %d %v %q", n, err, buf.String())
	}
	for _, bad := range []string{
		strings.Replace(srv.URL, "https://127.0.0.1", "https://localhost", 1) + "/a.png", // not listed
		strings.Replace(srv.URL, "https://", "http://", 1) + "/a.png",                    // not https
		strings.Replace(srv.URL, "https://", "https://user:pw@", 1) + "/a.png",           // credentials
		"file:///etc/passwd",
		"https://evil.example/a.png",
		"not a url\x7f",
	} {
		if _, err := d.Get(context.Background(), bad, io.Discard, 1<<20); !errors.Is(err, ErrHostRefused) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	// The real list, and Discord's port only.
	real := NewDownloader([]string{"cdn.discordapp.com"})
	for _, bad := range []string{"https://cdn.discordapp.com:8443/x", "https://cdn.discordapp.com.evil.example/x", "https://discord.com/api/v10/users/@me"} {
		if _, err := real.Get(context.Background(), bad, io.Discard, 1); !errors.Is(err, ErrHostRefused) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	for _, a := range auth {
		if a != "" {
			t.Fatalf("the file client sent a credential: %q", a)
		}
	}
}

func TestRedirectOffListRefused(t *testing.T) {
	var srv *httptest.Server
	srv, d := fileServer(t, []string{"127.0.0.1"}, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/on":
			http.Redirect(w, r, srv.URL+"/file", http.StatusFound)
		case "/off":
			http.Redirect(w, r, strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)+"/file", http.StatusFound)
		case "/plain":
			http.Redirect(w, r, strings.Replace(srv.URL, "https://", "http://", 1)+"/file", http.StatusFound)
		case "/file":
			_, _ = w.Write([]byte("ok"))
		}
	})
	if _, err := d.Get(context.Background(), srv.URL+"/on", io.Discard, 10); err != nil {
		t.Fatalf("a redirect within the list: %v", err)
	}
	for _, p := range []string{"/off", "/plain"} {
		if _, err := d.Get(context.Background(), srv.URL+p, io.Discard, 10); !errors.Is(err, ErrHostRefused) {
			t.Fatalf("redirect %s: %v", p, err)
		}
	}
}

func TestSizeCapIgnoresAnnouncedLength(t *testing.T) {
	srv, d := fileServer(t, []string{"127.0.0.1"}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/announced" {
			w.Header().Set("Content-Length", "5000000")
		}
		// No length for /stream: chunked, so only the bytes can tell.
		for range 64 {
			_, _ = w.Write(bytes.Repeat([]byte("x"), 32<<10))
		}
	})
	var buf bytes.Buffer
	n, err := d.Get(context.Background(), srv.URL+"/stream", &buf, 1<<20)
	if !errors.Is(err, ErrTooLarge) || n > 1<<20 || buf.Len() > 1<<20 {
		t.Fatalf("streamed past the cap: %d bytes, %v", n, err)
	}
	if _, err := d.Get(context.Background(), srv.URL+"/announced", io.Discard, 1<<20); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("an announced length over the cap: %v", err)
	}
	if n, err := d.Get(context.Background(), srv.URL+"/stream", io.Discard, 2<<20); err != nil || n != 2<<20 {
		t.Fatalf("exactly at the cap: %d %v", n, err)
	}
}

func TestStallAbandoned(t *testing.T) {
	release := make(chan struct{})
	srv, d := fileServer(t, []string{"127.0.0.1"}, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("a little"))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	d.stall = 150 * time.Millisecond
	began := time.Now()
	_, err := d.Get(context.Background(), srv.URL+"/slow", io.Discard, 1<<20)
	if !errors.Is(err, ErrStalled) {
		t.Fatalf("a stalled download: %v", err)
	}
	if took := time.Since(began); took > 3*time.Second {
		t.Fatalf("abandoned after %v", took)
	}
}
