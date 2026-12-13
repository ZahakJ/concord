package httpapi

import (
	"net"
	"net/http"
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
func HostGuard(listenAddr string, next http.Handler) http.Handler {
	_, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		port = ""
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hostMatches(r.Host, port) {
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
