package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// Gateway intents (Discord's bit numbers).
const (
	IntentGuilds                Intents = 1 << 0
	IntentGuildMembers          Intents = 1 << 1
	IntentGuildEmojis           Intents = 1 << 3
	IntentGuildMessages         Intents = 1 << 9
	IntentGuildMessageReactions Intents = 1 << 10
	IntentMessageContent        Intents = 1 << 15

	// BridgeIntents is what the mirror reads: channels, roles and members,
	// emoji, messages with their content, and reactions (11: the Message
	// Content and Server Members intents).
	BridgeIntents = IntentGuilds | IntentGuildMembers | IntentGuildEmojis |
		IntentGuildMessages | IntentGuildMessageReactions | IntentMessageContent
)

// Intents is a gateway intents bitfield.
type Intents int

// Gateway opcodes.
const (
	opDispatch       = 0
	opHeartbeat      = 1
	opIdentify       = 2
	opResume         = 6
	opReconnect      = 7
	opInvalidSession = 9
	opHello          = 10
	opHeartbeatACK   = 11
)

const (
	// maxFrameBytes caps one gateway frame. A GUILD_CREATE for a large server
	// is the biggest thing Discord sends unasked; the bridge does not ask for
	// member chunks over the gateway.
	maxFrameBytes = 8 << 20
	// The heartbeat interval Discord may set, in milliseconds (the least is
	// Client.minBeatMS, a second but for tests).
	maxHeartbeat = 10 * 60 * 1000
	// identifySpacing is the least time between two identifies
	// (max_concurrency 1: one identify per five seconds).
	identifySpacing = 5 * time.Second
	// sendBudget is what the client sends a connection in sendWindow, under
	// Discord's 120 a minute; heartbeats always go.
	sendWindow = time.Minute
	sendBudget = 110
	// maxResumeFails is how many resumes in a row may fail to connect before
	// the session is dropped and the client identifies afresh.
	maxResumeFails = 3
	helloWait      = 20 * time.Second
	writeWait      = 10 * time.Second
)

// Event is one dispatch from the gateway: its name, sequence and data, the
// data capped by maxFrameBytes and otherwise raw. DecodeMessage and the
// runner's own decoders read it.
type Event struct {
	Type string
	Seq  int64
	Data json.RawMessage
	// Skipped: the dispatch was larger than the frame cap and was read and
	// dropped, not kept; Data is nil. GuildID is the guild it was about when
	// that could be read. The runner fetches that guild over REST instead
	// (a GUILD_CREATE for a very large server is the likely case).
	Skipped bool
	GuildID string
}

var (
	// ErrGatewayFatal wraps a close Discord means as final: bad intents, a
	// disallowed intent, an API version it no longer serves.
	ErrGatewayFatal = errors.New("discord: the gateway refused the connection")

	errReconnect      = errors.New("discord: gateway asked to reconnect")
	errInvalidSession = errors.New("discord: gateway invalidated the session")
	// errSessionGone: the session cannot be resumed; identify afresh.
	errSessionGone = fmt.Errorf("%w for good", errInvalidSession)
	errZombie      = errors.New("discord: gateway stopped acknowledging heartbeats")
	errFrame       = errors.New("discord: malformed gateway frame")
)

