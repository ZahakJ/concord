// Package chanseal is the inner layer of a restricted channel: a symmetric
// channel key that seals each message before the guild's MLS group encrypts it,
// and the signed grants that hand that key to exactly the accounts allowed in
// the channel.
//
// The outer MLS layer is unchanged and still does everything it did: it keeps
// out anyone who is not in the guild, names the sending leaf, and gives forward
// secrecy against the network. This layer adds one thing: a guild member who is
// not allowed in the channel holds every outer key and still cannot read it,
// because the channel key is wrapped only to the allowed accounts.
//
// The package is pure. It knows nothing of governance, rosters or storage; the
// caller decides who is allowed and passes the recipients' account keys in.
package chanseal

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math/big"
	"sort"

	"golang.org/x/crypto/chacha20poly1305"
)

// KeySize is the length of a channel key; IDSize the length of its id.
const (
	KeySize = 32
	IDSize  = 16
)

// Key is a channel key. ID is the id that commits to it.
type (
	Key [KeySize]byte
	ID  [IDSize]byte
)

// Labels. Each derivation has its own, so no output of one can stand in for
// another.
const (
	labelKeyID = "concord chan keyid v1"
	labelFrame = "concord chan v1"
	labelWrap  = "concord chan wrap v1"
	labelGrant = "concord chan grant v1"
	// The audience forms (BOT-ACCESS.md §3.4): a key for every channel whose
	// readers are the same accounts, so its frame names the audience and
	// carries the channel inside the ciphertext. Labels of their own, so no
	// channel frame or wrap can be read as an audience one or the reverse.
	labelAudFrame = "concord aud v1"
	labelAudWrap  = "concord aud wrap v1"
)

// Grant versions: V1 hands out a channel's key, V2 an audience's. A build
// that knows only V1 refuses a V2 grant (Verify), so it never stores one.
const (
	GrantChannel  = 1
	GrantAudience = 2
)

// wrapSize is one recipient's sealed copy of the key: 32 bytes and a 16-byte tag.
const wrapSize = KeySize + chacha20poly1305.Overhead

// Limits a grant must respect before anything else is done with it. A grant
// over these is refused, not truncated.
const (
	MaxRecipients = 4096
	maxIDLen      = 128 // guild and channel ids are short; this bounds the AD
)

var (
	ErrMalformed = errors.New("chanseal: malformed")
	ErrOpen      = errors.New("chanseal: does not open")
	ErrNotForUs  = errors.New("chanseal: not a recipient")
	ErrBadSig    = errors.New("chanseal: bad grant signature")
)

// NewKey draws a fresh channel key.
func NewKey() (Key, error) {
	var k Key
	_, err := rand.Read(k[:])
	return k, err
}

// IDOf is the id of a key. The id is a hash of the key, so a grant that names
// an id cannot carry a different key under it: the recipient checks.
func IDOf(k Key) ID {
	h := sha256.New()
	h.Write([]byte(labelKeyID))
	h.Write(k[:])
	var id ID
	copy(id[:], h.Sum(nil))
	return id
}

// lp appends a length-prefixed string, so no two (guild, channel) pairs share
// an encoding.
func lp(b []byte, s string) []byte {
	b = binary.BigEndian.AppendUint16(b, uint16(len(s)))
	return append(b, s...)
}

// A sealed frame is what replaces a plaintext message inside the MLS frame:
//
//	magic(4) | len(channel)(1) | channel | keyID(16) | nonce(24) | ciphertext
//
// Binary, so the overhead is about sixty bytes rather than a third of the
// message. The leading zero byte can never begin JSON, so an older build, which
// decodes the MLS plaintext as a JSON message, drops the frame.
var magic = []byte{0x00, 'C', 'S', 1}

// magicAud starts an audience frame:
//
//	magicAud(4) | len(audience)(1) | audience | keyID(16) | nonce(24) | ciphertext
//
// and the plaintext under the AEAD is len(channel)(2) | channel | payload. A
// build that knows only magic does not take it for a sealed frame and, since
// it cannot begin JSON either, drops it.
var magicAud = []byte{0x00, 'C', 'S', 2}

const frameFixed = 4 + 1 + IDSize + chacha20poly1305.NonceSizeX

type frame struct {
	Ch      string
	K, N, C []byte
}

