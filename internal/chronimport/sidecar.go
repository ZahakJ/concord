package chronimport

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// The guild sidecar: what a channel export does not carry.
//
// DiscordChatExporter writes messages, one file per channel, and nothing about
// the server they sat in: no roles, no emoji or sticker packs, no guild art, no
// channels that held no messages, no forum tags. An exporter that knows the
// server (the owner's own bot) writes those beside the channel files as
// guild.json, with any pictures under assets/. Everything in it is optional,
// and an export without it imports exactly as before.
//
// It is untrusted input like every other file in an export. It is opened with
// the same no-links, no-escape walk as an attachment (OpenLocalAsset), read
// under a size cap, decoded one entry at a time so one odd entry costs only
// itself, and held to per-kind count caps. Every path it names is an asset path
// and goes through the same walk again when it is read; every picture is
// checked by its bytes, not its name (ReadImageAsset).

// SidecarName is the sidecar's file name in the export root. ExportFiles skips
// it: it is not a channel.
const SidecarName = "guild.json"

const (
	maxSidecarBytes      = 8 << 20
	maxSidecarCategories = 500
	maxSidecarChannels   = 5000
	maxSidecarRoles      = 250
	maxSidecarMembers    = 200000
	maxSidecarEmojis     = 1000
	maxSidecarStickers   = 500
	maxSidecarTags       = 20
)

// Sidecar is the decoded guild.json.
type Sidecar struct {
	Version    int
	Guild      SidecarGuild
	Categories []SidecarCategory
	Channels   []SidecarChannel
	Roles      []SidecarRole
	Members    []SidecarMember
	Emojis     []SidecarEmoji
	Stickers   []SidecarSticker
	// Dropped counts entries that did not decode or were over a cap.
	Dropped int
}

type SidecarGuild struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Icon        string `json:"icon"`
	Banner      string `json:"banner"`
	Splash      string `json:"splash"`
}

type SidecarCategory struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Position int    `json:"position"`
}

type SidecarTag struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	EmojiID   string `json:"emojiId"`
	EmojiName string `json:"emojiName"`
	Moderated bool   `json:"moderated"`
}

// SidecarChannel is one channel or thread, with Discord's numeric type.
type SidecarChannel struct {
	ID               string       `json:"id"`
	Name             string       `json:"name"`
	Type             int          `json:"type"`
	ParentID         string       `json:"parentId"`
	Position         int          `json:"position"`
	Topic            string       `json:"topic"`
	NSFW             bool         `json:"nsfw"`
	RateLimitPerUser int          `json:"rateLimitPerUser"`
	AvailableTags    []SidecarTag `json:"availableTags"`
	AppliedTags      []string     `json:"appliedTags"`
	Archived         bool         `json:"archived"`
	Locked           bool         `json:"locked"`
}

type SidecarRole struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Color        string `json:"color"`
	Position     int    `json:"position"`
	Hoist        bool   `json:"hoist"`
	Mentionable  bool   `json:"mentionable"`
	Managed      bool   `json:"managed"`
	Icon         string `json:"icon"`
	UnicodeEmoji string `json:"unicodeEmoji"`
}

type SidecarMember struct {
	ID         string   `json:"id"`
	Username   string   `json:"username"`
	GlobalName string   `json:"globalName"`
	Nickname   string   `json:"nickname"`
	Roles      []string `json:"roles"`
	Avatar     string   `json:"avatar"`
	Bot        bool     `json:"bot"`
}

type SidecarEmoji struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Animated bool   `json:"animated"`
	File     string `json:"file"`
}

type SidecarSticker struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Tags        string `json:"tags"`
	Format      string `json:"format"`
	File        string `json:"file"`
}

// Discord channel types the sidecar uses.
const (
	DiscordText         = 0
	DiscordVoice        = 2
	DiscordAnnouncement = 5
	DiscordNewsThread   = 10
	DiscordPublicThread = 11
	DiscordPrivThread   = 12
	DiscordStage        = 13
	DiscordForum        = 15
	DiscordMedia        = 16
)

