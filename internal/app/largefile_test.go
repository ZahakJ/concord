package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/bmffmeta"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/filecrypt"
	"github.com/ZahakJ/concord/internal/store"
)

// smallLargeFiles lets the large-file path take files of any size, so the
// tests need not move 25 MiB to reach it.
func smallLargeFiles(t *testing.T) {
	t.Helper()
	old := largeFileMin
	largeFileMin = 1
	t.Cleanup(func() { largeFileMin = old })
}

func randomBytes(seed uint64, n int) []byte {
	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b
}

// startServiceDir starts a service on dir, so a test can start it again.
func startServiceDir(t *testing.T, ctx context.Context, dir string) *Service {
	t.Helper()
	svc, err := Start(ctx, Config{DataDir: dir, Passphrase: "test-pass", DisableMDNS: true})
	if err != nil {
		t.Fatalf("Start service: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

// ownChannel is a channel in a guild of one, enough to send into.
func ownChannel(t *testing.T, s *Service) string {
	t.Helper()
	g, err := s.CreateGuild("files")
	if err != nil {
		t.Fatal(err)
	}
	return g.Channels[0].ID
}

// sendLarge ingests body as the page would and sends it, returning the
// message and its parsed token.
func sendLarge(t *testing.T, s *Service, ch string, body []byte, mime, name, mode string) (domain.Message, filecrypt.Token) {
	t.Helper()
	m, err := sendLargeErr(s, ch, body, mime, name, mode)
	if err != nil {
		t.Fatalf("send large file: %v", err)
	}
	return m, tokenOf(t, m.Content)
}

func sendLargeErr(s *Service, ch string, body []byte, mime, name, mode string) (domain.Message, error) {
	tk, err := s.BeginFileIngest(int64(len(body)), mime, name)
	if err != nil {
		return domain.Message{}, err
	}
	st, err := s.IngestFile(tk, bytes.NewReader(body))
	if err != nil {
		return domain.Message{}, err
	}
	return s.SendStagedFile(ch, st.ID, mode, "", "", "", "")
}

func tokenOf(t *testing.T, body string) filecrypt.Token {
	t.Helper()
	loc := filecrypt.TokenRe.FindString(body)
	tk, err := filecrypt.ParseToken(loc)
	if err != nil {
		t.Fatalf("no v2 token in %q: %v", body, err)
	}
	return tk
}

// get asks the read endpoint for path with an optional Range header.
func get(t *testing.T, s *Service, url, rng string) *http.Response {
	t.Helper()
	req := httptest.NewRequest("GET", url, nil)
	if rng != "" {
		req.Header.Set("Range", rng)
	}
	rec := httptest.NewRecorder()
	s.ServeFileRead(rec, req)
	return rec.Result()
}

func readTicketURL(t *testing.T, s *Service, ch string, tok filecrypt.Token) string {
	t.Helper()
	tk, err := s.FileReadTicket(ch, tok.String())
	if err != nil {
		t.Fatalf("FileReadTicket: %v", err)
	}
	return "/files/read?t=" + tk
}

// A large file goes from the page's body to a sent v2 token, and the read
// endpoint answers any byte range of it, chunk edges included.
func TestLargeFileSendAndRangeRead(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ch := ownChannel(t, s)
	size := 3*filecrypt.ChunkSize + filecrypt.ChunkSize/2
	body := randomBytes(1, size)
	m, tok := sendLarge(t, s, ch, body, "application/x-thing", "data.bin", "clean")
	if tok.Size != int64(size) || tok.PlainHash != sha256.Sum256(body) || tok.Name != "data.bin" {
		t.Fatalf("token %+v", tok)
	}
	if !strings.Contains(m.Content, "[file](concord://file/v2/") {
		t.Fatalf("message %q", m.Content)
	}
	url := readTicketURL(t, s, ch, tok)
	res := get(t, s, url, "")
	got, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || !bytes.Equal(got, body) {
		t.Fatalf("full read: %d, %d bytes", res.StatusCode, len(got))
	}
	// Not a type a page may render: served as a download, never sniffed.
	if res.Header.Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment") ||
		res.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("headers %v", res.Header)
	}
	C := filecrypt.ChunkSize
	for _, r := range [][2]int{{0, 0}, {C - 1, C}, {C, C}, {C - 5, 2*C + 5}, {3 * C, size - 1}, {size - 1, size - 1}} {
		res := get(t, s, url, fmt.Sprintf("bytes=%d-%d", r[0], r[1]))
		part, _ := io.ReadAll(res.Body)
		if res.StatusCode != 206 || !bytes.Equal(part, body[r[0]:r[1]+1]) {
			t.Fatalf("range %v: %d, %d bytes", r, res.StatusCode, len(part))
		}
	}
	if res := get(t, s, url, fmt.Sprintf("bytes=%d-", size)); res.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("range past the end: %d", res.StatusCode)
	}
	// A playable type is served inline under its own type.
	_, vtok := sendLarge(t, s, ch, randomBytes(2, 5000), "video/webm", "clip.webm", "asis")
	res = get(t, s, readTicketURL(t, s, ch, vtok), "bytes=0-9")
	if res.Header.Get("Content-Type") != "video/webm" || strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("video headers %v", res.Header)
	}
	// Images that can carry script are never inline.
	_, stok := sendLarge(t, s, ch, []byte("<svg xmlns='http://www.w3.org/2000/svg'><script>alert(1)</script></svg>"), "image/svg+xml", "x.svg", "clean")
	res = get(t, s, readTicketURL(t, s, ch, stok), "")
	if res.Header.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("svg served as %q", res.Header.Get("Content-Type"))
	}
}

