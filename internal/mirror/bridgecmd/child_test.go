package bridgecmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/mirror"
	"github.com/ZahakJ/concord/internal/mirror/discordnet"
	"github.com/ZahakJ/concord/internal/mirror/hostproto"
)

// Not a real token: the shape of one, made up for these tests.
const testToken = "MTEwMDAwMDAwMDAwMDAwMDAwMQ.GabcdE.abcdefghijklmnopqrstuvwxyz0123456789ABCD"

// fakeDiscord answers like Discord would, and its errors repeat the token,
// as a careless library might.
type fakeDiscord struct {
	refuse  bool
	servers []discordnet.Server
}

func (f *fakeDiscord) Parse(s string) (discordnet.Token, error) { return discordnet.ParseToken(s) }
func (f *fakeDiscord) Probe(_ context.Context, _ discordnet.Token) (discordnet.Probe, error) {
	if f.refuse {
		return discordnet.Probe{}, fmt.Errorf("401 for Authorization: Bot %s: %w", testToken, discordnet.ErrUnauthorized)
	}
	return discordnet.Probe{Name: "Concord Bridge", AppID: "1100000000000000009", Content: true, Servers: f.servers,
		Invite: discordnet.InviteURL("1100000000000000009")}, nil
}
func (f *fakeDiscord) Rooms(_ context.Context, tok discordnet.Token, p discordnet.Probe, space string) (mirror.Space, error) {
	for _, s := range p.Servers {
		if s.ID == space {
			return mirror.Space{ID: space, Rooms: []mirror.Room{{ID: "1400000000000000001", Name: "general", Kind: "text"}}}, nil
		}
	}
	return mirror.Space{}, discordnet.ErrNotInServer
}

type fakeCore struct {
	sealed []byte
	joined string
}

func (c *fakeCore) SealToken(raw []byte) error   { c.sealed = append([]byte(nil), raw...); return nil }
func (c *fakeCore) ForgetToken() error           { c.sealed = nil; return nil }
func (c *fakeCore) TokenHeld() bool              { return c.sealed != nil }
func (c *fakeCore) Join(code, name string) error { c.joined = code; return nil }
func (c *fakeCore) Fingerprint() string          { return "ABCD EFGH IJKL MNOP QRST UVWX YZ23 4567" }

func newTestSession(d *fakeDiscord) (*session, *fakeCore, *bytes.Buffer, *bytes.Buffer) {
	var out, logs bytes.Buffer
	log.SetOutput(RedactWriter{&logs})
	c := &fakeCore{}
	s := &session{w: newEventWriter(&out), disc: d, core: c}
	return s, c, &out, &logs
}

func ask(s *session, req hostproto.Request) hostproto.Event {
	ev := s.handle(context.Background(), req)
	ev.T, ev.ID = "reply", req.ID
	s.w.send(ev)
	return ev
}

func TestChildBadToken(t *testing.T) {
	s, c, out, logs := newTestSession(&fakeDiscord{refuse: true})
	t.Cleanup(func() { log.SetOutput(nil) })
	if ev := ask(s, hostproto.Request{Op: "check", Token: testToken}); ev.OK || ev.Error != "token-invalid" {
		t.Fatalf("a refused token: %+v", ev)
	}
	if ev := ask(s, hostproto.Request{Op: "check", Token: "not a token"}); ev.Error != "token-shape" {
		t.Fatalf("a token of the wrong shape: %+v", ev)
	}
	// Nothing was kept: there is no token to seal or ask with.
	if ev := ask(s, hostproto.Request{Op: "keep"}); ev.Error != "no-token" || c.sealed != nil {
		t.Fatalf("a refused token was kept: %+v", ev)
	}
	if ev := ask(s, hostproto.Request{Op: "servers"}); ev.Error != "no-token" {
		t.Fatalf("servers without a token: %+v", ev)
	}
	for name, b := range map[string]string{"pipe": out.String(), "log": logs.String()} {
		if strings.Contains(b, testToken) || strings.Contains(b, "GabcdE.abcdefghij") {
			t.Fatalf("the token reached the %s: %q", name, b)
		}
	}
	if !strings.Contains(logs.String(), "[redacted]") {
		t.Fatalf("the refusal was not logged, redacted: %q", logs.String())
	}
}

