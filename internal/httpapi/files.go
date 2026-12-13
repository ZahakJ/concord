package httpapi

import (
	"errors"
	"net"
	"net/http"
)

// The large-file endpoints (internal/app/largefile.go): POST /files/ingest
// takes a file's raw body, GET /files/read answers byte ranges of a file's
// plaintext for saving and playback. Each is opened by a ticket the page
// asks for over /rpc, which the app checks; here are the checks that do not
// depend on the file. Behind the App Lock gate neither answers. On a
// loopback server (the browser build and the mobile shells) the Host must
// be a loopback address, which a page that rebound its own name to
// 127.0.0.1 cannot send, and an Origin, when there is one, must be loopback
// or an allowed webview. The ingest endpoint also wants the bearer token
// where one is set, as /rpc does. The read endpoint cannot: a media element
// sends no headers, so its ticket (single file, unguessable, expiring) is
// its only key.

// fileEndpoints serves the two endpoints once the guards pass: the app's
// Service.
type fileEndpoints interface {
	ServeFileIngest(w http.ResponseWriter, r *http.Request)
	ServeFileRead(w http.ResponseWriter, r *http.Request)
}

func (s *Server) fileService() (fileEndpoints, error) {
	if s.files != nil {
		return s.files()
	}
	return s.b.FileEndpoints()
}

// loopbackHost reports a Host header naming a loopback address.
func loopbackHost(host string) bool {
	h := host
	if hh, _, err := net.SplitHostPort(host); err == nil {
		h = hh
	}
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// sameMachine reports a request from a page on the machine the core runs on:
// it came from a loopback address, to a loopback name, and not through a
// proxy. A dialog the core opens appears on this machine's screen, so only
// such a page is offered one; a page reached through CONCORD_WEB_HOSTS or a
// proxy may be on another machine, where nobody would see it, and gets the
// in-app browser instead.
//
// TODO(labelled-origin): when pages are served from "<label>.localhost",
// count that Host as loopback here too (loopbackHost knows only "localhost"
// and IP literals), or the desktop page loses its system chooser.
func sameMachine(r *http.Request) bool {
	for _, h := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Real-Ip"} {
		if r.Header.Get(h) != "" {
			return false
		}
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	addr := net.ParseIP(ip)
	return addr != nil && addr.IsLoopback() && loopbackHost(r.Host)
}

var errNotThisMachine = errors.New("the system file chooser opens only on the machine Concord runs on; browse here instead")

// fileGuard runs the checks every file request passes; false means it has
// answered.
func (s *Server) fileGuard(w http.ResponseWriter, r *http.Request, wantToken bool) bool {
	if s.applyCORS(w, r) {
		return false
	}
	if s.b.Gated() {
		http.Error(w, "locked", http.StatusForbidden)
		return false
	}
	if wantToken && !s.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	if !s.trusted {
		if !loopbackHost(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return false
		}
		if o := r.Header.Get("Origin"); !localOrigin(o) && !s.corsOrigins[o] {
			http.Error(w, "cross-origin request forbidden", http.StatusForbidden)
			return false
		}
	}
	return true
}

// HandleFileIngest serves POST /files/ingest?t=<ticket>.
func (s *Server) HandleFileIngest(w http.ResponseWriter, r *http.Request) {
	if !s.fileGuard(w, r, true) {
		return
	}
	f, err := s.fileService()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	f.ServeFileIngest(w, r)
}

// HandleFileRead serves GET /files/read?t=<ticket>.
func (s *Server) HandleFileRead(w http.ResponseWriter, r *http.Request) {
	if !s.fileGuard(w, r, false) {
		return
	}
	f, err := s.fileService()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	f.ServeFileRead(w, r)
}
