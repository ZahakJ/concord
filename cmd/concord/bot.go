package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/bridge"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/mediatok"
)

// Bot mode: a peer driven by a script over newline-delimited JSON.
//
// A bot is an ordinary Concord identity. It is invited into a guild the way a
// person is, holds its own keys, and reads exactly what that membership lets it
// read — nothing about end-to-end encryption changes to accommodate it. What
// this file adds is only a front end: events go to stdout as one JSON object
// per line, commands arrive on stdin the same way, and logs go to stderr so a
// script never has to tell the two apart. docs/BOTS.md is the reference.

// botService is the slice of app.Service the bot uses. It exists so the line
// protocol can be tested against a fake without starting a network.
type botService interface {
	Fingerprint() string
	PeerID() string
	DisplayName() string
	SetDisplayName(name string) error
	Guilds() []domain.Guild
	SendMessage(channelID, content, replyTo, dir string) (domain.Message, error)
	ToggleReaction(channelID, targetID, emoji string, sendID ...string) error
	JoinViaInvite(code string) (domain.Guild, error)
	GuildMembers(guildID string) ([][]byte, error)
	AccountFingerprintOf(cred []byte) string
	ProfileName(fingerprint string) string
	NickOf(guildID, fingerprint string) string
	SenderBlocked(sender []byte) bool
	OnMessage(fn func(domain.Message))
	OnGuildUpdate(fn func())
	FetchAttachment(channelID, blobID, keys, subtype string) (string, error)
	FetchFile(channelID, blobID, keys, mime string) (string, error)
	StartDM(fingerprint string) (domain.Guild, error)
	VerifyFingerprint(fingerprint string) error
	CreateGroupDM(fingerprints []string) (domain.Guild, error)
	RenameDM(guildID, name string) error
	SetDMIcon(guildID, dataURI string) error
	SetChatTimer(chatID string, secs int64) error
	SelfProfile() app.Profile
	SetProfile(p app.Profile) error
	// Why a message addresses this account: an @mention of it, a role it
	// holds, @everyone or @here (app/mentions.go).
	MentionReasons(m domain.Message) []string

	// The composer's file path, for "attach" (botattach.go).
	SendAttachment(channelID, dataURL string, w, h int, replyTo string, spoiler bool, name, desc, text, dir string, sendID ...string) (domain.Message, error)
	SendFile(channelID, dataURL, filename, replyTo, text, dir string, sendID ...string) (domain.Message, error)
	SendFileAsIs(channelID, dataURL, filename, replyTo, text, dir string, sendID ...string) (domain.Message, error)
	SendFileWithoutText(channelID, dataURL, filename, replyTo, text, dir string, sendID ...string) (domain.Message, error)
	BeginFileIngest(size int64, mimeType, name string) (string, error)
	IngestFile(ticket string, body io.Reader) (app.StagedFile, error)
	SendStagedFile(channelID, stagedID, mode, text, replyTo, dir, sendID string) (domain.Message, error)
	DiscardStagedFile(id string)
	// Several files with one caption go as one message (app/album.go).
	PrepareAttachment(item app.AttachmentItem) (string, error)
	DiscardPreparedAttachment(id string)
	SendAlbum(channelID string, parts []app.AlbumPart, text, replyTo, dir, sendID string) (domain.Message, error)
}

// maxBotLine bounds one command line. A longer line is discarded with an
// error rather than buffered without limit or allowed to end the session.
const maxBotLine = 1 << 20

// ---- Commands (stdin) ----

// botCommand is one stdin line. ID is any JSON value the script chose; it is
// echoed verbatim on the reply so a script can match answers to questions.
type botCommand struct {
	ID      json.RawMessage `json:"id,omitempty"`
	Cmd     string          `json:"cmd"`
	Channel string          `json:"channel,omitempty"`
	Text    string          `json:"text,omitempty"`
	ReplyTo string          `json:"replyTo,omitempty"`
	Message string          `json:"message,omitempty"`
	Emoji   string          `json:"emoji,omitempty"`
	Invite  string          `json:"invite,omitempty"`
	Guild   string          `json:"guild,omitempty"`
	// Fingerprint names a member, for "dm" and "verify".
	Fingerprint string `json:"fingerprint,omitempty"`
	// Fingerprints names the members of a new group, for "group".
	Fingerprints []string `json:"fingerprints,omitempty"`
	// Secs is a disappearing timer in seconds, for "timer" (0 turns it off).
	Secs *int64 `json:"secs,omitempty"`
	// Files are absolute local paths, for "attach"; Mode is "clean" (the
	// default), "asis" or "droptext", the choices the composer offers for a
	// file it would hold; Spoiler blurs pictures until tapped.
	Files   []string `json:"files,omitempty"`
	Mode    string   `json:"mode,omitempty"`
	Spoiler bool     `json:"spoiler,omitempty"`

	// For the commands in botparity.go. Options and Multi make a poll; Option
	// (1-based) votes in one. Limit, Before and Since page "history" (times
	// in RFC 3339 or Unix seconds). Stop ends "typing". Body is a new
	// thread's first message. Minutes is how long "mute" lasts.
	Options []string `json:"options,omitempty"`
	Multi   bool     `json:"multi,omitempty"`
	Option  *int     `json:"option,omitempty"`
	Limit   int      `json:"limit,omitempty"`
	Before  string   `json:"before,omitempty"`
	Since   string   `json:"since,omitempty"`
	Stop    bool     `json:"stop,omitempty"`
	Body    string   `json:"body,omitempty"`
	Minutes int      `json:"minutes,omitempty"`

	// For "call" (botrpc.go): the method's name, as "rpcs" lists it, and its
	// arguments, a JSON array in order or an object naming them.
	Method string          `json:"method,omitempty"`
	Args   json.RawMessage `json:"args,omitempty"`
}

