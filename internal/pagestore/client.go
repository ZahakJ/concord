package pagestore

import (
	"context"
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	mstream "github.com/multiformats/go-multistream"

	"github.com/ZahakJ/concord/internal/pages"
	"github.com/ZahakJ/concord/internal/pagestore/blindrsa"
)

// ErrRefused is a reader's refusal: the same whatever the reason.
var ErrRefused = errors.New("pagestore: refused")

// ErrTooBig is a reply whose header states more bytes than the reader's
// cap. Nothing after the header is read.
var ErrTooBig = errors.New("pagestore: reply over the cap")

// ErrMismatch is an object a store sent whose hash is not the name it was
// asked by: the store lied, and the body is dropped (review 5, H1).
var ErrMismatch = errors.New("pagestore: the object's hash is not its name")

// ReadError is a get that ended after the store's reply header, with N
// the bytes of body that crossed the wire for it: 0 for a refusal, the
// whole body for an object refused by its hash (ErrMismatch). A reader
// that meters what it fetches counts N (review 5, H1); errors.Is sees Err.
type ReadError struct {
	N   int64
	Err error
}

func (e *ReadError) Error() string { return e.Err.Error() }
func (e *ReadError) Unwrap() error { return e.Err }

// ReadCount is the bytes of body a get's error says crossed the wire, and
// whether it says at all.
func ReadCount(err error) (int64, bool) {
	var re *ReadError
	if errors.As(err, &re) {
		return re.N, true
	}
	return 0, false
}

// WriterError is a refusal a writer is told the reason for.
type WriterError struct {
	Code    string
	Version uint64 // the stored counter, for CodeStale
	Time    int64  // the store's clock, for CodeExpired
}

func (e *WriterError) Error() string {
	if e.Code == CodeStale {
		return fmt.Sprintf("pagestore: stale (stored %d)", e.Version)
	}
	if e.Code == CodeExpired {
		return fmt.Sprintf("pagestore: expired (the store's clock says %s)", time.Unix(e.Time, 0).UTC().Format(time.DateTime))
	}
	return "pagestore: " + e.Code
}

// Client speaks to one store from a host. Slice 3 gives it a throwaway
// host and a relay path; here it is any host that can reach the store.
type Client struct {
	H    host.Host
	Node peer.ID
	// Now is the clock for expiries; nil is time.Now.
	Now func() time.Time
	// Ahead is how far ahead a request expires, to the second; zero is
	// the default: the next ExpiryMark after five minutes from now.
	Ahead time.Duration
}

// ExpiryMark is what a signed request's default expiry is rounded up to
// (fix check 3a, N2 and the expiry): an expiry to the second is the
// device's clock offset to the second (expiry less arrival), the same in
// every write session of the device, and with a store that lies about its
// clock at `issue` it would tie the allocation to the person's code. The
// next mark after now+5 min is now plus 5 to 10 minutes, which a store
// within TokenSkew of the device always takes (MaxAhead is 15 minutes).
// Slice 4 rounds a head's expiry the same way.
const ExpiryMark = 5 * 60

func (c *Client) expiry() int64 {
	if c.Ahead != 0 {
		return c.now().Add(c.Ahead).Unix()
	}
	return RoundExpiry(c.now().Add(5 * time.Minute).Unix())
}

// RoundExpiry is the first ExpiryMark after e (unix seconds, not
// negative), in (e, e+ExpiryMark]: an e on a mark goes to the next.
func RoundExpiry(e int64) int64 {
	return e - e%ExpiryMark + ExpiryMark
}

// exchange sends a header and body, and reads the reply header and, when it
// is within max, the body. It honours ctx from the first byte: the stream
// has its deadline (ctx's, or exchangeMax) before the protocol is
// negotiated, and is reset when ctx ends, so a silent store cannot hold a
// caller (fix check 2a, finding 3). The blank host's NewStream negotiates
// with no deadline, so the stream is opened on the network and negotiated
// here.
func (c *Client) exchange(ctx context.Context, req Request, body []byte, max int64) (Response, []byte, error) {
	return c.exchangeFirst(ctx, req, body, max, nil)
}

// exchangeFirst is exchange for a verb whose store speaks first: after the
// header, first is given the store's first reply header and the body is
// sent only if first says nil; else the stream is reset and first's error
// returned, the body unsent.
func (c *Client) exchangeFirst(ctx context.Context, req Request, body []byte, max int64, first func(Response) error) (Response, []byte, error) {
	resp, out, _, err := c.exchangeSent(ctx, req, body, max, first)
	return resp, out, err
}

