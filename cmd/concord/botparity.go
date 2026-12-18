package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/store"
)

// The commands that give a bot the rest of what a person does in a chat:
// change and remove its own words, pin, run a poll, read back history and
// threads, show typing, moderate where its roles allow, and leave. Each goes
// through the Service call the app's own button makes (internal/bridge), so a
// permission the bot lacks fails here exactly as it would for a person.
// docs/BOTS-PARITY.md maps every call the app makes to one of these.

// parityService is the slice of app.Service these commands use.
type parityService interface {
	EditMessage(channelID, targetID, newContent, dir string, sendID ...string) error
	DeleteMessage(channelID, targetID string) error
	PinMessage(channelID, targetID string, sendID ...string) error
	MessageByID(id string) (domain.Message, bool, error)
	Messages(channelID string, limit int) ([]domain.Message, error)
	MessagesBefore(channelID string, beforeNano int64, limit int) ([]domain.Message, error)
	SearchMessages(query string, limit int, filter ...store.SearchFilter) ([]domain.Message, error)
	ForumBoard(guildID, forumID string) (app.ForumBoard, error)
	CreateThread(guildID, forumID, title, firstMessage string, tagIDs []string) (domain.Channel, error)
	SendTyping(channelID string) error
	StopTyping(channelID string) error
	MarkReadLatest(channelIDs []string) (map[string]int64, error)
	LeaveGuild(guildID string) error
	SetNickname(guildID, nick string) error
	BlockUser(fingerprint string) error
	UnblockUser(fingerprint string) error
	ShareableInviteCode(guildID string) (string, error)
	GuildHasMember(guildID, fingerprint string) bool
	KickMember(guildID, fingerprint, reason string) error
	BanMember(guildID, targetFpr, reason string) error
	UnbanMember(guildID, targetFpr string) error
	MuteMember(guildID, targetFpr string, minutes int, reason string) error
	UnmuteMember(guildID, targetFpr string) error
}

// The real Service must keep offering every call here.
var _ parityService = (*app.Service)(nil)

// pollEmoji are the reactions that vote for options 1 to 10, as in the app
// (frontend lib/polls.js): a poll is a message, a vote is a reaction.
var pollEmoji = []string{"1️⃣", "2️⃣", "3️⃣", "4️⃣", "5️⃣", "6️⃣", "7️⃣", "8️⃣", "9️⃣", "🔟"}

// pollToken writes a poll as the app's composer does (encodePoll): the
// question cut at 300 characters, at most 10 options of 100 each.
func pollToken(q string, opts []string, multi bool) string {
	clip := func(s string, n int) string {
		r := []rune(s) // JS slices UTF-16 units; runes are close enough and never split one
		if len(r) > n {
			r = r[:n]
		}
		return string(r)
	}
	p := struct {
		Q     string   `json:"q"`
		Opts  []string `json:"opts"`
		Multi bool     `json:"multi"`
	}{Q: clip(q, 300), Multi: multi}
	for _, o := range opts {
		p.Opts = append(p.Opts, clip(o, 100))
	}
	raw, _ := json.Marshal(p)
	return "[poll](concord://poll/v1/" + base64.RawURLEncoding.EncodeToString(raw) + ")"
}

// Paging bounds for history, replies and search.
const (
	historyDefault = 50
	historyMax     = 200
	repliesScan    = 5000 // how far back "replies" looks
)

// parseWhen reads a time a script gave: RFC 3339 (the "sent" of an event or a
// history cursor) or Unix seconds.
func parseWhen(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Unix(n, 0), nil
	}
	return time.Time{}, fmt.Errorf("%q is not a time (RFC 3339 or Unix seconds)", s)
}

// view is a stored message as a "message" line, as the feed reports one.
func (b *bot) view(g domain.Guild, c domain.Channel, m domain.Message) botMessageEvent {
	sender := b.svc.AccountFingerprintOf(m.Sender)
	name := b.svc.NickOf(g.ID, sender)
	if name == "" && m.Kind == "" {
		name = m.Name
	}
	if name == "" {
		name = b.svc.ProfileName(sender)
	}
	why := b.svc.MentionReasons(m)
	return botMessageEvent{
		Type: "message", GuildID: g.ID, Guild: g.Name, ChannelID: c.ID, Channel: c.Name,
		MessageID: m.ID, Sender: sender, SenderName: name, Content: m.Content,
		ReplyTo: m.ReplyTo, Sent: m.Sent.UTC().Format(time.RFC3339Nano), Kind: m.Kind,
		DM: g.Kind == "dm", Edited: m.Edited, Pinned: m.Pinned,
		MentionsMe: len(why) > 0, MentionReasons: why,
		Unverified: m.Unverified, Mirrored: len(m.Origin) > 0,
	}
}

