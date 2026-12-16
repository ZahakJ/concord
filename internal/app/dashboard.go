package app

import (
	"fmt"
	"sort"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
	"github.com/ZahakJ/concord/internal/panel"
)

// dashboard.go is the dashboard channel (docs/CHANNEL-PANELS.md §12.3): a
// text channel whose body is drawn as a grid of its panels rather than as a
// timeline. Two pieces live here: the channel's View field, set and received
// like the forum fields, and the rule that picks the grid's panels.

// viewable reports whether a channel may carry a view: a text channel of a
// guild, not a post. Announcement channels keep their own body.
func viewable(c domain.Channel) bool {
	return c.ChannelType() == "text" && c.Parent == ""
}

// sanitizeChannelView keeps a view only where it means something and only
// if it is one this build draws. It runs at addChannel, the funnel every
// channel record passes through, history sync included.
func sanitizeChannelView(c *domain.Channel) {
	if c.View != domain.ViewDashboard || !viewable(*c) {
		c.View = ""
	}
}

// SetChannelView sets how a text channel is drawn for everyone: "" for the
// timeline, "dashboard" for the grid of its panels. Manage Channels, as for
// every other part of what a channel is.
func (s *Service) SetChannelView(guildID, channelID, view string) error {
	if err := s.mintBarred(guildID); err != nil { // see publishMeta
		return err
	}
	if !s.hasPerm(guildID, PermManageChannels) {
		return fmt.Errorf("app: you don't have permission to manage channels")
	}
	if view != "" && view != domain.ViewDashboard {
		return fmt.Errorf("app: unknown channel view %q", view)
	}
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	kind := ""
	if ok {
		kind = g.Kind
	}
	s.mu.RUnlock()
	if !ok {
		return fmt.Errorf("app: unknown guild %s", guildID)
	}
	if kind != "" {
		return fmt.Errorf("app: a conversation has no channel views")
	}
	c := s.channelByID(guildID, channelID)
	if c.ID == "" {
		return fmt.Errorf("app: unknown channel %s", channelID)
	}
	if !viewable(c) {
		return fmt.Errorf("app: only a text channel can be shown as a dashboard")
	}
	if c.View == view {
		return nil
	}
	_, groupID, _ := s.mutateChannel(guildID, channelID, func(c *domain.Channel) bool {
		c.View = view
		return true
	})
	s.publishMeta(groupID, guildMeta{Type: "channel_view", ChannelID: channelID, ChannelView: view})
	// The frame reaches who is online; the op reaches everyone through
	// catch-up and settles the view in one order on every device
	// (channelname.go). The value rides Name, a field every build relays and
	// signs: a new field would be dropped by an older relay and break the
	// signature downstream.
	_ = s.issueGovOp(guildID, govOp{Type: "channel_view", ChannelID: channelID, Name: view})
	return nil
}

// applyChannelView is the receive half, authorized and validated exactly as
// the local path is. A value this build does not draw changes nothing.
func (s *Service) applyChannelView(guildID, actor, channelID, view string) {
	if channelID == "" || !s.memberHasPerm(guildID, actor, PermManageChannels) {
		return
	}
	if view != "" && view != domain.ViewDashboard {
		return
	}
	c := s.channelByID(guildID, channelID)
	if c.ID == "" || !viewable(c) || c.View == view {
		return
	}
	s.mutateChannel(guildID, channelID, func(c *domain.Channel) bool {
		c.View = view
		return true
	})
	// A frame that lost to a later logged change must not win by arriving last.
	s.settleChannelLayout(guildID)
}

// dashCandidate is one panel as the grid rule sees it.
type dashCandidate struct {
	info  PanelInfo
	owner string // fingerprint
	ord   int64
}

// dashboardSelect is the grid rule, apart from where its inputs come from:
// the panels whose author holds Manage Channels now, by the config's ord,
// then Sent, then id so that two devices agree on a tie.
//
// The author rule is what makes a dashboard a wall someone curates rather
// than a feed anyone fills: any member may post an anchor where they may
// post, and the grid is the guild's front page, so it shows only the panels
// of people trusted with what the channel is. "Now" because the right is
// read from the roster at each draw: a panel whose author lost the role
// leaves the grid and stays in the timeline, and comes back if the role does.
func dashboardSelect(cands []dashCandidate, manages func(fpr string) bool) []PanelInfo {
	keep := make([]dashCandidate, 0, len(cands))
	for _, c := range cands {
		if manages(c.owner) {
			keep = append(keep, c)
		}
	}
	sort.SliceStable(keep, func(i, j int) bool {
		a, b := keep[i], keep[j]
		if a.ord != b.ord {
			return a.ord < b.ord
		}
		if a.info.Sent != b.info.Sent {
			return a.info.Sent < b.info.Sent
		}
		return a.info.ID < b.info.ID
	})
	out := make([]PanelInfo, len(keep))
	for i, c := range keep {
		out[i] = c.info
	}
	return out
}

// dashboardScan bounds how many of a channel's panels DashboardPanels reads
// before it keeps the managers' ones. It is well over panel.MaxPanelsSync on
// purpose: the grid's own cap is applied after the author rule, not before.
const dashboardScan = 1024

// DashboardPanels returns the panels a dashboard channel's grid shows, in
// order (dashboardSelect), at most panel.MaxPanelsSync. A marked bot is held
// to its roles here as everywhere else in panels: given Manage Channels, its
// panel is on the wall. Every other message, other members' panels included,
// is in the timeline the toggle shows.
//
// The author rule is applied to every panel the channel holds, before any
// cap. ChannelPanels keeps the newest panel.MaxPanelsSync whoever made them,
// and anyone who may post can make a panel: read through it, a member's
// newer panels would push the managers' ones out of the grid.
func (s *Service) DashboardPanels(channelID string) ([]PanelInfo, error) {
	guildID, err := s.panelGuildOf(channelID)
	if err != nil {
		return nil, err
	}
	ids, err := s.store.PanelsWithCells(channelID, dashboardScan)
	if err != nil {
		return nil, err
	}
	manages := map[string]bool{}
	holds := func(fpr string) bool {
		v, ok := manages[fpr]
		if !ok {
			v = s.memberHasPerm(guildID, fpr, PermManageChannels)
			manages[fpr] = v
		}
		return v
	}
	cands := make([]dashCandidate, 0, len(ids))
	for _, id := range ids {
		owner, ok := s.panelAnchor(guildID, channelID, id)
		if !ok {
			continue
		}
		fpr := identity.FingerprintOf(owner)
		if !holds(fpr) {
			continue
		}
		p, err := s.Panel(channelID, id)
		if err != nil {
			continue
		}
		var ord int64
		if cfg := s.panelConfig(id, owner); cfg != nil {
			ord = cfg.Ord
		}
		cands = append(cands, dashCandidate{info: p, owner: fpr, ord: ord})
	}
	out := dashboardSelect(cands, holds)
	if len(out) > panel.MaxPanelsSync {
		out = out[:panel.MaxPanelsSync]
	}
	return out, nil
}