func frameAD(guildID, channelID string, id ID) []byte {
	ad := append([]byte(labelFrame), 0)
	ad = lp(ad, guildID)
	ad = lp(ad, channelID)
	return append(ad, id[:]...)
}

func (f frame) marshal() []byte {
	b := make([]byte, 0, frameFixed+len(f.Ch)+len(f.C))
	b = append(b, magic...)
	b = append(b, byte(len(f.Ch)))
	b = append(b, f.Ch...)
	b = append(b, f.K...)
	b = append(b, f.N...)
	return append(b, f.C...)
}

// Overhead is how many bytes sealing adds to a message for channelID.
func Overhead(channelID string) int {
	return frameFixed + len(channelID) + chacha20poly1305.Overhead
}

// Seal seals plaintext for one channel under k. The output is the frame that
// travels inside the MLS ciphertext.
func Seal(k Key, guildID, channelID string, plaintext []byte) ([]byte, error) {
	if len(guildID) > maxIDLen || len(channelID) > maxIDLen || channelID == "" {
		return nil, ErrMalformed
	}
	aead, err := chacha20poly1305.NewX(k[:])
	if err != nil {
		return nil, err
	}
	id := IDOf(k)
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	b := make([]byte, 0, frameFixed+len(channelID)+len(plaintext)+chacha20poly1305.Overhead)
	b = append(b, magic...)
	b = append(b, byte(len(channelID)))
	b = append(b, channelID...)
	b = append(b, id[:]...)
	b = append(b, nonce...)
	return aead.Seal(b, nonce, plaintext, frameAD(guildID, channelID, id)), nil
}

// IsSealed reports whether b looks like a sealed frame, of either form. It
// does not validate.
func IsSealed(b []byte) bool { return bytes.HasPrefix(b, magic) || bytes.HasPrefix(b, magicAud) }

// IsAudience reports whether b looks like an audience frame.
func IsAudience(b []byte) bool { return bytes.HasPrefix(b, magicAud) }

// Peek reads a channel frame's channel and key id without opening it. An
// audience frame is not a channel frame: ok is false for it (PeekScope).
func Peek(b []byte) (channelID string, id ID, ok bool) {
	if !bytes.HasPrefix(b, magic) {
		return "", ID{}, false
	}
	f, ok := parseFrame(b)
	if !ok {
		return "", ID{}, false
	}
	copy(id[:], f.K)
	return f.Ch, id, true
}

// PeekScope reads either form: the channel or audience the frame names, its
// key id, and which form it is.
func PeekScope(b []byte) (scope string, id ID, audience, ok bool) {
	f, ok := parseFrame(b)
	if !ok {
		return "", ID{}, false, false
	}
	copy(id[:], f.K)
	return f.Ch, id, IsAudience(b), true
}

func parseFrame(b []byte) (frame, bool) {
	if !IsSealed(b) || len(b) < 5 {
		return frame{}, false
	}
	n := int(b[4])
	if n == 0 || n > maxIDLen || len(b) < frameFixed+n+chacha20poly1305.Overhead {
		return frame{}, false
	}
	rest := b[5:]
	f := frame{Ch: string(rest[:n])}
	rest = rest[n:]
	f.K, rest = rest[:IDSize], rest[IDSize:]
	f.N, f.C = rest[:chacha20poly1305.NonceSizeX], rest[chacha20poly1305.NonceSizeX:]
	return f, true
}

// Open opens a frame sealed under k for guildID. It returns the channel the
// frame names, which the AEAD has authenticated: a frame cannot be moved from
// one channel or guild to another.
func Open(k Key, guildID string, b []byte) (channelID string, plaintext []byte, err error) {
	if !bytes.HasPrefix(b, magic) {
		return "", nil, ErrMalformed
	}
	f, ok := parseFrame(b)
	if !ok {
		return "", nil, ErrMalformed
	}
	id := IDOf(k)
	if !bytes.Equal(f.K, id[:]) {
		return "", nil, ErrOpen
	}
	aead, err := chacha20poly1305.NewX(k[:])
	if err != nil {
		return "", nil, err
	}
	pt, err := aead.Open(nil, f.N, f.C, frameAD(guildID, f.Ch, id))
	if err != nil {
		return "", nil, ErrOpen
	}
	return f.Ch, pt, nil
}