// parseBotCommand decodes and validates one line. The returned command carries
// its ID even when the line is otherwise rejected, so the error can be
// correlated. A blank line yields an empty Cmd and no error: it is skipped.
func parseBotCommand(line []byte) (botCommand, error) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return botCommand{}, nil
	}
	// Recover the id first, loosely, so a typo elsewhere in the line still
	// gets an error the script can attribute.
	var idOnly struct {
		ID json.RawMessage `json:"id"`
	}
	_ = json.Unmarshal(line, &idOnly)

	var c botCommand
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return botCommand{ID: idOnly.ID}, fmt.Errorf("bad command line: %v", err)
	}
	if dec.More() {
		return botCommand{ID: c.ID}, errors.New("bad command line: one JSON object per line")
	}
	c.Cmd = strings.ToLower(strings.TrimSpace(c.Cmd))
	need := func(field, val string) error {
		if strings.TrimSpace(val) == "" {
			return fmt.Errorf("%s: missing %q", c.Cmd, field)
		}
		return nil
	}
	var err error
	switch c.Cmd {
	case "":
		err = errors.New(`missing "cmd"`)
	case "send":
		if err = need("channel", c.Channel); err == nil {
			err = need("text", c.Text)
		}
	case "react":
		if err = need("channel", c.Channel); err == nil {
			if err = need("message", c.Message); err == nil {
				err = need("emoji", c.Emoji)
			}
		}
	case "join":
		err = need("invite", c.Invite)
	case "members":
		err = need("guild", c.Guild)
	case "name":
		err = need("text", c.Text)
	case "dm", "verify":
		err = need("fingerprint", c.Fingerprint)
	case "group":
		if len(c.Fingerprints) == 0 {
			err = fmt.Errorf("group: missing %q", "fingerprints")
		}
	case "timer":
		if err = need("channel", c.Channel); err == nil && c.Secs == nil {
			err = fmt.Errorf("timer: missing %q", "secs")
		}
	case "icon":
		// Empty text clears the group photo.
		err = need("channel", c.Channel)
	case "presence":
		switch c.Text = strings.ToLower(strings.TrimSpace(c.Text)); c.Text {
		case "online", "idle", "dnd", "invisible":
		default:
			err = fmt.Errorf("presence: text is \"online\", \"idle\", \"dnd\" or \"invisible\", not %q", c.Text)
		}
	case "bio", "status", "avatar":
		// Empty text clears the field (avatar: a png/jpeg/gif/webp data URI).
	case "fetch":
		if err = need("channel", c.Channel); err == nil {
			err = need("text", c.Text)
		}
	case "attach":
		if err = need("channel", c.Channel); err == nil {
			switch {
			case len(c.Files) == 0:
				err = fmt.Errorf("attach: missing %q", "files")
			case len(c.Files) > maxAttachFiles:
				err = fmt.Errorf("attach: at most %d files at a time", maxAttachFiles)
			}
		}
	case "list", "quit", "rpcs":
	case "call":
		err = need("method", c.Method)
	default:
		var known bool
		if known, err = parseMore(&c); !known {
			err = fmt.Errorf("unknown cmd %q", c.Cmd)
		}
	}
	return c, err
}

// resolveChannel finds a channel by id, by "guild/#channel" (guild by name or
// id, the '#' optional), or by a bare "#channel" when exactly one guild has a
// channel of that name. Names match exactly first, then case-insensitively; an
// ambiguous name is an error rather than a guess, because a guess posts into
// the wrong room.
func resolveChannel(guilds []domain.Guild, ref string) (domain.Guild, domain.Channel, error) {
	ref = strings.TrimSpace(ref)
	for _, g := range guilds {
		for _, c := range g.Channels {
			if c.ID == ref {
				return g, c, nil
			}
		}
	}
	guildRef, chanRef := "", ref
	if i := strings.LastIndex(ref, "/"); i >= 0 {
		guildRef, chanRef = strings.TrimSpace(ref[:i]), ref[i+1:]
	} else if !strings.HasPrefix(ref, "#") {
		return domain.Guild{}, domain.Channel{}, fmt.Errorf("no channel %q (use an id, \"guild/#channel\" or \"#channel\")", ref)
	}
	chanRef = strings.TrimPrefix(strings.TrimSpace(chanRef), "#")

	type hit struct {
		g domain.Guild
		c domain.Channel
	}
	match := func(fold bool) []hit {
		eq := func(a, b string) bool {
			if fold {
				return strings.EqualFold(a, b)
			}
			return a == b
		}
		var hits []hit
		for _, g := range guilds {
			if guildRef != "" && g.ID != guildRef && !eq(g.Name, guildRef) {
				continue
			}
			for _, c := range g.Channels {
				if eq(c.Name, chanRef) {
					hits = append(hits, hit{g, c})
				}
			}
		}
		return hits
	}
	hits := match(false)
	if len(hits) == 0 {
		hits = match(true)
	}
	switch len(hits) {
	case 0:
		return domain.Guild{}, domain.Channel{}, fmt.Errorf("no channel %q", ref)
	case 1:
		return hits[0].g, hits[0].c, nil
	}
	return domain.Guild{}, domain.Channel{}, fmt.Errorf("channel %q is ambiguous (%d matches); use its id", ref, len(hits))
}

