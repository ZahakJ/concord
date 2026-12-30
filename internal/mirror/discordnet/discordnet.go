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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/discord"
	"github.com/ZahakJ/concord/internal/mirror"
)

// Discord's message types the mirror carries: an ordinary message and a
// reply. Joins, pins, boosts and the rest are notices of Discord's own.
const (
	typeDefault = 0
	typeReply   = 19
)

// intents is what the mirror reads: guilds (channels and threads),
// messages and their content, and reactions (3.4). Members join with a
// later slice.
const intents = discord.IntentGuilds | discord.IntentGuildMessages | discord.IntentMessageContent | discord.IntentGuildMessageReactions

// Channel types: threads (announcement, public, private) and a forum.
const (
	typeAnnouncementThread = 10
	typePublicThread       = 11
	typePrivateThread      = 12
	typeForum              = 15
)

func isThread(t int) bool {
	return t == typeAnnouncementThread || t == typePublicThread || t == typePrivateThread
}

// archivedPages bounds the pages of closed threads read for one room.
const archivedPages = 5

// client is the part of *discord.Client the adapter uses.
type client interface {
	Me(ctx context.Context) (*discord.User, error)
	MyApplication(ctx context.Context) (*discord.Application, error)
	Guild(ctx context.Context, guildID string) (*discord.Guild, error)
	GuildChannels(ctx context.Context, guildID string) ([]discord.Channel, error)
	Channel(ctx context.Context, channelID string) (*discord.Channel, error)
	Messages(ctx context.Context, channelID, after string, limit int) ([]discord.Message, error)
	Message(ctx context.Context, channelID, messageID string) (*discord.Message, error)
	GuildRoles(ctx context.Context, guildID string) ([]discord.Role, error)
	Pins(ctx context.Context, channelID string) ([]discord.Message, error)
	ActiveThreads(ctx context.Context, guildID string) ([]discord.Channel, error)
	ArchivedThreads(ctx context.Context, channelID, before string) ([]discord.Channel, bool, error)
	Stream(ctx context.Context, intents discord.Intents, sink func(discord.Event), gap func()) error
	GatewayHeard() time.Time
}

// LastHeard is when the gateway last heard from Discord (mirror.Heard).
func (a *Adapter) LastHeard() time.Time { return a.c.GatewayHeard() }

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
	self     string                       // the bot's own user id
	channels map[string]string            // channel id -> name, for <#id>
	kinds    map[string]int               // channel id -> Discord type
	threads  map[string]string            // thread id -> the channel it is under
	tags     map[string]map[string]string // forum id -> tag id -> name
	finding  map[string]bool              // channels being looked up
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
	return &Adapter{
		c: c, files: mirror.NewDownloader(FileHosts), space: space, logf: logf, channels: map[string]string{},
		kinds: map[string]int{}, threads: map[string]string{}, tags: map[string]map[string]string{}, finding: map[string]bool{},
	}
}

func (a *Adapter) Network() string { return "discord" }

