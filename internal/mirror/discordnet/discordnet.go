// Package discordnet is the Discord adapter of the bridge runner
// (docs/DISCORD-BRIDGE.md 10): it turns internal/discord's gateway and REST
// into the runner's neutral events. With the runner it is the only importer
// of internal/discord, and it runs only in the bridge process.
package discordnet

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/discord"
	"github.com/ZahakJ/concord/internal/mirror"
)

// Discord's message types the mirror carries: an ordinary message and a
// reply. Joins, pins, boosts and the rest are notices of Discord's own.
const (
	typeDefault = 0
	typeReply   = 19
)

// intents is what the text mirror reads: guilds (channels), messages and
// their content. Members and reactions join with later slices.
const intents = discord.IntentGuilds | discord.IntentGuildMessages | discord.IntentMessageContent

// client is the part of *discord.Client the adapter uses.
type client interface {
	Me(ctx context.Context) (*discord.User, error)
	Guild(ctx context.Context, guildID string) (*discord.Guild, error)
	GuildChannels(ctx context.Context, guildID string) ([]discord.Channel, error)
	Channel(ctx context.Context, channelID string) (*discord.Channel, error)
	Messages(ctx context.Context, channelID, after string, limit int) ([]discord.Message, error)
	Message(ctx context.Context, channelID, messageID string) (*discord.Message, error)
	GuildRoles(ctx context.Context, guildID string) ([]discord.Role, error)
	Stream(ctx context.Context, intents discord.Intents, sink func(discord.Event), gap func()) error
}

// FileHosts are the hosts Discord serves attachments from (6.2). Files are
// fetched from these and no others, by a client that holds no token.
var FileHosts = []string{"cdn.discordapp.com", "media.discordapp.net"}

// Adapter is the Discord network for one Discord server.
type Adapter struct {
	c     client
	files fetcher
	space string
	logf  func(string, ...any)

	mu       sync.Mutex
	self     string            // the bot's own user id
	channels map[string]string // channel id -> name, for <#id>
}

// New is the adapter for the Discord server space, holding tok.
func New(tok discord.Token, space string, logf func(string, ...any)) (*Adapter, error) {
	c, err := discord.New(tok)
	if err != nil {
		return nil, err
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	c.SetLogger(logf)
	return newAdapter(c, space, logf), nil
}

func newAdapter(c client, space string, logf func(string, ...any)) *Adapter {
	return &Adapter{c: c, files: mirror.NewDownloader(FileHosts), space: space, logf: logf, channels: map[string]string{}}
}

func (a *Adapter) Network() string { return "discord" }

func (a *Adapter) Caps() mirror.Caps {
	return mirror.Caps{History: true, Edits: true, Deletes: true, MaxText: 2000}
}

// problem is a fatal error with its code of 9.5.
type problem struct {
	code mirror.Problem
	err  error
}

func (p problem) Error() string           { return p.err.Error() }
func (p problem) Unwrap() error           { return p.err }
func (p problem) Problem() mirror.Problem { return p.code }

func classify(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, discord.ErrUnauthorized), errors.Is(err, discord.ErrUserToken):
		return problem{"token-invalid", err}
	case errors.Is(err, discord.ErrGatewayFatal):
		// 4013/4014: an intent the application was not granted.
		return problem{"intent-content", err}
	}
	return err
}

// Check asks who the bot is and whether it can see the server.
func (a *Adapter) Check(ctx context.Context) ([]mirror.Problem, error) {
	if _, err := a.me(ctx); err != nil {
		if p, ok := classify(err).(problem); ok {
			return []mirror.Problem{p.code}, nil
		}
		return nil, err
	}
	if _, err := a.c.Guild(ctx, a.space); err != nil {
		var api *discord.APIError
		if errors.As(err, &api) && (api.Status == 403 || api.Status == 404) {
			return []mirror.Problem{"no-access"}, nil
		}
		return nil, classify(err)
	}
	return nil, nil
}

func (a *Adapter) me(ctx context.Context) (string, error) {
	a.mu.Lock()
	self := a.self
	a.mu.Unlock()
	if self != "" {
		return self, nil
	}
	u, err := a.c.Me(ctx)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	a.self = u.ID
	a.mu.Unlock()
	return u.ID, nil
}

