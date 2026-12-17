package bridgecmd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/mirror"
	"github.com/ZahakJ/concord/internal/mirror/discordnet"
	"github.com/ZahakJ/concord/internal/mirror/hostproto"
)

// The bridge as a child of the desktop app (docs/DISCORD-BRIDGE.md 1.1, as
// built in S8). The app starts its own binary with hostproto.ChildFlag and
// CONCORD_HOME set to the bridge's directory, writes the passphrase on the
// first line of stdin, and then the wizard's requests. The token arrives on
// that pipe, is checked with Discord here, and is sealed in this process's
// own store; the parent never opens a connection to Discord. When stdin
// closes (the app quit, or stopped it) this process ends, so it never
// outlives the app that supervises it.

// RunChild runs the child until stdin closes. It returns the exit status.
func RunChild(env Env) int {
	// The app drops this process's stderr; the log is also kept in the
	// bridge's own directory, redacted and size-capped (logfile.go).
	log.SetOutput(RedactWriter{logTo(os.Getenv("CONCORD_HOME"))})
	err := runChild(env, os.Stdin, os.Stdout)
	switch {
	case err == nil, errors.Is(err, context.Canceled):
		return 0
	case errors.Is(err, ErrTokenRefused):
		return hostproto.ExitTokenRefused
	}
	log.Printf("bridge: %v", err)
	return 1
}

// ErrNoChildHome: the child was started without a directory of its own.
var ErrNoChildHome = errors.New("the bridge child runs only in the directory the app names in CONCORD_HOME")

func runChild(env Env, in io.Reader, out io.Writer) error {
	// The app always names the bridge's directory. Without it this would
	// open the default profile, the owner's own, as a bot: refused before a
	// line is read, whoever started the binary this way.
	if os.Getenv("CONCORD_HOME") == "" {
		return ErrNoChildHome
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64*1024), hostproto.MaxLine)
	if !sc.Scan() {
		return errors.New("no hello from the app")
	}
	var hello hostproto.Hello
	if err := json.Unmarshal(sc.Bytes(), &hello); err != nil || hello.Pass == "" {
		return errors.New("a bad hello from the app")
	}
	dataDir, err := app.DataDir()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	release, err := mirror.LockDir(dataDir)
	if err != nil {
		return err
	}
	defer release()
	cfg := env.Config(dataDir, hello.Pass)
	cfg.Bot = true
	if len(hello.Bootstrap) > 0 {
		cfg.BootstrapPeers = hello.Bootstrap
	}
	svc, err := app.Start(ctx, cfg)
	if err != nil {
		return err
	}
	defer svc.Close()

	s := &session{w: newEventWriter(out), disc: realDiscord{}, core: svcCore{svc}}
	fatal := make(chan error, 1)
	s.run = func(tok discordnet.Token) {
		s.startRunner(ctx, func(rctx context.Context) error {
			return runMirror(rctx, svc, dataDir, tok, func(bool) { s.w.send(hostproto.Event{T: "run", State: "running"}) }, false)
		}, fatal)
	}
	// The end (14.1) is watched for the life of the process, not only while
	// a mirror runs: a child idle after a refused token holds one too.
	go watchEnd(ctx, svc, s.stopRunner, s.ended)
	tok, has, err := storedToken(svc)
	if err != nil {
		return err
	}
	ready := hostproto.Event{T: "ready", Fpr: svc.Fingerprint(), HasToken: has}
	if has {
		ready.Last4 = tok.Last4()
	}
	s.w.send(ready)
	if has {
		// The sealed token answers the wizard's questions too: a wizard
		// reopened after the token was kept carries on from the server.
		s.mu.Lock()
		s.tok = tok
		s.mu.Unlock()
		s.run(tok)
	}

	lines := make(chan []byte)
	go func() {
		defer close(lines)
		for sc.Scan() {
			lines <- append([]byte(nil), sc.Bytes()...)
		}
	}()
	for {
		select {
		case err := <-fatal:
			return err
		case b, ok := <-lines:
			if !ok {
				return nil // the app closed the pipe: stop
			}
			var req hostproto.Request
			if json.Unmarshal(b, &req) != nil {
				continue
			}
			ev := s.handle(ctx, req)
			ev.T, ev.ID = "reply", req.ID
			s.w.send(ev)
		}
	}
}

