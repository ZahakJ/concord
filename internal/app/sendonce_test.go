package app

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
)

func countByID(t *testing.T, s *Service, channelID, id string) int {
	t.Helper()
	msgs, err := s.Messages(channelID, 500)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	n := 0
	for _, m := range msgs {
		if m.ID == id {
			n++
		}
	}
	return n
}

func countBody(t *testing.T, s *Service, channelID, body string) int {
	t.Helper()
	msgs, err := s.Messages(channelID, 500)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	n := 0
	for _, m := range msgs {
		if m.Content == body {
			n++
		}
	}
	return n
}

// A send repeated with its send id is one message everywhere: the owner's
// report was a link that showed "failed", was retried, and arrived three
// times. Here the same message is attempted again after it went out, published
// a second time (an answer lost after the publish), and attempted once more
// after the receiver went away and came back; sender and receiver each hold
// exactly one.
func TestSendOnceIsOneMessageAcrossRetriesAndReconnect(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := testRendezvous(t, ctx)
	alice := startServiceOn(t, ctx, t.TempDir(), boot)
	bobDir := t.TempDir()
	bob := startServiceOn(t, ctx, bobDir, boot)
	g, err := alice.CreateGuild("once")
	if err != nil {
		t.Fatal(err)
	}
	code, err := alice.InviteCode(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bob.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	waitMembers(t, 30*time.Second, 2, alice, bob)
	ch := g.Channels[0].ID
	const body = "https://www.youtube.com/watch?v=dQw4w9WgXcQ"
	const sid = "3f0c2b1e-send-once"

	first, err := alice.SendMessageOnce(ch, body, "", "", sid)
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return countByID(t, bob, ch, first.ID) == 1 }, "Bob to get the message")

	// Retry: the same send id answers with the message already sent.
	again, err := alice.SendMessageOnce(ch, body, "", "", sid)
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != first.ID {
		t.Fatalf("a retry made message %s, the first was %s", again.ID, first.ID)
	}
	// A publish whose answer was lost: the same id goes out a second time.
	if _, err := alice.sendCore(ch, body, "", "", "", "", nil, true, first.ID); err != nil {
		t.Fatal(err)
	}

	// Bob goes away and comes back; the flush on Alice's side tries again.
	_ = bob.Close()
	bob = startServiceOn(t, ctx, bobDir, boot)
	if _, err := alice.SendMessageOnce(ch, body+" ", "", "", sid); err != nil {
		t.Fatal(err)
	}
	// Something else after it, so "nothing more arrived" is observed, not assumed.
	marker, err := alice.SendMessage(ch, "after", "", "")
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 60*time.Second, func() bool { return countByID(t, bob, ch, marker.ID) == 1 }, "Bob to catch up after his restart")
	time.Sleep(2 * time.Second)

	for name, s := range map[string]*Service{"Alice": alice, "Bob": bob} {
		if n := countBody(t, s, ch, body); n != 1 {
			t.Fatalf("%s holds the link %d times, want once", name, n)
		}
		if n := countBody(t, s, ch, body+" "); n != 0 {
			t.Fatalf("%s holds the reworded retry: a retry sent a new message", name)
		}
	}

	// The same send id in another channel, or without one, is a new message.
	other, err := alice.CreateChannel(g.ID, "two", "text", "")
	if err != nil {
		t.Fatal(err)
	}
	m2, err := alice.SendMessageOnce(other.ID, body, "", "", sid)
	if err != nil {
		t.Fatal(err)
	}
	if m2.ID == first.ID {
		t.Fatal("a send id named the same message in another channel")
	}
}

