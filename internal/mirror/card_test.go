package mirror

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/app"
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

// The word for what a message was gives way to its card, and an edit that says
// nothing of what the message holds leaves both alone.
func TestCardTakesTheLabelsPlace(t *testing.T) {
	w := newWorld(t)
	stop, _ := mirrored(t, w, 0)
	defer stop()
	bare := msg(1, "")
	bare.Stand = "embed"
	w.net.post(bare)
	w.net.live(bare)
	eventually(t, "the label", func() bool { m := w.core.find(mid(1)); return m != nil && m.content == "*(embed)*" })
	send := func(card string, after time.Duration) {
		e := withCard(msg(1, ""), card)
		e.Kind = KindEdit
		if after > 0 {
			e.Edited = e.Sent.Add(after)
		}
		w.net.live(e)
	}
	send("", time.Minute)
	send("\u200b", 0) // a card with nothing left of it once it is sanitised
	send("> **A page**", 0)
	eventually(t, "the card", func() bool { return w.core.find(mid(1)).content == "> **A page**" })
	if got := w.core.find(mid(1)); len(got.edits) != 1 {
		t.Fatalf("%d edits, want 1", len(got.edits))
	}
	send("", 2*time.Minute)
	last := msg(2, "last")
	w.net.post(last)
	w.net.live(last)
	eventually(t, "the last message", func() bool { return w.cursor(t) == mid(2) })
	if got := w.core.find(mid(1)); got.content != "> **A page**" || len(got.edits) != 1 {
		t.Fatalf("%+v", got)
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
// have come, changed or gone in between: the file lines are still only the file
// lines.
func TestHeldFiles(t *testing.T) {
	const file, said = "[file](concord://file/v1/x)", "*`a.png` was not mirrored.*"
	for _, c := range []struct{ held, text, words, want string }{
		{"look\n" + file, "look", "look", file},
		{"look\n> **A**\n" + file, "look\n> **A**", "look", file},
		{"look\n" + file, "look\n> **A**", "look", file},
		{file, "> **A**", "", file},
		{"look", "look\n> **A**", "look", ""},
		{"look\n> **A**\n" + file, "look\n> **B**", "look", file},
		{"look\n> **A**\n" + file, "look", "look", file},
		{"> **A**\n" + file, "", "", file},
		{"> **A**\n" + file, "> **B**", "", file},
		{"look\n" + file, "looks", "looks", file},
		{"look\n> **A**", "other", "other", ""},
		{said + "\n" + file, said, said, file},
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

// Every line files can write is one heldFiles finds again.
func TestFileLine(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 3<<20)
	for _, c := range []struct {
		name  string
		lim   Limits
		seal  error
		files []MediaRef
		want  string
	}{
		{"sealed", Limits{}, nil, []MediaRef{ref("ok", "a.txt", 1)}, "[file](concord://file/v1/"},
		{"announced over the cap", Limits{PerFile: 2 << 20}, nil, []MediaRef{ref("big", "a.bin", 3<<20)}, "(3 MB)"},
		{"over the cap", Limits{PerFile: 2 << 20}, nil, []MediaRef{ref("big", "a.bin", 1)}, "limit for mirrored files"},
		{"over the day", Limits{Daily: 1 << 20}, nil, []MediaRef{ref("big", "a.bin", 3<<20)}, "today's limit"},
		{"over the share", Limits{Share: 1 << 20}, nil, []MediaRef{ref("big", "a.bin", 3<<20)}, "author's share"},
		{"disk full", Limits{}, syscall.ENOSPC, []MediaRef{ref("ok", "a.txt", 1)}, "disk is full"},
		{"refused", Limits{}, app.ErrMirrorFileRefused, []MediaRef{ref("ok", "a.txt", 1)}, "was not mirrored.*"},
		{"failed", Limits{}, errors.New("odd"), []MediaRef{ref("ok", "a.txt", 1)}, "was not mirrored yet.*"},
		{"one too many", Limits{}, nil, slices.Repeat([]MediaRef{ref("ok", "a.txt", 1)}, maxFiles+1), "*1 more file was"},
		{"too many", Limits{}, nil, slices.Repeat([]MediaRef{ref("ok", "a.txt", 1)}, maxFiles+2), "*2 more files were"},
	} {
		w := newWorld(t)
		w.net.files["https://cdn.example/ok"], w.net.files["https://cdn.example/big"] = []byte("x"), big
		w.core.sealErr = c.seal
		runFiles(t, w, c.lim, withFiles(1, "", c.files...))
		got := w.core.find(mid(1)).content
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: %q", c.name, got)
		}
		for _, l := range strings.Split(got, "\n") {
			if !fileLine.MatchString(l) {
				t.Errorf("%s: not found again: %q", c.name, l)
			}
		}
	}
	if l := "![image](concord://attach/v1/ab12/k-_=/png/640x480)"; !fileLine.MatchString(l) {
		t.Errorf("not found again: %q", l)
	}
	for _, l := range []string{"", "> **A**", "> [file](concord://file/v1/x)", "[file](https://a.example/)", "look"} {
		if fileLine.MatchString(l) {
			t.Errorf("taken for a file: %q", l)
		}
	}
}

// The preview changed while the bridge was down between a send and its commit.
// The old card must not be kept as a file and stand under every edit after.
func TestReplayDoesNotKeepOldCard(t *testing.T) {
	w := newWorld(t)
	w.net.files["https://cdn.example/f1"] = []byte("x")
	e := withCard(withFiles(1, "look", ref("f1", "a.txt", 1)), "> **Old**")
	r := w.runner(t)
	r.afterSend = func(Event) error { return errors.New("stopped here") }
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	stop := start(t, r)
	w.net.post(e)
	w.net.live(e)
	eventually(t, "the send", func() bool { return w.core.find(mid(1)) != nil })
	_ = stop()
	if c := w.cursor(t); c != mid(0) {
		t.Fatalf("committed: %s", c)
	}
	w.net.remove(tRemote, mid(1))
	w.net.post(withCard(e, "> **New**"))
	start(t, w.runner(t))
	eventually(t, "the replay", func() bool { return w.cursor(t) == mid(1) })
	const file = "[file](concord://file/v1/blob1/a.txt)"
	if row, ok, _ := w.st.MirrorSent(tGuild, "discord", mid(1)); !ok || row.Files != file {
		t.Fatalf("file lines %q", row.Files)
	}
	ed := withCard(e, "> **New**")
	ed.Kind, ed.Text, ed.Edited = KindEdit, "look now", e.Sent.Add(time.Minute)
	w.net.live(ed)
	eventually(t, "the edit", func() bool { return len(w.core.find(mid(1)).edits) > 0 })
	if got := w.core.find(mid(1)).content; got != "look now\n> **New**\n"+file {
		t.Fatalf("after the edit: %q", got)
	}
}

func signed(n int) string {
	return fmt.Sprintf("https://cdn.discordapp.com/attachments/1/2/a.pdf?ex=%08x&is=%08x&hm=%064x&", n, n, n)
}

func TestUnsigned(t *testing.T) {
	const page = "https://cdn.discordapp.com/attachments/1/2/a.pdf"
	if a, b := unsigned("> [**A**]("+signed(1)+") x"), unsigned("> [**A**]("+signed(2)+") x"); a != b || !strings.HasPrefix(a, "> [**A**]("+page) {
		t.Fatalf("%q and %q", a, b)
	}
	for _, s := range []string{page, "https://a.example/?ex=1&is=2&hm=3", "https://a.example/?theex=0123456789", "ex=0123456789"} {
		if got := unsigned(s); got != s {
			t.Errorf("%q: %q", s, got)
		}
	}
}

// A pin repeats a message with its file addresses signed anew: no edit.
func TestNewSignatureIsNoEdit(t *testing.T) {
	w := newWorld(t)
	stop, _ := mirrored(t, w, 0)
	defer stop()
	card := func(name string, n int) Event { return withCard(msg(1, "look"), "> [**"+name+"**]("+signed(n)+")") }
	w.net.post(card("A", 1))
	w.net.live(card("A", 1))
	eventually(t, "the message", func() bool { return w.cursor(t) == mid(1) })
	for _, e := range []Event{card("A", 2), card("B", 3), card("B", 4)} {
		e.Kind = KindEdit
		w.net.live(e)
	}
	w.net.post(msg(2, "last"))
	w.net.live(msg(2, "last"))
	eventually(t, "the last message", func() bool { return w.cursor(t) == mid(2) })
	// The one that did change is sent whole: its link needs the signature.
	if got := w.core.find(mid(1)); len(got.edits) != 1 || got.content != "look\n> [**B**]("+signed(3)+")" {
		t.Fatalf("%+v", got)
	}
}

// The sanitiser folds a text that spells a protected form wide. A card that does
// is folded alone, and the words above it stay as they were typed; words that do
// are folded alone, and a code block that leaves open is closed before the card.
func TestCardDoesNotRewriteTheWords(t *testing.T) {
	const typed = "mc\u00b2 \u2460 x\u2122 \uff5e\uff5ea\uff5e\uff5e \uff40\uff40\uff40b"
	// Markup nested deeper than the sanitiser reads in one pass: the next one
	// finds a protected form in what is left.
	nest := "> " + strings.Repeat("<", 9) + ":concord:1>" + strings.Repeat("1>", 8) + "\uff0f\uff0fx"
	// A cut at the length limit makes one too, right after "\uff20here".
	long := "mc\u00b2" + strings.Repeat("a", 10499)
	for _, c := range []struct{ text, card, want string }{
		{typed, "> c", typed + "\n> c"},
		{typed, nest, typed},
		{"a", nest, "a\n> :concord-archived://x"},
		{"", nest, "> :concord-archived://x"},
		{long, "> " + strings.Repeat("\uff20here\uff41", 990), long},
		{typed, "> \uff20everyone", typed + "\n> @ everyone"},
		{typed, "> \uff43oncord://x \u00b2", typed + "\n> concord-archived://x 2"},
		{"a ```b", "> \uff20everyone", "a ```b\n```\n> @ everyone"},
		{"\uff40\uff40\uff40b \uff20everyone", "> c\u00b2", "```b @ everyone\n```\n> c\u00b2"},
		{"", "> \uff20everyone", "> @ everyone"},
	} {
		if got := eventText(withCard(msg(1, c.text), c.card)); got != c.want {
			t.Errorf("%q, %q: %q, want %q", c.text, c.card, got, c.want)
		}
	}
}

// A preview that comes back after another is an edit of its own: the core
// applies a send id once. A→B→A→B lost the second B when the id was named by
// the two bodies alone.
func TestPreviewComesBack(t *testing.T) {
	w := newWorld(t)
	stop, _ := mirrored(t, w, 0)
	defer stop()
	link := msg(1, "look")
	w.net.post(link)
	w.net.live(link)
	eventually(t, "the message", func() bool { return w.cursor(t) == mid(1) })
	for i, card := range []string{"> **A**", "> **B**", "> **A**", "> **B**"} {
		e := withCard(link, card)
		e.Kind = KindEdit
		w.net.live(e)
		eventually(t, "preview "+card, func() bool {
			m := w.core.find(mid(1))
			return len(m.edits) == i+1 && m.content == "look\n"+card
		})
	}
}

// A message mirrored while the sanitizer dropped every zero-width joiner lost
// its emoji sequences (🤦‍♂️ as 🤦 and ♂️). The re-check after a start puts the
// joiners back, once, and leaves a message that differs in anything else alone.
func TestRecheckRestoresEmojiJoiners(t *testing.T) {
	const facepalm = "\U0001F926\u200d\u2642\ufe0f"
	w := newWorld(t)
	stop, r := mirrored(t, w, 0)
	for i, text := range []string{"oops " + facepalm, "other " + facepalm, "plain"} {
		w.net.post(msg(i+1, text))
		w.net.live(msg(i+1, text))
	}
	eventually(t, "the messages", func() bool { return w.cursor(t) == mid(3) })
	_ = stop()
	// As the older sanitizer stored them: 1 without its joiner, 2 changed here
	// in more than its joiner.
	w.core.mu.Lock()
	for _, m := range w.core.byID {
		switch m.in.Mid {
		case mid(1):
			m.content = strings.ReplaceAll(m.content, "\u200d", "")
		case mid(2):
			m.content = "something else"
		}
	}
	w.core.mu.Unlock()
	for round := 0; round < 2; round++ {
		w.net.ready = make(chan struct{})
		r2 := w.runner(t)
		r2.now = r.now
		stop2 := start(t, r2)
		eventually(t, "the joiner back", func() bool { return w.core.find(mid(1)).content == "oops "+facepalm })
		_ = stop2()
	}
	if got := w.core.find(mid(1)); len(got.edits) != 1 {
		t.Fatalf("%d edits of the repaired message, want 1", len(got.edits))
	}
	for _, n := range []int{2, 3} {
		if got := w.core.find(mid(n)); len(got.edits) != 0 {
			t.Fatalf("message %d was edited: %+v", n, got)
		}
	}
}
