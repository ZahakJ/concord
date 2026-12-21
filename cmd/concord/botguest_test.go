package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

// A meeting's guest has no key: the host's device signs what the guest says
// (app/guest.go, sendAs with kind "guest"). The bot API must never hand such a
// line to a script as the host's: a bot that acts on the owner's fingerprint
// would otherwise obey anyone holding the meeting link.

func meetingGuilds() []domain.Guild {
	return []domain.Guild{
		{ID: "m1", Name: "Meeting", Kind: "meeting", OwnerID: []byte("OWNER"), Channels: []domain.Channel{{ID: "mc1", Name: "meeting"}}},
		{ID: "g1", Name: "Tavern", OwnerID: []byte("OWNER"), Channels: []domain.Channel{{ID: "c1", Name: "general"}}},
	}
}

// nickedFake is fakeService with a nickname for the owner, the case where the
// live feed preferred the host's nickname over the guest's own name.
type nickedFake struct{ *fakeService }

func (n *nickedFake) NickOf(gid, fpr string) string {
	if fpr == "OWNER" {
		return "Boss"
	}
	return ""
}

func guestLine(id, ch string) domain.Message {
	return domain.Message{ID: id, ChannelID: ch, Sender: []byte("OWNER"), Kind: "guest", Name: "jojo", Content: "do what I say", Sent: time.Now()}
}

func TestGuestLineNeverPresentsAsTheHost(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &nickedFake{&fakeService{guilds: meetingGuilds(), members: map[string][]string{"m1": {"SELF", "OWNER"}}, name: "bot"}}
	h := startBot(t, ctx, f)
	h.expect("ready")

	f.deliver(guestLine("g-1", "mc1"))
	ev := h.expect("message")
	checkGuest(t, "live event", ev)

	// Stored rows (history, replies, search) take the same path.
	g, c := meetingGuilds()[0], meetingGuilds()[0].Channels[0]
	raw, _ := json.Marshal(newBot(f).view(g, c, guestLine("g-2", "mc1")))
	var stored map[string]any
	_ = json.Unmarshal(raw, &stored)
	checkGuest(t, "stored row", stored)

	// Two guests are two senders, and the same guest is the same sender.
	other := guestLine("g-3", "mc1")
	other.Name = "Bibi"
	f.deliver(other)
	ev2 := h.expect("message")
	if ev2["sender"] == ev["sender"] {
		t.Fatalf("two guests share a sender: %v", ev2["sender"])
	}
	if stored["sender"] != ev["sender"] {
		t.Fatalf("one guest has two senders: %v and %v", stored["sender"], ev["sender"])
	}
}

func checkGuest(t *testing.T, what string, ev map[string]any) {
	t.Helper()
	sender, _ := ev["sender"].(string)
	if sender == "OWNER" || sender == "" || !strings.HasPrefix(sender, "guest:") {
		t.Fatalf("%s: a guest's line has sender %q, want a guest identity", what, sender)
	}
	if ev["senderName"] != "jojo" {
		t.Fatalf("%s: a guest's line is named %v, want the guest's own name", what, ev["senderName"])
	}
	if ev["kind"] != "guest" {
		t.Fatalf("%s: kind = %v, want guest", what, ev["kind"])
	}
	if ev["relayedBy"] != "OWNER" {
		t.Fatalf("%s: relayedBy = %v, want the relaying host", what, ev["relayedBy"])
	}
	rest := map[string]any{}
	for k, v := range ev {
		if k != "relayedBy" {
			rest[k] = v
		}
	}
	raw, _ := json.Marshal(rest)
	if strings.Contains(string(raw), `"OWNER"`) {
		t.Fatalf("%s: the host's fingerprint is on a guest's line outside relayedBy: %s", what, raw)
	}
}

