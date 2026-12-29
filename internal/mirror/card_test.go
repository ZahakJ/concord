package mirror

import (
	"strings"
	"testing"
	"time"
)

func withCard(e Event, card string) Event {
	e.Card = card
	return e
}

func TestCardIsSentAndSurvivesAnEdit(t *testing.T) {
	w := newWorld(t)
	stop, _ := mirrored(t, w, 0)
	defer stop()
	only, both := withCard(msg(1, ""), "> **Free game** concord://eph/v1/1 @everyone"), withCard(msg(2, "look"), "> **A**")
	for _, e := range []Event{only, both} {
		w.net.post(e)
		w.net.live(e)
	}
	eventually(t, "the messages", func() bool { return w.cursor(t) == mid(2) })
	if got := w.core.find(mid(1)).content; got != "> **Free game** concord-archived://eph/v1/1 @ everyone" {
		t.Fatalf("card alone: %q", got)
	}
	if got := w.core.find(mid(2)).content; got != "look\n> **A**" {
		t.Fatalf("text and card: %q", got)
	}
	ed := withCard(msg(2, "look now"), "> **B**")
	ed.Kind, ed.Edited = KindEdit, ed.Sent.Add(time.Minute)
	w.net.live(ed)
	eventually(t, "the edit", func() bool { return w.core.find(mid(2)).content == "look now\n> **B**" })
}

// A page chooses what its preview says, so a link code in one is not the
// poster's: only what the poster typed goes to the code check.
func TestLinkCodeNotReadFromCard(t *testing.T) {
	w := newWorld(t)
	stop, _ := mirrored(t, w, 0)
	defer stop()
	e := withCard(msg(1, "see this page"), "> **CODE-1234**")
	e.Person = true
	w.net.live(e)
	eventually(t, "the message", func() bool { return w.cursor(t) == mid(1) })
	w.core.mu.Lock()
	defer w.core.mu.Unlock()
	if len(w.core.codes) != 1 || w.core.codes[0].Text != "see this page" {
		t.Fatalf("checked for a code: %+v", w.core.codes)
	}
}

