// Package invitesrpc carries `concord invites` to a running app over its
// launch socket. The app holds the profile while it runs, and a second copy
// of its state writing the guild's link table and its group would race it
// (review 28), so the command used to refuse. Now, when the app has the
// profile open, the command sends each step to it instead, and the app does
// it with its own state. Every file the command reads or writes stays on the
// command's side: what crosses the socket is the step and its answer.
//
// The launch socket reaches only this user's processes (internal/launchsock),
// and the command still asks for the passphrase, but the passphrase never
// crosses the socket: the command opens the keystore with it itself, and
// proves it did with a MAC over a nonce the app sends, under a key derived
// from the unlocked keystore, which the app holds too. Whatever answers at
// the socket's path learns nothing it can use, and the app runs no key
// derivation for anyone. The first thing asked is which profile: an app
// holding another one answers nothing more.
package invitesrpc

import (
	"bytes"
	"context"
	"crypto/hmac"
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
	"runtime"
	"strings"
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

// maxSessions bounds the sessions held at once; past it the one used longest
// ago goes.
const maxSessions = 16

// nonceLife is how long a hello's nonce may be answered.
const nonceLife = 30 * time.Second

// maxPause caps the pause after a wrong proof.
const maxPause = 8 * time.Second

// ProofLabel is what the MAC that opens a session is taken over, with the
// profile and the app's nonce.
const proofLabel = "concord invites route: open\x00"

// Proof is the MAC that opens a session: under key (app.InvitesRouteKey),
// over the profile and the nonce the app sent.
func Proof(key []byte, profile, nonce string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(proofLabel))
	m.Write([]byte(profile))
	m.Write([]byte{0})
	m.Write([]byte(nonce))
	return hex.EncodeToString(m.Sum(nil))
}

// ProfileID names a data directory without saying where it is: the app
// refuses a command whose profile is not its own.
func ProfileID(dataDir string) string { return profileIDOn(runtime.GOOS, dataDir) }

func profileIDOn(goos, dataDir string) string {
	d := filepath.Clean(dataDir)
	if r, err := filepath.EvalSymlinks(d); err == nil {
		d = r
	}
	if goos == "windows" {
		// One directory, any spelling: Windows paths do not care for case.
		d = strings.ToLower(d)
	}
	h := sha256.Sum256([]byte(d))
	return hex.EncodeToString(h[:16])
}

type request struct {
	Profile  string               `json:"profile"`
	Nonce    string               `json:"nonce,omitempty"`
	Proof    string               `json:"proof,omitempty"`
	Session  string               `json:"session,omitempty"`
	Op       string               `json:"op"`
	Guild    string               `json:"guild,omitempty"`
	Min      int64                `json:"min,omitempty"`
	Exclude  map[string]bool      `json:"exclude,omitempty"`
	Specs    []app.InviteMintSpec `json:"specs,omitempty"`
	Life     time.Duration        `json:"life,omitempty"`
	LinkBase string               `json:"linkBase,omitempty"`
	Ref      string               `json:"ref,omitempty"`
	Flag     bool                 `json:"flag,omitempty"`
	Event    *app.InviteEvent     `json:"event,omitempty"`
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
// open session's service, or an error while the app is locked; Key gives the
// unlocked keystore's route key (app.Service.InvitesRouteKey), or an error
// while locked.
type Server struct {
	DataDir string
	Backend func() (Backend, error)
	Key     func() ([]byte, error)

	mu       sync.Mutex
	sessions map[string]time.Time // last use
	nonces   map[string]time.Time // issued
	now      func() time.Time
	sleep    func(time.Duration)

	// checking holds one proof check at a time; a second is refused while
	// one runs, and a wrong one is followed by a pause that grows.
	checking sync.Mutex
	wrong    int
}

func (s *Server) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Server) pause(d time.Duration) {
	if s.sleep != nil {
		s.sleep(d)
		return
	}
	time.Sleep(d)
}

