package chunkstore

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/ZahakJ/concord/internal/filecrypt"
)

type sealed struct {
	key    filecrypt.Key
	plain  []byte
	chunks [][]byte
	m      filecrypt.Manifest
}

func seal(t testing.TB, size int64) sealed {
	t.Helper()
	r := rand.New(rand.NewPCG(uint64(size), 9))
	plain := make([]byte, size)
	for i := range plain {
		plain[i] = byte(r.Uint32())
	}
	k, _ := filecrypt.NewKey()
	var chunks [][]byte
	s, _ := filecrypt.NewSealer(k, size, func(_ int64, c []byte) error {
		chunks = append(chunks, bytes.Clone(c))
		return nil
	})
	s.Write(plain)
	m, _, err := s.Close()
	if err != nil {
		t.Fatal(err)
	}
	return sealed{k, plain, chunks, m}
}

func hexID(m filecrypt.Manifest) string { return IDString(m.ID()) }

// A received file: chunks arrive in any order, each checked against the
// manifest before it is written; one that does not match is refused and
// nothing of it lands.
func TestReceiveChunksInAnyOrder(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := seal(t, 3*filecrypt.ChunkSize+5)
	fl, err := st.Create(f.m)
	if err != nil {
		t.Fatal(err)
	}
	defer fl.Close()
	if fl.Complete() || len(fl.Missing()) != 4 {
		t.Fatalf("fresh file: complete %v missing %v", fl.Complete(), fl.Missing())
	}
	if err := fl.WriteChunk(1, f.chunks[2]); !errors.Is(err, ErrBadChunk) {
		t.Fatalf("a chunk at the wrong index: %v", err)
	}
	if fl.Have(1) {
		t.Fatal("a refused chunk was marked")
	}
	for _, i := range []int{3, 0, 2, 1} {
		if err := fl.WriteChunk(int64(i), f.chunks[i]); err != nil {
			t.Fatal(err)
		}
	}
	if !fl.Complete() || len(fl.Missing()) != 0 || fl.HaveCount() != 4 {
		t.Fatal("not complete after every chunk")
	}
	buf := make([]byte, filecrypt.SealedChunkSize)
	for i, want := range f.chunks {
		got, err := fl.ReadChunk(int64(i), buf)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("read chunk %d: %v", i, err)
		}
	}
}

// A process that dies mid-transfer (the file is never closed) leaves the
// chunks it verified marked, and only those: reopening finds them, and a
// chunk whose bytes on disk no longer match is unmarked when read.
func TestCrashMidReceiveKeepsVerifiedChunks(t *testing.T) {
	dir := t.TempDir()
	st, _ := Open(dir)
	f := seal(t, 4*filecrypt.ChunkSize)
	fl, _ := st.Create(f.m)
	fl.WriteChunk(0, f.chunks[0])
	fl.WriteChunk(2, f.chunks[2])
	// No Close: as if the process were killed. A second store on the same
	// directory (the next start) sees what the first left.
	st2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	fl2, err := st2.OpenFile(hexID(f.m))
	if err != nil {
		t.Fatal(err)
	}
	defer fl2.Close()
	if !fl2.Have(0) || fl2.Have(1) || !fl2.Have(2) || fl2.Have(3) {
		t.Fatalf("after a crash: have %v", fl2.Missing())
	}
	// Corrupt chunk 2 on disk behind the store's back.
	// Flip the byte rather than overwrite it: a fixed value is already there
	// one time in 256, and then nothing is corrupted.
	raw, _ := os.OpenFile(filepath.Join(dir, hexID(f.m)+".ct"), os.O_RDWR, 0)
	b := make([]byte, 1)
	raw.ReadAt(b, 2*filecrypt.SealedChunkSize+7)
	raw.WriteAt([]byte{b[0] ^ 0xff}, 2*filecrypt.SealedChunkSize+7)
	raw.Close()
	if _, err := fl2.ReadChunk(2, nil); !errors.Is(err, ErrBadChunk) {
		t.Fatalf("a corrupted chunk read back: %v", err)
	}
	if fl2.Have(2) {
		t.Fatal("a corrupted chunk stayed marked")
	}
	fl.Close()
}

