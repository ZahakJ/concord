package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/panel"
)

func TestDashboardRefuses(t *testing.T) {
	anchor := anchorText("Fleet")
	if anchor != "Fleet panel — update Concord to see it live.\n"+panel.Marker {
		t.Fatalf("anchorText: %q", anchor)
	}
	if got := anchorText("@here ping."); got != "here ping panel — update Concord to see it live.\n"+panel.Marker {
		t.Fatalf("anchorText keeps an @: %q", got)
	}
	long := strings.Repeat("x", panel.MaxTitle)
	for _, c := range []struct {
		kind, content, replyTo string
		refused                bool
	}{
		{"", "hello", "", true},
		{"", anchor, "", false},
		{"", anchorText(long), "", false},
		{"", anchorText(long + "y"), "", true},
		{"", anchor, "some-message", true},
		{"", anchor + " trailing", "", true},
		// Text that merely ends in the marker is not an anchor here.
		{"", "a whole comment\n" + panel.Marker, "", true},
		{"", "line one\nline two panel — update Concord to see it live.\n" + panel.Marker, "", true},
		{"", "@everyone panel — update Concord to see it live.\n" + panel.Marker, "", true},
		{"", " panel — update Concord to see it live.\n" + panel.Marker, "", true},
		{"system", "a note", "", true},
		{"guest", "hi", "", true},
		{"invite", "x", "", true},
		{"call-missed", "missed:x", "", true},
		{"edit", "plain now", "m", true},
		{"edit", "plain\n" + panel.Marker, "m", true},
		{"edit", anchor, "m", false},
		{panelCellKind, "{}", "m", false},
		{"reaction", "+", "m", false},
		{"delete", "", "m", false},
		{"pin", "", "m", false},
	} {
		if got := dashboardRefuses(c.kind, c.content, c.replyTo); got != c.refused {
			t.Errorf("dashboardRefuses(%q, %q, %q) = %v, want %v", c.kind, c.content, c.replyTo, got, c.refused)
		}
	}
}

func hasContent(t *testing.T, s *Service, ch, text string) bool {
	t.Helper()
	ms, err := s.store.Messages(ch, 500)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if m.Content == text && !m.Deleted {
			return true
		}
	}
	return false
}

// A dashboard channel takes panels only: the owner and a member are refused
// on send, a device that does not know the channel is a dashboard (an older
// build, a modified client) is dropped by every receiver, panels and their
// cells still go through, and a row held from before stays.
func TestDashboardPostLock(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svcs, gid, ch := guildOf(t, ctx, 3)
	owner, a, b := svcs[0], svcs[1], svcs[2]

	if _, err := a.SendMessage(ch, "said before", "", ""); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return hasContent(t, owner, ch, "said before") }, "the early message never arrived")
	if err := owner.SetChannelView(gid, ch, domain.ViewDashboard); err != nil {
		t.Fatal(err)
	}
	for _, s := range svcs {
		s := s
		waitUntil(t, 30*time.Second, func() bool { return s.channelByID(gid, ch).View == domain.ViewDashboard }, "the view never arrived")
	}

	// Send side, the owner included.
	for _, s := range []*Service{owner, a} {
		if _, err := s.SendMessage(ch, "a comment", "", ""); !errors.Is(err, ErrDashboardPost) {
			t.Fatalf("SendMessage in a dashboard: %v", err)
		}
		if _, err := s.SendMessageOnce(ch, "a comment", "", "", "once-1"); !errors.Is(err, ErrDashboardPost) {
			t.Fatalf("SendMessageOnce in a dashboard: %v", err)
		}
	}

	// Text that ends in the marker is not a way in.
	if _, err := owner.SendMessage(ch, "a comment\n"+panel.Marker, "", ""); !errors.Is(err, ErrDashboardPost) {
		t.Fatalf("a comment ending in the marker: %v", err)
	}

	// Panels and their cells go through.
	fleet, err := owner.PanelCreate(ch, "Fleet")
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.PanelConfigure(ch, fleet, PanelSettings{Title: "Fleet", Widgets: &[]panel.Widget{{ID: "rps", T: panel.WidgetNum, Src: []int{0, 16}, Span: 3}}}); err != nil {
		t.Fatal(err)
	}
	if err := owner.PanelPush(ch, fleet, 16, panel.KindNum, []byte(`{"v":12}`)); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool {
		p, err := a.Panel(ch, fleet)
		return err == nil && len(p.Widgets) == 1 && p.Widgets[0].State == "ok"
	}, "the panel and its cell never reached the member")
	// An edit that turns the anchor into a comment is refused.
	if err := owner.EditMessage(ch, fleet, "now a comment", ""); !errors.Is(err, ErrDashboardPost) {
		t.Fatalf("EditMessage of an anchor into text: %v", err)
	}

	// Receive side: b forgets the view, as an older build never knew it,
	// posts, then makes a panel that serves as the marker that its earlier
	// frames have been handled.
	b.mutateChannel(gid, ch, func(c *domain.Channel) bool { c.View = ""; return true })
	if _, err := b.SendMessage(ch, "sneaked in", "", ""); err != nil {
		t.Fatalf("b's send with the view forgotten: %v", err)
	}
	marker, err := b.PanelCreate(ch, "Marker")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Service{owner, a} {
		s := s
		waitUntil(t, 30*time.Second, func() bool { _, ok, _ := s.store.MessageByID(marker); return ok }, "b's panel never arrived")
		time.Sleep(500 * time.Millisecond)
		if hasContent(t, s, ch, "sneaked in") {
			t.Fatal("a receiver kept a plain message in a dashboard channel")
		}
		if !hasContent(t, s, ch, "said before") {
			t.Fatal("a message from before the dashboard was lost")
		}
	}
}
