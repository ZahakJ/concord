package pages

import (
	"bytes"
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"slices"
	"sort"
)

var (
	// ErrReplacedKey is a member listed with a pair key a re-pair has
	// replaced (DoorInput.Replaced). The row would hand the new epoch's ring
	// secret to the contact's unlinked device; the caller syncs its contact
	// table and builds again (SOCIAL §3.8).
	ErrReplacedKey = errors.New("pages: a member's pair key has been replaced")
	// ErrSamePair is two members listed with one pair key. A door cannot
	// give them two rows.
	ErrSamePair = errors.New("pages: two members share one pair key")
)

// A door head (SOCIAL §3.4):
//
//	W.pub 32 ‖ epoch 4 ‖ removed head 16 ‖ members head 16 ‖ version 8 ‖
//	expiry 4 ‖ notes 32 ‖ rows (72 each) ‖ notice nonce 24 ‖ notice 1040 ‖
//	sig 64
//
//	row  = tag 8 ‖ XChaCha20-Poly1305(k, nonce 0, S ‖ room slot)
//
// notes is the SHA-256 of the door's sealed-notes object, or zeros for none.
// The notice is a 1,024-byte padded plaintext sealed under NoticeKey(S), its
// nonce derived from the key, the header and the plaintext, so that the same
// inputs give the same bytes. The signature, under W_door, is over a label
// and every byte before it.
const (
	RowTagSize = 8
	rowPlain   = KeySize + SlotSize               // S ‖ room slot
	RowSize    = RowTagSize + rowPlain + Overhead // 72

	doorHeader  = ed25519.PublicKeySize + 4 + THashSize + THashSize + 8 + 4 + 32 // 112
	noticePlain = 1024
	MaxNotice   = noticePlain - 4
	noticeSize  = NonceSize + noticePlain + Overhead // 1064
	doorFixed   = doorHeader + noticeSize + ed25519.SignatureSize

	labelDoorSig = "concord page door head v1\x00"
)

// DoorRows are the only row counts a door comes in; DoorSizes are the sizes
// they give: 5,848, 10,456, 19,672 and 38,104 bytes.
var (
	DoorRows  = []int{64, 128, 256, 512}
	DoorSizes = []int{doorFixed + 64*RowSize, doorFixed + 128*RowSize, doorFixed + 256*RowSize, doorFixed + 512*RowSize}
)

// rowNonce is the one fixed nonce in Social: a row key seals exactly one
// plaintext (§3.4).
var rowNonce = make([]byte, NonceSize)

// Member is a contact who should have a row: its id in the removed set and
// the pair key P the owner shares with it.
type Member struct {
	ID   ContactID
	Pair [KeySize]byte
}

// DoorInput is everything a door head is made from.
type DoorInput struct {
	Owner   [KeySize]byte // O
	Ring    Ring
	Epoch   uint32
	Removed Removed
	Members []Member // anyone out in Removed is left out
	Version uint64
	Expiry  uint32    // unix seconds
	Notice  []byte    // at most MaxNotice bytes: the owner's stores and reach
	Notes   *[32]byte // the sealed-notes object, if any
	// Replaced is the MemberKeyID of every pair key a re-pair has replaced,
	// as the Notes records of the ring's epochs carry them. A member not
	// shut out whose pair key is one of them is refused (ErrReplacedKey).
	Replaced [][KeySize]byte
}

// BuildDoor makes a ring's door for an epoch: one row per member not shut
// out, filler rows to the class, sorted, then signed. The same input gives
// the same bytes, on any device.
func BuildDoor(in DoorInput) ([]byte, error) {
	if !in.Ring.valid() || len(in.Notice) > MaxNotice {
		return nil, ErrBad
	}
	tHash := in.Removed.Hash()
	th := HeadOf(in.Owner, in.Ring, in.Epoch, tHash)
	S := RingSecret(in.Owner, in.Ring, in.Epoch, tHash)
	room := SlotOf(RoomSigner(in.Owner, in.Ring, in.Epoch, tHash).Public().(ed25519.PublicKey))
	W := DoorSigner(in.Owner, in.Ring)
	door := SlotOf(W.Public().(ed25519.PublicKey))

	seen := make(map[ContactID]bool, len(in.Members))
	var kept []Member
	for _, m := range in.Members {
		if seen[m.ID] {
			return nil, ErrBad
		}
		seen[m.ID] = true
		if in.Removed.Out(m.ID) {
			continue
		}
		kept = append(kept, m)
	}
	// A device that holds the new (e, T) from Notes and a contact's old pair
	// key from a stale owner slot would give the contact's unlinked device a
	// row, and S does not depend on P (round 2 finding 1).
	replaced := make(map[[KeySize]byte]bool, len(in.Replaced))
	for _, k := range in.Replaced {
		replaced[k] = true
	}
	pairs := make(map[[KeySize]byte]bool, len(kept))
	for _, m := range kept {
		if pairs[m.Pair] {
			return nil, ErrSamePair
		}
		pairs[m.Pair] = true
		if replaced[MemberKeyID(m.Pair)] {
			return nil, ErrReplacedKey
		}
	}
	mHash := MembersHash(kept)
	mh := MembersHeadOf(in.Owner, in.Ring, in.Epoch, tHash, in.Version, mHash)

	var rows [][]byte
	plain := append(S[:], room[:]...)
	for _, m := range kept {
		tag := RowTag(m.Pair, door, in.Epoch, th, mh, in.Version)
		k := RowKey(m.Pair, door, in.Epoch, th, mh, in.Version)
		rows = append(rows, aead(k[:]).Seal(tag[:], rowNonce, plain, nil))
	}
	n, ok := classFor(DoorRows, len(rows))
	if !ok {
		return nil, ErrTooMany
	}
	for i := len(rows); i < n; i++ {
		rows = append(rows, filler(in.Owner, in.Ring, in.Epoch, tHash, mHash, in.Version, uint32(i)))
	}
	slices.SortFunc(rows, bytes.Compare)
	for i := 1; i < len(rows); i++ {
		if bytes.Equal(rows[i-1], rows[i]) {
			return nil, ErrBad // two members with one pair key
		}
	}

	size := doorFixed + n*RowSize
	out := make([]byte, 0, size)
	out = append(out, W.Public().(ed25519.PublicKey)...)
	out = binary.BigEndian.AppendUint32(out, in.Epoch)
	out = append(out, th[:]...)
	out = append(out, mh[:]...)
	out = binary.BigEndian.AppendUint64(out, in.Version)
	out = binary.BigEndian.AppendUint32(out, in.Expiry)
	var notes [32]byte
	if in.Notes != nil {
		notes = *in.Notes
	}
	out = append(out, notes[:]...)
	for _, r := range rows {
		out = append(out, r...)
	}
	pt, err := pad(in.Notice, noticePlain)
	if err != nil {
		return nil, err
	}
	nk := NoticeKey(S)
	nonce := NoticeNonce(S, out[:doorHeader], pt)
	out = append(out, nonce...)
	out = aead(nk[:]).Seal(out, nonce, pt, out[:doorHeader])
	out = append(out, ed25519.Sign(W, sigMsg(labelDoorSig, out))...)
	if len(out) != size {
		panic("pages: door size")
	}
	return out, nil
}