func audFrameAD(guildID, audience string, id ID) []byte {
	ad := append([]byte(labelAudFrame), 0)
	ad = lp(ad, guildID)
	ad = lp(ad, audience)
	return append(ad, id[:]...)
}

// SealAudience seals plaintext for one channel under the key of the audience
// the channel belongs to. The frame names the audience in the clear and the
// channel only inside the ciphertext, so an account that cannot open it does
// not learn which channel it is for.
func SealAudience(k Key, guildID, audience, channelID string, plaintext []byte) ([]byte, error) {
	if len(guildID) > maxIDLen || len(audience) > maxIDLen || audience == "" ||
		len(channelID) > maxIDLen || channelID == "" {
		return nil, ErrMalformed
	}
	aead, err := chacha20poly1305.NewX(k[:])
	if err != nil {
		return nil, err
	}
	id := IDOf(k)
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	inner := make([]byte, 0, 2+len(channelID)+len(plaintext))
	inner = lp(inner, channelID)
	inner = append(inner, plaintext...)
	b := make([]byte, 0, frameFixed+len(audience)+len(inner)+chacha20poly1305.Overhead)
	b = append(b, magicAud...)
	b = append(b, byte(len(audience)))
	b = append(b, audience...)
	b = append(b, id[:]...)
	b = append(b, nonce...)
	return aead.Seal(b, nonce, inner, audFrameAD(guildID, audience, id)), nil
}

// OpenAudience opens an audience frame sealed under k for guildID. It returns
// the audience the frame names and the channel inside it, both authenticated
// by the AEAD. Whether that channel belongs to that audience is the caller's
// rule.
func OpenAudience(k Key, guildID string, b []byte) (audience, channelID string, plaintext []byte, err error) {
	if !IsAudience(b) {
		return "", "", nil, ErrMalformed
	}
	f, ok := parseFrame(b)
	if !ok {
		return "", "", nil, ErrMalformed
	}
	id := IDOf(k)
	if !bytes.Equal(f.K, id[:]) {
		return "", "", nil, ErrOpen
	}
	aead, err := chacha20poly1305.NewX(k[:])
	if err != nil {
		return "", "", nil, err
	}
	pt, err := aead.Open(nil, f.N, f.C, audFrameAD(guildID, f.Ch, id))
	if err != nil {
		return "", "", nil, ErrOpen
	}
	if len(pt) < 2 {
		return "", "", nil, ErrMalformed
	}
	n := int(binary.BigEndian.Uint16(pt))
	if n == 0 || n > maxIDLen || len(pt) < 2+n {
		return "", "", nil, ErrMalformed
	}
	return f.Ch, string(pt[2 : 2+n]), pt[2+n:], nil
}

// AudienceOverhead is how many bytes sealing adds to a message for a channel
// of an audience.
func AudienceOverhead(audience, channelID string) int {
	return frameFixed + len(audience) + 2 + len(channelID) + chacha20poly1305.Overhead
}

// Recipient is one account a grant wraps the key to.
type Recipient struct {
	Fingerprint string
	AccountKey  ed25519.PublicKey
}

// Grant hands a channel key to a fixed set of accounts. Wraps[i*48:(i+1)*48]
// is the key sealed to Recipients[i]; Recipients is sorted and has no repeats,
// so two honest minters for the same set produce the same list and every
// reader compares sets by comparing lists.
type Grant struct {
	V          int      `json:"v"`
	Guild      string   `json:"g"`
	Channel    string   `json:"ch"`
	KeyID      []byte   `json:"k"`
	Minter     []byte   `json:"m"` // minter's Ed25519 account public key
	Created    int64    `json:"t"` // unix seconds, minter's clock
	Recipients []string `json:"r"`
	Eph        []byte   `json:"e"` // X25519 ephemeral public key, one per grant
	Wraps      []byte   `json:"w"`
	// Head is the minter's governance head when it minted: the hash of the
	// newest op it had folded. A receiver that has not folded that op yet
	// may be judging the allowed set from an older log, and waits for it
	// before it seals or serves (app/chankeys.go). Signed like the rest.
	Head string `json:"h,omitempty"`
	Sig  []byte `json:"sig"`
}

// ID is the key id the grant carries.
func (g *Grant) ID() (id ID) {
	copy(id[:], g.KeyID)
	return id
}

