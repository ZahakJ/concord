package pages

import (
	"bytes"
	"crypto/ed25519"
	"encoding/binary"
	"encoding/json"
	"slices"
)

// The owner slot (SOCIAL §3.9) is what a second device of the account needs
// and a reader must not see: the contact table, and the revision of every
// post and of the card, so two devices that wrote apart can merge (the later
// revision wins, an erased post stays erased). Posts themselves are in the
// rooms. O, the epochs and the removed sets are never here: they come from
// Notes (§3.6). Its head (slice 4; the "Gap" of slice 2a item 6):
//
//	W_owner.pub 32 ‖ version 8 ‖ expiry 4 ‖ nonce 24 ‖
//	seal(OwnerSealKey(O), body) ‖ sig 64
//
// body, padded to fill the class, is the OwnerBody as JSON (one encoding,
// as a chunk has). The seal's associated data is the 44-byte header. The
// signature, under W_owner, is over a label and every byte before it. There
// is no epoch: the slot is the account's, not a ring's, and the store's
// "the epoch does not fall" check sees zero.
const (
	ownerHeader   = ed25519.PublicKeySize + 8 + 4
	ownerOverhead = ownerHeader + NonceSize + Overhead + ed25519.SignatureSize

	labelOwnerSig = "concord page owner head v1\x00"

	// MaxOwnerContacts bounds the contact table: MaxContacts live, and as
	// many again that left (a contact's entry stays so a later revision
	// from a stale device does not bring it back).
	MaxOwnerContacts = 2 * MaxContacts
	// MaxOwnerItems bounds the revisions: MaxPosts live and the rest
	// erased. The caller prunes the oldest erased ones past it. With every
	// contact and every item at its largest flags it still fits the 256 KiB
	// class (fix round 4a, L4: 2,048 did not).
	MaxOwnerItems = 1536
	// OwnerHashSize is the length of OwnerItem.Hash.
	OwnerHashSize = 8
)

// OwnerSizes are the only sizes an owner slot's head comes in: the room
// classes, and 256 KiB for a full contact table.
var OwnerSizes = []int{4 << 10, 16 << 10, 64 << 10, 256 << 10}

// MaxOwnerBody is the longest body, as JSON, the largest owner head holds.
const MaxOwnerBody = 256<<10 - ownerOverhead - 4

// OwnerContact is one contact in the owner's table: its id in the removed
// set and the pair key. Rev orders two devices' copies: the higher wins.
type OwnerContact struct {
	ID   string `json:"id"` // base64url of the ContactID
	Pair string `json:"p"`  // base64url of P
	Rev  int64  `json:"r"`
	Met  bool   `json:"m,omitempty"`
	Gone bool   `json:"g,omitempty"` // disconnected (bye)
}

// OwnerItem is a post's revision. Gone is an erased post: its id and
// revision, nothing of its content. Hash binds the revision to the content
// it is the revision of (fix round 4a, M2): the first OwnerHashSize bytes
// of a digest of the post as the room holds it. A device takes a post from
// a room at this revision only if the post matches it. An erased post has
// none.
type OwnerItem struct {
	ID   string `json:"id"`
	Rev  int64  `json:"r"`
	Gone bool   `json:"g,omitempty"`
	Hash []byte `json:"h,omitempty"`
}

// OwnerBody is what the owner slot holds once opened.
type OwnerBody struct {
	Card     int64          `json:"card,omitempty"` // the card's revision
	CardHash []byte         `json:"ch,omitempty"`   // of the card it is the revision of (as OwnerItem.Hash)
	Contacts []OwnerContact `json:"c,omitempty"`
	Items    []OwnerItem    `json:"i,omitempty"`
}

// ContactKey decodes a contact entry's id and pair key; ok is false for an
// entry that is not well formed.
func (c OwnerContact) ContactKey() (id ContactID, pair [KeySize]byte, ok bool) {
	a, err := decodeB64(c.ID)
	if err != nil || len(a) != len(id) {
		return id, pair, false
	}
	b, err := decodeB64(c.Pair)
	if err != nil || len(b) != KeySize {
		return id, pair, false
	}
	copy(id[:], a)
	copy(pair[:], b)
	return id, pair, true
}

func (b OwnerBody) valid() bool {
	if b.Card < 0 || len(b.Contacts) > MaxOwnerContacts || len(b.Items) > MaxOwnerItems {
		return false
	}
	if len(b.CardHash) != 0 && len(b.CardHash) != OwnerHashSize {
		return false
	}
	ids := make(map[string]bool, len(b.Contacts))
	for _, c := range b.Contacts {
		if _, _, ok := c.ContactKey(); !ok || c.Rev < 0 || ids[c.ID] {
			return false
		}
		ids[c.ID] = true
	}
	items := make(map[string]bool, len(b.Items))
	for _, it := range b.Items {
		if !idRe.MatchString(it.ID) || it.Rev < 0 || items[it.ID] {
			return false
		}
		if len(it.Hash) != 0 && (it.Gone || len(it.Hash) != OwnerHashSize) {
			return false
		}
		items[it.ID] = true
	}
	return true
}