var (
	eventNameRe = regexp.MustCompile(`^[A-Z0-9_]{1,64}$`)
	sessionIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

// frame is a gateway payload.
type frame struct {
	Op int             `json:"op"`
	D  json.RawMessage `json:"d"`
	S  *int64          `json:"s"`
	T  *string         `json:"t"`

	// A dispatch too large to keep (skim.go): its data is gone, and guild
	// is the guild it was about, when the skim found one.
	skipped       bool
	guild, dataID string
}

// decodeFrame reads one gateway payload strictly: an object, a known opcode,
// a dispatch with a name and a positive sequence.
func decodeFrame(b []byte) (frame, error) {
	var f frame
	if len(b) > maxFrameBytes || len(b) == 0 || b[0] != '{' {
		return frame{}, errFrame
	}
	if err := decodeStrict(b, &f); err != nil {
		return frame{}, errFrame
	}
	switch f.Op {
	case opDispatch:
		if f.T == nil || !eventNameRe.MatchString(*f.T) || f.S == nil || *f.S <= 0 {
			return frame{}, errFrame
		}
	case opHeartbeat, opReconnect, opInvalidSession, opHello, opHeartbeatACK:
	default:
		return frame{}, errFrame
	}
	return f, nil
}

// gateway is the live connection's state across reconnects.
type gateway struct {
	c       *Client
	intents Intents
	sink    func(Event)
	gap     func()

	sessionID    string
	resumeURL    string
	seq          int64
	hadSession   bool // a session existed before, so a fresh identify is a gap
	lastIdentify time.Time
}

// Stream connects to the gateway and delivers every dispatch to sink until
// ctx ends. It reconnects by itself, resumes when Discord allows and
// identifies again when it does not; a fresh session after an earlier one
// may have missed events, and gap is called when its READY arrives, so the
// runner catches up through REST (10, 4.5). A dispatch too large to keep is
// delivered with Skipped set and no data (Event).
//
// sink is called on one goroutine, in the order events were read, and gap
// off the read loop; neither holds the connection (see below). A gap has
// returned before any event read after it is delivered. It returns ctx's error, or the error that ended it for good:
// ErrUnauthorized, or one wrapping ErrGatewayFatal.
func (c *Client) Stream(ctx context.Context, intents Intents, sink func(Event), gap func()) error {
	if sink == nil {
		sink = func(Event) {}
	}
	if gap == nil {
		gap = func() {}
	}
	// The read loop never waits on the caller: events go through a queue to
	// a goroutine of their own, and a gap is called off the read loop. A
	// sink that stalls would otherwise hold the read loop, whose heartbeat
	// then closes the socket as a zombie while the loop, still inside the
	// sink, never returns to connect again: the process runs and nothing
	// arrives. A queue that fills is dropped for a gap, which the caller
	// fills from REST.
	//
	// Order is kept all the same: a gap owed has been called, and has
	// returned, before any event read after it reaches the sink. The
	// caller applies a live message newer than its cursor at once, so one
	// that arrived ahead of the gap would carry the cursor past everything
	// the gap was there to fetch, for good. The gap is therefore owed by a
	// flag the read loop sets, and paid under one lock either by a
	// goroutine started for it (at once, when no event follows) or by the
	// queue's own goroutine before the next event it delivers.
	q := make(chan Event, eventQueue)
	defer close(q)
	var owed atomic.Bool
	var gapMu sync.Mutex
	payGap := func() {
		gapMu.Lock()
		defer gapMu.Unlock()
		if owed.Swap(false) {
			gap()
		}
	}
	go func() {
		for e := range q {
			if ctx.Err() != nil {
				// Told to stop: what still waits is not delivered. The
				// caller's cursor has not moved for it.
				continue
			}
			// Always through the lock: a gap being paid elsewhere has
			// cleared the flag before it has returned.
			payGap()
			sink(e)
		}
	}()
	// oweGap reports whether this call is the one that made the gap owed.
	oweGap := func() bool {
		if owed.Swap(true) {
			return false
		}
		go payGap()
		return true
	}
	asyncGap := func() { oweGap() }
	queued := func(e Event) {
		select {
		case q <- e:
		default:
			// Logged once per gap owed, not once per event dropped.
			if oweGap() {
				c.log("discord: gateway: the event queue is full; asking for a catch-up")
			}
		}
	}
	g := &gateway{c: c, intents: intents, sink: queued, gap: asyncGap}
	attempt := 0
	resumeFails := 0
	for {
		if err := c.Stopped(); err != nil {
			return err
		}
		resuming := g.sessionID != "" && g.resumeURL != ""
		began := time.Now()
		ok, err := g.connect(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrGatewayFatal) || errors.Is(err, ErrUserToken) || errors.Is(err, ErrTooManyInvalid) {
			return err
		}
		// The backoff starts over only after a connection that lived a
		// while: one that dies at READY would otherwise cost an identify
		// every identify gap, far past Discord's thousand a day.
		if ok && time.Since(began) >= c.stableAfter {
			attempt = 0
		}
		// A resume address that does not answer is given up after a few
		// tries in a row: Discord retires regional gateway hosts, and the
		// session is worth less than reaching Discord at all.
		switch {
		case resuming && !ok && !errors.Is(err, errInvalidSession):
			resumeFails++
			if resumeFails >= maxResumeFails {
				c.log("discord: gateway: the resume address failed %d times; starting a new session", resumeFails)
				g.dropSession()
				resumeFails = 0
			}
		case ok:
			resumeFails = 0
		}
		attempt++
		wait := c.backoff(attempt)
		if errors.Is(err, errInvalidSession) {
			// Discord asks for one to five seconds before the next identify.
			wait = max(wait, c.sessionWait())
		}
		c.log("discord: gateway: %v; reconnecting in %v", err, wait.Round(time.Millisecond))
		if serr := sleep(ctx, wait); serr != nil {
			return serr
		}
	}
}

// connect runs one connection to its end. ok is whether it reached READY or
// RESUMED.
func (g *gateway) connect(ctx context.Context) (ok bool, err error) {
	c := g.c
	resuming := g.sessionID != "" && g.resumeURL != ""
	var target string
	if resuming {
		target = g.resumeURL
	} else {
		// Out of identifies for the day: wait for the reset Discord names,
		// then ask again, and identify only once it shows an allowance.
		var info *GatewayInfo
		for {
			info, err = c.GatewayBot(ctx)
			if err != nil {
				return false, err
			}
			if info.Limit.Remaining > 0 || info.Limit.Total == 0 {
				break
			}
			wait := max(boundWait(float64(info.Limit.ResetAfter)/1000), c.rateFloor)
			c.log("discord: gateway: no identifies left; asking again in %v", wait)
			if err := sleep(ctx, wait); err != nil {
				return false, err
			}
		}
		target, err = c.gatewayURL(info.URL)
		if err != nil {
			return false, err
		}
	}
	d := websocket.Dialer{
		Proxy:             nil,
		TLSClientConfig:   c.gatewayTLS(),
		HandshakeTimeout:  15 * time.Second,
		EnableCompression: false,
	}
	conn, resp, err := d.DialContext(ctx, target, nil)
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if err != nil {
		return false, fmt.Errorf("discord: gateway: dial: %s", redactWith(rootCause(err), c.tok))
	}
	// The hard cap: past it the connection goes. Between the frame cap and
	// it, a frame is skimmed and skipped (gwConn.read).
	conn.SetReadLimit(c.hardFrame)
	s := &gwConn{conn: conn, c: c}
	defer s.close(ctx)
	// A read blocks until its deadline; ending ctx ends it now.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			s.closeWith(websocket.CloseNormalClosure)
		case <-done:
		}
	}()
	defer func() {
		switch {
		case errors.Is(err, errSessionGone):
			g.dropSession()
		case errors.Is(err, ErrUnauthorized):
			c.stop(ErrUnauthorized)
		}
	}()

	// Hello.
	_ = conn.SetReadDeadline(time.Now().Add(helloWait))
	hello, err := s.read()
	if err != nil {
		return false, err
	}
	if hello.Op != opHello {
		return false, errFrame
	}
	var h struct {
		Interval int64 `json:"heartbeat_interval"`
	}
	if json.Unmarshal(hello.D, &h) != nil || h.Interval < c.minBeatMS || h.Interval > maxHeartbeat {
		return false, errFrame
	}
	interval := time.Duration(h.Interval) * time.Millisecond

	// Identify or resume.
	if resuming {
		err = s.send(opResume, map[string]any{"token": c.tok.secret(), "session_id": g.sessionID, "seq": g.seq}, false)
	} else {
		if wait := c.identifyGap - time.Since(g.lastIdentify); wait > 0 {
			if err := sleep(ctx, wait); err != nil {
				return false, err
			}
		}
		g.lastIdentify = time.Now()
		err = s.send(opIdentify, map[string]any{
			"token":   c.tok.secret(),
			"intents": int(g.intents),
			"properties": map[string]string{
				"os": "linux", "browser": "concord", "device": "concord",
			},
		}, false)
	}
	if err != nil {
		return false, err
	}

	// The heartbeat, on its own goroutine; the read loop below hears the ACKs.
	hbCtx, stopHB := context.WithCancel(ctx)
	defer stopHB()
	hbErr := make(chan error, 1)
	go func() { hbErr <- s.heartbeat(hbCtx, interval, func() int64 { return s.seqNow() }) }()
	s.setSeq(g.seq)

	readFor := interval + 30*time.Second
	for {
		select {
		case err := <-hbErr:
			if err != nil {
				return ok, err
			}
		default:
		}
		_ = conn.SetReadDeadline(time.Now().Add(readFor))
		f, err := s.read()
		if err == nil {
			c.heard.Store(time.Now().UnixNano())
		}
		if err != nil {
			select {
			case herr := <-hbErr:
				if herr != nil {
					return ok, herr
				}
			default:
			}
			return ok, err
		}
		switch f.Op {
		case opHeartbeatACK:
			s.acked()
		case opHeartbeat:
			if err := s.send(opHeartbeat, s.seqNow(), true); err != nil {
				return ok, err
			}
		case opReconnect:
			return ok, errReconnect
		case opInvalidSession:
			var resumable bool
			_ = json.Unmarshal(f.D, &resumable)
			if !resumable {
				g.dropSession()
				return ok, errSessionGone
			}
			return ok, errInvalidSession
		case opHello:
			// A second hello on one connection is not Discord's behaviour.
			return ok, errFrame
		case opDispatch:
			if *f.S > g.seq {
				g.seq = *f.S
				s.setSeq(g.seq)
			}
			if f.skipped {
				if *f.T == "READY" || *f.T == "RESUMED" {
					return ok, errFrame
				}
				c.log("discord: gateway: skipped a %s larger than %d bytes (guild %q)", *f.T, maxFrameBytes, f.guild)
				g.sink(Event{Type: *f.T, Seq: *f.S, Skipped: true, GuildID: f.guild})
				continue
			}
			switch *f.T {
			case "READY":
				var r struct {
					SessionID string `json:"session_id"`
					ResumeURL string `json:"resume_gateway_url"`
					User      User   `json:"user"`
				}
				if json.Unmarshal(f.D, &r) != nil || !sessionIDRe.MatchString(r.SessionID) || r.User.validate() != nil {
					return ok, errFrame
				}
				if !r.User.Bot {
					c.stop(ErrUserToken)
					return ok, ErrUserToken
				}
				ru, err := c.gatewayURL(r.ResumeURL)
				if err != nil {
					return ok, err
				}
				g.sessionID, g.resumeURL = r.SessionID, ru
				ok = true
				if g.hadSession {
					g.gap()
				}
				g.hadSession = true
			case "RESUMED":
				ok = true
			}
			g.sink(Event{Type: *f.T, Seq: *f.S, Data: f.D})
		}
	}
}