// The owner's second report: the disk failed while a message was being sent,
// the composer offered Retry, and the retry put the message up twice on both
// sides. A message that went out is "sent" whatever the store says after it:
// no error reaches the composer, the row is written when the disk recovers,
// and a retry of the same send finds it and publishes nothing.
func TestASaveThatFailsAfterPublishIsStillOneMessage(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boot := testRendezvous(t, ctx)
	alice := startServiceOn(t, ctx, t.TempDir(), boot)
	bob := startServiceOn(t, ctx, t.TempDir(), boot)
	g, err := alice.CreateGuild("disk")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := alice.InviteCode(g.ID)
	if _, err := bob.JoinViaInvite(code); err != nil {
		t.Fatal(err)
	}
	waitMembers(t, 30*time.Second, 2, alice, bob)
	ch := g.Channels[0].ID
	const body = "sent while the disk was failing"

	var failing atomic.Bool
	failing.Store(true)
	alice.store.InjectSaveFault(func(m domain.Message) error {
		if failing.Load() && m.Content == body {
			return errors.New("disk I/O error (10)")
		}
		return nil
	})
	defer alice.store.InjectSaveFault(nil)

	var shown atomic.Int32
	alice.OnMessage(func(m domain.Message) {
		if m.Content == body {
			shown.Add(1)
		}
	})
	const row = "concord.outbox.disk-1" // the page's copy of the words
	if err := alice.WritePageValues(map[string]string{row: "{}"}, nil); err != nil {
		t.Fatal(err)
	}
	first, err := alice.SendMessageOnce(ch, body, "", "", "disk-1")
	if err != nil {
		t.Fatalf("a message that went out was reported as failed: %v", err)
	}
	if _, ok, _ := alice.store.PageValue(row); !ok {
		t.Fatal("the words were let go while the message is only in memory")
	}
	if shown.Load() != 1 {
		t.Fatalf("the sent message was shown %d times here, want once", shown.Load())
	}
	waitUntil(t, 30*time.Second, func() bool { return countByID(t, bob, ch, first.ID) == 1 }, "Bob to get the message")

	// The composer retries anyway: nothing new goes out.
	var seen atomic.Int32
	bob.OnMessage(func(m domain.Message) {
		if m.Content == body {
			seen.Add(1)
		}
	})
	again, err := alice.SendMessageOnce(ch, body, "", "", "disk-1")
	if err != nil || again.ID != first.ID {
		t.Fatalf("retry: %v, id %s want %s", err, again.ID, first.ID)
	}

	// The disk recovers; the background save writes the row.
	failing.Store(false)
	waitUntil(t, 10*time.Second, func() bool { return countByID(t, alice, ch, first.ID) == 1 }, "the row to be written once the disk recovered")
	if _, ok := alice.unsavedMessage(first.ID); ok {
		t.Fatal("the message is still marked unsaved")
	}
	// The page's copy of the words goes with that save, page or no page.
	waitUntil(t, 5*time.Second, func() bool { _, ok, err := alice.store.PageValue(row); return err == nil && !ok }, "the written-down words to go")
	// And a retry after that still sends nothing.
	if m, err := alice.SendMessageOnce(ch, body, "", "", "disk-1"); err != nil || m.ID != first.ID {
		t.Fatalf("retry after the save: %v %s", err, m.ID)
	}
	if _, ok, _ := alice.store.PageValue(row); ok {
		t.Fatal("the words are still written down beside the saved message")
	}
	marker, err := alice.SendMessage(ch, "after", "", "")
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 30*time.Second, func() bool { return countByID(t, bob, ch, marker.ID) == 1 }, "the marker")
	time.Sleep(time.Second)
	if n := seen.Load(); n != 0 {
		t.Fatalf("a retry reached Bob %d more times", n)
	}
	for name, s := range map[string]*Service{"Alice": alice, "Bob": bob} {
		if n := countBody(t, s, ch, body); n != 1 {
			t.Fatalf("%s holds the message %d times, want once", name, n)
		}
	}

	// A picture and a file take a send id too: a retry is the same message,
	// not sealed or sent again.
	pic := "data:image/png;base64," + base64.StdEncoding.EncodeToString(picOf(t, 2048))
	p1, err := alice.SendAttachment(ch, pic, 23, 23, "", false, "", "", "", "", "pic-1")
	if err != nil {
		t.Fatal(err)
	}
	p2, err := alice.SendAttachment(ch, pic, 23, 23, "", false, "", "", "", "", "pic-1")
	if err != nil || p2.ID != p1.ID || p2.Content != p1.Content {
		t.Fatalf("a retried picture: %v, %s vs %s", err, p2.ID, p1.ID)
	}
	f1, err := alice.SendFile(ch, "data:text/plain;base64,aGk=", "hi.txt", "", "", "", "file-1")
	if err != nil {
		t.Fatal(err)
	}
	if f2, err := alice.SendFile(ch, "data:text/plain;base64,aGk=", "hi.txt", "", "", "", "file-1"); err != nil || f2.ID != f1.ID {
		t.Fatalf("a retried file: %v, %s vs %s", err, f2.ID, f1.ID)
	}
	waitUntil(t, 30*time.Second, func() bool { return countByID(t, bob, ch, f1.ID) == 1 }, "Bob to get the file")
	for name, s := range map[string]*Service{"Alice": alice, "Bob": bob} {
		if n := countBody(t, s, ch, p1.Content); n != 1 {
			t.Fatalf("%s holds the picture %d times", name, n)
		}
		if n := countBody(t, s, ch, f1.Content); n != 1 {
			t.Fatalf("%s holds the file %d times", name, n)
		}
	}
}

