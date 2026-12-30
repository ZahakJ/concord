package discord

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// The few Discord objects the bridge reads, with the fields it uses. Every
// value from Discord is checked after decoding: ids are snowflakes, strings
// are valid UTF-8 under a cap, lists are bounded. A value that fails is
// refused whole, not repaired.

var snowflakeRe = regexp.MustCompile(`^[0-9]{1,20}$`)

// Caps on what one object may hold. Each is above Discord's own limit.
const (
	maxName        = 256      // user, channel, role, guild and emoji names
	maxTopic       = 4096     // a channel topic (Discord: 1024)
	maxContent     = 16 << 10 // a message body in bytes (Discord: 4000 chars)
	maxURL         = 2048     // an attachment or avatar URL
	maxAttachments = 32       // Discord: 10
	maxReactions   = 64       // distinct reactions shown on one message
	maxEmbeds      = 16       // Discord: 10
	maxMentions    = 512      // users or roles mentioned
	maxOverwrites  = 512      // permission overwrites on a channel
	maxRolesOfUser = 512      // roles held by one member
	maxListLen     = 1000     // guild channels, roles, emoji, members per page
	maxHash        = 128      // avatar and icon hashes
	maxPermissions = 40       // a permissions bitfield as a decimal string
	maxFileSize    = 1 << 40  // an attachment's claimed size
	maxColor       = 0xFFFFFF // a role colour
	maxTimeLen     = 64       // an ISO 8601 time
	maxChannelType = 64       // channel and message types are small integers
	maxMessageType = 64
	maxPosition    = 1 << 20
	maxSnapshots   = 4    // forwarded messages on one message (Discord: 1)
	maxPollAnswers = 16   // Discord: 10
	maxPollText    = 1024 // a question (Discord: 300 chars) or an answer (55)
)

var errShape = errors.New("discord: an object from Discord failed validation")

func shapeErr(what string) error { return fmt.Errorf("%w: %s", errShape, what) }

func snowflake(s string) bool { return snowflakeRe.MatchString(s) }

// optSnowflake: empty, or a snowflake.
func optSnowflake(s string) bool { return s == "" || snowflake(s) }

func text(s string, n int) bool {
	return len(s) <= n && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func isoTime(s string, required bool) bool {
	if s == "" {
		return !required
	}
	if len(s) > maxTimeLen {
		return false
	}
	_, err := time.Parse(time.RFC3339Nano, s)
	return err == nil
}

// User is a Discord account.
type User struct {
	ID            string `json:"id"`
	Username      string `json:"username"`
	GlobalName    string `json:"global_name"`
	Discriminator string `json:"discriminator"`
	Avatar        string `json:"avatar"`
	Bot           bool   `json:"bot"`
	System        bool   `json:"system"`
}

func (u *User) validate() error {
	if !snowflake(u.ID) || !text(u.Username, maxName) || !text(u.GlobalName, maxName) ||
		!text(u.Discriminator, 8) || !text(u.Avatar, maxHash) {
		return shapeErr("user")
	}
	return nil
}

// Guild is a Discord server.
type Guild struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Icon    string `json:"icon"`
	OwnerID string `json:"owner_id"`
}

func (g *Guild) validate() error {
	if !snowflake(g.ID) || !text(g.Name, maxName) || !text(g.Icon, maxHash) || !optSnowflake(g.OwnerID) {
		return shapeErr("guild")
	}
	return nil
}

// Overwrite is a channel's permission overwrite for a role (0) or member (1).
type Overwrite struct {
	ID    string `json:"id"`
	Type  int    `json:"type"`
	Allow string `json:"allow"`
	Deny  string `json:"deny"`
}

// Channel is a channel, category or thread.
type Channel struct {
	ID          string      `json:"id"`
	Type        int         `json:"type"`
	GuildID     string      `json:"guild_id"`
	Name        string      `json:"name"`
	Topic       string      `json:"topic"`
	ParentID    string      `json:"parent_id"`
	Position    int         `json:"position"`
	NSFW        bool        `json:"nsfw"`
	Overwrites  []Overwrite `json:"permission_overwrites"`
	LastMessage string      `json:"last_message_id"`
	// A forum's tags, and the tags a forum post carries.
	AvailableTags []ForumTag `json:"available_tags"`
	AppliedTags   []string   `json:"applied_tags"`
	// A thread's state.
	ThreadMetadata *ThreadMetadata `json:"thread_metadata"`
}

// ForumTag is one tag a forum offers its posts.
type ForumTag struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ThreadMetadata is a thread's archive state.
type ThreadMetadata struct {
	Archived         bool   `json:"archived"`
	ArchiveTimestamp string `json:"archive_timestamp"`
	Locked           bool   `json:"locked"`
}

// maxTags caps a forum's tags (Discord: 20).
const maxTags = 64

