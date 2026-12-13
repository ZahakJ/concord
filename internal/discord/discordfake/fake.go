// Package discordfake is an in-process stand-in for Discord's gateway and
// REST API, for the bridge's tests (docs/DISCORD-BRIDGE.md 13): no test
// contacts Discord. It speaks TLS on a loopback port, answers the routes the
// client uses from data a test puts in it, keeps rate-limit buckets and
// sends their headers, and runs gateway sessions that can be resumed. Every
// misbehaviour a test needs is a method: a 429, a run of 5xx, a dropped
// connection, a frame that is malformed or too large, heartbeats that go
// unanswered.
package discordfake

import (
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Server is one fake Discord.
type Server struct {
	srv *httptest.Server

	mu sync.Mutex
	// Token is the bot token the fake accepts ("Bot " + Token).
	token string
	// userBot is whether /users/@me and READY say the account is a bot.
	userBot bool
	// echoAuth makes error answers repeat the Authorization header, as a
	// careless proxy might: the client must keep it out of its errors.
	echoAuth bool

	buckets  map[string]*bucket // route -> bucket
	fails    map[string][]int   // route -> statuses to answer next, in order
	limited  map[string]limit   // route -> a 429 to answer next
	requests []Request
	messages map[string][]json.RawMessage // channel -> messages, oldest first
	objects  map[string]json.RawMessage   // path -> canned answer

	heartbeatMS int
	noAck       bool
	conns       []*conn
	sessions    map[string]*session
	nextSession int
	identifies  int
	resumes     int
	frames      []string // every frame the client sent, raw
	identTimes  []time.Time
	startLimit  int // session_start_limit.remaining reported
	startReset  int // its reset_after, ms
	connected   chan struct{}
}

// Request is one REST request the fake answered.
type Request struct {
	Method, Path, Query string
	At                  time.Time
	Status              int
}

type bucket struct {
	hash       string
	limit      int
	remaining  int
	resetAfter time.Duration
	reset      time.Time
}

type limit struct {
	retryAfter float64
	global     bool
}

type session struct {
	id     string
	events []stored
	seq    int64
}

type stored struct {
	seq int64
	t   string
	d   json.RawMessage
}

type conn struct {
	ws   *websocket.Conn
	wmu  sync.Mutex
	sess *session
}

// New starts a fake that accepts token.
func New(token string) *Server {
	f := &Server{
		token:       token,
		userBot:     true,
		buckets:     map[string]*bucket{},
		fails:       map[string][]int{},
		limited:     map[string]limit{},
		messages:    map[string][]json.RawMessage{},
		objects:     map[string]json.RawMessage{},
		heartbeatMS: 41250,
		startLimit:  999,
		startReset:  1000,
		sessions:    map[string]*session{},
		connected:   make(chan struct{}, 64),
	}
	f.srv = httptest.NewUnstartedServer(http.HandlerFunc(f.serve))
	f.srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	f.srv.StartTLS()
	return f
}

// Close stops the fake.
func (f *Server) Close() {
	f.mu.Lock()
	for _, c := range f.conns {
		_ = c.ws.Close()
	}
	f.mu.Unlock()
	f.srv.Close()
}

// APIBase is the REST base the client is pointed at.
func (f *Server) APIBase() string { return f.srv.URL + "/api/v10" }

// Host is the fake's host:port.
func (f *Server) Host() string { return strings.TrimPrefix(f.srv.URL, "https://") }

// Roots holds the fake's certificate, for the client's TLS config.
func (f *Server) Roots() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(f.srv.Certificate())
	return p
}

// SetUserAccount makes the fake answer as a personal account, not a bot.
func (f *Server) SetUserAccount() { f.mu.Lock(); f.userBot = false; f.mu.Unlock() }

// EchoAuthorization makes error answers repeat the Authorization header.
func (f *Server) EchoAuthorization() { f.mu.Lock(); f.echoAuth = true; f.mu.Unlock() }

// SetBucket gives route (as "GET /channels/{c}/messages") a bucket of limit
// requests per resetAfter, reported in headers. A request past the limit
// before the reset gets a 429, as Discord answers a client that ignores the
// headers.
func (f *Server) SetBucket(route string, limit int, resetAfter time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.buckets[route] = &bucket{hash: fmt.Sprintf("h%x", len(f.buckets)+1), limit: limit, remaining: limit, resetAfter: resetAfter}
}

