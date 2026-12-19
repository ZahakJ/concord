package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/filecrypt"
	"github.com/ZahakJ/concord/internal/store"
)

// Tests for the G1 review's findings (REVIEW-G1.md), one or more per finding.

func ownGuild(t *testing.T, s *Service) domain.Guild {
	t.Helper()
	g, err := s.CreateGuild("files")
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func fileIDOf(tok filecrypt.Token) string { return fmt.Sprintf("%x", tok.FileID) }

// ---- M1 ----

// G1 M1: a source that trickles chunks beside an honest one does not hold
// the download up: the honest source takes its chunks over.
func TestLargeFileTricklingSourceIsRoutedAround(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	smallLargeFiles(t)
	old := fileReissueAfter
	fileReissueAfter = 300 * time.Millisecond
	t.Cleanup(func() { fileReissueAfter = old })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, c := startService(t, ctx), startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b, c)
	ch := g.Channels[0].ID
	connectAll(t, ctx, a, b, c)
	body := randomBytes(31, 24*filecrypt.ChunkSize)
	m, tok := sendLarge(t, a, ch, body, "application/zip", "x.zip", "clean")
	waitHeld(t, b, m.ID)
	waitHeld(t, c, m.ID)
	if err := b.fetchLargeFile(ctx, ch, tok); err != nil {
		t.Fatal(err)
	}
	// b now sends c one chunk every 20 s; a stays honest.
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	cID := c.host.AddrInfo().ID
	b.files.hooks.served = func(to peer.ID, _ int64) {
		if to == cID {
			select {
			case <-stop:
			case <-time.After(20 * time.Second):
			}
		}
	}
	tctx, tcancel := context.WithTimeout(ctx, 10*time.Second)
	defer tcancel()
	start := time.Now()
	if err := c.fetchLargeFile(tctx, ch, tok); err != nil {
		t.Fatalf("download beside a trickling source: %v after %v", err, time.Since(start))
	}
	if got := plainOf(t, c, ch, tok); !bytes.Equal(got, body) {
		t.Fatal("file differs")
	}
}

// G1 M1: sources that claim every chunk and answer each with an empty frame
// are backed off, so the download ends as unavailable instead of asking
// them again every rescan for ever.
func TestLargeFileEmptyAnswerSourceIsBackedOff(t *testing.T) {
	if testing.Short() {
		t.Skip("network integration test")
	}
	smallLargeFiles(t)
	oldWait := fileSourceWait
	fileSourceWait = 1500 * time.Millisecond
	t.Cleanup(func() { fileSourceWait = oldWait })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b, c := startService(t, ctx), startService(t, ctx), startService(t, ctx)
	g := guildWith(t, a, b, c)
	ch := g.Channels[0].ID
	connectAll(t, ctx, a, b, c)
	m, tok := sendLarge(t, a, ch, randomBytes(32, 12*filecrypt.ChunkSize), "application/zip", "x.zip", "clean")
	waitHeld(t, b, m.ID)
	waitHeld(t, c, m.ID)
	if err := b.fetchLargeFile(ctx, ch, tok); err != nil {
		t.Fatal(err)
	}
	a.files.hooks.withhold = func(peer.ID) bool { return true }
	b.files.hooks.withhold = func(peer.ID) bool { return true }
	cnt := newCounting()
	cnt.receiver(c)
	tctx, tcancel := context.WithTimeout(ctx, 20*time.Second)
	defer tcancel()
	err := c.fetchLargeFile(tctx, ch, tok)
	if !errors.Is(err, ErrLargeFileUnavailable) {
		t.Fatalf("download from withholding sources: %v, want unavailable", err)
	}
	cnt.mu.Lock()
	defer cnt.mu.Unlock()
	for p, n := range cnt.requests {
		if n > 3*fileStreamsPerSource {
			t.Fatalf("%d chunk requests to withholding source %s", n, p)
		}
	}
}

// ---- M2 ----

