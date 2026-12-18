package chronimport

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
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
// through a reader that stops at the size cap, and decoded as a stream, one
// array element at a time, with each count cap enforced while it is read
// (decodeSidecar); one odd entry costs only itself. Every path it names is an asset path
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
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Type             int       `json:"type"`
	ParentID         string    `json:"parentId"`
	Position         int       `json:"position"`
	Topic            string    `json:"topic"`
	NSFW             bool      `json:"nsfw"`
	RateLimitPerUser int       `json:"rateLimitPerUser"`
	AvailableTags    TagList   `json:"availableTags"`
	AppliedTags      TagIDList `json:"appliedTags"`
	Archived         bool      `json:"archived"`
	Locked           bool      `json:"locked"`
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
	Roles      RoleList `json:"roles"`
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
	return parseSidecar(raw)
}

// errSidecarTooBig is the byte cap.
var errSidecarTooBig = fmt.Errorf("chronimport: %s is over %d MiB", SidecarName, maxSidecarBytes>>20)

// parseSidecar walks the sidecar's top-level object itself rather than
// handing the whole file to encoding/json. Each array is visited element by
// element and its count cap is enforced as it is walked: an element under the
// cap is decoded from its own slice of the file (no copy), one past the cap
// is stepped over by skipJSONValue and never built. So what a hostile file can
// make the importer allocate is bounded by the caps, not by how many entries
// it lists (an 8 MiB list of four million zeros used to cost 1.9 GiB). One
// element of the wrong shape or without an id is counted in Dropped and costs
// only itself; broken syntax fails the file.
func parseSidecar(raw []byte) (*Sidecar, error) {
	if len(raw) > maxSidecarBytes {
		return nil, errSidecarTooBig
	}
	bad := func(err error) (*Sidecar, error) {
		return nil, fmt.Errorf("chronimport: %s is not readable: %w", SidecarName, err)
	}
	sc := &Sidecar{}
	version := 0
	err := walkObject(raw, func(key string, val []byte) error {
		var err error
		switch key {
		case "version":
			if json.Unmarshal(val, &version) != nil {
				version = -1
			}
		case "guild":
			var g SidecarGuild
			if json.Unmarshal(val, &g) != nil {
				sc.Dropped++
			} else {
				sc.Guild = g
			}
		case "categories":
			sc.Categories, err = decodeArray(val, maxSidecarCategories, &sc.Dropped, func(v SidecarCategory) string { return v.ID })
		case "channels":
			sc.Channels, err = decodeArray(val, maxSidecarChannels, &sc.Dropped, func(v SidecarChannel) string { return v.ID })
		case "roles":
			sc.Roles, err = decodeArray(val, maxSidecarRoles, &sc.Dropped, func(v SidecarRole) string { return v.ID })
		case "members":
			sc.Members, err = decodeArray(val, maxSidecarMembers, &sc.Dropped, func(v SidecarMember) string { return v.ID })
		case "emojis":
			sc.Emojis, err = decodeArray(val, maxSidecarEmojis, &sc.Dropped, func(v SidecarEmoji) string { return v.ID })
		case "stickers":
			sc.Stickers, err = decodeArray(val, maxSidecarStickers, &sc.Dropped, func(v SidecarSticker) string { return v.ID })
		}
		return err
	})
	if err != nil {
		return bad(err)
	}
	if version != 1 {
		return nil, fmt.Errorf("chronimport: %s is version %d; this build reads version 1", SidecarName, version)
	}
	sc.Version = 1
	return sc, nil
}

// decodeArray decodes the first max elements of a JSON array value, keeping
// those that decode and have an id; the rest are counted and never built. A value that
// is not an array (null aside) is counted as one dropped entry.
func decodeArray[T any](val []byte, max int, dropped *int, id func(T) string) ([]T, error) {
	var out []T
	seen := 0 // elements looked at, kept or not: the cap bounds the work
	isArray, err := walkArray(val, func(el []byte) {
		seen++
		if seen > max {
			*dropped++
			return
		}
		var v T
		if json.Unmarshal(el, &v) != nil || strings.TrimSpace(id(v)) == "" {
			*dropped++
			return
		}
		out = append(out, v)
	})
	if !isArray && string(val) != "null" {
		*dropped++
	}
	return out, err
}

