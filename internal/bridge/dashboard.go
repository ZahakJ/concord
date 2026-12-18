package bridge

import appsvc "github.com/ZahakJ/concord/internal/app"

// The dashboard channel (docs/CHANNEL-PANELS.md §12.3).

// SetChannelView sets how a text channel is drawn for everyone: "" for the
// timeline, "dashboard" for the grid of its panels. Manage Channels.
func (b *Bridge) SetChannelView(guildID, channelID, view string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetChannelView(guildID, channelID, view)
}

// DashboardPanels returns the panels a dashboard channel's grid shows, in
// grid order.
func (b *Bridge) DashboardPanels(channelID string) ([]appsvc.PanelInfo, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.DashboardPanels(channelID)
}
