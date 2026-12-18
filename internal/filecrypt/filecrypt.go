// Package filecrypt is the format of a large file: how it is sealed in chunks,
// how the chunks are named, and the token a message carries to point at it.
// It does no I/O beyond the readers and writers it is handed.
//
// Format (version 2 of the file token; v1 is the one-piece secretbox blob of
// internal/app/attach.go, which stays for files of 25 MiB and under):
//
//   - K, the file key: 32 random bytes, fresh for every send.
//   - Derived keys, HKDF-SHA256 with K as the secret, no salt, and the info
//     strings "concord file v2 chunks" (Kc, the chunk key), "concord file v2
//     park id" (parkID) and "concord file v2 read cap" (the read capability),
//     32 bytes each.
//   - The header, 28 bytes: the label "concord file v2" and a zero byte, the
//     plaintext size as 8 bytes big endian, the chunk size (1 MiB) as 4 bytes
//     big endian.
//   - Chunks. The plaintext is cut into 1 MiB pieces; the last is padded with
//     zeros to a full 1 MiB. Chunk i is sealed with ChaCha20-Poly1305 under
//     Kc, nonce = i as 8 bytes big endian, then one byte that is 1 for the
//     last chunk and 0 otherwise, then three zero bytes; the associated data
//     is the header. Every sealed chunk is 1 MiB + 16 bytes. K is used for
//     one file only, so the counter nonces never repeat under a key, and a
//     chunk moved to another index, a file cut short, a chunk of another file
//     or a different declared size all fail the tag. On opening, a final
//     chunk's padding must be zero.
//   - The manifest: the header followed by the SHA-256 of each sealed chunk,
//     in order. fileID = SHA-256 of the manifest. A holder without K checks
//     each chunk against its hash; the hash protects a member against another
//     member, who has K and could seal a different chunk.
//   - The plaintext hash: SHA-256 of the plaintext (without padding), carried
//     in the token so a person can compare it with a published checksum.
//
// The token, inside the MLS message (which the sender's device signs, and
// which is what authenticates fileID and K):
//
//	[file](concord://file/v2/<fileID>/<K>/<size>/<plainhash>/<mime>/<name>/<extras>)
//
// fileID and plainhash are lower-case hex; K, mime, name and extras are
// base64url without padding; size is decimal without leading zeros. extras is
// empty or the base64url of a JSON object with optional fields d (duration in
// ms), w and h (dimensions), p (a poster image: {"b": blob id, "k": keys,
// "t": subtype}, as an image token carries them) and pq (reserved for the
// post-quantum key share of design section 3.3). The parser takes exactly
// the spelling String writes, so an unknown field makes the whole token
// unparsable: a later field is a later token version, not an extension old
// builds skip. pq is the one field reserved ahead: it parses, and a build
// that cannot use it refuses the file up front (it must not use K alone;
// every tag would fail anyway, since the real key differs).
package filecrypt

import (
	"bytes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"regexp"
	"strconv"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	// ChunkSize is the plaintext bytes in a chunk.
	ChunkSize = 1 << 20
	// TagSize is what sealing adds to a chunk.
	TagSize = chacha20poly1305.Overhead
	// SealedChunkSize is every sealed chunk's length, the last included.
	SealedChunkSize = ChunkSize + TagSize
	// Label opens the header.
	Label = "concord file v2"
	// HeaderSize is the header's length: label, zero byte, size, chunk size.
	HeaderSize = len(Label) + 1 + 8 + 4
	// MaxSize is the largest plaintext the format describes: 64 GiB, for a
	// manifest of at most 2 MiB. Clients cap lower (the direct ceiling).
	MaxSize int64 = 64 << 30
	// MaxChunks is the chunk count of a MaxSize file.
	MaxChunks = MaxSize / ChunkSize
	// MaxManifestSize is the manifest of a MaxSize file.
	MaxManifestSize = HeaderSize + 32*int(MaxChunks)
	// MaxNameLen and MaxMimeLen bound the token's name and type, in bytes.
	MaxNameLen = 200
	MaxMimeLen = 127
	// MaxExtrasLen bounds the extras segment, base64url characters.
	MaxExtrasLen = 8192
	// MaxTokenLen bounds a whole token.
	MaxTokenLen = 9000
)

const (
	infoChunks  = "concord file v2 chunks"
	infoParkID  = "concord file v2 park id"
	infoReadCap = "concord file v2 read cap"
)

// ID is a SHA-256: a file id, a chunk hash, a plaintext hash.
type ID = [32]byte

// Key is a file key, K.
type Key [32]byte

