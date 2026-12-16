// Package panel holds the pure parts of channel panels (docs/CHANNEL-PANELS.md):
// the signed cell, its signing projection, the fold, the envelope caps, the
// config and the view a device draws. Nothing here touches a store, a network
// or a clock, so every rule can be tested as arithmetic on bytes.
package panel

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

// Marker ends the content of every panel anchor (§2). It carries no data.
const Marker = "[panel](concord://panel/v1)"

// IsAnchorContent reports whether a message body makes its row a panel anchor:
// it ends with exactly the marker. Deletion and the signature are the
// caller's to check; they are not in the body.
func IsAnchorContent(content string) bool {
	return strings.HasSuffix(content, Marker)
}

// Reserved slots (§3.4).
const (
	SlotConfig    uint16 = 0
	SlotRemovals  uint16 = 1
	FirstDataSlot uint16 = 16
)

// Kinds this build understands. Admission accepts any kind (§3.3); these are
// what rendering parses.
const (
	KindConfig = "conf"
	KindRm     = "rm"
	KindItem   = "item"
)

// Envelope caps (§8). Frozen with version 1 of the signing projection: a cell
// outside them is dropped by every build.
const (
	MaxItemBody   = 1 << 10
	MaxOtherBody  = 4 << 10
	MaxPanelID    = 64
	MaxKindLen    = 16
	MaxCellsFrame = 16
	MaxFrameBytes = 16 << 10
	MaxSlotsOwner = 256 // 16–271
	MaxSlotsAllow = 256 // n per allow entry
	MaxAllowTotal = 1024
	MaxAllow      = 32
	MaxRmEntries  = 64
	SlotsOpen     = 16 // 16–31 for an unlisted member of an open panel
	MaxVersions   = 8
	MaxPanelsSync = 64
)

// Cell is one write to one register (§3.1). The register is (Panel, Author,
// Slot); only Author's key can write it.
//
// Body is carried as bytes (base64 in JSON) rather than as embedded JSON:
// encoding/json compacts and HTML-escapes an embedded json.RawMessage when it
// marshals one, which would change the bytes the signature hashes at the
// first re-serve. As bytes, what arrives is exactly what is stored and
// exactly what the next peer gets.
type Cell struct {
	Panel  string `json:"p"`
	Author []byte `json:"a"`
	Slot   uint16 `json:"s"`
	Rev    uint64 `json:"r"`
	Kind   string `json:"k"`
	At     int64  `json:"at"`
	Body   []byte `json:"b,omitempty"`
	Sig    []byte `json:"sig"`
}

// Key names a register.
type Key struct {
	Panel  string
	Author string // the raw key bytes, as a string
	Slot   uint16
}

// KeyOf is the register c writes.
func KeyOf(c Cell) Key { return Key{Panel: c.Panel, Author: string(c.Author), Slot: c.Slot} }

// OrderKey is the register's position in key order within its panel: the
// author's key in hex, then the slot as four hex digits, so string order is
// (author, slot) order. Sync streams cells in this order and resumes after one.
func OrderKey(author []byte, slot uint16) string {
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], slot)
	return hex.EncodeToString(author) + ":" + hex.EncodeToString(b[:])
}

// cellSigV1 is the closed projection an author signs, in the manner of
// messageSigV1 (internal/app/recordsig.go). Field names are FROZEN.
type cellSigV1 struct {
	V     int    `json:"v"`   // 1
	Rec   string `json:"rec"` // "pcell"
	Guild string `json:"g"`   // the guild binding, "g:" + guild id, as channel_access ops carry
	Chan  string `json:"ch"`
	Panel string `json:"p"`
	Auth  []byte `json:"a"`
	Slot  uint16 `json:"s"`
	Rev   uint64 `json:"r"`
	Kind  string `json:"k"`
	At    int64  `json:"at"`
	Body  string `json:"body"` // sha256 of the body bytes, hex
}

// GuildBinding is the guild's name under a signature: the same string the
// channel_access ops carry (guildBinding in internal/app). A server clone keeps
// channel and message ids; this is what keeps a cell from verifying in it.
func GuildBinding(guildID string) string { return "g:" + guildID }

// SigningBytes is the canonical encoding of c in guildID's channelID.
func SigningBytes(guildID, channelID string, c Cell) []byte {
	sum := sha256.Sum256(c.Body)
	b, _ := json.Marshal(cellSigV1{
		V: 1, Rec: "pcell", Guild: GuildBinding(guildID), Chan: channelID,
		Panel: c.Panel, Auth: c.Author, Slot: c.Slot, Rev: c.Rev, Kind: c.Kind, At: c.At,
		Body: hex.EncodeToString(sum[:]),
	})
	return b
}

// Sign signs c as the holder of priv, whose public key must be c.Author.
func Sign(priv ed25519.PrivateKey, guildID, channelID string, c Cell) Cell {
	c.Sig = ed25519.Sign(priv, SigningBytes(guildID, channelID, c))
	return c
}

