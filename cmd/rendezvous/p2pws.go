package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	ma "github.com/multiformats/go-multiaddr"
)

// libp2p over the guest gateway's port. A network that lets only HTTPS out
// (guest Wi-Fi, a hotel, many offices) blocks tcp/4001 and all UDP, so a
// device on it cannot reach this node's raw libp2p port at all. fly.io
// terminates TLS on 443 in front of the gateway; libp2p's WebSocket transport
// rides that: the node listens for libp2p WebSockets on loopback, and the
// gateway hands every WebSocket upgrade for "/" to that listener byte for byte.
// Devices dial /dns/<host>/tcp/443/tls/ws/p2p/<id>, which every Concord core
// can (go-libp2p's default transports include WebSockets).

// p2pWSPort is the loopback port of the node's libp2p WebSocket listener, or ""
// when the gateway is off.
func p2pWSPort() string {
	if p := os.Getenv("CONCORD_P2P_WS_PORT"); p != "" {
		return p
	}
	return "4002"
}

// p2pWSListen is the listen address for it.
func p2pWSListen(port string) string { return "/ip4/127.0.0.1/tcp/" + port + "/ws" }

// p2pWSPublic is the address devices dial through the gateway's TLS front, or
// nil without a public host. CONCORD_P2P_WS_PUBLIC_PORT is the port the front
// listens on (443 on fly).
// CONCORD_P2P_WS_ADDR, a whole multiaddr, overrides both (a node behind some
// other front, or the e2e suite's HTTPS-only network).
func p2pWSPublic(host string) ma.Multiaddr {
	if s := os.Getenv("CONCORD_P2P_WS_ADDR"); s != "" {
		a, err := ma.NewMultiaddr(s)
		if err != nil {
			return nil
		}
		return a
	}
	if host == "" {
		return nil
	}
	port := os.Getenv("CONCORD_P2P_WS_PUBLIC_PORT")
	if port == "" {
		port = "443"
	}
	a, err := ma.NewMultiaddr(fmt.Sprintf("/dns/%s/tcp/%s/tls/ws", host, port))
	if err != nil {
		return nil
	}
	return a
}

// p2pWSAddrs drops the loopback WebSocket listener from what the node tells
// others (nobody else can dial it) and adds the public address in front of it,
// so the relay addresses in a reservation, and with them every NAT'd device's
// circuit address, include a path that needs nothing but HTTPS.
func p2pWSAddrs(public ma.Multiaddr) func([]ma.Multiaddr) []ma.Multiaddr {
	return func(in []ma.Multiaddr) []ma.Multiaddr {
		out := make([]ma.Multiaddr, 0, len(in)+1)
		for _, a := range in {
			if isLoopbackWS(a) {
				continue
			}
			out = append(out, a)
		}
		if public != nil {
			out = append(out, public)
		}
		return out
	}
}

func isLoopbackWS(a ma.Multiaddr) bool {
	ws := false
	loop := false
	ma.ForEach(a, func(c ma.Component) bool {
		switch c.Protocol().Code {
		case ma.P_WS:
			ws = true
		case ma.P_IP4, ma.P_IP6:
			if ip := net.IP(c.RawValue()); ip.IsLoopback() {
				loop = true
			}
		}
		return true
	})
	return ws && loop
}

// isP2PUpgrade reports whether r is a libp2p WebSocket: an upgrade for "/".
// The guest relay's own socket is /guest/ws and never matches.
func isP2PUpgrade(r *http.Request) bool {
	return r.URL.Path == "/" && strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

// withP2PWS sends libp2p WebSocket upgrades to the loopback listener at
// target and everything else to next.
func withP2PWS(target string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isP2PUpgrade(r) {
			next.ServeHTTP(w, r)
			return
		}
		spliceP2PWS(target, w, r)
	})
}

// spliceP2PWS hands the connection to the listener: the request as it came,
// then bytes both ways until either side closes. The listener answers the
// upgrade itself. The server's read and write deadlines are cleared, as
// gorilla does for the guest socket; libp2p keeps its own liveness.
func spliceP2PWS(target string, w http.ResponseWriter, r *http.Request) {
	back, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		back.Close()
		http.Error(w, "unavailable", http.StatusInternalServerError)
		return
	}
	front, buf, err := hj.Hijack()
	if err != nil {
		back.Close()
		return
	}
	_ = front.SetDeadline(time.Time{})
	r.Body = http.NoBody
	if err := r.Write(back); err != nil {
		front.Close()
		back.Close()
		return
	}
	// Whatever the server had already read past the request is in buf.
	go func() {
		_, _ = io.Copy(back, buf)
		back.Close()
		front.Close()
	}()
	_, _ = io.Copy(front, back)
	front.Close()
	back.Close()
}
