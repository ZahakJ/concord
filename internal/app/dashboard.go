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
	id     string
	owner  string // fingerprint
	ord    int64
	sent   int64
	curate bool // the author holds Manage Channels now
}

// dashboardPerMember is how many panels of one author without Manage
// Channels the grid shows: their newest (CHANNEL-PANELS.md §11.2).
const dashboardPerMember = 3

// dashboardSelect is the grid rule, apart from where its inputs come from
// (§11.2). A dashboard channel takes panels only, so every panel in it is
// someone's stats; the grid shows them in two blocks:
//
//   - the curated block: panels of authors who hold Manage Channels now, by
//     the config's ord, then Sent, then id, so two devices agree on a tie;
//   - the members' block: every other author's newest dashboardPerMember
//     panels, dealt round-robin, one panel of each author per round, authors
//     in fingerprint order and each author's panels oldest first. A member's
//     ord is not read, and Sent, which the sender chooses, only orders an
//     author's own panels: nobody sorts ahead of anyone else by it, and
//     twenty members fill the first twenty places of their block one each.
//
// The cap applies after this order, so members cannot push the curated
// block out. "Now": the rights are read from the roster at each draw.
func dashboardSelect(cands []dashCandidate, limit int) []string {
	var curated []dashCandidate
	by := map[string][]dashCandidate{}
	for _, c := range cands {
		if c.curate {
			curated = append(curated, c)
		} else {
			by[c.owner] = append(by[c.owner], c)
		}
	}
	sort.SliceStable(curated, func(i, j int) bool {
		a, b := curated[i], curated[j]
		if a.ord != b.ord {
			return a.ord < b.ord
		}
		if a.sent != b.sent {
			return a.sent < b.sent
		}
		return a.id < b.id
	})
	authors := make([]string, 0, len(by))
	for f, ps := range by {
		authors = append(authors, f)
		// Newest dashboardPerMember, then oldest first among them.
		sort.Slice(ps, func(i, j int) bool {
			if ps[i].sent != ps[j].sent {
				return ps[i].sent > ps[j].sent
			}
			return ps[i].id > ps[j].id
		})
		if len(ps) > dashboardPerMember {
			ps = ps[:dashboardPerMember]
		}
		for i, j := 0, len(ps)-1; i < j; i, j = i+1, j-1 {
			ps[i], ps[j] = ps[j], ps[i]
		}
		by[f] = ps
	}
	sort.Strings(authors)
	out := make([]string, 0, len(cands))
	for _, c := range curated {
		out = append(out, c.id)
	}
	for r := 0; r < dashboardPerMember; r++ {
		for _, f := range authors {
			if r < len(by[f]) {
				out = append(out, by[f][r].id)
			}
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// dashboardScan bounds how many of a channel's panels the grid reads, and
// dashboardScanPerAuthor how many of one author's: enough for any curator's
// wall, and few enough that a flood of anchors from one account cannot push
// everyone else's out of what is read.
const (
	dashboardScan          = 1024
	dashboardScanPerAuthor = panel.MaxPanelsSync
)

// dashboardIDs is the grid of a dashboard channel, in order, at most
// panel.MaxPanelsSync (dashboardSelect). An author is on it while they may
// post in the channel now: a member of the guild, not banned, removed or
// muted, with the channel's send right. A marked bot is held to its roles
// here as everywhere else in panels.
func (s *Service) dashboardIDs(guildID, channelID string) ([]string, error) {
	ids, err := s.store.PanelsWithCellsPerAuthor(channelID, dashboardScanPerAuthor, dashboardScan)
	if err != nil {
		return nil, err
	}
	type standing struct{ show, curate bool }
	seen := map[string]standing{}
	stand := func(fpr string) standing {
		if v, ok := seen[fpr]; ok {
			return v
		}
		var v standing
		if s.memberHasPerm(guildID, fpr, PermManageChannels) {
			v = standing{show: true, curate: true}
		} else {
			v.show = s.guildHasMember(guildID, fpr) && !s.isBanned(guildID, fpr) && !s.isRemoved(guildID, fpr) &&
				!s.isMuted(guildID, fpr) && s.canSendChannel(guildID, channelID, fpr)
		}
		seen[fpr] = v
		return v
	}
	cands := make([]dashCandidate, 0, len(ids))
	for _, id := range ids {
		m, ok, err := s.store.MessageByID(id)
		if err != nil || !ok || m.ChannelID != channelID || !isPanelAnchorRow(m) {
			continue
		}
		fpr := identity.FingerprintOf(m.Sender)
		st := stand(fpr)
		if !st.show {
			continue
		}
		c := dashCandidate{id: id, owner: fpr, sent: m.Sent.UnixNano(), curate: st.curate}
		if st.curate {
			if cfg := s.panelConfig(id, m.Sender); cfg != nil {
				c.ord = cfg.Ord
			}
		}
		cands = append(cands, c)
	}
	return dashboardSelect(cands, panel.MaxPanelsSync), nil
}

// DashboardPanels returns the panels a dashboard channel's grid shows, in
// order (dashboardIDs). The selection is made from the anchors alone, before
// any panel is folded, so a draw folds at most panel.MaxPanelsSync panels.
func (s *Service) DashboardPanels(channelID string) ([]PanelInfo, error) {
	guildID, err := s.panelGuildOf(channelID)
	if err != nil {
		return nil, err
	}
	ids, err := s.dashboardIDs(guildID, channelID)
	if err != nil {
		return nil, err
	}
	out := make([]PanelInfo, 0, len(ids))
	for _, id := range ids {
		p, err := s.Panel(channelID, id)
		if err != nil {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}
