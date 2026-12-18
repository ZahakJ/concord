package chronimport

import (
	"strings"
)

// dceTypeName is the DiscordChatExporter type name for a Discord channel type,
// which is what the rest of the scan reads (ChannelTypeOf, IsThread).
func dceTypeName(t int) string {
	switch ConcordType(t) {
	case "voice":
		return "GuildVoiceChat"
	case "announcement":
		return "GuildNews"
	case "forum":
		return "GuildForum"
	case "thread":
		return "GuildPublicThread"
	}
	return "GuildTextChat"
}

// overlaySidecar makes the sidecar authoritative for the layout of every
// scanned channel it names: type, category (for a thread, its parent channel),
// topic, and a position that is the channel's index in Discord's sidebar order,
// so orderChannels reproduces that order.
//
// A channel the sidecar names that has no file (a voice room, an empty
// channel, a forum whose posts are their own files) is added with no
// messages, so the import still creates it.
func overlaySidecar(chs []ChannelStats, sc *Sidecar) []ChannelStats {
	if sc == nil {
		return chs
	}
	have := map[string]bool{}
	for _, c := range chs {
		have[c.ID] = true
	}
	for _, c := range sc.Channels {
		if !have[c.ID] {
			chs = append(chs, ChannelStats{ID: c.ID, Name: c.Name, Files: []string{}})
			have[c.ID] = true
		}
	}
	index := map[string]int{}
	for i, c := range sc.SidebarOrder() {
		index[c.ID] = i
	}
	for i := range chs {
		c := &chs[i]
		sch, ok := sc.ChannelByID(c.ID)
		if !ok {
			continue
		}
		pos := index[c.ID]
		c.Position = &pos
		c.Type = dceTypeName(sch.Type)
		if t := strings.TrimSpace(sch.Topic); t != "" {
			c.Topic = t
		}
		if IsThreadType(sch.Type) {
			c.CategoryID = sch.ParentID
			if p, ok := sc.ChannelByID(sch.ParentID); ok {
				c.Category = p.Name
			}
			continue
		}
		c.CategoryID, c.Category = "", ""
		if cat, ok := sc.CategoryByID(sch.ParentID); ok {
			c.CategoryID, c.Category = cat.ID, strings.TrimSpace(cat.Name)
		}
	}
	return chs
}

// CloneSummary is the dry run of everything a sidecar asks the import to make
// besides the archive itself.
type CloneSummary struct {
	GuildName   string `json:"guildName,omitempty"`
	Description bool   `json:"description,omitempty"`
	Icon        bool   `json:"icon,omitempty"`
	Banner      bool   `json:"banner,omitempty"`
	// Splash is reported because the export has one; Concord has nowhere to
	// show an invite splash, so the dry run names it as left behind.
	Splash bool `json:"splash,omitempty"`

	Categories    []string           `json:"categories"`
	Channels      []ClonePlanChannel `json:"channels"`
	Roles         []CloneRoleSummary `json:"roles"`
	Emojis        int                `json:"emojis"`
	EmojisMissing int                `json:"emojisMissing,omitempty"`
	Stickers      int                `json:"stickers"`
	// StickersUnsupported are animated vector (Lottie) stickers, which have no
	// picture to carry.
	StickersUnsupported int `json:"stickersUnsupported,omitempty"`
	Members             int `json:"members"`
	Dropped             int `json:"dropped,omitempty"`
}

// ClonePlanChannel is one channel or thread the import will create, in order.
type ClonePlanChannel struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"` // text | voice | announcement | forum | thread
	Category string `json:"category,omitempty"`
	Parent   string `json:"parent,omitempty"` // a thread's parent channel name
	Messages int64  `json:"messages"`
	NSFW     bool   `json:"nsfw,omitempty"`
	Slowmode int    `json:"slowmode,omitempty"`
	Tags     int    `json:"tags,omitempty"`
}

type CloneRoleSummary struct {
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
	Icon  bool   `json:"icon,omitempty"`
}