// exchangeSent is exchangeFirst that also says whether the request's
// header was written: a failure before it (no stream, no protocol, the
// header not taken) can have carried no body back (fix round 5 r2, L-c).
func (c *Client) exchangeSent(ctx context.Context, req Request, body []byte, max int64, first func(Response) error) (Response, []byte, bool, error) {
	st, err := c.H.Network().NewStream(network.WithAllowLimitedConn(ctx, "pagestore"), c.Node)
	if err != nil {
		return Response{}, nil, false, err
	}
	defer st.Close()
	stop := context.AfterFunc(ctx, func() { _ = st.Reset() })
	defer stop()
	if dl, ok := ctx.Deadline(); ok {
		_ = st.SetDeadline(dl)
	} else {
		_ = st.SetDeadline(time.Now().Add(exchangeMax))
	}
	if _, err := mstream.SelectOneOf([]protocol.ID{Protocol}, st); err != nil {
		_ = st.Reset()
		return Response{}, nil, false, ctxErr(ctx, err)
	}
	if err := st.SetProtocol(Protocol); err != nil {
		_ = st.Reset()
		return Response{}, nil, false, err
	}
	resp, out, sent, err := c.talk(st, req, body, max, first)
	return resp, out, sent, ctxErr(ctx, err)
}

// ctxErr is ctx's error when ctx has ended, else err.
func ctxErr(ctx context.Context, err error) error {
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (c *Client) talk(st network.Stream, req Request, body []byte, max int64, first func(Response) error) (Response, []byte, bool, error) {
	req.Size = int64(len(body))
	if err := writeHeader(st, req); err != nil {
		return Response{}, nil, false, err
	}
	if first != nil {
		var fr Response
		if err := readHeader(st, &fr); err != nil {
			_ = st.Reset()
			return Response{}, nil, true, err
		}
		if err := first(fr); err != nil {
			_ = st.Reset()
			return Response{}, nil, true, err
		}
	}
	if _, err := st.Write(body); err != nil {
		return Response{}, nil, true, err
	}
	_ = st.CloseWrite()
	var resp Response
	if err := readHeader(st, &resp); err != nil {
		return Response{}, nil, true, err
	}
	if !resp.OK || !resp.Body {
		return resp, nil, true, nil
	}
	if resp.Size < 0 || resp.Size > max {
		// Refused from the header: a store that says more than the cap is
		// not read past it, whatever it then sends.
		_ = st.Reset()
		return resp, nil, true, ErrTooBig
	}
	out := make([]byte, resp.Size)
	if _, err := io.ReadFull(st, out); err != nil {
		return resp, nil, true, err
	}
	return resp, out, true, nil
}

func (c *Client) signed(ctx context.Context, req Request, priv ed25519.PrivateKey, body []byte) error {
	req.Expiry = c.expiry()
	Sign(&req, []byte(c.Node), priv, body)
	return c.send(ctx, req, body)
}

// send sends a request already signed (tests replay these).
func (c *Client) send(ctx context.Context, req Request, body []byte) error {
	resp, _, err := c.exchange(ctx, req, body, 0)
	if err != nil {
		return err
	}
	if resp.OK {
		return nil
	}
	if resp.Code != "" {
		return &WriterError{Code: resp.Code, Version: resp.Version, Time: resp.Time}
	}
	return ErrRefused
}

// Open opens an allocation under A with an admission credential of kind
// ("code" while the token is off).
func (c *Client) Open(ctx context.Context, a ed25519.PrivateKey, kind string, cred []byte, version uint64) error {
	return c.signed(ctx, Request{Verb: VerbOpen, Kind: kind, Version: version}, a, cred)
}

// Renew touches an allocation.
func (c *Client) Renew(ctx context.Context, a ed25519.PrivateKey, version uint64) error {
	return c.signed(ctx, Request{Verb: VerbRenew, Version: version}, a, nil)
}

// AddSlot puts W's slot in A's allocation. Both keys sign: A for the
// allocation, W for its claim.
func (c *Client) AddSlot(ctx context.Context, a, w ed25519.PrivateKey, version uint64) error {
	wpub := w.Public().(ed25519.PublicKey)
	sl := pages.SlotOf(wpub)
	req := Request{Verb: VerbSlot, Name: hex.EncodeToString(sl[:]), Version: version, Expiry: c.expiry()}
	req.Claim = ed25519.Sign(w, ClaimMessage([]byte(c.Node), wpub, a.Public().(ed25519.PublicKey), version, req.Expiry))
	Sign(&req, []byte(c.Node), a, wpub)
	return c.send(ctx, req, wpub)
}

// PutHead puts the slot's head at version (the head's own version).
func (c *Client) PutHead(ctx context.Context, w ed25519.PrivateKey, head []byte, version uint64) error {
	return c.signed(ctx, Request{Verb: VerbPut, Name: HeadName, Version: version}, w, head)
}

// Put puts an object named by its hash; version is above the slot's
// counter. A writer uses the clock in milliseconds. A stale refusal's
// Version is the store's word and nothing signs it: a writer may use it to
// see how far behind its clock is, never as the version of a head, which
// it takes from the signed head it reads (as-built item 7, review F14).
func (c *Client) Put(ctx context.Context, w ed25519.PrivateKey, obj []byte, version uint64) error {
	return c.signed(ctx, Request{Verb: VerbPut, Name: ObjectName(obj), Version: version}, w, obj)
}

// Del deletes one object.
func (c *Client) Del(ctx context.Context, w ed25519.PrivateKey, name string, version uint64) error {
	return c.signed(ctx, Request{Verb: VerbDel, Name: name, Version: version}, w, nil)
}

// Drop deletes a slot and everything in it.
func (c *Client) Drop(ctx context.Context, w ed25519.PrivateKey, version uint64) error {
	return c.signed(ctx, Request{Verb: VerbDrop, Version: version}, w, nil)
}

// Get reads one object, at most max bytes. An object named by its hash is
// checked against its name; a head is the caller's to verify. A refusal
// or an object whose hash is not its name comes as a *ReadError, which
// says how much body was read for it (review 5, H1): 0 for a refusal
// (ErrRefused), the whole body for a mismatch (ErrMismatch), and 0 for a
// get that failed before its request was written (fix round 5 r2, L-c:
// no body can have come for it). Any other failure says nothing: what
// crossed is not known.
func (c *Client) Get(ctx context.Context, slot pages.Slot, name string, max int64) ([]byte, error) {
	resp, out, sent, err := c.exchangeSent(ctx, Request{Verb: VerbGet, Slot: slot[:], Name: name, Max: max}, nil, max, nil)
	if err != nil && !sent {
		return nil, &ReadError{Err: err}
	}
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, &ReadError{Err: ErrRefused}
	}
	if !resp.Body {
		return nil, ErrTooBig
	}
	if name != HeadName && ObjectName(out) != name {
		return nil, &ReadError{N: int64(len(out)), Err: ErrMismatch}
	}
	return out, nil
}