func TestChildWrongServer(t *testing.T) {
	s, c, out, _ := newTestSession(&fakeDiscord{servers: []discordnet.Server{{ID: "1300000000000000001", Name: "Benzene"}}})
	t.Cleanup(func() { log.SetOutput(nil) })
	ev := ask(s, hostproto.Request{Op: "check", Token: testToken})
	if !ev.OK || ev.Probe == nil || len(ev.Probe.Servers) != 1 || !strings.HasSuffix(ev.Last4, "ABCD") {
		t.Fatalf("a good token: %+v", ev)
	}
	if ev := ask(s, hostproto.Request{Op: "rooms", Space: "1300000000000000002"}); ev.OK || ev.Error != "not-in-server" {
		t.Fatalf("a server the bot is not in: %+v", ev)
	}
	if ev := ask(s, hostproto.Request{Op: "rooms", Space: "1300000000000000001"}); !ev.OK || len(ev.Rooms) != 1 {
		t.Fatalf("its own server: %+v", ev)
	}
	ran := false
	s.run = func(discordnet.Token) { ran = true }
	ev = ask(s, hostproto.Request{Op: "keep", Invite: "CODE"})
	if !ev.OK || string(c.sealed) != testToken || c.joined != "CODE" || !ran || ev.Fpr == "" {
		t.Fatalf("keep: %+v sealed=%v joined=%q ran=%v", ev, c.sealed != nil, c.joined, ran)
	}
	if strings.Contains(out.String(), testToken) {
		t.Fatalf("the token went back up the pipe: %q", out.String())
	}
	// The pasted copy is gone from memory once sealed.
	if s.raw != nil {
		t.Fatal("the pasted token outlived the seal")
	}
}

// A mirror that stops on its own ends the child, with the reason, so the
// app can start it again; one replaced or stopped on purpose does not.
func TestChildRunnerStopsReported(t *testing.T) {
	s, _, out, _ := newTestSession(&fakeDiscord{})
	t.Cleanup(func() { log.SetOutput(nil) })
	fatal := make(chan error, 1)
	boom := errors.New("boom")
	s.startRunner(context.Background(), func(context.Context) error { return boom }, fatal)
	if err := <-fatal; !errors.Is(err, boom) {
		t.Fatalf("fatal: %v", err)
	}
	// A refused token stops the mirror but not the child, which waits for
	// a new token rather than being started again to be refused again.
	done := make(chan struct{})
	s.startRunner(context.Background(), func(context.Context) error { defer close(done); return ErrTokenRefused }, fatal)
	<-done
	time.Sleep(50 * time.Millisecond)
	select {
	case err := <-fatal:
		t.Fatalf("a refused token ended the child: %v", err)
	default:
	}
	s.w.mu.Lock()
	got := out.String()
	s.w.mu.Unlock()
	if !strings.Contains(got, `"error":"token-invalid"`) {
		t.Fatalf("no stopped event: %q", got)
	}
	block := make(chan struct{})
	s.startRunner(context.Background(), func(ctx context.Context) error { <-ctx.Done(); close(block); return ctx.Err() }, fatal)
	s.stopRunner()
	<-block
	select {
	case err := <-fatal:
		t.Fatalf("a stopped runner was reported fatal: %v", err)
	default:
	}
}

// The child mode started by hand, or by anything that is not the app, has
// no directory named for it: it stops before reading a line, and never
// opens the default profile.
func TestChildNeedsItsOwnHome(t *testing.T) {
	t.Setenv("CONCORD_HOME", "")
	in := &countingReader{r: strings.NewReader(`{"pass":"x"}` + "\n")}
	var out bytes.Buffer
	err := runChild(Env{}, in, &out)
	if !errors.Is(err, ErrNoChildHome) {
		t.Fatalf("a child without CONCORD_HOME: %v", err)
	}
	if in.n != 0 || out.Len() != 0 {
		t.Fatalf("it read %d bytes and wrote %q before refusing", in.n, out.String())
	}
}

type countingReader struct {
	r interface{ Read([]byte) (int, error) }
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}
