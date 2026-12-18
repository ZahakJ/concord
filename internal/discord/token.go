// Package discord is Concord's own client for Discord's bot gateway and the
// REST routes the bridge needs (docs/DISCORD-BRIDGE.md 10, 13 S2). It holds
// no Concord key and imports nothing of Concord's: it parses a third party's
// bytes with a secret in hand, so it is kept small, strict and alone. Only
// the bridge runner may import it (isolation_test.go), and the runner exists
// only in the bridge process, so a Concord that never connects a bridge
// never executes a line of it and never resolves a Discord host name.
package discord

import (
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
)

// Token is a bot token. Its value leaves this package only in the
// Authorization header of a request to Discord's API host and in the
// identify and resume frames on Discord's gateway (transport.go pins both).
// Every way of printing or encoding a Token gives a placeholder. It is an
// opaque handle: the value sits behind a pointer, so even where fmt cannot
// call its methods (a Token in another struct's unexported field) it prints
// an address, never the token.
type Token struct {
	p *tokenValue
}

type tokenValue struct{ s string }

// secret is the value, "" for the zero Token.
func (t Token) secret() string {
	if t.p == nil {
		return ""
	}
	return t.p.s
}

const tokenPlaceholder = "[discord token]"

var (
	// ErrTokenShape: not a bot token's shape. The value is never repeated.
	ErrTokenShape = errors.New("discord: that is not a bot token")
	// ErrUserToken: a personal account's token. Automating a user account is
	// against Discord's terms; the bridge discards one on sight (11).
	ErrUserToken = errors.New("discord: that is a personal account's token, not a bot's; use the token of the bridge's own application")
)

// tokenRe is a bot token's shape: three base64url parts, the first the
// application's id, the second a time, the third an HMAC. Discord has
// lengthened tokens before, so the bounds are loose; the shape is not.
var tokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{17,40}\.[A-Za-z0-9_-]{4,10}\.[A-Za-z0-9_-]{20,90}$`)

// ParseToken checks a pasted token's shape and returns it. A "Bot " prefix,
// which people copy along, is taken off. A token of a personal account's
// older "mfa." form is refused here; the newer form has a bot token's shape,
// and Client.Me refuses it once Discord says the account is not a bot.
func ParseToken(s string) (Token, error) {
	s = strings.TrimSpace(s)
	if len(s) > 4 && strings.EqualFold(s[:4], "bot ") {
		s = strings.TrimSpace(s[4:])
	}
	if strings.HasPrefix(s, "mfa.") {
		return Token{}, ErrUserToken
	}
	if !tokenRe.MatchString(s) {
		return Token{}, ErrTokenShape
	}
	return Token{p: &tokenValue{s: s}}, nil
}

// Valid reports whether t holds a token.
func (t Token) Valid() bool { return t.secret() != "" }

// Last4 is what the wizard may show of a token once it is stored (1.4).
func (t Token) Last4() string {
	v := t.secret()
	if len(v) < 4 {
		return ""
	}
	return "…" + v[len(v)-4:]
}

func (t Token) String() string   { return tokenPlaceholder }
func (t Token) GoString() string { return tokenPlaceholder }

// Format makes every fmt verb print the placeholder, %d and %x included,
// which would otherwise print the field.
func (t Token) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(tokenPlaceholder)) }

func (t Token) MarshalJSON() ([]byte, error) { return []byte(`"` + tokenPlaceholder + `"`), nil }
func (t Token) MarshalText() ([]byte, error) { return []byte(tokenPlaceholder), nil }
func (t Token) LogValue() slog.Value         { return slog.StringValue(tokenPlaceholder) }

// header is the Authorization value. The one place the token is read.
func (t Token) header() string { return "Bot " + t.secret() }

// tokenShapeRe finds anything of a token's shape in free text, bot tokens and
// both forms of a user's, so a token that reaches a message by any road is
// replaced (1.4: "the log redactor replaces anything of a token's shape").
// Webhook tokens (68 base64url characters after a webhook id in a URL) too.
var tokenShapeRe = regexp.MustCompile(`[A-Za-z0-9_-]{17,40}\.[A-Za-z0-9_-]{4,10}\.[A-Za-z0-9_-]{20,90}|mfa\.[A-Za-z0-9_-]{20,}|webhooks/[0-9]{1,20}/[A-Za-z0-9_-]{20,}`)

// Redact replaces anything of a token's shape in s. Every error message and
// log line this package makes passes through it, and the bridge's log writer
// runs the same function over everything it writes.
func Redact(s string) string {
	return tokenShapeRe.ReplaceAllStringFunc(s, func(m string) string {
		if strings.HasPrefix(m, "webhooks/") {
			i := strings.LastIndexByte(m, '/')
			return m[:i+1] + "[redacted]"
		}
		return "[redacted]"
	})
}

// redactWith is Redact plus the exact token, for text that might hold a
// token Discord or a proxy mangled out of shape.
func redactWith(s string, t *Token) string {
	if t != nil && t.secret() != "" {
		s = strings.ReplaceAll(s, t.secret(), "[redacted]")
	}
	return Redact(s)
}

// clip caps text from a remote at n bytes, on a rune boundary.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && s[len(s)-1]&0xC0 == 0x80 {
		s = s[:len(s)-1]
	}
	if len(s) > 0 && s[len(s)-1] >= 0xC0 {
		s = s[:len(s)-1]
	}
	return s + "…"
}
