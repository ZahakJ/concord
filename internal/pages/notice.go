package pages

import (
	"bytes"
	"errors"
	"slices"
)

// The notice's body (slice 4b, a deviation from slice 1: SOCIAL §10, "Slice
// 4b as built", item 1). Slice 1 sealed the notice and gave it no format;
// 4b gives it one, version 1, which names the owner's stores to every
// contact with a row, each with the store's node id and the full token key
// id the owner's device took there:
//
//	version 1 (0x01) ‖ count 1 ‖ count × (node length 1 ‖ node ‖ key id 32)
//
// Claims are sorted by node, then key id, strictly rising, so one list has
// one encoding and two devices that hold the same list seal the same notice.
// A key id of zeros is a store that admitted the page by code alone (no
// token key). One node may be named twice, with two key ids, when the
// owner's devices were given two keys there: the notice says so rather than
// pick one.
//
// An empty notice names no store: it is what every door before 4b carries
// (slice 4a writes none). Any other body that is not version 1 is refused
// (ErrNotice): slice 1 defined no content, so the only other notices ever
// built are test vectors ("stores: alpha, beta"), and reading one as stores
// would be a guess.
const (
	noticeV1        = 1
	MaxNoticeStores = 8  // claims in one notice
	MaxNodeID       = 64 // bytes of one node id
	TokenKeyIDSize  = 32
)

// ErrNotice is a notice body that is not one this build writes.
var ErrNotice = errors.New("pages: the door's notice is not a store list this build reads")

// StoreClaim is one store a notice names: its node id (the bytes of its
// libp2p peer id) and the full token key id the owner's device took there,
// pagestore.TokenKeyID (zeros: none).
type StoreClaim struct {
	Node []byte
	Key  [TokenKeyIDSize]byte
}

func claimCompare(a, b StoreClaim) int {
	if c := bytes.Compare(a.Node, b.Node); c != 0 {
		return c
	}
	return bytes.Compare(a.Key[:], b.Key[:])
}

// EncodeNotice is a store list's one encoding, for DoorInput.Notice. Claims
// are sorted; two equal ones, an empty or too long node id, or more than
// MaxNoticeStores are refused. No claims encode as the empty notice.
func EncodeNotice(claims []StoreClaim) ([]byte, error) {
	if len(claims) == 0 {
		return nil, nil
	}
	if len(claims) > MaxNoticeStores {
		return nil, ErrTooMany
	}
	cs := slices.Clone(claims)
	slices.SortFunc(cs, claimCompare)
	out := []byte{noticeV1, byte(len(cs))}
	for i, c := range cs {
		if len(c.Node) == 0 || len(c.Node) > MaxNodeID {
			return nil, ErrBad
		}
		if i > 0 && claimCompare(cs[i-1], c) == 0 {
			return nil, ErrBad
		}
		out = append(out, byte(len(c.Node)))
		out = append(out, c.Node...)
		out = append(out, c.Key[:]...)
	}
	return out, nil
}

// ParseNotice reads a notice's body: nil for the empty notice, the claims
// of a version-1 body, ErrNotice for anything else (another version, a
// count past the bytes or past MaxNoticeStores, a node id empty or too
// long, claims out of order or twice, trailing bytes).
func ParseNotice(b []byte) ([]StoreClaim, error) {
	if len(b) == 0 {
		return nil, nil
	}
	if len(b) < 2 || b[0] != noticeV1 || b[1] == 0 || int(b[1]) > MaxNoticeStores {
		return nil, ErrNotice
	}
	n := int(b[1])
	b = b[2:]
	out := make([]StoreClaim, 0, n)
	for range n {
		if len(b) < 1 {
			return nil, ErrNotice
		}
		l := int(b[0])
		if l == 0 || l > MaxNodeID || len(b) < 1+l+TokenKeyIDSize {
			return nil, ErrNotice
		}
		c := StoreClaim{Node: bytes.Clone(b[1 : 1+l])}
		copy(c.Key[:], b[1+l:])
		if len(out) > 0 && claimCompare(out[len(out)-1], c) >= 0 {
			return nil, ErrNotice
		}
		out = append(out, c)
		b = b[1+l+TokenKeyIDSize:]
	}
	if len(b) != 0 {
		return nil, ErrNotice
	}
	return out, nil
}

// Stores opens the door's notice with the ring secret from a row and reads
// the store list in it.
func (d *Door) Stores(S [KeySize]byte) ([]StoreClaim, error) {
	body, err := d.Notice(S)
	if err != nil {
		return nil, err
	}
	return ParseNotice(body)
}
