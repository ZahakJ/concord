package pagenet

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore"
	"github.com/ZahakJ/concord/internal/pagestore/blindrsa"
)

// Kind is what a session is for (§3.5). A session is one kind for its
// whole life, has a key made for it alone, and is closed after use; no two
// sessions share a key or a connection.
type Kind int

const (
	// KindToken asks for a token: one session fetches the store's token
	// key, another, unrelated, spends the code at `issue` (§10 slice 3).
	KindToken Kind = iota + 1
	// KindWrite touches only the owner's own allocation: open (the token's
	// spend), renew, slot, put, del, drop.
	KindWrite
	// KindRead reads other people's pages: get and heads. It is opened
	// only by SocialScreenOpened.
	KindRead
)

func (k Kind) String() string {
	switch k {
	case KindToken:
		return "token"
	case KindWrite:
		return "write"
	case KindRead:
		return "read"
	}
	return "?"
}

// SessionLife is the longest a session lives: a session its caller
// forgets to close is closed then, so the relay does not see the device
// and the store does not see one session for the app's life (review 3a,
// L8). Every session is one task: a fetch, an issue, a spend, a refresh's
// writes or one look at the Social screen. It is the life of a session
// that keeps asking: a store closes a relayed session that has asked
// nothing for a minute (pagestore's relayedIdle), and the session's next
// request dials a new circuit through the relay.
const SessionLife = 10 * time.Minute

// openWait is how long opening a session may take in all: the relay's
// hop negotiation, its answer to the CONNECT and the store's first reply
// (its side of the secure handshake). A relay or a store that says nothing
// is given up on then, not at go-libp2p's own minute, so the screen can
// say "not reachable now" and go device to device (box runs 3a, silent
// hop). A var only so a test can shorten it.
var openWait = 10 * time.Second

// ErrNotReachable is a session that could not be opened within openWait,
// or whose relay or store refused it: the store is not reachable through
// the relay now. The UI says so and falls back device to device; the
// error it wraps says why.
var ErrNotReachable = errors.New("pagenet: the store is not reachable through the relay now")

// Device reaches one store, through one relay, for one device. Making it
// dials nothing; each session it opens is a new throwaway host.
type Device struct {
	path Path
	dir  string
	now  func() time.Time
	life time.Duration // SessionLife; tests shorten it

	mu sync.Mutex // the token state file, within this process (lockState across processes)

	// trace, when set (tests), is told of every session opened and every
	// request a session sends.
	trace func(kind Kind, h host.Host, verb string)
}

// New is a device's way to one store. relays is the device's own
// rendezvous relays, ids and addresses, from its rendezvous list: the
// path's relay must be one of them (ErrUnknownRelay), and the device dials
// it only at the addresses the list gives, never at one the path names
// (review 3a, M4; fix check 3a, N1). A path may name its relay by id alone
// (/p2p/<relay>/p2p-circuit/p2p/<store>); one that names an address the
// list does not give for that relay is ErrRelayNotListed. So a path a
// contact or an operator wrote chooses neither who learns the device's
// address nor which host it opens TCP to (slices 4 and 5 pass their list,
// never a relay a path names). dir holds the token state (token.go), 0700;
// a temporary file a crash left there is removed. now is the clock, nil
// for time.Now. Nothing is dialled.
func New(dir string, path Path, relays []peer.AddrInfo, now func() time.Time) (*Device, error) {
	path, err := path.through(relays)
	if err != nil {
		return nil, err
	}
	if err := path.valid(); err != nil {
		return nil, err
	}
	if now == nil {
		now = time.Now
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	d := &Device{path: path, dir: dir, now: now, life: SessionLife}
	if err := d.sweep(); err != nil {
		return nil, err
	}
	return d, nil
}

// Path is the device's path to its store.
func (d *Device) Path() Path { return d.path }

// session is one throwaway host and the store's client on it.
type session struct {
	kind Kind
	h    host.Host
	c    *pagestore.Client
	d    *Device
	end  *time.Timer // closes the session at its life's end
}

// dial makes a new throwaway host of kind and opens its circuit to the
// store through the relay, within openWait: past it the host is closed,
// which ends whatever the dial waits on. A dial that fails closes the
// host, its peerstore and its resource manager, and is ErrNotReachable
// unless ctx ended first; one that works is closed at the latest d.life
// later.
func (d *Device) dial(ctx context.Context, kind Kind) (*session, error) {
	h, err := newHost(d.path)
	if err != nil {
		return nil, err
	}
	if d.trace != nil {
		d.trace(kind, h, "")
	}
	c, cancel := context.WithTimeout(ctx, openWait)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := h.Network().DialPeer(network.WithAllowLimitedConn(c, "pagenet"), d.path.Store)
		done <- err
	}()
	select {
	case err = <-done:
	case <-c.Done():
		// go-libp2p's circuit dial waits on the relay's answer under its
		// own minute, whatever the context: closing the host ends it.
		h.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
		err = c.Err()
	}
	if err != nil {
		h.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %w", ErrNotReachable, err)
	}
	s := &session{kind: kind, h: h, c: &pagestore.Client{H: h, Node: d.path.Store, Now: d.now}, d: d}
	s.end = time.AfterFunc(d.life, func() { _ = h.Close() })
	return s, nil
}