// ---- Events (stdout) ----

type botChannelView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type,omitempty"`
	Ref  string `json:"ref"` // "guild/#channel", accepted wherever a channel is
}

type botGuildView struct {
	ID       string           `json:"id"`
	Name     string           `json:"name"`
	DM       bool             `json:"dm,omitempty"`
	Group    bool             `json:"group,omitempty"`
	Channels []botChannelView `json:"channels"`
}

type botMessageEvent struct {
	Type       string `json:"type"` // "message"
	GuildID    string `json:"guildId"`
	Guild      string `json:"guild"`
	ChannelID  string `json:"channelId"`
	Channel    string `json:"channel"`
	MessageID  string `json:"messageId"`
	Sender     string `json:"sender"`
	SenderName string `json:"senderName"`
	Content    string `json:"content"`
	ReplyTo    string `json:"replyTo,omitempty"`
	Sent       string `json:"sent"`
	Kind       string `json:"kind,omitempty"`
	// RelayedBy is, on a kind "guest" line, the account whose key relayed a
	// meeting guest's words (botguest.go). It is never the speaker: nothing
	// may be authorized by it.
	RelayedBy string `json:"relayedBy,omitempty"`
	DM        bool   `json:"dm,omitempty"`
	// Group: the direct conversation has more than two people in it (a
	// group DM). Only ever set alongside DM.
	Group bool `json:"group,omitempty"`
	// MentionsMe says the message addresses this bot; MentionReasons says
	// how: "user" (an @mention of it), "role:<id>" (a role it holds),
	// "everyone", "here". Judged against the bot's roles when it is reported.
	MentionsMe     bool     `json:"mentionsMe"`
	MentionReasons []string `json:"mentionReasons,omitempty"`
	// Unverified: the row reached this device through another member with
	// nothing proving who wrote it (domain.Message.Unverified), so `sender`
	// is that member's claim and not an authenticated identity. Mirrored: it
	// is a bridge's row standing for somebody outside (it carries an origin).
	// A bot that acts on who is speaking must act on neither.
	Unverified bool `json:"unverified,omitempty"`
	Mirrored   bool `json:"mirrored,omitempty"`
	// Set on stored messages ("history", "replies", "search").
	Edited bool `json:"edited,omitempty"`
	Pinned bool `json:"pinned,omitempty"`
}

type botMember struct {
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
}

func (b *bot) guildViews(guilds []domain.Guild) []botGuildView {
	sort.Slice(guilds, func(i, j int) bool {
		if guilds[i].Name != guilds[j].Name {
			return guilds[i].Name < guilds[j].Name
		}
		return guilds[i].ID < guilds[j].ID
	})
	out := make([]botGuildView, 0, len(guilds))
	for _, g := range guilds {
		p := b.place(g)
		v := botGuildView{ID: g.ID, Name: g.Name, DM: p.dm, Group: p.group, Channels: []botChannelView{}}
		for _, c := range g.Channels {
			v.Channels = append(v.Channels, botChannelView{ID: c.ID, Name: c.Name, Type: c.Type, Ref: g.Name + "/#" + c.Name})
		}
		out = append(out, v)
	}
	return out
}

// ---- The bot ----

type bot struct {
	svc   botService
	self  string
	since time.Time // messages sent before this are history, never news

	out  chan any // every stdout line goes through here, in order
	done chan struct{}

	mu   sync.Mutex
	seen map[string]string // message id -> content last reported
	// taken: every message id seen, kept far longer than seen's contents
	// (takenCap), so an id is news at most once. takenAt is the same ids,
	// oldest first, each with when its message was sent; when one is let go,
	// since moves past it (take).
	taken   map[string]bool
	takenAt []takenID
	ring    []string // insertion order of seen, for eviction
	// reacts: message id -> the reactions last seen on it, as "emoji\x00fpr";
	// evicted with seen.
	reacts map[string]map[string]bool

	// Membership as last reported, guild id -> member fingerprints.
	members map[string]map[string]bool
	names   map[string]string // guild id -> name, for guild leave events
	update  chan struct{}

	// fetchDir is where "fetch" writes decrypted attachments (0700, files
	// 0600). Empty means fetch is unavailable.
	fetchDir string
	// home is the bot's data directory, whose identity files "attach" never
	// sends; filesRoot (CONCORD_BOT_FILES) is the one directory "attach" may
	// read from, and without it "attach" is off. Both are absolute.
	home, filesRoot string

	// allow is the operator's list of actions (--allow), fixed at start.
	allow allowlist
	// rpc answers "call": the bridge over this bot's Service.
	rpc rpcCaller
}

// seenCap bounds the memory of what each message said, which is what tells an
// edit from a re-emit. It has to outlive the re-emits a message gets while it
// is fresh (reactions, an edit). It no longer decides what is news: take does.
const seenCap = 8192

// takenCap bounds the memory of ids seen. The feed re-emits a stored message
// on every reaction, so an id forgotten is an id that can be news again; with
// only seenCap of them, a member said 8,192 things and then reacted to an old
// command, and the bot reported it as new. Ids alone are small, so this many
// are kept, and one that is let go is not forgotten either: since moves past
// the moment it was sent, and nothing sent before since is news.
const takenCap = 1 << 17

// takenID is one id in the order it was seen.
type takenID struct {
	id   string
	sent int64 // UnixNano
}

