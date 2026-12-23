package pages

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math"
	"slices"
)

// ContactID names a contact inside a removed set: the SHA-256 of its account
// public key, so it is fixed length and carries no order.
type ContactID [32]byte

// MaxRemoved bounds a removed set: every contact the account can hold, and
// as many again who have since disconnected. Entries are never pruned (a
// dropped entry would lose to any copy that still holds it), so the cap is
// enforced where a set grows, by ShutOut and Merge, not only where one is
// read: a device must never make a set its other devices refuse.
const MaxRemoved = 2 * MaxContacts

// ErrRemovedFull is a shut-out or merge that would take a set past
// MaxRemoved. The shut-out is not made, or a merge is not taken, and that
// FAILS OPEN for the contact: they stay in. A caller that gets it for a
// shut-out must still keep the contact out, by dropping them from the
// members it passes to BuildDoor and starting an epoch, and tell the owner
// the removed set is full; for a merge, the device must stop publishing on
// its old set until the owner resolves it (SOCIAL §10, "Slice 1 as built",
// item 13).
var ErrRemovedFull = errors.New("pages: the removed set is full")

func (t Removed) size() int {
	n := 0
	for _, c := range t {
		if c != 0 {
			n++
		}
	}
	return n
}

// Removed is a ring's removed set T: for each contact, a counter. Absent (0)
// and even mean in; odd means out. A contact's counter becomes 1 when it is
// shut out, 2 when it is let back, 3 when it is shut out again, and so on.
// Where two copies differ, the higher counter wins (SOCIAL §3.1, §3.6).
type Removed map[ContactID]uint32

// Out reports whether the contact is shut out.
func (t Removed) Out(c ContactID) bool { return t[c]%2 == 1 }

// ShutOut makes the contact's counter the next odd number. It reports false,
// and changes nothing, if the contact is already out. It returns
// ErrRemovedFull, and changes nothing, if the contact is new to the set and
// the set already holds MaxRemoved entries.
func (t Removed) ShutOut(c ContactID) (bool, error) {
	n := t[c]
	if n%2 == 1 {
		return false, nil
	}
	if n == 0 && t.size() >= MaxRemoved {
		return false, ErrRemovedFull
	}
	t[c] = n + 1
	return true, nil
}

// LetBack makes the contact's counter the next even number. It reports false,
// and changes nothing, if the contact is not out. At the last counter a
// contact stays out: wrapping to zero would lose to every other copy.
func (t Removed) LetBack(c ContactID) bool {
	n := t[c]
	if n%2 == 0 || n == math.MaxUint32 {
		return false
	}
	t[c] = n + 1
	return true
}

// Merge returns a new set holding, for each contact, the higher of the two
// counters. It is commutative, associative and idempotent, so devices that
// merge what they hear in any order end in the same set. A result past
// MaxRemoved is refused with ErrRemovedFull.
func Merge(a, b Removed) (Removed, error) {
	m := make(Removed, max(len(a), len(b)))
	for c, n := range a {
		if n != 0 {
			m[c] = n
		}
	}
	for c, n := range b {
		if n > m[c] {
			m[c] = n
		}
	}
	if len(m) > MaxRemoved {
		return nil, ErrRemovedFull
	}
	return m, nil
}

// Flipped lists the contacts whose in or out differs between two sets: for a
// device's own set and the merge it has just been handed, the contacts whose
// last act on this device lost. Highest-counter-wins can undo a concurrent
// shut-out (this device shut a contact out at counter 1 while another shut
// them out and let them back at 2); the merge is right by §3.1's rule, but
// the owner who acted last must be shown it (SOCIAL §3.6, review F6).
// Sorted by contact.
func Flipped(from, to Removed) []ContactID {
	var out []ContactID
	for c := range from {
		if from.Out(c) != to.Out(c) {
			out = append(out, c)
		}
	}
	for c := range to {
		if _, seen := from[c]; !seen && to.Out(c) {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b ContactID) int { return bytes.Compare(a[:], b[:]) })
	return out
}

// Equal reports whether two sets hold the same counters (absent and 0 are the
// same).
func (t Removed) Equal(u Removed) bool {
	return bytes.Equal(t.Encode(), u.Encode())
}

// Encode is the canonical form: a 4-byte big-endian count, then each entry
// with a counter above zero as contact 32 ‖ counter 4, sorted by contact.
func (t Removed) Encode() []byte {
	ids := make([]ContactID, 0, len(t))
	for c, n := range t {
		if n != 0 {
			ids = append(ids, c)
		}
	}
	slices.SortFunc(ids, func(a, b ContactID) int { return bytes.Compare(a[:], b[:]) })
	b := make([]byte, 0, 4+36*len(ids))
	b = binary.BigEndian.AppendUint32(b, uint32(len(ids)))
	for _, c := range ids {
		b = append(b, c[:]...)
		b = binary.BigEndian.AppendUint32(b, t[c])
	}
	return b
}

const labelRemoved = "concord page removed v1"

// Hash is SHA-256(T): SHA-256 of a label and the canonical form.
func (t Removed) Hash() [32]byte {
	h := sha256.New()
	h.Write([]byte(labelRemoved))
	h.Write(t.Encode())
	var s [32]byte
	h.Sum(s[:0])
	return s
}

var ErrRemovedBad = errors.New("pages: not a valid removed set")

// DecodeRemoved parses the canonical form and nothing else: entries strictly
// sorted, no zero counter, no more than MaxRemoved, nothing left over. So a
// set has exactly one encoding and one hash.
func DecodeRemoved(b []byte) (Removed, error) {
	if len(b) < 4 {
		return nil, ErrRemovedBad
	}
	n := binary.BigEndian.Uint32(b)
	if n > MaxRemoved || uint64(len(b)) != 4+36*uint64(n) {
		return nil, ErrRemovedBad
	}
	t := make(Removed, n)
	var prev []byte
	for i := range int(n) {
		e := b[4+36*i : 4+36*(i+1)]
		if prev != nil && bytes.Compare(prev, e[:32]) >= 0 {
			return nil, ErrRemovedBad
		}
		ctr := binary.BigEndian.Uint32(e[32:])
		if ctr == 0 {
			return nil, ErrRemovedBad
		}
		t[ContactID(e[:32])] = ctr
		prev = e[:32]
	}
	return t, nil
}