// Ingest: chunks are appended in order to a staging file, which becomes the
// file when sealing finishes. A crash mid-ingest leaves a staging file that
// the next start removes; an abandoned one is removed at once.
func TestStagingCommitAndCrash(t *testing.T) {
	dir := t.TempDir()
	st, _ := Open(dir)
	f := seal(t, 2*filecrypt.ChunkSize+1)
	sg, err := st.NewStaging()
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range f.chunks {
		if err := sg.Append(int64(i), c); err != nil {
			t.Fatal(err)
		}
	}
	if err := sg.Append(5, f.chunks[0]); err == nil {
		t.Fatal("an out-of-order append was taken")
	}
	fl, err := sg.Commit(f.m)
	if err != nil {
		t.Fatal(err)
	}
	if !fl.Complete() {
		t.Fatal("a committed file is not complete")
	}
	fl.Close()
	if got, _ := st.OpenFile(hexID(f.m)); got == nil || !got.Complete() {
		t.Fatal("committed file does not reopen complete")
	} else {
		got.Close()
	}

	half, _ := st.NewStaging()
	half.Append(0, f.chunks[0])
	// Crash: never committed or abandoned.
	dead, _ := st.NewStaging()
	dead.Append(0, f.chunks[0])
	dead.Abandon()
	if n := stagingCount(t, dir); n != 1 {
		t.Fatalf("%d staging files after an abandon, want 1", n)
	}
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
	if n := stagingCount(t, dir); n != 0 {
		t.Fatalf("%d staging files after a restart, want 0", n)
	}
}

func stagingCount(t *testing.T, dir string) int {
	t.Helper()
	es, err := os.ReadDir(filepath.Join(dir, "staging"))
	if err != nil {
		t.Fatal(err)
	}
	return len(es)
}

// Remove takes every piece of a file off disk; Sweep removes the files the
// caller no longer keeps.
func TestRemoveAndSweep(t *testing.T) {
	dir := t.TempDir()
	st, _ := Open(dir)
	a, b := seal(t, 10), seal(t, 20)
	for _, f := range []sealed{a, b} {
		fl, err := st.Create(f.m)
		if err != nil {
			t.Fatal(err)
		}
		fl.WriteChunk(0, f.chunks[0])
		fl.Close()
	}
	if err := st.Remove(hexID(a.m)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.OpenFile(hexID(a.m)); err == nil {
		t.Fatal("a removed file opened")
	}
	if n := st.Sweep(func(string) bool { return false }); n != 1 {
		t.Fatalf("Sweep removed %d, want 1", n)
	}
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		if !e.IsDir() {
			t.Fatalf("left on disk: %s", e.Name())
		}
	}
	if err := st.Remove("../../etc/passwd"); err == nil {
		t.Fatal("a path was taken as an id")
	}
	if _, err := st.OpenFile("x"); err == nil {
		t.Fatal("a malformed id opened")
	}
}

// The plaintext reader answers any range, chunk edges included, from the
// chunks held; a range over a missing chunk asks the fetcher and waits.
func TestPlainReaderRanges(t *testing.T) {
	st, _ := Open(t.TempDir())
	size := int64(3*filecrypt.ChunkSize + 1000)
	f := seal(t, size)
	fl, _ := st.Create(f.m)
	defer fl.Close()
	for i, c := range f.chunks {
		if i != 2 {
			fl.WriteChunk(int64(i), c)
		}
	}
	var asked []int64
	pr := fl.PlainReader(f.key.Derive(), f.m.Size, func(i int64) error {
		asked = append(asked, i)
		return fl.WriteChunk(i, f.chunks[i])
	})
	C := int64(filecrypt.ChunkSize)
	edges := [][2]int64{{0, 1}, {C - 1, 2}, {C, C}, {C - 3, C + 6}, {2*C - 1, 2}, {3 * C, 1000}, {size - 1, 1}, {0, size}, {5, 3*C - 5}}
	for _, e := range edges {
		buf := make([]byte, e[1])
		n, err := pr.ReadAt(buf, e[0])
		if err != nil || int64(n) != e[1] || !bytes.Equal(buf, f.plain[e[0]:e[0]+e[1]]) {
			t.Fatalf("ReadAt(%d, %d) = %d, %v", e[0], e[1], n, err)
		}
	}
	if len(asked) != 1 || asked[0] != 2 {
		t.Fatalf("fetcher asked for %v, want only the missing chunk 2", asked)
	}
	// Past the end: io.EOF with what there was.
	buf := make([]byte, 10)
	n, err := pr.ReadAt(buf, size-4)
	if n != 4 || err != io.EOF {
		t.Fatalf("read over the end: %d %v", n, err)
	}
	if _, err := pr.ReadAt(buf, size); err != io.EOF {
		t.Fatalf("read at the end: %v", err)
	}
	// As a ReadSeeker (http.ServeContent's view).
	rs := io.NewSectionReader(pr, 0, size)
	h := sha256.New()
	if _, err := io.Copy(h, rs); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(h.Sum(nil), func() []byte { s := sha256.Sum256(f.plain); return s[:] }()) {
		t.Fatal("whole read differs")
	}
	// A wrong key: nothing opens.
	other, _ := filecrypt.NewKey()
	if _, err := fl.PlainReader(other.Derive(), size, nil).ReadAt(buf, 0); err == nil {
		t.Fatal("read under a wrong key")
	}
}