// A sent message waiting on its background save stops counting as unsaved
// the moment its row is held, by whichever path wrote it: a peer's history
// can bring our own message back before the background save's next try,
// which may be a minute off.
func TestUnsavedEndsWhenTheRowIsHeldByAnotherPath(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	alice := startService(t, ctx)
	g, err := alice.CreateGuild("disk")
	if err != nil {
		t.Fatal(err)
	}
	ch := g.Channels[0].ID
	const body = "sent while the disk was failing"
	var failing atomic.Bool
	failing.Store(true)
	alice.store.InjectSaveFault(func(m domain.Message) error {
		if failing.Load() && m.Content == body {
			return errors.New("disk I/O error (10)")
		}
		return nil
	})
	defer alice.store.InjectSaveFault(nil)
	first, err := alice.SendMessageOnce(ch, body, "", "", "disk-2")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := alice.unsavedMessage(first.ID); !ok {
		t.Fatal("the message is not marked unsaved while its save fails")
	}
	// The disk recovers and the row arrives some other way, as history
	// from a peer would bring it.
	failing.Store(false)
	if _, err := alice.store.SaveMessage(first); err != nil {
		t.Fatal(err)
	}
	if _, ok := alice.unsavedMessage(first.ID); ok {
		t.Fatal("the message is still marked unsaved with its row held")
	}
}

