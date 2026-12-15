package bridge

import (
	"encoding/json"
	"testing"

	"github.com/ZahakJ/concord/internal/panel"
)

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

// A bot makes no panel by another name: an anchor is any message whose text
// ends in the marker, so no argument of a bot's call may.
func TestBotCallsCarryNoPanelMarker(t *testing.T) {
	b := &Bridge{}
	arg := func(v any) json.RawMessage { raw, _ := json.Marshal(v); return raw }
	anchor := "Panel: Mine. Shown live in a newer Concord.\n" + panel.Marker
	for _, tc := range []struct {
		method string
		pos    []json.RawMessage
	}{
		{"SendMessage", []json.RawMessage{arg("ch"), arg(anchor), arg(""), arg("")}},
		{"EditMessage", []json.RawMessage{arg("ch"), arg("id"), arg(panel.Marker), arg(""), arg("")}},
		{"ScheduleSend", []json.RawMessage{arg("ch"), arg(anchor), arg(0)}},
	} {
		if err := b.botAnchorRefusal(tc.method, tc.pos); err == nil {
			t.Errorf("%s with a panel's marker was let through", tc.method)
		}
	}
	for _, text := range []string{"hello", panel.Marker + " and more", "see " + panel.Marker + "."} {
		if err := b.botAnchorRefusal("SendMessage", []json.RawMessage{arg("ch"), arg(text), arg(""), arg("")}); err != nil {
			t.Errorf("an ordinary message was refused: %q: %v", text, err)
		}
	}
	if err := b.botAnchorRefusal("PanelUpdateItem", []json.RawMessage{arg("ch"), arg("id"), arg(16), arg(`{"t":"x"}`)}); err != nil {
		t.Errorf("an item update was refused: %v", err)
	}
}