// Describe lists the server's channels.
func (a *Adapter) Describe(ctx context.Context) (mirror.Space, error) {
	g, err := a.c.Guild(ctx, a.space)
	if err != nil {
		return mirror.Space{}, classify(err)
	}
	chs, err := a.c.GuildChannels(ctx, a.space)
	if err != nil {
		return mirror.Space{}, classify(err)
	}
	// What the server's everyone role may do before any channel's
	// overwrites (review 25, G3). Unknown, every channel counts as private.
	var everyone uint64
	everyoneKnown := false
	if roles, err := a.c.GuildRoles(ctx, a.space); err == nil {
		for _, r := range roles {
			if r.ID == a.space {
				if v, err := strconv.ParseUint(r.Permissions, 10, 64); err == nil {
					everyone, everyoneKnown = v, true
				}
			}
		}
	} else {
		a.logf("discordnet: roles: %v", err)
	}
	sp := mirror.Space{ID: g.ID, Name: g.Name}
	a.mu.Lock()
	for _, ch := range chs {
		a.channels[ch.ID] = ch.Name
		sp.Rooms = append(sp.Rooms, mirror.Room{ID: mirror.RoomID(ch.ID), Name: ch.Name, Kind: roomKind(ch.Type), Private: private(ch, a.space, everyone, everyoneKnown)})
	}
	a.mu.Unlock()
	return sp, nil
}

// Latest is the channel's newest message, or the channel's own id (older
// than any message in it) when it has none.
func (a *Adapter) Latest(ctx context.Context, room mirror.RoomID) (mirror.Cursor, error) {
	ch, err := a.c.Channel(ctx, string(room))
	if err != nil {
		return "", classify(err)
	}
	if ch.GuildID != a.space {
		return "", fmt.Errorf("discordnet: channel %s is not in the server", room)
	}
	if ch.LastMessage != "" {
		return mirror.Cursor(ch.LastMessage), nil
	}
	return mirror.Cursor(ch.ID), nil
}

// History is the messages after a cursor, oldest first.
func (a *Adapter) History(ctx context.Context, room mirror.RoomID, after mirror.Cursor, max int) ([]mirror.Event, mirror.Cursor, bool, error) {
	if after == "" {
		after = mirror.Cursor(room)
	}
	self, err := a.me(ctx)
	if err != nil {
		return nil, after, false, classify(err)
	}
	ms, err := a.c.Messages(ctx, string(room), string(after), max)
	if err != nil {
		return nil, after, false, classify(err)
	}
	next := after
	evs := make([]mirror.Event, 0, len(ms))
	for i := range ms {
		m := &ms[i]
		if m.ChannelID != string(room) || Compare(mirror.Cursor(m.ID), after) <= 0 {
			return nil, after, false, fmt.Errorf("discordnet: history answered outside what was asked")
		}
		evs = append(evs, a.event(m, self))
		next = mirror.Cursor(m.ID)
	}
	return evs, next, len(ms) < max, nil
}

// Stream reads the gateway until ctx ends.
func (a *Adapter) Stream(ctx context.Context, sink func(mirror.Event), gap func()) error {
	self, err := a.me(ctx)
	if err != nil {
		return classify(err)
	}
	// Channel names, for <#id> in bodies; a failure only leaves them generic.
	if _, err := a.Describe(ctx); err != nil {
		a.logf("discordnet: describe: %v", err)
	}
	err = a.c.Stream(ctx, intents, func(e discord.Event) {
		if e.Skipped {
			// Too large to keep: what it carried is fetched over REST.
			if e.Type == "GUILD_CREATE" || e.GuildID == "" || e.GuildID == a.space {
				gap()
			}
			return
		}
		for _, ev := range a.convert(e, self) {
			sink(ev)
		}
	}, gap)
	return classify(err)
}