// NewKey returns a fresh random file key.
func NewKey() (Key, error) {
	var k Key
	_, err := rand.Read(k[:])
	return k, err
}

// Keys are what a file key derives.
type Keys struct {
	chunkKey [32]byte
	aead     cipher.AEAD
	// ParkID names the file on a park node (design section 2.3).
	ParkID [32]byte
	// ReadCap is the read capability every recipient can compute.
	ReadCap [32]byte
}

func derive(k Key, info string) [32]byte {
	b, err := hkdf.Key(sha256.New, k[:], nil, info, 32)
	if err != nil {
		panic(err) // only for a length HKDF cannot produce
	}
	return [32]byte(b)
}

// Derive returns the keys K derives.
func (k Key) Derive() *Keys {
	ks := &Keys{chunkKey: derive(k, infoChunks), ParkID: derive(k, infoParkID), ReadCap: derive(k, infoReadCap)}
	a, err := chacha20poly1305.New(ks.chunkKey[:])
	if err != nil {
		panic(err)
	}
	ks.aead = a
	return ks
}

// NumChunks is the chunk count of a file of size bytes.
func NumChunks(size int64) int64 {
	if size <= 0 {
		return 0
	}
	return (size + ChunkSize - 1) / ChunkSize
}

// ValidSize reports a size the format describes.
func ValidSize(size int64) bool { return size >= 1 && size <= MaxSize }

// Header is the header of a file of size bytes.
func Header(size int64) []byte {
	h := make([]byte, 0, HeaderSize)
	h = append(h, Label...)
	h = append(h, 0)
	h = binary.BigEndian.AppendUint64(h, uint64(size))
	h = binary.BigEndian.AppendUint32(h, ChunkSize)
	return h
}

func nonceFor(index int64, final bool) []byte {
	n := make([]byte, chacha20poly1305.NonceSize)
	binary.BigEndian.PutUint64(n, uint64(index))
	if final {
		n[8] = 1
	}
	return n
}

// ChunkLen is the plaintext length of chunk index of a file of size bytes,
// or -1 when there is no such chunk.
func ChunkLen(size, index int64) int {
	n := NumChunks(size)
	if !ValidSize(size) || index < 0 || index >= n {
		return -1
	}
	if index == n-1 {
		return int(size - index*ChunkSize)
	}
	return ChunkSize
}

var (
	errChunk = errors.New("filecrypt: chunk does not open")
	errIndex = errors.New("filecrypt: no such chunk")
)

// SealChunk appends to dst chunk index of a file of size bytes, sealed:
// plain must be exactly ChunkLen(size, index) bytes, and the last chunk is
// padded here.
func (k *Keys) SealChunk(dst []byte, size, index int64, plain []byte) ([]byte, error) {
	want := ChunkLen(size, index)
	if want < 0 {
		return nil, errIndex
	}
	if len(plain) != want {
		return nil, fmt.Errorf("filecrypt: chunk %d is %d bytes, want %d", index, len(plain), want)
	}
	final := index == NumChunks(size)-1
	if final && want < ChunkSize {
		padded := make([]byte, ChunkSize)
		copy(padded, plain)
		plain = padded
	}
	return k.aead.Seal(dst, nonceFor(index, final), plain, Header(size)), nil
}

// OpenChunk appends to dst the plaintext of sealed, chunk index of a file of
// size bytes, without the last chunk's padding.
func (k *Keys) OpenChunk(dst []byte, size, index int64, sealed []byte) ([]byte, error) {
	want := ChunkLen(size, index)
	if want < 0 {
		return nil, errIndex
	}
	if len(sealed) != SealedChunkSize {
		return nil, errChunk
	}
	final := index == NumChunks(size)-1
	at := len(dst)
	out, err := k.aead.Open(dst, nonceFor(index, final), sealed, Header(size))
	if err != nil {
		return nil, errChunk
	}
	for _, b := range out[at+want:] {
		if b != 0 {
			return nil, errChunk
		}
	}
	return out[:at+want], nil
}

// Manifest is a file's header and chunk hashes.
type Manifest struct {
	Size   int64
	Hashes []ID
}

// Chunks is the manifest's chunk count.
func (m Manifest) Chunks() int64 { return int64(len(m.Hashes)) }

// Marshal is the manifest's bytes.
func (m Manifest) Marshal() []byte {
	b := make([]byte, 0, HeaderSize+32*len(m.Hashes))
	b = append(b, Header(m.Size)...)
	for _, h := range m.Hashes {
		b = append(b, h[:]...)
	}
	return b
}

