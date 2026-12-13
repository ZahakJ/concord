//go:build !wails && !windows

package main

import (
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/bridge"
)

// handOver gives carriedToken a descriptor of its own for the pipe's read end
// and closes the test's. carriedToken closes the number it is given, and an
// *os.File left holding that same number closed it a second time when the
// collector got to it, by when it could be some other test's file: one run in
// six failed in another test with "bad file descriptor".
func handOver(t *testing.T, r *os.File) int {
	t.Helper()
	fd, err := syscall.Dup(int(r.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	return fd
}

// The other half of bridge.carryToken: the new image takes the token from the
// descriptor, closes it, and keeps the variable from reaching anything it
// starts. A descriptor that does not carry a token is ignored.
func TestARestartedCoreTakesTheCarriedToken(t *testing.T) {
	const tok = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.WriteString(tok)
	w.Close()
	t.Setenv(bridge.TokenFDEnv, strconv.Itoa(handOver(t, r)))
	if got, _ := carriedToken(); got != tok {
		t.Fatalf("carried token %q", got)
	}
	if _, set := os.LookupEnv(bridge.TokenFDEnv); set {
		t.Error("the descriptor's number is still in the environment")
	}

	r, w, _ = os.Pipe()
	_, _ = w.WriteString("not a token")
	w.Close()
	t.Setenv(bridge.TokenFDEnv, strconv.Itoa(handOver(t, r)))
	if got, _ := carriedToken(); got != "" {
		t.Errorf("took %q from a descriptor that carried no token", got)
	}

	// The pipe's other end still open somewhere (a child that inherited it
	// from a core built before the pipe was close-on-exec): the token is
	// taken in one read, not by waiting for an end that never comes.
	r, w, _ = os.Pipe()
	defer w.Close()
	_, _ = w.WriteString(tok)
	t.Setenv(bridge.TokenFDEnv, strconv.Itoa(handOver(t, r)))
	got := make(chan string, 1)
	go func() { tok, _ := carriedToken(); got <- tok }()
	select {
	case g := <-got:
		if g != tok {
			t.Errorf("carried token %q with the write end open", g)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the new core hung reading a pipe whose write end is still open")
	}
}

// The number in the variable is not trusted to name the token's pipe: a
// descriptor that is anything else is neither read nor closed.
func TestACarriedDescriptorThatIsNotAPipeIsLeftAlone(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, _ = f.WriteString("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	_, _ = f.Seek(0, 0)
	t.Setenv(bridge.TokenFDEnv, strconv.Itoa(int(f.Fd())))
	if got, _ := carriedToken(); got != "" {
		t.Fatal("a token was taken from a regular file")
	}
	if _, err := f.Stat(); err != nil {
		t.Fatalf("the file was closed under its owner: %v", err)
	}
}

// With a new address every launch the label is on no disk: the restart hands
// it over after the token, and a label of the wrong shape is dropped.
func TestARestartCarriesTheOriginLabel(t *testing.T) {
	const tok = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	label, _ := newLabel()
	for in, want := range map[string]string{tok + "\n" + label: label, tok + "\n" + "NOT-A-LABEL": "", tok: ""} {
		r, w, _ := os.Pipe()
		_, _ = w.WriteString(in)
		w.Close()
		t.Setenv(bridge.TokenFDEnv, strconv.Itoa(handOver(t, r)))
		got, lab := carriedToken()
		if got != tok || lab != want {
			t.Errorf("carried %q, %q; want the token and %q", got, lab, want)
		}
	}
}