// IsThreadType reports whether a Discord channel type is a thread or a forum post.
func IsThreadType(t int) bool {
	return t == DiscordNewsThread || t == DiscordPublicThread || t == DiscordPrivThread
}

// ConcordType maps a Discord channel type onto the channel types Concord has.
// A stage is a voice room; a media channel is a forum of pictures. Threads map
// to "thread" and are created under their parent.
func ConcordType(t int) string {
	switch t {
	case DiscordVoice, DiscordStage:
		return "voice"
	case DiscordAnnouncement:
		return "announcement"
	case DiscordForum, DiscordMedia:
		return "forum"
	case DiscordNewsThread, DiscordPublicThread, DiscordPrivThread:
		return "thread"
	}
	return "text"
}

// voiceLike reports whether Discord sorts a channel type after the text-like
// ones of its category, as its sidebar does.
func voiceLike(t int) bool { return t == DiscordVoice || t == DiscordStage }

// LoadSidecar reads guild.json from an export root, or returns nil when there
// is none. A sidecar that is present but not readable is an error the caller
// reports; the channel files still import.
func LoadSidecar(dir string) (*Sidecar, error) {
	f, ok := OpenLocalAsset(dir, SidecarName)
	if !ok {
		return nil, nil
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxSidecarBytes+1))
	if err != nil {
		return nil, fmt.Errorf("chronimport: %s: %w", SidecarName, err)
	}
	if len(raw) > maxSidecarBytes {
		return nil, fmt.Errorf("chronimport: %s is over %d MiB", SidecarName, maxSidecarBytes>>20)
	}
	return parseSidecar(raw)
}

func parseSidecar(raw []byte) (*Sidecar, error) {
	var top struct {
		Version    int               `json:"version"`
		Guild      json.RawMessage   `json:"guild"`
		Categories []json.RawMessage `json:"categories"`
		Channels   []json.RawMessage `json:"channels"`
		Roles      []json.RawMessage `json:"roles"`
		Members    []json.RawMessage `json:"members"`
		Emojis     []json.RawMessage `json:"emojis"`
		Stickers   []json.RawMessage `json:"stickers"`
	}
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, fmt.Errorf("chronimport: %s is not readable: %w", SidecarName, err)
	}
	if top.Version != 1 {
		return nil, fmt.Errorf("chronimport: %s is version %d; this build reads version 1", SidecarName, top.Version)
	}
	sc := &Sidecar{Version: 1}
	if len(top.Guild) > 0 && json.Unmarshal(top.Guild, &sc.Guild) != nil {
		sc.Dropped++
		sc.Guild = SidecarGuild{}
	}
	sc.Categories = decodeEntries[SidecarCategory](top.Categories, maxSidecarCategories, &sc.Dropped)
	sc.Channels = decodeEntries[SidecarChannel](top.Channels, maxSidecarChannels, &sc.Dropped)
	sc.Roles = decodeEntries[SidecarRole](top.Roles, maxSidecarRoles, &sc.Dropped)
	sc.Members = decodeEntries[SidecarMember](top.Members, maxSidecarMembers, &sc.Dropped)
	sc.Emojis = decodeEntries[SidecarEmoji](top.Emojis, maxSidecarEmojis, &sc.Dropped)
	sc.Stickers = decodeEntries[SidecarSticker](top.Stickers, maxSidecarStickers, &sc.Dropped)
	for i := range sc.Channels {
		c := &sc.Channels[i]
		if len(c.AvailableTags) > maxSidecarTags {
			c.AvailableTags = c.AvailableTags[:maxSidecarTags]
		}
		if len(c.AppliedTags) > maxSidecarTags {
			c.AppliedTags = c.AppliedTags[:maxSidecarTags]
		}
	}
	for i := range sc.Members {
		if len(sc.Members[i].Roles) > maxSidecarRoles {
			sc.Members[i].Roles = sc.Members[i].Roles[:maxSidecarRoles]
		}
	}
	return sc, nil
}