// cappedList decodes a JSON array of T, keeping at most max elements and
// stepping over the rest unbuilt. The nested lists of an entry (a member's
// roles, a channel's tags) use it, so one entry cannot carry a million of
// anything. An element of the wrong shape is a type error, which drops the
// entry it is in.
func cappedList[T any](data []byte, max int) ([]T, error) {
	data = bytes.TrimSpace(data)
	if string(data) == "null" {
		return nil, nil
	}
	var out []T
	var first error
	isArray, err := walkArray(data, func(el []byte) {
		if len(out) == max || first != nil {
			return
		}
		var v T
		if e := json.Unmarshal(el, &v); e != nil {
			first = e
			return
		}
		out = append(out, v)
	})
	if err != nil {
		return nil, err
	}
	if !isArray {
		return nil, &json.UnmarshalTypeError{Value: "non-array", Type: reflect.TypeOf([]T(nil))}
	}
	return out, first
}

// ---- a minimal JSON walker: structure only, values are decoded by callers ----

func skipWS(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	return i
}

var errJSONSyntax = errors.New("malformed JSON")

// skipJSONValue returns the index just past the value starting at b[i]. It
// checks structure (balanced brackets, terminated strings) and allocates
// nothing; whatever is decoded is checked again by encoding/json.
func skipJSONValue(b []byte, i int) (int, error) {
	if i >= len(b) {
		return 0, errJSONSyntax
	}
	switch b[i] {
	case '"':
		for j := i + 1; j < len(b); j++ {
			switch b[j] {
			case '\\':
				j++
			case '"':
				return j + 1, nil
			}
		}
		return 0, errJSONSyntax
	case '{', '[':
		depth := 0
		for j := i; j < len(b); j++ {
			switch b[j] {
			case '"':
				k, err := skipJSONValue(b, j)
				if err != nil {
					return 0, err
				}
				j = k - 1
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return j + 1, nil
				}
			}
		}
		return 0, errJSONSyntax
	default:
		j := i
	scalar:
		for ; j < len(b); j++ {
			switch b[j] {
			case ',', ']', '}', ' ', '\t', '\r', '\n':
				break scalar
			}
		}
		if j == i {
			return 0, errJSONSyntax
		}
		return j, nil
	}
}

// walkObject calls fn with each key and the raw bytes of its value.
func walkObject(b []byte, fn func(key string, val []byte) error) error {
	i := skipWS(b, 0)
	if i >= len(b) || b[i] != '{' {
		return errors.New("not a JSON object")
	}
	i = skipWS(b, i+1)
	if i < len(b) && b[i] == '}' {
		return trailing(b, i+1)
	}
	for {
		if i >= len(b) || b[i] != '"' {
			return errJSONSyntax
		}
		k, err := skipJSONValue(b, i)
		if err != nil {
			return err
		}
		var key string
		if json.Unmarshal(b[i:k], &key) != nil {
			return errJSONSyntax
		}
		i = skipWS(b, k)
		if i >= len(b) || b[i] != ':' {
			return errJSONSyntax
		}
		v := skipWS(b, i+1)
		e, err := skipJSONValue(b, v)
		if err != nil {
			return err
		}
		if err := fn(key, b[v:e]); err != nil {
			return err
		}
		i = skipWS(b, e)
		if i < len(b) && b[i] == ',' {
			i = skipWS(b, i+1)
			continue
		}
		if i < len(b) && b[i] == '}' {
			return trailing(b, i+1)
		}
		return errJSONSyntax
	}
}

func trailing(b []byte, i int) error {
	if skipWS(b, i) != len(b) {
		return errJSONSyntax
	}
	return nil
}

// walkArray calls fn with the raw bytes of each element, or reports false if
// the value is not an array.
func walkArray(b []byte, fn func(el []byte)) (bool, error) {
	i := skipWS(b, 0)
	if i >= len(b) || b[i] != '[' {
		return false, nil
	}
	i = skipWS(b, i+1)
	if i < len(b) && b[i] == ']' {
		return true, nil
	}
	for {
		e, err := skipJSONValue(b, i)
		if err != nil {
			return true, err
		}
		fn(b[i:e])
		i = skipWS(b, e)
		if i < len(b) && b[i] == ',' {
			i = skipWS(b, i+1)
			continue
		}
		if i < len(b) && b[i] == ']' {
			return true, nil
		}
		return true, errJSONSyntax
	}
}

// RoleList is a member's role ids, at most maxSidecarRoles.
type RoleList []string

func (l *RoleList) UnmarshalJSON(b []byte) error {
	v, err := cappedList[string](b, maxSidecarRoles)
	*l = v
	return err
}

// TagIDList is a post's applied tag ids, at most maxSidecarTags.
type TagIDList []string

func (l *TagIDList) UnmarshalJSON(b []byte) error {
	v, err := cappedList[string](b, maxSidecarTags)
	*l = v
	return err
}

// TagList is a forum's tag palette, at most maxSidecarTags.
type TagList []SidecarTag

func (l *TagList) UnmarshalJSON(b []byte) error {
	v, err := cappedList[SidecarTag](b, maxSidecarTags)
	*l = v
	return err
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
