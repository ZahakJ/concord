// Package pagestore is the guild-node storage role for Social pages
// (docs/SOCIAL.md §3.2 to §3.4, §6.4, §6.5): `concord --node`, role
// `store`. It holds sealed objects in slots, by allocation, and serves them
// by name. It holds no key of any user and opens nothing.
//
// Admission is by the operator's code, or, with CONCORD_STORE_TOKEN=1, by
// a blind token (RFC 9474) a code buys at `issue` (admit.go, token.go).
package pagestore

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"

	"github.com/ZahakJ/concord/internal/pages"
)

// Protocol is the store's one stream protocol.
const Protocol = "/concord/store/1.0.0"

// Verbs.
const (
	VerbOpen  = "open"
	VerbRenew = "renew"
	VerbSlot  = "slot"
	VerbPut   = "put"
	VerbDel   = "del"
	VerbDrop  = "drop"
	VerbGet   = "get"
	VerbHeads = "heads"
)

// HeadName is the one versioned object in a slot. Every other object is
// named by the hex SHA-256 of its bytes.
const HeadName = "head"

// Limits (§3.3).
const (
	AllocBytes   = 16 << 20        // bytes per allocation, all its slots together
	MaxSlots     = 12              // slots per allocation
	MaxObject    = pages.MaxObject // one object: 5 MiB
	Retention    = 35 * 24 * 3600  // seconds: life after the last signed put or touch
	MaxAhead     = 15 * 60         // seconds: how far ahead a request's expiry may be
	headerMax    = 4 << 10         // a request or reply header
	headEntrySz  = 16 + 8 + 16     // one entry of the table of heads: HeadsID, version, hash
	headsPerMin  = 60              // seconds between two `heads` on one session
	maxSessions  = 1 << 16         // sessions whose last `heads` is remembered
	codeLifetime = 30 * 24 * 3600  // seconds an unspent admission code is good for
)

// Spans is every `since` a `heads` request may name, in seconds (0 is
// everything). Nothing else is accepted, so a cursor cannot mark a device.
var Spans = map[string]int64{"1h": 3600, "6h": 6 * 3600, "1d": 86400, "3d": 3 * 86400, "7d": 7 * 86400, "all": 0}

// Request is a request header. The body (Size bytes) follows it on the
// stream: the credential for `open` (at most 1 KiB), W.pub for `slot`
// (exactly 32 bytes), the object for `put`, nothing otherwise. A header
// whose length does not fit its verb is reset before any body is read.
type Request struct {
	Verb    string `json:"v"`
	Key     []byte `json:"k,omitempty"`   // the signer's public key: A.pub or W.pub
	Slot    []byte `json:"s,omitempty"`   // get: the slot read (never its HeadsID)
	Name    string `json:"n,omitempty"`   // put, del, get: "head" or a hex hash; slot: the hex slot of W
	Version uint64 `json:"ver,omitempty"` // the counter (§3.3; see Sign)
	Expiry  int64  `json:"exp,omitempty"` // unix seconds
	Size    int64  `json:"len,omitempty"` // body length
	Kind    string `json:"kind,omitempty"`
	Sig     []byte `json:"sig,omitempty"`
	Claim   []byte `json:"claim,omitempty"` // slot: W's signature over its claim (see ClaimMessage)
	Since   string `json:"since,omitempty"` // heads: one of Spans
	Max     int64  `json:"max,omitempty"`   // get, heads: the reader's cap on the reply
	// Sum is SHA-256 of the body, which the signature covers. The store
	// checks a put's signature against it before it holds a byte of the
	// body, and the body against it after (fix check 2a, finding 2).
	Sum []byte `json:"sum,omitempty"`
}

// Response is a reply header, followed by Size bytes when Body is set.
//
// A reader's refusals are all the empty Response. Code and Version are only
// ever set for a writer whose signature verified.
type Response struct {
	OK      bool   `json:"ok,omitempty"`
	Size    int64  `json:"len,omitempty"`
	Body    bool   `json:"body,omitempty"`
	Code    string `json:"code,omitempty"`
	Version uint64 `json:"ver,omitempty"`
	Time    int64  `json:"t,omitempty"` // expired: the store's clock, unix seconds
}

