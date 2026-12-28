// Package httpapi is the transport shared by ALL front ends: the browser-served
// web build, the native Wails desktop build, and the in-process loopback server
// the mobile shells talk to. Method calls arrive at POST /rpc and live events
// stream over GET /events (SSE).
package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sync"

	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/bridge"
	"github.com/ZahakJ/concord/internal/store"
)

// sseEvent is one Server-Sent Event fanned out to connected clients.
type sseEvent struct {
	name string
	data any
}

// Server bridges HTTP to the transport-agnostic bridge and fans events out
// over SSE. trusted=true (the native Wails webview, which no external site can
// reach) skips the cross-origin CSRF guard the browser build needs.
type Server struct {
	b       *bridge.Bridge
	trusted bool

	// authToken, when non-empty, is required on every request: as an
	// `Authorization: Bearer <token>` header on /rpc and a `?token=` query
	// parameter on /events (EventSource cannot set headers). Desktop builds
	// leave it empty; the mobile shells set it because loopback on Android is
	// reachable by every other app on the device — the Origin check below is a
	// browser CSRF guard, not authentication.
	// tokenMu guards authToken, which rotateToken may replace while requests
	// are in flight (launch.go). revoked is closed on each rotation, ending
	// every event stream opened under the old token; onRotate, when set, is
	// told the new token.
	tokenMu   sync.RWMutex
	rotateMu  sync.Mutex
	authToken string
	revoked   chan struct{}
	onRotate  func(token string)
	revokers  []func()
	launchCmd string // guarded by tokenMu

	// dispatch runs one RPC: the bridge's Dispatch, replaced only by tests.
	dispatch func(method string, args []json.RawMessage) (any, error)

	// files serves the large-file endpoints when set (tests); otherwise the
	// bridge's service does (files.go).
	files func() (fileEndpoints, error)

	// launch holds the single-use codes that buy authToken (launch.go).
	launch *launchCodes

	// corsOrigins are Origin values (beyond loopback ones) that receive CORS
	// response headers, letting a webview served from its own scheme — Capacitor's
	// capacitor://localhost (iOS) and http://localhost (Android) — read responses.
	corsOrigins map[string]bool

	mu sync.Mutex
	// clients maps each open /events stream to the client id its page named
	// itself by ("" when it named none), so a call's signalling can go to the
	// one page carrying the call.
	clients map[chan sseEvent]string
	// lossy marks the streams that had to drop an event since they last said
	// so (send never blocks the core on a slow page). Guarded by mu.
	lossy map[chan sseEvent]bool
}

// Option configures optional Server behavior.
type Option func(*Server)

// WithAuthToken requires the given bearer token on every request. Used by the
// mobile shells; desktop builds don't pass it.
func WithAuthToken(token string) Option {
	return func(s *Server) { s.authToken = token }
}

// WithCORSOrigins allows the given webview origins to make cross-origin
// requests to the server (Capacitor's capacitor://localhost and
// http://localhost). Origins are matched exactly.
func WithCORSOrigins(origins []string) Option {
	return func(s *Server) {
		s.corsOrigins = make(map[string]bool, len(origins))
		for _, o := range origins {
			s.corsOrigins[o] = true
		}
	}
}

func New(ctx context.Context, trusted bool, opts ...Option) *Server {
	return NewWith(bridge.New(ctx), trusted, opts...)
}

func NewWith(b *bridge.Bridge, trusted bool, opts ...Option) *Server {
	s := &Server{b: b, trusted: trusted, clients: map[chan sseEvent]string{}, lossy: map[chan sseEvent]bool{}, launch: newLaunchCodes(), revoked: make(chan struct{})}
	s.dispatch = b.Dispatch
	for _, o := range opts {
		o(s)
	}
	return s
}

// Bridge returns the underlying bridge (the owner closes it on shutdown).
func (s *Server) Bridge() *bridge.Bridge { return s.b }