// newsSlack is how far before the bot started a message may have been sent
// and still be reported. The feed re-emits a stored message whenever somebody
// reacts to it, and a process that has just started has seen none of them, so
// without a cut-off a reaction to yesterday's "!ping" would be yesterday's
// "!ping" all over again. The slack absorbs sender clock skew and the
// mailbox deposits made in the moments before a restart.
const newsSlack = 5 * time.Minute

// deletedMark is what the id memory holds for a deletion already reported.
const deletedMark = "\x00deleted"

func newBot(svc botService) *bot {
	return &bot{
		svc:     svc,
		self:    svc.Fingerprint(),
		since:   time.Now().Add(-newsSlack),
		out:     make(chan any, 256),
		done:    make(chan struct{}),
		seen:    map[string]string{},
		taken:   map[string]bool{},
		reacts:  map[string]map[string]bool{},
		members: map[string]map[string]bool{},
		names:   map[string]string{},
		update:  make(chan struct{}, 1),
		allow:   defaultAllow(),
	}
}

func (b *bot) emit(v any) {
	select {
	case b.out <- v:
	case <-b.done:
	}
}

func (b *bot) reply(id json.RawMessage, fields map[string]any) {
	if len(id) > 0 {
		fields["id"] = id
	}
	b.emit(fields)
}

func (b *bot) fail(id json.RawMessage, err error) {
	b.reply(id, map[string]any{"type": "error", "error": err.Error()})
}

// remember records a message id and reports whether it was new, plus the
// content previously reported for it.
func (b *bot) remember(id, content string) (fresh bool, prev string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	prev, known := b.seen[id]
	if prev != deletedMark { // a deletion is final; later re-emits do not undo it
		b.seen[id] = content
	}
	if !known {
		b.ring = append(b.ring, id)
		if len(b.ring) > seenCap {
			delete(b.seen, b.ring[0])
			delete(b.reacts, b.ring[0])
			b.ring = b.ring[1:]
		}
	}
	return !known, prev
}

// take reports whether a message id is seen for the first time, and records
// it. Only that first sight can be news. When the memory is full the oldest
// id goes and since moves to just past its message's date, so the id that was
// let go, and anything older, stays history. A date ahead of now is counted
// as now there: a message dated into the future is never news (onMessage),
// so it must not carry since into the future with it.
func (b *bot) take(m domain.Message) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.taken[m.ID] {
		return false
	}
	b.taken[m.ID] = true
	b.takenAt = append(b.takenAt, takenID{m.ID, m.Sent.UnixNano()})
	for len(b.takenAt) > takenCap {
		old := b.takenAt[0]
		b.takenAt = b.takenAt[1:]
		delete(b.taken, old.id)
		at := time.Unix(0, old.sent)
		if now := time.Now(); at.After(now) {
			at = now
		}
		if at = at.Add(time.Nanosecond); at.After(b.since) {
			b.since = at
		}
	}
	return true
}

// newsSince is the time before which a message is history.
func (b *bot) newsSince() time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.since
}

// onMessage turns the Service's message feed into events. That feed fires for
// every persisted message, sent or received, and again whenever a stored
// message changes (a reaction, an edit, a deletion) — so the bot keeps a
// memory of ids and reports a message once, then edits and deletions as such.
func (b *bot) onMessage(m domain.Message) {
	since := b.newsSince()
	first := b.take(m)
	fresh, prev := b.remember(m.ID, m.Content)
	g, c, err := resolveChannel(b.guilds(), m.ChannelID)
	if err != nil {
		return // a channel we cannot place (e.g. a closed DM): nothing to address a reply to
	}
	// Who the line speaks for, which for a meeting guest's line is not the
	// host whose key signed it (botguest.go).
	sender, name, kind, relayedBy := b.author(g, m)
	b.diffReactions(g, c, m, sender, fresh, since)
	// Its own words never come back as input: a bot that answers itself
	// loops. Its other devices count as itself too.
	if sender == b.self || b.svc.SenderBlocked(m.Sender) {
		return
	}
	switch {
	case first && fresh && !m.Deleted && !m.Backfill && !m.Sent.Before(since) && !m.Sent.After(time.Now().Add(newsSlack)):
		// History is not news, whether it arrives by sync or as a re-emit of
		// an old row: replaying it would have a bot answer week-old commands
		// on every restart. A message is news once, the first time its id is
		// seen (take), and never when it is dated ahead of now by more than
		// a clock's error.
		why := b.svc.MentionReasons(m)
		b.emit(botMessageEvent{
			Type: "message", GuildID: g.ID, Guild: g.Name, ChannelID: c.ID, Channel: c.Name,
			MessageID: m.ID, Sender: sender, SenderName: name, Content: domain.CleanBody(m.Content),
			ReplyTo: m.ReplyTo, Sent: m.Sent.UTC().Format(time.RFC3339Nano), Kind: kind, RelayedBy: relayedBy,
			MentionsMe: len(why) > 0, MentionReasons: why,
			Unverified: m.Unverified, Mirrored: len(m.Origin) > 0,
		}.at(b.place(g)))
	case first || fresh:
		// First sight of history, or a re-emit of a message whose contents
		// the memory has let go: there is nothing to compare it with.
	case m.Deleted:
		if prev != deletedMark {
			b.remember(m.ID, deletedMark)
			b.emit(b.place(g).on(map[string]any{"type": "delete", "channelId": c.ID, "channel": c.Name, "messageId": m.ID}))
		}
	case m.Edited && m.Content != prev:
		b.emit(b.place(g).on(map[string]any{"type": "edit", "channelId": c.ID, "channel": c.Name, "messageId": m.ID, "sender": sender, "content": domain.CleanBody(m.Content)}))
	}
}