// convert turns one dispatch into the runner's events; what is not about
// this server's messages is none.
func (a *Adapter) convert(e discord.Event, self string) []mirror.Event {
	switch e.Type {
	case "MESSAGE_CREATE":
		m, err := discord.DecodeMessage(e.Data)
		if err != nil || m.GuildID != a.space {
			return nil
		}
		return []mirror.Event{a.event(m, self)}
	case "MESSAGE_UPDATE":
		u, err := discord.DecodeMessageUpdate(e.Data)
		if err != nil || u.GuildID != a.space || u.Content == nil || u.EditedTimestamp == "" {
			return nil
		}
		at, err := time.Parse(time.RFC3339Nano, u.EditedTimestamp)
		if err != nil {
			return nil
		}
		return []mirror.Event{{
			Kind: mirror.KindEdit, Room: mirror.RoomID(u.ChannelID), ID: u.ID,
			Text: a.text(*u.Content, u.Mentions), Edited: at,
		}}
	case "MESSAGE_DELETE", "MESSAGE_DELETE_BULK":
		d, err := discord.DecodeMessageDelete(e.Data)
		if err != nil || d.GuildID != a.space {
			return nil
		}
		ids := d.IDs
		if d.ID != "" {
			ids = []string{d.ID}
		}
		out := make([]mirror.Event, 0, len(ids))
		for _, id := range ids {
			out = append(out, mirror.Event{Kind: mirror.KindDelete, Room: mirror.RoomID(d.ChannelID), ID: id})
		}
		return out
	}
	return nil
}

// event is a message as the runner's event.
func (a *Adapter) event(m *discord.Message, self string) mirror.Event {
	sent, err := time.Parse(time.RFC3339Nano, m.Timestamp)
	if err != nil {
		sent = snowflakeTime(m.ID)
	}
	e := mirror.Event{
		Kind: mirror.KindMessage, Room: mirror.RoomID(m.ChannelID), ID: m.ID,
		Author: mirror.Author{ID: m.Author.ID, Name: displayName(m), Bot: m.Author.Bot || m.WebhookID != ""},
		Text:   a.text(m.Content, m.Mentions),
		Sent:   sent,
	}
	for _, at := range m.Attachments {
		e.Files = append(e.Files, mirror.MediaRef{ID: at.ID, Name: at.Filename, Size: at.Size, URL: at.URL})
	}
	if m.EditedTimestamp != "" {
		e.Edited, _ = time.Parse(time.RFC3339Nano, m.EditedTimestamp)
	}
	if r := m.Reference; m.Type == typeReply && r != nil && r.ChannelID == m.ChannelID && r.MessageID != "" {
		e.ReplyTo = r.MessageID
	}
	if (m.Type != typeDefault && m.Type != typeReply) || m.Author.ID == self || m.Author.System {
		e.Skip = true
	}
	return e
}

func displayName(m *discord.Message) string {
	if m.Member != nil && m.Member.Nick != "" {
		return m.Member.Nick
	}
	if m.Author.GlobalName != "" {
		return m.Author.GlobalName
	}
	return m.Author.Username
}

var (
	userRef    = regexp.MustCompile(`<@!?([0-9]{1,20})>`)
	roleRef    = regexp.MustCompile(`<@&[0-9]{1,20}>`)
	channelRef = regexp.MustCompile(`<#([0-9]{1,20})>`)
	emojiRef   = regexp.MustCompile(`<a?:([A-Za-z0-9_~]{1,32}):[0-9]{1,20}>`)
	timeRef    = regexp.MustCompile(`<t:(-?[0-9]{1,13})(?::[tTdDfFR])?>`)
)

// text is a Discord body in Concord's terms (6.1): mentions, channel
// references, custom emoji and timestamps resolved to text. Not sanitised;
// the runner does that.
func (a *Adapter) text(s string, mentions []discord.User) string {
	names := make(map[string]string, len(mentions))
	for _, u := range mentions {
		n := u.GlobalName
		if n == "" {
			n = u.Username
		}
		names[u.ID] = n
	}
	s = userRef.ReplaceAllStringFunc(s, func(m string) string {
		id := userRef.FindStringSubmatch(m)[1]
		if n, ok := names[id]; ok && n != "" {
			return "@" + n
		}
		return "@someone"
	})
	s = roleRef.ReplaceAllString(s, "@role")
	a.mu.Lock()
	s = channelRef.ReplaceAllStringFunc(s, func(m string) string {
		id := channelRef.FindStringSubmatch(m)[1]
		if n, ok := a.channels[id]; ok && n != "" {
			return "#" + n
		}
		return "#channel"
	})
	a.mu.Unlock()
	s = emojiRef.ReplaceAllString(s, ":$1:")
	s = timeRef.ReplaceAllStringFunc(s, func(m string) string {
		n, err := strconv.ParseInt(timeRef.FindStringSubmatch(m)[1], 10, 64)
		if err != nil {
			return m
		}
		return time.Unix(n, 0).UTC().Format("2 Jan 2006 15:04 UTC")
	})
	return s
}

// Compare orders Discord ids: decimal snowflakes, so the longer is later
// and equal lengths compare as text.
func Compare(a, b mirror.Cursor) int {
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return strings.Compare(string(a), string(b))
}

