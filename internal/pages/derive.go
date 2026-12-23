// Package pages is the pure core of Social (docs/SOCIAL.md, slice 1): the
// derivations, the removed sets, the doors, the rooms, the padding, and
// Khwarizmi's codes. It has no network, no store and no UI, and nothing
// outside the package calls it yet: it is dead code until the flag of
// slice 8 exists.
//
// Every key a page needs is derived from the owner secret O (SOCIAL §3.6),
// so two devices of one account that hold the same epoch and removed set
// produce the same secret, the same room and, for the same contacts, the
// same door, byte for byte.
package pages

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"slices"
)

// KeySize is the size of O, S, P and every derived symmetric key.
const KeySize = 32

// SlotSize is the size of a slot name: SHA-256(W.pub)[:16].
const SlotSize = 16

// THashSize is the size of a door's header value for the removed set: the
// first 16 bytes of a keyed hash (see HeadOf), so a reader can see that two
// doors agree and nothing about who is in the set.
const THashSize = 16

// Ring is one audience. The first version has two.
type Ring byte

const (
	RingCard Ring = 1 // every contact
	RingPage Ring = 2 // every contact not shut out
)

func (r Ring) valid() bool { return r == RingCard || r == RingPage }

// Slot names a place on a store that only the holder of W can write.
type Slot [SlotSize]byte

// SlotOf is SHA-256(W.pub)[:16].
func SlotOf(pub ed25519.PublicKey) Slot {
	sum := sha256.Sum256(pub)
	var s Slot
	copy(s[:], sum[:SlotSize])
	return s
}

// Labels. Each derivation has its own, and each is the start of the HKDF
// info. The label itself is not length-prefixed, so separation rests on no
// label being a prefix of another; TestLabelsPrefixFree checks every
// "concord page" string in the package for that.
const (
	labelRingSecret  = "concord page ring secret v1"
	labelRoomSign    = "concord page room sign v1"
	labelDoorSign    = "concord page door sign v1"
	labelAllocation  = "concord page allocation v1"
	labelBlobSign    = "concord page blob sign v1"
	labelOwnerSign   = "concord page owner sign v1"
	labelOwnerSeal   = "concord page owner seal v1"
	labelRoomKey     = "concord page room v1"
	labelNoticeKey   = "concord page notice v1"
	labelNoticeNonce = "concord page notice nonce v1"
	labelRowTag      = "concord page row v1"
	labelRowWrap     = "concord page wrap v1"
	labelFiller      = "concord page filler v1"
	labelCodeKey     = "concord page code v1"
	labelPair        = "concord page pair v1"
	labelRemovedHead = "concord page removed head v1"
	labelMembers     = "concord page members v1"
	labelMembersHead = "concord page members head v1"
	labelMemberKey   = "concord page member key v1"
)

// info is the HKDF info for a label and its fields: the label, then each
// field preceded by its 4-byte big-endian length, so no two different lists
// of fields give the same info.
func info(label string, fields ...[]byte) string {
	n := len(label)
	for _, f := range fields {
		n += 4 + len(f)
	}
	b := make([]byte, 0, n)
	b = append(b, label...)
	for _, f := range fields {
		b = binary.BigEndian.AppendUint32(b, uint32(len(f)))
		b = append(b, f...)
	}
	return string(b)
}

// kdf is HKDF-SHA256 with the key as input keying material, no salt, and
// info(label, fields...), giving n bytes.
func kdf(key []byte, n int, label string, fields ...[]byte) []byte {
	out, err := hkdf.Key(sha256.New, key, nil, info(label, fields...), n)
	if err != nil {
		panic("pages: hkdf: " + err.Error())
	}
	return out
}

func kdf32(key []byte, label string, fields ...[]byte) (k [KeySize]byte) {
	copy(k[:], kdf(key, KeySize, label, fields...))
	return k
}

func u32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }

func u64(v uint64) []byte { return binary.BigEndian.AppendUint64(nil, v) }

// RingSecret is S = HKDF(O, "ring secret" ‖ ring ‖ e ‖ SHA-256(T)).
func RingSecret(O [KeySize]byte, ring Ring, e uint32, tHash [32]byte) [KeySize]byte {
	return kdf32(O[:], labelRingSecret, []byte{byte(ring)}, u32(e), tHash[:])
}