// RateLimitNext answers route's next request with a 429.
func (f *Server) RateLimitNext(route string, retryAfter float64, global bool) {
	f.mu.Lock()
	f.limited[route] = limit{retryAfter, global}
	f.mu.Unlock()
}

// FailNext answers route's next requests with these statuses, in order.
func (f *Server) FailNext(route string, statuses ...int) {
	f.mu.Lock()
	f.fails[route] = append(f.fails[route], statuses...)
	f.mu.Unlock()
}

// Requests returns the REST requests answered so far.
func (f *Server) Requests() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Request(nil), f.requests...)
}

// AddMessage appends a message (Discord's JSON) to a channel.
func (f *Server) AddMessage(channelID string, msg json.RawMessage) {
	f.mu.Lock()
	f.messages[channelID] = append(f.messages[channelID], msg)
	f.mu.Unlock()
}

// SetObject makes GET path (under /api/v10) answer body.
func (f *Server) SetObject(path string, body json.RawMessage) {
	f.mu.Lock()
	f.objects[path] = body
	f.mu.Unlock()
}

// ---- REST

// routeOf turns a path into its route template.
func routeOf(method, path string) string {
	parts := strings.Split(strings.TrimPrefix(path, "/api/v10"), "/")
	for i, p := range parts {
		if p != "" && p[0] >= '0' && p[0] <= '9' {
			switch {
			case i > 0 && parts[i-1] == "guilds":
				parts[i] = "{g}"
			case i > 0 && parts[i-1] == "channels":
				parts[i] = "{c}"
			case i > 0 && parts[i-1] == "messages":
				parts[i] = "{m}"
			case i > 0 && parts[i-1] == "members":
				parts[i] = "{u}"
			}
		}
	}
	return method + " " + strings.Join(parts, "/")
}