func summarizeSidecar(dir string, sc *Sidecar, chs []ChannelStats) *CloneSummary {
	if sc == nil {
		return nil
	}
	has := func(rel string) bool {
		if strings.TrimSpace(rel) == "" {
			return false
		}
		_, ok := localAssetPath(dir, rel)
		return ok
	}
	msgs := map[string]int64{}
	for _, c := range chs {
		msgs[c.ID] = c.Messages
	}
	out := &CloneSummary{
		GuildName:   SanitizeName(sc.Guild.Name),
		Description: strings.TrimSpace(sc.Guild.Description) != "",
		Icon:        has(sc.Guild.Icon),
		Banner:      has(sc.Guild.Banner),
		Splash:      has(sc.Guild.Splash),
		Categories:  []string{},
		Channels:    []ClonePlanChannel{},
		Roles:       []CloneRoleSummary{},
		Members:     len(sc.Members),
		Dropped:     sc.Dropped,
	}
	for _, c := range sc.SortedCategories() {
		out.Categories = append(out.Categories, SanitizeName(c.Name))
	}
	for _, c := range sc.SidebarOrder() {
		p := ClonePlanChannel{
			ID: c.ID, Name: SanitizeName(c.Name), Type: ConcordType(c.Type),
			Messages: msgs[c.ID], NSFW: c.NSFW, Slowmode: c.RateLimitPerUser, Tags: len(c.AvailableTags),
		}
		if IsThreadType(c.Type) {
			if par, ok := sc.ChannelByID(c.ParentID); ok {
				p.Parent = SanitizeName(par.Name)
			}
		} else if cat, ok := sc.CategoryByID(c.ParentID); ok {
			p.Category = SanitizeName(cat.Name)
		}
		out.Channels = append(out.Channels, p)
	}
	for _, r := range SortedRoles(sc) {
		out.Roles = append(out.Roles, CloneRoleSummary{Name: SanitizeName(r.Name), Color: NormalizeColor(r.Color), Icon: has(r.Icon)})
	}
	// Pictures are checked by their bytes here, as the import will, so the dry
	// run does not promise an emoji whose file is not a picture.
	pic := func(rel string, maxBytes int64, side int) bool {
		if !has(rel) {
			return false
		}
		_, err := ReadImageAsset(dir, rel, maxBytes, side)
		return err == nil
	}
	for _, e := range sc.Emojis {
		if pic(e.File, MaxEmojiBytes, MaxEmojiSide) {
			out.Emojis++
		} else {
			out.EmojisMissing++
		}
	}
	for _, st := range sc.Stickers {
		if strings.EqualFold(st.Format, "lottie") || !pic(st.File, MaxArtBytes, MaxArtSide) {
			out.StickersUnsupported++
			continue
		}
		out.Stickers++
	}
	return out
}

// SortedRoles is the sidecar's roles highest first, leaving out @everyone
// (whose id is the guild's) which every Concord guild already has.
func SortedRoles(sc *Sidecar) []SidecarRole {
	if sc == nil {
		return nil
	}
	var out []SidecarRole
	for _, r := range sc.Roles {
		if r.ID == sc.Guild.ID || strings.EqualFold(strings.TrimSpace(r.Name), "@everyone") {
			continue
		}
		out = append(out, r)
	}
	sortStable(out, func(a, b SidecarRole) bool {
		if a.Position != b.Position {
			return a.Position > b.Position
		}
		return a.ID < b.ID
	})
	return out
}

// NormalizeColor returns a role colour as "#rrggbb" lowercase, or "" for none.
// Discord's "no colour" is 0 / #000000, which reads as default, not black.
func NormalizeColor(c string) string {
	c = strings.ToLower(strings.TrimSpace(c))
	if !strings.HasPrefix(c, "#") {
		c = "#" + c
	}
	if len(c) != 7 {
		return ""
	}
	for _, r := range c[1:] {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return ""
		}
	}
	if c == "#000000" {
		return ""
	}
	return c
}