// GatewayHeard is when the gateway last read anything from Discord: zero
// before the first frame. A live connection hears an ACK every heartbeat
// interval (about 41 seconds), so an old time means no live events arrive,
// whatever else this process is doing.
func (c *Client) GatewayHeard() time.Time {
	if n := c.heard.Load(); n > 0 {
		return time.Unix(0, n)
	}
	return time.Time{}
}

// eventQueue bounds the events waiting for the caller's sink.
const eventQueue = 4096

// dropSession forgets the session, so the next connection identifies.
func (g *gateway) dropSession() {
	g.sessionID, g.resumeURL, g.seq = "", "", 0
}

// gwConn is one websocket with its write lock, sequence and ACK state.
type gwConn struct {
	conn *websocket.Conn
	c    *Client

	wmu   sync.Mutex
	sent  []time.Time
	mu    sync.Mutex
	seq   int64
	acks  bool // an ACK came since the last heartbeat
	beats int
}

func (s *gwConn) setSeq(v int64) { s.mu.Lock(); s.seq = v; s.mu.Unlock() }
func (s *gwConn) seqNow() int64  { s.mu.Lock(); defer s.mu.Unlock(); return s.seq }
func (s *gwConn) acked()         { s.mu.Lock(); s.acks = true; s.mu.Unlock() }