func (a *Adapter) Compare(x, y mirror.Cursor) int { return Compare(x, y) }

// Gone is true only on Discord's "unknown message" (404, code 10008). A
// bot that may not read the channel's history gets 403, which is not a
// delete.
func (a *Adapter) Gone(ctx context.Context, room mirror.RoomID, id string) (bool, error) {
	m, err := a.c.Message(ctx, string(room), id)
	if err == nil {
		if m.ID != id || m.ChannelID != string(room) {
			return false, fmt.Errorf("discordnet: asked for %s, answered %s", id, m.ID)
		}
		return false, nil
	}
	var api *discord.APIError
	if errors.As(err, &api) && api.Status == 404 && api.Code == 10008 {
		return true, nil
	}
	return false, classify(err)
}

// discordEpoch is the first millisecond of 2015, where snowflakes count from.
const discordEpoch = 1420070400000

// CursorAt is the snowflake of the first id of t's millisecond, less one:
// every message written at or after t is after it.
func (a *Adapter) CursorAt(t time.Time) mirror.Cursor { return CursorAt(t) }

// CursorAt is Adapter.CursorAt, for callers without an adapter.
func CursorAt(t time.Time) mirror.Cursor {
	ms := t.UnixMilli() - discordEpoch
	if ms <= 0 {
		return "0"
	}
	return mirror.Cursor(strconv.FormatUint(uint64(ms)<<22-1, 10))
}

// roomKind maps a Discord channel type to what it becomes here; "" is not
// carried. 0 text, 5 announcement, 15 forum (threads, 10 to 12, are rooms
// of their own and arrive with S6).
func roomKind(t int) string {
	switch t {
	case 0:
		return "text"
	case 5:
		return "announcement"
	case 15:
		return "forum"
	}
	return ""
}

// private: the server's everyone role (whose id is the server's) cannot
// view the channel, worked out as Discord does it: the role's base
// permissions, then the channel's overwrite for that role. A server that
// hides everything from everyone and opens channels to roles has every
// such channel private. When the base is unknown, every channel is.
func private(ch discord.Channel, space string, everyone uint64, known bool) bool {
	const (
		administrator = 1 << 3
		viewChannel   = 1 << 10
	)
	if !known {
		return true
	}
	if everyone&administrator != 0 {
		return false
	}
	perms := everyone
	for _, o := range ch.Overwrites {
		if o.Type == 0 && o.ID == space {
			deny, err1 := strconv.ParseUint(o.Deny, 10, 64)
			allow, err2 := strconv.ParseUint(o.Allow, 10, 64)
			if err1 != nil || err2 != nil {
				return true
			}
			perms = perms&^deny | allow
		}
	}
	return perms&viewChannel == 0
}

// ParseToken reads a bot token as pasted (discord.ParseToken), so the
// bridge command need not import the Discord client itself.
func ParseToken(s string) (discord.Token, error) { return discord.ParseToken(s) }

// Verify asks Discord who the token belongs to, and refuses a personal
// account's. It returns the bot's name.
func Verify(ctx context.Context, tok discord.Token) (string, error) {
	c, err := discord.New(tok)
	if err != nil {
		return "", err
	}
	c.SetLogger(func(string, ...any) {})
	u, err := c.Me(ctx)
	if err != nil {
		return "", classify(err)
	}
	return u.Username, nil
}

// snowflakeTime is the time a Discord id was made: its top 42 bits are
// milliseconds since Discord's epoch, the start of 2015.
func snowflakeTime(id string) time.Time {
	n, err := strconv.ParseUint(id, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMilli(int64(n>>22) + 1420070400000)
}

// Redact replaces anything of a token's shape in s (discord.Redact). The
// bridge command runs every log line through it.
func Redact(s string) string { return discord.Redact(s) }

// fetcher is the file download: *mirror.Downloader, holding no token.
type fetcher interface {
	Get(ctx context.Context, raw string, w io.Writer, max int64) (int64, error)
}

// Fetch downloads one attachment with the token-free client, from
// Discord's file hosts only.
func (a *Adapter) Fetch(ctx context.Context, ref mirror.MediaRef, w io.Writer, max int64) (mirror.MediaInfo, error) {
	n, err := a.files.Get(ctx, ref.URL, w, max)
	return mirror.MediaInfo{Size: n}, err
}
