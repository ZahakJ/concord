package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ZahakJ/concord/internal/chronimport"
	"github.com/ZahakJ/concord/internal/domain"
)

// Threads and forum posts from the remote (docs/DISCORD-BRIDGE.md 2, S6). A
// remote thread becomes a thread under the mirrored channel, opened by the
// bridge when its first message arrives, under an id derived from the
// remote thread's so a replay opens the same one. A forum post carries its
// tags, matched by name against the forum's palette, which the owner's
// device made from the remote forum's tags when it added the forum.

// BridgeTagName is a remote forum tag's name as a tag here: cleaned as any
// remote name, cut to what a tag holds. "" when nothing usable is left.
func BridgeTagName(n string) string {
	n = strings.TrimSpace(chronimport.SanitizeName(n))
	if utf8.RuneCountInString(n) > maxTagNameRunes {
		n = strings.TrimSpace(string([]rune(n)[:maxTagNameRunes]))
	}
	if !validTagText(n, maxTagNameRunes, false) {
		return ""
	}
	return n
}

// MaxBridgeForumTags bounds the tags a new forum is reported with.
const MaxBridgeForumTags = maxForumTags

// bridgeTagColors are the colours a mirrored forum's tags take in turn.
var bridgeTagColors = []string{"#5865f2", "#3ba55d", "#faa61a", "#ed4245", "#9b59b6", "#1abc9c", "#e67e22", "#607d8b"}

// bridgeForumTags is the palette of a forum made for a remote one.
func bridgeForumTags(forumID string, names []string) []domain.ForumTag {
	var out []domain.ForumTag
	seen := map[string]bool{}
	for _, n := range names {
		n = BridgeTagName(n)
		if n == "" || seen[n] || len(out) >= maxForumTags {
			continue
		}
		seen[n] = true
		h := sha256.Sum256([]byte("concord-bridge-tag/v1\x00" + forumID + "\x00" + n))
		out = append(out, domain.ForumTag{ID: hex.EncodeToString(h[:16]), Name: n, Color: bridgeTagColors[len(out)%len(bridgeTagColors)]})
	}
	return out
}

// OpenMirroredThread opens the thread a remote thread is mirrored into,
// under parent, with the given title and the tags of the parent forum whose
// names are among tags. Opening one that is already open does nothing. Only
// the bridge in force, under one of its rooms.
func (s *Service) OpenMirroredThread(parent, threadID, title string, tags []string) error {
	guildID, ok := s.channelGuild(parent)
	if !ok {
		return errors.New("app: unknown channel")
	}
	if !s.tallyBridge(guildID, parent, s.PublicKey()) {
		return errors.New("app: this account is not the bridge of that channel")
	}
	if !domain.ThreadOf(threadID, parent) {
		return errors.New("app: that thread id is not of that channel")
	}
	s.mu.RLock()
	var palette []domain.ForumTag
	open := false
	if g, ok := s.guilds[guildID]; ok {
		for _, c := range g.Channels {
			switch c.ID {
			case threadID:
				open = true
			case parent:
				palette = c.ForumTags
			}
		}
	}
	s.mu.RUnlock()
	if open {
		return nil
	}
	want := map[string]bool{}
	for _, n := range tags {
		if n = BridgeTagName(n); n != "" {
			want[n] = true
		}
	}
	var ids []string
	for _, t := range palette {
		if want[t.Name] && len(ids) < maxPostTags {
			ids = append(ids, t.ID)
		}
	}
	title = chronimport.SanitizeName(title)
	if strings.TrimSpace(title) == "" {
		title = "Thread"
	}
	_, err := s.createThreadWith(guildID, parent, title, "", ids, threadID)
	return err
}

// threadRecordRefused is the mirror-only rule for a thread record from
// actor (review 34, H1). A record names its parent twice, in its id
// (domain.ThreadOf) and in its Parent field, and is placed by the field: one
// under a mirror-only room is judged by the room either names. A thread
// whose id was not made under its Parent is still taken elsewhere: builds
// before ids carried their parent made them so.
func (s *Service) threadRecordRefused(guildID, actor string, ch domain.Channel) bool {
	if ch.Type != "thread" {
		return false
	}
	now := time.Now()
	return s.mirrorOnlyRefuses(guildID, ch.ID, actor, now) ||
		(ch.Parent != "" && !domain.ThreadOf(ch.ID, ch.Parent) && s.mirrorOnlyRefuses(guildID, ch.Parent, actor, now))
}

// channelParent is the Parent a held thread's record names, or "".
func (s *Service) channelParent(guildID, channelID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if g, ok := s.guilds[guildID]; ok {
		for _, c := range g.Channels {
			if c.ID == channelID && c.Type == "thread" {
				return c.Parent
			}
		}
	}
	return ""
}