func (b OwnerBody) encode() ([]byte, error) {
	if !b.valid() {
		return nil, ErrBad
	}
	return json.Marshal(b)
}

// parseOwnerBody accepts only the bytes encode would write for what it
// parsed, as ParseChunk does.
func parseOwnerBody(raw []byte) (*OwnerBody, error) {
	var b OwnerBody
	if len(raw) == 0 || json.Unmarshal(raw, &b) != nil || !b.valid() {
		return nil, ErrHead
	}
	if again, err := json.Marshal(b); err != nil || !bytes.Equal(again, raw) {
		return nil, ErrHead
	}
	return &b, nil
}

// OwnerInput is everything an owner slot's head is made from.
type OwnerInput struct {
	Owner   [KeySize]byte // O
	Version uint64
	Expiry  uint32 // unix seconds
	Body    OwnerBody
}

// OwnerSlot is the owner slot's name: SlotOf(W_owner.pub).
func OwnerSlot(O [KeySize]byte) Slot {
	return SlotOf(OwnerSigner(O).Public().(ed25519.PublicKey))
}

// BuildOwner seals and signs the owner slot's head, in the smallest class
// its body fits.
func BuildOwner(in OwnerInput) ([]byte, error) {
	return buildOwner(in, randomNonce())
}

func buildOwner(in OwnerInput, nonce []byte) ([]byte, error) {
	js, err := in.Body.encode()
	if err != nil {
		return nil, err
	}
	size, ok := classFor(OwnerSizes, ownerOverhead+4+len(js))
	if !ok {
		return nil, ErrTooLong
	}
	pt, err := pad(js, size-ownerOverhead)
	if err != nil {
		return nil, err
	}
	W := OwnerSigner(in.Owner)
	key := OwnerSealKey(in.Owner)
	out := make([]byte, 0, size)
	out = append(out, W.Public().(ed25519.PublicKey)...)
	out = binary.BigEndian.AppendUint64(out, in.Version)
	out = binary.BigEndian.AppendUint32(out, in.Expiry)
	out = append(out, nonce...)
	out = aead(key[:]).Seal(out, nonce, pt, out[:ownerHeader])
	out = append(out, ed25519.Sign(W, sigMsg(labelOwnerSig, out))...)
	if len(out) != size {
		panic("pages: owner head size")
	}
	return out, nil
}

// Owner is an owner slot's head whose size, slot and signature have been
// checked. Its body is still sealed.
type Owner struct {
	WPub    ed25519.PublicKey
	Version uint64
	Expiry  uint32
	raw     []byte
}

// ParseOwner checks an owner slot's head fetched from the slot the device
// expected: one of OwnerSizes, a W.pub that hashes to that slot, and a
// signature by it over every byte. Nothing is opened. It keeps its own copy
// of b.
func ParseOwner(b []byte, slot Slot) (*Owner, error) {
	if !slices.Contains(OwnerSizes, len(b)) {
		return nil, ErrHead
	}
	b = bytes.Clone(b)
	pub := ed25519.PublicKey(b[:ed25519.PublicKeySize])
	if SlotOf(pub) != slot {
		return nil, ErrHead
	}
	signed, sig := b[:len(b)-ed25519.SignatureSize], b[len(b)-ed25519.SignatureSize:]
	if !ed25519.Verify(pub, sigMsg(labelOwnerSig, signed), sig) {
		return nil, ErrHead
	}
	return &Owner{
		WPub:    bytes.Clone(pub),
		Version: binary.BigEndian.Uint64(b[32:]),
		Expiry:  binary.BigEndian.Uint32(b[40:]),
		raw:     b,
	}, nil
}

// Open decrypts the owner slot with O and parses its body.
func (o *Owner) Open(O [KeySize]byte) (*OwnerBody, error) {
	b := o.raw
	if len(b) == 0 {
		return nil, ErrHead
	}
	key := OwnerSealKey(O)
	nonce := b[ownerHeader : ownerHeader+NonceSize]
	ct := b[ownerHeader+NonceSize : len(b)-ed25519.SignatureSize]
	pt, err := aead(key[:]).Open(nil, nonce, ct, b[:ownerHeader])
	if err != nil {
		return nil, ErrHead
	}
	body, err := unpad(pt)
	if err != nil {
		return nil, ErrHead
	}
	return parseOwnerBody(body)
}
