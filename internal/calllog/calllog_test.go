package calllog

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Secrets of every kind the call path handles, offered to the log in every
// field and in error strings. None may reach the file.
var secrets = []string{
	"192.168.1.23",
	"203.0.113.77:51234",
	"2001:db8::1",
	"fe80::1c2b:3aff:fe4d:5e6f",
	"[2001:db8:85a3::8a2e:370:7334]:443",
	"/ip4/10.0.0.5/tcp/4001/p2p/12D3KooWCzonwxmETSLwgDY9JAe9WczUHssnYTrSpCqkp6UXZg1q",
	"/dns/concord-rdv-zahak.fly.dev/tcp/443/tls/ws",
	"12D3KooWCzonwxmETSLwgDY9JAe9WczUHssnYTrSpCqkp6UXZg1q",
	"turn:127.0.0.1:40123?transport=tcp",
	"https://user:pass@example.com/path?token=abc",
	"a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0",     // a hex key
	"Zm9vYmFyYmF6cXV4cXV1eGNvcmdlZ3JhdWx0Z2FycGx5", // base64
	"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abc",     // a JWT-like token
	"5b0e9a3c-1f4e-4c55-9d8e-1a2b3c4d5e6f.local",   // an mDNS candidate name
	"brahmas-iphone.home",
}

// Prose (a message's text) cannot be told from an error's own words, so the
// guarantee for it is that no field but err takes free text, and err is only
// ever given errors from the call path, never content.
func TestSanitizeTakesNoProseOutsideErr(t *testing.T) {
	const text = "hello, this is the message text"
	fields := map[string]any{}
	for _, k := range []string{"state", "reason", "why", "result", "role", "client", "cand", "net", "room", "content", "body", "text", "msg", "message", "name", "label", "topic"} {
		fields[k] = text
	}
	ev, _ := Sanitize("error", fields)
	if line := flatten(ev); strings.Contains(line, "message") || strings.Contains(line, "hello") {
		t.Fatalf("prose reached the log: %s", line)
	}
}

func TestSanitizeLetsNoSecretThrough(t *testing.T) {
	for _, sec := range secrets {
		fields := map[string]any{
			"err": "dial " + sec + " failed: " + sec,
			// Known fields given values not of their kind.
			"state": sec, "reason": sec, "cand": sec, "net": sec, "proto": sec,
			"ms": sec, "circuit": sec,
			// Fields the log does not know at all.
			"address": sec, "sdp": "v=0\r\nc=IN IP4 " + sec, "candidate": "candidate:1 1 udp 2122260223 " + sec + " 5000 typ host",
			"content": sec, "token": sec, "key": sec, "url": sec, "relayURL": sec, "username": sec, "credential": sec,
			// IDs are hashed.
			"peer": sec, "call": sec,
		}
		ev, ok := Sanitize("error", fields)
		if !ok {
			t.Fatal("error events are known")
		}
		line := flatten(ev)
		for _, part := range secretParts(sec) {
			if strings.Contains(line, part) {
				t.Errorf("secret part %q of %q reached the log: %s", part, sec, line)
			}
		}
	}
}

// secretParts are the pieces of a secret that must not appear: the whole, and
// any long or address-like run within it.
func secretParts(sec string) []string {
	parts := []string{sec}
	for _, p := range strings.FieldsFunc(sec, func(r rune) bool { return strings.ContainsRune("/,?&=@ []", r) }) {
		if len(p) >= 6 || strings.Count(p, ".") >= 3 || strings.Count(p, ":") >= 2 {
			if p != "tcp" && p != "transport" && p != "local" && p != "failed" {
				parts = append(parts, p)
			}
		}
	}
	return parts
}

func flatten(ev map[string]any) string {
	var b strings.Builder
	for k, v := range ev {
		b.WriteString(k)
		b.WriteString("=")
		switch x := v.(type) {
		case string:
			b.WriteString(x)
		default:
			b.WriteString(strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(stringOf(x), "\n", " "), "\r", " ")))
		}
		b.WriteString(" ")
	}
	return b.String()
}

func stringOf(v any) string {
	switch x := v.(type) {
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		return "n"
	}
	return "?"
}

