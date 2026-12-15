// Package calllog keeps a small diagnostic record of calls on this device:
// how each call went through its states, which kinds of path ICE found, which
// relay carried it, what failed and how long each step took. It exists so a
// call that would not connect can be understood afterwards from the device
// itself, without asking anybody to collect anything.
//
// It records call mechanics only. Never message content, keys, tokens,
// SDP, or network addresses: a candidate is recorded as its type and whether
// its address is private or public, a peer or call as a short keyed hash of
// its ID, under a key that lives only in memory for this run of the app.
// Sanitize is the boundary: every event, from the core or the page, passes
// through it, and what it does not know it drops.
//
// The log is bounded: at most Files files of MaxFileBytes each (calls.log,
// calls.log.1, calls.log.2), owner-only (0600), in the config directory.
package calllog

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	// FileName is the live file; older ones get .1 and .2.
	FileName = "calls.log"
	// Files is how many files are kept, the live one included.
	Files = 3
	// MaxFileBytes caps each file: about 5 MB in all.
	MaxFileBytes = 5 << 20 / Files
	// maxErr caps a sanitized error string.
	maxErr = 160
)

// Log is the on-disk call log. The zero of *Log (nil) records nothing.
type Log struct {
	mu   sync.Mutex
	dir  string
	f    *os.File
	size int64
	on   bool
	now  func() time.Time
}

// Open opens (creating if need be) the log in dir. on says whether it records;
// SetOn changes that later.
func Open(dir string, on bool) *Log {
	return &Log{dir: dir, on: on, now: time.Now}
}

// SetOn turns recording on or off. Off closes the file; what is on disk stays
// until it rotates away or the user deletes it (Clear).
func (l *Log) SetOn(on bool) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.on = on
	if !on && l.f != nil {
		_ = l.f.Close()
		l.f = nil
	}
}

// On reports whether it records.
func (l *Log) On() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.on
}