func filesOnDisk(t *testing.T, dir string) int {
	t.Helper()
	return largeFilesIn(t, filepath.Join(dir, "files"))
}

// G1 M2: a channel removed, a guild left or deleted, and retention pruning
// each take the large files only their messages named off disk.
func TestLargeFileOrphansGoWithTheirMessages(t *testing.T) {
	smallLargeFiles(t)
	for _, path := range []string{"channel", "guild", "retention"} {
		t.Run(path, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			dir := t.TempDir()
			s := startServiceDir(t, ctx, dir)
			g := ownGuild(t, s)
			ch := g.Channels[0].ID
			waitFor(t, 30*time.Second, s.store.BlobRefsComplete, "blob index backfill")
			_, tok := sendLarge(t, s, ch, randomBytes(33, 2*filecrypt.ChunkSize), "text/plain", "a.txt", "clean")
			if n := filesOnDisk(t, dir); n != 3 {
				t.Fatalf("%d files for a sent file", n)
			}
			switch path {
			case "channel":
				s.applyChannelRemoved(g.ID, ch)
			case "guild":
				if err := s.deleteGuildLocal(g.ID); err != nil {
					t.Fatal(err)
				}
			case "retention":
				if err := s.SetRetention(g.ID, ch, 60); err != nil {
					t.Fatal(err)
				}
				s.sweepRetention(time.Now().Add(2 * time.Hour))
			}
			if n := filesOnDisk(t, dir); n != 0 {
				t.Fatalf("%s: %d files left", path, n)
			}
			if _, ok, _ := s.store.LargeFile(fileIDOf(tok)); ok {
				t.Fatalf("%s: row left", path)
			}
		})
	}
}

// G1 M2.1: a delete that came while the blob index was incomplete (it
// released nothing) is caught once the index completes at the next launch.
func TestLargeFileLaunchWindowDeleteIsCaught(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	s := startServiceDir(t, ctx, dir)
	ch := ownChannel(t, s)
	waitFor(t, 30*time.Second, s.store.BlobRefsComplete, "blob index backfill")
	m, tok := sendLarge(t, s, ch, randomBytes(34, 2*filecrypt.ChunkSize), "text/plain", "a.txt", "clean")
	// The delete as the launch window applies it: the row marked, nothing
	// released.
	if _, _, err := s.store.MarkDeleted(m.ID, nil, true); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2 := startServiceDir(t, ctx, dir)
	waitFor(t, 30*time.Second, func() bool {
		_, ok, _ := s2.store.LargeFile(fileIDOf(tok))
		return !ok && largeFilesIn(t, filepath.Join(dir, "files")) == 0
	}, "the orphaned file stayed after the index completed")
}

// G1 M2.4: a file whose send went out but whose state update did not is
// kept at the next launch as a sent file.
func TestLargeFileSentButStillStagedIsKept(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	s := startServiceDir(t, ctx, dir)
	ch := ownChannel(t, s)
	waitFor(t, 30*time.Second, s.store.BlobRefsComplete, "blob index backfill")
	_, tok := sendLarge(t, s, ch, randomBytes(35, 2*filecrypt.ChunkSize), "text/plain", "a.txt", "clean")
	id := fileIDOf(tok)
	r, _, _ := s.store.LargeFile(id)
	_ = s.store.DeleteLargeFile(id)
	r.State = store.LargeFileStaged
	if err := s.store.AddLargeFile(r); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2 := startServiceDir(t, ctx, dir)
	got, ok, _ := s2.store.LargeFile(id)
	if !ok || got.State != store.LargeFileComplete || got.Role != store.LargeFileSent {
		t.Fatalf("after the restart: %+v %v", got, ok)
	}
	if n := largeFilesIn(t, filepath.Join(dir, "files")); n != 3 {
		t.Fatalf("%d files on disk", n)
	}
}

// ---- M3 ----

