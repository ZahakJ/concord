package pages

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"slices"
)

// RoomSizes are the only sizes a room head, or an older chunk, comes in.
var RoomSizes = []int{4 << 10, 16 << 10, 64 << 10}

// A room head (SOCIAL §3.4):
//
//	W.pub 32 ‖ epoch 4 ‖ version 8 ‖ expiry 4 ‖ nonce 24 ‖
//	seal(RoomKey(S), body) ‖ sig 64
//
// body, padded to fill the class, is: count 1 ‖ SHA-256 of each older
// chunk 32 each ‖ the first chunk (JSON). The seal's associated data is the
// 48-byte header. The signature, under W_room, is over a label and every
// byte before it.
const (
	roomHeader   = ed25519.PublicKeySize + 4 + 8 + 4
	roomOverhead = roomHeader + NonceSize + Overhead + ed25519.SignatureSize
)

const (
	labelRoomSig  = "concord page room head v1\x00"
	labelChunkAD  = "concord page chunk v1\x00"
	maxOlder      = MaxChunks - 1
	chunkOverhead = NonceSize + Overhead
)

var ErrHead = errors.New("pages: head refused")

// RoomInput is everything a room head is made from.
type RoomInput struct {
	Owner   [KeySize]byte // O
	Ring    Ring
	Epoch   uint32
	Removed Removed
	Version uint64
	Expiry  uint32 // unix seconds
	First   Chunk
	Older   [][32]byte // SHA-256 of each older chunk object, newest first
}

func classFor(sizes []int, need int) (int, bool) {
	for _, s := range sizes {
		if need <= s {
			return s, true
		}
	}
	return 0, false
}

// BuildRoom seals and signs a room head, in the smallest class its content
// fits.
func BuildRoom(in RoomInput) ([]byte, error) {
	if !in.Ring.valid() || len(in.Older) > maxOlder {
		return nil, ErrBad
	}
	js, err := in.First.encode()
	if err != nil {
		return nil, err
	}
	body := make([]byte, 0, 1+32*len(in.Older)+len(js))
	body = append(body, byte(len(in.Older)))
	for _, h := range in.Older {
		body = append(body, h[:]...)
	}
	body = append(body, js...)
	size, ok := classFor(RoomSizes, roomOverhead+4+len(body))
	if !ok {
		return nil, ErrTooLong
	}
	pt, err := pad(body, size-roomOverhead)
	if err != nil {
		return nil, err
	}
	tHash := in.Removed.Hash()
	S := RingSecret(in.Owner, in.Ring, in.Epoch, tHash)
	W := RoomSigner(in.Owner, in.Ring, in.Epoch, tHash)
	key := RoomKey(S)

	out := make([]byte, 0, size)
	out = append(out, W.Public().(ed25519.PublicKey)...)
	out = binary.BigEndian.AppendUint32(out, in.Epoch)
	out = binary.BigEndian.AppendUint64(out, in.Version)
	out = binary.BigEndian.AppendUint32(out, in.Expiry)
	nonce := randomNonce()
	out = append(out, nonce...)
	out = aead(key[:]).Seal(out, nonce, pt, out[:roomHeader])
	out = append(out, ed25519.Sign(W, sigMsg(labelRoomSig, out))...)
	if len(out) != size {
		panic("pages: room head size")
	}
	return out, nil
}

func sigMsg(label string, signed []byte) []byte {
	m := make([]byte, 0, len(label)+len(signed))
	return append(append(m, label...), signed...)
}

// Room is a room head whose size, slot and signature have been checked. Its
// content is still sealed.
type Room struct {
	WPub    ed25519.PublicKey
	Epoch   uint32
	Version uint64
	Expiry  uint32
	raw     []byte
}