func (g *Grant) signingBytes() []byte {
	c := *g
	c.Sig = nil
	b, _ := json.Marshal(c)
	return append([]byte(labelGrant+"\x00"), b...)
}

func wrapInfo(v int, guildID, channelID string, id ID, eph []byte, recipient ed25519.PublicKey) []byte {
	label := labelWrap
	if v == GrantAudience {
		label = labelAudWrap
	}
	info := append([]byte(label), 0)
	info = lp(info, guildID)
	info = lp(info, channelID)
	info = append(info, id[:]...)
	info = append(info, eph...)
	return append(info, recipient...)
}

// Mint wraps k to every recipient and signs the grant with the minter's account
// key. Recipients are sorted and must not repeat.
func Mint(k Key, guildID, channelID string, recipients []Recipient, minter ed25519.PrivateKey, created int64) (*Grant, error) {
	return MintAt(k, guildID, channelID, recipients, minter, created, "")
}

// MintAt is Mint carrying the minter's governance head.
func MintAt(k Key, guildID, channelID string, recipients []Recipient, minter ed25519.PrivateKey, created int64, head string) (*Grant, error) {
	return mint(GrantChannel, k, guildID, channelID, recipients, minter, created, head)
}

// MintAudience is MintAt for an audience's key: a V2 grant naming the
// audience where a channel grant names its channel.
func MintAudience(k Key, guildID, audience string, recipients []Recipient, minter ed25519.PrivateKey, created int64, head string) (*Grant, error) {
	return mint(GrantAudience, k, guildID, audience, recipients, minter, created, head)
}

func mint(v int, k Key, guildID, channelID string, recipients []Recipient, minter ed25519.PrivateKey, created int64, head string) (*Grant, error) {
	if len(head) > maxIDLen*2 {
		return nil, ErrMalformed
	}
	if len(recipients) == 0 || len(recipients) > MaxRecipients || channelID == "" ||
		len(guildID) > maxIDLen || len(channelID) > maxIDLen {
		return nil, ErrMalformed
	}
	rs := append([]Recipient(nil), recipients...)
	sort.Slice(rs, func(i, j int) bool { return rs[i].Fingerprint < rs[j].Fingerprint })
	for i := 1; i < len(rs); i++ {
		if rs[i].Fingerprint == rs[i-1].Fingerprint {
			return nil, ErrMalformed
		}
	}
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	ephPub := eph.PublicKey().Bytes()
	id := IDOf(k)
	g := &Grant{
		V: v, Guild: guildID, Channel: channelID, KeyID: id[:],
		Minter: append([]byte(nil), minter.Public().(ed25519.PublicKey)...), Created: created,
		Recipients: make([]string, len(rs)), Eph: ephPub,
		Wraps: make([]byte, 0, wrapSize*len(rs)), Head: head,
	}
	for i, r := range rs {
		g.Recipients[i] = r.Fingerprint
		x, err := X25519FromEd25519(r.AccountKey)
		if err != nil {
			return nil, err
		}
		shared, err := eph.ECDH(x)
		if err != nil {
			return nil, err
		}
		wk, err := hkdf.Key(sha256.New, shared, nil, string(wrapInfo(v, guildID, channelID, id, ephPub, r.AccountKey)), chacha20poly1305.KeySize)
		if err != nil {
			return nil, err
		}
		aead, err := chacha20poly1305.New(wk)
		if err != nil {
			return nil, err
		}
		// The wrap key is unique to (ephemeral, recipient), so the zero nonce is
		// used exactly once per key.
		g.Wraps = aead.Seal(g.Wraps, make([]byte, chacha20poly1305.NonceSize), k[:], nil)
	}
	g.Sig = ed25519.Sign(minter, g.signingBytes())
	return g, nil
}