// snapshotMembers reads current membership as account fingerprints.
func (b *bot) snapshotMembers() (map[string]map[string]bool, map[string]string) {
	members := map[string]map[string]bool{}
	names := map[string]string{}
	for _, g := range b.guilds() {
		creds, err := b.svc.GuildMembers(g.ID)
		if err != nil {
			continue
		}
		set := map[string]bool{}
		for _, cred := range creds {
			set[b.svc.AccountFingerprintOf(cred)] = true
		}
		members[g.ID] = set
		names[g.ID] = g.Name
	}
	return members, names
}

func (b *bot) memberName(guildID, fpr string) string {
	if n := b.svc.NickOf(guildID, fpr); n != "" {
		return n
	}
	return b.svc.ProfileName(fpr)
}

// diffMembers reports guilds joined or left and members arriving or leaving
// since the last snapshot. Members of a guild the bot has just joined are not
// each reported as joining — they were there first.
func (b *bot) diffMembers() {
	now, names := b.snapshotMembers()
	ids := func(m map[string]bool) []string {
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	gids := make([]string, 0, len(now))
	for id := range now {
		gids = append(gids, id)
	}
	sort.Strings(gids)
	for _, gid := range gids {
		before, had := b.members[gid]
		if !had {
			b.emit(map[string]any{"type": "guild", "action": "join", "guildId": gid, "guild": names[gid]})
			continue
		}
		for _, f := range ids(now[gid]) {
			if !before[f] && f != b.self {
				b.emit(map[string]any{"type": "member", "action": "join", "guildId": gid, "guild": names[gid], "fingerprint": f, "name": b.memberName(gid, f)})
			}
		}
		for _, f := range ids(before) {
			if !now[gid][f] && f != b.self {
				b.emit(map[string]any{"type": "member", "action": "leave", "guildId": gid, "guild": names[gid], "fingerprint": f, "name": b.memberName(gid, f)})
			}
		}
	}
	for gid := range b.members {
		if _, still := now[gid]; !still {
			b.emit(map[string]any{"type": "guild", "action": "leave", "guildId": gid, "guild": b.names[gid]})
		}
	}
	b.members, b.names = now, names
}

// watchMembers coalesces guild updates — the Service fires one for nearly
// every state change, often in bursts — into one membership diff.
func (b *bot) watchMembers(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-b.update:
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
		b.diffMembers()
	}
}