// ParseRoom checks a room head fetched from the slot the reader expected:
// one of the listed sizes, a W.pub that hashes to that slot, and a signature
// by it over every byte. Nothing is opened. It keeps its own copy of b: the
// caller may reuse the buffer afterwards.
func ParseRoom(b []byte, slot Slot) (*Room, error) {
	if !slices.Contains(RoomSizes, len(b)) {
		return nil, ErrHead
	}
	b = bytes.Clone(b)
	pub := ed25519.PublicKey(b[:ed25519.PublicKeySize])
	if SlotOf(pub) != slot {
		return nil, ErrHead
	}
	body, sig := b[:len(b)-ed25519.SignatureSize], b[len(b)-ed25519.SignatureSize:]
	if !ed25519.Verify(pub, sigMsg(labelRoomSig, body), sig) {
		return nil, ErrHead
	}
	return &Room{
		WPub:    bytes.Clone(pub),
		Epoch:   binary.BigEndian.Uint32(b[32:]),
		Version: binary.BigEndian.Uint64(b[36:]),
		Expiry:  binary.BigEndian.Uint32(b[44:]),
		raw:     b,
	}, nil
}

// RoomBody is what a room head holds once opened.
type RoomBody struct {
	First Chunk
	Older [][32]byte
}

// Open decrypts the room with its ring secret and parses what is inside.
func (r *Room) Open(S [KeySize]byte) (*RoomBody, error) {
	b := r.raw
	if len(b) == 0 { // a Room not made by ParseRoom
		return nil, ErrHead
	}
	key := RoomKey(S)
	nonce := b[roomHeader : roomHeader+NonceSize]
	ct := b[roomHeader+NonceSize : len(b)-ed25519.SignatureSize]
	pt, err := aead(key[:]).Open(nil, nonce, ct, b[:roomHeader])
	if err != nil {
		return nil, ErrHead
	}
	return parseRoomBody(pt)
}

// parseRoomBody reads an opened room's plaintext.
func parseRoomBody(pt []byte) (*RoomBody, error) {
	body, err := unpad(pt)
	if err != nil || len(body) < 1 {
		return nil, ErrHead
	}
	n := int(body[0])
	if n > maxOlder || len(body) < 1+32*n {
		return nil, ErrHead
	}
	rb := &RoomBody{Older: make([][32]byte, n)}
	for i := range n {
		copy(rb.Older[i][:], body[1+32*i:])
	}
	if rb.First, err = ParseChunk(body[1+32*n:]); err != nil {
		return nil, ErrHead
	}
	return rb, nil
}

// SealChunk seals an older chunk as an object for the room signed by
// roomPub, and returns it with its name, the SHA-256 of the object.
func SealChunk(S [KeySize]byte, roomPub ed25519.PublicKey, c Chunk) (obj []byte, name [32]byte, err error) {
	js, err := c.encode()
	if err != nil {
		return nil, name, err
	}
	size, ok := classFor(RoomSizes, chunkOverhead+4+len(js))
	if !ok {
		return nil, name, ErrTooLong
	}
	pt, err := pad(js, size-chunkOverhead)
	if err != nil {
		return nil, name, err
	}
	key := RoomKey(S)
	nonce := randomNonce()
	obj = aead(key[:]).Seal(nonce, nonce, pt, sigMsg(labelChunkAD, roomPub))
	return obj, sha256.Sum256(obj), nil
}

// OpenChunk checks an older chunk against the name its room lists, then
// opens and parses it.
func OpenChunk(S [KeySize]byte, roomPub ed25519.PublicKey, obj []byte, name [32]byte) (Chunk, error) {
	if !slices.Contains(RoomSizes, len(obj)) || sha256.Sum256(obj) != name {
		return Chunk{}, ErrHead
	}
	key := RoomKey(S)
	pt, err := aead(key[:]).Open(nil, obj[:NonceSize], obj[NonceSize:], sigMsg(labelChunkAD, roomPub))
	if err != nil {
		return Chunk{}, ErrHead
	}
	js, err := unpad(pt)
	if err != nil {
		return Chunk{}, ErrHead
	}
	return ParseChunk(js)
}