// decodeEntries decodes each element on its own; one that fails, has no id, or
// is past the cap is counted in dropped rather than failing the file.
func decodeEntries[T any](raws []json.RawMessage, max int, dropped *int) []T {
	out := make([]T, 0, min(len(raws), max))
	for _, r := range raws {
		if len(out) == max {
			*dropped++
			continue
		}
		var v T
		if json.Unmarshal(r, &v) != nil || strings.TrimSpace(idOf(any(v))) == "" {
			*dropped++
			continue
		}
		out = append(out, v)
	}
	return out
}

func idOf(v any) string {
	switch t := v.(type) {
	case SidecarCategory:
		return t.ID
	case SidecarChannel:
		return t.ID
	case SidecarRole:
		return t.ID
	case SidecarMember:
		return t.ID
	case SidecarEmoji:
		return t.ID
	case SidecarSticker:
		return t.ID
	}
	return ""
}

// ChannelByID finds a sidecar channel.
func (sc *Sidecar) ChannelByID(id string) (SidecarChannel, bool) {
	if sc == nil {
		return SidecarChannel{}, false
	}
	for _, c := range sc.Channels {
		if c.ID == id {
			return c, true
		}
	}
	return SidecarChannel{}, false
}

// CategoryByID finds a sidecar category.
func (sc *Sidecar) CategoryByID(id string) (SidecarCategory, bool) {
	if sc == nil {
		return SidecarCategory{}, false
	}
	for _, c := range sc.Categories {
		if c.ID == id {
			return c, true
		}
	}
	return SidecarCategory{}, false
}

// SidebarOrder lists the sidecar's channels in Discord's sidebar order:
// uncategorised channels first, then each category by position; inside each,
// text-like channels by position, then voice-like ones; every thread straight
// after its parent, in position order. A thread whose parent is absent goes last.
func (sc *Sidecar) SidebarOrder() []SidecarChannel {
	if sc == nil {
		return nil
	}
	catPos := map[string]int{}
	for _, c := range sc.Categories {
		catPos[c.ID] = c.Position
	}
	var top []SidecarChannel
	threads := map[string][]SidecarChannel{}
	present := map[string]bool{}
	for _, c := range sc.Channels {
		if !IsThreadType(c.Type) {
			present[c.ID] = true
		}
	}
	var orphans []SidecarChannel
	for _, c := range sc.Channels {
		switch {
		case IsThreadType(c.Type) && present[c.ParentID]:
			threads[c.ParentID] = append(threads[c.ParentID], c)
		case IsThreadType(c.Type):
			orphans = append(orphans, c)
		default:
			top = append(top, c)
		}
	}
	key := func(c SidecarChannel) (int, int, int, int) {
		cp, has := catPos[c.ParentID]
		group := 0
		if has {
			group = 1
		}
		v := 0
		if voiceLike(c.Type) {
			v = 1
		}
		return group, cp, v, c.Position
	}
	less := func(a, b SidecarChannel) bool {
		a1, a2, a3, a4 := key(a)
		b1, b2, b3, b4 := key(b)
		if a1 != b1 {
			return a1 < b1
		}
		if a2 != b2 {
			return a2 < b2
		}
		if a3 != b3 {
			return a3 < b3
		}
		if a4 != b4 {
			return a4 < b4
		}
		return a.ID < b.ID
	}
	sortStable(top, less)
	out := make([]SidecarChannel, 0, len(sc.Channels))
	for _, c := range top {
		out = append(out, c)
		ts := threads[c.ID]
		sortStable(ts, func(a, b SidecarChannel) bool {
			if a.Position != b.Position {
				return a.Position < b.Position
			}
			return a.ID < b.ID
		})
		out = append(out, ts...)
	}
	return append(out, orphans...)
}

// SortedCategories is the categories in sidebar order.
func (sc *Sidecar) SortedCategories() []SidecarCategory {
	if sc == nil {
		return nil
	}
	out := append([]SidecarCategory(nil), sc.Categories...)
	sortStable(out, func(a, b SidecarCategory) bool {
		if a.Position != b.Position {
			return a.Position < b.Position
		}
		return a.ID < b.ID
	})
	return out
}

func sortStable[T any](s []T, less func(a, b T) bool) {
	// insertion sort: stable, and these lists are a few hundred long at most
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && less(s[j], s[j-1]); j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
