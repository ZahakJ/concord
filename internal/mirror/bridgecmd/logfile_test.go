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
