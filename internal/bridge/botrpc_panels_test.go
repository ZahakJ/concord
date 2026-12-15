package bridge

import "testing"

func TestPanelCallsForBots(t *testing.T) {
	for _, m := range []string{"PanelCreate", "PanelConfigure", "PanelRemoveItem"} {
		if ok, why := BotRPC(m); ok || why == "" {
			t.Errorf("%s is open to bots", m)
		}
	}
	for _, m := range []string{"PanelAddItem", "PanelUpdateItem", "Panel", "ChannelPanels", "PanelItemVersions", "PinMessage", "DeleteMessage"} {
		if ok, _ := BotRPC(m); !ok {
			t.Errorf("%s is closed to bots", m)
		}
	}
}