func (a *Adapter) Caps() mirror.Caps {
	return mirror.Caps{History: true, Edits: true, Deletes: true, Reactions: true, Threads: true, Pins: true, MaxText: 2000}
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

// Profile is the bot as Discord shows it: its name, its picture's static
// PNG on Discord's CDN, and its application's description, which Discord
// shows as the bot's About me (DISCORD-BRIDGE 15.8).
func (a *Adapter) Profile(ctx context.Context) (mirror.Profile, error) {
	u, err := a.c.Me(ctx)
	if err != nil {
		return mirror.Profile{}, classify(err)
	}
	p := mirror.Profile{Name: u.GlobalName}
	if p.Name == "" {
		p.Name = u.Username
	}
	if snowflakeRe.MatchString(u.ID) && avatarHash.MatchString(u.Avatar) {
		p.Picture = "https://cdn.discordapp.com/avatars/" + u.ID + "/" + u.Avatar + ".png?size=256"
	}
	if app, err := a.c.MyApplication(ctx); err == nil {
		p.About = app.Description
	}
	return p, nil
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
		a.learn(&ch)
		rm := mirror.Room{ID: mirror.RoomID(ch.ID), Name: ch.Name, Kind: roomKind(ch.Type), Private: private(ch, a.space, everyone, everyoneKnown)}
		for _, t := range ch.AvailableTags {
			rm.Tags = append(rm.Tags, t.Name)
		}
		sp.Rooms = append(sp.Rooms, rm)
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

// learn keeps what the adapter needs of a channel or thread. The caller
// holds a.mu.
func (a *Adapter) learn(ch *discord.Channel) {
	if ch.GuildID != "" && ch.GuildID != a.space {
		return
	}
	a.channels[ch.ID] = ch.Name
	a.kinds[ch.ID] = ch.Type
	if isThread(ch.Type) && ch.ParentID != "" {
		a.threads[ch.ID] = ch.ParentID
	}
	if ch.Type == typeForum {
		t := make(map[string]string, len(ch.AvailableTags))
		for _, tag := range ch.AvailableTags {
			t[tag.ID] = tag.Name
		}
		a.tags[ch.ID] = t
	}
}

// kind is a channel's Discord type, asked of Discord when not yet known.
func (a *Adapter) kind(ctx context.Context, id string) (int, error) {
	a.mu.Lock()
	k, ok := a.kinds[id]
	a.mu.Unlock()
	if ok {
		return k, nil
	}
	ch, err := a.c.Channel(ctx, id)
	if err != nil {
		return 0, classify(err)
	}
	if ch.ID != id || ch.GuildID != a.space {
		return 0, fmt.Errorf("discordnet: channel %s is not in the server", id)
	}
	a.mu.Lock()
	a.learn(ch)
	a.mu.Unlock()
	return ch.Type, nil
}

// History is the messages after a cursor, oldest first. A forum has none
// of its own: its posts are threads.
func (a *Adapter) History(ctx context.Context, room mirror.RoomID, after mirror.Cursor, max int) ([]mirror.Event, mirror.Cursor, bool, error) {
	if after == "" {
		after = mirror.Cursor(room)
	}
	if k, err := a.kind(ctx, string(room)); err != nil {
		return nil, after, false, err
	} else if k == typeForum {
		return nil, after, true, nil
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
		e := a.event(m, self)
		e.HasState, e.Counts, e.Pinned = true, counts(m.Reactions), m.Pinned
		evs = append(evs, e)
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
			if ev.Kind != mirror.KindThread && ev.Parent == "" && !a.known(string(ev.Room)) {
				// A channel not seen yet: a thread made before this
				// connection. It is looked up; its room then catches up.
				go a.find(ctx, string(ev.Room), sink)
				continue
			}
			sink(ev)
		}
	}, gap)
	return classify(err)
}

// known reports whether a channel or thread was seen.
func (a *Adapter) known(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.kinds[id]
	return ok
}

// find looks up a channel the gateway named before anything said what it
// is, and reports it when it is a thread of the server.
func (a *Adapter) find(ctx context.Context, id string, sink func(mirror.Event)) {
	a.mu.Lock()
	if a.finding[id] || len(a.finding) > 64 {
		a.mu.Unlock()
		return
	}
	a.finding[id] = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.finding, id)
		a.mu.Unlock()
	}()
	if _, err := a.kind(ctx, id); err != nil {
		a.logf("discordnet: channel %s: %v", id, err)
		return
	}
	a.mu.Lock()
	parent := a.threads[id]
	a.mu.Unlock()
	if parent != "" {
		sink(mirror.Event{Kind: mirror.KindThread, Room: mirror.RoomID(id), Parent: mirror.RoomID(parent)})
	}
}

// parent is the channel a thread is under, "" for a channel.
func (a *Adapter) parent(id string) mirror.RoomID {
	a.mu.Lock()
	defer a.mu.Unlock()
	return mirror.RoomID(a.threads[id])
}