// ID is the file id: SHA-256 of the manifest.
func (m Manifest) ID() ID { return sha256.Sum256(m.Marshal()) }

// Check reports whether sealed is chunk index as the manifest names it.
func (m Manifest) Check(index int64, sealed []byte) bool {
	if index < 0 || index >= m.Chunks() || len(sealed) != SealedChunkSize {
		return false
	}
	return sha256.Sum256(sealed) == m.Hashes[index]
}

var errManifest = errors.New("filecrypt: malformed manifest")

// ParseManifest reads a manifest, refusing anything but the exact bytes
// Marshal would write for it.
func ParseManifest(b []byte) (Manifest, error) {
	if len(b) < HeaderSize || len(b) > MaxManifestSize {
		return Manifest{}, errManifest
	}
	size := int64(binary.BigEndian.Uint64(b[len(Label)+1:]))
	if !ValidSize(size) || !bytes.Equal(b[:HeaderSize], Header(size)) {
		return Manifest{}, errManifest
	}
	n := NumChunks(size)
	if int64(len(b)-HeaderSize) != 32*n {
		return Manifest{}, errManifest
	}
	m := Manifest{Size: size, Hashes: make([]ID, n)}
	for i := range m.Hashes {
		copy(m.Hashes[i][:], b[HeaderSize+32*i:])
	}
	return m, nil
}

// Sealer seals a plaintext of known size as it is written, handing each
// sealed chunk to its output in order. Close returns the manifest and the
// plaintext hash.
type Sealer struct {
	keys    *Keys
	size    int64
	written int64
	index   int64
	buf     []byte
	sealed  []byte
	out     func(index int64, sealed []byte) error
	plain   hash.Hash
	hashes  []ID
	err     error
}

// NewSealer starts sealing a file of size bytes under k. out is called with
// each sealed chunk, in order; the slice is reused after it returns.
func NewSealer(k Key, size int64, out func(index int64, sealed []byte) error) (*Sealer, error) {
	if !ValidSize(size) {
		return nil, fmt.Errorf("filecrypt: size %d outside 1..%d", size, MaxSize)
	}
	return &Sealer{keys: k.Derive(), size: size, buf: make([]byte, 0, ChunkSize),
		sealed: make([]byte, 0, SealedChunkSize), out: out, plain: sha256.New(),
		hashes: make([]ID, 0, NumChunks(size))}, nil
}

func (s *Sealer) Write(p []byte) (int, error) {
	if s.err != nil {
		return 0, s.err
	}
	if int64(len(p)) > s.size-s.written {
		s.err = fmt.Errorf("filecrypt: more than the declared %d bytes", s.size)
		return 0, s.err
	}
	n := len(p)
	s.plain.Write(p)
	for len(p) > 0 {
		want := ChunkLen(s.size, s.index)
		take := min(len(p), want-len(s.buf))
		s.buf = append(s.buf, p[:take]...)
		p = p[take:]
		s.written += int64(take)
		if len(s.buf) == want {
			if err := s.flush(); err != nil {
				s.err = err
				return n - len(p), err
			}
		}
	}
	return n, nil
}

func (s *Sealer) flush() error {
	sealed, err := s.keys.SealChunk(s.sealed[:0], s.size, s.index, s.buf)
	if err != nil {
		return err
	}
	s.hashes = append(s.hashes, sha256.Sum256(sealed))
	if err := s.out(s.index, sealed); err != nil {
		return err
	}
	s.index++
	s.buf = s.buf[:0]
	return nil
}

// Close ends the file: every declared byte must have been written.
func (s *Sealer) Close() (Manifest, ID, error) {
	if s.err != nil {
		return Manifest{}, ID{}, s.err
	}
	if s.written != s.size {
		s.err = fmt.Errorf("filecrypt: %d of %d bytes written", s.written, s.size)
		return Manifest{}, ID{}, s.err
	}
	s.err = errors.New("filecrypt: sealer closed")
	var ph ID
	copy(ph[:], s.plain.Sum(nil))
	return Manifest{Size: s.size, Hashes: s.hashes}, ph, nil
}

// ---- token ----

// Poster is the image a token points at for its preview: the blob id, keys
// and subtype of an ordinary image token.
type Poster struct {
	Blob string `json:"b"`
	Keys string `json:"k"`
	Type string `json:"t"`
}

// Extras are a token's optional fields.
type Extras struct {
	DurationMS int64   `json:"d,omitempty"`
	W          int     `json:"w,omitempty"`
	H          int     `json:"h,omitempty"`
	Poster     *Poster `json:"p,omitempty"`
	// PQ is reserved for the post-quantum share of the file key (design
	// section 3.3). Opaque here.
	PQ []byte `json:"pq,omitempty"`
}

