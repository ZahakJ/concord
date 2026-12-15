// Package hostproto is what the desktop app and the bridge child it starts
// say to each other over the child's stdin and stdout (docs/DISCORD-BRIDGE.md
// 1.1, as built in S8), and the connect line a bridge on another machine
// prints for the wizard. It holds no Discord code: both sides import it, and
// the side holding the owner's account never imports more than this.
package hostproto

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

// ChildFlag is the argument that starts the binary as a bridge child.
const ChildFlag = "--bridge-child"

// ExitTokenRefused is the child's exit status when Discord refuses the
// stored token: the app waits for a new one instead of starting it again.
const ExitTokenRefused = 3

// MaxLine bounds one line either way.
const MaxLine = 1 << 20

// Hello is the first line the parent writes: the child's passphrase, which
// the owner's store keeps, and the rendezvous to use.
type Hello struct {
	Pass      string   `json:"pass"`
	Bootstrap []string `json:"bootstrap,omitempty"`
}

// Request is a line from the parent after the hello.
type Request struct {
	ID int    `json:"id"`
	Op string `json:"op"` // "check", "servers", "rooms", "keep", "forget"
	// Token is the pasted bot token, on "check" only. It is held in the
	// child's memory until "keep" seals it in the child's store.
	Token  string `json:"token,omitempty"`
	Space  string `json:"space,omitempty"`  // "rooms"
	Invite string `json:"invite,omitempty"` // "keep": the guild's invite code
}

// Server is a Discord server the bot is in.
type Server struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Icon string `json:"icon,omitempty"`
}

// Probe is what a token told about its bot.
type Probe struct {
	Name    string   `json:"name"`
	AppID   string   `json:"appId"`
	Content bool     `json:"content"`
	Servers []Server `json:"servers"`
	Invite  string   `json:"invite"`
}

// Room is one channel of the server, as the wizard lists it.
type Room struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Kind    string   `json:"kind"` // "text", "announcement", "forum"; "" not carried
	Private bool     `json:"private,omitempty"`
	Tags    []string `json:"tags,omitempty"`
}

// Event is a line from the child: "ready" once, "reply" to a request,
// "run" when the mirror's state in this process changes.
type Event struct {
	T     string `json:"t"`
	ID    int    `json:"id,omitempty"`
	OK    bool   `json:"ok,omitempty"`
	Error string `json:"error,omitempty"` // a problem code, never free text
	// ready
	Fpr      string `json:"fpr,omitempty"`
	HasToken bool   `json:"hasToken,omitempty"`
	Last4    string `json:"last4,omitempty"`
	// reply
	Probe *Probe `json:"probe,omitempty"`
	Rooms []Room `json:"rooms,omitempty"`
	// run: "waiting" (for the owner's policy), "running", "stopped"
	State string `json:"state,omitempty"`
}

// Connect is what a bridge on another machine tells the wizard, as one
// line the owner pastes: who it is, and the server and channels its bot
// sees. It grants nothing: the wizard checks the bridge is a bot member of
// the guild, and the owner chooses and signs.
type Connect struct {
	Bridge    string `json:"bridge"` // fingerprint
	Bot       string `json:"bot"`
	Space     string `json:"space"`
	SpaceName string `json:"spaceName"`
	Rooms     []Room `json:"rooms"`
}

const connectPrefix = "concord-bridge:"

var (
	snowflakeRe = regexp.MustCompile(`^[0-9]{17,20}$`)
	fprRe       = regexp.MustCompile(`^[A-Za-z0-9 ]{16,80}$`)
)

// EncodeConnect writes the connect line.
func EncodeConnect(c Connect) (string, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	return connectPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// ErrConnect: not a connect line.
var ErrConnect = errors.New("that isn't the line the bridge printed")

// DecodeConnect reads a connect line and checks its shape.
func DecodeConnect(s string) (Connect, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, connectPrefix) || len(s) > MaxLine {
		return Connect{}, ErrConnect
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(s, connectPrefix))
	if err != nil {
		return Connect{}, ErrConnect
	}
	var c Connect
	if json.Unmarshal(b, &c) != nil || !fprRe.MatchString(c.Bridge) || !snowflakeRe.MatchString(c.Space) ||
		len(c.SpaceName) > 256 || len(c.Bot) > 256 || len(c.Rooms) > 1000 {
		return Connect{}, ErrConnect
	}
	for _, r := range c.Rooms {
		if !snowflakeRe.MatchString(r.ID) || len(r.Name) > 256 || len(r.Tags) > 64 {
			return Connect{}, ErrConnect
		}
	}
	return c, nil
}