// Verify checks a grant's shape and the minter's signature. It says nothing
// about whether the recipients are the right ones: that is the caller's rule.
func (g *Grant) Verify() error {
	if (g.V != GrantChannel && g.V != GrantAudience) || g.Channel == "" || len(g.Guild) > maxIDLen || len(g.Channel) > maxIDLen ||
		len(g.KeyID) != IDSize || len(g.Minter) != ed25519.PublicKeySize || len(g.Eph) != 32 ||
		len(g.Recipients) == 0 || len(g.Recipients) > MaxRecipients ||
		len(g.Wraps) != wrapSize*len(g.Recipients) || len(g.Sig) != ed25519.SignatureSize ||
		len(g.Head) > maxIDLen*2 {
		return ErrMalformed
	}
	for i := 1; i < len(g.Recipients); i++ {
		if g.Recipients[i] <= g.Recipients[i-1] {
			return ErrMalformed
		}
	}
	if !ed25519.Verify(g.Minter, g.signingBytes(), g.Sig) {
		return ErrBadSig
	}
	return nil
}

// Unwrap recovers the key from a verified grant for the account behind
// accountPriv, whose fingerprint is self. The key is checked against the id the
// grant names.
func (g *Grant) Unwrap(self string, accountPriv ed25519.PrivateKey) (Key, error) {
	i := sort.SearchStrings(g.Recipients, self)
	if i == len(g.Recipients) || g.Recipients[i] != self {
		return Key{}, ErrNotForUs
	}
	if len(g.Wraps) != wrapSize*len(g.Recipients) || len(g.KeyID) != IDSize {
		return Key{}, ErrMalformed
	}
	xpriv, err := X25519PrivateFromEd25519(accountPriv)
	if err != nil {
		return Key{}, err
	}
	ephPub, err := ecdh.X25519().NewPublicKey(g.Eph)
	if err != nil {
		return Key{}, ErrMalformed
	}
	shared, err := xpriv.ECDH(ephPub)
	if err != nil {
		return Key{}, ErrOpen
	}
	pub := accountPriv.Public().(ed25519.PublicKey)
	wk, err := hkdf.Key(sha256.New, shared, nil, string(wrapInfo(g.V, g.Guild, g.Channel, g.ID(), g.Eph, pub)), chacha20poly1305.KeySize)
	if err != nil {
		return Key{}, err
	}
	aead, err := chacha20poly1305.New(wk)
	if err != nil {
		return Key{}, err
	}
	pt, err := aead.Open(nil, make([]byte, chacha20poly1305.NonceSize), g.Wraps[i*wrapSize:(i+1)*wrapSize], nil)
	if err != nil {
		return Key{}, ErrOpen
	}
	var k Key
	copy(k[:], pt)
	if IDOf(k) != g.ID() {
		return Key{}, ErrOpen
	}
	return k, nil
}

// p is the field prime of Curve25519, 2^255 - 19.
var p = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(19))

// X25519FromEd25519 maps an Ed25519 public key to the Montgomery u-coordinate
// of the same point: u = (1 + y) / (1 - y). The key comes from an authenticated
// MLS credential, so this needs no proof the point is in the prime-order
// subgroup; a low-order point would make ECDH fail, not leak.
func X25519FromEd25519(pub ed25519.PublicKey) (*ecdh.PublicKey, error) {
	if len(pub) != ed25519.PublicKeySize {
		return nil, ErrMalformed
	}
	le := make([]byte, 32)
	copy(le, pub)
	le[31] &= 0x7f // drop the sign of x
	be := make([]byte, 32)
	for i := range le {
		be[31-i] = le[i]
	}
	y := new(big.Int).SetBytes(be)
	if y.Cmp(p) >= 0 {
		return nil, ErrMalformed
	}
	one := big.NewInt(1)
	den := new(big.Int).Sub(one, y)
	den.Mod(den, p)
	if den.Sign() == 0 {
		return nil, ErrMalformed
	}
	den.ModInverse(den, p)
	u := new(big.Int).Add(one, y)
	u.Mul(u, den).Mod(u, p)
	ub := u.FillBytes(make([]byte, 32))
	for i, j := 0, 31; i < j; i, j = i+1, j-1 {
		ub[i], ub[j] = ub[j], ub[i]
	}
	return ecdh.X25519().NewPublicKey(ub)
}

// X25519PrivateFromEd25519 is the matching private scalar: the first half of
// SHA-512 of the seed, which ecdh clamps exactly as Ed25519 does.
func X25519PrivateFromEd25519(priv ed25519.PrivateKey) (*ecdh.PrivateKey, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, ErrMalformed
	}
	h := sha512.Sum512(priv.Seed())
	return ecdh.X25519().NewPrivateKey(h[:32])
}
