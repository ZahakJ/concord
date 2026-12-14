// Package invitesrpc carries `concord invites` to a running app over its
// launch socket. The app holds the profile while it runs, and a second copy
// of its state writing the guild's link table and its group would race it
// (review 28), so the command used to refuse. Now, when the app has the
// profile open, the command sends each step to it instead, and the app does
// it with its own state. Every file the command reads or writes stays on the
// command's side: what crosses the socket is the step and its answer.
//
// The launch socket reaches only this user's processes (internal/launchsock),
// and the command still asks for the passphrase: the app checks it against
// the keystore once and answers with a session that lasts while it is used.
// A command that names another profile than the app's is refused.
package invitesrpc

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/domain"
)

// Backend is what `concord invites` needs of a profile; *app.Service is one.
type Backend interface {
	Guilds() []domain.Guild
	InvitesPlan(guildID string, minMessages int64, exclude map[string]bool) ([]app.InvitePlanRow, error)
	InvitesMint(guildID string, specs []app.InviteMintSpec, life time.Duration, linkBase string) ([]app.InviteOutboxLine, error)
	InvitesStatus(guildID string) ([]app.InviteStatusView, error)
	InvitesRevoke(guildID, ref string, remove bool) (app.InviteStatusView, error)
	InvitesReissue(guildID, discordUser string, unlink bool, life time.Duration, linkBase string) (app.InviteOutboxLine, error)
	InvitesConfirm(guildID, iid string) error
	ApplyInviteEvent(ev app.InviteEvent) (string, error)
	InvitesReconcile(guildID string) error
	InvitesRedeemedSince(guildID string) ([]app.InviteRedeemedEvent, error)
}

var _ Backend = (*app.Service)(nil)

// Path is the launch socket route.
const Path = "/invites"

// maxBody bounds a request: a mint of every author of a large archive is
// well under it.
const maxBody = 4 << 20

// sessionIdle is how long a session lasts unused; watch uses it every five
// seconds.
const sessionIdle = 2 * time.Minute

// maxSessions bounds the sessions held at once.
const maxSessions = 16

// ProfileID names a data directory without saying where it is: the app
// refuses a command whose profile is not its own.
func ProfileID(dataDir string) string {
	d := filepath.Clean(dataDir)
	if r, err := filepath.EvalSymlinks(d); err == nil {
		d = r
	}
	h := sha256.Sum256([]byte(d))
	return hex.EncodeToString(h[:16])
}

type request struct {
	Profile    string               `json:"profile"`
	Passphrase string               `json:"passphrase,omitempty"`
	Session    string               `json:"session,omitempty"`
	Op         string               `json:"op"`
	Guild      string               `json:"guild,omitempty"`
	Min        int64                `json:"min,omitempty"`
	Exclude    map[string]bool      `json:"exclude,omitempty"`
	Specs      []app.InviteMintSpec `json:"specs,omitempty"`
	Life       time.Duration        `json:"life,omitempty"`
	LinkBase   string               `json:"linkBase,omitempty"`
	Ref        string               `json:"ref,omitempty"`
	Flag       bool                 `json:"flag,omitempty"`
	Event      *app.InviteEvent     `json:"event,omitempty"`
}

type response struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// guildRef is what the command needs of a guild to find it by name.
type guildRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind,omitempty"`
}

// Server answers the route for the app holding dataDir. Backend gives the
// open session's service, or an error while the app is locked; verify
// checks a passphrase against the keystore.
type Server struct {
	DataDir string
	Backend func() (Backend, error)
	Verify  func(passphrase string) bool

	mu       sync.Mutex
	sessions map[string]time.Time
	now      func() time.Time
}

func (s *Server) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// openSession checks the passphrase and returns a new session.
func (s *Server) openSession(pass string) (string, error) {
	if pass == "" || s.Verify == nil || !s.Verify(pass) {
		return "", errors.New("wrong passphrase")
	}
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(b[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions == nil {
		s.sessions = map[string]time.Time{}
	}
	now := s.clock()
	for k, at := range s.sessions {
		if now.Sub(at) > sessionIdle {
			delete(s.sessions, k)
		}
	}
	if len(s.sessions) >= maxSessions {
		return "", errors.New("too many commands at once")
	}
	s.sessions[tok] = now
	return tok, nil
}

// useSession reports whether tok is a live session, and keeps it alive.
func (s *Server) useSession(tok string) bool {
	if len(tok) != 64 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock()
	for k, at := range s.sessions {
		if subtle.ConstantTimeCompare([]byte(k), []byte(tok)) == 1 {
			if now.Sub(at) > sessionIdle {
				delete(s.sessions, k)
				return false
			}
			s.sessions[k] = now
			return true
		}
	}
	return false
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req request
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBody))
	if err := dec.Decode(&req); err != nil {
		reply(w, nil, errors.New("not a request"))
		return
	}
	if subtle.ConstantTimeCompare([]byte(req.Profile), []byte(ProfileID(s.DataDir))) != 1 {
		reply(w, nil, errors.New("the Concord running here has another profile open"))
		return
	}
	if req.Op == "open" {
		tok, err := s.openSession(req.Passphrase)
		reply(w, tok, err)
		return
	}
	if !s.useSession(req.Session) {
		reply(w, nil, errors.New("no session; give the passphrase again"))
		return
	}
	be, err := s.Backend()
	if err != nil {
		reply(w, nil, errors.New("Concord is running but locked; unlock it first"))
		return
	}
	res, err := do(be, req)
	reply(w, res, err)
}