func TestSanitizeKeepsTheMechanics(t *testing.T) {
	ev, ok := Sanitize("pair", map[string]any{
		"local": "relay", "remote": "relay", "proto": "udp", "relayVia": "tcp",
		"localNet": "relay", "farNet": "public", "ms": 1517.6, "circuit": true,
		"state": "connected", "peer": "12D3KooWCzonwxmETSLwgDY9JAe9WczUHssnYTrSpCqkp6UXZg1q",
	})
	if !ok {
		t.Fatal("pair events are known")
	}
	want := map[string]any{"ev": "pair", "local": "relay", "remote": "relay", "proto": "udp", "relayVia": "tcp", "localNet": "relay", "farNet": "public", "ms": 1518.0, "circuit": true, "state": "connected"}
	for k, v := range want {
		if ev[k] != v {
			t.Errorf("%s = %v, want %v", k, ev[k], v)
		}
	}
	if p, _ := ev["peer"].(string); len(p) != 8 || p == "" {
		t.Errorf("peer tag = %q, want 8 hex digits", p)
	}
	if Tag("a") == Tag("b") || Tag("a") != Tag("a") {
		t.Error("tags must be stable and distinct")
	}
	if _, ok := Sanitize("chat.message", map[string]any{"state": "x"}); ok {
		t.Error("an unknown event kind was accepted")
	}
	if got := CleanErr("net: reach signal peer: net: peer was unreachable a moment ago"); got != "net: reach signal peer: net: peer was unreachable a moment ago" {
		t.Errorf("plain prose was changed: %q", got)
	}
	if got := CleanErr(strings.Repeat("x ", 200)); len(got) > maxErr+len("…") {
		t.Errorf("error not capped: %d bytes", len(got))
	}
}

func TestLogIsOwnerOnlyBoundedAndRotates(t *testing.T) {
	dir := t.TempDir()
	// A file left world-readable by something else is made owner-only.
	if err := os.WriteFile(filepath.Join(dir, FileName), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	l := Open(dir, true)
	big := map[string]any{"err": strings.Repeat("word ", 30), "state": "checking"}
	for i := 0; i < 40000; i++ {
		l.Record("error", big)
	}
	var total int64
	for i := 0; i < Files+2; i++ {
		st, err := os.Stat(l.path(i))
		if i >= Files {
			if err == nil {
				t.Errorf("file %d exists: only %d are kept", i, Files)
			}
			continue
		}
		if err != nil {
			t.Fatalf("file %d: %v", i, err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Errorf("file %d has mode %v, want 0600", i, st.Mode().Perm())
		}
		if st.Size() > MaxFileBytes {
			t.Errorf("file %d is %d bytes, over %d", i, st.Size(), MaxFileBytes)
		}
		total += st.Size()
	}
	if total > Files*MaxFileBytes {
		t.Errorf("log is %d bytes in all", total)
	}
	// Every line is a whole JSON object.
	f, _ := os.Open(l.path(0))
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if !strings.HasPrefix(sc.Text(), "{") || !strings.HasSuffix(sc.Text(), "}") {
			t.Fatalf("torn line: %q", sc.Text())
		}
	}
}

func TestLogOffRecordsNothingAndClearRemovesIt(t *testing.T) {
	dir := t.TempDir()
	l := Open(dir, false)
	l.Record("call.start", map[string]any{"room": "dm"})
	if _, err := os.Stat(filepath.Join(dir, FileName)); !os.IsNotExist(err) {
		t.Fatal("a log that is off wrote a file")
	}
	l.SetOn(true)
	l.Record("call.start", map[string]any{"room": "dm"})
	if _, err := os.Stat(filepath.Join(dir, FileName)); err != nil {
		t.Fatal("a log that is on wrote nothing")
	}
	if err := l.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, FileName)); !os.IsNotExist(err) {
		t.Fatal("Clear left the file")
	}
	var nilLog *Log
	nilLog.Record("call.start", nil) // a nil log records nothing and does not panic
}

// Review 37, B2. The file sits beside the encrypted store in plain text, so
// what it says about a peer must not be testable by someone who already knows
// the peer's ID: a tag is keyed with a secret that is never written, and a
// new start draws a new one. Lines of one run still follow one peer.
func TestTagsCannotBeComputedFromAKnownID(t *testing.T) {
	const peerID = "12D3KooWCzonwxmETSLwgDY9JAe9WczUHssnYTrSpCqkp6UXZg1q"
	fixed := sha256.Sum256([]byte("concord-calllog\x00" + peerID))
	if Tag(peerID) == hex.EncodeToString(fixed[:4]) {
		t.Fatal("a peer's tag is the unkeyed hash of its ID: whoever reads the file can look a person up")
	}
	if Tag(peerID) != Tag(peerID) {
		t.Fatal("a peer's tag changed within one run")
	}
	this := Tag(peerID)
	old := tagKey
	t.Cleanup(func() { tagKey = old })
	tagKey = newTagKey() // the next start
	if Tag(peerID) == this {
		t.Fatal("a peer's tag is the same after a restart: the key is not drawn per run")
	}
	dir := t.TempDir()
	l := Open(dir, true)
	l.Record("call.start", map[string]any{"peer": peerID, "call": "call-1", "role": "caller"})
	raw, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), hex.EncodeToString(fixed[:4])) || strings.Contains(string(raw), peerID) {
		t.Fatalf("the file names the peer: %s", raw)
	}
}
