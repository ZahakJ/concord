// Package chunkstore keeps large files (internal/filecrypt) on disk as their
// sealed chunks, never in SQLite and never as plaintext.
//
// A file is three files in the store's directory, named by its file id:
//
//	<id>.ct  the sealed chunks, chunk i at i × SealedChunkSize (sparse while
//	         a transfer is under way)
//	<id>.bm  one bit per chunk, set once that chunk is on disk and verified
//	<id>.mf  the manifest, whose SHA-256 is the id
//
// A chunk is checked against the manifest before it is written, and again
// when it is read back; one that no longer matches is unmarked. The bit is
// written after the chunk, so a process that dies mid-transfer leaves marked
// only chunks that are whole. Ingest seals into staging/<random>.ct, in
// order, and the file takes its name only when sealing has finished; a start
// removes whatever is left in staging.
package chunkstore

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/ZahakJ/concord/internal/filecrypt"
)

var (
	// ErrBadChunk: bytes that are not the chunk the manifest names.
	ErrBadChunk = errors.New("chunkstore: chunk does not match the manifest")
	// ErrMissing: a chunk not (yet) on this device.
	ErrMissing = errors.New("chunkstore: chunk not held")
	// ErrNotFound: no such file here.
	ErrNotFound = errors.New("chunkstore: file not held")
	errBadID    = errors.New("chunkstore: malformed file id")
)

var idRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// IDString is a file id as the store and the tokens spell it.
func IDString(id filecrypt.ID) string { return hex.EncodeToString(id[:]) }

// Store is a directory of large files.
type Store struct {
	dir string
}

// Open opens (creating) the store in dir and clears its staging area: no
// ingest survives a restart.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "staging"), 0o700); err != nil {
		return nil, err
	}
	es, err := os.ReadDir(filepath.Join(dir, "staging"))
	if err != nil {
		return nil, err
	}
	for _, e := range es {
		_ = os.Remove(filepath.Join(dir, "staging", e.Name()))
	}
	return &Store{dir: dir}, nil
}

// Dir is the store's directory.
func (s *Store) Dir() string { return s.dir }

func (s *Store) path(id, ext string) string { return filepath.Join(s.dir, id+ext) }

// File is one large file, open for reading and (while partial) writing.
type File struct {
	id   string
	m    filecrypt.Manifest
	ct   *os.File
	bm   *os.File
	mu   sync.Mutex
	bits []byte
	have int64
}

