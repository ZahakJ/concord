package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/chunkstore"
	"github.com/ZahakJ/concord/internal/filecrypt"
	"github.com/ZahakJ/concord/internal/store"
)

// asReceived turns a file this device sent into one it received (and so
// may evict), as TestLargeFileCeiling does.
func asReceived(t *testing.T, s *Service, tok filecrypt.Token) string {
	t.Helper()
	id := fmt.Sprintf("%x", tok.FileID)
	r, ok, err := s.store.LargeFile(id)
	if err != nil || !ok {
		t.Fatalf("no row for %s: %v", id, err)
	}
	_ = s.store.DeleteLargeFile(r.ID)
	r.Role = store.LargeFileReceived
	if err := s.store.AddLargeFile(r); err != nil {
		t.Fatal(err)
	}
	return id
}

// F2: a file of one's own past the ceiling, with room beside the reserve,
// evicts nothing: idle received files stay.
func TestAskedPastTheCeilingEvictsOnlyWhatTheReserveNeeds(t *testing.T) {
	smallLargeFiles(t)
	diskOf(t, askedReserve+20*filecrypt.SealedChunkSize)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ch := ownChannel(t, s)
	if err := s.SetLargeFileCeiling(3 * filecrypt.SealedChunkSize); err != nil {
		t.Fatal(err)
	}
	_, tok := sendLarge(t, s, ch, randomBytes(51, 2*filecrypt.ChunkSize), "text/plain", "kept", "clean")
	id := asReceived(t, s, tok)
	if _, err := sendLargeErr(s, ch, randomBytes(52, 5*filecrypt.ChunkSize), "text/plain", "big", "clean"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.store.LargeFile(id); !ok {
		t.Fatal("an idle received file was evicted though the device had room beside the reserve")
	}
	// With room only if it goes, it goes, and no more than that.
	_, tok2 := sendLarge(t, s, ch, randomBytes(53, 2*filecrypt.ChunkSize), "text/plain", "kept2", "clean")
	id2 := asReceived(t, s, tok2)
	diskOf(t, askedReserve+5*filecrypt.SealedChunkSize)
	if _, err := sendLargeErr(s, ch, randomBytes(54, 6*filecrypt.ChunkSize), "text/plain", "big2", "clean"); err != nil {
		t.Fatalf("room once one idle file goes: %v", err)
	}
	_, ok1, _ := s.store.LargeFile(id)
	_, ok2, _ := s.store.LargeFile(id2)
	if ok1 && ok2 || !ok1 && !ok2 {
		t.Fatalf("want exactly one idle file evicted (the older): kept %v, kept2 %v", ok1, ok2)
	}
}

// F5: when the device cannot say what it has free, nothing goes past the
// ceiling; under it, a file still goes.
func TestUnknownFreeSpaceKeepsTheCeiling(t *testing.T) {
	smallLargeFiles(t)
	old := freeSpaceOf
	freeSpaceOf = func(string) (int64, bool) { return 0, false }
	t.Cleanup(func() { freeSpaceOf = old })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ownChannel(t, s)
	if err := s.SetLargeFileCeiling(2 * filecrypt.SealedChunkSize); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginFileIngest(4*filecrypt.ChunkSize, "text/plain", "big"); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("past the ceiling with free space unknown: %v", err)
	}
	if _, err := s.BeginFileIngest(filecrypt.ChunkSize, "text/plain", "small"); err != nil {
		t.Fatalf("under the ceiling: %v", err)
	}
	if got := s.LargeFileLimit(); got > filecrypt.ChunkSize {
		t.Fatalf("limit %d promises past the ceiling", got)
	}
}

// F6: a video holds the room for its clean copy from the ingest on, and
// lets go of it when it is discarded.
func TestVideoReservesItsCleanCopy(t *testing.T) {
	smallLargeFiles(t)
	diskOf(t, askedReserve+20*filecrypt.SealedChunkSize)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ownChannel(t, s)
	tk, err := s.BeginFileIngest(3*filecrypt.ChunkSize, "video/mp4", "a.mp4")
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.IngestFile(tk, bytes.NewReader(randomBytes(55, 3*filecrypt.ChunkSize)))
	if err != nil {
		t.Fatal(err)
	}
	s.files.roomMu.Lock()
	held := s.files.reserved
	s.files.roomMu.Unlock()
	if held != 3*filecrypt.SealedChunkSize {
		t.Fatalf("room held for the clean copy: %d, want %d", held, 3*filecrypt.SealedChunkSize)
	}
	s.DiscardStagedFile(st.ID)
	s.files.roomMu.Lock()
	held = s.files.reserved
	s.files.roomMu.Unlock()
	if held != 0 {
		t.Fatalf("room still held after the discard: %d", held)
	}
}

