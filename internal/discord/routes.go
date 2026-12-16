package discord

import (
	"context"
	"errors"
	"net/url"
	"strconv"
)

// The REST routes the bridge reads (sections 4, 5, 9.2). Every id is checked
// before it goes into a path, so nothing from a caller or from Discord can
// change which route a request is.

var errBadID = errors.New("discord: not a Discord id")

func ids(xs ...string) error {
	for _, x := range xs {
		if !snowflake(x) {
			return errBadID
		}
	}
	return nil
}

// Me returns the bot's own account, and refuses a personal account's token:
// Discord answers /users/@me for a user token sent as a bot's only if the
// token is one, so the bot flag decides it (11, TestUserTokenRefused).
func (c *Client) Me(ctx context.Context) (*User, error) {
	var u User
	if err := c.do(ctx, req{method: "GET", route: "GET /users/@me", path: "/users/@me"}, &u); err != nil {
		return nil, err
	}
	if !u.Bot {
		c.stop(ErrUserToken)
		return nil, ErrUserToken
	}
	return &u, nil
}

// GatewayInfo is /gateway/bot: where to connect and how many identifies
// remain.
type GatewayInfo struct {
	URL    string `json:"url"`
	Shards int    `json:"shards"`
	Limit  struct {
		Total          int `json:"total"`
		Remaining      int `json:"remaining"`
		ResetAfter     int `json:"reset_after"` // milliseconds
		MaxConcurrency int `json:"max_concurrency"`
	} `json:"session_start_limit"`
}

func (g *GatewayInfo) validate() error {
	if !text(g.URL, maxURL) || g.Shards < 0 || g.Limit.Remaining < 0 || g.Limit.ResetAfter < 0 {
		return shapeErr("gateway info")
	}
	return nil
}

// GatewayBot asks where to connect.
func (c *Client) GatewayBot(ctx context.Context) (*GatewayInfo, error) {
	var g GatewayInfo
	if err := c.do(ctx, req{method: "GET", route: "GET /gateway/bot", path: "/gateway/bot"}, &g); err != nil {
		return nil, err
	}
	return &g, nil
}

// Guild returns a server.
func (c *Client) Guild(ctx context.Context, guildID string) (*Guild, error) {
	if err := ids(guildID); err != nil {
		return nil, err
	}
	var g Guild
	if err := c.do(ctx, req{method: "GET", route: "GET /guilds/{g}", major: guildID, path: "/guilds/" + guildID}, &g); err != nil {
		return nil, err
	}
	return &g, nil
}

// GuildChannels lists a server's channels and categories.
func (c *Client) GuildChannels(ctx context.Context, guildID string) ([]Channel, error) {
	if err := ids(guildID); err != nil {
		return nil, err
	}
	var l list[Channel, *Channel]
	err := c.do(ctx, req{method: "GET", route: "GET /guilds/{g}/channels", major: guildID, path: "/guilds/" + guildID + "/channels"}, &l)
	return l, err
}

// GuildRoles lists a server's roles.
func (c *Client) GuildRoles(ctx context.Context, guildID string) ([]Role, error) {
	if err := ids(guildID); err != nil {
		return nil, err
	}
	var l list[Role, *Role]
	err := c.do(ctx, req{method: "GET", route: "GET /guilds/{g}/roles", major: guildID, path: "/guilds/" + guildID + "/roles"}, &l)
	return l, err
}

// GuildEmojis lists a server's custom emoji.
func (c *Client) GuildEmojis(ctx context.Context, guildID string) ([]Emoji, error) {
	if err := ids(guildID); err != nil {
		return nil, err
	}
	var l list[Emoji, *Emoji]
	err := c.do(ctx, req{method: "GET", route: "GET /guilds/{g}/emojis", major: guildID, path: "/guilds/" + guildID + "/emojis"}, &l)
	return l, err
}

