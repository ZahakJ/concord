package app

import (
	"context"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/domain"
)

// A body goes out without the control characters the web renderer uses as its
// own marks (domain.CleanBody), and an edit the same; a body of nothing else
// is refused as empty. A hostile body already stored (from an older or hostile
// peer) stays as it was stored, signature and all: it is cleaned only where it
// is shown (bridge messageView, edit history, the inbox).
func TestSendCleansControlCharacters(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := startService(t, ctx)
	g, err := a.CreateGuild("cleanbody")
	if err != nil {
		t.Fatalf("CreateGuild: %v", err)
	}
	ch := g.Channels[0].ID

	hostile := "`&&&`[" + strings.Repeat("\x000\x00", 50) + "](https://a.example)" + strings.Repeat("\x010\x01", 50) + "\r\n\x1b[2Jend\tok"
	m, err := a.SendMessage(ch, hostile, "", "")
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	want := domain.CleanBody(hostile)
	if m.Content != want || strings.ContainsAny(m.Content, "\x00\x01\x1b\r") {
		t.Fatalf("sent body %q, want %q", m.Content, want)
	}
	held, ok, err := a.store.MessageByID(m.ID)
	if err != nil || !ok || held.Content != want {
		t.Fatalf("stored body %q (ok %v, err %v)", held.Content, ok, err)
	}
	if !verifyMessageSig(held) {
		t.Fatal("the cleaned body is what was signed")
	}

	if err := a.EditMessage(ch, m.ID, "edited\x00\x01 text", ""); err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
	if got, _, _ := a.store.MessageByID(m.ID); got.Content != "edited text" {
		t.Fatalf("edited body %q", got.Content)
	}

	if _, err := a.SendMessage(ch, "\x00\x01\x02", "", ""); err == nil {
		t.Fatal("a body of nothing but control characters is refused as empty")
	}

	// A row stored as a hostile peer sent it: kept whole in the store.
	raw := domain.Message{ID: domain.NewID(), ChannelID: ch, Sender: a.PublicKey(), Content: "x\x000\x00y", Sent: m.Sent}
	if _, err := a.store.SaveMessage(raw); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	msgs, err := a.Messages(ch, 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, x := range msgs {
		if x.ID == raw.ID {
			found = x.Content == raw.Content
		}
	}
	if !found {
		t.Fatal("the store keeps a received body as it was received")
	}
	vs, err := a.MessageVersions(ch, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vs {
		if strings.ContainsAny(v.Content, "\x00\x01") {
			t.Fatalf("edit history shows a control character: %q", v.Content)
		}
	}
}