// convert turns one dispatch into the runner's events; what is not about
// this server's messages is none.
func (a *Adapter) convert(e discord.Event, self string) []mirror.Event {
	switch e.Type {
	case "THREAD_CREATE", "THREAD_UPDATE":
		ch, err := discord.DecodeChannel(e.Data)
		if err != nil || ch.GuildID != a.space || !isThread(ch.Type) || ch.ParentID == "" {
			return nil
		}
		a.mu.Lock()
		a.learn(ch)
		a.mu.Unlock()
		return []mirror.Event{{Kind: mirror.KindThread, Room: mirror.RoomID(ch.ID), Parent: mirror.RoomID(ch.ParentID)}}
	case "MESSAGE_REACTION_ADD", "MESSAGE_REACTION_REMOVE", "MESSAGE_REACTION_REMOVE_ALL", "MESSAGE_REACTION_REMOVE_EMOJI":
		p, err := discord.DecodeMessagePointer(e.Data)
		if err != nil || p.GuildID != a.space || p.MessageID == "" {
			return nil
		}
		return []mirror.Event{{Kind: mirror.KindReact, Room: mirror.RoomID(p.ChannelID), ID: p.MessageID, Parent: a.parent(p.ChannelID)}}
	case "CHANNEL_PINS_UPDATE":
		p, err := discord.DecodeMessagePointer(e.Data)
		if err != nil || p.GuildID != a.space {
			return nil
		}
		return []mirror.Event{{Kind: mirror.KindPins, Room: mirror.RoomID(p.ChannelID), Parent: a.parent(p.ChannelID)}}
	case "MESSAGE_CREATE":
		m, err := discord.DecodeMessage(e.Data)
		if err != nil || m.GuildID != a.space {
			return nil
		}
		ev := a.event(m, self)
		ev.Parent = a.parent(m.ChannelID)
		return []mirror.Event{ev}
	case "MESSAGE_UPDATE":
		u, err := discord.DecodeMessageUpdate(e.Data)
		if err != nil || u.GuildID != a.space || u.Content == nil {
			return nil
		}
		show := showing(*u.Content, u.Embeds, u.Components, u.Stickers, u.Snapshots)
		// No edit time and a card: a link's preview, which Discord adds
		// after the message, or a bot's layout that grew. No edit time and
		// no card (a pin, say) changes nothing a reader sees.
		var at time.Time
		if u.EditedTimestamp != "" {
			if at, err = time.Parse(time.RFC3339Nano, u.EditedTimestamp); err != nil {
				return nil
			}
		} else if len(show.cards) == 0 && len(show.parts) == 0 {
			return nil
		}
		return []mirror.Event{{
			Kind: mirror.KindEdit, Room: mirror.RoomID(u.ChannelID), ID: u.ID,
			Text: a.words(*u.Content, u.Mentions, u.Reference, u.Snapshots, u.Poll),
			Card: a.extras(show, mentioned(u.Mentions, u.Snapshots)), Edited: at, Parent: a.parent(u.ChannelID),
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
			out = append(out, mirror.Event{Kind: mirror.KindDelete, Room: mirror.RoomID(d.ChannelID), ID: id, Parent: a.parent(d.ChannelID)})
		}
		return out
	}
	return nil
}

// counts are a message's reactions as a tally counts them: per emoji, the
// bot's own left out (with two-way it reacts on Discord only to relay what
// members here do), a custom emoji by its name as the pack spells it.
func counts(rs []discord.Reaction) map[string]int {
	out := map[string]int{}
	for _, r := range rs {
		n := r.Count
		if r.Me {
			n--
		}
		if n <= 0 {
			continue
		}
		label := r.Emoji.Name
		if r.Emoji.ID != "" {
			name := chronimport.SanitizeEmojiName(r.Emoji.Name)
			if name == "" {
				continue
			}
			label = ":" + name + ":"
		}
		if label != "" {
			out[label] += n
		}
	}
	return out
}

// State reads a message's reactions and pin.
func (a *Adapter) State(ctx context.Context, room mirror.RoomID, id string) (mirror.MsgState, error) {
	m, err := a.c.Message(ctx, string(room), id)
	if err != nil {
		return mirror.MsgState{}, classify(err)
	}
	if m.ID != id || m.ChannelID != string(room) {
		return mirror.MsgState{}, fmt.Errorf("discordnet: asked for %s, answered %s", id, m.ID)
	}
	return mirror.MsgState{Counts: counts(m.Reactions), Pinned: m.Pinned}, nil
}

// Pinned lists a channel's pinned messages.
func (a *Adapter) Pinned(ctx context.Context, room mirror.RoomID) ([]string, error) {
	ms, err := a.c.Pins(ctx, string(room))
	if err != nil {
		return nil, classify(err)
	}
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		if m.ChannelID == string(room) {
			out = append(out, m.ID)
		}
	}
	return out, nil
}

// Thread reads a thread: its name, the channel it is under, and a forum
// post's tags by name.
func (a *Adapter) Thread(ctx context.Context, id mirror.RoomID) (mirror.Thread, error) {
	ch, err := a.c.Channel(ctx, string(id))
	if err != nil {
		return mirror.Thread{}, classify(err)
	}
	if ch.ID != string(id) || ch.GuildID != a.space || !isThread(ch.Type) || ch.ParentID == "" {
		return mirror.Thread{}, fmt.Errorf("discordnet: %s is not a thread of the server", id)
	}
	a.mu.Lock()
	a.learn(ch)
	_, forumKnown := a.tags[ch.ParentID]
	a.mu.Unlock()
	if len(ch.AppliedTags) > 0 && !forumKnown {
		if _, err := a.kind(ctx, ch.ParentID); err != nil {
			return mirror.Thread{}, err
		}
	}
	return a.threadOf(ch), nil
}

