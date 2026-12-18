package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Async answers. A command runtime may answer later instead of, or as well
// as, on its standard output: each request it is given carries a ticket
// (CONCORD_AGENT_TICKET) and the path of a socket (CONCORD_AGENT_POST_SOCKET)
// that takes bot protocol lines:
//
//	{"cmd":"send","ticket":"…","text":"…"}
//
// and answers each with {"type":"sent"} or {"type":"error","error":"…"}.
//
// A ticket names one request and nothing else: the post goes to that
// request's channel, as a reply to its message. The runtime cannot choose a
// channel, a reply target or a sender. Every post is held, when it is made,
// to what a reply on standard output is held to: the agent not revoked and
// approved, its owner still in that chat, the channel still answering that
// sender (an Off, or Answers me for a non-owner, ends it), the member's caps,
// and the same defusing of its text. On top of that a ticket allows
// agentTicketPosts posts within agentTicketTTL, and a channel takes at most
// agentChannelPosts of them per agentSenderWindow, so a runaway runtime
// cannot flood it. The socket is closed when the agent stops, which a
// revoke makes it do.

const (
	agentTicketTTL    = time.Hour
	agentTicketMax    = 256 // tickets held at once; the oldest goes first
	agentTicketPosts  = 5   // posts one ticket may make
	agentChannelPosts = 20  // async posts per channel per agentSenderWindow
	agentPostLineMax  = 32 << 10
	agentPostIdle     = 30 * time.Second
	agentPostConns    = 8 // connections served at once
)

type asyncTicket struct {
	ev     agentEvent
	issued time.Time
	posts  int
}

type asyncState struct {
	mu       sync.Mutex
	sock     string // the socket's path; "" when async answers are off
	tickets  map[string]*asyncTicket
	order    []string               // tickets oldest first
	channels map[string][]time.Time // channel -> async posts within agentSenderWindow
}