// read takes one text frame and decodes it. Binary frames are refused: the
// client asks for no compression.
//
// A frame up to the frame cap is kept and decoded. One past it, up to the
// websocket's hard read limit, is skimmed for its sequence and name and
// dropped as it is read (skim.go), so the session goes on: failing the
// connection would resume into the same frame for ever.
func (s *gwConn) read() (frame, error) {
	mt, r, err := s.conn.NextReader()
	if err != nil {
		return frame{}, s.readErr(err)
	}
	if mt != websocket.TextMessage {
		return frame{}, errFrame
	}
	b, err := io.ReadAll(io.LimitReader(r, maxFrameBytes+1))
	if err != nil {
		return frame{}, s.readErr(err)
	}
	if len(b) <= maxFrameBytes {
		return decodeFrame(b)
	}
	f, err := skimFrame(io.MultiReader(bytes.NewReader(b), r))
	if err != nil {
		// Drain what is left of the frame, so the error is the frame's and
		// the read limit's, not a half-read message's.
		if _, derr := io.Copy(io.Discard, r); derr != nil {
			return frame{}, s.readErr(derr)
		}
		return frame{}, err
	}
	return f, nil
}

func (s *gwConn) readErr(err error) error {
	var ce *websocket.CloseError
	if errors.As(err, &ce) {
		return closeError(ce.Code)
	}
	if errors.Is(err, websocket.ErrReadLimit) {
		return fmt.Errorf("%w: larger than %d bytes", errFrame, s.c.hardFrame)
	}
	return fmt.Errorf("discord: gateway: read: %s", redactWith(rootCause(err), s.c.tok))
}

