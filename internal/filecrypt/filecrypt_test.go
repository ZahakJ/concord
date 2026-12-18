package filecrypt

import (
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// ---- helpers ----

func det(label string, n int) []byte {
	h := sha512.Sum512([]byte("concord file test vector " + label))
	return h[:n]
}

// pattern is the vector's plaintext: byte i is (31*i + 7) mod 251. The
// Python implementation generates the same bytes.
func pattern(n int64) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte((31*int64(i) + 7) % 251)
	}
	return b
}

// sealAll seals plain under k and returns the sealed chunks, the manifest and
// the plaintext hash.
func sealAll(t testing.TB, k Key, plain []byte) ([][]byte, Manifest, [32]byte) {
	t.Helper()
	var chunks [][]byte
	s, err := NewSealer(k, int64(len(plain)), func(i int64, sealed []byte) error {
		if i != int64(len(chunks)) {
			t.Fatalf("chunk %d emitted out of order (have %d)", i, len(chunks))
		}
		chunks = append(chunks, bytes.Clone(sealed))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Uneven writes: the sealer must cut chunks itself.
	rest := plain
	for len(rest) > 0 {
		n := min(len(rest), 1+len(rest)%300007)
		if _, err := s.Write(rest[:n]); err != nil {
			t.Fatal(err)
		}
		rest = rest[n:]
	}
	m, ph, err := s.Close()
	if err != nil {
		t.Fatal(err)
	}
	return chunks, m, ph
}

func vectorKey() Key {
	var k Key
	copy(k[:], det("file key", 32))
	return k
}

const vectorSize = 2*ChunkSize + 12345

type vectorFile struct {
	FileID    string `json:"fileId"`
	PlainHash string `json:"plainHash"`
	ChunkKey  string `json:"chunkKey"`
	ParkID    string `json:"parkId"`
	ReadCap   string `json:"readCap"`
	Manifest  string `json:"manifest"`
	Chunk0    string `json:"chunk0Sha256"`
	Token     string `json:"token"`
}

func vectorToken(id ID, k Key, ph [32]byte) Token {
	return Token{FileID: id, Key: k, Size: vectorSize, PlainHash: ph, Mime: "video/mp4", Name: "holiday.mp4",
		Extras: Extras{DurationMS: 61000, W: 1920, H: 1080}}
}

// ---- fixed vector ----

// The vector is fixed by its seed: the same key and plaintext always give the
// same chunks, manifest and file id (the nonces are counters, not random).
// testdata/vector.json is checked here and recomputed from scratch by
// testdata/vector.py, a second implementation written from the format
// comment with Python's cryptography package.
func TestFixedVector(t *testing.T) {
	k := vectorKey()
	plain := pattern(vectorSize)
	chunks, m, ph := sealAll(t, k, plain)
	if len(chunks) != 3 {
		t.Fatalf("%d chunks, want 3", len(chunks))
	}
	for i, c := range chunks {
		if len(c) != SealedChunkSize {
			t.Fatalf("chunk %d is %d bytes, want %d (the last is padded)", i, len(c), SealedChunkSize)
		}
	}
	keys := k.Derive()
	id := m.ID()
	c0 := sha256.Sum256(chunks[0])
	got := vectorFile{
		FileID:    hex.EncodeToString(id[:]),
		PlainHash: hex.EncodeToString(ph[:]),
		ChunkKey:  hex.EncodeToString(keys.chunkKey[:]),
		ParkID:    hex.EncodeToString(keys.ParkID[:]),
		ReadCap:   hex.EncodeToString(keys.ReadCap[:]),
		Manifest:  hex.EncodeToString(m.Marshal()),
		Chunk0:    hex.EncodeToString(c0[:]),
		Token:     vectorToken(id, k, ph).String(),
	}
	if ph != sha256.Sum256(plain) {
		t.Fatal("plaintext hash is not SHA-256 of the plaintext")
	}
	raw, err := os.ReadFile("testdata/vector.json")
	if os.IsNotExist(err) && os.Getenv("FILECRYPT_WRITE_VECTOR") == "1" {
		out, _ := json.MarshalIndent(got, "", " ")
		if err := os.WriteFile("testdata/vector.json", append(out, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Skip("wrote testdata/vector.json")
	}
	if err != nil {
		t.Fatal(err)
	}
	var want vectorFile
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("vector changed:\n got %+v\nwant %+v", got, want)
	}
	// Opening the vector chunk by chunk gives the plaintext back.
	var back []byte
	for i, c := range chunks {
		p, err := keys.OpenChunk(nil, vectorSize, int64(i), c)
		if err != nil {
			t.Fatalf("open chunk %d: %v", i, err)
		}
		back = append(back, p...)
	}
	if !bytes.Equal(back, plain) {
		t.Fatal("round trip changed the plaintext")
	}
}

// The Python implementation recomputes the vector from its seed and opens a
// file the Go side sealed; the Go side opens a file the Python side sealed
// under a key of its own choosing. Skipped where python3 or its cryptography
// package is missing.
func TestSecondImplementation(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not found")
	}
	if exec.Command(py, "-I", "-c", "import cryptography.hazmat.primitives.ciphers.aead").Run() != nil {
		t.Skip("python cryptography package not found")
	}
	dir := t.TempDir()
	// A file sealed here, for Python to open.
	k, _ := NewKey()
	plain := pattern(ChunkSize + 777)
	chunks, m, ph := sealAll(t, k, plain)
	tok := Token{FileID: m.ID(), Key: k, Size: int64(len(plain)), PlainHash: ph, Mime: "application/octet-stream", Name: "x.bin"}
	if err := os.WriteFile(filepath.Join(dir, "go.ct"), bytes.Join(chunks, nil), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mf"), m.Marshal(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.token"), []byte(tok.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"check", "open", "seal"} {
		out, err := exec.Command(py, "-I", "testdata/vector.py", mode, dir).CombinedOutput()
		if err != nil {
			t.Fatalf("vector.py %s: %v\n%s", mode, err, out)
		}
		t.Logf("vector.py %s: %s", mode, strings.TrimSpace(string(out)))
	}
	// The Python-sealed file opens here, checked against its manifest.
	raw, err := os.ReadFile(filepath.Join(dir, "py.token"))
	if err != nil {
		t.Fatal(err)
	}
	pt, err := ParseToken(string(raw))
	if err != nil {
		t.Fatalf("python token: %v", err)
	}
	mfRaw, _ := os.ReadFile(filepath.Join(dir, "py.mf"))
	pm, err := ParseManifest(mfRaw)
	if err != nil || pm.ID() != pt.FileID || pm.Size != pt.Size {
		t.Fatalf("python manifest: %v", err)
	}
	ct, _ := os.ReadFile(filepath.Join(dir, "py.ct"))
	keys := pt.Key.Derive()
	h := sha256.New()
	for i := int64(0); i < pm.Chunks(); i++ {
		c := ct[i*SealedChunkSize : (i+1)*SealedChunkSize]
		if !pm.Check(i, c) {
			t.Fatalf("python chunk %d fails its manifest hash", i)
		}
		p, err := keys.OpenChunk(nil, pt.Size, i, c)
		if err != nil {
			t.Fatalf("python chunk %d: %v", i, err)
		}
		h.Write(p)
	}
	if !bytes.Equal(h.Sum(nil), pt.PlainHash[:]) {
		t.Fatal("python file's plaintext hash differs from its token")
	}
}

// ---- negative twins ----

// Every field the format binds is checked: each twin below is the vector
// with one thing changed, and each fails.
func TestNegativeTwins(t *testing.T) {
	k := vectorKey()
	plain := pattern(vectorSize)
	chunks, m, _ := sealAll(t, k, plain)
	keys := k.Derive()
	open := func(size, i int64, c []byte) error {
		_, err := keys.OpenChunk(nil, size, i, c)
		return err
	}
	flip := func(b []byte, at int) []byte {
		c := bytes.Clone(b)
		c[at] ^= 0x01
		return c
	}
	other, _ := NewKey()
	otherChunks, _, _ := sealAll(t, other, plain)
	sameKeyOtherSize, _, _ := sealAll(t, k, pattern(vectorSize+1))

	cases := map[string]error{
		"flipped first byte":         open(vectorSize, 0, flip(chunks[0], 0)),
		"flipped tag":                open(vectorSize, 0, flip(chunks[0], SealedChunkSize-1)),
		"swapped chunks 0 and 1":     open(vectorSize, 0, chunks[1]),
		"chunk 1 at index 0":         open(vectorSize, 1, chunks[0]),
		"final chunk as non-final":   open(vectorSize+ChunkSize, 2, chunks[2]), // a longer file: index 2 is not final there
		"non-final chunk as final":   open(2*ChunkSize, 1, chunks[1]),          // a file truncated after chunk 1
		"chunk from another file":    open(vectorSize, 0, otherChunks[0]),
		"wrong declared size":        open(vectorSize-1, 2, chunks[2]),
		"same key, other size":       open(vectorSize, 0, sameKeyOtherSize[0]),
		"truncated chunk":            open(vectorSize, 0, chunks[0][:SealedChunkSize-1]),
		"index past the end":         open(vectorSize, 3, chunks[2]),
		"negative index":             open(vectorSize, -1, chunks[0]),
		"zero size":                  open(0, 0, chunks[0]),
		"size over the format limit": open(MaxSize+1, 0, chunks[0]),
	}
	for name, err := range cases {
		if err == nil {
			t.Errorf("%s: opened", name)
		}
	}

	// Manifest edits: the id changes, and the edited manifest checks no chunk
	// it no longer names.
	raw := m.Marshal()
	id := m.ID()
	edits := map[string][]byte{
		"flipped hash byte":   flip(raw, HeaderSize+5),
		"flipped size byte":   flip(raw, len(Label)+1+7),
		"flipped label":       flip(raw, 0),
		"chunk size changed":  flip(raw, HeaderSize-1),
		"hash dropped":        raw[:len(raw)-32],
		"hash added":          append(bytes.Clone(raw), make([]byte, 32)...),
		"cut inside a hash":   raw[:len(raw)-1],
		"header only":         raw[:HeaderSize],
		"empty":               nil,
		"hashes swapped 0, 1": swapHashes(raw, 0, 1),
	}
	for name, b := range edits {
		pm, err := ParseManifest(b)
		if err == nil && pm.ID() == id {
			t.Errorf("manifest %s: parses to the same id", name)
		}
		if err == nil && pm.Check(0, chunks[0]) && pm.Check(1, chunks[1]) && pm.Check(2, chunks[2]) && pm.Size == vectorSize {
			t.Errorf("manifest %s: still checks every chunk", name)
		}
	}
	// The real manifest checks exactly its own chunks.
	if !m.Check(0, chunks[0]) || m.Check(0, chunks[1]) || m.Check(3, chunks[0]) || m.Check(-1, chunks[0]) {
		t.Error("Manifest.Check")
	}
	if m.Check(0, flip(chunks[0], 9)) {
		t.Error("a flipped chunk passed the manifest")
	}

	// Truncated file: a sealer closed short, or written past its size.
	s, _ := NewSealer(k, vectorSize, func(int64, []byte) error { return nil })
	s.Write(plain[:vectorSize-1])
	if _, _, err := s.Close(); err == nil {
		t.Error("a short file closed")
	}
	s, _ = NewSealer(k, 10, func(int64, []byte) error { return nil })
	if _, err := s.Write(make([]byte, 11)); err == nil {
		t.Error("a sealer took more than its size")
	}
	if _, err := NewSealer(k, 0, nil); err == nil {
		t.Error("a sealer for an empty file")
	}
	if _, err := NewSealer(k, MaxSize+1, nil); err == nil {
		t.Error("a sealer over the limit")
	}
	// A padded final chunk whose padding is not zero is refused: the sealer
	// never makes one, and two readings of one file must agree.
	pad := make([]byte, ChunkSize)
	copy(pad, plain[2*ChunkSize:])
	pad[ChunkSize-1] = 1
	bad := keys.aead.Seal(nil, nonceFor(2, true), pad, Header(vectorSize))
	if err := open(vectorSize, 2, bad); err == nil {
		t.Error("a final chunk with non-zero padding opened")
	}
}

func swapHashes(raw []byte, i, j int) []byte {
	b := bytes.Clone(raw)
	a := b[HeaderSize+32*i : HeaderSize+32*(i+1)]
	c := b[HeaderSize+32*j : HeaderSize+32*(j+1)]
	tmp := bytes.Clone(a)
	copy(a, c)
	copy(c, tmp)
	return b
}

// ---- random access ----

// Any chunk opens on its own, in any order, for any size and position.
func TestAnyChunkOpensAlone(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for trial := 0; trial < 25; trial++ {
		size := 1 + r.Int64N(5*ChunkSize)
		if trial < 4 {
			size = []int64{1, ChunkSize - 1, ChunkSize, ChunkSize + 1}[trial]
		}
		plain := make([]byte, size)
		for i := range plain {
			plain[i] = byte(r.Uint32())
		}
		k, _ := NewKey()
		chunks, m, _ := sealAll(t, k, plain)
		if int64(len(chunks)) != NumChunks(size) || m.Chunks() != NumChunks(size) {
			t.Fatalf("size %d: %d chunks, want %d", size, len(chunks), NumChunks(size))
		}
		keys := k.Derive()
		for _, i := range r.Perm(len(chunks)) {
			p, err := keys.OpenChunk(nil, size, int64(i), chunks[i])
			if err != nil {
				t.Fatalf("size %d chunk %d: %v", size, i, err)
			}
			lo := int64(i) * ChunkSize
			hi := min(lo+ChunkSize, size)
			if !bytes.Equal(p, plain[lo:hi]) {
				t.Fatalf("size %d chunk %d: wrong plaintext", size, i)
			}
			if !m.Check(int64(i), chunks[i]) {
				t.Fatalf("size %d chunk %d: manifest", size, i)
			}
		}
	}
}

// A fresh key every time: the same file sent twice is two unrelated files.
func TestFreshKeys(t *testing.T) {
	a, _ := NewKey()
	b, _ := NewKey()
	if a == b || a == (Key{}) {
		t.Fatal("NewKey repeated or zero")
	}
	plain := pattern(1000)
	_, ma, _ := sealAll(t, a, plain)
	_, mb, _ := sealAll(t, b, plain)
	if ma.ID() == mb.ID() {
		t.Fatal("one plaintext under two keys gave one file id")
	}
	ka, kb := a.Derive(), b.Derive()
	if ka.ParkID == kb.ParkID || ka.ParkID == ka.ReadCap || ka.chunkKey == ka.ParkID || ka.chunkKey == [32]byte(a) {
		t.Fatal("derived keys repeat")
	}
}

// A sealer's output callback failing stops it.
func TestSealerOutputError(t *testing.T) {
	k, _ := NewKey()
	boom := errors.New("disk full")
	s, _ := NewSealer(k, 3*ChunkSize, func(i int64, _ []byte) error {
		if i == 1 {
			return boom
		}
		return nil
	})
	_, err := io.Copy(s, bytes.NewReader(make([]byte, 3*ChunkSize)))
	if !errors.Is(err, boom) {
		t.Fatalf("copy: %v", err)
	}
	if _, _, err := s.Close(); err == nil {
		t.Fatal("closed after a failed write")
	}
}

// ---- token ----

func TestTokenRoundTrip(t *testing.T) {
	k, _ := NewKey()
	var id, ph ID
	copy(id[:], det("id", 32))
	copy(ph[:], det("ph", 32))
	var poster Poster
	poster.Blob = strings.Repeat("ab", 32)
	poster.Keys = strings.Repeat("K", 75)
	poster.Type = "jpeg"
	toks := []Token{
		{FileID: id, Key: k, Size: 1, PlainHash: ph, Mime: "application/pdf", Name: ""},
		{FileID: id, Key: k, Size: MaxSize, PlainHash: ph, Mime: "video/mp4", Name: "a‮gnp.exe ünï", Extras: Extras{DurationMS: 1, W: 2, H: 3}},
		{FileID: id, Key: k, Size: 100 << 20, PlainHash: ph, Mime: "audio/ogg", Name: strings.Repeat("n", MaxNameLen), Extras: Extras{Poster: &poster, PQ: []byte{1, 2, 3}}},
	}
	for _, tk := range toks {
		s := tk.String()
		got, err := ParseToken(s)
		if err != nil {
			t.Fatalf("parse %q: %v", s, err)
		}
		if got.String() != s {
			t.Fatalf("round trip:\n%s\n%s", s, got.String())
		}
		if !TokenRe.MatchString("hello " + s + " world") {
			t.Fatalf("TokenRe misses %q", s)
		}
		if loc := TokenRe.FindStringIndex("x" + s + "y"); loc == nil || loc[0] != 1 || loc[1] != 1+len(s) {
			t.Fatalf("TokenRe bounds %v", loc)
		}
	}
	if len(toks[2].String()) > MaxTokenLen {
		t.Fatalf("token of %d bytes over MaxTokenLen", len(toks[2].String()))
	}
}

func TestTokenRefusals(t *testing.T) {
	k, _ := NewKey()
	var id ID
	copy(id[:], det("id", 32))
	good := Token{FileID: id, Key: k, Size: 5, PlainHash: id, Mime: "text/plain", Name: "a"}.String()
	seg := strings.Split(strings.TrimSuffix(strings.TrimPrefix(good, "[file](concord://file/v2/"), ")"), "/")
	build := func(f func(s []string)) string {
		c := append([]string(nil), seg...)
		f(c)
		return "[file](concord://file/v2/" + strings.Join(c, "/") + ")"
	}
	bad := map[string]string{
		"v1 prefix":         strings.Replace(good, "file/v2", "file/v1", 1),
		"upper-case id":     build(func(s []string) { s[0] = strings.ToUpper(s[0]) }),
		"short id":          build(func(s []string) { s[0] = s[0][:63] }),
		"short key":         build(func(s []string) { s[1] = s[1][:42] }),
		"padded key":        build(func(s []string) { s[1] = s[1] + "=" }),
		"zero size":         build(func(s []string) { s[2] = "0" }),
		"leading zero":      build(func(s []string) { s[2] = "05" }),
		"size over limit":   build(func(s []string) { s[2] = "68719476737" }),
		"negative size":     build(func(s []string) { s[2] = "-5" }),
		"short plain hash":  build(func(s []string) { s[3] = s[3][:10] }),
		"empty mime":        build(func(s []string) { s[4] = "" }),
		"mime not a type":   build(func(s []string) { s[4] = "dGV4dA" }), // "text"
		"mime with space":   build(func(s []string) { s[4] = "dGV4dC9wbGFpbjsgeA" }),
		"bad base64 name":   build(func(s []string) { s[5] = "a" }),
		"extras not json":   build(func(s []string) { s[6] = "eA" }),
		"extras negative d": build(func(s []string) { s[6] = "eyJkIjotMX0" }), // {"d":-1}
		"extras bad poster": build(func(s []string) { s[6] = "eyJwIjp7ImIiOiJ4In19" }),
		"missing segment":   "[file](concord://file/v2/" + strings.Join(seg[:6], "/") + ")",
		"extra segment":     build(func(s []string) { s[6] = s[6] + "/x" }),
		"no closing paren":  strings.TrimSuffix(good, ")"),
		"long name":         Token{FileID: id, Key: k, Size: 5, PlainHash: id, Mime: "text/plain", Name: strings.Repeat("n", MaxNameLen+1)}.String(),
	}
	for name, s := range bad {
		if _, err := ParseToken(s); err == nil {
			t.Errorf("%s: parsed %q", name, s)
		}
	}
	if _, err := ParseToken(good); err != nil {
		t.Fatalf("good: %v", err)
	}
}

// ---- fuzz ----

func FuzzParseToken(f *testing.F) {
	k := vectorKey()
	var id ID
	f.Add(vectorToken(id, k, id).String())
	f.Add("[file](concord://file/v2/)")
	f.Add("[file](concord://file/v2/" + strings.Repeat("a", 64) + "/" + strings.Repeat("A", 43) + "/1/" + strings.Repeat("b", 64) + "/YS9i//e30)")
	f.Fuzz(func(t *testing.T, s string) {
		tk, err := ParseToken(s)
		if err != nil {
			return
		}
		again, err := ParseToken(tk.String())
		if err != nil {
			t.Fatalf("re-parse of %q: %v", tk.String(), err)
		}
		if again.String() != tk.String() {
			t.Fatal("not stable")
		}
		if tk.Size < 1 || tk.Size > MaxSize || len(tk.Name) > MaxNameLen || len(tk.String()) > MaxTokenLen {
			t.Fatalf("out of bounds: %+v", tk)
		}
	})
}

func FuzzParseManifest(f *testing.F) {
	k := vectorKey()
	_, m, _ := sealAll(f, k, pattern(vectorSize))
	f.Add(m.Marshal())
	f.Add(Header(1)[:])
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		m, err := ParseManifest(b)
		if err != nil {
			return
		}
		if !bytes.Equal(m.Marshal(), b) {
			t.Fatal("a manifest parsed but does not marshal back to itself")
		}
		if m.Size < 1 || m.Size > MaxSize || m.Chunks() != NumChunks(m.Size) {
			t.Fatalf("bad manifest accepted: size %d chunks %d", m.Size, m.Chunks())
		}
	})
}