// An id answers for one message, whatever a later attempt carries. The words
// of a picture message sent alone under its id must therefore not answer for
// the pictures: sendFilesOnce says they went alone, for every send with files,
// and sends nothing.
func TestSendFilesOnceIsNotAnsweredByTheWordsAlone(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startServiceDir(t, ctx, t.TempDir())
	ch := ownChannel(t, s)
	pic := pngURL(t, 8, 6)

	words, err := s.SendMessageOnce(ch, "look", "", "", "one")
	if err != nil {
		t.Fatal(err)
	}
	// What sendOnceAs answers, which is why the check is there.
	if m, err := s.sendOnceAs(ch, "one", func(string) (domain.Message, error) {
		t.Fatal("sent again")
		return domain.Message{}, nil
	}); err != nil || m.ID != words.ID {
		t.Fatalf("a repeat of an id is its first message: %v %v", m, err)
	}
	part := AlbumPart{Prepared: prepare(t, s, AttachmentItem{Kind: "image", DataURL: pic, W: 8, H: 6})}
	big := stageLarge(t, s, randomBytes(3, 300_000), "application/octet-stream", "big.bin")
	n := countMessages(t, s, ch)
	for name, send := range map[string]func(id string) (domain.Message, error){
		"SendAttachment": func(id string) (domain.Message, error) {
			return s.SendAttachment(ch, pic, 8, 6, "", false, "", "", "look", "", id)
		},
		"SendFile": func(id string) (domain.Message, error) {
			return s.SendFile(ch, pdfURL(1, 100), "a.pdf", "", "look", "", id)
		},
		"SendStagedFile": func(id string) (domain.Message, error) {
			return s.SendStagedFile(ch, big, "clean", "look", "", "", id)
		},
		"SendAlbum": func(id string) (domain.Message, error) {
			return s.SendAlbum(ch, []AlbumPart{part}, "look", "", "", id)
		},
	} {
		if _, err := send("one"); err == nil || !strings.Contains(err.Error(), WordsAloneMarker) {
			t.Fatalf("%s: %v", name, err)
		}
		if got := countMessages(t, s, ch); got != n {
			t.Fatalf("%s: %d messages, want %d", name, got, n)
		}
		// Under an id of its own it goes, and a repeat of that is the same one.
		m, err := send("own-" + name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if again, err := send("own-" + name); err != nil || again.ID != m.ID {
			t.Fatalf("%s again: %v %v", name, again.ID, err)
		}
		n++
		// Deleted since, it still went out.
		if err := s.DeleteMessage(ch, m.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := send("own-" + name); err != nil {
			t.Fatalf("%s after a delete: %v", name, err)
		}
		n = countMessages(t, s, ch)
	}

	js, err := os.ReadFile(filepath.Join("..", "..", "frontend", "src", "lib", "outbox.js"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), WordsAloneMarker) {
		t.Fatalf("frontend lib/outbox.js does not know %q", WordsAloneMarker)
	}
}

// SentOnce answers for the id, not for what the message says, and only once it
// went out.
func TestSentOnce(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startServiceDir(t, ctx, t.TempDir())
	ch := ownChannel(t, s)
	asked := func(sid string, withFiles, want bool) {
		t.Helper()
		if got, err := s.SentOnce(ch, sid, withFiles); err != nil || got != want {
			t.Fatalf("SentOnce(%s, %v) = %v %v, want %v", sid, withFiles, got, err, want)
		}
	}
	is := func(sid string, want bool) {
		t.Helper()
		asked(sid, false, want)
	}
	is("a", false)
	if _, err := s.SendMessageOnce(ch, "same words", "", "", "a"); err != nil {
		t.Fatal(err)
	}
	is("a", true)
	is("b", false)
	// Past what a page is given of a channel at once.
	for i := range 210 {
		if _, err := s.SendMessage(ch, fmt.Sprint(i), "", ""); err != nil {
			t.Fatal(err)
		}
	}
	is("a", true)
	if got, err := s.SentOnce("elsewhere", "a", false); err != nil || got {
		t.Fatalf("in another channel: %v %v", got, err)
	}
	if _, err := s.SentOnce(ch, "", false); err == nil {
		t.Fatal("no id is no question")
	}

	// Words alone do not answer for the files they were written with. A
	// message with files answers both ways, and still does once deleted.
	asked("a", true, false)
	asked("pic", true, false)
	pic, err := s.SendAttachment(ch, pngURL(t, 8, 6), 8, 6, "", false, "", "", "look", "", "pic")
	if err != nil {
		t.Fatal(err)
	}
	asked("pic", true, true)
	is("pic", true)
	if err := s.DeleteMessage(ch, pic.ID); err != nil {
		t.Fatal(err)
	}
	asked("pic", true, true)
}

// The words the page wrote down for a message go when the message is held
// here, whether or not the page is still there to delete them.
func TestSentMessageDropsItsOutboxRow(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startServiceDir(t, ctx, t.TempDir())
	ch := ownChannel(t, s)
	pic := pngURL(t, 8, 6)
	write := func(sid string) {
		t.Helper()
		if err := s.WritePageValues(map[string]string{"concord.outbox." + sid: `{"body":"look"}`}, nil); err != nil {
			t.Fatal(err)
		}
	}
	there := func(sid string, want bool) {
		t.Helper()
		if _, ok, err := s.store.PageValue("concord.outbox." + sid); err != nil || ok != want {
			t.Fatalf("the row of %s is there: %v %v, want %v", sid, ok, err, want)
		}
	}
	for _, sid := range []string{"pic", "album", "text", "other", "unsent"} {
		write(sid)
	}
	if _, err := s.SendAttachment(ch, pic, 8, 6, "", false, "", "", "look", "", "pic"); err != nil {
		t.Fatal(err)
	}
	there("pic", false)
	part := AlbumPart{Prepared: prepare(t, s, AttachmentItem{Kind: "image", DataURL: pic, W: 8, H: 6})}
	if _, err := s.SendAlbum(ch, []AlbumPart{part}, "look", "", "", "album"); err != nil {
		t.Fatal(err)
	}
	there("album", false)
	if _, err := s.SendMessageOnce(ch, "look", "", "", "text"); err != nil {
		t.Fatal(err)
	}
	there("text", false)
	there("other", true)

	// Written again after the send: the words went, and the write is dropped
	// (TestLatePageWriteOfASettledSendIsDropped). A repeat sends nothing.
	write("text")
	there("text", false)
	if _, err := s.SendMessageOnce(ch, "look", "", "", "text"); err != nil {
		t.Fatal(err)
	}
	there("text", false)

	// Files refused because the words went alone: the words row is not written
	// again, since they went; the page re-keys the files (lib/outbox.js
	// withoutWords), which carry no words.
	write("text")
	if _, err := s.SendAttachment(ch, pic, 8, 6, "", false, "", "", "look", "", "text"); err == nil {
		t.Fatal("the words answered for the picture")
	}
	there("text", false)
	// A send that failed keeps its words.
	if _, err := s.SendMessageOnce("nowhere", "look", "", "", "unsent"); err == nil {
		t.Fatal("sent to no channel")
	}
	there("unsent", true)
}

// The words of a picture message, sent alone under its id and then deleted, do
// not answer for the pictures: a deleted row has no body left to tell by, so
// what went out with files is remembered beside it. The page holding the
// pictures would otherwise drop them as sent.
func TestDeletedWordsAloneDoNotAnswerForTheFiles(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startServiceDir(t, ctx, t.TempDir())
	ch := ownChannel(t, s)
	pic := pngURL(t, 8, 6)
	big := stageLarge(t, s, randomBytes(3, 300_000), "application/octet-stream", "big.bin")
	part := AlbumPart{Prepared: prepare(t, s, AttachmentItem{Kind: "image", DataURL: pic, W: 8, H: 6})}
	asked := func(sid string, withFiles, want bool) {
		t.Helper()
		if got, err := s.SentOnce(ch, sid, withFiles); err != nil || got != want {
			t.Fatalf("SentOnce(%s, %v) = %v %v, want %v", sid, withFiles, got, err, want)
		}
	}

	words, err := s.SendMessageOnce(ch, "look", "", "", "words")
	if err != nil {
		t.Fatal(err)
	}
	asked("words", true, false)
	if err := s.DeleteMessage(ch, words.ID); err != nil {
		t.Fatal(err)
	}
	asked("words", false, true)
	asked("words", true, false)

	for name, send := range map[string]func(id string) (domain.Message, error){
		"SendAttachment": func(id string) (domain.Message, error) {
			return s.SendAttachment(ch, pic, 8, 6, "", false, "", "", "look", "", id)
		},
		"SendFile": func(id string) (domain.Message, error) {
			return s.SendFile(ch, pdfURL(1, 100), "a.pdf", "", "look", "", id)
		},
		"SendStagedFile": func(id string) (domain.Message, error) {
			return s.SendStagedFile(ch, big, "clean", "look", "", "", id)
		},
		"SendAlbum": func(id string) (domain.Message, error) {
			return s.SendAlbum(ch, []AlbumPart{part}, "look", "", "", id)
		},
	} {
		if m, err := send("words"); err == nil || !strings.Contains(err.Error(), WordsAloneMarker) {
			t.Fatalf("%s over deleted words: %q %v", name, m.ID, err)
		}
		// One that did go with its files is sent, deleted or not: it must not
		// be offered again.
		m, err := send("own-" + name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := s.DeleteMessage(ch, m.ID); err != nil {
			t.Fatal(err)
		}
		asked("own-"+name, true, true)
		if again, err := send("own-" + name); err != nil || again.ID != m.ID {
			t.Fatalf("%s again after a delete: %q %v", name, again.ID, err)
		}
	}

	// One that disappeared is a deleted row as well.
	m, err := s.SendAttachment(ch, pic, 8, 6, "", false, "", "", "look", "", "gone")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ExpireMessage(ch, m.ID); err != nil {
		t.Fatal(err)
	}
	asked("gone", true, true)
}

// That a disappeared message had a file is not written down anywhere, so the
// next session does not know it. That is a question to the person, not a silent
// loss: wordsAlone says the files are not known to have gone.
func TestFilesSentIsNotKeptOnDisk(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startServiceDir(t, ctx, t.TempDir())
	ch := ownChannel(t, s)
	before, err := s.store.AppliedActionCount()
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.SendAttachment(ch, pngURL(t, 8, 6), 8, 6, "", false, "", "", "look", "", "pic")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ExpireMessage(ch, m.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := s.store.AppliedActionCount(); err != nil || n != before {
		t.Fatalf("a picture that disappeared left %d rows in applied_actions, %v", n-before, err)
	}
	if sent, err := s.SentOnce(ch, "pic", true); err != nil || !sent {
		t.Fatalf("in this session: %v %v", sent, err)
	}
	s.filesSent.Clear()
	if sent, err := s.SentOnce(ch, "pic", true); err != nil || sent {
		t.Fatalf("in the next one: %v %v", sent, err)
	}
}

// Files refused because their words went alone keep their row, also when those
// words are stored only later.
func TestLateSaveKeepsARowWithFilesToSend(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startServiceDir(t, ctx, t.TempDir())
	ch := ownChannel(t, s)
	var failing atomic.Bool
	failing.Store(true)
	s.store.InjectSaveFault(func(domain.Message) error {
		if failing.Load() {
			return errors.New("disk I/O error (10)")
		}
		return nil
	})
	defer s.store.InjectSaveFault(nil)
	const row = "concord.outbox.late"
	if err := s.WritePageValues(map[string]string{row: "{}"}, nil); err != nil {
		t.Fatal(err)
	}
	m, err := s.SendMessageOnce(ch, "look", "", "", "late")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SendAttachment(ch, pngURL(t, 8, 6), 8, 6, "", false, "", "", "look", "", "late"); err == nil || !strings.Contains(err.Error(), WordsAloneMarker) {
		t.Fatalf("the picture over its words: %v", err)
	}
	failing.Store(false)
	waitUntil(t, 10*time.Second, func() bool {
		s.unsavedMu.Lock()
		defer s.unsavedMu.Unlock()
		_, waiting := s.unsaved[m.ID]
		return !waiting
	}, "the words to be stored")
	time.Sleep(200 * time.Millisecond) // what would delete the row runs right after
	if _, ok, err := s.store.PageValue(row); err != nil || !ok {
		t.Fatalf("the row of files still to be sent: %v %v", ok, err)
	}
}

// wordsOnly tells the words of a message sent alone from one that has files,
// whichever way they were sent, and from one with nothing left to tell by.
func TestWordsOnly(t *testing.T) {
	for body, want := range map[string]bool{
		"look":                                    true,
		"see concord://attach/v1/abc":             true,
		"![image](concord://attach/v1/abc)":       false,
		"![image](concord://attach/v2/abc)\nlook": false,
		"[file](concord://file/v1/abc)":           false,
		"[file](concord://file/v2/abc)\nlook":     false,
		"":                                        false,
	} {
		if got := wordsOnly(domain.Message{Content: body}); got != want {
			t.Errorf("wordsOnly(%q) = %v, want %v", body, got, want)
		}
	}
	if wordsOnly(domain.Message{Content: "look", Deleted: true}) {
		t.Error("a deleted message is not known to be words only")
	}
}

// A page that dies after the core has settled its send can still have a write
// of the row in flight: it lands after dropOutboxRow and would leave the words
// of a disappearing message on the device. A write for a settled send id is
// dropped, and the other pages are not told of it.
func TestLatePageWriteOfASettledSendIsDropped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startServiceDir(t, ctx, t.TempDir())
	ch := ownChannel(t, s)
	const row = "concord.outbox.late-pic"
	if err := s.WritePageValues(map[string]string{row: `{"body":"look"}`}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SendAttachment(ch, pngURL(t, 8, 6), 8, 6, "", false, "", "", "look", "", "late-pic"); err != nil {
		t.Fatal(err)
	}
	set := map[string]string{row: `{"body":"look"}`, "concord.draft.x": "kept"}
	if err := s.WritePageValues(set, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.store.PageValue(row); err != nil || ok {
		t.Fatalf("the late row of a settled send is there: %v %v", ok, err)
	}
	if _, ok := set[row]; ok {
		t.Fatal("the dropped row is still in the batch the other pages are told of")
	}
	if v, ok, err := s.store.PageValue("concord.draft.x"); err != nil || !ok || v != "kept" {
		t.Fatalf("another value in the same batch: %q %v %v", v, ok, err)
	}
	// A send id not settled keeps its row.
	if err := s.WritePageValues(map[string]string{"concord.outbox.other": "{}"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.store.PageValue("concord.outbox.other"); !ok {
		t.Fatal("the row of a send not settled was dropped")
	}
}

// The settled ids are held in two generations, so a device that sends a
// great deal keeps a bounded set: an id is dropped only two generations on.
func TestSettledSendsStayBounded(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startServiceDir(t, ctx, t.TempDir())
	ch := ownChannel(t, s)
	m, err := s.SendMessageOnce(ch, "first", "", "", "first")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < settledGeneration; i++ {
		s.dropOutboxRow(fmt.Sprintf("s%d", i), m.ID)
	}
	if err := s.WritePageValues(map[string]string{"concord.outbox.first": "{}"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.store.PageValue("concord.outbox.first"); ok {
		t.Fatal("an id one generation back was forgotten")
	}
	for i := 0; i < settledGeneration; i++ {
		s.dropOutboxRow(fmt.Sprintf("t%d", i), m.ID)
	}
	s.settledMu.Lock()
	n := len(s.settledSends) + len(s.settledOld)
	s.settledMu.Unlock()
	if n > 2*settledGeneration {
		t.Fatalf("%d settled ids held", n)
	}
}