// ErrAbsent is an owner's own read (GetOwn) of an object the store says it
// does not hold: the slot, the object or the allocation is gone there.
var ErrAbsent = errors.New("pagestore: the store holds no such object of yours")

// GetOwn reads one object of the slot w signs for, as its owner: the
// request is signed by w, so the store tells "absent" (ErrAbsent) apart
// from "not now" (a WriterError with CodeBusy, or ErrRefused from a store
// that predates owner reads), and pays it from the owner's own budget, not
// the readers' (fix round 4a, M1). Only a write session sends it.
func (c *Client) GetOwn(ctx context.Context, w ed25519.PrivateKey, name string, max int64) ([]byte, error) {
	sl := pages.SlotOf(w.Public().(ed25519.PublicKey))
	req := Request{Verb: VerbGet, Slot: sl[:], Name: name, Max: max, Expiry: c.expiry()}
	Sign(&req, []byte(c.Node), w, nil)
	resp, out, err := c.exchange(ctx, req, nil, max)
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		switch resp.Code {
		case "":
			return nil, ErrRefused
		case CodeAbsent:
			return nil, ErrAbsent
		}
		return nil, &WriterError{Code: resp.Code, Version: resp.Version, Time: resp.Time}
	}
	if !resp.Body {
		return nil, ErrTooBig
	}
	if name != HeadName && ObjectName(out) != name {
		return nil, ErrRefused
	}
	return out, nil
}

// HeadEntry is one entry of the table of heads. ID is HeadsID of the slot:
// a reader looks its own slots up by it, and cannot `get` by it.
type HeadEntry struct {
	ID      [16]byte
	Version uint64
	Hash    [16]byte
}

// ErrSpan is a `since` that is not one of Spans. The client refuses it
// before it dials, so no request of a device carries a cursor.
var ErrSpan = errors.New("pagestore: since is not one of the six spans")