// Verify checks c's signature against the key in its own name, and nothing
// else (§1: the rule).
func Verify(guildID, channelID string, c Cell) bool {
	if len(c.Author) != ed25519.PublicKeySize || len(c.Sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(ed25519.PublicKey(c.Author), SigningBytes(guildID, channelID, c), c.Sig)
}

// Errors an envelope check returns. They are reasons for a log, never for a
// peer: nothing is answered.
var (
	ErrPanelID     = errors.New("panel: bad panel id")
	ErrAuthor      = errors.New("panel: bad author key")
	ErrRev         = errors.New("panel: revision must be above zero")
	ErrKind        = errors.New("panel: bad kind")
	ErrBody        = errors.New("panel: body over the cap")
	ErrSig         = errors.New("panel: signature does not verify")
	ErrSlot        = errors.New("panel: slot outside the author's quota")
	ErrNotAdmitted = errors.New("panel: author not admitted by the config")
)

// BodyCap is the size cap on c's body for its kind.
func BodyCap(kind string) int {
	if kind == KindItem {
		return MaxItemBody
	}
	return MaxOtherBody
}

// CheckEnvelope applies the caps that read only the envelope: a well-formed
// panel id and author key, a positive revision, a kind of bounded shape and
// a body within its cap. It does not verify, does not parse the body, and
// does not refuse a kind it does not know (§3.3).
func CheckEnvelope(c Cell) error {
	if c.Panel == "" || len(c.Panel) > MaxPanelID || !printableASCII(c.Panel) {
		return ErrPanelID
	}
	if len(c.Author) != ed25519.PublicKeySize {
		return ErrAuthor
	}
	if c.Rev == 0 {
		return ErrRev
	}
	if c.Kind == "" || len(c.Kind) > MaxKindLen {
		return ErrKind
	}
	for i := 0; i < len(c.Kind); i++ {
		ch := c.Kind[i]
		if (ch < 'a' || ch > 'z') && (ch < '0' || ch > '9') {
			return ErrKind
		}
	}
	if len(c.Body) > BodyCap(c.Kind) {
		return ErrBody
	}
	return nil
}

func printableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

// Beats reports whether cell a replaces cell b in b's register (§3.2): a
// higher revision, or an equal one whose signing bytes hash greater. Both
// must be the same register, in the same guild and channel. A cell never
// beats itself, so the fold is idempotent.
func Beats(guildID, channelID string, a, b Cell) bool {
	if a.Rev != b.Rev {
		return a.Rev > b.Rev
	}
	return bytes.Compare(Tie(guildID, channelID, a), Tie(guildID, channelID, b)) > 0
}

// Tie is what orders two writes of one register at one revision: the SHA-256
// of the cell's signing bytes. With the revision it names the write a register
// holds, which is why a digest carries it (Digest).
func Tie(guildID, channelID string, c Cell) []byte {
	h := sha256.Sum256(SigningBytes(guildID, channelID, c))
	return h[:]
}

// State is a device's set of registers: one cell each. It is the fold in
// memory, used by tests and by anything that folds a batch before storing it.
type State struct {
	Guild, Chan string
	Cells       map[Key]Cell
}

// NewState is an empty fold for one channel of one guild.
func NewState(guildID, channelID string) *State {
	return &State{Guild: guildID, Chan: channelID, Cells: map[Key]Cell{}}
}

// Apply folds c in and reports whether it replaced the held cell.
func (st *State) Apply(c Cell) bool {
	k := KeyOf(c)
	if held, ok := st.Cells[k]; ok && !Beats(st.Guild, st.Chan, c, held) {
		return false
	}
	st.Cells[k] = c
	return true
}

// Digest is SHA-256 over a panel's registers as sorted (author, slot, rev,
// tie) tuples (§6.3), in hex. Each is the 32-byte key, the slot in two bytes,
// the revision in eight, big-endian, and the 32-byte tie. The caller passes
// them sorted by (author, slot); an empty set digests to the hash of nothing.
//
// The tie is there because the revision alone does not name a write: two
// cells of one register at one revision are different writes, the fold keeps
// the one whose tie is greater, and two devices holding one each must see
// that they differ. Without it they would digest alike and sync would never
// bring the winner to the device holding the loser.
func Digest(triples []Triple) string {
	h := sha256.New()
	var b [10]byte
	for _, t := range triples {
		h.Write(t.Author)
		binary.BigEndian.PutUint16(b[:2], t.Slot)
		binary.BigEndian.PutUint64(b[2:], t.Rev)
		h.Write(b[:])
		h.Write(t.Tie)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Triple is one register's name, revision and tie, as Digest reads it.
type Triple struct {
	Author []byte
	Slot   uint16
	Rev    uint64
	Tie    []byte // Tie of the cell held
}

// DigestOf is the digest of cells, which must be one panel's in key order.
func DigestOf(guildID, channelID string, cells []Cell) string {
	tr := make([]Triple, len(cells))
	for i, c := range cells {
		tr[i] = Triple{Author: c.Author, Slot: c.Slot, Rev: c.Rev, Tie: Tie(guildID, channelID, c)}
	}
	return Digest(tr)
}
