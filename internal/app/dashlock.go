package app

import (
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/panel"
)

// dashlock.go is the post-lock of a dashboard channel (docs/CHANNEL-PANELS.md
// §12.3): it takes panels and nothing else. A posted row is taken only when it
// is a panel anchor, an edit only when the text it leaves is one, and every
// other action (a panel's cells, a reaction, a delete, a pin) as anywhere
// else. The rule holds for everyone, the guild's owner included, on the send
// side and at every receiver, live and by sync, so an older build or a
// modified client cannot post past it. Rows held before the channel became a
// dashboard keep their place in this device's store; like a mirror-only room,
// a device that catches up later does not take them.

// ErrDashboardPost is the send side's answer to a message in a dashboard
// channel.
var ErrDashboardPost = errors.New("app: this is a dashboard channel: it takes panels, not messages")

// channelIsDashboard reports whether channelID, or the channel a thread of
// it belongs to, is drawn as a dashboard.
func (s *Service) channelIsDashboard(channelID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	gid, ok := s.channelToGuild[channelID]
	if !ok {
		return false
	}
	g := s.guilds[gid]
	var parent string
	for _, c := range g.Channels {
		if c.ID == channelID {
			if c.View == domain.ViewDashboard {
				return true
			}
			parent = c.Parent
			break
		}
	}
	if parent == "" {
		return false
	}
	for _, c := range g.Channels {
		if c.ID == parent {
			return c.View == domain.ViewDashboard
		}
	}
	return false
}

// anchorTail is what PanelCreate writes after a panel's title.
const anchorTail = " panel — update Concord to see it live.\n" + panel.Marker

// anchorText is the text of a panel's anchor as PanelCreate writes it. An @
// is left out of the title here (the config keeps it), so an anchor never
// mentions anyone.
func anchorText(title string) string {
	return strings.ReplaceAll(strings.TrimSuffix(title, "."), "@", "") + anchorTail
}

// dashboardAnchor reports whether content is an anchor of the exact shape
// anchorText makes: a title of 1 to panel.MaxTitle characters on one line,
// with no @, then the fixed tail. In a dashboard channel nothing else is
// taken, so text that merely ends in the marker is no way to post.
func dashboardAnchor(content string) bool {
	title, ok := strings.CutSuffix(content, anchorTail)
	if !ok || title == "" || !utf8.ValidString(title) || utf8.RuneCountInString(title) > panel.MaxTitle {
		return false
	}
	return !strings.ContainsAny(title, "@\n\r\u2028\u2029")
}

// dashboardRefuses reports whether a message of kind with content (and,
// for a posted row, replyTo) is refused in a dashboard channel.
func dashboardRefuses(kind, content, replyTo string) bool {
	switch kind {
	case "":
		return replyTo != "" || !dashboardAnchor(content)
	case "edit":
		return !dashboardAnchor(content)
	}
	return !isMessageAction(kind)
}

// dashboardLocked is the rule as one question: is this message refused here?
func (s *Service) dashboardLocked(channelID, kind, content, replyTo string) bool {
	return dashboardRefuses(kind, content, replyTo) && s.channelIsDashboard(channelID)
}