// G1 M3: a file takes its sealed chunks against the ceiling: a one-byte
// file is a whole chunk.
func TestLargeFileCeilingCountsSealedChunks(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ch := ownChannel(t, s)
	if err := s.SetLargeFileCeiling(3 * filecrypt.SealedChunkSize); err != nil {
		t.Fatal(err)
	}
	// One's own file may go past the ceiling only beside the 2 GiB kept
	// free (roomOnDisk); with no more than that free, the ceiling holds.
	diskOf(t, askedReserve)
	for i := 0; i < 3; i++ {
		sendLarge(t, s, ch, []byte{byte(i)}, "text/plain", "a", "clean")
	}
	if _, err := sendLargeErr(s, ch, []byte{9}, "text/plain", "a", "clean"); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("a fourth chunk under a three-chunk ceiling: %v", err)
	}
}

// blockingReader hands out body after started is closed... it closes
// started on its first read and blocks until release is closed.
type blockingReader struct {
	r       io.Reader
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingReader) Read(p []byte) (int, error) {
	b.once.Do(func() {
		close(b.started)
		<-b.release
	})
	return b.r.Read(p)
}

// G1 M3: an ingest in progress holds its room: a second one that would not
// fit beside it is refused, under the ceiling and on the disk alike.
func TestLargeFileIngestReservesRoom(t *testing.T) {
	smallLargeFiles(t)
	const size = 3 * filecrypt.ChunkSize
	for _, limit := range []string{"ceiling", "disk"} {
		t.Run(limit, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s := startService(t, ctx)
			ownChannel(t, s)
			switch limit {
			case "ceiling":
				if err := s.SetLargeFileCeiling(5 * filecrypt.SealedChunkSize); err != nil {
					t.Fatal(err)
				}
				// As in TestLargeFileCeilingCountsSealedChunks: no room past
				// the ceiling beside the reserve.
				diskOf(t, askedReserve)
			case "disk":
				old := freeSpaceOf
				freeSpaceOf = func(string) (int64, bool) { return diskMargin + 5*filecrypt.SealedChunkSize, true }
				t.Cleanup(func() { freeSpaceOf = old })
				if err := s.SetLargeFileCeiling(1 << 40); err != nil {
					t.Fatal(err)
				}
			}
			tk1, err := s.BeginFileIngest(size, "text/plain", "a")
			if err != nil {
				t.Fatal(err)
			}
			tk2, err := s.BeginFileIngest(size, "text/plain", "b")
			if err != nil {
				t.Fatal(err)
			}
			br := &blockingReader{r: bytes.NewReader(randomBytes(36, size)), started: make(chan struct{}), release: make(chan struct{})}
			first := make(chan error, 1)
			go func() {
				_, err := s.IngestFile(tk1, br)
				first <- err
			}()
			<-br.started
			_, err = s.IngestFile(tk2, bytes.NewReader(randomBytes(37, size)))
			close(br.release)
			if !errors.Is(err, ErrNoRoom) {
				t.Fatalf("a second ingest beside one in progress: %v", err)
			}
			if err := <-first; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// ---- M4 ----

// G1 M4: only listed media types render inline.
func TestInlineTypesAreAList(t *testing.T) {
	for _, ty := range []string{"video/mp4", "video/webm", "video/quicktime", "audio/mpeg", "audio/mp4", "audio/ogg",
		"audio/webm", "audio/wav", "audio/flac", "audio/aac", "image/png", "image/jpeg", "image/gif", "image/webp", "image/avif", "VIDEO/MP4"} {
		if !inlineType(ty) {
			t.Errorf("%s not inline", ty)
		}
	}
	for _, ty := range []string{"audio/mpegurl", "audio/x-mpegurl", "application/vnd.apple.mpegurl", "video/x-matroska",
		"video/mp2t", "audio/x-scpls", "image/svg+xml", "text/html", "video/", "audio/mpeg;x=1"} {
		if inlineType(ty) {
			t.Errorf("%s inline", ty)
		}
	}
}

// ---- S1 ----

// G1 S1: a read ticket stops working when its message is deleted (on a
// device that keeps the body) and when App Lock
// engages.
func TestReadTicketRechecked(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ch := ownChannel(t, s)
	waitFor(t, 30*time.Second, s.store.BlobRefsComplete, "blob index backfill")
	body := randomBytes(38, 4096)

	m, tok := sendLarge(t, s, ch, body, "text/plain", "a.txt", "clean")
	url := readTicketURL(t, s, ch, tok)
	if res := get(t, s, url, ""); res.StatusCode != 200 {
		t.Fatalf("read: %d", res.StatusCode)
	}
	if _, _, err := s.store.MarkDeleted(m.ID, nil, true); err != nil {
		t.Fatal(err)
	}
	if res := get(t, s, url, ""); res.StatusCode != http.StatusNotFound {
		t.Fatalf("a ticket outlived its message: %d", res.StatusCode)
	}

	_, tok3 := sendLarge(t, s, ch, randomBytes(40, 4096), "text/plain", "c.txt", "clean")
	url3 := readTicketURL(t, s, ch, tok3)
	s.DropFileTickets()
	if res := get(t, s, url3, ""); res.StatusCode != http.StatusNotFound {
		t.Fatalf("a ticket outlived App Lock: %d", res.StatusCode)
	}
}

// ---- S4 ----

// G1 S4: a token with the reserved pq field is refused before any download.
func TestPQTokenRefusedUpFront(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ch := ownChannel(t, s)
	_, tok := sendLarge(t, s, ch, randomBytes(41, 4096), "text/plain", "a.txt", "clean")
	tok.Extras.PQ = []byte{1, 2, 3}
	pq := tok.String()
	if _, err := s.SendMessage(ch, "pq "+pq, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FileReadTicket(ch, pq); err == nil || !strings.Contains(err.Error(), "newer Concord") {
		t.Fatalf("FileReadTicket: %v", err)
	}
	if err := s.DownloadLargeFile(ch, pq); err == nil || !strings.Contains(err.Error(), "newer Concord") {
		t.Fatalf("DownloadLargeFile: %v", err)
	}
}

// ---- S5 ----

// G1 S5: a sent file is not evicted to make room for another.
func TestSentFileNotEvicted(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ch := ownChannel(t, s)
	if err := s.SetLargeFileCeiling(3 * filecrypt.SealedChunkSize); err != nil {
		t.Fatal(err)
	}
	// No room past the ceiling beside the reserve: a sent file is what
	// stands in the way, and it stays.
	diskOf(t, askedReserve)
	_, a := sendLarge(t, s, ch, randomBytes(42, 2*filecrypt.ChunkSize), "text/plain", "a", "clean")
	if _, err := sendLargeErr(s, ch, randomBytes(43, 2*filecrypt.ChunkSize), "text/plain", "b", "clean"); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("room made by evicting a sent file: %v", err)
	}
	if _, ok, _ := s.store.LargeFile(fileIDOf(a)); !ok {
		t.Fatal("the sent file went")
	}
}

// ---- S6 ----

// G1 S6: two sends of one staged file make one message.
func TestStagedFileSentOnce(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ch := ownChannel(t, s)
	body := randomBytes(44, 2*filecrypt.ChunkSize)
	tk, _ := s.BeginFileIngest(int64(len(body)), "text/plain", "a")
	st, err := s.IngestFile(tk, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.SendStagedFile(ch, st.ID, "clean", "", "", "", ""); err == nil {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 {
		t.Fatalf("%d sends of one staged file", ok.Load())
	}
}

// G1 S6: asking twice for a ticket for the same file in the same channel
// gives the live one, so a page cannot evict the ticket of what it plays.
func TestReadTicketReused(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ch := ownChannel(t, s)
	_, tok := sendLarge(t, s, ch, randomBytes(45, 4096), "text/plain", "a.txt", "clean")
	first, err := s.FileReadTicket(ch, tok.String())
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxTickets+10; i++ {
		if again, _ := s.FileReadTicket(ch, tok.String()); again != first {
			t.Fatal("a second ticket for the same file")
		}
	}
}