// Clear deletes every file of the log.
func (l *Log) Clear() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		_ = l.f.Close()
		l.f = nil
	}
	l.size = 0
	for i := 0; i < Files; i++ {
		if err := os.Remove(l.path(i)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (l *Log) path(i int) string {
	if i == 0 {
		return filepath.Join(l.dir, FileName)
	}
	return filepath.Join(l.dir, fmt.Sprintf("%s.%d", FileName, i))
}

// Record sanitizes one event and appends it, if the log is on and the event is
// one it knows. Never fails the caller: a log that cannot be written records
// nothing.
func (l *Log) Record(kind string, fields map[string]any) {
	if l == nil {
		return
	}
	ev, ok := Sanitize(kind, fields)
	if !ok {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.on {
		return
	}
	ev["t"] = l.now().UTC().Format("2006-01-02T15:04:05.000Z")
	line, err := json.Marshal(ev)
	if err != nil {
		return
	}
	line = append(line, '\n')
	if err := l.openLocked(); err != nil {
		return
	}
	if l.size > 0 && l.size+int64(len(line)) > MaxFileBytes {
		l.rotateLocked()
		if err := l.openLocked(); err != nil {
			return
		}
	}
	n, _ := l.f.Write(line)
	l.size += int64(n)
}

func (l *Log) openLocked() error {
	if l.f != nil {
		return nil
	}
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(l.path(0), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	// A file made by something else, or before this rule, is made owner-only.
	_ = f.Chmod(0o600)
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.size = f, st.Size()
	return nil
}

func (l *Log) rotateLocked() {
	_ = l.f.Close()
	l.f = nil
	_ = os.Remove(l.path(Files - 1))
	for i := Files - 2; i >= 0; i-- {
		_ = os.Rename(l.path(i), l.path(i+1))
	}
	l.size = 0
}

// ---- the boundary -----------------------------------------------------------

// kinds are the events the log knows.
var kinds = map[string]bool{
	"call.start":    true, // this side rings, joins or answers
	"call.end":      true, // this side's call is over (reason)
	"pc.new":        true, // a peer connection is made (policy, relay known)
	"pc.state":      true, // connectionState changed
	"ice.state":     true, // iceConnectionState changed
	"ice.gather":    true, // iceGatheringState changed
	"ice.restart":   true, // an ICE restart (why)
	"ice.candidate": true, // a candidate of ours or theirs: type, protocol, net class
	"pair":          true, // the selected pair once connected
	"signal":        true, // an offer or answer sent or taken
	"signal.fail":   true, // a signal not sent or not applied
	"relay":         true, // the member relay asked for, granted, refused or absent
	"beat":          true, // the seat's beat lost or refused
	"media":         true, // first audio in, or none after a while
	"error":         true, // anything else that went wrong
}

var (
	tokenRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	// What must never reach the file, wherever it hides in an error string.
	ipv4Re      = regexp.MustCompile(`\b\d{1,3}(\.\d{1,3}){3}(:\d+)?\b`)
	ipv6Re      = regexp.MustCompile(`\[?\b[0-9a-fA-F]{0,4}(:[0-9a-fA-F]{0,4}){2,7}\]?(:\d+)?`)
	multiaddrRe = regexp.MustCompile(`/(ip4|ip6|dns|dns4|dns6|dnsaddr|tcp|udp|p2p|quic-v1|ws|wss|tls|p2p-circuit)(/[^\s,;"')]*)?`)
	urlRe       = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*:(//)?[^\s,;"')]+@?[^\s,;"')]*`)
	longRe      = regexp.MustCompile(`[A-Za-z0-9+/=_\-]{20,}`)
	// Any dotted name ending in letters: a host name, or something that may be
	// one. Over-redacting a Go identifier ("context.Canceled") costs little.
	hostRe = regexp.MustCompile(`\b[a-zA-Z0-9-]+(\.[a-zA-Z0-9-]+)*\.[a-zA-Z]{2,24}\b`)
)

// enums are the fields whose value must be one of a fixed set.
var enums = map[string]map[string]bool{
	"cand":     set("host", "srflx", "prflx", "relay"),
	"local":    set("host", "srflx", "prflx", "relay"),
	"remote":   set("host", "srflx", "prflx", "relay"),
	"proto":    set("udp", "tcp", "tls"),
	"relayVia": set("udp", "tcp", "tls"),
	"net":      set("private", "public", "loopback", "mdns", "relay", "unknown"),
	"localNet": set("private", "public", "loopback", "mdns", "relay", "unknown"),
	"farNet":   set("private", "public", "loopback", "mdns", "relay", "unknown"),
	"side":     set("ours", "theirs"),
	"room":     set("dm", "group", "channel"),
	"policy":   set("all", "relay"),
	"dir":      set("sent", "taken"),
	"what":     set("offer", "answer", "candidate", "restart", "bye"),
}

// tokens are short state words: "connected", "checking", "glare", "no-route".
var tokens = set("state", "reason", "why", "result", "role", "client")

// numbers are durations in ms and counts.
var numbers = set("ms", "n", "tries", "bytes", "peers")

// flags are booleans.
var flags = set("circuit", "relayKnown", "video", "share", "restart", "polite")

// ids are hashed before they are written.
var ids = set("peer", "call", "relayPeer")

func set(xs ...string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

// Sanitize turns an event into what may be written, or reports false for an
// event the log does not know. Fields it does not know are dropped, and so is
// a known field whose value is not of its kind.
func Sanitize(kind string, fields map[string]any) (map[string]any, bool) {
	if !kinds[kind] {
		return nil, false
	}
	out := map[string]any{"ev": kind}
	for k, v := range fields {
		switch {
		case enums[k] != nil:
			if s, ok := v.(string); ok && enums[k][s] {
				out[k] = s
			}
		case tokens[k]:
			if s, ok := v.(string); ok && tokenRe.MatchString(s) {
				out[k] = s
			}
		case numbers[k]:
			if f, ok := toFloat(v); ok && f >= 0 && f < 1e12 && !math.IsNaN(f) {
				out[k] = math.Round(f)
			}
		case flags[k]:
			if b, ok := v.(bool); ok {
				out[k] = b
			}
		case ids[k]:
			if s, ok := v.(string); ok && s != "" {
				out[k] = Tag(s)
			}
		case k == "err":
			if s, ok := v.(string); ok {
				out[k] = CleanErr(s)
			}
		}
	}
	return out, true
}

// tagKey keys Tag. It is drawn at start and never written, so the file says
// which lines are about the same peer or call within one run of the app and
// nothing else (review 37, B2). Under the fixed key it had before, anyone who
// read the file could hash a peer ID they already knew and find every call
// this device had with that person, and when.
var tagKey = newTagKey()

func newTagKey() []byte {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		panic("calllog: no randomness for the tag key: " + err.Error())
	}
	return k
}

// Tag is the short stand-in for an ID: enough to follow one peer or call
// through the log during this run, not the ID itself, and not a value anyone
// can compute from the ID.
func Tag(id string) string {
	m := hmac.New(sha256.New, tagKey)
	m.Write([]byte(id))
	return hex.EncodeToString(m.Sum(nil)[:4])
}

// CleanErr strips addresses, URLs, host names and anything token-like from an
// error string, and caps its length.
func CleanErr(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	s = urlRe.ReplaceAllString(s, "<url>")
	s = multiaddrRe.ReplaceAllString(s, "<addr>")
	s = ipv4Re.ReplaceAllString(s, "<ip>")
	s = ipv6Re.ReplaceAllStringFunc(s, func(m string) string {
		// "a::b" style needs at least one hex digit to be an address rather
		// than prose with colons in it ("error: x: y" never matches: no hex
		// run between two colons).
		if strings.Count(m, ":") >= 2 && strings.ContainsAny(m, "0123456789abcdefABCDEF") {
			return "<ip>"
		}
		return m
	})
	s = hostRe.ReplaceAllString(s, "<host>")
	s = longRe.ReplaceAllString(s, "<redacted>")
	if len(s) > maxErr {
		s = s[:maxErr]
		for !utf8Valid(s) {
			s = s[:len(s)-1]
		}
		s += "…"
	}
	return s
}

func utf8Valid(s string) bool { return strings.ToValidUTF8(s, "\x00") == s }

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}
