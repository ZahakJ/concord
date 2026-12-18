package app

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ZahakJ/concord/internal/filecrypt"
	"github.com/ZahakJ/concord/internal/store"
)

var fileV1TokenRe = regexp.MustCompile(`\[file\]\(concord://file/v1/[^)\s]*\)`)

func pngURL(t *testing.T, w, h int) string {
	t.Helper()
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(noisePNG(t, w, h))
}

func pdfURL(seed uint64, n int) string {
	return "data:application/pdf;base64," + base64.StdEncoding.EncodeToString(append([]byte("%PDF-1.4\n"), randomBytes(seed, n)...))
}

func stageLarge(t *testing.T, s *Service, body []byte, mime, name string) string {
	t.Helper()
	tk, err := s.BeginFileIngest(int64(len(body)), mime, name)
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.IngestFile(tk, strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	return st.ID
}

func prepare(t *testing.T, s *Service, it AttachmentItem) string {
	t.Helper()
	id, err := s.PrepareAttachment(it)
	if err != nil {
		t.Fatalf("PrepareAttachment(%s): %v", it.Kind, err)
	}
	return id
}

func countMessages(t *testing.T, s *Service, ch string) int {
	t.Helper()
	ms, err := s.Messages(ch, 500)
	if err != nil {
		t.Fatal(err)
	}
	return len(ms)
}

// Three attachments of the three kinds (an inline picture, a file sent in one
// piece, a large file) and a caption go out as ONE message: the tokens in the
// order given, one per line, the large file's old-peer line after its token,
// and the caption last. A retry under the same send id is that message.
func TestAlbumIsOneMessage(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startServiceDir(t, ctx, t.TempDir())
	ch := ownChannel(t, s)
	before := countMessages(t, s, ch)

	pic := prepare(t, s, AttachmentItem{Kind: "image", DataURL: pngURL(t, 40, 30), W: 40, H: 30})
	doc := prepare(t, s, AttachmentItem{Kind: "file", DataURL: pdfURL(1, 4000), Filename: "notes.pdf"})
	big := stageLarge(t, s, randomBytes(2, 300_000), "application/octet-stream", "big.bin")
	parts := []AlbumPart{{Prepared: pic}, {Prepared: doc}, {Staged: big, Mode: "clean"}}

	m, err := s.SendAlbum(ch, parts, "three things", "", "", "album-1")
	if err != nil {
		t.Fatalf("SendAlbum: %v", err)
	}
	lines := strings.Split(m.Content, "\n")
	if len(lines) != 5 {
		t.Fatalf("body has %d lines, want 5:\n%s", len(lines), m.Content)
	}
	if !imageTokenRe.MatchString(lines[0]) || !strings.HasPrefix(lines[0], "![image](concord://attach/") {
		t.Fatalf("line 1 is not the picture: %q", lines[0])
	}
	// The picture's size rides in its token, so a receiver lays the album out
	// before it has fetched a byte of it.
	if !strings.Contains(lines[0], "/40x30)") && !strings.Contains(lines[0], "/40x30/") {
		t.Fatalf("the picture's token does not carry its size: %q", lines[0])
	}
	if !fileV1TokenRe.MatchString(lines[1]) || !strings.Contains(lines[1], b64url.EncodeToString([]byte("notes.pdf"))) {
		t.Fatalf("line 2 is not the file: %q", lines[1])
	}
	tok, err := filecrypt.ParseToken(lines[2])
	if err != nil || tok.Name != "big.bin" {
		t.Fatalf("line 3 is not the large file: %q (%v)", lines[2], err)
	}
	if lines[3] != LargeFileFallbackLine || lines[4] != "three things" {
		t.Fatalf("fallback line and caption: %q, %q", lines[3], lines[4])
	}
	if got := len(store.BlobIDsIn(m.Content)); got != 3 {
		t.Fatalf("the body names %d blobs, want 3 (each is kept and served by its message)", got)
	}
	if n := countMessages(t, s, ch) - before; n != 1 {
		t.Fatalf("%d messages sent, want 1", n)
	}

	again, err := s.SendAlbum(ch, parts, "three things", "", "", "album-1")
	if err != nil || again.ID != m.ID {
		t.Fatalf("a retry under the same send id: %v, id %q want %q", err, again.ID, m.ID)
	}
	if n := countMessages(t, s, ch) - before; n != 1 {
		t.Fatalf("the retry sent another message: %d", n)
	}
	// Sent parts are used up: a new album cannot name them again.
	_, err = s.SendAlbum(ch, parts, "", "", "", "album-2")
	if !errors.Is(err, errPreparedGone) || !strings.Contains(err.Error(), AlbumPartMarker+"1)") {
		t.Fatalf("a used part: %v", err)
	}
	// The picture opens from its token, as any picture does.
	blob := AttachBlobID(m.Content)
	if blob == "" {
		t.Fatal("no picture blob id in the album")
	}
	if _, ok, err := s.store.GetAttachment(blob); err != nil || !ok {
		t.Fatalf("the picture's blob is not stored: %v", err)
	}
}

// A part that cannot go fails the album before anything is sent, names the
// part, and leaves the others prepared, so the album can go once the part is
// fixed.
func TestAlbumRefusesBeforeSending(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startServiceDir(t, ctx, t.TempDir())
	ch := ownChannel(t, s)
	before := countMessages(t, s, ch)

	// A container nothing here cleans: held at its own step, with the marker
	// the page reads, and prepared as it is when the person says so.
	mkv := "data:video/x-matroska;base64," + base64.StdEncoding.EncodeToString(append([]byte("\x1a\x45\xdf\xa3"), randomBytes(3, 2000)...))
	if _, err := s.PrepareAttachment(AttachmentItem{Kind: "file", DataURL: mkv, Filename: "a.mkv"}); err == nil || !strings.Contains(err.Error(), MediaAsIsMarker) {
		t.Fatalf("a held file was prepared: %v", err)
	}
	vid := prepare(t, s, AttachmentItem{Kind: "file", DataURL: mkv, Filename: "a.mkv", Mode: "asis"})
	pic := prepare(t, s, AttachmentItem{Kind: "image", DataURL: pngURL(t, 8, 8), W: 8, H: 8, Spoiler: true})

	// A large held file in "clean" mode: refused, and it is part 3.
	held := stageLarge(t, s, append([]byte("\x1a\x45\xdf\xa3"), randomBytes(4, 5000)...), "video/x-matroska", "b.mkv")
	parts := []AlbumPart{{Prepared: pic}, {Prepared: vid}, {Staged: held, Mode: "clean"}}
	_, err := s.SendAlbum(ch, parts, "caption", "", "", "album-held")
	if err == nil || !strings.Contains(err.Error(), MediaAsIsMarker) || !strings.Contains(err.Error(), AlbumPartMarker+"3)") {
		t.Fatalf("a held large file: %v", err)
	}
	if n := countMessages(t, s, ch) - before; n != 0 {
		t.Fatalf("%d messages went out for a refused album", n)
	}
	parts[2].Mode = "asis"
	m, err := s.SendAlbum(ch, parts, "caption", "", "", "album-held")
	if err != nil {
		t.Fatalf("the album once the file may go as it is: %v", err)
	}
	if !strings.Contains(m.Content, "concord://attach/v2/") || !strings.HasSuffix(m.Content, "\ncaption") {
		t.Fatalf("album body: %q", m.Content)
	}
	if n := countMessages(t, s, ch) - before; n != 1 {
		t.Fatalf("%d messages sent, want 1", n)
	}
}

// The request's shape is checked before anything else.
func TestAlbumBounds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startServiceDir(t, ctx, t.TempDir())
	ch := ownChannel(t, s)
	if _, err := s.SendAlbum(ch, nil, "x", "", "", ""); err == nil {
		t.Fatal("an empty album was sent")
	}
	many := make([]AlbumPart, maxAlbumParts+1)
	for i := range many {
		many[i] = AlbumPart{Prepared: fmt.Sprint(i)}
	}
	if _, err := s.SendAlbum(ch, many, "", "", "", ""); err == nil {
		t.Fatal("an album over the bound was sent")
	}
	pic := prepare(t, s, AttachmentItem{Kind: "image", DataURL: pngURL(t, 4, 4)})
	for _, bad := range [][]AlbumPart{
		{{Prepared: pic, Staged: "x"}},
		{{}},
		{{Prepared: pic}, {Prepared: pic}},
		{{Prepared: "never-prepared"}},
	} {
		if _, err := s.SendAlbum(ch, bad, "", "", "", ""); err == nil || !strings.Contains(err.Error(), AlbumPartMarker) {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
	if _, err := s.PrepareAttachment(AttachmentItem{Kind: "sticker", DataURL: "data:x/y;base64,AA=="}); err == nil {
		t.Fatal("an unknown kind was prepared")
	}
	if _, err := s.PrepareAttachment(AttachmentItem{Kind: "file", DataURL: pdfURL(5, 10), Mode: "sideways"}); err == nil {
		t.Fatal("an unknown mode was accepted")
	}
	// Discarded is gone.
	s.DiscardPreparedAttachment(pic)
	if _, err := s.SendAlbum(ch, []AlbumPart{{Prepared: pic}}, "", "", "", ""); !errors.Is(err, errPreparedGone) {
		t.Fatalf("a discarded part: %v", err)
	}
}

// The prepared table is bounded: past maxPrepared the oldest goes.
func TestPreparedIsBounded(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startServiceDir(t, ctx, t.TempDir())
	url := pngURL(t, 4, 4)
	first := prepare(t, s, AttachmentItem{Kind: "image", DataURL: url})
	for range maxPrepared {
		prepare(t, s, AttachmentItem{Kind: "image", DataURL: url})
	}
	s.album.mu.Lock()
	n := len(s.album.prepared)
	_, kept := s.album.prepared[first]
	s.album.mu.Unlock()
	if n != maxPrepared || kept {
		t.Fatalf("%d prepared (want %d), oldest kept: %v", n, maxPrepared, kept)
	}
}

// The cap is what one body can keep: every blob of a full album (two per
// part at most) and the caption's allowance are indexed with the message.
// The page mirrors it (frontend lib/album.js ALBUM_MAX).
func TestAlbumCapFitsTheBlobIndex(t *testing.T) {
	if 2*maxAlbumParts+albumCaptionRefs > store.BlobRefsPerBody {
		t.Fatalf("%d parts of two blobs and %d for the caption exceed the %d a body keeps", maxAlbumParts, albumCaptionRefs, store.BlobRefsPerBody)
	}
	js, err := os.ReadFile(filepath.Join("..", "..", "frontend", "src", "lib", "album.js"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), fmt.Sprintf("export const ALBUM_MAX = %d;", maxAlbumParts)) {
		t.Fatalf("frontend lib/album.js ALBUM_MAX is not %d", maxAlbumParts)
	}

	// A full album of pictures with their previews: every blob is indexed.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startServiceDir(t, ctx, t.TempDir())
	ch := ownChannel(t, s)
	var parts []AlbumPart
	for range maxAlbumParts {
		parts = append(parts, AlbumPart{Prepared: prepare(t, s, AttachmentItem{Kind: "image", DataURL: pngURL(t, 6, 4), W: 6, H: 4})})
	}
	m, err := s.SendAlbum(ch, parts, "thirty", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := len(store.BlobIDsIn(m.Content)); got != maxAlbumParts {
		t.Fatalf("%d of %d blobs indexed", got, maxAlbumParts)
	}
}
