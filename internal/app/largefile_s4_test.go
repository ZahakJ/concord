package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/filecrypt"
)

// S4: the core surface the large-file card and the transfers strip use.

// A large file's message carries the old-peer line after its token, and any
// caption after that.
func TestLargeFileMessageCarriesFallbackLine(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ch := ownChannel(t, s)
	body := randomBytes(50, 4096)
	tk, _ := s.BeginFileIngest(int64(len(body)), "text/plain", "a.txt")
	st, err := s.IngestFile(tk, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.SendStagedFile(ch, st.ID, "clean", "look", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	tok := filecrypt.TokenRe.FindString(m.Content)
	if want := tok + "\n" + LargeFileFallbackLine + "\nlook"; m.Content != want {
		t.Fatalf("content %q, want %q", m.Content, want)
	}
}

// The save name is a base name without separators or control characters.
func TestSafeFileName(t *testing.T) {
	for in, want := range map[string]string{
		"../../etc/passwd":       "passwd",
		`C:\Users\x\evil.exe`:    "evil.exe",
		"a\x00b\x1fc\u202ed.txt": "abcd.txt",
		"":                       "file",
		"..":                     "file",
		"   .hidden ":            "hidden",
		"film.mp4":               "film.mp4",
	} {
		if got := SafeFileName(in); got != want {
			t.Errorf("SafeFileName(%q) = %q, want %q", in, got, want)
		}
	}
	long := SafeFileName(strings.Repeat("x", 300) + ".mp4")
	if len(long) != 200 || !strings.HasSuffix(long, ".mp4") {
		t.Errorf("long name %d bytes: %q", len(long), long[len(long)-8:])
	}
}

// Saving writes the plaintext to the chosen path, whole, and refuses a token
// no held message carries.
func TestSaveLargeFileTo(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ch := ownChannel(t, s)
	body := randomBytes(51, 3*filecrypt.ChunkSize+77)
	_, tok := sendLarge(t, s, ch, body, "application/zip", "a.zip", "clean")
	dir := t.TempDir()
	path := filepath.Join(dir, "out.zip")
	if err := s.SaveLargeFileTo(ctx, ch, tok.String(), path); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("saved file differs (%v)", err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Fatalf("%d entries in the folder: a temporary file was left", len(ents))
	}
	other := tok
	other.Key[0] ^= 1
	if err := s.SaveLargeFileTo(ctx, ch, other.String(), filepath.Join(dir, "x")); err == nil {
		t.Fatal("saved a file no held message carries")
	}
}

// Pause stops a download and keeps what came; Resume continues; Remove takes
// a received file off the device (and is refused for one this device sent).
// Meanwhile both ends list the transfer, and the sender learns who got it.
func TestLargeFilePauseRemoveAndTransfers(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b := startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b)
	ch := g.Channels[0].ID
	connectAll(t, ctx, a, b)
	body := randomBytes(52, 20*filecrypt.ChunkSize)
	m, tok := sendLarge(t, a, ch, body, "application/zip", "big.zip", "clean")
	waitHeld(t, b, m.ID)
	slow := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-slow:
		default:
			close(slow)
		}
	})
	a.files.hooks.served = func(peer.ID, int64) {
		select {
		case <-slow:
		case <-time.After(150 * time.Millisecond):
		}
	}
	token := tok.String()
	if err := b.DownloadLargeFile(ch, token); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool {
		st, _ := b.LargeFileStatus(token)
		return st.Have >= 2
	}, "no progress")
	// Both ends list it.
	down := b.LargeTransfers()
	if len(down) != 1 || down[0].Dir != "down" || down[0].Token != token || down[0].Name != "big.zip" || down[0].Chunks != 20 {
		t.Fatalf("receiver's transfers: %+v", down)
	}
	waitFor(t, 10*time.Second, func() bool {
		up := a.LargeTransfers()
		return len(up) == 1 && up[0].Dir == "up" && up[0].Name == "big.zip" && up[0].Sent > 0 &&
			len(up[0].To) == 1 && up[0].To[0] == b.Fingerprint()
	}, "the sender does not list the upload")

	if err := b.PauseLargeFile(token); err != nil {
		t.Fatal(err)
	}
	st, _ := b.LargeFileStatus(token)
	if st.Downloading || !st.Held || !st.Paused || st.Have < 2 || st.Complete {
		t.Fatalf("after pause: %+v", st)
	}
	if n := len(b.LargeTransfers()); n != 0 {
		t.Fatalf("%d transfers after pause", n)
	}
	close(slow)
	if err := b.DownloadLargeFile(ch, token); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool {
		st, _ := b.LargeFileStatus(token)
		return st.Complete
	}, "resume did not complete")
	if st, _ := a.LargeFileStatus(token); len(st.DeliveredTo) != 1 || st.DeliveredTo[0] != b.Fingerprint() {
		t.Fatalf("sender's status: %+v", st)
	}

	if err := a.RemoveLargeFile(token); err == nil {
		t.Fatal("removed the only copy of a sent file")
	}
	if err := b.RemoveLargeFile(token); err != nil {
		t.Fatal(err)
	}
	if st, _ := b.LargeFileStatus(token); st.Held || st.Have != 0 {
		t.Fatalf("after remove: %+v", st)
	}
}

// A download that ends for want of a source says so in the status.
func TestLargeFileStatusCarriesTheError(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	smallLargeFiles(t)
	old := fileSourceWait
	fileSourceWait = time.Second
	t.Cleanup(func() { fileSourceWait = old })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b := startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b)
	ch := g.Channels[0].ID
	connectAll(t, ctx, a, b)
	m, tok := sendLarge(t, a, ch, randomBytes(53, 3*filecrypt.ChunkSize), "application/zip", "x.zip", "clean")
	waitHeld(t, b, m.ID)
	a.files.hooks.withhold = func(peer.ID) bool { return true }
	a.files.hooks.manifestless = true
	err := b.fetchLargeFile(ctx, ch, tok)
	if !errors.Is(err, ErrLargeFileUnavailable) {
		t.Fatalf("fetch: %v", err)
	}
	st, _ := b.LargeFileStatus(tok.String())
	if !strings.Contains(st.Error, "not available") {
		t.Fatalf("status error %q", st.Error)
	}
}