func (s *session) note(verb string) {
	if s.d.trace != nil {
		s.d.trace(s.kind, s.h, verb)
	}
}

func (s *session) close() error {
	s.end.Stop()
	return s.h.Close()
}

// keySession is a token session that fetches the store's token key and
// does nothing else.
type keySession struct{ s *session }

func (k keySession) tokenKey(ctx context.Context, want [16]byte) (*blindrsa.PublicKey, uint32, error) {
	k.s.note(pagestore.VerbTokenKey)
	return k.s.c.TokenKey(ctx, want)
}

// issueSession is a token session that spends a code at `issue` and does
// nothing else.
type issueSession struct{ s *session }

func (i issueSession) issue(ctx context.Context, code string, blinded []byte) ([]byte, error) {
	i.s.note(pagestore.VerbIssue)
	return i.s.c.Issue(ctx, code, blinded)
}

// WriteSession touches the owner's own allocation and nothing else: it
// has no heads, and its one read is GetOwn, of a slot whose key it holds.
// A write session opens to publish, for the daily refresh, and to spend
// the token (token.go).
type WriteSession struct{ s *session }

// OpenWrite opens a write session.
func (d *Device) OpenWrite(ctx context.Context) (*WriteSession, error) {
	s, err := d.dial(ctx, KindWrite)
	if err != nil {
		return nil, err
	}
	return &WriteSession{s}, nil
}

// ID is the session's throwaway peer id.
func (w *WriteSession) ID() peer.ID { return w.s.h.ID() }

// Close ends the session and its key.
func (w *WriteSession) Close() error { return w.s.close() }

// Open spends an admission credential for A's allocation.
func (w *WriteSession) Open(ctx context.Context, a ed25519.PrivateKey, kind string, cred []byte, version uint64) error {
	w.s.note(pagestore.VerbOpen)
	return w.s.c.Open(ctx, a, kind, cred, version)
}

// Renew touches A's allocation.
func (w *WriteSession) Renew(ctx context.Context, a ed25519.PrivateKey, version uint64) error {
	w.s.note(pagestore.VerbRenew)
	return w.s.c.Renew(ctx, a, version)
}

// AddSlot puts W's slot in A's allocation.
func (w *WriteSession) AddSlot(ctx context.Context, a, wk ed25519.PrivateKey, version uint64) error {
	w.s.note(pagestore.VerbSlot)
	return w.s.c.AddSlot(ctx, a, wk, version)
}

// PutHead puts a slot's head.
func (w *WriteSession) PutHead(ctx context.Context, wk ed25519.PrivateKey, head []byte, version uint64) error {
	w.s.note(pagestore.VerbPut)
	return w.s.c.PutHead(ctx, wk, head, version)
}