// send writes one payload. A heartbeat always goes; anything else waits for
// room under Discord's 120 a minute.
func (s *gwConn) send(op int, d any, heartbeat bool) error {
	b, err := json.Marshal(map[string]any{"op": op, "d": d})
	if err != nil {
		return errFrame
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	now := time.Now()
	i := 0
	for i < len(s.sent) && now.Sub(s.sent[i]) > sendWindow {
		i++
	}
	s.sent = s.sent[i:]
	if !heartbeat && len(s.sent) >= sendBudget {
		return errors.New("discord: gateway: send budget spent")
	}
	s.sent = append(s.sent, now)
	_ = s.conn.SetWriteDeadline(now.Add(writeWait))
	if err := s.conn.WriteMessage(websocket.TextMessage, b); err != nil {
		return fmt.Errorf("discord: gateway: write: %s", redactWith(rootCause(err), s.c.tok))
	}
	return nil
}

// heartbeat beats every interval, the first after a random part of it. A
// beat with no ACK since the one before means the connection is a zombie:
// it is closed with a code that keeps the session resumable.
func (s *gwConn) heartbeat(ctx context.Context, interval time.Duration, seq func() int64) error {
	first := time.Duration(rand.Float64() * float64(interval))
	t := time.NewTimer(first)
	defer t.Stop()
	s.mu.Lock()
	s.acks = true
	s.mu.Unlock()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		s.mu.Lock()
		ok := s.acks
		s.acks = false
		s.beats++
		s.mu.Unlock()
		if !ok {
			s.closeWith(4000)
			return errZombie
		}
		var d any
		if v := seq(); v > 0 {
			d = v
		}
		if err := s.send(opHeartbeat, d, true); err != nil {
			return err
		}
		t.Reset(interval)
	}
}

// closeWith sends a close frame with code and drops the connection. Codes
// other than 1000 and 1001 keep the session resumable.
func (s *gwConn) closeWith(code int) {
	s.wmu.Lock()
	_ = s.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""), time.Now().Add(time.Second))
	s.wmu.Unlock()
	_ = s.conn.Close()
}

// close ends the connection: a normal close when ctx ended (the bridge is
// stopping and the session goes with it), otherwise one that keeps it.
func (s *gwConn) close(ctx context.Context) {
	if ctx.Err() != nil {
		s.closeWith(websocket.CloseNormalClosure)
		return
	}
	s.closeWith(4000)
}

// closeError maps Discord's close codes. 4004 is a refused token; 4010 to
// 4014 are final; 4007 and 4009 need a fresh identify; the rest resume.
func closeError(code int) error {
	switch code {
	case 4004:
		return ErrUnauthorized
	case 4007, 4009:
		return fmt.Errorf("%w (close code %d)", errSessionGone, code)
	case 4010, 4011, 4012, 4013, 4014:
		return fmt.Errorf("%w (close code %d)", ErrGatewayFatal, code)
	default:
		return fmt.Errorf("discord: gateway closed (code %d)", code)
	}
}