func signer(seed [KeySize]byte) ed25519.PrivateKey { return ed25519.NewKeyFromSeed(seed[:]) }

// RoomSigner is W_room = Ed25519(HKDF(O, "room sign" ‖ ring ‖ e ‖ SHA-256(T))).
func RoomSigner(O [KeySize]byte, ring Ring, e uint32, tHash [32]byte) ed25519.PrivateKey {
	return signer(kdf32(O[:], labelRoomSign, []byte{byte(ring)}, u32(e), tHash[:]))
}

// DoorSigner is W_door = Ed25519(HKDF(O, "door sign" ‖ ring)).
func DoorSigner(O [KeySize]byte, ring Ring) ed25519.PrivateKey {
	return signer(kdf32(O[:], labelDoorSign, []byte{byte(ring)}))
}

// AllocationSigner is A = Ed25519(HKDF(O, "allocation" ‖ store node id)).
func AllocationSigner(O [KeySize]byte, storeNode []byte) ed25519.PrivateKey {
	return signer(kdf32(O[:], labelAllocation, storeNode))
}

// BlobSigner signs the blob slot, which holds pictures and has no head.
func BlobSigner(O [KeySize]byte) ed25519.PrivateKey {
	return signer(kdf32(O[:], labelBlobSign))
}

// OwnerSigner signs the owner slot (SOCIAL §3.9).
func OwnerSigner(O [KeySize]byte) ed25519.PrivateKey {
	return signer(kdf32(O[:], labelOwnerSign))
}

// OwnerSealKey seals the owner slot's contents, for the account's own
// devices only.
func OwnerSealKey(O [KeySize]byte) [KeySize]byte {
	return kdf32(O[:], labelOwnerSeal)
}

// RoomKey is HKDF(S, "concord page room v1"): it seals a room head and the
// room's older chunks.
func RoomKey(S [KeySize]byte) [KeySize]byte {
	return kdf32(S[:], labelRoomKey)
}

// NoticeKey is HKDF(S, "notice"): it seals a door's notice.
func NoticeKey(S [KeySize]byte) [KeySize]byte {
	return kdf32(S[:], labelNoticeKey)
}

// NoticeNonce is the notice's synthetic nonce:
// HKDF(S, "notice nonce" ‖ SHA-256(header ‖ padded notice))[:24]. It comes
// from S under its own label, not from the notice key, and repeats only where
// the header and the plaintext both repeat.
func NoticeNonce(S [KeySize]byte, header, pt []byte) []byte {
	h := sha256.New()
	h.Write(header)
	h.Write(pt)
	return kdf(S[:], NonceSize, labelNoticeNonce, h.Sum(nil))
}

// RowTag is HKDF(P, "row" ‖ door ‖ e ‖ removed head ‖ members head ‖
// version)[:8]. The door is its slot. The removed set enters as the 16 bytes
// the door's header carries (HeadOf), which a reader copies and never
// computes (a deviation from §3.4, recorded there). The version enters so
// that every row changes with every version: otherwise rows are stable inside
// an epoch and anyone who keeps two doors sees each contact added between
// them (SOCIAL §10, deviation 12). The member set enters through the header's
// members head (MembersHeadOf), so one version names one member set: two
// devices that race to one version with different members write different
// rows for every contact, not the same rows plus one (SOCIAL §10, item 4).
func RowTag(P [KeySize]byte, door Slot, e uint32, tHead, mHead [THashSize]byte, version uint64) [RowTagSize]byte {
	var t [RowTagSize]byte
	copy(t[:], kdf(P[:], RowTagSize, labelRowTag, door[:], u32(e), tHead[:], mHead[:], u64(version)))
	return t
}

// RowKey is k = HKDF(P, "wrap" ‖ door ‖ e ‖ removed head ‖ members head ‖
// version). It seals one plaintext, S ‖ room slot, under a nonce of zero;
// see TestRowKeySealsOnePlaintext.
func RowKey(P [KeySize]byte, door Slot, e uint32, tHead, mHead [THashSize]byte, version uint64) [KeySize]byte {
	return kdf32(P[:], labelRowWrap, door[:], u32(e), tHead[:], mHead[:], u64(version))
}