// WireSSE routes bridge events to connected /events (SSE) clients. The browser
// build calls this; the Wails build routes events through the native runtime
// instead, so it doesn't.
func (s *Server) WireSSE() {
	s.b.OnMessage = func(m bridge.MessageView) { s.broadcast(sseEvent{"message", m}) }
	s.b.OnPresence = func() { s.broadcast(sseEvent{"presence", nil}) }
	s.b.OnVoicePresence = func(v bridge.VoicePresence) { s.broadcast(sseEvent{"voice-presence", v}) }
	// A call's signalling goes only to the page holding the call: the page
	// that answers it is the page the audio goes to (bridge/voicelife.go).
	s.b.OnVoiceSignal = func(v bridge.VoiceSignal) { s.send(sseEvent{"voice-signal", v}, s.b.VoiceSignalClientsFor(v)) }
	s.b.OnVoiceSeat = func(v bridge.VoiceSeats) { s.broadcast(sseEvent{"voice-seat", v}) }
	s.b.OnTyping = func(t bridge.TypingInfo) { s.broadcast(sseEvent{"typing", t}) }
	s.b.OnPanel = func(p bridge.PanelChange) { s.broadcast(sseEvent{"panel", p}) }
	s.b.OnGuildUpdate = func() { s.broadcast(sseEvent{"guild-updated", nil}) }
	s.b.OnGuildInvite = func(inv appsvc.GuildInvite) { s.broadcast(sseEvent{"guild-invite", inv}) }
	s.b.OnReadState = func(r bridge.ReadStateView) { s.broadcast(sseEvent{"read-state", r}) }
	s.b.OnReceipts = func(r bridge.ReceiptsView) { s.broadcast(sseEvent{"receipts", r}) }
	s.b.OnHidden = func(h bridge.HiddenView) { s.broadcast(sseEvent{"message-hidden", h}) }
	s.b.OnChatPrefs = func(m map[string]store.ChatPref) { s.broadcast(sseEvent{"chat-prefs", m}) }
	s.b.OnStory = func(u bridge.StoryUpdate) { s.broadcast(sseEvent{"story", u}) }
	s.b.OnChronicleImport = func(p appsvc.ChatImportProgress) { s.broadcast(sseEvent{"chronicle-import", p}) }
	s.b.OnAppLock = func(gated bool) { s.broadcast(sseEvent{"applock", map[string]bool{"gated": gated}}) }
	// Page values another page of this account wrote (lib/pagestore.js): each
	// open page takes the change into its own copy.
	s.b.OnPageValues = func(c bridge.PageValuesChange) { s.broadcast(sseEvent{"page-values", c}) }
	// The event says only that a join link waits; the code goes to the page
	// that asks for it, once (TakeJoinCode).
	s.b.OnJoinLink = func() { s.broadcast(sseEvent{"join-link", nil}) }
}

// maxRPCBody caps one /rpc request. The largest legal call is a file at the
// core's 25 MiB bound as a base64 data URL (about 34 MiB) with a poster
// beside it; a batch of page values is split by the page well below this.
const maxRPCBody = 48 << 20

// rpcRequest/rpcResponse are the POST /rpc envelope. args are decoded per method.
type rpcRequest struct {
	Method string            `json:"method"`
	Args   []json.RawMessage `json:"args"`
}

type rpcResponse struct {
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
	// Code and Detail are set for an error the UI branches on (one that has an
	// ErrorCode method, see bridge.CodedError), so the outcome is read from a
	// field and never from the wording of Error.
	Code   string `json:"code,omitempty"`
	Detail any    `json:"detail,omitempty"`
}

// applyCORS emits CORS headers when the request Origin is an allowed webview
// origin, and reports whether it handled an OPTIONS preflight.
func (s *Server) applyCORS(w http.ResponseWriter, r *http.Request) (preflight bool) {
	origin := r.Header.Get("Origin")
	if origin == "" || !s.corsOrigins[origin] {
		return false
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Vary", "Origin")
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Methods", "POST, GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		w.Header().Set("Access-Control-Max-Age", "3600")
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	return false
}

// authorized checks the bearer token (or ?token= for SSE). True when no token
// is configured (desktop builds).
func (s *Server) authorized(r *http.Request) bool {
	token := s.token()
	if token == "" {
		return true
	}
	supplied := r.URL.Query().Get("token")
	if h := r.Header.Get("Authorization"); len(h) > 7 && h[:7] == "Bearer " {
		supplied = h[7:]
	}
	return subtle.ConstantTimeCompare([]byte(supplied), []byte(token)) == 1
}

// Token is the bearer token in force now, for a self-update restart to hand
// to the new image (bridge.CarryToken).
func (s *Server) Token() string { return s.token() }

// token is the bearer token in force now ("" when none is required).
func (s *Server) token() string {
	s.tokenMu.RLock()
	defer s.tokenMu.RUnlock()
	return s.authToken
}

func (s *Server) HandleRPC(w http.ResponseWriter, r *http.Request) {
	if s.applyCORS(w, r) {
		return
	}
	// Taken before the token is checked, as in HandleEvents: a call that was
	// authorized under a token that a rotation then replaced is told apart
	// after it ran (below).
	s.tokenMu.RLock()
	revoked := s.revoked
	s.tokenMu.RUnlock()
	if !s.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	// CSRF guard (browser build only): the RPC surface is powerful (send/kick/
	// ban, profile changes, joining invites). It binds to loopback, but any
	// website the user visits could otherwise drive it with a cross-origin
	// "simple" request. Reject a foreign Origin; same-origin requests send a
	// loopback Origin or none. Also defeats DNS-rebinding. The native webview is
	// trusted (unreachable from other origins), so it skips this. Allowed CORS
	// origins (the mobile webviews) pass explicitly — they carry a bearer token
	// besides.
	if !s.trusted && !localOrigin(r.Header.Get("Origin")) && !s.corsOrigins[r.Header.Get("Origin")] {
		http.Error(w, "cross-origin request forbidden", http.StatusForbidden)
		return
	}
	var req rpcRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRPCBody)).Decode(&req); err != nil {
		writeJSON(w, rpcResponse{Error: "bad request"})
		return
	}
	var result any
	var err error
	if req.Method == "ChooseImportPath" && !s.trusted && !sameMachine(r) {
		err = errNotThisMachine
	} else {
		result, err = s.dispatch(req.Method, req.Args)
	}
	if info, ok := result.(bridge.PickerInfo); ok && !s.trusted && !sameMachine(r) {
		info.Native, info.Via = false, ""
		result = info
	}
	// The token this call was authorized with was rotated away while it ran.
	// Whatever it set up after the rotation's revoke hooks (a device-link
	// offer, say) is withdrawn by running them again, and its answer, which
	// could carry exactly that, goes nowhere.
	select {
	case <-revoked:
		s.revoke()
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	default:
	}
	resp := rpcResponse{Result: result}
	if err != nil {
		resp.Error = err.Error()
		var coded interface {
			ErrorCode() string
			ErrorDetail() any
		}
		if errors.As(err, &coded) {
			resp.Code, resp.Detail = coded.ErrorCode(), coded.ErrorDetail()
		}
	}
	writeJSON(w, resp)
}