// Put puts an object named by its hash.
func (w *WriteSession) Put(ctx context.Context, wk ed25519.PrivateKey, obj []byte, version uint64) error {
	w.s.note(pagestore.VerbPut)
	return w.s.c.Put(ctx, wk, obj, version)
}

// Del deletes one object.
func (w *WriteSession) Del(ctx context.Context, wk ed25519.PrivateKey, name string, version uint64) error {
	w.s.note(pagestore.VerbDel)
	return w.s.c.Del(ctx, wk, name, version)
}

// Drop deletes a slot.
func (w *WriteSession) Drop(ctx context.Context, wk ed25519.PrivateKey, version uint64) error {
	w.s.note(pagestore.VerbDrop)
	return w.s.c.Drop(ctx, wk, version)
}

// GetOwn reads one object of the owner's own slot, the one wk signs for:
// the owner's device reads its own heads before it writes and at the daily
// refresh (§3.3, §3.6 rule 2), and must not do so in a read session, which
// would show the store the page's owner reading (§3.5). It takes the slot's
// signing key, not a slot, so a write session reads no slot but one whose
// key it holds (slice 4; a deviation from slice 3a item 3, which gave a
// write session no read at all). The `get` is signed by wk (fix round 4a,
// M1: pagestore.Client.GetOwn), so the store tells the owner "absent"
// (pagestore.ErrAbsent) apart from "not now", and readers who spend the
// page's egress do not stop its owner.
func (w *WriteSession) GetOwn(ctx context.Context, wk ed25519.PrivateKey, name string, max int64) ([]byte, error) {
	w.s.note(pagestore.VerbGet)
	return w.s.c.GetOwn(ctx, wk, name, max)
}

// ReadSession reads other people's pages and nothing else: it signs
// nothing and has no key but its own throwaway one, so it cannot touch an
// allocation.
type ReadSession struct{ s *session }

// SocialScreenOpened is the one way a read session is made: the Social
// screen calls it when it is opened (slice 8), never the app's coming to
// the front, a timer or the refresh (§3.5). Nothing in this package calls
// it.
func (d *Device) SocialScreenOpened(ctx context.Context) (*ReadSession, error) {
	s, err := d.dial(ctx, KindRead)
	if err != nil {
		return nil, err
	}
	return &ReadSession{s}, nil
}

// ID is the session's throwaway peer id.
func (r *ReadSession) ID() peer.ID { return r.s.h.ID() }

// Close ends the session and its key.
func (r *ReadSession) Close() error { return r.s.close() }

// Get reads one object.
func (r *ReadSession) Get(ctx context.Context, slot pages.Slot, name string, max int64) ([]byte, error) {
	r.s.note(pagestore.VerbGet)
	return r.s.c.Get(ctx, slot, name, max)
}

// Heads reads the table of heads changed in since, which must be one of
// pagestore.Spans (anything else is pagestore.ErrSpan, from the client,
// and nothing is sent).
func (r *ReadSession) Heads(ctx context.Context, since string, max int64) ([]pagestore.HeadEntry, error) {
	r.s.note(pagestore.VerbHeads)
	return r.s.c.Heads(ctx, since, max)
}

// OneOperatorText is what Social's settings say when the device's relay
// and its store are run by one operator (§3.5).
const OneOperatorText = "One operator can see who reads whose page."

// OneOperator is OneOperatorText when the device knows its relay and its
// store are run by one operator, else "". The device cannot learn it by
// cryptography; it knows only what it is told. relayOperator is the
// operator of the rendezvous the device uses, as its rendezvous list names
// it; storeOperator is the store's, as the store's listing or the person
// names it (the person may set either, slice 8). One non-empty name, after
// case and spaces, is one operator. (A relay and a store with one peer id
// never get here: ParsePath and New refuse such a path.) An operator that
// runs both under two names is not caught (SOCIAL.md §10, "Slice 3a as
// built").
func OneOperator(relayOperator, storeOperator string) string {
	r, s := normOperator(relayOperator), normOperator(storeOperator)
	if r != "" && r == s {
		return OneOperatorText
	}
	return ""
}

func normOperator(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