// Heads reads the whole table of heads changed in a span (a key of Spans).
// Any other span is refused here, before anything is sent.
func (c *Client) Heads(ctx context.Context, since string, max int64) ([]HeadEntry, error) {
	if _, ok := Spans[since]; !ok {
		return nil, ErrSpan
	}
	resp, out, err := c.exchange(ctx, Request{Verb: VerbHeads, Since: since, Max: max}, nil, max)
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, ErrRefused
	}
	if !resp.Body {
		return nil, ErrTooBig
	}
	if len(out)%headEntrySz != 0 {
		return nil, ErrRefused
	}
	es := make([]HeadEntry, len(out)/headEntrySz)
	for i := range es {
		b := out[i*headEntrySz:]
		copy(es[i].ID[:], b[:16])
		es[i].Version = binary.BigEndian.Uint64(b[16:24])
		copy(es[i].Hash[:], b[24:40])
	}
	return es, nil
}

// ErrWrongKey is a token key other than the one the code names.
var ErrWrongKey = errors.New("pagestore: the store's token key is not the one the code names")

// ErrStoreClock is a store whose clock is more than TokenSkew from the
// device's. Nothing is spent: it is said at `tokenkey`, and at `issue`
// before the code is sent.
var ErrStoreClock = errors.New("pagestore: the store's clock is not the device's")

// TokenSkew is how far a store's clock may be from the device's at
// `tokenkey`: the five minutes a signed request already allows.
const TokenSkew = 5 * time.Minute

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// TokenKey asks the store for its token key and its clock. want is the key
// id the code names (CodeKeyID): any other key is refused with ErrWrongKey,
// so the device never blinds for a key the operator did not put in its
// code. The store's clock is only a check (fix check 2b, N1: the store
// named the period, and so could put a number of its own in each person's
// token): a store more than TokenSkew from the device's clock is refused
// with ErrStoreClock, before anything is spent. period is the device's own
// current period, by its own clock; a device whose drawn delay crosses a
// period boundary names Period(its clock + the delay) itself. Slice 3 asks
// under a throwaway identity unrelated to the one that issues.
func (c *Client) TokenKey(ctx context.Context, want [codeKeyIDLen]byte) (pk *blindrsa.PublicKey, period uint32, err error) {
	resp, out, err := c.exchange(ctx, Request{Verb: VerbTokenKey}, nil, 4+blindrsa.MaxBits/8)
	if err != nil {
		return nil, 0, err
	}
	if !resp.OK || !resp.Body || resp.Time <= 0 {
		return nil, 0, ErrRefused
	}
	if pk, err = blindrsa.ParsePublicKey(out); err != nil {
		return nil, 0, err
	}
	id := TokenKeyID(pk)
	if subtle.ConstantTimeCompare(id[:codeKeyIDLen], want[:]) != 1 {
		return nil, 0, ErrWrongKey
	}
	now := c.now()
	if d := time.Unix(resp.Time, 0).Sub(now); d > TokenSkew || d < -TokenSkew {
		return nil, 0, ErrStoreClock
	}
	return pk, Period(now), nil
}

// Issue spends a CS2 code for a blind signature over blinded
// (NewTokenRequest) and returns it for TokenRequest.Finalize. The store
// speaks first: it states its clock, and the device sends the code only if
// that clock is within TokenSkew of its own; else the stream is reset, the
// code unsent and unspent, and the error is ErrStoreClock. So the clock is
// checked on this path too, for a device that has the key from a contact
// and never called TokenKey (fix check 2b r2, I3), and nothing in `issue`
// carries the device's clock (review 3a, M1: a clock shown at `issue` and
// the expiry of an `open` signed by A would link the person to the page).
// Slice 3 calls it under its own throwaway identity, used for nothing else.
// If the reply is lost, the same call with the same blinded message is
// answered again for an hour.
func (c *Client) Issue(ctx context.Context, code string, blinded []byte) ([]byte, error) {
	raw, ok := codeBytes(code)
	if !ok || len(raw) != tokenCodeLen {
		return nil, ErrRefused
	}
	checkClock := func(r Response) error {
		if r.Time <= 0 {
			return ErrRefused
		}
		if d := time.Unix(r.Time, 0).Sub(c.now()); d > TokenSkew || d < -TokenSkew {
			return ErrStoreClock
		}
		return nil
	}
	resp, out, err := c.exchangeFirst(ctx, Request{Verb: VerbIssue}, append(raw, blinded...), int64(len(blinded)), checkClock)
	if err != nil {
		return nil, err
	}
	if !resp.OK || !resp.Body || len(out) != len(blinded) {
		return nil, ErrRefused
	}
	return out, nil
}