// eventWriter writes one event per line, one at a time.
type eventWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func newEventWriter(w io.Writer) *eventWriter { return &eventWriter{w: w} }

func (e *eventWriter) send(ev hostproto.Event) {
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	// The same redactor as the log: nothing of a token's shape leaves on
	// this pipe either, whatever a probe answered.
	_, _ = io.WriteString(e.w, discordnet.Redact(string(b))+"\n")
}

// discordSide is what the session asks of Discord; tests stand in for it.
type discordSide interface {
	Parse(s string) (discordnet.Token, error)
	Probe(ctx context.Context, tok discordnet.Token) (discordnet.Probe, error)
	Rooms(ctx context.Context, tok discordnet.Token, p discordnet.Probe, space string) (mirror.Space, error)
}

type realDiscord struct{}

func (realDiscord) Parse(s string) (discordnet.Token, error) { return discordnet.ParseToken(s) }
func (realDiscord) Probe(ctx context.Context, tok discordnet.Token) (discordnet.Probe, error) {
	return discordnet.ProbeToken(ctx, tok)
}
func (realDiscord) Rooms(ctx context.Context, tok discordnet.Token, p discordnet.Probe, space string) (mirror.Space, error) {
	return discordnet.ServerRooms(ctx, tok, p, space)
}

// childCore is what the session asks of the bridge's own account.
type childCore interface {
	SealToken(raw []byte) error
	ForgetToken() error
	TokenHeld() bool
	Join(code, name string) error
	Fingerprint() string
}

type svcCore struct{ svc *app.Service }

func (c svcCore) SealToken(raw []byte) error { return sealToken(c.svc, raw) }
func (c svcCore) ForgetToken() error         { return forgetToken(c.svc.BridgeState()) }
func (c svcCore) TokenHeld() bool            { return tokenHeld(c.svc.BridgeState()) }

// Join joins with the invite, unless this account already holds a guild:
// a bridge's home serves one guild, and the owner mints an invite on every
// connect, since his roster may still list a bridge that left at an end.
func (c svcCore) Join(code, name string) error {
	for _, g := range c.svc.Guilds() {
		if g.Kind == "" {
			return nil
		}
	}
	return joinGuild(context.Background(), c.svc, name, code)
}
func (c svcCore) Fingerprint() string { return c.svc.Fingerprint() }

// session answers the wizard's requests.
type session struct {
	w    *eventWriter
	disc discordSide
	core childCore
	run  func(tok discordnet.Token) // starts (or restarts) the mirror

	mu    sync.Mutex
	raw   []byte // the checked token, as pasted, until it is sealed
	tok   discordnet.Token
	probe discordnet.Probe

	runMu  sync.Mutex
	stopRn context.CancelFunc
}

// probeTimeout bounds one question to Discord from the wizard.
const probeTimeout = 30 * time.Second