// ---- benchmark ----

// BenchmarkSeal measures sealing and both hashes, the "Preparing" pass. The
// design's target is at least 500 MB/s per core on a desktop.
func BenchmarkSeal(b *testing.B) {
	k, _ := NewKey()
	plain := make([]byte, 64<<20)
	b.SetBytes(int64(len(plain)))
	b.ResetTimer()
	for b.Loop() {
		s, _ := NewSealer(k, int64(len(plain)), func(int64, []byte) error { return nil })
		s.Write(plain)
		if _, _, err := s.Close(); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkOpen measures opening and checking a chunk, the receiving side.
func BenchmarkOpen(b *testing.B) {
	k, _ := NewKey()
	keys := k.Derive()
	size := int64(64 << 20)
	sealed, _ := keys.SealChunk(nil, size, 0, make([]byte, ChunkSize))
	var m Manifest
	m.Size = size
	m.Hashes = make([][32]byte, NumChunks(size))
	m.Hashes[0] = sha256.Sum256(sealed)
	buf := make([]byte, 0, ChunkSize)
	b.SetBytes(ChunkSize)
	for b.Loop() {
		if !m.Check(0, sealed) {
			b.Fatal("check")
		}
		if _, err := keys.OpenChunk(buf[:0], size, 0, sealed); err != nil {
			b.Fatal(err)
		}
	}
}