func randHex() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// hello issues a nonce for a proof.
func (s *Server) hello() (string, error) {
	n, err := randHex()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nonces == nil {
		s.nonces = map[string]time.Time{}
	}
	now := s.clock()
	for k, at := range s.nonces {
		if now.Sub(at) > nonceLife {
			delete(s.nonces, k)
		}
	}
	dropOldest(s.nonces, maxSessions)
	s.nonces[n] = now
	return n, nil
}

// dropOldest removes the entries of m used longest ago until fewer than
// limit remain.
func dropOldest(m map[string]time.Time, limit int) {
	for len(m) >= limit {
		oldest, at := "", time.Time{}
		for k, t := range m {
			if oldest == "" || t.Before(at) {
				oldest, at = k, t
			}
		}
		delete(m, oldest)
	}
}

// takeNonce reports whether n is a live nonce, and spends it.
func (s *Server) takeNonce(n string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	at, ok := s.nonces[n]
	if !ok {
		return false
	}
	delete(s.nonces, n)
	return s.clock().Sub(at) <= nonceLife
}

var errBusy = errors.New("another command is opening a session; try again")

// openSession checks a proof over a nonce and returns a new session.
func (s *Server) openSession(nonce, proof string) (string, error) {
	if !s.checking.TryLock() {
		return "", errBusy
	}
	defer s.checking.Unlock()
	if !s.takeNonce(nonce) {
		return "", errors.New("no such greeting; start again")
	}
	key, err := s.Key()
	if err != nil {
		return "", errLocked
	}
	want := Proof(key, ProfileID(s.DataDir), nonce)
	if subtle.ConstantTimeCompare([]byte(want), []byte(proof)) != 1 {
		s.wrong++
		d := time.Duration(1<<min(s.wrong, 6)) * 125 * time.Millisecond
		s.pause(min(d, maxPause))
		return "", errors.New("wrong passphrase")
	}
	s.wrong = 0
	tok, err := randHex()
	if err != nil {
		return "", err
	}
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
	dropOldest(s.sessions, maxSessions)
	s.sessions[tok] = now
	return tok, nil
}

var errLocked = errors.New("Concord is running but locked; unlock it first")

// DropSessions ends every session; the app calls it when it locks.
func (s *Server) DropSessions() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions = nil
	s.nonces = nil
}

func (s *Server) closeSession(tok string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.sessions {
		if subtle.ConstantTimeCompare([]byte(k), []byte(tok)) == 1 {
			delete(s.sessions, k)
		}
	}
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
	switch req.Op {
	case "hello":
		n, err := s.hello()
		reply(w, n, err)
		return
	case "open":
		tok, err := s.openSession(req.Nonce, req.Proof)
		reply(w, tok, err)
		return
	case "close":
		s.closeSession(req.Session)
		reply(w, nil, nil)
		return
	}
	if !s.useSession(req.Session) {
		reply(w, nil, errors.New("no session; give the passphrase again"))
		return
	}
	be, err := s.Backend()
	if err != nil {
		s.DropSessions()
		reply(w, nil, errLocked)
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
// dataDir, proving it holds key (app.InvitesRouteKeyFromKeystore, from the
// passphrase, which stays here). The first request names only the profile.
func Dial(ctx context.Context, client *http.Client, dataDir string, key []byte) (*Client, error) {
	c := &Client{http: client, profile: ProfileID(dataDir)}
	var nonce string
	if err := c.call(ctx, request{Op: "hello"}, &nonce); err != nil {
		return nil, err
	}
	if len(nonce) != 64 {
		return nil, errors.New("the running Concord's greeting is not one")
	}
	var tok string
	if err := c.call(ctx, request{Op: "open", Nonce: nonce, Proof: Proof(key, c.profile, nonce)}, &tok); err != nil {
		return nil, err
	}
	c.session = tok
	return c, nil
}

// Close ends the session; the command calls it when it ends.
func (c *Client) Close() error {
	if c.session == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := c.call(ctx, request{Op: "close"}, nil)
	c.session = ""
	return err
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