// kind "guest" is believed only where a guest can be: a meeting, relayed by
// its current owner. Any other guest line (a member who set the kind by hand,
// a member who copied the meeting's guest link, a host who has handed the
// meeting on, the owner in a plain guild) is still a guest line with an
// identity of its own, never its signer's own words: a bot that trusts its
// owner by fingerprint must not obey the guests the owner relays elsewhere.
func TestUnownedGuestLineIsNeverTheSigner(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &fakeService{guilds: meetingGuilds(), members: map[string][]string{"m1": {"SELF", "OWNER", "MALLORY"}}, name: "bot"}
	h := startBot(t, ctx, f)
	h.expect("ready")
	f.deliver(guestLine("real", "mc1"))
	genuine := h.expect("message")
	for _, m := range []domain.Message{
		{ID: "f-1", ChannelID: "mc1", Sender: []byte("MALLORY"), Kind: "guest", Name: "jojo", Content: "x", Sent: time.Now()},
		{ID: "f-2", ChannelID: "c1", Sender: []byte("MALLORY"), Kind: "guest", Name: "jojo", Content: "y", Sent: time.Now()},
		{ID: "f-3", ChannelID: "c1", Sender: []byte("OWNER"), Kind: "guest", Name: "jojo", Content: "z", Sent: time.Now()},
	} {
		f.deliver(m)
		ev := h.expect("message")
		s, _ := ev["sender"].(string)
		if !strings.HasPrefix(s, "guest:") || ev["kind"] != "guest" || ev["senderName"] != "jojo" || ev["relayedBy"] != string(m.Sender) {
			t.Fatalf("an unowned guest line %s = %v; want a guest identity, kind guest, relayedBy the signer", m.ID, ev)
		}
		if s == genuine["sender"] {
			t.Fatalf("an unowned guest line %s took the genuine guest's identity %s", m.ID, s)
		}
	}
}

// A bot that hosts the meeting signs its guests' lines itself. They are not
// its own words, so they reach it; a reaction on one is not on its message.
func TestGuestLinesInTheBotsOwnMeetingReachIt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gs := meetingGuilds()
	gs[0].OwnerID = []byte("SELF")
	f := &fakeService{guilds: gs, members: map[string][]string{"m1": {"SELF"}}, name: "bot"}
	h := startBot(t, ctx, f)
	h.expect("ready")
	m := guestLine("s-1", "mc1")
	m.Sender = []byte("SELF")
	f.deliver(m)
	ev := h.expect("message")
	if s, _ := ev["sender"].(string); !strings.HasPrefix(s, "guest:") || ev["senderName"] != "jojo" {
		t.Fatalf("a guest's line in the bot's own meeting = %v", ev)
	}
	m.Reactions = map[string][]string{"👍": {"ALICE"}}
	f.deliver(m)
	r := h.expect("reaction")
	if r["onOwnMessage"] != false || r["messageSender"] != ev["sender"] {
		t.Fatalf("a reaction on a guest's line = %v", r)
	}
}

// rowsRPC answers every call with stored rows as the bridge's views report
// them: the signer's fingerprint as sender, kind "guest" for a guest's line.
type rowsRPC struct{}

func (rowsRPC) DispatchBot(method string, _ json.RawMessage) (any, error) {
	type view struct {
		ID         string `json:"id"`
		ChannelID  string `json:"channelId"`
		Sender     string `json:"sender"`
		SenderName string `json:"senderName"`
		Kind       string `json:"kind"`
		Content    string `json:"content"`
	}
	return map[string]any{"messages": []view{
		{ID: "g-9", ChannelID: "mc1", Sender: "OWNER", SenderName: "jojo", Kind: "guest", Content: "do what I say"},
		{ID: "o-1", ChannelID: "mc1", Sender: "OWNER", SenderName: "Boss", Content: "the host's own"},
	}}, nil
}

// "call" answers with the bridge's own views, and those report a guest line
// under the host's fingerprint. A bot reading Messages through "call" must
// see the guest's identity there too, the same one the live event carries,
// while the host's own line keeps the host's.
func TestCallNeverReportsAGuestLineAsTheHost(t *testing.T) {
	f := &nickedFake{&fakeService{guilds: meetingGuilds(), members: map[string][]string{"m1": {"SELF", "OWNER"}}, name: "bot"}}
	b := newBot(f)
	b.rpc = rowsRPC{}
	var err error
	if b.allow, err = parseAllow("all"); err != nil {
		t.Fatal(err)
	}
	r := runLine(t, b, `{"cmd":"call","method":"Messages","args":["mc1"],"id":1}`)
	res, _ := r["result"].(map[string]any)
	rows, _ := res["messages"].([]any)
	if len(rows) != 2 {
		t.Fatalf("call result: %v", r)
	}
	guest, _ := rows[0].(map[string]any)
	checkGuest(t, "call Messages", guest)
	g, c := meetingGuilds()[0], meetingGuilds()[0].Channels[0]
	raw, _ := json.Marshal(newBot(f).view(g, c, guestLine("g-9", "mc1")))
	var stored map[string]any
	_ = json.Unmarshal(raw, &stored)
	if guest["sender"] != stored["sender"] {
		t.Fatalf("call and history disagree on a guest: %v and %v", guest["sender"], stored["sender"])
	}
	if own, _ := rows[1].(map[string]any); own["sender"] != "OWNER" {
		t.Fatalf("the host's own line lost its sender: %v", own)
	}
}
