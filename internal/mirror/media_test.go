package mirror

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func withFiles(n int, text string, files ...MediaRef) Event {
	e := msg(n, text)
	e.Files = files
	return e
}

func ref(id, name string, size int64) MediaRef {
	return MediaRef{ID: id, Name: name, Size: size, URL: "https://cdn.example/" + id}
}

// runFiles starts a runner with small limits and sends the events live.
func runFiles(t *testing.T, w *world, lim Limits, evs ...Event) *Runner {
	t.Helper()
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	r, err := New(Config{Guild: tGuild, Core: w.core, State: w.st, Adapter: w.net, TempDir: w.tmp, Limits: lim})
	if err != nil {
		t.Fatal(err)
	}
	r.wait = 10 * time.Millisecond
	start(t, r)
	for _, e := range evs {
		w.net.post(e)
		w.net.live(e)
	}
	last := evs[len(evs)-1].ID
	eventually(t, "the messages", func() bool { return w.cursor(t) == last })
	return r
}

func TestFileIsFetchedSealedAndRemoved(t *testing.T) {
	w := newWorld(t)
	w.net.files["https://cdn.example/f1"] = []byte("hello file")
	runFiles(t, w, Limits{}, withFiles(1, "look", ref("f1", "notes.txt", 10)))
	m := w.core.find(mid(1))
	if m == nil || !strings.HasPrefix(m.content, "look\n[file](concord://file/v1/blob1/notes.txt)") {
		t.Fatalf("content %+v", m)
	}
	if len(w.core.sealed) != 1 || string(w.core.sealed[0]) != "hello file" {
		t.Fatalf("sealed %q", w.core.sealed)
	}
	left, _ := os.ReadDir(w.tmp)
	if len(left) != 0 {
		t.Fatalf("downloads left in the temporary directory: %v", left)
	}
}

func TestOverCapPlaceholderAndSkippedList(t *testing.T) {
	w := newWorld(t)
	w.net.files["https://cdn.example/big"] = bytes.Repeat([]byte("x"), 3<<20)
	w.net.files["https://cdn.example/liar"] = bytes.Repeat([]byte("y"), 3<<20)
	runFiles(t, w, Limits{PerFile: 2 << 20},
		withFiles(1, "", ref("big", "lecture-04.mp4", 212<<20)), // announced over: never fetched
		withFiles(2, "", ref("liar", "small.png", 100)),         // announced small: the bytes decide
	)
	if got := w.core.find(mid(1)).content; got != "*`lecture-04.mp4` (212 MB) was not mirrored. It is over this guild's 2 MB limit for mirrored files.*" {
		t.Fatalf("line %q", got)
	}
	if got := w.core.find(mid(2)).content; !strings.Contains(got, "`small.png` was not mirrored. It is over") {
		t.Fatalf("line %q", got)
	}
	if w.net.fetches != 1 {
		t.Fatalf("%d fetches; the announced-over file must not be fetched", w.net.fetches)
	}
	sk, err := w.st.MirrorSkipped(tGuild)
	if err != nil || len(sk) != 2 || sk[0].Reason != reasonOverCap || sk[0].Name != "lecture-04.mp4" || sk[0].Size != 212<<20 {
		t.Fatalf("skipped %+v %v", sk, err)
	}
	if len(w.core.sealed) != 0 {
		t.Fatal("an over-cap file was sealed")
	}
}

func TestDailyBudget(t *testing.T) {
	w := newWorld(t)
	for i := 1; i <= 3; i++ {
		w.net.files[fmt.Sprintf("https://cdn.example/f%d", i)] = bytes.Repeat([]byte("z"), 400<<10)
	}
	r := runFiles(t, w, Limits{Daily: 1 << 20},
		withFiles(1, "a", ref("f1", "1.bin", 400<<10)),
		withFiles(2, "b", ref("f2", "2.bin", 400<<10)),
		withFiles(3, "c", ref("f3", "3.bin", 400<<10)),
	)
	if len(w.core.sealed) != 2 {
		t.Fatalf("%d files sealed under a budget for two", len(w.core.sealed))
	}
	if got := w.core.find(mid(3)).content; got != "c\n*`3.bin` was not mirrored yet: today's limit for mirrored files is reached.*" {
		t.Fatalf("line %q", got)
	}
	sk, _ := w.st.MirrorSkipped(tGuild)
	if len(sk) != 1 || sk[0].Reason != reasonBudget {
		t.Fatalf("skipped %+v", sk)
	}
	_ = r
}

func TestDiskFullMessagesStillArrive(t *testing.T) {
	w := newWorld(t)
	w.net.files["https://cdn.example/f1"] = []byte("data")
	w.core.sealErr = &os.PathError{Op: "write", Path: "blob", Err: syscall.ENOSPC}
	r := runFiles(t, w, Limits{}, withFiles(1, "text survives", ref("f1", "pic.png", 4)), msg(2, "and so does the next"))
	if got := w.core.find(mid(1)).content; got != "text survives\n*`pic.png` was not mirrored yet: the bridge's disk is full.*" {
		t.Fatalf("line %q", got)
	}
	if w.core.find(mid(2)) == nil {
		t.Fatal("the next message did not arrive")
	}
	if st := r.status(); !slices.Contains(st.Need, "disk-full") {
		t.Fatalf("status %+v", st)
	}
}

// A message replayed after a crash fetches nothing again.
func TestReplayFetchesNothing(t *testing.T) {
	w := newWorld(t)
	w.net.files["https://cdn.example/f1"] = []byte("x")
	runFiles(t, w, Limits{}, withFiles(1, "", ref("f1", "a", 1)))
	if err := w.st.SetMirrorCursor(tGuild, "discord", string(tRemote), mid(0)); err != nil {
		t.Fatal(err)
	}
	r, _ := New(Config{Guild: tGuild, Core: w.core, State: w.st, Adapter: w.net, TempDir: w.tmp})
	start(t, r)
	eventually(t, "the replay", func() bool { return w.cursor(t) == mid(1) })
	if w.net.fetches != 1 {
		t.Fatalf("%d fetches", w.net.fetches)
	}
}

// A name cannot smuggle a token or end the line's code span.
func TestFileNameInLineIsDefanged(t *testing.T) {
	for _, n := range []string{"concord://attach/v1/x", "a`b", "", "@everyone.png"} {
		got := fileName(n)
		if strings.Contains(strings.ToLower(got), "concord://") || strings.Contains(got, "`") || got == "" || strings.Contains(got, "@everyone") {
			t.Fatalf("%q -> %q", n, got)
		}
	}
}