// handle runs one parsed command and writes its reply.
func (b *bot) handle(c botCommand) (quit bool) {
	if !b.allow.permits(c) {
		what := c.Cmd
		if c.Cmd == "call" {
			what = c.Method
		}
		b.fail(c.ID, fmt.Errorf("%s is not on this bot's allowlist (the operator's --allow)", what))
		return false
	}
	if b.handleRPC(c) {
		return false
	}
	switch c.Cmd {
	case "list":
		b.reply(c.ID, map[string]any{"type": "guilds", "guilds": b.guildViews(b.guilds())})
	case "send":
		_, ch, err := resolveChannel(b.guilds(), c.Channel)
		if err != nil {
			b.fail(c.ID, err)
			return
		}
		m, err := b.svc.SendMessage(ch.ID, c.Text, strings.TrimSpace(c.ReplyTo), "")
		if err != nil {
			b.fail(c.ID, err)
			return
		}
		b.reply(c.ID, map[string]any{"type": "sent", "channelId": ch.ID, "messageId": m.ID})
	case "attach":
		_, ch, err := resolveChannel(b.guilds(), c.Channel)
		if err != nil {
			b.fail(c.ID, err)
			return
		}
		ids, err := b.attach(ch.ID, c)
		if err != nil {
			b.fail(c.ID, err)
			return
		}
		b.reply(c.ID, map[string]any{"type": "sent", "channelId": ch.ID, "messageId": ids[len(ids)-1], "messageIds": ids})
	case "react":
		_, ch, err := resolveChannel(b.guilds(), c.Channel)
		if err != nil {
			b.fail(c.ID, err)
			return
		}
		if err := b.svc.ToggleReaction(ch.ID, strings.TrimSpace(c.Message), strings.TrimSpace(c.Emoji)); err != nil {
			b.fail(c.ID, err)
			return
		}
		b.reply(c.ID, map[string]any{"type": "ok", "cmd": "react"})
	case "fetch":
		_, ch, err := resolveChannel(b.guilds(), c.Channel)
		if err != nil {
			b.fail(c.ID, err)
			return
		}
		path, mime, n, err := b.fetch(ch.ID, c.Text)
		if err != nil {
			b.fail(c.ID, err)
			return
		}
		b.reply(c.ID, map[string]any{"type": "fetched", "channelId": ch.ID, "path": path, "mime": mime, "bytes": n})
	case "join":
		g, err := b.svc.JoinViaInvite(strings.TrimSpace(c.Invite))
		if err != nil {
			b.fail(c.ID, err)
			return
		}
		b.reply(c.ID, map[string]any{"type": "joined", "guild": b.guildViews([]domain.Guild{g})[0]})
	case "members":
		var gid string
		for _, g := range b.guilds() {
			if g.ID == c.Guild || g.Name == c.Guild {
				if gid != "" {
					b.fail(c.ID, fmt.Errorf("guild %q is ambiguous; use its id", c.Guild))
					return
				}
				gid = g.ID
			}
		}
		if gid == "" {
			b.fail(c.ID, fmt.Errorf("no guild %q", c.Guild))
			return
		}
		creds, err := b.svc.GuildMembers(gid)
		if err != nil {
			b.fail(c.ID, err)
			return
		}
		seen := map[string]bool{}
		list := []botMember{}
		for _, cred := range creds {
			f := b.svc.AccountFingerprintOf(cred)
			if seen[f] {
				continue // one account, several devices
			}
			seen[f] = true
			name := b.memberName(gid, f)
			if f == b.self {
				name = b.svc.DisplayName()
			}
			list = append(list, botMember{Fingerprint: f, Name: name})
		}
		b.reply(c.ID, map[string]any{"type": "members", "guildId": gid, "members": list})
	case "name":
		if err := b.svc.SetDisplayName(c.Text); err != nil {
			b.fail(c.ID, err)
			return
		}
		b.reply(c.ID, map[string]any{"type": "ok", "cmd": "name"})
	case "dm":
		g, err := b.svc.StartDM(canonFpr(c.Fingerprint))
		if err != nil {
			b.fail(c.ID, err)
			return
		}
		if len(g.Channels) == 0 {
			b.fail(c.ID, errors.New("dm: the conversation has no channel"))
			return
		}
		b.reply(c.ID, map[string]any{"type": "dm", "guildId": g.ID, "channelId": g.Channels[0].ID})
	case "verify":
		// Marks a member as verified on this bot's word, which is the
		// operator's: a bot compares no safety numbers, so whoever drives it
		// must only pass fingerprints they have checked themselves.
		if err := b.svc.VerifyFingerprint(canonFpr(c.Fingerprint)); err != nil {
			b.fail(c.ID, err)
			return
		}
		b.reply(c.ID, map[string]any{"type": "ok", "cmd": "verify"})
	case "group":
		fprs := make([]string, len(c.Fingerprints))
		for i, f := range c.Fingerprints {
			fprs[i] = canonFpr(f)
		}
		g, err := b.svc.CreateGroupDM(fprs)
		if err != nil {
			b.fail(c.ID, err)
			return
		}
		if name := strings.TrimSpace(c.Text); name != "" {
			if err := b.svc.RenameDM(g.ID, name); err != nil {
				b.fail(c.ID, err)
				return
			}
		}
		if len(g.Channels) == 0 {
			b.fail(c.ID, errors.New("group: the conversation has no channel"))
			return
		}
		b.reply(c.ID, map[string]any{"type": "group", "guildId": g.ID, "channelId": g.Channels[0].ID})
	case "icon":
		g, _, err := resolveChannel(b.guilds(), c.Channel)
		if err != nil {
			b.fail(c.ID, err)
			return
		}
		if err := b.svc.SetDMIcon(g.ID, c.Text); err != nil {
			b.fail(c.ID, err)
			return
		}
		b.reply(c.ID, map[string]any{"type": "ok", "cmd": "icon", "guildId": g.ID})
	case "timer":
		_, ch, err := resolveChannel(b.guilds(), c.Channel)
		if err != nil {
			b.fail(c.ID, err)
			return
		}
		if err := b.svc.SetChatTimer(ch.ID, *c.Secs); err != nil {
			b.fail(c.ID, err)
			return
		}
		b.reply(c.ID, map[string]any{"type": "ok", "cmd": "timer", "channelId": ch.ID, "secs": *c.Secs})
	case "bio", "status", "avatar", "presence":
		p := b.svc.SelfProfile()
		switch c.Cmd {
		case "presence":
			p.Presence = c.Text
		case "bio":
			p.Bio = c.Text
		case "avatar":
			p.Avatar = c.Text
		default:
			p.Status = c.Text
		}
		if err := b.svc.SetProfile(p); err != nil {
			b.fail(c.ID, err)
			return
		}
		b.reply(c.ID, map[string]any{"type": "ok", "cmd": c.Cmd})
	case "quit":
		b.reply(c.ID, map[string]any{"type": "ok", "cmd": "quit"})
		return true
	default:
		b.handleMore(c)
	}
	return false
}

// errLineTooLong marks a command line over maxBotLine; it was discarded.
var errLineTooLong = errors.New("command line too long")