// Door is a door head whose size, slot, order and signature have been
// checked. Its rows and notice are still sealed.
type Door struct {
	WPub    ed25519.PublicKey
	Slot    Slot
	Epoch   uint32
	THead   [THashSize]byte
	MHead   [THashSize]byte // the members head: MembersHeadOf
	Version uint64
	Expiry  uint32
	Notes   *[32]byte
	rows    []byte
	notice  []byte
	header  []byte
}

// ParseDoor checks a door head fetched from the slot the reader expected:
// one of the listed sizes, a W.pub that hashes to that slot, a signature by
// it over every byte, and rows in order.
//
// It keeps its own copy of b: the caller may reuse the buffer afterwards.
func ParseDoor(b []byte, slot Slot) (*Door, error) {
	i := slices.Index(DoorSizes, len(b))
	if i < 0 {
		return nil, ErrHead
	}
	b = bytes.Clone(b)
	pub := ed25519.PublicKey(b[:ed25519.PublicKeySize])
	if SlotOf(pub) != slot {
		return nil, ErrHead
	}
	signed, sig := b[:len(b)-ed25519.SignatureSize], b[len(b)-ed25519.SignatureSize:]
	if !ed25519.Verify(pub, sigMsg(labelDoorSig, signed), sig) {
		return nil, ErrHead
	}
	d := &Door{
		WPub:    bytes.Clone(pub),
		Slot:    slot,
		Epoch:   binary.BigEndian.Uint32(b[32:]),
		Version: binary.BigEndian.Uint64(b[68:]),
		Expiry:  binary.BigEndian.Uint32(b[76:]),
		header:  b[:doorHeader],
	}
	copy(d.THead[:], b[36:52])
	copy(d.MHead[:], b[52:68])
	if notes := [32]byte(b[80:112]); notes != ([32]byte{}) {
		d.Notes = &notes
	}
	n := DoorRows[i]
	d.rows = b[doorHeader : doorHeader+n*RowSize]
	d.notice = b[doorHeader+n*RowSize : len(b)-ed25519.SignatureSize]
	for j := 1; j < n; j++ {
		if bytes.Compare(d.row(j-1), d.row(j)) >= 0 {
			return nil, ErrHead
		}
	}
	return d, nil
}

func (d *Door) row(i int) []byte { return d.rows[i*RowSize : (i+1)*RowSize] }

// Entry is what a reader's row gives it: the ring secret for the door's
// epoch and the slot of that epoch's room.
type Entry struct {
	S    [KeySize]byte
	Room Slot
}

// Open finds and opens the row for the holder of pair key P. ok is false for
// anyone without a row: a stranger, or a contact shut out of this epoch.
func (d *Door) Open(P [KeySize]byte) (e Entry, ok bool) {
	tag := RowTag(P, d.Slot, d.Epoch, d.THead, d.MHead, d.Version)
	k := RowKey(P, d.Slot, d.Epoch, d.THead, d.MHead, d.Version)
	n := len(d.rows) / RowSize
	a := aead(k[:])
	for i := sort.Search(n, func(i int) bool { return bytes.Compare(d.row(i)[:RowTagSize], tag[:]) >= 0 }); i < n; i++ {
		r := d.row(i)
		if !bytes.Equal(r[:RowTagSize], tag[:]) {
			break
		}
		pt, err := a.Open(nil, rowNonce, r[RowTagSize:], nil)
		if err != nil || len(pt) != rowPlain {
			continue
		}
		copy(e.S[:], pt)
		copy(e.Room[:], pt[KeySize:])
		return e, true
	}
	return Entry{}, false
}

// Notice opens the door's notice with the ring secret from a row.
func (d *Door) Notice(S [KeySize]byte) ([]byte, error) {
	if len(d.notice) < noticeSize { // a Door not made by ParseDoor
		return nil, ErrHead
	}
	nk := NoticeKey(S)
	pt, err := aead(nk[:]).Open(nil, d.notice[:NonceSize], d.notice[NonceSize:], d.header)
	if err != nil {
		return nil, ErrHead
	}
	body, err := unpad(pt)
	if err != nil {
		return nil, ErrHead
	}
	return body, nil
}