// visible drops what a person's view drops: deleted and expired rows and the
// words of anyone this bot has blocked.
func (b *bot) visible(m domain.Message) bool {
	return !m.Deleted && !m.Expired && !b.svc.SenderBlocked(m.Sender)
}

// guildRef finds one guild by id or exact name.
func (b *bot) guildRef(ref string) (domain.Guild, error) {
	var hit *domain.Guild
	gs := b.guilds()
	for i, g := range gs {
		if g.ID == ref || g.Name == ref {
			if hit != nil {
				return domain.Guild{}, fmt.Errorf("guild %q is ambiguous; use its id", ref)
			}
			hit = &gs[i]
		}
	}
	if hit == nil {
		return domain.Guild{}, fmt.Errorf("no guild %q", ref)
	}
	return *hit, nil
}

var errNoParity = errors.New("this build's service cannot do that")

// handleMore runs the commands in this file. ok is false for a command it
// does not know.
func (b *bot) handleMore(c botCommand) (ok bool) {
	ps, has := b.svc.(parityService)
	fail := func(err error) bool { b.fail(c.ID, err); return true }
	done := func(fields map[string]any) bool {
		if fields == nil {
			fields = map[string]any{"type": "ok", "cmd": c.Cmd}
		}
		b.reply(c.ID, fields)
		return true
	}
	switch c.Cmd {
	case "edit", "delete", "pin", "unpin", "poll", "vote", "history", "replies", "threads", "thread",
		"typing", "leave", "search", "read", "nick", "block", "unblock", "invite",
		"kick", "ban", "unban", "mute", "unmute":
	default:
		return false
	}
	if !has {
		return fail(errNoParity)
	}
	// Commands addressed to a channel.
	var g domain.Guild
	var ch domain.Channel
	switch c.Cmd {
	case "edit", "delete", "pin", "unpin", "poll", "vote", "history", "replies", "threads", "thread", "typing", "read":
		var err error
		if g, ch, err = resolveChannel(b.guilds(), c.Channel); err != nil {
			return fail(err)
		}
	case "leave", "nick", "invite", "kick", "ban", "unban", "mute", "unmute":
		var err error
		if g, err = b.guildRef(strings.TrimSpace(c.Guild)); err != nil {
			return fail(err)
		}
	}
	msg := strings.TrimSpace(c.Message)
	fpr := canonFpr(c.Fingerprint)
	switch c.Cmd {
	case "edit":
		if err := ps.EditMessage(ch.ID, msg, c.Text, ""); err != nil {
			return fail(err)
		}
		return done(map[string]any{"type": "ok", "cmd": "edit", "channelId": ch.ID, "messageId": msg})
	case "delete":
		if err := ps.DeleteMessage(ch.ID, msg); err != nil {
			return fail(err)
		}
		return done(map[string]any{"type": "ok", "cmd": "delete", "channelId": ch.ID, "messageId": msg})
	case "pin", "unpin":
		// The app's pin is a toggle; asked for a state, toggle only when the
		// message is not already in it.
		m, found, err := ps.MessageByID(msg)
		if err != nil {
			return fail(err)
		}
		if !found || m.ChannelID != ch.ID {
			return fail(fmt.Errorf("%s: no message %q in that channel", c.Cmd, msg))
		}
		if m.Pinned != (c.Cmd == "pin") {
			if err := ps.PinMessage(ch.ID, msg); err != nil {
				return fail(err)
			}
		}
		return done(map[string]any{"type": "ok", "cmd": c.Cmd, "channelId": ch.ID, "messageId": msg})
	case "poll":
		m, err := b.svc.SendMessage(ch.ID, pollToken(c.Text, c.Options, c.Multi), strings.TrimSpace(c.ReplyTo), "")
		if err != nil {
			return fail(err)
		}
		return done(map[string]any{"type": "sent", "channelId": ch.ID, "messageId": m.ID})
	case "vote":
		// A vote is the option's reaction, toggled as in the app: voting twice
		// takes it back.
		if err := b.svc.ToggleReaction(ch.ID, msg, pollEmoji[*c.Option-1]); err != nil {
			return fail(err)
		}
		return done(nil)
	case "history":
		return b.history(ps, g, ch, c)
	case "replies":
		var out []botMessageEvent
		before := time.Now().Add(time.Hour).UnixNano()
		for scanned := 0; scanned < repliesScan; {
			page, err := ps.MessagesBefore(ch.ID, before, historyMax)
			if err != nil {
				return fail(err)
			}
			for i := len(page) - 1; i >= 0; i-- {
				if m := page[i]; m.ReplyTo == msg && m.Kind == "" && b.visible(m) {
					out = append(out, b.view(g, ch, m))
				}
			}
			scanned += len(page)
			if len(page) < historyMax {
				break
			}
			before = page[0].Sent.UnixNano()
		}
		// Oldest first, as a thread reads.
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
		if out == nil {
			out = []botMessageEvent{}
		}
		return done(map[string]any{"type": "replies", "channelId": ch.ID, "messageId": msg, "messages": out})
	case "threads":
		board, err := ps.ForumBoard(g.ID, ch.ID)
		if err != nil {
			return fail(err)
		}
		posts := []map[string]any{}
		for _, p := range board.Posts {
			posts = append(posts, map[string]any{"channelId": p.ID, "title": p.Title,
				"pinned": p.Pinned, "solved": p.Solved, "author": p.AuthorFingerprint, "excerpt": p.Excerpt})
		}
		return done(map[string]any{"type": "threads", "channelId": ch.ID, "threads": posts})
	case "thread":
		t, err := ps.CreateThread(g.ID, ch.ID, c.Text, c.Body, nil)
		if err != nil {
			return fail(err)
		}
		return done(map[string]any{"type": "thread", "guildId": g.ID, "channelId": t.ID, "title": t.Name})
	case "typing":
		var err error
		if c.Stop {
			err = ps.StopTyping(ch.ID)
		} else {
			err = ps.SendTyping(ch.ID)
		}
		if err != nil {
			return fail(err)
		}
		return done(nil)
	case "read":
		if _, err := ps.MarkReadLatest([]string{ch.ID}); err != nil {
			return fail(err)
		}
		return done(nil)
	case "search":
		limit := c.Limit
		if limit <= 0 || limit > historyMax {
			limit = historyDefault
		}
		found, err := ps.SearchMessages(c.Text, limit)
		if err != nil {
			return fail(err)
		}
		out := []botMessageEvent{}
		gs := b.guilds()
		for _, m := range found {
			if !b.visible(m) {
				continue
			}
			// Only what this bot may see: a channel it is kept out of does
			// not resolve.
			if mg, mc, err := resolveChannel(gs, m.ChannelID); err == nil {
				out = append(out, b.view(mg, mc, m))
			}
		}
		return done(map[string]any{"type": "search", "messages": out})
	case "leave":
		if err := ps.LeaveGuild(g.ID); err != nil {
			return fail(err)
		}
		return done(map[string]any{"type": "ok", "cmd": "leave", "guildId": g.ID})
	case "nick":
		if err := ps.SetNickname(g.ID, c.Text); err != nil {
			return fail(err)
		}
		return done(nil)
	case "invite":
		code, err := ps.ShareableInviteCode(g.ID)
		if err != nil {
			return fail(err)
		}
		return done(map[string]any{"type": "invite", "guildId": g.ID, "invite": code})
	case "block":
		if err := ps.BlockUser(fpr); err != nil {
			return fail(err)
		}
		return done(nil)
	case "unblock":
		if err := ps.UnblockUser(fpr); err != nil {
			return fail(err)
		}
		return done(nil)
	case "kick":
		if !ps.GuildHasMember(g.ID, fpr) {
			return fail(errors.New("kick: member not found"))
		}
		if err := ps.KickMember(g.ID, fpr, c.Text); err != nil {
			return fail(err)
		}
		return done(nil)
	case "ban":
		if err := ps.BanMember(g.ID, fpr, c.Text); err != nil {
			return fail(err)
		}
		return done(nil)
	case "unban":
		if err := ps.UnbanMember(g.ID, fpr); err != nil {
			return fail(err)
		}
		return done(nil)
	case "mute":
		if err := ps.MuteMember(g.ID, fpr, c.Minutes, c.Text); err != nil {
			return fail(err)
		}
		return done(nil)
	case "unmute":
		if err := ps.UnmuteMember(g.ID, fpr); err != nil {
			return fail(err)
		}
		return done(nil)
	}
	return false
}