func (c *Channel) validate() error {
	if !snowflake(c.ID) || c.Type < 0 || c.Type > maxChannelType || !optSnowflake(c.GuildID) ||
		!text(c.Name, maxName) || !text(c.Topic, maxTopic) || !optSnowflake(c.ParentID) ||
		c.Position < -maxPosition || c.Position > maxPosition || !optSnowflake(c.LastMessage) ||
		len(c.Overwrites) > maxOverwrites || len(c.AvailableTags) > maxTags || len(c.AppliedTags) > maxTags ||
		(c.ThreadMetadata != nil && !isoTime(c.ThreadMetadata.ArchiveTimestamp, false)) {
		return shapeErr("channel")
	}
	for _, t := range c.AvailableTags {
		if !snowflake(t.ID) || !text(t.Name, maxName) {
			return shapeErr("forum tag")
		}
	}
	for _, id := range c.AppliedTags {
		if !snowflake(id) {
			return shapeErr("applied tag")
		}
	}
	for _, o := range c.Overwrites {
		if !snowflake(o.ID) || (o.Type != 0 && o.Type != 1) || !permissions(o.Allow) || !permissions(o.Deny) {
			return shapeErr("channel overwrite")
		}
	}
	return nil
}

func permissions(s string) bool {
	if s == "" || len(s) > maxPermissions {
		return s == ""
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// Role is a guild role.
type Role struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Color       int    `json:"color"`
	Position    int    `json:"position"`
	Permissions string `json:"permissions"`
	Managed     bool   `json:"managed"`
	Hoist       bool   `json:"hoist"`
}

func (r *Role) validate() error {
	if !snowflake(r.ID) || !text(r.Name, maxName) || r.Color < 0 || r.Color > maxColor ||
		r.Position < -maxPosition || r.Position > maxPosition || !permissions(r.Permissions) {
		return shapeErr("role")
	}
	return nil
}

// Emoji is a custom emoji (ID set) or, in a reaction, a Unicode one.
type Emoji struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Animated bool   `json:"animated"`
}

func (e *Emoji) validate() error {
	if !optSnowflake(e.ID) || !text(e.Name, maxName) || (e.ID == "" && e.Name == "") {
		return shapeErr("emoji")
	}
	return nil
}

// Member is a user's membership of a guild.
type Member struct {
	User     *User    `json:"user"`
	Nick     string   `json:"nick"`
	Avatar   string   `json:"avatar"`
	Roles    []string `json:"roles"`
	JoinedAt string   `json:"joined_at"`
}

func (m *Member) validate() error {
	if m.User != nil {
		if err := m.User.validate(); err != nil {
			return err
		}
	}
	if !text(m.Nick, maxName) || !text(m.Avatar, maxHash) || len(m.Roles) > maxRolesOfUser || !isoTime(m.JoinedAt, false) {
		return shapeErr("member")
	}
	for _, r := range m.Roles {
		if !snowflake(r) {
			return shapeErr("member role")
		}
	}
	return nil
}