func (a *Adapter) threadOf(ch *discord.Channel) mirror.Thread {
	th := mirror.Thread{ID: mirror.RoomID(ch.ID), Parent: mirror.RoomID(ch.ParentID), Name: ch.Name}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, t := range ch.AppliedTags {
		if n, ok := a.tags[ch.ParentID][t]; ok {
			th.Tags = append(th.Tags, n)
		}
	}
	return th
}

// Threads lists a channel's open threads, and those closed at or after
// since, a few pages back.
func (a *Adapter) Threads(ctx context.Context, room mirror.RoomID, since time.Time) ([]mirror.Thread, error) {
	active, err := a.c.ActiveThreads(ctx, a.space)
	if err != nil {
		return nil, classify(err)
	}
	var out []mirror.Thread
	keep := func(chs []discord.Channel) {
		for i := range chs {
			ch := &chs[i]
			if ch.GuildID != "" && ch.GuildID != a.space || !isThread(ch.Type) || ch.ParentID != string(room) {
				continue
			}
			ch.GuildID = a.space
			a.mu.Lock()
			a.learn(ch)
			a.mu.Unlock()
			out = append(out, a.threadOf(ch))
		}
	}
	keep(active)
	before := ""
	for range archivedPages {
		chs, more, err := a.c.ArchivedThreads(ctx, string(room), before)
		if err != nil {
			// A channel without closed threads to list (no permission, a
			// kind that has none) is not a failure of the open ones.
			a.logf("discordnet: closed threads of %s: %v", room, err)
			break
		}
		keep(chs)
		last := ""
		for _, ch := range chs {
			if md := ch.ThreadMetadata; md != nil && md.ArchiveTimestamp != "" {
				last = md.ArchiveTimestamp
			}
		}
		at, perr := time.Parse(time.RFC3339Nano, last)
		if !more || last == "" || perr != nil || at.Before(since) {
			break
		}
		before = last
	}
	return out, nil
}

// event is a message as the runner's event.
func (a *Adapter) event(m *discord.Message, self string) mirror.Event {
	sent, err := time.Parse(time.RFC3339Nano, m.Timestamp)
	if err != nil {
		sent = snowflakeTime(m.ID)
	}
	show := showing(m.Content, m.Embeds, m.Components, m.Stickers, m.Snapshots)
	e := mirror.Event{
		Kind: mirror.KindMessage, Room: mirror.RoomID(m.ChannelID), ID: m.ID,
		Author: mirror.Author{ID: m.Author.ID, Name: displayName(m), Bot: m.Author.Bot || m.WebhookID != "", Picture: a.picture(m)},
		Text:   a.words(m.Content, m.Mentions, m.Reference, m.Snapshots, m.Poll),
		Card:   a.extras(show, mentioned(m.Mentions, m.Snapshots)),
		Sent:   sent,
	}
	attached := m.Attachments
	for _, sn := range m.Snapshots {
		attached = append(slices.Clip(attached), sn.Message.Attachments...)
	}
	for _, at := range attached {
		e.Files = append(e.Files, mirror.MediaRef{ID: at.ID, Name: at.Filename, Size: at.Size, URL: at.URL})
	}
	e.Stand = stand(m)
	e.Files = append(e.Files, pictures(show, attached)...)
	if m.EditedTimestamp != "" {
		e.Edited, _ = time.Parse(time.RFC3339Nano, m.EditedTimestamp)
	}
	if r := m.Reference; m.Type == typeReply && r != nil && r.ChannelID == m.ChannelID && r.MessageID != "" {
		e.ReplyTo = r.MessageID
	}
	if (m.Type != typeDefault && m.Type != typeReply) || m.Author.ID == self || m.Author.System {
		e.Skip = true
	}
	// A message already edited when it is first read (a catch-up) is not
	// counted either: rule 1 of 15.5 holds on every path.
	// A forward's words are someone else's: they carry no link code.
	e.Person = !e.Skip && !isForward(m.Reference, m.Snapshots) && !m.Author.Bot && m.WebhookID == "" && m.EditedTimestamp == ""
	return e
}

// refForward is the message reference type of a forward.
const refForward = 1

func isForward(ref *discord.MessageReference, snaps []discord.MessageSnapshot) bool {
	return len(snaps) > 0 || (ref != nil && ref.Type == refForward)
}

