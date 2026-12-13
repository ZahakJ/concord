package httpapi

import (
	"net"
	"net/http"
	"strings"
)

// HostGuard refuses every request whose Host header does not name the
// address the server listens on.
//
// A web page can point a DNS name it controls at 127.0.0.1 (DNS rebinding)
// and then talk to the local server as a same-origin page of its own: the
// Origin checks pass, because the origin is the attacker's name. What it
// cannot change is the Host header, which carries that name. So the host
// must be an IP literal or "localhost", the names a browser reaches without
// asking anyone's DNS, and the port must be the one listened on. A proxy in
// front of a unix socket sets its own Host and is not guarded here.
//
// listenAddr is the listener's real address (ln.Addr()), so a configured
// port 0 guards the port actually bound. extra names further hosts to accept
// (CONCORD_WEB_HOSTS: a LAN or mesh name, a TCP reverse proxy's): an entry
// "name" accepts that name on any port, "name:port" only on that port. Each
// is a name the user vouches for; a name an attacker controls would let a
// rebinding page in again.
func HostGuard(listenAddr string, extra []string, next http.Handler) http.Handler {
	_, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		port = ""
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hostMatches(r.Host, port) && !hostListed(r.Host, extra) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func hostMatches(host, port string) bool {
	h, p, err := net.SplitHostPort(host)
	if err != nil {
		h, p = host, "80"
	}
	if port != "" && p != port {
		return false
	}
	return h == "localhost" || net.ParseIP(h) != nil
}

// ParseHosts reads CONCORD_WEB_HOSTS: names (or name:port) separated by
// commas or spaces, lowercased.
func ParseHosts(v string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' }) {
		out = append(out, strings.ToLower(f))
	}
	return out
}

// hostListed reports whether host is one of the listed names: exactly, or by
// name alone when the entry has no port.
func hostListed(host string, list []string) bool {
	if host == "" || len(list) == 0 {
		return false
	}
	host = strings.ToLower(host)
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	for _, e := range list {
		if e == host {
			return true
		}
		if _, _, err := net.SplitHostPort(e); err != nil && e == name {
			return true
		}
	}
	return false
}

// OriginGuard is HostGuard for a server with an origin of its own
// (main_web_origin.go): only that exact host:port passes, plus the listed
// extra hosts. Anything else, IP literals and localhost included, is
// answered 421 Misdirected Request, without naming the right address: a tab
// still open on the old http://127.0.0.1:<port> origin reads the status and
// tells its user to open Concord from the launcher (lib/api.js), and nothing
// that asks learns the label. host is asked on every request: the label can
// change while the server runs (ServiceWorkerGuard).
func OriginGuard(host func() string, extra []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Host, host()) && !hostListed(r.Host, extra) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusMisdirectedRequest)
			_, _ = w.Write([]byte("Concord has moved to its own address: open it again from your launcher.\n"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ServiceWorkerGuard refuses every request a browser makes to fetch a
// service worker script (the Service-Worker: script header), and calls
// onScript once per such request. The page never registers one
// (keydoor.test.mjs), so the request means a page that is not Concord's ran
// on Concord's origin: a process that held the port while Concord was down,
// and was told the label by a tab or a bookmark. Its worker would outlive it
// and sit between the browser and the real core; the browser checks the
// script again from time to time, which is when this sees it. Behind
// OriginGuard, only a request to the current address arrives here, so a
// process that does not know the label cannot trigger onScript.
func ServiceWorkerGuard(onScript func(), next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Service-Worker") != "" {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "Concord serves no service worker", http.StatusForbidden)
			onScript()
			return
		}
		next.ServeHTTP(w, r)
	})
}
