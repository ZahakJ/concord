package pages

// The page's content model, from Khwarizmi's branch social-1215
// (internal/pages/model.go), cut down to what revision 3 keeps: the card, the
// post as an item, pictures as sealed blobs, and random ids. Audiences,
// lists, replies and the per-viewer request frames are gone: a ring is the
// audience, replies are direct messages, and readers pull sealed heads.

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Limits. Each bounds what one account, ours or somebody else's, can make a
// device hold.
const (
	MaxName        = 64    // bytes in a card name
	MaxNote        = 300   // bytes in a card note
	MaxText        = 4000  // bytes of text in a post
	MaxMedia       = 10    // pictures in a post
	MaxPosts       = 500   // posts on one page
	MaxChunks      = 32    // chunks a room holds, the first included
	MaxContacts    = 512   // people an account is connected with
	MaxPictureSide = 16384 // imgscale.MaxSide
)

// Card is what a person shows of themselves.
type Card struct {
	Name string `json:"name,omitempty"`
	Note string `json:"note,omitempty"`
	Pic  *Media `json:"pic,omitempty"`
}

// Media points at one sealed picture: the hash of its ciphertext, which names
// the blob, and the key that opens it. Whoever holds a Media can read the
// picture; whoever holds only the hash fetches bytes that mean nothing.
type Media struct {
	Blob string `json:"b"`           // hex SHA-256 of the sealed blob
	Key  string `json:"k"`           // base64url of the 32-byte key
	Type string `json:"t"`           // "jpeg" or "png"
	W    int    `json:"w,omitempty"` // size as displayed, for layout
	H    int    `json:"h,omitempty"`
	// Pv is the picture's preview (slice 4, a deviation from slice 1:
	// SOCIAL §10 "Slice 4a as built"), a smaller picture of its own, sealed
	// and named the same way, which a reader fetches first. A preview has no
	// preview. Absent, the JSON is what slice 1 wrote.
	Pv *Media `json:"pv,omitempty"`
}

// Item is a post. It says nothing about who else can read it.
type Item struct {
	ID    string  `json:"id"`
	At    int64   `json:"at"` // unix seconds
	Text  string  `json:"text,omitempty"`
	Media []Media `json:"media,omitempty"`
	Exp   int64   `json:"exp,omitempty"` // unix seconds; 0 means kept
}

// Chunk is what a room's first chunk, or one older chunk, holds: the card
// (in the card ring) or posts (in the page ring).
type Chunk struct {
	Card  *Card  `json:"card,omitempty"`
	Items []Item `json:"items,omitempty"`
}

var (
	ErrTooLong = errors.New("pages: that is too long")
	ErrTooMany = errors.New("pages: there are too many of those")
	ErrBad     = errors.New("pages: refused")
)

var (
	idRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	blobRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// NewID returns a random id. Ids carry no order and no count, so a reader
// learns nothing about posts it is not shown.
func NewID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("pages: no randomness: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func (m Media) valid() bool {
	if !blobRe.MatchString(m.Blob) || (m.Type != "jpeg" && m.Type != "png") {
		return false
	}
	if m.Pv != nil && (m.Pv.Pv != nil || !m.Pv.valid()) {
		return false
	}
	k, err := decodeB64(m.Key)
	return err == nil && len(k) == KeySize &&
		m.W >= 0 && m.W <= MaxPictureSide && m.H >= 0 && m.H <= MaxPictureSide
}

// decodeB64 is unpadded base64url with one spelling per value: stray
// trailing bits are refused (Strict), and so are CR and LF, which the
// standard decoder skips even in strict mode.
func decodeB64(s string) ([]byte, error) {
	if strings.ContainsAny(s, "\r\n") {
		return nil, ErrBad
	}
	return base64.RawURLEncoding.Strict().DecodeString(s)
}

func (c Card) valid() bool {
	return utf8.ValidString(c.Name) && utf8.ValidString(c.Note) && len(c.Name) <= MaxName && len(c.Note) <= MaxNote && (c.Pic == nil || c.Pic.valid())
}

func (it Item) valid() bool {
	if !idRe.MatchString(it.ID) || !utf8.ValidString(it.Text) || len(it.Text) > MaxText || len(it.Media) > MaxMedia || it.Exp < 0 {
		return false
	}
	if it.Text == "" && len(it.Media) == 0 {
		return false
	}
	for _, m := range it.Media {
		if !m.valid() {
			return false
		}
	}
	return true
}

func (c Chunk) valid() bool {
	if c.Card != nil && !c.Card.valid() {
		return false
	}
	if len(c.Items) > MaxPosts {
		return false
	}
	seen := make(map[string]bool, len(c.Items))
	for _, it := range c.Items {
		if !it.valid() || seen[it.ID] {
			return false
		}
		seen[it.ID] = true
	}
	return true
}

// ParseChunk checks a chunk that came from somebody else's device. Anything
// off is a refusal: the bytes come from another account's software, which may
// be broken or hostile. A chunk has one encoding, the one encode gives, so
// unknown fields, other key case, duplicate keys, null, extra whitespace or
// trailing bytes are all refused: no chunk can carry bytes a reader does not
// show. Expiry is AssemblePage's to judge against a clock.
func ParseChunk(raw []byte) (Chunk, error) {
	var c Chunk
	if len(raw) == 0 || json.Unmarshal(raw, &c) != nil || !c.valid() {
		return Chunk{}, ErrBad
	}
	if again, err := json.Marshal(c); err != nil || !bytes.Equal(again, raw) {
		return Chunk{}, ErrBad
	}
	return c, nil
}

func (c Chunk) encode() ([]byte, error) {
	if !c.valid() {
		return nil, ErrBad
	}
	return json.Marshal(c)
}
