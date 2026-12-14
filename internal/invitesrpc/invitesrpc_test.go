package invitesrpc

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/domain"
)

type fake struct {
	Backend
	confirmed []string
}

func (f *fake) Guilds() []domain.Guild { return []domain.Guild{{ID: "g1", Name: "Benzene"}} }
func (f *fake) InvitesConfirm(gid, iid string) error {
	f.confirmed = append(f.confirmed, gid+"/"+iid)
	return nil
}
func (f *fake) InvitesReissue(string, string, bool, time.Duration, string) (app.InviteOutboxLine, error) {
	return app.InviteOutboxLine{IID: "new"}, errors.New("the table edition did not go out")
}

func serve(t *testing.T, s *Server) *http.Client {
	t.Helper()
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	addr := strings.TrimPrefix(ts.URL, "http://")
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}}}
}

func TestInvitesRouteChecksWhoAsks(t *testing.T) {
	f := &fake{}
	s := &Server{DataDir: "/profiles/a", Backend: func() (Backend, error) { return f, nil }, Verify: func(p string) bool { return p == "right" }}
	hc := serve(t, s)
	ctx := context.Background()

	if _, err := Dial(ctx, hc, "/profiles/a", "wrong"); err == nil || !strings.Contains(err.Error(), "wrong passphrase") {
		t.Fatalf("a wrong passphrase: %v", err)
	}
	if _, err := Dial(ctx, hc, "/profiles/b", "right"); err == nil || !strings.Contains(err.Error(), "another profile") {
		t.Fatalf("another profile: %v", err)
	}
	c, err := Dial(ctx, hc, "/profiles/a", "right")
	if err != nil {
		t.Fatal(err)
	}
	if g := c.Guilds(); len(g) != 1 || g[0].Name != "Benzene" {
		t.Fatalf("guilds: %+v", g)
	}
	if err := c.InvitesConfirm("g1", "abc"); err != nil || len(f.confirmed) != 1 {
		t.Fatalf("confirm: %v %v", err, f.confirmed)
	}
	// A minted line comes back with the error that followed the mint.
	if line, err := c.InvitesReissue("g1", "100", false, 0, ""); line.IID != "new" || err == nil {
		t.Fatalf("reissue: %+v %v", line, err)
	}

	// A step without a session, or with a forged one, is refused.
	forged := &Client{http: hc, profile: ProfileID("/profiles/a"), session: strings.Repeat("0", 64)}
	if err := forged.InvitesConfirm("g1", "x"); err == nil || !strings.Contains(err.Error(), "no session") {
		t.Fatalf("a forged session: %v", err)
	}
	if len(f.confirmed) != 1 {
		t.Fatal("a forged session ran a step")
	}

	// A session left unused lapses.
	now := time.Now()
	s.now = func() time.Time { return now.Add(sessionIdle + time.Second) }
	if err := c.InvitesConfirm("g1", "late"); err == nil {
		t.Fatal("a lapsed session ran a step")
	}
	s.now = nil

	// A locked app says so, and runs nothing.
	s.Backend = func() (Backend, error) { return nil, errors.New("locked") }
	c2, err := Dial(ctx, hc, "/profiles/a", "right")
	if err != nil {
		t.Fatal(err)
	}
	if err := c2.InvitesConfirm("g1", "y"); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("locked: %v", err)
	}
}

func TestInvitesRouteBoundsSessions(t *testing.T) {
	s := &Server{DataDir: "/p", Backend: func() (Backend, error) { return &fake{}, nil }, Verify: func(string) bool { return true }}
	for i := 0; i < maxSessions; i++ {
		if _, err := s.openSession("x"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.openSession("x"); err == nil {
		t.Fatal("past the bound")
	}
}