func (s *session) handle(ctx context.Context, req hostproto.Request) hostproto.Event {
	switch req.Op {
	case "check":
		pasted := strings.TrimSpace(req.Token)
		tok, err := s.disc.Parse(pasted)
		if err != nil {
			return hostproto.Event{Error: discordnet.SetupProblem(err, pasted)}
		}
		cctx, cancel := context.WithTimeout(ctx, probeTimeout)
		defer cancel()
		p, err := s.disc.Probe(cctx, tok)
		if err != nil {
			s.note("check", err)
			return hostproto.Event{Error: discordnet.SetupProblem(err, "")}
		}
		s.mu.Lock()
		clear(s.raw)
		s.raw, s.tok, s.probe = []byte(pasted), tok, p
		s.mu.Unlock()
		return hostproto.Event{OK: true, Probe: probeOf(p), Last4: tok.Last4()}
	case "servers":
		tok, _, ok := s.held()
		if !ok {
			return hostproto.Event{Error: "no-token"}
		}
		cctx, cancel := context.WithTimeout(ctx, probeTimeout)
		defer cancel()
		p, err := s.disc.Probe(cctx, tok)
		if err != nil {
			s.note("servers", err)
			return hostproto.Event{Error: discordnet.SetupProblem(err, "")}
		}
		s.mu.Lock()
		s.probe = p
		s.mu.Unlock()
		return hostproto.Event{OK: true, Probe: probeOf(p)}
	case "rooms":
		tok, p, ok := s.held()
		if !ok {
			return hostproto.Event{Error: "no-token"}
		}
		cctx, cancel := context.WithTimeout(ctx, probeTimeout)
		defer cancel()
		sp, err := s.disc.Rooms(cctx, tok, p, req.Space)
		if err != nil {
			s.note("rooms", err)
			return hostproto.Event{Error: discordnet.SetupProblem(err, "")}
		}
		return hostproto.Event{OK: true, Rooms: roomsOf(sp)}
	case "keep":
		s.mu.Lock()
		raw, tok, name := s.raw, s.tok, s.probe.Name
		s.mu.Unlock()
		if raw == nil && !tok.Valid() {
			return hostproto.Event{Error: "no-token"}
		}
		// A token already sealed (raw nil) is kept as it is, if it still is:
		// the owner's end may have erased it since this session read it.
		if raw == nil && !s.core.TokenHeld() {
			return hostproto.Event{Error: "no-token"}
		}
		if raw != nil {
			if err := s.core.SealToken(raw); err != nil {
				s.note("keep", err)
				return hostproto.Event{Error: "unexpected"}
			}
		}
		if req.Invite != "" {
			if err := s.core.Join(req.Invite, name); err != nil {
				s.note("join", err)
				return hostproto.Event{Error: "join"}
			}
		}
		s.mu.Lock()
		clear(s.raw)
		s.raw = nil
		s.mu.Unlock()
		if s.run != nil {
			s.run(tok)
		}
		return hostproto.Event{OK: true, Fpr: s.core.Fingerprint(), Last4: tok.Last4()}
	case "forget":
		s.stopRunner()
		if err := s.core.ForgetToken(); err != nil {
			s.note("forget", err)
			return hostproto.Event{Error: "unexpected"}
		}
		return hostproto.Event{OK: true}
	}
	return hostproto.Event{Error: "unknown"}
}

// held is the token the wizard checked, and what Discord said of it.
func (s *session) held() (discordnet.Token, discordnet.Probe, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tok, s.probe, s.tok.Valid()
}

// note logs an error, redacted like every line of this process.
func (s *session) note(what string, err error) {
	log.Printf("bridge: %s: %v", what, err)
}

// startRunner runs the mirror in the background, replacing one already
// running. A fatal error ends the process, and the app starts it again.
func (s *session) startRunner(ctx context.Context, run func(context.Context) error, fatal chan<- error) {
	s.stopRunner()
	rctx, cancel := context.WithCancel(ctx)
	s.runMu.Lock()
	s.stopRn = cancel
	s.runMu.Unlock()
	s.w.send(hostproto.Event{T: "run", State: "waiting"})
	go func() {
		err := run(rctx)
		if rctx.Err() != nil {
			return // replaced or stopped
		}
		if errors.Is(err, ErrMirrorEnded) {
			s.ended()
			return
		}
		s.w.send(hostproto.Event{T: "run", State: "stopped", Error: stopCode(err)})
		if errors.Is(err, ErrTokenRefused) {
			// Starting again would be refused again: stay, and wait for
			// the owner to paste a new token (check, then keep).
			return
		}
		select {
		case fatal <- fmt.Errorf("the mirror stopped: %w", err):
		default:
		}
	}()
}

// ended: the owner ended the mirror and the token is erased. The runner
// stops, nothing here may start it again from memory, and the app, told
// "ended", stops this process.
func (s *session) ended() {
	s.stopRunner()
	s.mu.Lock()
	s.tok, s.probe = discordnet.Token{}, discordnet.Probe{}
	clear(s.raw)
	s.raw = nil
	s.mu.Unlock()
	s.w.send(hostproto.Event{T: "run", State: "stopped", Error: "ended"})
}

func (s *session) stopRunner() {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.stopRn != nil {
		s.stopRn()
		s.stopRn = nil
	}
}

func stopCode(err error) string {
	if errors.Is(err, ErrTokenRefused) {
		return "token-invalid"
	}
	if errors.Is(err, ErrMirrorEnded) {
		return "ended"
	}
	return "unexpected"
}

func probeOf(p discordnet.Probe) *hostproto.Probe {
	out := &hostproto.Probe{Name: p.Name, AppID: p.AppID, Content: p.Content, Invite: p.Invite, Servers: []hostproto.Server{}}
	for _, sv := range p.Servers {
		out.Servers = append(out.Servers, hostproto.Server{ID: sv.ID, Name: sv.Name, Icon: sv.Icon})
	}
	return out
}