// Create makes the file the manifest describes, with no chunk yet, or opens
// it if it is already here.
func (s *Store) Create(m filecrypt.Manifest) (*File, error) {
	id := IDString(m.ID())
	if f, err := s.OpenFile(id); err == nil {
		return f, nil
	}
	_ = s.Remove(id) // a part-made file from an earlier try
	ct, err := os.OpenFile(s.path(id, ".ct"), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	if err := ct.Truncate(m.Chunks() * filecrypt.SealedChunkSize); err != nil {
		ct.Close()
		return nil, err
	}
	ct.Close()
	if err := os.WriteFile(s.path(id, ".bm"), make([]byte, bitmapLen(m.Chunks())), 0o600); err != nil {
		return nil, err
	}
	// The manifest last: a file without one is not a file (OpenFile).
	if err := writeAtomic(s.path(id, ".mf"), m.Marshal()); err != nil {
		return nil, err
	}
	return s.OpenFile(id)
}

func bitmapLen(n int64) int64 { return (n + 7) / 8 }

func writeAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// OpenFile opens a file held here.
func (s *Store) OpenFile(id string) (*File, error) {
	if !idRe.MatchString(id) {
		return nil, errBadID
	}
	raw, err := os.ReadFile(s.path(id, ".mf"))
	if err != nil {
		return nil, ErrNotFound
	}
	m, err := filecrypt.ParseManifest(raw)
	if err != nil || IDString(m.ID()) != id {
		return nil, fmt.Errorf("chunkstore: manifest of %s does not match its id", id[:12])
	}
	ct, err := os.OpenFile(s.path(id, ".ct"), os.O_RDWR, 0)
	if err != nil {
		return nil, ErrNotFound
	}
	if st, err := ct.Stat(); err != nil || st.Size() != m.Chunks()*filecrypt.SealedChunkSize {
		ct.Close()
		return nil, fmt.Errorf("chunkstore: %s has the wrong length", id[:12])
	}
	bm, err := os.OpenFile(s.path(id, ".bm"), os.O_RDWR, 0)
	if err != nil {
		ct.Close()
		return nil, ErrNotFound
	}
	bits := make([]byte, bitmapLen(m.Chunks()))
	if _, err := io.ReadFull(bm, bits); err != nil {
		ct.Close()
		bm.Close()
		return nil, fmt.Errorf("chunkstore: %s bitmap: %w", id[:12], err)
	}
	f := &File{id: id, m: m, ct: ct, bm: bm, bits: bits}
	// Bits past the last chunk mean nothing; count only real ones.
	for i := int64(0); i < m.Chunks(); i++ {
		if f.bit(i) {
			f.have++
		}
	}
	return f, nil
}

// Remove takes a file off disk. The manifest goes first, so a removal cut
// short leaves nothing that opens.
func (s *Store) Remove(id string) error {
	if !idRe.MatchString(id) {
		return errBadID
	}
	var first error
	for _, ext := range []string{".mf", ".ct", ".bm", ".mf.tmp"} {
		if err := os.Remove(s.path(id, ext)); err != nil && !os.IsNotExist(err) && first == nil {
			first = err
		}
	}
	return first
}

// Sweep removes every file keep does not want, and anything in the
// directory that is not part of a file. It returns how many files went.
func (s *Store) Sweep(keep func(id string) bool) int {
	es, err := os.ReadDir(s.dir)
	if err != nil {
		return 0
	}
	ids := map[string]bool{}
	for _, e := range es {
		name := e.Name()
		if e.IsDir() {
			continue
		}
		id, ext, _ := strings.Cut(name, ".")
		if !idRe.MatchString(id) || (ext != "ct" && ext != "bm" && ext != "mf") {
			_ = os.Remove(filepath.Join(s.dir, name))
			continue
		}
		ids[id] = true
	}
	n := 0
	for id := range ids {
		if !keep(id) {
			if s.Remove(id) == nil {
				n++
			}
		}
	}
	return n
}

// ID is the file's id.
func (f *File) ID() string { return f.id }

// Manifest is the file's manifest.
func (f *File) Manifest() filecrypt.Manifest { return f.m }

func (f *File) bit(i int64) bool { return f.bits[i/8]&(1<<(i%8)) != 0 }

// Have reports whether chunk i is held and verified.
func (f *File) Have(i int64) bool {
	if i < 0 || i >= f.m.Chunks() {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bit(i)
}

// HaveCount is how many chunks are held.
func (f *File) HaveCount() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.have
}

// Complete reports every chunk held.
func (f *File) Complete() bool { return f.HaveCount() == f.m.Chunks() }

// Bitmap is a copy of the held-chunk bits.
func (f *File) Bitmap() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]byte(nil), f.bits...)
}

// Missing lists the chunks not held, in order.
func (f *File) Missing() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []int64
	for i := int64(0); i < f.m.Chunks(); i++ {
		if !f.bit(i) {
			out = append(out, i)
		}
	}
	return out
}

// WriteChunk checks sealed against the manifest and, if it is chunk i,
// writes it and marks it. A chunk already held is left as it is.
func (f *File) WriteChunk(i int64, sealed []byte) error {
	if !f.m.Check(i, sealed) {
		return ErrBadChunk
	}
	if f.Have(i) {
		return nil
	}
	if _, err := f.ct.WriteAt(sealed, i*filecrypt.SealedChunkSize); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.bit(i) {
		return nil
	}
	f.bits[i/8] |= 1 << (i % 8)
	f.have++
	_, err := f.bm.WriteAt(f.bits[i/8:i/8+1], i/8)
	return err
}

// ReadChunk reads chunk i into buf (grown to SealedChunkSize if short) and
// checks it. A chunk whose bytes no longer match is unmarked.
func (f *File) ReadChunk(i int64, buf []byte) ([]byte, error) {
	if !f.Have(i) {
		return nil, ErrMissing
	}
	if cap(buf) < filecrypt.SealedChunkSize {
		buf = make([]byte, filecrypt.SealedChunkSize)
	}
	buf = buf[:filecrypt.SealedChunkSize]
	if _, err := f.ct.ReadAt(buf, i*filecrypt.SealedChunkSize); err != nil {
		return nil, err
	}
	if sha256.Sum256(buf) != f.m.Hashes[i] {
		f.unmark(i)
		return nil, ErrBadChunk
	}
	return buf, nil
}

func (f *File) unmark(i int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.bit(i) {
		return
	}
	f.bits[i/8] &^= 1 << (i % 8)
	f.have--
	_, _ = f.bm.WriteAt(f.bits[i/8:i/8+1], i/8)
}

// Sync flushes the file's chunks and bitmap to disk.
func (f *File) Sync() error {
	if err := f.ct.Sync(); err != nil {
		return err
	}
	return f.bm.Sync()
}

// Close closes the file.
func (f *File) Close() error {
	e1 := f.ct.Close()
	e2 := f.bm.Close()
	return errors.Join(e1, e2)
}