// applyPreview: Discord adds a link's preview after the message. The card goes under the
// words once, the files stay, and a message without a card, or one deleted
// here, is left alone.
func TestPreviewArrivesLate(t *testing.T) {
	w := newWorld(t)
	w.net.files["https://cdn.example/s"] = []byte("a picture")
	stop, r := mirrored(t, w, 0)
	defer stop()
	link, gone := withFiles(1, "look", ref("s", "A.png", 0)), msg(2, "gone")
	for _, e := range []Event{link, gone, msg(3, "plain")} {
		w.net.post(e)
		w.net.live(e)
	}
	eventually(t, "the messages", func() bool { return w.cursor(t) == mid(3) })
	file := strings.TrimPrefix(w.core.find(mid(1)).content, "look\n")
	del, err := w.core.OnceMessageID(tChannel, r.SendID(tRemote, mid(2), 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := w.core.DeleteMessage(tChannel, del); err != nil {
		t.Fatal(err)
	}
	preview := func(e Event, card string) {
		e = withCard(e, card)
		e.Kind = KindEdit
		w.net.live(e)
	}
	preview(link, "> **A page**")
	preview(link, "> **A page**") // a pin repeats the card
	preview(gone, "> **B page**")
	preview(msg(3, "plain"), "")
	last := msg(4, "last")
	w.net.post(last)
	w.net.live(last)
	eventually(t, "the last message", func() bool { return w.cursor(t) == mid(4) })
	if got := w.core.find(mid(1)); got.content != "look\n> **A page**\n"+file || len(got.edits) != 1 {
		t.Fatalf("message 1: %+v", got)
	}
	for _, n := range []int{2, 3} {
		if got := w.core.find(mid(n)); len(got.edits) != 0 {
			t.Fatalf("message %d was edited: %+v", n, got)
		}
	}
	// A second link's preview joins the first, and a real edit still applies.
	preview(link, "> **A page**\n> **C page**")
	ed := withCard(link, "")
	ed.Kind, ed.Text, ed.Edited = KindEdit, "no link", link.Sent.Add(time.Minute)
	w.net.live(ed)
	eventually(t, "the edit", func() bool { return w.core.find(mid(1)).content == "no link\n"+file })
	if got := w.core.find(mid(1)); len(got.edits) != 3 {
		t.Fatalf("%d edits, want 3", len(got.edits))
	}
}

// The re-check does not go back over old messages for cards: only an edit on
// Discord makes it touch one.
func TestRecheckLeavesOldMessagesAlone(t *testing.T) {
	w := newWorld(t)
	stop, r := mirrored(t, w, 0)
	for i, text := range []string{"", "words"} {
		w.net.post(msg(i+1, text))
		w.net.live(msg(i+1, text))
	}
	eventually(t, "the messages", func() bool { return w.cursor(t) == mid(2) })
	_ = stop()
	edited := withCard(msg(2, "words"), "> **B**")
	edited.Edited = edited.Sent.Add(time.Minute)
	for i, e := range map[int]Event{1: withCard(msg(1, ""), "> **A**"), 2: edited} {
		w.net.remove(tRemote, mid(i))
		w.net.post(e)
	}
	w.net.ready = make(chan struct{})
	r2 := w.runner(t)
	r2.now = r.now
	stop2 := start(t, r2)
	defer stop2()
	eventually(t, "the edit", func() bool { return w.core.find(mid(2)).content == "words\n> **B**" })
	if got := w.core.find(mid(1)); len(got.edits) != 0 {
		t.Fatalf("the old message was edited: %+v", got)
	}
}

// A send repeated after a crash reads the message again, and the preview may
// have come in between: the file lines are still only the file lines.
func TestHeldFiles(t *testing.T) {
	const file = "[file](concord://file/v1/x)"
	for _, c := range []struct{ held, text, words, want string }{
		{"look\n" + file, "look", "look", file},
		{"look\n> **A**\n" + file, "look\n> **A**", "look", file},
		{"look\n" + file, "look\n> **A**", "look", file},
		{file, "> **A**", "", file},
		{"look", "look\n> **A**", "look", ""},
	} {
		if got := heldFiles(c.held, c.text, c.words); got != c.want {
			t.Errorf("%q: %q, want %q", c.held, got, c.want)
		}
	}
}

// Words that leave a code block open do not take the card under them in.
func TestEventTextClosesFence(t *testing.T) {
	for in, want := range map[string]string{
		"plain":           "plain\n> **A**",
		"":                "> **A**",
		"```a```":         "```a```\n> **A**",
		"look ```a":       "look ```a\n```\n> **A**",
		"`\u200b``a":      "```a\n```\n> **A**",
		"```a``` and ```": "```a``` and ```\n```\n> **A**",
	} {
		if got := eventText(withCard(msg(1, in), "> **A**")); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if got := eventText(msg(1, "```a")); got != "```a" {
		t.Errorf("with no card: %q", got)
	}
}

// A picture written out in a body would be drawn by every reader without
// having come through the bridge's fetch and cleaning.
func TestInlinePictureIsBroken(t *testing.T) {
	for in, want := range map[string]string{
		"a ![image](data:image/png;base64,AAAA) b":     "a ! [image](data:image/png;base64,AAAA) b",
		"!![image](data:image/png;base64,AAAA)":        "!! [image](data:image/png;base64,AAAA)",
		"!\u200b[image](data:image/gif;base64,AAAA)":   "! [image](data:image/gif;base64,AAAA)",
		"[image](data:x) ![image](https://a.example/)": "[image](data:x) ![image](https://a.example/)",
	} {
		if got := Shape(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
		if got := eventText(withCard(msg(1, ""), "> "+in)); got != "> "+want {
			t.Errorf("in a card: %q", got)
		}
	}
}