// issueTicket makes a ticket for one request. It returns "" when async
// answers are off.
func (a *agent) issueTicket(ev agentEvent) string {
	s := &a.async
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sock == "" {
		return ""
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	t := base64.RawURLEncoding.EncodeToString(buf)
	if s.tickets == nil {
		s.tickets = map[string]*asyncTicket{}
	}
	s.tickets[t] = &asyncTicket{ev: ev, issued: a.now()}
	s.order = append(s.order, t)
	for len(s.order) > agentTicketMax {
		delete(s.tickets, s.order[0])
		s.order = s.order[1:]
	}
	return t
}

var (
	errTicket    = errors.New("no such ticket, or it has expired")
	errNotNow    = errors.New("the agent may not answer there now")
	errTooMany   = errors.New("too many posts")
	errEmptyPost = errors.New("nothing to post")
	errBusy      = errors.New("the agent is busy; try again")
)

// asyncPost posts text as a later answer to the request a ticket names, if
// that request may still be answered.
//
// The counts are taken in one hold of the lock: the socket serves several
// connections at once, and a check apart from its increment would let as
// many posts through as there are connections, past the ticket's limit and
// the channel's. A post refused after it was counted stays counted.
func (a *agent) asyncPost(ticket, text string) error {
	s := &a.async
	now := a.now()
	s.mu.Lock()
	tk := s.tickets[ticket]
	if tk == nil || now.Sub(tk.issued) >= agentTicketTTL {
		s.mu.Unlock()
		return errTicket
	}
	ev := tk.ev
	s.mu.Unlock()

	// The filters, as they stand now, not as they stood at the request.
	still := func() bool { return !a.revoked() && a.wants(ev) && a.ownerIn(ev) }
	if !still() {
		return errNotNow
	}
	body := agentReply(text)
	if body == "" {
		return errEmptyPost
	}

	s.mu.Lock()
	if tk = s.tickets[ticket]; tk == nil {
		s.mu.Unlock()
		return errTicket
	}
	var recent []time.Time
	for _, t := range s.channels[ev.ChannelID] {
		if now.Sub(t) < agentSenderWindow {
			recent = append(recent, t)
		}
	}
	// A member other than the owner is held to the caps a request is: each
	// post is an answer to them. (withinCap takes the agent's lock inside
	// this one; nothing takes them the other way round.)
	if tk.posts >= agentTicketPosts || len(recent) >= agentChannelPosts ||
		(ev.Sender != a.ownerFP() && !a.withinCap(ev.Sender)) {
		s.mu.Unlock()
		return errTooMany
	}
	tk.posts++
	if s.channels == nil {
		s.channels = map[string][]time.Time{}
	}
	for ch, ts := range s.channels { // let go of channels gone quiet
		if ch != ev.ChannelID && (len(ts) == 0 || now.Sub(ts[len(ts)-1]) >= agentSenderWindow) {
			delete(s.channels, ch)
		}
	}
	s.channels[ev.ChannelID] = append(recent, now)
	s.mu.Unlock()

	// Asked once more as the line is written (commandIf): it may wait behind
	// others, and nothing posts once the agent is revoked or the channel off.
	if !still() {
		return errNotNow
	}
	if !a.commandIf(map[string]any{"cmd": "send", "channel": ev.ChannelID, "text": body, "replyTo": ev.MessageID}, still) {
		return errBusy
	}
	return nil
}

// ownerIn reports whether the agent's owner is a member of the chat a
// request came from, as keepToOwner requires. The pairing DM is wants' to
// judge (pairingIsPrivate).
func (a *agent) ownerIn(ev agentEvent) bool {
	a.mu.Lock()
	c := a.cfg
	a.mu.Unlock()
	if ev.ChannelID == c.Channel {
		return true // the pairing DM, which wants has checked
	}
	creds, err := a.svc.GuildMembers(ev.GuildID)
	if err != nil {
		return false
	}
	for _, cred := range creds {
		if a.svc.AccountFingerprintOf(cred) == c.Owner {
			return true
		}
	}
	return false
}

// serveAsync opens the post socket in a directory of its own, readable by
// this user alone, and serves it until ctx ends. It returns once the socket
// is listening.
func (a *agent) serveAsync(ctx context.Context) error {
	dir, err := os.MkdirTemp("", "concord-agent-post-")
	if err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	path := filepath.Join(dir, "post.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	_ = os.Chmod(path, 0o600)
	a.async.mu.Lock()
	a.async.sock = path
	a.async.mu.Unlock()
	go func() {
		<-ctx.Done()
		a.async.mu.Lock()
		a.async.sock, a.async.tickets, a.async.order = "", nil, nil
		a.async.mu.Unlock()
		_ = ln.Close()
		_ = os.RemoveAll(dir)
	}()
	slots := make(chan struct{}, agentPostConns)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			select {
			case slots <- struct{}{}:
				go func() {
					defer func() { <-slots }()
					a.servePostConn(ctx, conn)
				}()
			default:
				_ = conn.Close()
			}
		}
	}()
	return nil
}

func (a *agent) servePostConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReaderSize(conn, 4096)
	enc := json.NewEncoder(conn)
	for ctx.Err() == nil {
		_ = conn.SetDeadline(time.Now().Add(agentPostIdle))
		line, err := readLine(r, agentPostLineMax)
		if err != nil {
			if errors.Is(err, errLineTooLong) {
				_ = enc.Encode(map[string]string{"type": "error", "error": "line too long"})
			}
			return
		}
		var c struct {
			Cmd    string `json:"cmd"`
			Ticket string `json:"ticket"`
			Text   string `json:"text"`
		}
		reply := map[string]string{"type": "sent"}
		switch {
		case json.Unmarshal(line, &c) != nil:
			reply = map[string]string{"type": "error", "error": "not a JSON line"}
		case c.Cmd != "send":
			reply = map[string]string{"type": "error", "error": "only send is taken here"}
		default:
			if err := a.asyncPost(c.Ticket, c.Text); err != nil {
				reply = map[string]string{"type": "error", "error": err.Error()}
				log.Printf("concord agent: a later answer was not posted: %v", err)
			}
		}
		if enc.Encode(reply) != nil {
			return
		}
	}
}