// readLine returns the next line without its newline, discarding (and
// reporting) one longer than max instead of growing without bound.
func readLine(r *bufio.Reader, max int) ([]byte, error) {
	var buf []byte
	over := false
	for {
		chunk, err := r.ReadSlice('\n')
		if !over {
			if len(buf)+len(chunk) > max+1 {
				over, buf = true, nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if over {
			if err != nil {
				return nil, err
			}
			return nil, errLineTooLong
		}
		if err == io.EOF && len(buf) > 0 {
			return buf, nil // a last line with no newline still counts
		}
		return buf, err
	}
}

// run speaks the protocol until ctx ends, stdin closes, or a quit command.
// Every queued line is written before it returns.
func (b *bot) run(ctx context.Context, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Writer: the only goroutine that touches stdout, so lines never
	// interleave and arrive in the order they were produced.
	written := make(chan error, 1)
	go func() {
		var werr error
		write := func(v any) {
			if werr == nil {
				var line []byte
				if line, werr = encodeLine(v); werr == nil {
					_, werr = out.Write(line)
				}
			}
		}
		for {
			select {
			case v := <-b.out:
				write(v)
			case <-b.done:
				for {
					select {
					case v := <-b.out:
						write(v)
					default:
						written <- werr
						return
					}
				}
			}
		}
	}()

	// Membership baseline before anything can change it, then the feeds.
	b.members, b.names = b.snapshotMembers()
	b.svc.OnGuildUpdate(func() {
		select {
		case b.update <- struct{}{}:
		default:
		}
	})
	b.svc.OnMessage(b.onMessage)
	go b.watchMembers(ctx)

	b.emit(map[string]any{
		"type":        "ready",
		"fingerprint": b.self,
		"peerId":      b.svc.PeerID(),
		"name":        b.svc.DisplayName(),
		"guilds":      b.guildViews(b.guilds()),
	})

	lines := make(chan []byte)
	readErr := make(chan error, 1)
	go func() {
		r := bufio.NewReaderSize(in, 64*1024)
		for {
			line, err := readLine(r, maxBotLine)
			if err == errLineTooLong {
				b.fail(nil, fmt.Errorf("%w (limit %d bytes); discarded", errLineTooLong, maxBotLine))
				continue
			}
			if len(line) > 0 {
				select {
				case lines <- line:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				readErr <- err
				return
			}
		}
	}()

	var result error
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case err := <-readErr:
			if err != io.EOF {
				result = err
			}
			break loop
		case line := <-lines:
			c, err := parseBotCommand(line)
			if err != nil {
				b.fail(c.ID, err)
				continue
			}
			if c.Cmd == "" {
				continue
			}
			if b.handle(c) {
				break loop
			}
		}
	}

	// Stop producing and let the writer drain what is queued. Service
	// callbacks may still fire until the caller closes the Service; once done
	// is closed, emit never blocks on them.
	cancel()
	close(b.done)
	if werr := <-written; werr != nil && result == nil {
		result = werr
	}
	return result
}

// encodeLine renders one stdout line. Maps put "type" and then "id" first —
// the two keys a reader scans for — with the rest in sorted order.
func encodeLine(v any) ([]byte, error) {
	enc := func(x any) ([]byte, error) {
		var buf bytes.Buffer
		e := json.NewEncoder(&buf)
		e.SetEscapeHTML(false)
		if err := e.Encode(x); err != nil {
			return nil, err
		}
		return bytes.TrimRight(buf.Bytes(), "\n"), nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		line, err := enc(v)
		return append(line, '\n'), err
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		if k != "type" && k != "id" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range []string{"id", "type"} {
		if _, ok := m[k]; ok {
			keys = append([]string{k}, keys...)
		}
	}
	out := []byte{'{'}
	for i, k := range keys {
		if i > 0 {
			out = append(out, ',')
		}
		kb, _ := enc(k)
		vb, err := enc(m[k])
		if err != nil {
			return nil, err
		}
		out = append(append(append(out, kb...), ':'), vb...)
	}
	return append(out, '}', '\n'), nil
}

// runBot boots the identity and networking and hands stdin/stdout to the line
// protocol. stdout is reserved for protocol lines: anything else in the
// process that prints is pointed at stderr before the Service starts.
func runBot(allowFlag, allowFile string) error {
	allow, err := loadAllow(allowFlag, allowFile)
	if err != nil {
		return err
	}
	proto := os.Stdout
	os.Stdout = os.Stderr
	log.SetOutput(os.Stderr)

	dataDir, err := app.DataDir()
	if err != nil {
		return err
	}
	pass, err := readPassphrase()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := serviceConfig(dataDir, pass)
	cfg.Bot = true // declares itself; moderators' clients mark it (D6)
	svc, err := app.Start(ctx, cfg)
	if err != nil {
		return err
	}
	defer svc.Close()
	fmt.Fprintf(os.Stderr, "concord bot %s running in %s\n", svc.Fingerprint(), dataDir)
	// The one stored record that this account is a bot's: what lets
	// `concord agent pair --adopt` take it on, and refuse a person's.
	if err := markBotHome(dataDir); err != nil {
		log.Printf("concord bot: could not record that this is a bot's account: %v", err)
	}
	b := newBot(svc)
	b.allow = allow
	b.rpc = bridge.Attach(ctx, svc)
	b.fetchDir = filepath.Join(dataDir, "files", "fetched")
	// Absolute once, here: the checks in openBotFile compare against them,
	// and a relative path would relate to nothing.
	if b.home, err = filepath.Abs(dataDir); err != nil {
		return err
	}
	if root := os.Getenv("CONCORD_BOT_FILES"); root != "" {
		if b.filesRoot, err = filepath.Abs(root); err != nil {
			return err
		}
	}
	// Nothing fetched outlives the process that fetched it.
	_ = os.RemoveAll(b.fetchDir)
	defer os.RemoveAll(b.fetchDir)
	return b.run(ctx, os.Stdin, proto)
}

// fetch decrypts the first attachment named by token (an image or file token,
// bare "concord://..." or in its markdown form, as it appears in a message
// body) and writes it under fetchDir, named by its blob id. Images pass the
// same size and pixel bounds the app applies before showing one; large (v2)
// files are not supported.
func (b *bot) fetch(channelID, token string) (path, mime string, n int, err error) {
	if b.fetchDir == "" {
		return "", "", 0, errors.New("fetch: no directory to write to")
	}
	token = strings.TrimSpace(token)
	switch {
	case strings.HasPrefix(token, "concord://attach/"):
		token = "![image](" + token + ")"
	case strings.HasPrefix(token, "concord://file/"):
		token = "[file](" + token + ")"
	}
	items := mediatok.Parse(token)
	if len(items) == 0 {
		return "", "", 0, errors.New("fetch: no attachment token in text")
	}
	it := items[0]
	var dataURL string
	switch {
	case it.Kind == mediatok.Photo:
		dataURL, err = b.svc.FetchAttachment(channelID, it.BlobID, it.Keys, it.Subtype)
	case it.V == 1:
		dataURL, err = b.svc.FetchFile(channelID, it.BlobID, it.Keys, it.Mime)
	default:
		return "", "", 0, errors.New("fetch: large files are not supported")
	}
	if err != nil {
		return "", "", 0, err
	}
	head, body, ok := strings.Cut(dataURL, ";base64,")
	if !ok || !strings.HasPrefix(head, "data:") {
		return "", "", 0, errors.New("fetch: unexpected data")
	}
	plain, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return "", "", 0, err
	}
	mime = strings.TrimPrefix(head, "data:")
	ext := ".bin"
	if it.Kind == mediatok.Photo {
		ext = "." + it.Subtype
	}
	if err := os.MkdirAll(b.fetchDir, 0o700); err != nil {
		return "", "", 0, err
	}
	pruneFetched(b.fetchDir, time.Now())
	path = filepath.Join(b.fetchDir, it.BlobID+ext)
	if err := os.WriteFile(path, plain, 0o600); err != nil {
		return "", "", 0, err
	}
	return path, mime, len(plain), nil
}

// Fetched files are for reading once: the caller deletes one when done, and
// whatever it leaves is pruned here, so a busy guild cannot fill the disk. A
// file older than fetchTTL goes; past fetchMaxFiles or fetchMaxBytes the
// oldest go first. With the 25 MiB file cap the directory stays under about
// 90 MiB.
const (
	fetchTTL      = 10 * time.Minute
	fetchMaxFiles = 16
	fetchMaxBytes = 64 << 20
)

func pruneFetched(dir string, now time.Time) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type f struct {
		path string
		mod  time.Time
		size int64
	}
	var total int64
	var keep []f
	for _, e := range ents {
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if now.Sub(info.ModTime()) > fetchTTL {
			_ = os.Remove(p)
			continue
		}
		keep = append(keep, f{p, info.ModTime(), info.Size()})
		total += info.Size()
	}
	sort.Slice(keep, func(i, j int) bool { return keep[i].mod.Before(keep[j].mod) })
	// Leave room for the file about to be written.
	for len(keep) > 0 && (len(keep) >= fetchMaxFiles || total > fetchMaxBytes) {
		_ = os.Remove(keep[0].path)
		total -= keep[0].size
		keep = keep[1:]
	}
}