// filler is the i-th filler row of a door: random-looking to anyone without
// O, and new with every version and every member set, like the real rows.
func filler(O [KeySize]byte, ring Ring, e uint32, tHash, mHash [32]byte, version uint64, i uint32) []byte {
	return kdf(O[:], RowSize, labelFiller, []byte{byte(ring)}, u32(e), tHash[:], mHash[:], u64(version), u32(i))
}

// MemberKeyID is HKDF(P, "concord page member key v1"): a value that stands
// for a member's pair key in MembersHash and in DoorInput.Replaced. It names
// P without exposing it. Both sides of a pair compute the same value, so it
// never leaves the device unsealed: sent or stored in the clear it would
// link the two accounts.
func MemberKeyID(P [KeySize]byte) [KeySize]byte {
	return kdf32(P[:], labelMemberKey)
}

// MembersHash is the hash of the member set a door is built for: each member
// with a row (not out in T) as its id and the MemberKeyID of its pair key,
// sorted by id, as
// SHA-256("concord page members v1" ‖ count 4 ‖ (id 32 ‖ key id 32) ...).
// The pair key is in it, so a contact re-paired on one device and not yet on
// another names another member set: the two doors share no row, not 63 of 64
// (review N123 finding 1). The order the caller lists them in does not
// matter; ids are unique in a door.
func MembersHash(ms []Member) [32]byte {
	s := slices.Clone(ms)
	slices.SortFunc(s, func(a, b Member) int { return bytes.Compare(a.ID[:], b.ID[:]) })
	h := sha256.New()
	h.Write([]byte(labelMembers))
	h.Write(u32(uint32(len(s))))
	for _, m := range s {
		kid := MemberKeyID(m.Pair)
		h.Write(m.ID[:])
		h.Write(kid[:])
	}
	var out [32]byte
	h.Sum(out[:0])
	return out
}

// MembersHeadOf is the member-set value a door's header carries:
// HKDF(O, "members head" ‖ ring ‖ e ‖ SHA-256(T) ‖ version ‖
// MembersHash)[:16]. Like HeadOf it is keyed by O, so nobody without O can
// test a guess at who the members are. Unlike HeadOf it also takes the
// version, so it is new with every version: two doors of one epoch do not
// show whether the members changed between them. It takes T, so the two
// branches of a fork (one e, two T) carry different members heads whether or
// not their audiences match (review N123 finding 2). Devices of one account
// with the same (O, ring, e, T, version, members) write the same bytes.
func MembersHeadOf(O [KeySize]byte, ring Ring, e uint32, tHash [32]byte, version uint64, mHash [32]byte) (h [THashSize]byte) {
	copy(h[:], kdf(O[:], THashSize, labelMembersHead, []byte{byte(ring)}, u32(e), tHash[:], u64(version), mHash[:]))
	return h
}

// HeadOf is the removed-set value a door's header carries:
// HKDF(O, "removed head" ‖ ring ‖ e ‖ SHA-256(T))[:16]. It is keyed by O, so
// anyone without O who holds the door and a list of candidate contacts cannot
// test a guess at T (an unkeyed SHA-256(T)[:16] could be brute-forced in
// milliseconds), and it is bound to the ring and epoch, so an empty T looks
// different for every owner and every epoch and a shut-out cannot be told
// from a clock epoch (review F1). Devices of one account with the same
// (O, ring, e, T) still write the same bytes; a fork (one e, two T) still
// shows as two values.
func HeadOf(O [KeySize]byte, ring Ring, e uint32, tHash [32]byte) (h [THashSize]byte) {
	copy(h[:], kdf(O[:], THashSize, labelRemovedHead, []byte{byte(ring)}, u32(e), tHash[:]))
	return h
}

// StartEpoch is the epoch a new ring begins at: random, below 2^31. The epoch
// is in the clear in every door and room, and a contact who joined today
// could otherwise read it as a count of the removals, re-admissions and
// re-pairs so far, or the gap between two rings' epochs as the shut-outs and
// let-backs between them (review F8). Rule 1 of SOCIAL §3.6 needs only order;
// the bound leaves 2^31 epochs of room before the counter wraps. Each ring
// draws its own.
func StartEpoch() uint32 {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("pages: no randomness: " + err.Error())
	}
	return binary.BigEndian.Uint32(b[:]) & (1<<31 - 1)
}