// Attachment is a file on a message.
type Attachment struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	Size        int64  `json:"size"`
	URL         string `json:"url"`
	ContentType string `json:"content_type"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
}

func (a *Attachment) validate() error {
	if !snowflake(a.ID) || !text(a.Filename, maxName) || a.Size < 0 || a.Size > maxFileSize ||
		!text(a.URL, maxURL) || !strings.HasPrefix(a.URL, "https://") || !text(a.ContentType, maxName) ||
		a.Width < 0 || a.Height < 0 || a.Width > 1<<20 || a.Height > 1<<20 {
		return shapeErr("attachment")
	}
	return nil
}

// Reaction is one emoji's tally on a message.
type Reaction struct {
	Count int   `json:"count"`
	Emoji Emoji `json:"emoji"`
	// Me: the bot's own account is among those counted.
	Me bool `json:"me"`
}

// MessageReference points at the message a reply answers.
type MessageReference struct {
	Type      int    `json:"type"` // 0 a reply, 1 a forward
	MessageID string `json:"message_id"`
	ChannelID string `json:"channel_id"`
	GuildID   string `json:"guild_id"`
}

// Message is a message, as REST returns it and as MESSAGE_CREATE and
// MESSAGE_UPDATE carry it.
type Message struct {
	ID              string            `json:"id"`
	ChannelID       string            `json:"channel_id"`
	GuildID         string            `json:"guild_id"`
	Author          User              `json:"author"`
	Member          *Member           `json:"member"`
	Content         string            `json:"content"`
	Timestamp       string            `json:"timestamp"`
	EditedTimestamp string            `json:"edited_timestamp"`
	Type            int               `json:"type"`
	Attachments     []Attachment      `json:"attachments"`
	Embeds          Lenient[Embed]    `json:"embeds"`
	Stickers        Lenient[Sticker]  `json:"sticker_items"`
	Components      json.RawMessage   `json:"components"` // read by Parts
	Reactions       []Reaction        `json:"reactions"`
	Mentions        []User            `json:"mentions"`
	MentionRoles    []string          `json:"mention_roles"`
	Reference       *MessageReference `json:"message_reference"`
	Pinned          bool              `json:"pinned"`
	WebhookID       string            `json:"webhook_id"`
	Flags           int               `json:"flags"`
	// A forward carries the forwarded message's text here, not in Content.
	Snapshots []MessageSnapshot `json:"message_snapshots"`
	Poll      *Poll             `json:"poll"`
}

// MessageSnapshot is a forwarded message as the forward carries it.
type MessageSnapshot struct {
	Message struct {
		Content     string       `json:"content"`
		Mentions    []User       `json:"mentions"`
		Attachments []Attachment `json:"attachments"`
		// What the forwarded message showed beside its text.
		Embeds     Lenient[Embed]   `json:"embeds"`
		Stickers   Lenient[Sticker] `json:"sticker_items"`
		Components json.RawMessage  `json:"components"`
	} `json:"message"`
}

// Poll is a poll's question and its answers' words.
type Poll struct {
	Question PollMedia `json:"question"`
	Answers  []struct {
		Media PollMedia `json:"poll_media"`
	} `json:"answers"`
}

// PollMedia is a poll question's or answer's words.
type PollMedia struct {
	Text string `json:"text"`
}

func (m *Message) validate() error {
	if !snowflake(m.ID) || !snowflake(m.ChannelID) || !optSnowflake(m.GuildID) ||
		!text(m.Content, maxContent) || !isoTime(m.Timestamp, true) || !isoTime(m.EditedTimestamp, false) ||
		m.Type < 0 || m.Type > maxMessageType || !optSnowflake(m.WebhookID) ||
		len(m.Attachments) > maxAttachments || len(m.Embeds) > maxEmbeds || len(m.Reactions) > maxReactions ||
		len(m.Mentions) > maxMentions || len(m.MentionRoles) > maxMentions {
		return shapeErr("message")
	}
	if err := m.Author.validate(); err != nil {
		return err
	}
	if m.Member != nil {
		if err := m.Member.validate(); err != nil {
			return err
		}
	}
	for i := range m.Attachments {
		if err := m.Attachments[i].validate(); err != nil {
			return err
		}
	}
	for i := range m.Reactions {
		if m.Reactions[i].Count < 0 {
			return shapeErr("reaction")
		}
		if err := m.Reactions[i].Emoji.validate(); err != nil {
			return err
		}
	}
	for i := range m.Mentions {
		if err := m.Mentions[i].validate(); err != nil {
			return err
		}
	}
	for _, r := range m.MentionRoles {
		if !snowflake(r) {
			return shapeErr("mentioned role")
		}
	}
	return validateCarried(m.Reference, m.Snapshots, m.Poll)
}

// validateCarried checks what a message carries beside its own words: what it
// points at, the messages it forwards, a poll.
func validateCarried(r *MessageReference, snaps []MessageSnapshot, p *Poll) error {
	if r != nil && (r.Type < 0 || r.Type > maxMessageType || !optSnowflake(r.MessageID) || !optSnowflake(r.ChannelID) || !optSnowflake(r.GuildID)) {
		return shapeErr("message reference")
	}
	if len(snaps) > maxSnapshots {
		return shapeErr("forwarded messages")
	}
	for i := range snaps {
		sm := &snaps[i].Message
		if !text(sm.Content, maxContent) || len(sm.Mentions) > maxMentions || len(sm.Attachments) > maxAttachments || len(sm.Embeds) > maxEmbeds {
			return shapeErr("forwarded message")
		}
		for j := range sm.Mentions {
			if err := sm.Mentions[j].validate(); err != nil {
				return err
			}
		}
		for j := range sm.Attachments {
			if err := sm.Attachments[j].validate(); err != nil {
				return err
			}
		}
	}
	if p != nil {
		if !text(p.Question.Text, maxPollText) || len(p.Answers) > maxPollAnswers {
			return shapeErr("poll")
		}
		for _, a := range p.Answers {
			if !text(a.Media.Text, maxPollText) {
				return shapeErr("poll answer")
			}
		}
	}
	return nil
}

// list is a bounded list of validated objects.
type list[T any, P interface {
	*T
	validator
}] []T

func (l *list[T, P]) validate() error {
	if len(*l) > maxListLen {
		return shapeErr("list too long")
	}
	for i := range *l {
		if err := P(&(*l)[i]).validate(); err != nil {
			return err
		}
	}
	return nil
}

// DecodeMessage decodes one message from Discord's JSON, strictly, as every
// message from REST and the gateway is decoded.
func DecodeMessage(b []byte) (*Message, error) {
	if len(b) > maxResponseBytes {
		return nil, shapeErr("message too large")
	}
	var m Message
	if err := decodeStrict(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// MessageUpdate is MESSAGE_UPDATE's data as the mirror reads it. Discord
// may send a partial message: Content is nil when the update does not touch
// the text. An update without an edit time is not the author's: it is how a
// link's preview arrives, some time after the message.
type MessageUpdate struct {
	ID              string  `json:"id"`
	ChannelID       string  `json:"channel_id"`
	GuildID         string  `json:"guild_id"`
	Content         *string `json:"content"`
	EditedTimestamp string  `json:"edited_timestamp"`
	Mentions        []User  `json:"mentions"`
	// What the message shows beside its text after the edit: an edit
	// replaces the whole body, so a card left out of it would be erased.
	Embeds     Lenient[Embed]   `json:"embeds"`
	Stickers   Lenient[Sticker] `json:"sticker_items"`
	Components json.RawMessage  `json:"components"`
	// The words a forward or a poll carries are not in Content, and would be
	// erased the same way.
	Reference *MessageReference `json:"message_reference"`
	Snapshots []MessageSnapshot `json:"message_snapshots"`
	Poll      *Poll             `json:"poll"`
}

func (u *MessageUpdate) validate() error {
	if !snowflake(u.ID) || !snowflake(u.ChannelID) || !optSnowflake(u.GuildID) ||
		(u.Content != nil && !text(*u.Content, maxContent)) || !isoTime(u.EditedTimestamp, false) ||
		len(u.Mentions) > maxMentions || len(u.Embeds) > maxEmbeds {
		return shapeErr("message update")
	}
	for i := range u.Mentions {
		if err := u.Mentions[i].validate(); err != nil {
			return err
		}
	}
	return validateCarried(u.Reference, u.Snapshots, u.Poll)
}

// DecodeMessageUpdate decodes MESSAGE_UPDATE's data, strictly.
func DecodeMessageUpdate(b []byte) (*MessageUpdate, error) {
	if len(b) > maxResponseBytes {
		return nil, shapeErr("message update too large")
	}
	var u MessageUpdate
	if err := decodeStrict(b, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// MessageDelete is MESSAGE_DELETE's data, and MESSAGE_DELETE_BULK's with
// IDs in place of ID.
type MessageDelete struct {
	ID        string   `json:"id"`
	IDs       []string `json:"ids"`
	ChannelID string   `json:"channel_id"`
	GuildID   string   `json:"guild_id"`
}

func (d *MessageDelete) validate() error {
	if !optSnowflake(d.ID) || !snowflake(d.ChannelID) || !optSnowflake(d.GuildID) || len(d.IDs) > maxListLen ||
		(d.ID == "") == (len(d.IDs) == 0) {
		return shapeErr("message delete")
	}
	for _, id := range d.IDs {
		if !snowflake(id) {
			return shapeErr("message delete")
		}
	}
	return nil
}

// DecodeMessageDelete decodes MESSAGE_DELETE's or MESSAGE_DELETE_BULK's
// data, strictly.
func DecodeMessageDelete(b []byte) (*MessageDelete, error) {
	if len(b) > maxResponseBytes {
		return nil, shapeErr("message delete too large")
	}
	var d MessageDelete
	if err := decodeStrict(b, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// DecodeChannel decodes a channel or thread (THREAD_CREATE, THREAD_UPDATE),
// strictly.
func DecodeChannel(b []byte) (*Channel, error) {
	if len(b) > maxResponseBytes {
		return nil, shapeErr("channel too large")
	}
	var c Channel
	if err := decodeStrict(b, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// MessagePointer is what the reaction events (MESSAGE_REACTION_ADD,
// _REMOVE, _REMOVE_ALL, _REMOVE_EMOJI) and CHANNEL_PINS_UPDATE carry that
// the mirror reads: where something changed. What changed is read over
// REST, so a storm of reactions is one request.
type MessagePointer struct {
	MessageID string `json:"message_id"`
	ChannelID string `json:"channel_id"`
	GuildID   string `json:"guild_id"`
}

func (p *MessagePointer) validate() error {
	if !optSnowflake(p.MessageID) || !snowflake(p.ChannelID) || !optSnowflake(p.GuildID) {
		return shapeErr("message pointer")
	}
	return nil
}

// DecodeMessagePointer decodes a reaction event's or a pins update's data,
// strictly.
func DecodeMessagePointer(b []byte) (*MessagePointer, error) {
	if len(b) > maxResponseBytes {
		return nil, shapeErr("event too large")
	}
	var p MessagePointer
	if err := decodeStrict(b, &p); err != nil {
		return nil, err
	}
	return &p, nil
}