// history answers a page of a channel's stored messages, oldest first: the
// newest limit before "before" (default now), none older than "since". When
// older messages remain, "before" in the reply is the cursor for the next
// page back.
func (b *bot) history(ps parityService, g domain.Guild, ch domain.Channel, c botCommand) bool {
	limit := c.Limit
	if limit <= 0 {
		limit = historyDefault
	}
	if limit > historyMax {
		limit = historyMax
	}
	before := time.Now().Add(time.Hour)
	if c.Before != "" {
		t, err := parseWhen(c.Before)
		if err != nil {
			b.fail(c.ID, fmt.Errorf("history: before: %w", err))
			return true
		}
		before = t
	}
	var since time.Time
	if c.Since != "" {
		t, err := parseWhen(c.Since)
		if err != nil {
			b.fail(c.ID, fmt.Errorf("history: since: %w", err))
			return true
		}
		since = t
	}
	page, err := ps.MessagesBefore(ch.ID, before.UnixNano(), limit+1)
	if err != nil {
		b.fail(c.ID, err)
		return true
	}
	more := len(page) > limit
	if more {
		page = page[1:]
	}
	out := []botMessageEvent{}
	for _, m := range page {
		if m.Sent.Before(since) {
			more = false
			continue
		}
		if b.visible(m) {
			out = append(out, b.view(g, ch, m))
		}
	}
	reply := map[string]any{"type": "history", "channelId": ch.ID, "messages": out}
	if more && len(page) > 0 {
		reply["before"] = page[0].Sent.UTC().Format(time.RFC3339Nano)
	}
	b.reply(c.ID, reply)
	return true
}