// GuildMember returns one member.
func (c *Client) GuildMember(ctx context.Context, guildID, userID string) (*Member, error) {
	if err := ids(guildID, userID); err != nil {
		return nil, err
	}
	var m Member
	if err := c.do(ctx, req{method: "GET", route: "GET /guilds/{g}/members/{u}", major: guildID, path: "/guilds/" + guildID + "/members/" + userID}, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// GuildMembers pages through members after a user id ("" from the start).
func (c *Client) GuildMembers(ctx context.Context, guildID, after string, limit int) ([]Member, error) {
	if err := ids(guildID); err != nil {
		return nil, err
	}
	if after != "" && !snowflake(after) {
		return nil, errBadID
	}
	q := url.Values{"limit": {strconv.Itoa(clampInt(limit, 1, 1000))}}
	if after != "" {
		q.Set("after", after)
	}
	var l list[Member, *Member]
	err := c.do(ctx, req{method: "GET", route: "GET /guilds/{g}/members", major: guildID, path: "/guilds/" + guildID + "/members", query: q}, &l)
	return l, err
}

// threadList is the answer of the thread listing routes.
type threadList struct {
	Threads list[Channel, *Channel] `json:"threads"`
	HasMore bool                    `json:"has_more"`
}

func (t *threadList) validate() error { return t.Threads.validate() }

// ActiveThreads lists a server's active threads.
func (c *Client) ActiveThreads(ctx context.Context, guildID string) ([]Channel, error) {
	if err := ids(guildID); err != nil {
		return nil, err
	}
	var t threadList
	err := c.do(ctx, req{method: "GET", route: "GET /guilds/{g}/threads/active", major: guildID, path: "/guilds/" + guildID + "/threads/active"}, &t)
	return t.Threads, err
}

// ArchivedThreads pages through a channel's public archived threads, newest
// first, before an ISO time ("" from now).
func (c *Client) ArchivedThreads(ctx context.Context, channelID, before string) ([]Channel, bool, error) {
	if err := ids(channelID); err != nil {
		return nil, false, err
	}
	q := url.Values{"limit": {"100"}}
	if before != "" {
		if !isoTime(before, true) {
			return nil, false, errBadID
		}
		q.Set("before", before)
	}
	var t threadList
	err := c.do(ctx, req{method: "GET", route: "GET /channels/{c}/threads/archived/public", major: channelID, path: "/channels/" + channelID + "/threads/archived/public", query: q}, &t)
	return t.Threads, t.HasMore, err
}

// Channel returns one channel or thread.
func (c *Client) Channel(ctx context.Context, channelID string) (*Channel, error) {
	if err := ids(channelID); err != nil {
		return nil, err
	}
	var ch Channel
	if err := c.do(ctx, req{method: "GET", route: "GET /channels/{c}", major: channelID, path: "/channels/" + channelID}, &ch); err != nil {
		return nil, err
	}
	return &ch, nil
}

// Messages returns up to limit (1 to 100) messages after a message id,
// oldest first. Discord answers newest first; the order is turned here.
func (c *Client) Messages(ctx context.Context, channelID, after string, limit int) ([]Message, error) {
	if err := ids(channelID, after); err != nil {
		return nil, err
	}
	q := url.Values{"after": {after}, "limit": {strconv.Itoa(clampInt(limit, 1, 100))}}
	var l list[Message, *Message]
	if err := c.do(ctx, req{method: "GET", route: "GET /channels/{c}/messages", major: channelID, path: "/channels/" + channelID + "/messages", query: q}, &l); err != nil {
		return nil, err
	}
	if len(l) > 100 {
		return nil, shapeErr("more messages than asked for")
	}
	for i, j := 0, len(l)-1; i < j; i, j = i+1, j-1 {
		l[i], l[j] = l[j], l[i]
	}
	return l, nil
}

// Message returns one message.
func (c *Client) Message(ctx context.Context, channelID, messageID string) (*Message, error) {
	if err := ids(channelID, messageID); err != nil {
		return nil, err
	}
	var m Message
	if err := c.do(ctx, req{method: "GET", route: "GET /channels/{c}/messages/{m}", major: channelID, path: "/channels/" + channelID + "/messages/" + messageID}, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// Pins lists a channel's pinned messages.
func (c *Client) Pins(ctx context.Context, channelID string) ([]Message, error) {
	if err := ids(channelID); err != nil {
		return nil, err
	}
	var l list[Message, *Message]
	err := c.do(ctx, req{method: "GET", route: "GET /channels/{c}/pins", major: channelID, path: "/channels/" + channelID + "/pins"}, &l)
	return l, err
}

func clampInt(v, lo, hi int) int {
	return max(lo, min(v, hi))
}

// Application is the bot's application: its id, which the invite link
// names, and its flags, which say whether the privileged intents are
// switched on in the Developer Portal (9.2, step 3).
type Application struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Flags int64  `json:"flags"`
	// Description is the application's, which is the bot's About me.
	Description string `json:"description"`
}

// maxAppDescription bounds the application's description as read.
const maxAppDescription = 4096

func (a *Application) validate() error {
	if !snowflake(a.ID) || !text(a.Name, maxName) || a.Flags < 0 || !text(a.Description, maxAppDescription) {
		return shapeErr("application")
	}
	return nil
}

// The application flags that say a privileged intent is on: the full
// grant, or the one an unverified bot in under 100 servers has.
const (
	appFlagMembers        = 1 << 14
	appFlagMembersLimited = 1 << 15
	appFlagContent        = 1 << 18
	appFlagContentLimited = 1 << 19
)

// ContentIntent reports whether Message Content Intent is on.
func (a *Application) ContentIntent() bool {
	return a.Flags&(appFlagContent|appFlagContentLimited) != 0
}

// MembersIntent reports whether Server Members Intent is on.
func (a *Application) MembersIntent() bool {
	return a.Flags&(appFlagMembers|appFlagMembersLimited) != 0
}

// MyApplication returns the bot's own application.
func (c *Client) MyApplication(ctx context.Context) (*Application, error) {
	var a Application
	if err := c.do(ctx, req{method: "GET", route: "GET /oauth2/applications/@me", path: "/oauth2/applications/@me"}, &a); err != nil {
		return nil, err
	}
	return &a, nil
}

// MyGuilds lists the servers the bot is in, at most 200: a bridge serves
// one, and the wizard lists them so the owner picks his instead of typing
// an id.
func (c *Client) MyGuilds(ctx context.Context) ([]Guild, error) {
	var l list[Guild, *Guild]
	q := url.Values{"limit": {"200"}}
	err := c.do(ctx, req{method: "GET", route: "GET /users/@me/guilds", path: "/users/@me/guilds", query: q}, &l)
	return l, err
}
