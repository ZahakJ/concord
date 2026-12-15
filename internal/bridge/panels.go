package bridge

import (
	"encoding/json"
	"fmt"

	appsvc "github.com/ZahakJ/concord/internal/app"
	"github.com/ZahakJ/concord/internal/panel"
)

// Channel panels (docs/CHANNEL-PANELS.md §7). Items and settings arrive as
// JSON text, as an access record does.

// PanelChange names a panel whose state changed.
type PanelChange struct {
	ChannelID string `json:"channelId"`
	PanelID   string `json:"panelId"`
}

func parseItem(itemJSON string) (panel.Item, error) {
	var it panel.Item
	if itemJSON == "" {
		return it, nil
	}
	if err := json.Unmarshal([]byte(itemJSON), &it); err != nil {
		return it, fmt.Errorf("bridge: item: %w", err)
	}
	return it, nil
}

// PanelCreate posts a panel in a channel and returns its id.
func (b *Bridge) PanelCreate(channelID, title string) (string, error) {
	svc, err := b.service()
	if err != nil {
		return "", err
	}
	return svc.PanelCreate(channelID, title)
}

// PanelConfigure rewrites a panel's settings; the owner only.
func (b *Bridge) PanelConfigure(channelID, panelID, settingsJSON string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	var set appsvc.PanelSettings
	if err := json.Unmarshal([]byte(settingsJSON), &set); err != nil {
		return fmt.Errorf("bridge: panel settings: %w", err)
	}
	return svc.PanelConfigure(channelID, panelID, set)
}

// PanelAddItem adds an item in the caller's lowest free slot and returns it.
func (b *Bridge) PanelAddItem(channelID, panelID, itemJSON string) (int, error) {
	svc, err := b.service()
	if err != nil {
		return 0, err
	}
	it, err := parseItem(itemJSON)
	if err != nil {
		return 0, err
	}
	return svc.PanelAddItem(channelID, panelID, it)
}

// PanelUpdateItem rewrites the caller's own item; an empty title clears it.
func (b *Bridge) PanelUpdateItem(channelID, panelID string, slot int, itemJSON string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	it, err := parseItem(itemJSON)
	if err != nil {
		return err
	}
	return svc.PanelUpdateItem(channelID, panelID, slot, it)
}

// PanelRemoveItem hides someone's item, named by (author, slot).
func (b *Bridge) PanelRemoveItem(channelID, panelID, author string, slot int) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.PanelRemoveItem(channelID, panelID, author, slot)
}

// Panel returns one panel as this device draws it.
func (b *Bridge) Panel(channelID, panelID string) (appsvc.PanelInfo, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.PanelInfo{}, err
	}
	return svc.Panel(channelID, panelID)
}

// ChannelPanels returns the panels in a channel, pinned first.
func (b *Bridge) ChannelPanels(channelID string) ([]appsvc.PanelInfo, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ChannelPanels(channelID)
}

// PanelItemVersions returns an item's earlier bodies kept here.
func (b *Bridge) PanelItemVersions(channelID, panelID, author string, slot int) ([]appsvc.PanelItemVersion, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.PanelItemVersions(channelID, panelID, author, slot)
}

// botAnchorRefusal: a bot does not pin, unpin or delete a panel anchor, and
// does not make one (§7). Receivers refuse a marked bot's too; this stops an
// honest binary first, marked or not.
//
// Making one needs no panel call: an anchor is any message whose text ends in
// the marker, so a bot's SendMessage or EditMessage with that text would be
// PanelCreate by another name. No argument of a bot's call may end in it.
func (b *Bridge) botAnchorRefusal(method string, pos []json.RawMessage) error {
	for _, a := range pos {
		var text string
		if json.Unmarshal(a, &text) == nil && panel.IsAnchorContent(text) {
			return fmt.Errorf("%s is not open to bots with a panel's marker: %s", method, whyPanels)
		}
	}
	if method != "PinMessage" && method != "DeleteMessage" {
		return nil
	}
	svc, err := b.service()
	if err != nil {
		return nil
	}
	if svc.IsPanelAnchor(argStr(pos, 0), argStr(pos, 1)) {
		return fmt.Errorf("%s is not open to bots on a panel: %s", method, whyPanels)
	}
	return nil
}
