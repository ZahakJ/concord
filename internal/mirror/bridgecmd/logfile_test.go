package bridgecmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The bridge's log is kept, redacted, and capped at two generations.
func TestLogFileRotatesAndRedacts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, logFileName)
	rf := openRotating(path, 200)
	w := RedactWriter{rf}
	tok := "MTEwMDAwMDAwMDAwMDAwMDAwOQ.GabcDE.abcdefghijklmnopqrstuvwxyz0123456789AB"
	if _, err := w.Write([]byte("bridge: token " + tok + "\n")); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), tok) || !strings.Contains(string(b), "bridge: token") {
		t.Fatalf("the log holds %q", b)
	}
	for i := 0; i < 20; i++ {
		_, _ = w.Write([]byte("a line of the bridge's log\n"))
	}
	st, err := os.Stat(path)
	if err != nil || st.Size() > 200 {
		t.Fatalf("the log grew past its cap: %v %v", st.Size(), err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("the log is %v", st.Mode().Perm())
	}
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Fatal("no earlier generation kept")
	}
	if _, err := os.Stat(path + ".2"); err == nil {
		t.Fatal("more than two generations")
	}
}

// A link planted where the log goes is not followed: nothing is appended to
// what it points at, and that file's mode is left alone.
func TestLogFileRefusesALink(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("kept\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, logFileName)
	if err := os.Symlink(victim, path); err != nil {
		t.Skip("no symlinks here")
	}
	rf := openRotating(path, 200)
	if _, err := rf.Write([]byte("a line\n")); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(victim)
	st, _ := os.Stat(victim)
	if string(b) != "kept\n" || st.Mode().Perm() != 0o644 {
		t.Fatalf("the link was followed: %q %v", b, st.Mode().Perm())
	}
}

// A log left group- or world-readable is made the owner's alone, and one
// whose directory did not exist yet starts when it does.
func TestLogFileTightensAndStartsLate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "later")
	path := filepath.Join(dir, logFileName)
	rf := openRotating(path, 1<<20)
	_, _ = rf.Write([]byte("lost: no directory yet\n"))
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	_, _ = rf.Write([]byte("kept\n"))
	if b, _ := os.ReadFile(path); string(b) != "kept\n" {
		t.Fatalf("the log holds %q", b)
	}
	loose := filepath.Join(dir, "loose.log")
	if err := os.WriteFile(loose, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	openRotating(loose, 1<<20)
	if st, _ := os.Stat(loose); st.Mode().Perm() != 0o600 {
		t.Fatalf("an existing log stayed %v", st.Mode().Perm())
	}
}

// The log keeps its line when stderr cannot take it.
func TestTeeOutlivesAFailedWriter(t *testing.T) {
	closed, _ := os.CreateTemp(t.TempDir(), "closed")
	_ = closed.Close()
	var got strings.Builder
	if _, err := (tee{closed, &got}).Write([]byte("line\n")); err != nil || got.String() != "line\n" {
		t.Fatalf("%q %v", got.String(), err)
	}
}