// F4: a file shared in with no tap is held to the ceiling, counting every
// staged file; past it the person's tap is needed, and the same file goes
// through BeginFileIngest.
func TestSharedIngestNeedsATapPastTheCeiling(t *testing.T) {
	smallLargeFiles(t)
	diskOf(t, askedReserve+20*filecrypt.SealedChunkSize)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ownChannel(t, s)
	if err := s.SetLargeFileCeiling(3 * filecrypt.SealedChunkSize); err != nil {
		t.Fatal(err)
	}
	tk, err := s.BeginSharedFileIngest(2*filecrypt.ChunkSize, "text/plain", "one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestFile(tk, bytes.NewReader(randomBytes(56, 2*filecrypt.ChunkSize))); err != nil {
		t.Fatal(err)
	}
	if got := s.SharedIngestRoom(); got != filecrypt.ChunkSize {
		t.Fatalf("room left for shares: %d, want one chunk", got)
	}
	if _, err := s.BeginSharedFileIngest(2*filecrypt.ChunkSize, "text/plain", "two"); !errors.Is(err, ErrNeedsTap) {
		t.Fatalf("a second share past the ceiling: %v", err)
	}
	if _, err := s.BeginSharedFileIngest(20*filecrypt.ChunkSize, "text/plain", "huge"); !errors.Is(err, ErrNeedsTap) {
		t.Fatalf("a share over the ceiling alone: %v", err)
	}
	if _, err := s.BeginFileIngest(2*filecrypt.ChunkSize, "text/plain", "two"); err != nil {
		t.Fatalf("the same file on a tap: %v", err)
	}
}

// twoHosts starts a sender and a receiver whose store keeps three chunks,
// with room on the device beside the reserve; pull fetches a file on the
// receiver, tapped or not, and waits for it to end.
func twoHosts(t *testing.T, ctx context.Context) (a, b *Service, ch string, pull func(filecrypt.Token, bool) error) {
	t.Helper()
	smallLargeFiles(t)
	diskOf(t, askedReserve+200*filecrypt.SealedChunkSize)
	a, b = startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b)
	ch = g.Channels[0].ID
	connectAll(t, ctx, a, b)
	if err := b.SetLargeFileCeiling(3 * filecrypt.SealedChunkSize); err != nil {
		t.Fatal(err)
	}
	pull = func(tok filecrypt.Token, asked bool) error {
		if err := b.DownloadLargeFileAs(ch, tok.String(), asked); err != nil {
			return err
		}
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			st, _ := b.LargeFileStatus(tok.String())
			if st.Complete {
				return nil
			}
			if !st.Downloading && st.Error != "" {
				return errors.New(st.Error)
			}
			time.Sleep(50 * time.Millisecond)
		}
		return errors.New("timed out")
	}
	return a, b, ch, pull
}

// F3: one big file of the person's own past the ceiling does not shut out
// a small pull nobody asked for.
func TestUntappedPullBesideOwnBigFile(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, ch, pull := twoHosts(t, ctx)
	if _, err := sendLargeErr(b, ch, randomBytes(60, 6*filecrypt.ChunkSize), "text/plain", "mine", "clean"); err != nil {
		t.Fatal(err)
	}
	m, small := sendLarge(t, a, ch, randomBytes(61, filecrypt.ChunkSize), "application/zip", "s.zip", "clean")
	waitHeld(t, b, m.ID)
	if err := pull(small, false); err != nil {
		t.Fatalf("a small untapped pull beside one's own big file: %v", err)
	}
}

// F1: a resume that is not a tap is held to the ceiling, unless the person
// tapped for that file before; then it still counts as asked.
func TestUntappedResumeAfterATap(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, ch, pull := twoHosts(t, ctx)
	m, big := sendLarge(t, a, ch, randomBytes(62, 5*filecrypt.ChunkSize), "application/zip", "b.zip", "clean")
	waitHeld(t, b, m.ID)
	if err := pull(big, false); err == nil || !bytes.Contains([]byte(err.Error()), []byte("kept for large files")) {
		t.Fatalf("an untapped pull of a file over the ceiling: %v", err)
	}
	if err := b.DownloadLargeFile(ch, big.String()); err != nil {
		t.Fatal(err)
	}
	if err := b.PauseLargeFile(big.String()); err != nil {
		t.Fatal(err)
	}
	if err := pull(big, false); err != nil {
		t.Fatalf("an untapped resume after a real tap: %v", err)
	}
}

// F7: a tap is not swallowed by a download that has already given up.
func TestTapReplacesADyingDownload(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, ch, pull := twoHosts(t, ctx)
	m, tok := sendLarge(t, a, ch, randomBytes(63, 2*filecrypt.ChunkSize), "application/zip", "c.zip", "clean")
	waitHeld(t, b, m.ID)
	id := chunkstore.IDString(tok.FileID)
	dctx, dcancel := context.WithCancel(ctx)
	dcancel()
	dying := &download{s: b, id: id, ctx: dctx, cancel: dcancel, ready: make(chan struct{}), done: make(chan struct{})}
	b.files.mu.Lock()
	b.files.downloads[id] = dying
	b.files.mu.Unlock()
	if err := pull(tok, true); err != nil {
		t.Fatalf("a tap beside a dying download: %v", err)
	}
}