// Tickets: an ingest ticket is spent by one body; a wrong or expired ticket,
// or one of the other kind, gets the same refusal; a body longer or shorter
// than declared stages nothing; a read ticket is only minted for a token in
// a held message of that channel.
func TestFileTicketsRefuse(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ch := ownChannel(t, s)
	body := randomBytes(3, 4096)

	tk, err := s.BeginFileIngest(int64(len(body)), "text/plain", "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestFile(tk, bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestFile(tk, bytes.NewReader(body)); !errors.Is(err, errBadTicket) {
		t.Fatalf("a spent ticket: %v", err)
	}
	if _, err := s.IngestFile("nope", bytes.NewReader(body)); !errors.Is(err, errBadTicket) {
		t.Fatalf("a made-up ticket: %v", err)
	}
	for _, n := range []int{len(body) - 1, len(body) + 1} {
		tk, _ := s.BeginFileIngest(int64(len(body)), "text/plain", "a.txt")
		if _, err := s.IngestFile(tk, bytes.NewReader(randomBytes(4, n))); err == nil {
			t.Fatalf("a body of %d bytes for a declared %d was taken", n, len(body))
		}
	}
	tk, _ = s.BeginFileIngest(int64(len(body)), "text/plain", "a.txt")
	s.files.now = func() time.Time { return time.Now().Add(time.Hour) }
	if _, err := s.IngestFile(tk, bytes.NewReader(body)); !errors.Is(err, errBadTicket) {
		t.Fatalf("an expired ticket: %v", err)
	}
	s.files.now = time.Now
	for _, bad := range []struct {
		size       int64
		mime, name string
	}{{0, "text/plain", "a"}, {MaxDirectFileSize + 1, "text/plain", "a"}, {10, "not a type", "a"}, {10, "text/plain", strings.Repeat("n", filecrypt.MaxNameLen+1)}} {
		if _, err := s.BeginFileIngest(bad.size, bad.mime, bad.name); err == nil {
			t.Errorf("BeginFileIngest(%d, %q, %d-byte name) took it", bad.size, bad.mime, len(bad.name))
		}
	}
	// Read tickets.
	_, tok := sendLarge(t, s, ch, body, "text/plain", "a.txt", "clean")
	if _, err := s.FileReadTicket(ch, tok.String()); err != nil {
		t.Fatal(err)
	}
	other := tok
	other.Key[0] ^= 1
	if _, err := s.FileReadTicket(ch, other.String()); err == nil {
		t.Fatal("a ticket for a token no held message carries")
	}
	if _, err := s.FileReadTicket("no-such-channel", tok.String()); err == nil {
		t.Fatal("a ticket for another channel")
	}
	url := readTicketURL(t, s, ch, tok)
	if res := get(t, s, "/files/read?t=wrong", ""); res.StatusCode != http.StatusNotFound {
		t.Fatalf("wrong read ticket: %d", res.StatusCode)
	}
	itk, _ := s.BeginFileIngest(10, "text/plain", "a")
	if res := get(t, s, "/files/read?t="+itk, ""); res.StatusCode != http.StatusNotFound {
		t.Fatalf("an ingest ticket on the read endpoint: %d", res.StatusCode)
	}
	s.files.now = func() time.Time { return time.Now().Add(readTicketTTL + time.Minute) }
	if res := get(t, s, url, ""); res.StatusCode != http.StatusNotFound {
		t.Fatalf("an expired read ticket: %d", res.StatusCode)
	}
	s.files.now = time.Now
	rec := httptest.NewRecorder()
	s.ServeFileIngest(rec, httptest.NewRequest("POST", url, bytes.NewReader(body)))
	if rec.Code == 200 {
		t.Fatal("a read ticket ingested a body")
	}
}

type failingReader struct {
	r     io.Reader
	after int
	n     int
}