// do runs one step.
func do(be Backend, q request) (any, error) {
	switch q.Op {
	case "guilds":
		var out []guildRef
		for _, g := range be.Guilds() {
			out = append(out, guildRef{ID: g.ID, Name: g.Name, Kind: g.Kind})
		}
		return out, nil
	case "plan":
		return be.InvitesPlan(q.Guild, q.Min, q.Exclude)
	case "mint":
		return be.InvitesMint(q.Guild, q.Specs, q.Life, q.LinkBase)
	case "status":
		return be.InvitesStatus(q.Guild)
	case "revoke":
		return be.InvitesRevoke(q.Guild, q.Ref, q.Flag)
	case "reissue":
		// A minted line comes back even with an error: it is its only copy.
		return be.InvitesReissue(q.Guild, q.Ref, q.Flag, q.Life, q.LinkBase)
	case "confirm":
		return nil, be.InvitesConfirm(q.Guild, q.Ref)
	case "event":
		if q.Event == nil {
			return nil, errors.New("no event")
		}
		return be.ApplyInviteEvent(*q.Event)
	case "reconcile":
		return nil, be.InvitesReconcile(q.Guild)
	case "redeemed":
		return be.InvitesRedeemedSince(q.Guild)
	}
	return nil, fmt.Errorf("unknown step %q", q.Op)
}

func reply(w http.ResponseWriter, res any, err error) {
	var out response
	if res != nil {
		b, merr := json.Marshal(res)
		if merr != nil && err == nil {
			err = merr
		}
		out.Result = b
	}
	if err != nil {
		out.Error = err.Error()
	}
	_ = json.NewEncoder(w).Encode(out)
}

// Client is a Backend that sends each step to the running app.
type Client struct {
	http    *http.Client
	profile string
	session string
}

var _ Backend = (*Client)(nil)

// Dial opens a session with the app behind client, for the profile in
// dataDir.
func Dial(ctx context.Context, client *http.Client, dataDir, passphrase string) (*Client, error) {
	c := &Client{http: client, profile: ProfileID(dataDir)}
	var tok string
	if err := c.call(ctx, request{Op: "open", Passphrase: passphrase}, &tok); err != nil {
		return nil, err
	}
	c.session = tok
	return c, nil
}

func (c *Client) call(ctx context.Context, q request, out any) error {
	q.Profile = c.profile
	q.Session = c.session
	body, err := json.Marshal(q)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://launch"+Path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("the running Concord did not answer: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errors.New("the running Concord is too old to take this; update it, or quit it first")
	}
	var r response
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&r); err != nil {
		return fmt.Errorf("the running Concord's answer: %w", err)
	}
	if out != nil && len(r.Result) > 0 && string(r.Result) != "null" {
		if err := json.Unmarshal(r.Result, out); err != nil {
			return err
		}
	}
	if r.Error != "" {
		return errors.New(r.Error)
	}
	return nil
}

func (c *Client) Guilds() []domain.Guild {
	var refs []guildRef
	if err := c.call(context.Background(), request{Op: "guilds"}, &refs); err != nil {
		return nil
	}
	out := make([]domain.Guild, 0, len(refs))
	for _, r := range refs {
		out = append(out, domain.Guild{ID: r.ID, Name: r.Name, Kind: r.Kind})
	}
	return out
}

func (c *Client) InvitesPlan(gid string, min int64, exclude map[string]bool) (rows []app.InvitePlanRow, err error) {
	err = c.call(context.Background(), request{Op: "plan", Guild: gid, Min: min, Exclude: exclude}, &rows)
	return rows, err
}

func (c *Client) InvitesMint(gid string, specs []app.InviteMintSpec, life time.Duration, linkBase string) (lines []app.InviteOutboxLine, err error) {
	err = c.call(context.Background(), request{Op: "mint", Guild: gid, Specs: specs, Life: life, LinkBase: linkBase}, &lines)
	return lines, err
}

func (c *Client) InvitesStatus(gid string) (rows []app.InviteStatusView, err error) {
	err = c.call(context.Background(), request{Op: "status", Guild: gid}, &rows)
	return rows, err
}

func (c *Client) InvitesRevoke(gid, ref string, remove bool) (st app.InviteStatusView, err error) {
	err = c.call(context.Background(), request{Op: "revoke", Guild: gid, Ref: ref, Flag: remove}, &st)
	return st, err
}

func (c *Client) InvitesReissue(gid, user string, unlink bool, life time.Duration, linkBase string) (line app.InviteOutboxLine, err error) {
	err = c.call(context.Background(), request{Op: "reissue", Guild: gid, Ref: user, Flag: unlink, Life: life, LinkBase: linkBase}, &line)
	return line, err
}

func (c *Client) InvitesConfirm(gid, iid string) error {
	return c.call(context.Background(), request{Op: "confirm", Guild: gid, Ref: iid}, nil)
}

func (c *Client) ApplyInviteEvent(ev app.InviteEvent) (what string, err error) {
	err = c.call(context.Background(), request{Op: "event", Event: &ev}, &what)
	return what, err
}

func (c *Client) InvitesReconcile(gid string) error {
	return c.call(context.Background(), request{Op: "reconcile", Guild: gid}, nil)
}

func (c *Client) InvitesRedeemedSince(gid string) (evs []app.InviteRedeemedEvent, err error) {
	err = c.call(context.Background(), request{Op: "redeemed", Guild: gid}, &evs)
	return evs, err
}