// HandleEvents streams bridge events to a client via Server-Sent Events.
func (s *Server) HandleEvents(w http.ResponseWriter, r *http.Request) {
	if s.applyCORS(w, r) {
		return
	}
	// Taken before the token is checked, so a rotation between the two still
	// ends this stream rather than leaving it open on a token that is gone.
	s.tokenMu.RLock()
	revoked := s.revoked
	s.tokenMu.RUnlock()
	if !s.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	// This stream's lifetime IS the client's lifetime, which is what the
	// background-pacing vote needs and cannot get from /rpc: an RPC call is
	// over the moment it answers, so nothing about it says whether the page
	// that made it still exists. A tab that hides reports itself hidden and
	// keeps voting; a tab that is closed — or a laptop whose lid came down —
	// simply stops, and the deferred DropClient takes it out of the vote so it
	// cannot pin the node to the foreground cadence forever. See
	// bridge/visibility.go.
	id := r.URL.Query().Get("client")
	if id != "" {
		s.b.AttachClient(id)
		defer s.b.DropClient(id)
	}

	ch := make(chan sseEvent, 16)
	s.addClient(ch, id)
	defer s.removeClient(ch)

	// Answer now, not with the first event. The browser holds an EventSource
	// at CONNECTING until the response headers arrive, and Go sends them with
	// the first flush, so a stream dialled into a quiet node never opened —
	// and its `open` is what tells the page to fetch what it missed while the
	// last stream was dead (a phone back from the background redials into
	// exactly that quiet). The comment line is ignored by EventSource.
	fmt.Fprint(w, ": ok\n\n")
	flusher.Flush()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-revoked: // the token this stream was opened with is gone
			return
		case ev := <-ch:
			payload, _ := json.Marshal(ev.data)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.name, payload)
			// Caught up with a stream that dropped events while it was full:
			// the page is told, and reads again what it shows (a burst of
			// history rows, a new member's catch-up, overflows the buffer).
			if len(ch) == 0 && s.takeLossy(ch) {
				fmt.Fprint(w, "event: events-lost\ndata: null\n\n")
			}
			flusher.Flush()
		}
	}
}

func (s *Server) addClient(ch chan sseEvent, id string) {
	s.mu.Lock()
	s.clients[ch] = id
	s.mu.Unlock()
}

func (s *Server) removeClient(ch chan sseEvent) {
	s.mu.Lock()
	delete(s.clients, ch)
	delete(s.lossy, ch)
	s.mu.Unlock()
}

// takeLossy reports whether the stream dropped an event since it was last
// asked, and clears the mark.
func (s *Server) takeLossy(ch chan sseEvent) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.lossy[ch] {
		return false
	}
	delete(s.lossy, ch)
	return true
}

func (s *Server) broadcast(ev sseEvent) { s.send(ev, nil) }

// send fans an event out to the streams of the named clients, or to every
// stream when to is nil.
func (s *Server) send(ev sseEvent, to []string) {
	// Behind the App Lock gate the page hears only that the gate moved and a
	// call's signalling; what it missed it fetches again once the fingerprint
	// opens it.
	if s.b.Gated() && !s.b.GateEventAllowed(ev.name) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch, id := range s.clients {
		if to != nil && !slices.Contains(to, id) {
			continue
		}
		select {
		case ch <- ev:
		default: // drop for a slow client rather than block the Service
			// ... and say so once it has caught up (HandleEvents).
			s.lossy[ch] = true
		}
	}
}

// localOrigin reports whether an Origin header is safe to accept: empty (a
// non-browser client or a same-origin request that sends no Origin) or a
// loopback host. A page on any real website carries its own Origin and is
// rejected.
func localOrigin(origin string) bool {
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	switch u.Hostname() {
	case "127.0.0.1", "localhost", "::1", "[::1]":
		return true
	default:
		return false
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
