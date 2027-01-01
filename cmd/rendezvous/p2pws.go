package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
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

// Every caller through the door would otherwise reach the node from
// 127.0.0.1, and the node's limits that count by address (libp2p's
// connections per address, the relay's reservations per address) would count
// all of them as one device: the door would serve 16 devices behind NAT in
// all, and one person with 16 throwaway identities could take every slot.
// So the gateway, the only place that knows the caller, dials the listener
// from a loopback source address of the caller's own: 127.x.y.z from a keyed
// hash of the caller's address (clientIP: Fly-Client-IP behind fly). The key
// is random per process, so nobody can pick an address that collides with
// another caller's. Linux binds any address in 127.0.0.0/8 without setup.
var doorKey = func() []byte {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		panic(err)
	}
	return k
}()

// doorSource is the loopback address the door dials from for caller.
func doorSource(caller string) net.IP {
	m := hmac.New(sha256.New, doorKey)
	m.Write([]byte(caller))
	h := m.Sum(nil)
	// 127.1.0.1 to 127.254.255.254: never 127.0.0.1 itself, never a .0 or .255.
	return net.IPv4(127, 1+h[0]%254, h[1], 1+h[2]%254)
}

// doorCaller names the caller for the door's per-caller limits and source
// address. A variable only for the tests, whose callers all come from one
// address.
var doorCaller = clientIP

// The door's own caps on concurrent connections, so it cannot use up the
// descriptors the guest gateway needs: per caller (one public address: a
// household, or an office's guest Wi-Fi with many people behind it) and in
// all. Past either, 503.
var (
	doorPerCaller = 32
	doorTotal     = 512
)

type doorLimit struct {
	mu    sync.Mutex
	total int
	by    map[string]int
}

var door = &doorLimit{by: map[string]int{}}

// take reserves a connection for caller, or reports false at a cap.
func (d *doorLimit) take(caller string) bool {
	return d.takeUpTo(caller, doorPerCaller, doorTotal) == nil
}

// takeUpTo is take with caps of its own, and says which one was met.
func (d *doorLimit) takeUpTo(caller string, perCaller, total int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.total >= total {
		return errEdgeFull
	}
	if d.by[caller] >= perCaller {
		return errEdgeCaller
	}
	d.total++
	d.by[caller]++
	return nil
}

func (d *doorLimit) give(caller string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.total--
	if d.by[caller]--; d.by[caller] <= 0 {
		delete(d.by, caller)
	}
}

// spliceP2PWS hands the connection to the listener: the request as it came,
// then bytes both ways until either side closes. The listener answers the
// upgrade itself. The server's read and write deadlines are cleared, as
// gorilla does for the guest socket; libp2p keeps its own liveness.
func spliceP2PWS(target string, w http.ResponseWriter, r *http.Request) {
	caller := doorCaller(r)
	if !door.take(caller) {
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return
	}
	defer door.give(caller)
	d := net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{IP: doorSource(caller)}}
	back, err := d.Dial("tcp", target)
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