// Writer refusal codes.
const (
	CodeRemoved = "removed" // the operator removed this allocation (store rm)
	CodeStale   = "stale"   // the version is at or below the stored one; Version says what is stored
	CodeFull    = "full"    // the store has no room for another allocation
	CodeQuota   = "quota"   // the allocation's bytes or slots are used up
	CodeBlocked = "blocked" // the operator blocked this object's hash
	CodeExpired = "expired" // the signature holds, the expiry is past or too far ahead; Time is the store's clock
	CodeRefused = "refused" // anything else
	// An owner's own read (a `get` signed by the slot's own key, GetOwn):
	// absent is "this store holds no such object of yours", busy is "not
	// now" (the memory account or the owner's read budget is spent). Fix
	// round 4a, M1: a reader still gets the one refusal for both.
	CodeAbsent = "absent"
	CodeBusy   = "busy"
)

const labelRequest = "concord store request v1\x00"
const labelClaim = "concord store slot claim v1\x00"

func lp(b []byte, field []byte) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(field)))
	return append(b, field...)
}

// Message is what a request's signature covers:
//
//	label ‖ verb ‖ node id ‖ slot 16 ‖ name ‖ version 8 ‖ expiry 8 ‖ SHA-256(body)
//
// where verb, node id and name are length-prefixed and slot is
// SHA-256(signer's key)[:16]. A request recorded at one store is refused at
// another (node id), after its expiry, and at or below the stored version.
func Message(verb string, node []byte, key ed25519.PublicKey, name string, version uint64, expiry int64, body []byte) []byte {
	return message(verb, node, key, name, version, expiry, sha256.Sum256(body))
}

func message(verb string, node []byte, key ed25519.PublicKey, name string, version uint64, expiry int64, sum [32]byte) []byte {
	slot := pages.SlotOf(key)
	m := append([]byte(nil), labelRequest...)
	m = lp(m, []byte(verb))
	m = lp(m, node)
	m = append(m, slot[:]...)
	m = lp(m, []byte(name))
	m = binary.BigEndian.AppendUint64(m, version)
	m = binary.BigEndian.AppendUint64(m, uint64(expiry))
	return append(m, sum[:]...)
}

// ClaimMessage is what W signs to let allocation A hold its slot, so nobody
// can take a slot whose W.pub it merely knows (a contact knows its owner's
// door slots).
func ClaimMessage(node []byte, w, a ed25519.PublicKey, version uint64, expiry int64) []byte {
	as := pages.SlotOf(a)
	ws := pages.SlotOf(w)
	m := append([]byte(nil), labelClaim...)
	m = lp(m, node)
	m = append(m, ws[:]...)
	m = append(m, as[:]...)
	m = binary.BigEndian.AppendUint64(m, version)
	return binary.BigEndian.AppendUint64(m, uint64(expiry))
}

// Sign fills in the signature of a request over body.
func Sign(req *Request, node []byte, priv ed25519.PrivateKey, body []byte) {
	pub := priv.Public().(ed25519.PublicKey)
	req.Key = append([]byte(nil), pub...)
	req.Size = int64(len(body))
	sum := sha256.Sum256(body)
	req.Sum = sum[:]
	req.Sig = ed25519.Sign(priv, message(req.Verb, node, pub, req.Name, req.Version, req.Expiry, sum))
}

// ObjectName is the name of a non-head object: the hex SHA-256 of its bytes.
func ObjectName(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

var errFrame = errors.New("pagestore: bad frame")

func writeHeader(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(b)))
	if _, err := w.Write(append(hdr[:], b...)); err != nil {
		return err
	}
	return nil
}

func readHeader(r io.Reader, v any) error {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || n > headerMax {
		return errFrame
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