// diffReactions reports reactions added to or removed from a message since it
// was last seen, its own messages included: a thumbs-up on the bot's question
// is an answer. What a message already carried when the bot first saw it is
// history and is only recorded. The bot's own reactions are not reported.
func (b *bot) diffReactions(g domain.Guild, c domain.Channel, m domain.Message, sender string, fresh bool, since time.Time) {
	now := map[string]bool{}
	for emoji, fprs := range m.Reactions {
		for _, f := range fprs {
			now[emoji+"\x00"+f] = true
		}
	}
	b.mu.Lock()
	before, known := b.reacts[m.ID]
	if len(now) == 0 {
		delete(b.reacts, m.ID)
	} else {
		b.reacts[m.ID] = now
	}
	b.mu.Unlock()
	if fresh || !known && len(now) == 0 || m.Deleted || m.Sent.Before(since) && !known {
		return
	}
	var keys []string
	for k := range now {
		if !before[k] {
			keys = append(keys, "add\x00"+k)
		}
	}
	for k := range before {
		if !now[k] {
			keys = append(keys, "remove\x00"+k)
		}
	}
	if len(keys) == 0 {
		return
	}
	sort.Strings(keys)
	where := b.place(g)
	for _, k := range keys {
		parts := strings.SplitN(k, "\x00", 3)
		action, emoji, who := parts[0], parts[1], parts[2]
		if who == b.self {
			continue
		}
		b.emit(where.on(map[string]any{
			"type": "reaction", "action": action, "emoji": emoji,
			"channelId": c.ID, "channel": c.Name, "messageId": m.ID,
			"sender": who, "senderName": b.memberName(g.ID, who),
			"messageSender": sender, "onOwnMessage": sender == b.self,
		}))
	}
}

// canonFpr puts a fingerprint in the grouped form the core keys on
// ("XKK7 7JDA ..."), whatever spacing or case it was typed in.
func canonFpr(f string) string {
	raw := strings.ToUpper(strings.Join(strings.Fields(f), ""))
	var groups []string
	for len(raw) > 4 {
		groups, raw = append(groups, raw[:4]), raw[4:]
	}
	return strings.Join(append(groups, raw), " ")
}

// guilds is the service's guilds as this bot may see them: a restricted
// channel it is excluded from is left out of every listing and every
// lookup, as it is for a person (D2). The node already drops that channel's
// traffic; this keeps the names out of the bot's world too.
func (b *bot) guilds() []domain.Guild {
	gs := b.svc.Guilds()
	acc, ok := b.svc.(interface {
		ChannelAccessFlags(guildID, channelID string) (restricted, canView, canSend bool)
	})
	if !ok {
		return gs
	}
	for i := range gs {
		keep := make([]domain.Channel, 0, len(gs[i].Channels))
		for _, c := range gs[i].Channels {
			if _, canView, _ := acc.ChannelAccessFlags(gs[i].ID, c.ID); canView {
				keep = append(keep, c)
			}
		}
		gs[i].Channels = keep
	}
	return gs
}
