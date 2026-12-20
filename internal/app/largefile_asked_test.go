package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/chunkstore"
	"github.com/ZahakJ/concord/internal/filecrypt"
)

// diskOf makes the device report free bytes for the test.
func diskOf(t *testing.T, free int64) {
	t.Helper()
	old := freeSpaceOf
	freeSpaceOf = func(string) (int64, bool) { return free, true }
	t.Cleanup(func() { freeSpaceOf = old })
}

// The person's own file may be larger than the store's ceiling (a tenth of
// the free space, on a phone) when the device holds it beside the 2 GiB
// it keeps free.
func TestOwnLargeFilePassesTheCeilingWhenItFits(t *testing.T) {
	smallLargeFiles(t)
	diskOf(t, askedReserve+10*filecrypt.SealedChunkSize)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ch := ownChannel(t, s)
	if err := s.SetLargeFileCeiling(2 * filecrypt.SealedChunkSize); err != nil {
		t.Fatal(err)
	}
	body := randomBytes(41, 4*filecrypt.ChunkSize)
	if _, err := sendLargeErr(s, ch, body, "text/plain", "big.txt", "clean"); err != nil {
		t.Fatalf("a four-chunk file of one's own, room on the device, a two-chunk ceiling: %v", err)
	}
	if got := s.LargeFileLimit(); got < 4*filecrypt.ChunkSize {
		t.Fatalf("the limit shown is %d, under what was just sent", got)
	}
}

// After one file of one's own over the ceiling (sent, so never evicted), a
// smaller one still goes: the store stands over its ceiling, the device
// keeps its reserve.
func TestOwnSmallFileAfterABigOne(t *testing.T) {
	smallLargeFiles(t)
	diskOf(t, askedReserve+10*filecrypt.SealedChunkSize)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ch := ownChannel(t, s)
	if err := s.SetLargeFileCeiling(2 * filecrypt.SealedChunkSize); err != nil {
		t.Fatal(err)
	}
	if _, err := sendLargeErr(s, ch, randomBytes(44, 4*filecrypt.ChunkSize), "text/plain", "big.txt", "clean"); err != nil {
		t.Fatal(err)
	}
	if _, err := sendLargeErr(s, ch, randomBytes(45, filecrypt.ChunkSize), "text/plain", "small.txt", "clean"); err != nil {
		t.Fatalf("a one-chunk file after a four-chunk one: %v", err)
	}
	// With no room beside the reserve, the small one is refused too.
	diskOf(t, askedReserve)
	if _, err := sendLargeErr(s, ch, randomBytes(46, filecrypt.ChunkSize), "text/plain", "small2.txt", "clean"); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("no room beside the reserve: %v", err)
	}
}

// A video is checked for twice its size before a byte is read: the
// original and its clean copy are both on disk until it is sent.
func TestOwnVideoNeedsRoomForItsCleanCopy(t *testing.T) {
	smallLargeFiles(t)
	diskOf(t, askedReserve+6*filecrypt.SealedChunkSize)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ownChannel(t, s)
	if err := s.SetLargeFileCeiling(filecrypt.SealedChunkSize); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginFileIngest(4*filecrypt.ChunkSize, "text/plain", "a.txt"); err != nil {
		t.Fatalf("four chunks of text beside six free: %v", err)
	}
	if _, err := s.BeginFileIngest(4*filecrypt.ChunkSize, "video/mp4", "a.mp4"); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("a four-chunk video needs eight: %v", err)
	}
}

// Past the ceiling, a file that would leave the device under 2 GiB free is
// refused before a byte is read, and the message says what is kept free.
func TestOwnLargeFileRefusedWhenItWouldTakeTheReserve(t *testing.T) {
	smallLargeFiles(t)
	diskOf(t, askedReserve+2*filecrypt.SealedChunkSize)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ownChannel(t, s)
	if err := s.SetLargeFileCeiling(filecrypt.SealedChunkSize); err != nil {
		t.Fatal(err)
	}
	_, err := s.BeginFileIngest(4*filecrypt.ChunkSize, "text/plain", "big.txt")
	if !errors.Is(err, ErrNoRoom) {
		t.Fatalf("four chunks with two beside the reserve: %v", err)
	}
	if !strings.Contains(err.Error(), "2.0 GB is kept free") {
		t.Fatalf("the refusal does not say what is kept: %v", err)
	}
	// Shown: half of what is beside the reserve, as a video is on disk twice.
	if got, want := s.LargeFileLimit(), int64(filecrypt.ChunkSize); got != want {
		t.Fatalf("limit shown %d, want %d", got, want)
	}
	// Under the ceiling the old margin holds: a one-chunk file goes.
	if _, err := s.BeginFileIngest(filecrypt.ChunkSize, "text/plain", "small.txt"); err != nil {
		t.Fatalf("a file under the ceiling: %v", err)
	}
}