func (f *Server) serve(w http.ResponseWriter, r *http.Request) {
	if websocket.IsWebSocketUpgrade(r) && r.URL.Path == "/" {
		f.gateway(w, r)
		return
	}
	route := routeOf(r.Method, r.URL.Path)
	f.mu.Lock()
	status, body, hdrs := f.answer(r, route)
	f.requests = append(f.requests, Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, At: time.Now(), Status: status})
	f.mu.Unlock()
	for k, v := range hdrs {
		w.Header().Set(k, v)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func (f *Server) errBody(r *http.Request, code int, msg string) []byte {
	if f.echoAuth {
		msg += " (" + r.Header.Get("Authorization") + ")"
	}
	b, _ := json.Marshal(map[string]any{"code": code, "message": msg})
	return b
}

// answer decides one response. Holds f.mu.
func (f *Server) answer(r *http.Request, route string) (int, []byte, map[string]string) {
	h := map[string]string{}
	if r.Header.Get("Authorization") != "Bot "+f.token {
		return 401, f.errBody(r, 0, "401: Unauthorized"), h
	}
	if l, ok := f.limited[route]; ok {
		delete(f.limited, route)
		h["Retry-After"] = strconv.FormatFloat(l.retryAfter, 'f', -1, 64)
		if l.global {
			h["X-RateLimit-Global"] = "true"
			h["X-RateLimit-Scope"] = "global"
		} else {
			h["X-RateLimit-Scope"] = "user"
		}
		b, _ := json.Marshal(map[string]any{"message": "You are being rate limited.", "retry_after": l.retryAfter, "global": l.global})
		return 429, b, h
	}
	if b, ok := f.buckets[route]; ok {
		now := time.Now()
		if now.After(b.reset) {
			b.remaining = b.limit
			b.reset = now.Add(b.resetAfter)
		}
		h["X-RateLimit-Bucket"] = b.hash
		h["X-RateLimit-Limit"] = strconv.Itoa(b.limit)
		if b.remaining <= 0 {
			after := time.Until(b.reset).Seconds()
			h["X-RateLimit-Remaining"] = "0"
			h["X-RateLimit-Reset-After"] = strconv.FormatFloat(after, 'f', 3, 64)
			h["X-RateLimit-Scope"] = "user"
			body, _ := json.Marshal(map[string]any{"message": "You are being rate limited.", "retry_after": after, "global": false})
			return 429, body, h
		}
		b.remaining--
		h["X-RateLimit-Remaining"] = strconv.Itoa(b.remaining)
		h["X-RateLimit-Reset-After"] = strconv.FormatFloat(time.Until(b.reset).Seconds(), 'f', 3, 64)
	}
	if q := f.fails[route]; len(q) > 0 {
		f.fails[route] = q[1:]
		return q[0], f.errBody(r, 0, http.StatusText(q[0])), h
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v10")
	switch route {
	case "GET /users/@me":
		b, _ := json.Marshal(map[string]any{"id": "1100000000000000001", "username": "Concord Bridge", "bot": f.userBot})
		return 200, b, h
	case "GET /gateway/bot":
		b, _ := json.Marshal(map[string]any{"url": "wss://" + f.Host(), "shards": 1,
			"session_start_limit": map[string]int{"total": 1000, "remaining": f.startLimit, "reset_after": f.startReset, "max_concurrency": 1}})
		return 200, b, h
	case "GET /channels/{c}/messages":
		ch := strings.Split(path, "/")[2]
		after, _ := strconv.ParseUint(r.URL.Query().Get("after"), 10, 64)
		lim, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		var out []json.RawMessage
		for _, m := range f.messages[ch] {
			var id struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(m, &id)
			if n, _ := strconv.ParseUint(id.ID, 10, 64); n > after {
				out = append(out, m)
			}
		}
		if lim > 0 && len(out) > lim {
			out = out[:lim]
		}
		// Discord answers newest first.
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
		if out == nil {
			out = []json.RawMessage{}
		}
		b, _ := json.Marshal(out)
		return 200, b, h
	}
	if body, ok := f.objects[path]; ok && r.Method == "GET" {
		return 200, body, h
	}
	return 404, f.errBody(r, 10003, "Unknown"), h
}

// ---- gateway

var upgrader = websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

// SetHeartbeat sets the interval the fake's hello asks for.
func (f *Server) SetHeartbeat(d time.Duration) {
	f.mu.Lock()
	f.heartbeatMS = int(d / time.Millisecond)
	f.mu.Unlock()
}

// StopAcking makes the fake ignore heartbeats from now on.
func (f *Server) StopAcking() { f.mu.Lock(); f.noAck = true; f.mu.Unlock() }

// ResumeAcking undoes StopAcking.
func (f *Server) ResumeAcking() { f.mu.Lock(); f.noAck = false; f.mu.Unlock() }

// Counts returns how many identifies and resumes the fake has seen.
func (f *Server) Counts() (identifies, resumes int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.identifies, f.resumes
}

// SetIdentifyLimit sets what /gateway/bot reports of the day's identifies.
func (f *Server) SetIdentifyLimit(remaining int, resetAfter time.Duration) {
	f.mu.Lock()
	f.startLimit, f.startReset = remaining, int(resetAfter/time.Millisecond)
	f.mu.Unlock()
}

// IdentifyTimes returns when each identify arrived.
func (f *Server) IdentifyTimes() []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Time(nil), f.identTimes...)
}

// Frames returns every frame the client sent on the gateway, raw.
func (f *Server) Frames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.frames...)
}

// Connected delivers once each time a session becomes ready or resumed.
func (f *Server) Connected() <-chan struct{} { return f.connected }

