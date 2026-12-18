package discordnet

import (
	"context"
	"errors"
	"net"
	"regexp"
	"slices"

	"github.com/ZahakJ/concord/internal/discord"
	"github.com/ZahakJ/concord/internal/mirror"
)

// What the wizard asks of a token (docs/DISCORD-BRIDGE.md 9.2, as built in
// S8): who the bot is, whether Message Content Intent is on, and which
// servers it is in. This runs in the bridge process only, like every other
// line that holds a token.

// Token is a bot token (discord.Token), named here so the bridge command
// need not import the Discord client.
type Token = discord.Token

// InvitePermissions is what the invite link asks for: View Channels and
// Read Message History, and nothing that can write (9.2, step 4).
const InvitePermissions = 1<<10 | 1<<16 // 66560

// Server is one Discord server the bot is in.
type Server struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Icon string `json:"icon,omitempty"` // the icon's hash on Discord's CDN
}

// Probe is what a token tells about its bot.
type Probe struct {
	Name    string   `json:"name"`
	AppID   string   `json:"appId"`
	Content bool     `json:"content"` // Message Content Intent is on
	Servers []Server `json:"servers"`
	Invite  string   `json:"invite"` // the link that adds the bot to a server
}

// InviteURL is the link that adds the application's bot to a server the
// owner chooses on Discord, with exactly InvitePermissions.
func InviteURL(appID string) string {
	if !snowflakeRe.MatchString(appID) {
		return ""
	}
	return "https://discord.com/oauth2/authorize?client_id=" + appID + "&permissions=66560&scope=bot"
}

var snowflakeRe = regexp.MustCompile(`^[0-9]{17,20}$`)

type prober interface {
	Me(ctx context.Context) (*discord.User, error)
	MyApplication(ctx context.Context) (*discord.Application, error)
	MyGuilds(ctx context.Context) ([]discord.Guild, error)
}

// ProbeToken asks Discord about tok's bot. Its errors carry a code of
// SetupProblem's.
func ProbeToken(ctx context.Context, tok Token) (Probe, error) {
	c, err := discord.New(tok)
	if err != nil {
		return Probe{}, err
	}
	c.SetLogger(func(string, ...any) {})
	return probe(ctx, c)
}

func probe(ctx context.Context, c prober) (Probe, error) {
	u, err := c.Me(ctx)
	if err != nil {
		return Probe{}, err
	}
	app, err := c.MyApplication(ctx)
	if err != nil {
		return Probe{}, err
	}
	gs, err := c.MyGuilds(ctx)
	if err != nil {
		return Probe{}, err
	}
	p := Probe{Name: u.Username, AppID: app.ID, Content: app.ContentIntent(), Invite: InviteURL(app.ID), Servers: []Server{}}
	if u.GlobalName != "" {
		p.Name = u.GlobalName
	}
	for _, g := range gs {
		p.Servers = append(p.Servers, Server{ID: g.ID, Name: g.Name, Icon: g.Icon})
	}
	return p, nil
}

// ErrUnauthorized: Discord refused the token (discord.ErrUnauthorized).
var ErrUnauthorized = discord.ErrUnauthorized

// ErrNotInServer: the bot is not in the server asked for.
var ErrNotInServer = errors.New("discordnet: the bot is not in that server")

// ServerRooms lists the channels of space, one of the servers p found the
// bot in. A server the bot is not in is refused before anything is asked.
func ServerRooms(ctx context.Context, tok Token, p Probe, space string) (mirror.Space, error) {
	if !slices.ContainsFunc(p.Servers, func(s Server) bool { return s.ID == space }) {
		return mirror.Space{}, ErrNotInServer
	}
	a, err := New(tok, space, nil)
	if err != nil {
		return mirror.Space{}, err
	}
	return a.Describe(ctx)
}

// SetupProblem names what went wrong with a token as the wizard words it
// (9.2's table): "token-shape", "token-app-id", "token-secret",
// "token-user", "token-invalid", "not-in-server", "network" or
// "unexpected". pasted is what was pasted, read only for its shape when it
// did not parse; it is never repeated.
func SetupProblem(err error, pasted string) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, discord.ErrTokenShape):
		switch {
		case appIDRe.MatchString(pasted):
			return "token-app-id"
		case secretRe.MatchString(pasted):
			return "token-secret"
		}
		return "token-shape"
	case errors.Is(err, discord.ErrUserToken):
		return "token-user"
	case errors.Is(err, discord.ErrUnauthorized):
		return "token-invalid"
	case errors.Is(err, ErrNotInServer):
		return "not-in-server"
	}
	var ne net.Error
	var oe *net.OpError
	var de *net.DNSError
	if errors.As(err, &ne) || errors.As(err, &oe) || errors.As(err, &de) || errors.Is(err, context.DeadlineExceeded) {
		return "network"
	}
	return "unexpected"
}

var (
	// An application id: digits alone.
	appIDRe = regexp.MustCompile(`^\s*[0-9]{17,20}\s*$`)
	// A client secret: 32 characters of base64url, no dots.
	secretRe = regexp.MustCompile(`^\s*[A-Za-z0-9_-]{32}\s*$`)
)