// A file larger than the receiver's ceiling is not pulled by anything but a
// tap: arriving fetches nothing, a read (not a tap) is refused, and the
// person's Download fetches it whole.
func TestIncomingLargeFileNeedsATap(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	smallLargeFiles(t)
	diskOf(t, askedReserve+100*filecrypt.SealedChunkSize)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b := startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b)
	ch := g.Channels[0].ID
	connectAll(t, ctx, a, b)
	if err := b.SetLargeFileCeiling(2 * filecrypt.SealedChunkSize); err != nil {
		t.Fatal(err)
	}
	body := randomBytes(43, 5*filecrypt.ChunkSize)
	m, tok := sendLarge(t, a, ch, body, "application/zip", "x.zip", "clean")
	waitHeld(t, b, m.ID)
	time.Sleep(500 * time.Millisecond)
	if st, _ := b.LargeFileStatus(tok.String()); st.Held || st.Downloading {
		t.Fatalf("fetched without a tap: %+v", st)
	}
	d, err := b.startDownload(ch, tok, false)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-d.done:
	case <-time.After(30 * time.Second):
		t.Fatal("the unasked pull never ended")
	}
	if !errors.Is(d.err, ErrNoRoom) {
		t.Fatalf("a pull nobody asked for, over the ceiling: %v", d.err)
	}
	waitFor(t, 10*time.Second, func() bool {
		b.files.mu.Lock()
		defer b.files.mu.Unlock()
		return b.files.downloads[chunkstore.IDString(tok.FileID)] == nil
	}, "the refused pull stayed")
	if err := b.DownloadLargeFile(ch, tok.String()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 30*time.Second, func() bool {
		st, _ := b.LargeFileStatus(tok.String())
		return st.Complete
	}, "the tapped download did not finish")
	if got := plainOf(t, b, ch, tok); string(got) != string(body) {
		t.Fatal("received file differs")
	}
}

// The limit shown for a file that is not a video is not halved: only a
// video (or audio the cleaner rewrites) is on disk twice while it is sent.
// Each figure is exactly what BeginFileIngest takes, one chunk more is
// refused, so neither label promises what the device cannot hold.
func TestLargeFileLimitsSplitVideoFromTheRest(t *testing.T) {
	smallLargeFiles(t)
	diskOf(t, askedReserve+4*filecrypt.SealedChunkSize)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ownChannel(t, s)
	if err := s.SetLargeFileCeiling(filecrypt.SealedChunkSize); err != nil {
		t.Fatal(err)
	}
	l := s.LargeFileLimits()
	if want := int64(4 * filecrypt.ChunkSize); l.Any != want {
		t.Fatalf("any file: shown %d, want %d", l.Any, want)
	}
	if want := int64(2 * filecrypt.ChunkSize); l.Video != want {
		t.Fatalf("video: shown %d, want %d", l.Video, want)
	}
	if got := s.LargeFileLimit(); got != l.Video {
		t.Fatalf("LargeFileLimit %d is not the video figure %d", got, l.Video)
	}
	if _, err := s.BeginFileIngest(l.Any, "application/pdf", "a.pdf"); err != nil {
		t.Fatalf("a file of the size shown for any file: %v", err)
	}
	if _, err := s.BeginFileIngest(l.Any+filecrypt.ChunkSize, "application/pdf", "b.pdf"); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("a chunk past the size shown went: %v", err)
	}
	if _, err := s.BeginFileIngest(l.Video, "video/mp4", "a.mp4"); err != nil {
		t.Fatalf("a video of the size shown for videos: %v", err)
	}
	if _, err := s.BeginFileIngest(l.Video+filecrypt.ChunkSize, "video/mp4", "b.mp4"); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("a video a chunk past the size shown went: %v", err)
	}
}