func (e Extras) empty() bool {
	return e.DurationMS == 0 && e.W == 0 && e.H == 0 && e.Poster == nil && len(e.PQ) == 0
}

// Token is what a message carries for a large file.
type Token struct {
	FileID    ID
	Key       Key
	Size      int64
	PlainHash ID
	Mime      string
	Name      string
	Extras    Extras
}

var b64 = base64.RawURLEncoding

// TokenRe finds a v2 file token in a message body. Its groups are the seven
// segments. Lengths are checked by ParseToken.
var TokenRe = regexp.MustCompile(`\[file\]\(concord://file/v2/([0-9a-f]{64})/([A-Za-z0-9_-]{43})/([1-9][0-9]{0,11})/([0-9a-f]{64})/([A-Za-z0-9_-]+)/([A-Za-z0-9_-]*)/([A-Za-z0-9_-]*)\)`)

var (
	tokenWholeRe = regexp.MustCompile(`^` + TokenRe.String() + `$`)
	mimeRe       = regexp.MustCompile(`^[a-zA-Z0-9!#$&^_.+-]+/[a-zA-Z0-9!#$&^_.+-]+$`)
	blobRe       = regexp.MustCompile(`^[0-9a-f]{64}$`)
	keysRe       = regexp.MustCompile(`^[A-Za-z0-9_-]{75}$`)
)

// String is the token as a message carries it.
func (t Token) String() string {
	extras := ""
	if !t.Extras.empty() {
		j, _ := json.Marshal(t.Extras)
		extras = b64.EncodeToString(j)
	}
	return "[file](concord://file/v2/" + hex.EncodeToString(t.FileID[:]) + "/" + b64.EncodeToString(t.Key[:]) + "/" +
		strconv.FormatInt(t.Size, 10) + "/" + hex.EncodeToString(t.PlainHash[:]) + "/" +
		b64.EncodeToString([]byte(t.Mime)) + "/" + b64.EncodeToString([]byte(t.Name)) + "/" + extras + ")"
}

var errToken = errors.New("filecrypt: malformed file token")

// ParseToken reads one whole token.
func ParseToken(s string) (Token, error) {
	if len(s) > MaxTokenLen {
		return Token{}, errToken
	}
	m := tokenWholeRe.FindStringSubmatch(s)
	if m == nil {
		return Token{}, errToken
	}
	var t Token
	if _, err := hex.Decode(t.FileID[:], []byte(m[1])); err != nil {
		return Token{}, errToken
	}
	k, err := b64.DecodeString(m[2])
	if err != nil || len(k) != 32 {
		return Token{}, errToken
	}
	copy(t.Key[:], k)
	t.Size, err = strconv.ParseInt(m[3], 10, 64)
	if err != nil || !ValidSize(t.Size) {
		return Token{}, errToken
	}
	if _, err := hex.Decode(t.PlainHash[:], []byte(m[4])); err != nil {
		return Token{}, errToken
	}
	mime, err := b64.DecodeString(m[5])
	if err != nil || len(mime) > MaxMimeLen || !mimeRe.Match(mime) {
		return Token{}, errToken
	}
	t.Mime = string(mime)
	name, err := b64.DecodeString(m[6])
	if err != nil || len(name) > MaxNameLen {
		return Token{}, errToken
	}
	t.Name = string(name)
	if m[7] != "" {
		if len(m[7]) > MaxExtrasLen {
			return Token{}, errToken
		}
		raw, err := b64.DecodeString(m[7])
		if err != nil || json.Unmarshal(raw, &t.Extras) != nil || !t.Extras.valid() {
			return Token{}, errToken
		}
		if t.Extras.empty() {
			// "{}" and the like: a token has one spelling.
			return Token{}, errToken
		}
	}
	// One spelling: what parses is what String writes (the base64 of name
	// and mime may carry stray low bits, and JSON may be spaced or ordered
	// differently).
	if t.String() != s {
		return Token{}, errToken
	}
	return t, nil
}

func (e Extras) valid() bool {
	if e.DurationMS < 0 || e.DurationMS > 1e11 || e.W < 0 || e.W > 99999 || e.H < 0 || e.H > 99999 {
		return false
	}
	if p := e.Poster; p != nil {
		switch p.Type {
		case "png", "jpeg", "gif", "webp":
		default:
			return false
		}
		if !blobRe.MatchString(p.Blob) || !keysRe.MatchString(p.Keys) {
			return false
		}
	}
	return len(e.PQ) <= 4096
}