func (f *failingReader) Read(p []byte) (int, error) {
	if f.n >= f.after {
		return 0, errors.New("connection reset")
	}
	if len(p) > f.after-f.n {
		p = p[:f.after-f.n]
	}
	n, err := f.r.Read(p)
	f.n += n
	return n, err
}

// An ingest cut off mid-body leaves nothing; a staged file whose key died
// with the process is swept at the next start.
func TestCrashMidIngest(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	s := startServiceDir(t, ctx, dir)
	body := randomBytes(5, 3*filecrypt.ChunkSize)
	tk, _ := s.BeginFileIngest(int64(len(body)), "text/plain", "a.txt")
	if _, err := s.IngestFile(tk, &failingReader{r: bytes.NewReader(body), after: 2*filecrypt.ChunkSize + 7}); err == nil {
		t.Fatal("a cut-off body was taken")
	}
	if n := largeFilesIn(t, filepath.Join(dir, "files", "staging")); n != 0 {
		t.Fatalf("%d staging files after a cut-off ingest", n)
	}
	if rows, _ := s.store.LargeFiles(); len(rows) != 0 {
		t.Fatalf("rows after a cut-off ingest: %v", rows)
	}
	// Staged, never sent, and the process ends.
	tk, _ = s.BeginFileIngest(int64(len(body)), "text/plain", "a.txt")
	if _, err := s.IngestFile(tk, bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	if n := largeFilesIn(t, filepath.Join(dir, "files")); n != 3 {
		t.Fatalf("%d files for a staged file, want 3", n)
	}
	s.Close()
	s2 := startServiceDir(t, ctx, dir)
	if rows, _ := s2.store.LargeFiles(); len(rows) != 0 {
		t.Fatalf("a staged file survived the restart: %v", rows)
	}
	if n := largeFilesIn(t, filepath.Join(dir, "files")); n != 0 {
		t.Fatalf("%d files on disk after the restart", n)
	}
}

func largeFilesIn(t *testing.T, dir string) int {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range es {
		if !e.IsDir() {
			n++
		}
	}
	return n
}

// A large file goes with its message as a blob does: its chunks leave the
// disk, it is banned, and no ticket reads it.
func TestLargeFileReleaseRemovesChunks(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	s := startServiceDir(t, ctx, dir)
	ch := ownChannel(t, s)
	waitFor(t, 30*time.Second, s.store.BlobRefsComplete, "blob index backfill")
	m, tok := sendLarge(t, s, ch, randomBytes(6, 2*filecrypt.ChunkSize), "text/plain", "a.txt", "clean")
	if n := largeFilesIn(t, filepath.Join(dir, "files")); n != 3 {
		t.Fatalf("%d files for a sent file", n)
	}
	s.releaseBlobs(m.ID)
	if n := largeFilesIn(t, filepath.Join(dir, "files")); n != 0 {
		t.Fatalf("%d files left after the message went", n)
	}
	id := fmt.Sprintf("%x", tok.FileID)
	if !s.store.BlobBanned(id) {
		t.Fatal("not banned")
	}
	if _, err := s.FileReadTicket(ch, tok.String()); err == nil {
		t.Fatal("a released file got a read ticket")
	}
}

// The large-file cleaner is the in-memory one: each file of the bmffmeta
// corpus, sent through ingest and the staged reader, comes out exactly as
// StripBytesWith makes it; what that refuses is held for the choice, and
// sent as it is only when chosen.
func TestLargeFileCleanerMatchesInMemory(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ch := ownChannel(t, s)
	files, _ := filepath.Glob("../bmffmeta/testdata/*.*")
	if len(files) < 8 {
		t.Fatalf("corpus: %d files", len(files))
	}
	readBack := func(tok filecrypt.Token) []byte {
		res := get(t, s, readTicketURL(t, s, ch, tok), "")
		b, _ := io.ReadAll(res.Body)
		return b
	}
	cleaned := 0
	for _, f := range files {
		in, _ := os.ReadFile(f)
		for _, mode := range []string{"clean", "droptext"} {
			want, _, werr := bmffmeta.StripBytesWith(in, bmffmeta.Options{DropText: mode == "droptext"})
			m, err := sendLargeErr(s, ch, in, "video/mp4", filepath.Base(f), mode)
			if werr == nil {
				if err != nil {
					t.Fatalf("%s %s: %v", f, mode, err)
				}
				if got := readBack(tokenOf(t, m.Content)); !bytes.Equal(got, want) {
					t.Fatalf("%s %s: large-file cleaner differs from StripBytesWith", f, mode)
				}
				cleaned++
				continue
			}
			if err == nil || !(strings.Contains(err.Error(), MediaAsIsMarker) || strings.Contains(err.Error(), MediaTextMarker)) {
				t.Fatalf("%s %s: refused in memory (%v), large path said %v", f, mode, werr, err)
			}
		}
	}
	if cleaned < 8 {
		t.Fatalf("only %d corpus files cleaned", cleaned)
	}
	// Held containers and large pictures: the marker, then as it is on request.
	mkv := append([]byte("\x1a\x45\xdf\xa3"), randomBytes(7, 2000)...)
	jpeg := append([]byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00"), randomBytes(8, 2000)...)
	for _, b := range [][]byte{mkv, jpeg} {
		if _, err := sendLargeErr(s, ch, b, "video/x-matroska", "x", "clean"); err == nil || !strings.Contains(err.Error(), MediaAsIsMarker) {
			t.Fatalf("held format: %v", err)
		}
		m, err := sendLargeErr(s, ch, b, "video/x-matroska", "x", "asis")
		if err != nil {
			t.Fatal(err)
		}
		if got := readBack(tokenOf(t, m.Content)); !bytes.Equal(got, b) {
			t.Fatal("an as-is file changed")
		}
	}
}

// The large-file store has its own ceiling: a file that would pass it evicts
// the least recently used complete files, and one larger than the ceiling
// is refused before anything is read.
func TestLargeFileCeiling(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ch := ownChannel(t, s)
	if err := s.SetLargeFileCeiling(3 * filecrypt.SealedChunkSize); err != nil {
		t.Fatal(err)
	}
	_, a := sendLarge(t, s, ch, randomBytes(9, 2<<20), "text/plain", "a", "clean")
	// As if a were a file this device received: only those are evicted
	// (a sent one may be the only copy; TestSentFileNotEvicted).
	r, _, _ := s.store.LargeFile(fmt.Sprintf("%x", a.FileID))
	_ = s.store.DeleteLargeFile(r.ID)
	r.Role = store.LargeFileReceived
	if err := s.store.AddLargeFile(r); err != nil {
		t.Fatal(err)
	}
	_, b := sendLarge(t, s, ch, randomBytes(10, 2<<20), "text/plain", "b", "clean")
	if _, ok, _ := s.store.LargeFile(fmt.Sprintf("%x", a.FileID)); ok {
		t.Fatal("the older file was not evicted")
	}
	if _, ok, _ := s.store.LargeFile(fmt.Sprintf("%x", b.FileID)); !ok {
		t.Fatal("the newer file went")
	}
	// One's own file over the ceiling goes only beside the 2 GiB the device
	// keeps free (TestOwnLargeFilePassesTheCeilingWhenItFits).
	diskOf(t, askedReserve+3*filecrypt.SealedChunkSize)
	if _, err := s.BeginFileIngest(4<<20, "text/plain", "c"); err == nil {
		t.Fatal("a file over the ceiling, and over the free space beside the reserve, was let in")
	}
}

// Ingesting a 2 GiB file holds memory bounded by a few chunks, not by the
// file. Heavy lane only (CONCORD_FILE_HEAVY=1): it writes 2 GiB to disk.
func TestIngest2GiBBoundedMemory(t *testing.T) {
	if os.Getenv("CONCORD_FILE_HEAVY") != "1" {
		t.Skip("set CONCORD_FILE_HEAVY=1 (heavy lane)")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ch := ownChannel(t, s)
	if err := s.SetLargeFileCeiling(3 << 30); err != nil {
		t.Fatal(err)
	}
	const size = 2 << 30
	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	var peak atomic.Uint64
	stop := make(chan struct{})
	go func() {
		var ms runtime.MemStats
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
			runtime.ReadMemStats(&ms)
			if ms.HeapInuse > peak.Load() {
				peak.Store(ms.HeapInuse)
			}
		}
	}()
	start := time.Now()
	tk, err := s.BeginFileIngest(size, "application/octet-stream", "big.bin")
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.IngestFile(tk, io.LimitReader(zeroReader{}, size))
	if err != nil {
		t.Fatal(err)
	}
	ingest := time.Since(start)
	m, err := s.SendStagedFile(ch, st.ID, "clean", "", "", "", "")
	close(stop)
	if err != nil {
		t.Fatal(err)
	}
	grew := int64(peak.Load()) - int64(base.HeapInuse)
	t.Logf("2 GiB ingest in %v (%.0f MB/s); heap in use grew by at most %d MiB", ingest.Round(time.Millisecond),
		float64(size)/ingest.Seconds()/1e6, grew>>20)
	if grew > 48<<20 {
		t.Fatalf("heap grew by %d MiB ingesting 2 GiB", grew>>20)
	}
	if tok := tokenOf(t, m.Content); tok.Size != size {
		t.Fatalf("token size %d", tok.Size)
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}
