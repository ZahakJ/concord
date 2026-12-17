package bridge

import (
	"encoding/json"
	"testing"

	"github.com/ZahakJ/concord/internal/panel"
)

// Every panel call is open to a bot: what it may do is decided by the roles
// it holds, in the core and on every receiver, as for a person
// (docs/CHANNEL-PANELS.md §7).
func TestPanelCallsForBots(t *testing.T) {
	for _, m := range []string{"PanelCreate", "PanelConfigure", "PanelRemoveItem",
		"PanelAddItem", "PanelUpdateItem", "PanelPush", "Panel", "ChannelPanels", "PanelItemVersions", "PinMessage", "DeleteMessage"} {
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
	// Pin and delete are the core's to judge (Service.botPanelSkewRefusal);
	// the bridge passes them, with no service attached, without asking one.
	for _, m := range []string{"PinMessage", "DeleteMessage"} {
		if err := b.botAnchorRefusal(m, []json.RawMessage{arg("ch"), arg("id")}); err != nil {
			t.Errorf("%s was refused by the bridge: %v", m, err)
		}
	}
	if err := b.botAnchorRefusal("PanelCreate", []json.RawMessage{arg("ch"), arg("Projects")}); err != nil {
		t.Errorf("PanelCreate was refused: %v", err)
	}
	if err := b.botAnchorRefusal("PanelUpdateItem", []json.RawMessage{arg("ch"), arg("id"), arg(16), arg(`{"t":"x"}`)}); err != nil {
		t.Errorf("an item update was refused: %v", err)
	}
}