func (f *Server) gateway(w http.ResponseWriter, r *http.Request) {
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := &conn{ws: ws}
	f.mu.Lock()
	f.conns = append(f.conns, c)
	hb := f.heartbeatMS
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		for i, x := range f.conns {
			if x == c {
				f.conns = append(f.conns[:i], f.conns[i+1:]...)
				break
			}
		}
		f.mu.Unlock()
		_ = ws.Close()
	}()
	c.write(map[string]any{"op": 10, "d": map[string]int{"heartbeat_interval": hb}})
	for {
		_, b, err := ws.ReadMessage()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.frames = append(f.frames, string(b))
		f.mu.Unlock()
		var p struct {
			Op int             `json:"op"`
			D  json.RawMessage `json:"d"`
		}
		if json.Unmarshal(b, &p) != nil {
			c.closeWith(4002)
			return
		}
		switch p.Op {
		case 1:
			f.mu.Lock()
			skip := f.noAck
			f.mu.Unlock()
			if !skip {
				c.write(map[string]any{"op": 11})
			}
		case 2:
			var d struct {
				Token string `json:"token"`
			}
			_ = json.Unmarshal(p.D, &d)
			f.mu.Lock()
			if d.Token != f.token {
				f.mu.Unlock()
				c.closeWith(4004)
				return
			}
			f.identifies++
			f.identTimes = append(f.identTimes, time.Now())
			f.nextSession++
			s := &session{id: fmt.Sprintf("fake-session-%d", f.nextSession)}
			f.sessions[s.id] = s
			c.sess = s
			ready := map[string]any{"v": 10, "session_id": s.id, "resume_gateway_url": "wss://" + f.Host(),
				"user":   map[string]any{"id": "1100000000000000001", "username": "Concord Bridge", "bot": f.userBot},
				"guilds": []any{}}
			f.emitLocked(s, "READY", ready)
			f.mu.Unlock()
			select {
			case f.connected <- struct{}{}:
			default:
			}
		case 6:
			var d struct {
				Token     string `json:"token"`
				SessionID string `json:"session_id"`
				Seq       int64  `json:"seq"`
			}
			_ = json.Unmarshal(p.D, &d)
			f.mu.Lock()
			if d.Token != f.token {
				f.mu.Unlock()
				c.closeWith(4004)
				return
			}
			s, ok := f.sessions[d.SessionID]
			if !ok {
				f.mu.Unlock()
				c.write(map[string]any{"op": 9, "d": false})
				continue
			}
			f.resumes++
			c.sess = s
			for _, e := range s.events {
				if e.seq > d.Seq {
					c.write(map[string]any{"op": 0, "s": e.seq, "t": e.t, "d": e.d})
				}
			}
			f.emitLocked(s, "RESUMED", map[string]any{})
			f.mu.Unlock()
			select {
			case f.connected <- struct{}{}:
			default:
			}
		}
	}
}

// emitLocked appends a dispatch to session s and sends it to the
// connection bound to s, if any. Holds f.mu.
func (f *Server) emitLocked(s *session, t string, d any) {
	raw, _ := json.Marshal(d)
	s.seq++
	s.events = append(s.events, stored{seq: s.seq, t: t, d: raw})
	for _, c := range f.conns {
		if c.sess == s {
			c.write(map[string]any{"op": 0, "s": s.seq, "t": t, "d": json.RawMessage(raw)})
		}
	}
}

// Dispatch sends an event to every live session, kept for resumes. Sent
// while no connection is up, it waits in the session for the resume.
func (f *Server) Dispatch(t string, d any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.sessions {
		f.emitLocked(s, t, d)
	}
}

// Drop closes every gateway connection with code.
func (f *Server) Drop(code int) {
	f.mu.Lock()
	cs := append([]*conn(nil), f.conns...)
	f.mu.Unlock()
	for _, c := range cs {
		c.closeWith(code)
	}
}

// ForgetSessions makes every session unknown, so a resume is refused and
// the client must identify again.
func (f *Server) ForgetSessions() {
	f.mu.Lock()
	f.sessions = map[string]*session{}
	f.mu.Unlock()
}

// SendRaw writes b as one text frame to every connection.
func (f *Server) SendRaw(b []byte) {
	f.mu.Lock()
	cs := append([]*conn(nil), f.conns...)
	f.mu.Unlock()
	for _, c := range cs {
		c.wmu.Lock()
		_ = c.ws.WriteMessage(websocket.TextMessage, b)
		c.wmu.Unlock()
	}
}

// SendOp writes an opcode with data to every connection (7: reconnect, 9:
// invalid session).
func (f *Server) SendOp(op int, d any) {
	b, _ := json.Marshal(map[string]any{"op": op, "d": d})
	f.SendRaw(b)
}

func (c *conn) write(v any) {
	b, _ := json.Marshal(v)
	c.wmu.Lock()
	_ = c.ws.WriteMessage(websocket.TextMessage, b)
	c.wmu.Unlock()
}

func (c *conn) closeWith(code int) {
	c.wmu.Lock()
	_ = c.ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""), time.Now().Add(time.Second))
	c.wmu.Unlock()
	_ = c.ws.Close()
}