// words is a message's text, with the words of what it forwards and of its
// poll. A new message and an edit are read alike: an edit replaces the whole
// body, and a late preview must not take a forward's words with it.
func (a *Adapter) words(content string, mentions []discord.User, ref *discord.MessageReference, snaps []discord.MessageSnapshot, poll *discord.Poll) string {
	out := a.text(content, mentions)
	if isForward(ref, snaps) {
		fwd := "*Forwarded message*"
		for _, s := range snaps {
			fwd = joinLines(fwd, a.text(s.Message.Content, s.Message.Mentions))
		}
		out = joinLines(fwd, out)
	}
	if poll != nil {
		out = joinLines(out, pollText(poll))
	}
	return out
}

// pollText is a poll as words: its question, then one line per answer.
func pollText(p *discord.Poll) string {
	out := "*Poll:* " + p.Question.Text
	for _, an := range p.Answers {
		if an.Media.Text != "" {
			out += "\n- " + an.Media.Text
		}
	}
	return out
}

// stand is the word for what a message held when it has no words and no
// file the mirror carries: an embed, or else something of Discord's own (a
// sticker, a card of buttons) the mirror cannot show.
func stand(m *discord.Message) string {
	if len(m.Embeds) > 0 {
		return "embed"
	}
	return "sticker or card"
}

func joinLines(a, b string) string {
	switch {
	case b == "":
		return a
	case a == "":
		return b
	}
	return a + "\n" + b
}

// avatarHash is the shape of a Discord image hash: 32 hex digits, "a_" in
// front for an animated one. Anything else is not put in a URL.
var avatarHash = regexp.MustCompile(`^(a_)?[0-9a-f]{32}$`)

// pictureSize is the side asked of Discord's CDN. The persona's portrait is
// redrawn at 64 pixels at most (app.PersonaPortrait), so this is all of it.
const pictureSize = "64"

// picture is where the author's face is on Discord's CDN, as the server
// shows it: the server profile's picture over the account's, and Discord's
// default picture for an author who set none. Always the static PNG: an
// animated avatar's first frame. The ids and hashes are checked for shape
// before they go into the URL.
func (a *Adapter) picture(m *discord.Message) string {
	const cdn = "https://cdn.discordapp.com/"
	id := m.Author.ID
	if !snowflakeRe.MatchString(id) {
		return ""
	}
	if m.Member != nil && avatarHash.MatchString(m.Member.Avatar) && snowflakeRe.MatchString(a.space) {
		return cdn + "guilds/" + a.space + "/users/" + id + "/avatars/" + m.Member.Avatar + ".png?size=" + pictureSize
	}
	if avatarHash.MatchString(m.Author.Avatar) {
		return cdn + "avatars/" + id + "/" + m.Author.Avatar + ".png?size=" + pictureSize
	}
	// Discord's default: by the discriminator for a legacy name, by the id
	// for a migrated one.
	n := uint64(0)
	if d, err := strconv.ParseUint(m.Author.Discriminator, 10, 16); err == nil && d != 0 {
		n = d % 5
	} else if v, err := strconv.ParseUint(id, 10, 64); err == nil {
		n = (v >> 22) % 6
	}
	return cdn + "embed/avatars/" + strconv.FormatUint(n, 10) + ".png"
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
// MessageAuthor asks Discord for one message and reports its author: for
// the correspondence of archive authors to personas (DISCORD-BRIDGE 15.2).
// ok is false when Discord answers that the message or its channel does not
// exist. A 403 (the bot may not read it) is an error: the answer is unknown.
func (a *Adapter) MessageAuthor(ctx context.Context, room mirror.RoomID, id string) (mirror.Author, bool, error) {
	m, err := a.c.Message(ctx, string(room), id)
	if err == nil {
		if m.ID != id || m.ChannelID != string(room) {
			return mirror.Author{}, false, fmt.Errorf("discordnet: asked for %s, answered %s", id, m.ID)
		}
		return mirror.Author{ID: m.Author.ID, Name: displayName(m), Bot: m.Author.Bot || m.WebhookID != "" || m.Author.System}, true, nil
	}
	var api *discord.APIError
	if errors.As(err, &api) && api.Status == 404 {
		return mirror.Author{}, false, nil
	}
	// 403 is "the bot may not read this", not "no such message". Answered as
	// an error, so the map stays incomplete and is not cached: a permissions
	// gap at first start must not turn matched authors into lasting mirror
	// authors (review §46 F3). The hourly run tries again.
	return mirror.Author{}, false, classify(err)
}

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
// carried. 0 text, 5 announcement, 15 forum. Threads, 10 to 12, are not
// rooms: they are carried under the room they belong to.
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
