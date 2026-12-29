package discordnet

import (
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/discord"
)

// A forward shows the forwarded words under a line saying it is one, takes
// the forwarded files, and is never a person's own words (no link code).
// A poll shows its question and answers. A message with nothing the mirror
// reads says what it was, not "(no text)".
func TestForwardPollAndStandIn(t *testing.T) {
	a := newAdapter(&fakeClient{}, space, nil)
	raw := `{"id":"1100000000000000400","channel_id":"` + room + `","author":{"id":"` + userID + `","username":"malik"},
	  "timestamp":"2026-12-15T01:02:10.59Z","type":0,"content":"",
	  "message_reference":{"type":1,"message_id":"1100000000000000401","channel_id":"1100000000000000402"},
	  "message_snapshots":[{"message":{"content":"the forwarded words","attachments":[{"id":"1100000000000000403","filename":"a.png","size":10,"url":"https://cdn.discordapp.com/attachments/1/2/a.png"}]}}]}`
	m, err := discord.DecodeMessage([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	e := a.event(m, selfID)
	if e.Text != "*Forwarded message*\nthe forwarded words" || len(e.Files) != 1 || e.Person || e.Skip || e.ReplyTo != "" {
		t.Fatalf("forward: %+v", e)
	}

	// Snapshots without the forward's reference are a forward all the same.
	m.Reference = nil
	if e = a.event(m, selfID); e.Person || !strings.HasPrefix(e.Text, "*Forwarded message*") {
		t.Fatalf("snapshots without a reference: %+v", e)
	}

	raw = `{"id":"1100000000000000410","channel_id":"` + room + `","author":{"id":"` + userID + `","username":"malik"},
	  "timestamp":"2026-12-15T01:02:10.59Z","type":0,"content":"",
	  "poll":{"question":{"text":"Tea or coffee?"},"answers":[{"answer_id":1,"poll_media":{"text":"Tea"}},{"answer_id":2,"poll_media":{"text":"Coffee"}}]}}`
	if m, err = discord.DecodeMessage([]byte(raw)); err != nil {
		t.Fatal(err)
	}
	if e = a.event(m, selfID); e.Text != "*Poll:* Tea or coffee?\n- Tea\n- Coffee" {
		t.Fatalf("poll: %q", e.Text)
	}

	plain := discord.Message{ID: "1100000000000000420", ChannelID: room, Author: discord.User{ID: userID}, Timestamp: "2026-12-15T01:02:10.59Z"}
	if e = a.event(&plain, selfID); e.Stand != "sticker or card" {
		t.Fatalf("bare: %q", e.Stand)
	}
	plain.Embeds = make([]discord.Embed, 1)
	if e = a.event(&plain, selfID); e.Stand != "embed" {
		t.Fatalf("embed: %q", e.Stand)
	}

	// Bounds: a poll past Discord's own sizes is refused whole.
	big := `{"id":"1100000000000000430","channel_id":"` + room + `","author":{"id":"` + userID + `","username":"m"},"timestamp":"2026-12-15T01:02:10.59Z","type":0,"poll":{"question":{"text":"` + strings.Repeat("x", 2000) + `"}}}`
	if _, err := discord.DecodeMessage([]byte(big)); err == nil {
		t.Fatal("an oversized poll was taken")
	}
}
