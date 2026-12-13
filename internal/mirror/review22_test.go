package mirror

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type blockingNet struct {
	*fakeNet
	began chan struct{}
}

func (b blockingNet) Fetch(ctx context.Context, ref MediaRef, w io.Writer, max int64) (MediaInfo, error) {
	select {
	case b.began <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return MediaInfo{}, ctx.Err()
}

// F2. A stop during a download sends nothing and commits nothing: the next
// start fetches the file.
func TestReview22AStopDuringADownloadKeepsTheFile(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	net := blockingNet{w.net, make(chan struct{}, 1)}
	r, err := New(Config{Guild: tGuild, Core: w.core, State: w.st, Adapter: net, TempDir: w.tmp})
	if err != nil {
		t.Fatal(err)
	}
	stop := start(t, r)
	e := withFiles(1, "look", ref("f1", "photo.jpg", 10))
	w.net.files["https://cdn.example/f1"] = []byte("the photo")
	w.net.post(e)
	w.net.live(e)
	<-net.began
	_ = stop()
	if m := w.core.find(mid(1)); m != nil {
		t.Fatalf("sent without its file: %q", m.content)
	}
	if c := w.cursor(t); c != mid(0) {
		t.Fatalf("the cursor moved past it: %s", c)
	}
	if sk, _ := w.st.MirrorSkipped(tGuild); len(sk) != 0 {
		t.Fatalf("listed as skipped: %+v", sk)
	}
	// The next start fetches it.
	r2, _ := New(Config{Guild: tGuild, Core: w.core, State: w.st, Adapter: w.net, TempDir: w.tmp})
	start(t, r2)
	eventually(t, "the message", func() bool { return w.cursor(t) == mid(1) })
	if got := w.core.find(mid(1)).content; got != "look\n[file](concord://file/v1/blob1/photo.jpg)" {
		t.Fatalf("content %q", got)
	}
}

// F3. An edit on Discord changes the text and keeps the files, also after a
// restart, and for a message whose files were replayed from the core.
func TestReview22AnEditKeepsTheFiles(t *testing.T) {
	w := newWorld(t)
	w.net.files["https://cdn.example/f1"] = []byte("hello file")
	w.net.files["https://cdn.example/big"] = bytes.Repeat([]byte("x"), 3<<20)
	runFiles(t, w, Limits{PerFile: 2 << 20}, withFiles(1, "look", ref("f1", "notes.txt", 10), ref("big", "big.bin", 3<<20)))
	edit := func(text string, at time.Time) {
		w.net.live(Event{Kind: KindEdit, Room: tRemote, ID: mid(1), Text: text, Edited: at})
	}
	edit("look, fixed a typo", time.Now())
	eventually(t, "the edit", func() bool { m := w.core.find(mid(1)); return m != nil && len(m.edits) == 1 })
	want := "look, fixed a typo\n[file](concord://file/v1/blob1/notes.txt)\n*`big.bin` (3 MB) was not mirrored. It is over this guild's 2 MB limit for mirrored files.*"
	if got := w.core.find(mid(1)).content; got != want {
		t.Fatalf("after the edit:\n%q\nwant\n%q", got, want)
	}
	edit("", time.Now().Add(time.Second)) // the text emptied: the files alone
	eventually(t, "the second edit", func() bool { return len(w.core.find(mid(1)).edits) == 2 })
	if got := w.core.find(mid(1)).content; !strings.HasPrefix(got, "[file](concord://file/v1/blob1/notes.txt)") {
		t.Fatalf("after emptying the text: %q", got)
	}
	// Kept past the sent rows' prune.
	if err := w.st.PruneMirrorSent(time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if row, ok, _ := w.st.MirrorSent(tGuild, "discord", mid(1)); !ok || !strings.Contains(row.Files, "notes.txt") {
		t.Fatalf("the file lines were pruned: %+v %v", row, ok)
	}
}

// A replay of a message already held takes its file lines from it.
func TestReview22ReplayKeepsFileLines(t *testing.T) {
	w := newWorld(t)
	w.net.files["https://cdn.example/f1"] = []byte("x")
	runFiles(t, w, Limits{}, withFiles(1, "hi", ref("f1", "a.txt", 1)))
	// Lose the sent row and the cursor, as a crash before the commit would.
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	if err := w.st.PruneMirrorSent(1 << 40); err != nil {
		t.Fatal(err)
	}
	r, _ := New(Config{Guild: tGuild, Core: w.core, State: w.st, Adapter: w.net, TempDir: w.tmp})
	start(t, r)
	eventually(t, "the replay", func() bool { return w.cursor(t) == mid(1) })
	row, ok, _ := w.st.MirrorSent(tGuild, "discord", mid(1))
	if !ok || row.Files != "[file](concord://file/v1/blob1/a.txt)" || w.net.fetches != 1 {
		t.Fatalf("row %+v %v, %d fetches", row, ok, w.net.fetches)
	}
}

// One author cannot spend the day's budget for everyone.
func TestReview22AuthorShareOfTheBudget(t *testing.T) {
	w := newWorld(t)
	for _, id := range []string{"a1", "a2", "a3", "b1"} {
		w.net.files["https://cdn.example/"+id] = bytes.Repeat([]byte("z"), 300<<10)
	}
	other := withFiles(4, "", ref("b1", "b.bin", 300<<10))
	other.Author = Author{ID: "1200000000000000008", Name: "Sara"}
	runFiles(t, w, Limits{Daily: 2 << 20, Share: 700 << 10},
		withFiles(1, "", ref("a1", "1.bin", 300<<10)),
		withFiles(2, "", ref("a2", "2.bin", 300<<10)),
		withFiles(3, "", ref("a3", "3.bin", 300<<10)),
		other,
	)
	if got := w.core.find(mid(3)).content; !strings.Contains(got, "this author's share") {
		t.Fatalf("the third file of one author: %q", got)
	}
	if got := w.core.find(mid(4)).content; !strings.HasPrefix(got, "[file](") {
		t.Fatalf("another author's file: %q", got)
	}
}

// failBudget fails reading the day's count.
type failBudget struct{ State }

func (failBudget) MirrorBytes(string, string, string) (int64, int64, error) {
	return 0, 0, errors.New("database is locked")
}

// F5. A day's count that cannot be read downloads nothing.
func TestReview22UnreadableBudgetRefuses(t *testing.T) {
	w := newWorld(t)
	w.net.files["https://cdn.example/f1"] = []byte("x")
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	r, _ := New(Config{Guild: tGuild, Core: w.core, State: failBudget{w.st}, Adapter: w.net, TempDir: w.tmp})
	start(t, r)
	e := withFiles(1, "hi", ref("f1", "a.txt", 1))
	w.net.post(e)
	w.net.live(e)
	eventually(t, "the message", func() bool { return w.cursor(t) == mid(1) })
	if w.net.fetches != 0 {
		t.Fatal("downloaded with no count of the day")
	}
}

// A host that trickles bytes inside the stall time is cut off by the
// whole download's deadline.
func TestReview22TrickleIsCutOff(t *testing.T) {
	srv, d := fileServer(t, []string{"127.0.0.1"}, func(w http.ResponseWriter, r *http.Request) {
		for {
			if _, err := w.Write([]byte("x")); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	})
	d.stall, d.base, d.floor = time.Second, 200*time.Millisecond, 1<<30
	began := time.Now()
	if _, err := d.Get(context.Background(), srv.URL+"/trickle", io.Discard, 1<<20); !errors.Is(err, ErrStalled) {
		t.Fatalf("a trickle: %v", err)
	}
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("cut off after %v", took)
	}
}

// The name is defused again after it is cut to length.
func TestReview22NameDefusedAfterTheCut(t *testing.T) {
	long := strings.Repeat("a", 112) + "concord://attach/v1/x"
	if got := fileName(long); strings.Contains(strings.ToLower(got), "concord:") {
		t.Fatalf("%q", got)
	}
}