// Staging is a file being sealed, chunk by chunk in order, before its id is
// known.
type Staging struct {
	s    *Store
	path string
	f    *os.File
	next int64
}

// NewStaging starts a staging file.
func (s *Store) NewStaging() (*Staging, error) {
	var r [16]byte
	if _, err := rand.Read(r[:]); err != nil {
		return nil, err
	}
	p := filepath.Join(s.dir, "staging", hex.EncodeToString(r[:])+".ct")
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	return &Staging{s: s, path: p, f: f}, nil
}

// Append writes chunk i, which must be the next one.
func (sg *Staging) Append(i int64, sealed []byte) error {
	if i != sg.next || len(sealed) != filecrypt.SealedChunkSize {
		return fmt.Errorf("chunkstore: staging wants chunk %d, got %d", sg.next, i)
	}
	if _, err := sg.f.Write(sealed); err != nil {
		return err
	}
	sg.next++
	return nil
}

// Commit makes the staged chunks the file m describes, every chunk held.
func (sg *Staging) Commit(m filecrypt.Manifest) (*File, error) {
	defer sg.Abandon()
	if sg.next != m.Chunks() {
		return nil, fmt.Errorf("chunkstore: staged %d chunks, manifest has %d", sg.next, m.Chunks())
	}
	if err := sg.f.Sync(); err != nil {
		return nil, err
	}
	if err := sg.f.Close(); err != nil {
		return nil, err
	}
	sg.f = nil
	s := sg.s
	id := IDString(m.ID())
	if f, err := s.OpenFile(id); err == nil && f.Complete() {
		return f, nil // already held (the same sealed file twice cannot happen with fresh keys, but be exact)
	} else if err == nil {
		f.Close()
	}
	_ = os.Remove(s.path(id, ".mf"))
	if err := os.Rename(sg.path, s.path(id, ".ct")); err != nil {
		return nil, err
	}
	bits := make([]byte, bitmapLen(m.Chunks()))
	for i := int64(0); i < m.Chunks(); i++ {
		bits[i/8] |= 1 << (i % 8)
	}
	if err := os.WriteFile(s.path(id, ".bm"), bits, 0o600); err != nil {
		return nil, err
	}
	if err := writeAtomic(s.path(id, ".mf"), m.Marshal()); err != nil {
		return nil, err
	}
	return s.OpenFile(id)
}

// Abandon removes the staging file. Safe after Commit.
func (sg *Staging) Abandon() {
	if sg.f != nil {
		sg.f.Close()
		sg.f = nil
	}
	_ = os.Remove(sg.path)
}

// Fetch is asked for a chunk a reader needs and the file lacks; it returns
// once the chunk is held, or with the reason it will not be.
type Fetch func(i int64) error

// PlainReader reads a file's plaintext at any offset, opening chunks as it
// goes. It keeps the last chunk it opened.
type PlainReader struct {
	f     *File
	keys  *filecrypt.Keys
	size  int64
	fetch Fetch

	mu     sync.Mutex
	cached int64
	plain  []byte
	sealed []byte
}

// PlainReader returns a reader of the plaintext under keys (the file's size
// is the token's). fetch may be nil: a missing chunk is then an error.
func (f *File) PlainReader(keys *filecrypt.Keys, size int64, fetch Fetch) *PlainReader {
	return &PlainReader{f: f, keys: keys, size: size, fetch: fetch, cached: -1}
}

// Size is the plaintext size.
func (r *PlainReader) Size() int64 { return r.size }

func (r *PlainReader) chunk(i int64) ([]byte, error) {
	if i == r.cached {
		return r.plain, nil
	}
	if !r.f.Have(i) {
		if r.fetch == nil {
			return nil, ErrMissing
		}
		if err := r.fetch(i); err != nil {
			return nil, err
		}
	}
	sealed, err := r.f.ReadChunk(i, r.sealed)
	if err != nil {
		return nil, err
	}
	r.sealed = sealed
	plain, err := r.keys.OpenChunk(r.plain[:0], r.size, i, sealed)
	if err != nil {
		r.cached = -1
		return nil, err
	}
	r.plain, r.cached = plain, i
	return plain, nil
}

// ReadAt reads plaintext at off.
func (r *PlainReader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("chunkstore: negative offset")
	}
	if off >= r.size {
		return 0, io.EOF
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for n < len(p) && off < r.size {
		i := off / filecrypt.ChunkSize
		c, err := r.chunk(i)
		if err != nil {
			return n, err
		}
		k := copy(p[n:], c[off-i*filecrypt.ChunkSize:])
		n += k
		off += int64(k)
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}