// parseMore validates the commands in this file; known is false for a
// command it does not know.
func parseMore(c *botCommand) (known bool, err error) {
	need := func(field, val string) error {
		if strings.TrimSpace(val) == "" {
			return fmt.Errorf("%s: missing %q", c.Cmd, field)
		}
		return nil
	}
	all := func(errs ...error) error { return errors.Join(errs...) }
	switch c.Cmd {
	case "edit":
		err = all(need("channel", c.Channel), need("message", c.Message), need("text", c.Text))
	case "delete", "pin", "unpin", "replies":
		err = all(need("channel", c.Channel), need("message", c.Message))
	case "poll":
		err = all(need("channel", c.Channel), need("text", c.Text))
		if err == nil && (len(c.Options) < 2 || len(c.Options) > len(pollEmoji)) {
			err = fmt.Errorf("poll: %q takes 2 to %d options", "options", len(pollEmoji))
		}
	case "vote":
		err = all(need("channel", c.Channel), need("message", c.Message))
		if err == nil && (c.Option == nil || *c.Option < 1 || *c.Option > len(pollEmoji)) {
			err = fmt.Errorf("vote: %q is an option number, 1 to %d", "option", len(pollEmoji))
		}
	case "history", "threads", "typing", "read":
		err = need("channel", c.Channel)
	case "thread":
		err = all(need("channel", c.Channel), need("text", c.Text))
	case "search":
		err = need("text", c.Text)
	case "leave", "invite":
		err = need("guild", c.Guild)
	case "nick":
		err = need("guild", c.Guild) // empty text clears the nickname
	case "block", "unblock":
		err = need("fingerprint", c.Fingerprint)
	case "kick", "ban", "unban", "unmute":
		err = all(need("guild", c.Guild), need("fingerprint", c.Fingerprint))
	case "mute":
		err = all(need("guild", c.Guild), need("fingerprint", c.Fingerprint))
		if err == nil && c.Minutes <= 0 {
			err = fmt.Errorf("mute: %q must be a positive number", "minutes")
		}
	default:
		return false, nil
	}
	return true, err
}
